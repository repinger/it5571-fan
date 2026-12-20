# Workflow: Startup and Command Dispatch

This workflow traces a complete invocation from `main()` through platform validation, chip ID verification, execution, and port cleanup.

Sources: [`cmd/it5571-fan/main.go`](../../cmd/it5571-fan/main.go), [`internal/fanctl/cli.go`](../../internal/fanctl/cli.go).

## Sequence Diagram

```mermaid
sequenceDiagram
    participant OS as OS / Signals
    participant Main as main()
    participant Run as fanctl.Run()
    participant Cfg as config.go
    participant EC as port.go / EC
    participant Fan as fan.go

    OS->>Main: start(args)
    Main->>Main: signal.NotifyContext(SIGINT, SIGTERM)
    Main->>Run: Run(ctx, os.Args[1:], Deps{})
    Run->>Run: resolveDeps() & ParseArgs()
    alt ErrHelp / flag parse error
        Run-->>Main: exit 2 (Usage or error on stderr)
    end
    Run->>Cfg: FindConfigPath() → LoadPlatforms() → ResolvePlatform()
    alt config or match error
        Run-->>Main: exit 1 (error on stderr)
    end
    opt mode == "auto"
        Run->>Run: stopExistingHold(pidPath)
        Run->>EC: OpenPort("/dev/port") → NewEC() → ReadChipID()
        Run->>Fan: PrintStatus(stdout, ec, platform)
        Run-->>Main: exit 0 (or 1 on error)
    end
    opt mode == "set"
        Run->>Run: ResolveSetRequest(rawArgs, duration, len(Fans))
        alt invalid PWM, duration, or arity
            Run-->>Main: exit 2 (before opening /dev/port)
        end
        opt duration == nil && !worker
            Run->>EC: verify open & chip ID, then close
            Run->>Run: stopExistingHold(pidPath) → spawn("--_worker", ...) → writePID
            Run-->>Main: exit 0 (prints detached banner with pid)
        end
    end
    opt foreground set && !worker
        Run->>Run: stopExistingHold(pidPath)
    end
    Run->>EC: OpenPort("/dev/port") → NewEC() → ReadChipID()
    alt open error, NewEC error, or chipID != platform.ChipID
        Run->>EC: port.Close() (if opened)
        Run-->>Main: exit 1
    end
    alt mode == "status"
        Run->>Fan: PrintStatus(stdout, ec, platform)
    else mode == "set"
        Run->>Fan: Hold(ctx, stdout, ec, platform, pwms, duration)
    end
    Run->>EC: defer port.Close()
    Run-->>Main: exit 0 (or 1 on op/close error)
    Main->>Main: stop()
    Main->>OS: os.Exit(code)
```

## Step-by-Step Lifecycle

1. **Signal setup ([`main.go:17`](../../cmd/it5571-fan/main.go#L17))**:
   - Registers `SIGINT` and `SIGTERM` via `signal.NotifyContext(context.Background(), ...)`.
   - On return from `fanctl.Run`, calls `stop()` before `os.Exit(code)`.

2. **Dependency resolution (`resolveDeps`)**:
   - Fills nil/empty `Deps` fields with `os.Stdout`, `os.Stderr`, `OpenPort`, `DMIDir` (`/sys/class/dmi/id`), `DefaultPIDPath` (`/run/it5571-fan.pid`), and `spawnDetachedWorker`.

3. **Flag and subcommand parsing (`ParseArgs`)**:
   - Scans `args` collecting flags (`-h`/`--help`, `--config`, `--profile`, `-d`/`--duration`, internal `--_worker`) and positional arguments.
   - `ErrHelp` prints `Usage` to `stderr` and returns exit `2`.
   - Other parse errors (missing flag value, invalid `-d` duration) print `error: <msg>` to `stderr` and return exit `2`.

4. **Platform loading and matching (`loadPlatform`)**:
   - Calls `FindConfigPath`, `LoadPlatforms`, and `ResolvePlatform`.
   - Any failure returns exit `1` without touching `/dev/port`.

5. **Auto handoff (`runAuto`)**:
   - When `opts.Auto` is true, calls `stopExistingHold(pidPath, defaultProcName, defaultStopTimeout)`, prints whether a running worker was stopped or none was active, verifies `/dev/port` and chip ID, and prints current status.

6. **Set-request validation (`ResolveSetRequest`)**:
   - Runs **only** after `platform` is resolved so `len(platform.Fans)` is known, and **before** opening `/dev/port` so bad PWM/duration/arity arguments never perform hardware I/O.
   - Failures print `error: <msg>` and return exit `2`.

7. **Detached `set` (`runDetachedSet`)**:
   - When `set` has no duration and `--_worker` is not set: verifies `/dev/port` + chip ID (and closes the port immediately so failures report in the caller's terminal), stops any previous hold via `stopExistingHold`, spawns the detached `--_worker` child (`os.StartProcess` with `Setsid: true` and stdio redirected to `/dev/null`), writes the child PID to `pidPath`, prints the detached banner, and exits `0`.

8. **Hardware open & chip ID verification (`openVerifiedEC`)**:
   - Calls `openPort(DevPortPath)` (`/dev/port`). On failure, wraps the error with a hint about `sudo` and kernel lockdown.
   - If `port != nil`, registers a `defer` that calls `closePort(stderr, port, code)`.
   - Constructs `*EC` and calls `ReadChipID()`.
   - Verifies `chipID == platform.ChipID` (e.g., `0x5571`). Mismatch aborts with exit `1` before any EC register write occurs.

9. **Operation dispatch (`runWithEC`)**:
   - For foreground timed `set` (`!opts.Worker`), calls `stopExistingHold` first.
   - For `--_worker`, defers `removePIDIfOwner(pidPath, os.Getpid())`.
   - `opts.RawSetArgs == nil` → `PrintStatus`.
   - Otherwise → `Hold`.
   - Operation errors return exit `1`.

10. **Port close handling (`closePort`)**:
    - Errors from `port.Close()` are reported to `stderr` (`error: closing /dev/port: ...`).
    - If the command previously succeeded (`code == 0`), close failure promotes the exit code to `1`; if a prior error already set a non-zero exit code, that original code is preserved.

## Exit Codes

| Code | Meaning | Typical Causes |
| --- | --- | --- |
| `0` | Success | `status` printed, `auto` stopped any active hold (or none existed) and printed status, detached `set` spawned worker and wrote PID file, or timed `set` completed with clean port close. |
| `1` | Runtime / environment / hardware error | Missing `platforms.yaml`, invalid YAML schema, unmatched/ambiguous DMI, unknown `--profile`, invalid PID file, `/proc/<pid>/comm` mismatch, stop timeout, spawn failure, cannot open `/dev/port`, chip ID mismatch, I/O error, or `port.Close()` error. |
| `2` | CLI usage / argument error | `-h`/`--help`, unknown subcommand, missing flag value, invalid `-d`/`--duration`, invalid PWM, wrong PWM count, duplicate duration. |

## Logging & Error Formatting

There is no structured logger or log level configuration.
- Normal output (`status` lines and `Holding ...` header) goes to `Stdout`.
- Errors go to `Stderr` prefixed with `error: ` and terminated with a newline (`failf`).
- Usage help (`Usage`) goes to `Stderr`.
