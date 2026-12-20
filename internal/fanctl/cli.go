// SPDX-License-Identifier: GPL-2.0-only

// Package fanctl implements platform config loading, Super I/O and I2EC
// register access, fan PWM/RPM conversion, and the it5571-fan CLI.
package fanctl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
)

const workerFlag = "--_worker"

// ErrHelp indicates the caller should print CLI usage and exit with status 2.
var ErrHelp = errors.New("help requested")

// CLIOptions holds parsed command-line options before platform resolution.
type CLIOptions struct {
	ConfigPath  *string
	ProfileName *string
	RawSetArgs  []string
	Duration    *float64
	Auto        bool
	Worker      bool
}

// Deps supplies external dependencies for Run so the CLI is testable without
// hardware.
type Deps struct {
	OpenPort    func(path string) (Port, error)
	SpawnWorker func(args []string) (int, error)
	DMIDir      string
	ConfigPaths []string
	PIDFile     string
	Stdout      io.Writer
	Stderr      io.Writer
}

// Usage writes CLI usage instructions to w.
func Usage(w io.Writer) {
	//nolint:errcheck,gosec // G104: best-effort usage output to stderr/caller writer.
	_, _ = io.WriteString(w,
		"Usage:\n"+
			"  sudo it5571-fan [--config PATH] [--profile NAME] [status]\n"+
			"  sudo it5571-fan [--config PATH] [--profile NAME] auto\n"+
			"  sudo it5571-fan [--config PATH] [--profile NAME] set <pwm1> [pwm2 ...]\n"+
			"  sudo it5571-fan [--config PATH] [--profile NAME] set <pwm1> [pwm2 ...] [seconds]\n"+
			"  sudo it5571-fan [--config PATH] [--profile NAME] set <pwm1> [pwm2 ...] -d <seconds>\n"+
			"    pwm:     0..255 (single value applies to all fans)\n"+
			"    seconds: optional duration; runs in foreground and exits to EC auto\n"+
			"Without a duration, set runs in the background; run 'sudo it5571-fan auto' to stop.\n",
	)
}

func takeOptValue(args []string, idx int, flag string) (string, error) {
	if idx+1 >= len(args) {
		return "", fmt.Errorf("%s requires a value", flag)
	}
	return args[idx+1], nil
}

func parseFlag(args []string, idx int, opts *CLIOptions) (next int, matched bool, err error) {
	arg := args[idx]
	switch arg {
	case "-h", "--help":
		return 0, true, ErrHelp
	case workerFlag:
		opts.Worker = true
		return idx + 1, true, nil
	case "--config":
		val, takeErr := takeOptValue(args, idx, arg)
		if takeErr != nil {
			return 0, true, takeErr
		}
		opts.ConfigPath = &val
		return idx + 2, true, nil
	case "--profile":
		val, takeErr := takeOptValue(args, idx, arg)
		if takeErr != nil {
			return 0, true, takeErr
		}
		opts.ProfileName = &val
		return idx + 2, true, nil
	case "-d", "--duration":
		val, takeErr := takeOptValue(args, idx, arg)
		if takeErr != nil {
			return 0, true, takeErr
		}
		d, parseErr := ParseDuration(val)
		if parseErr != nil {
			return 0, true, parseErr
		}
		opts.Duration = &d
		return idx + 2, true, nil
	default:
		return idx, false, nil
	}
}

// ParseArgs parses CLI options and subcommand without yet knowing the fan
// count. It returns ErrHelp when help should be printed or the subcommand is
// invalid.
func ParseArgs(args []string) (CLIOptions, error) {
	var (
		opts        CLIOptions
		positionals []string
	)
	for idx := 0; idx < len(args); {
		next, matched, err := parseFlag(args, idx, &opts)
		if err != nil {
			return CLIOptions{}, err
		}
		if matched {
			idx = next
			continue
		}
		positionals = append(positionals, args[idx])
		idx++
	}

	mode := "status"
	if len(positionals) > 0 {
		mode = positionals[0]
	}
	if mode == "status" && len(positionals) <= 1 && opts.Duration == nil {
		return opts, nil
	}
	if mode == "auto" && len(positionals) == 1 && opts.Duration == nil {
		opts.Auto = true
		return opts, nil
	}
	if mode != "set" || len(positionals) <= 1 {
		return CLIOptions{}, ErrHelp
	}
	opts.RawSetArgs = positionals[1:]
	return opts, nil
}

func parsePWMArgs(args []string) ([]uint8, error) {
	pwms := make([]uint8, len(args))
	for i, arg := range args {
		pwm, err := ParsePWM(arg)
		if err != nil {
			return nil, err
		}
		pwms[i] = pwm
	}
	return pwms, nil
}

// ResolveSetRequest validates positional PWM arguments and optional duration
// for fanCount fans.
func ResolveSetRequest(
	rawArgs []string,
	duration *float64,
	fanCount int,
) (pwms []uint8, holdDuration *float64, err error) {
	switch len(rawArgs) {
	case 1:
		pwm, parseErr := ParsePWM(rawArgs[0])
		if parseErr != nil {
			return nil, nil, parseErr
		}
		return slices.Repeat([]uint8{pwm}, fanCount), duration, nil
	case fanCount:
		pwms, err = parsePWMArgs(rawArgs)
		if err != nil {
			return nil, nil, err
		}
		return pwms, duration, nil
	case fanCount + 1:
		if duration != nil {
			break
		}
		pwms, err = parsePWMArgs(rawArgs[:fanCount])
		if err != nil {
			return nil, nil, err
		}
		d, parseErr := ParseDuration(rawArgs[fanCount])
		if parseErr != nil {
			return nil, nil, parseErr
		}
		return pwms, &d, nil
	}
	return nil, nil, fmt.Errorf("expected 1 or %d PWM value(s), got %d argument(s)", fanCount, len(rawArgs))
}

func failf(stderr io.Writer, code int, format string, args ...any) int {
	//nolint:errcheck // best-effort error reporting to stderr before returning exit code.
	_, _ = fmt.Fprintf(stderr, "error: "+format+"\n", args...)
	return code
}

func loadPlatform(opts CLIOptions, configPaths []string, dmiDir string) (PlatformConfig, error) {
	configPath, err := FindConfigPath(opts.ConfigPath, configPaths...)
	if err != nil {
		return PlatformConfig{}, err
	}
	platforms, err := LoadPlatforms(configPath)
	if err != nil {
		return PlatformConfig{}, err
	}
	return ResolvePlatform(platforms, opts.ProfileName, dmiDir)
}

func openVerifiedEC(
	openPort func(string) (Port, error),
	platform PlatformConfig,
) (*EC, Port, error) {
	port, err := openPort(DevPortPath)
	if err != nil {
		return nil, nil, fmt.Errorf(
			"cannot open %s (%w); run with sudo and ensure kernel lockdown is off",
			DevPortPath,
			err,
		)
	}
	ec, err := NewEC(port, platform.SIOPort)
	if err != nil {
		return nil, port, err
	}
	chipID, err := ec.ReadChipID()
	if err != nil {
		return nil, port, err
	}
	if chipID != platform.ChipID {
		return nil, port, fmt.Errorf(
			"expected 0x%04x for %s on port 0x%02x, got 0x%04x",
			platform.ChipID,
			platform.Name,
			platform.SIOPort,
			chipID,
		)
	}
	return ec, port, nil
}

func resolveDeps(deps Deps) (stdout, stderr io.Writer, openPort func(string) (Port, error), dmiDir string) {
	stdout = deps.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr = deps.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	openPort = deps.OpenPort
	if openPort == nil {
		openPort = OpenPort
	}
	dmiDir = deps.DMIDir
	if dmiDir == "" {
		dmiDir = DMIDir
	}
	return stdout, stderr, openPort, dmiDir
}

func closePort(stderr io.Writer, port Port, code int) int {
	if closeErr := port.Close(); closeErr != nil {
		// Report close failures instead of silently dropping /dev/port errors.
		_ = failf(stderr, 1, "closing %s: %v", DevPortPath, closeErr)
		if code == 0 {
			return 1
		}
	}
	return code
}

func spawnDetachedWorker(args []string) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, fmt.Errorf("locating executable: %w", err)
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return 0, fmt.Errorf("opening %s: %w", os.DevNull, err)
	}
	defer func() {
		_ = devNull.Close() //nolint:errcheck,gosec // G104: best-effort close of /dev/null after spawn.
	}()

	argv := make([]string, 0, len(args)+2)
	argv = append(argv, exe, workerFlag)
	argv = append(argv, args...)

	proc, err := os.StartProcess(exe, argv, &os.ProcAttr{
		Env:   os.Environ(),
		Files: []*os.File{devNull, devNull, devNull},
		Sys:   &syscall.SysProcAttr{Setsid: true},
	})
	if err != nil {
		return 0, fmt.Errorf("starting background worker: %w", err)
	}
	pid := proc.Pid
	_ = proc.Release() //nolint:errcheck,gosec // G104: detached worker is managed via PID file.
	return pid, nil
}

func formatDetachedBanner(pwms []uint8, dcrMax uint8, pid int) string {
	dcrs, _ := prepareHoldTargets(pwms, dcrMax)
	pwmParts := make([]string, len(pwms))
	dcrParts := make([]string, len(dcrs))
	for i, pwm := range pwms {
		pwmParts[i] = fmt.Sprintf("%d", pwm)
		dcrParts[i] = fmt.Sprintf("0x%02x", dcrs[i])
	}
	return fmt.Sprintf(
		"Holding pwm=%s (dcr=%s, pid=%d); run 'sudo it5571-fan auto' to return to EC auto\n",
		strings.Join(pwmParts, "/"),
		strings.Join(dcrParts, "/"),
		pid,
	)
}

func runAuto(stdout, stderr io.Writer, openPort func(string) (Port, error), platform PlatformConfig, pidPath string) (code int) {
	stoppedPID, err := stopExistingHold(pidPath, defaultProcName, defaultStopTimeout)
	if err != nil {
		return failf(stderr, 1, "%v", err)
	}
	if stoppedPID > 0 {
		if _, writeErr := fmt.Fprintf(stdout, "Returned to EC auto (stopped pid %d)\n", stoppedPID); writeErr != nil {
			return failf(stderr, 1, "%v", writeErr)
		}
	} else if _, writeErr := io.WriteString(stdout, "Already in EC auto (no active hold)\n"); writeErr != nil {
		return failf(stderr, 1, "%v", writeErr)
	}

	ec, port, err := openVerifiedEC(openPort, platform)
	if port != nil {
		defer func() {
			code = closePort(stderr, port, code)
		}()
	}
	if err != nil {
		return failf(stderr, 1, "%v", err)
	}
	if err := PrintStatus(stdout, ec, platform); err != nil {
		return failf(stderr, 1, "%v", err)
	}
	return 0
}

func runDetachedSet(
	args []string,
	stdout, stderr io.Writer,
	openPort func(string) (Port, error),
	spawn func([]string) (int, error),
	platform PlatformConfig,
	pwms []uint8,
	pidPath string,
) (code int) {
	// Verify hardware access before detaching so failures report in the caller's terminal.
	_, port, err := openVerifiedEC(openPort, platform)
	if port != nil {
		if closeErr := port.Close(); closeErr != nil {
			return failf(stderr, 1, "closing %s: %v", DevPortPath, closeErr)
		}
	}
	if err != nil {
		return failf(stderr, 1, "%v", err)
	}

	if _, err = stopExistingHold(pidPath, defaultProcName, defaultStopTimeout); err != nil {
		return failf(stderr, 1, "%v", err)
	}

	pid, err := spawn(args)
	if err != nil {
		return failf(stderr, 1, "%v", err)
	}
	if err := writePID(pidPath, pid); err != nil {
		_ = syscall.Kill(pid, syscall.SIGTERM) //nolint:errcheck,gosec // G104: best-effort cleanup after PID write failure.
		return failf(stderr, 1, "writing PID file %s: %v", pidPath, err)
	}
	if _, err := io.WriteString(stdout, formatDetachedBanner(pwms, platform.DCRMax, pid)); err != nil {
		return failf(stderr, 1, "%v", err)
	}
	return 0
}

func runWithEC(
	ctx context.Context,
	stdout, stderr io.Writer,
	openPort func(string) (Port, error),
	platform PlatformConfig,
	opts CLIOptions,
	pwms []uint8,
	duration *float64,
	pidPath string,
) (code int) {
	if opts.RawSetArgs != nil && !opts.Worker {
		if _, err := stopExistingHold(pidPath, defaultProcName, defaultStopTimeout); err != nil {
			return failf(stderr, 1, "%v", err)
		}
	}
	if opts.Worker {
		defer removePIDIfOwner(pidPath, os.Getpid())
	}

	ec, port, err := openVerifiedEC(openPort, platform)
	if port != nil {
		defer func() {
			code = closePort(stderr, port, code)
		}()
	}
	if err != nil {
		return failf(stderr, 1, "%v", err)
	}

	if opts.RawSetArgs == nil {
		err = PrintStatus(stdout, ec, platform)
	} else {
		err = Hold(ctx, stdout, ec, platform, pwms, duration)
	}
	if err != nil {
		return failf(stderr, 1, "%v", err)
	}
	return 0
}

// Run executes the it5571-fan CLI and returns the process exit code.
func Run(ctx context.Context, args []string, deps Deps) (code int) {
	stdout, stderr, openPort, dmiDir := resolveDeps(deps)
	pidPath := deps.PIDFile
	if pidPath == "" {
		pidPath = DefaultPIDPath
	}
	spawn := deps.SpawnWorker
	if spawn == nil {
		spawn = spawnDetachedWorker
	}

	opts, err := ParseArgs(args)
	if err != nil {
		if errors.Is(err, ErrHelp) {
			Usage(stderr)
			return 2
		}
		return failf(stderr, 2, "%v", err)
	}

	platform, err := loadPlatform(opts, deps.ConfigPaths, dmiDir)
	if err != nil {
		return failf(stderr, 1, "%v", err)
	}

	if opts.Auto {
		return runAuto(stdout, stderr, openPort, platform, pidPath)
	}

	var (
		pwms     []uint8
		duration *float64
	)
	if opts.RawSetArgs != nil {
		pwms, duration, err = ResolveSetRequest(opts.RawSetArgs, opts.Duration, len(platform.Fans))
		if err != nil {
			return failf(stderr, 2, "%v", err)
		}
		if duration == nil && !opts.Worker {
			return runDetachedSet(args, stdout, stderr, openPort, spawn, platform, pwms, pidPath)
		}
	}

	return runWithEC(ctx, stdout, stderr, openPort, platform, opts, pwms, duration, pidPath)
}
