// SPDX-License-Identifier: GPL-2.0-only

package fanctl

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// DefaultPIDPath is the default PID file used to track a background hold.
	DefaultPIDPath = "/run/it5571-fan.pid"

	defaultProcName    = "it5571-fan"
	defaultStopTimeout = 2 * time.Second
	stopPollInterval   = 50 * time.Millisecond
	pidFilePerm        = 0o600
)

func readPID(path string) (int, error) {
	//nolint:gosec // G304: path is DefaultPIDPath in CLI or a test temp file.
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	text := strings.TrimSpace(string(data))
	pid, err := strconv.Atoi(text)
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid PID %q in %s", text, path)
	}
	return pid, nil
}

func writePID(path string, pid int) error {
	return os.WriteFile(path, []byte(strconv.Itoa(pid)+"\n"), pidFilePerm)
}

func removePIDIfOwner(path string, ownerPID int) {
	cur, err := readPID(path)
	if err != nil || cur != ownerPID {
		return
	}
	// Best-effort cleanup of our own PID file on exit.
	_ = os.Remove(path) //nolint:errcheck,gosec // G104: best-effort PID file cleanup on exit.
}

func processComm(pid int) (string, error) {
	commPath := fmt.Sprintf("/proc/%d/comm", pid)
	//nolint:gosec // G304: commPath is formatted from a validated positive integer PID.
	data, err := os.ReadFile(commPath)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func isProcessAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func waitForExit(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !isProcessAlive(pid) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(stopPollInterval)
	}
}

func verifyProcessIdentity(path string, pid int, expectedComm string) (alive bool, err error) {
	if !isProcessAlive(pid) {
		_ = os.Remove(path) //nolint:errcheck,gosec // G104: best-effort stale PID file cleanup.
		return false, nil
	}
	comm, err := processComm(pid)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(path) //nolint:errcheck,gosec // G104: best-effort stale PID file cleanup.
			return false, nil
		}
		return false, err
	}
	if expectedComm == "" {
		expectedComm = defaultProcName
	}
	if comm != expectedComm {
		return false, fmt.Errorf("refusing to stop pid %d (%q): expected %q", pid, comm, expectedComm)
	}
	return true, nil
}

// stopExistingHold stops a running hold process recorded in path, verifying its
// /proc/<pid>/comm name matches expectedComm before sending SIGTERM.
func stopExistingHold(path, expectedComm string, timeout time.Duration) (stoppedPID int, err error) {
	pid, err := readPID(path)
	if err != nil {
		return 0, err
	}
	if pid == 0 {
		return 0, nil
	}

	alive, err := verifyProcessIdentity(path, pid, expectedComm)
	if err != nil || !alive {
		return 0, err
	}

	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			_ = os.Remove(path) //nolint:errcheck,gosec // G104: best-effort stale PID file cleanup.
			return 0, nil
		}
		return 0, fmt.Errorf("sending SIGTERM to pid %d: %w", pid, err)
	}

	if !waitForExit(pid, timeout) {
		return 0, fmt.Errorf("timed out waiting for pid %d to stop", pid)
	}
	removePIDIfOwner(path, pid)
	return pid, nil
}
