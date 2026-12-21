# Architecture

`it5571-fan` follows a layered, single-package architecture designed for minimal privilege surface, deterministic behavior, and full unit testability without real hardware.

## High-Level Component Diagram

```mermaid
flowchart TD
    Main["cmd/it5571-fan/main.go<br/>signal.NotifyContext(SIGINT, SIGTERM)"]
    CLI["internal/fanctl/cli.go<br/>Run / ParseArgs / ResolveSetRequest"]
    PID["internal/fanctl/pid.go<br/>PID file & safe SIGTERM"]
    Cfg["internal/fanctl/config.go<br/>FindConfigPath / LoadPlatforms / ResolvePlatform"]
    Fan["internal/fanctl/fan.go<br/>PrintStatus / Hold / PWM↔DCR"]
    Port["internal/fanctl/port.go<br/>Port / EC / OpenPort / ReadRPM"]
    YAML[("platforms.yaml<br/>YAML 1.2")]
    DMI[("/sys/class/dmi/id/<br/>Linux sysfs")]
    DevPort[("/dev/port<br/>x86 I/O ports")]
    PIDFile[("/run/it5571-fan.pid<br/>active hold PID")]

    Main -->|"ctx, os.Args[1:], Deps{}"| CLI
    CLI -->|"config lookup & match"| Cfg
    CLI -->|"status / hold"| Fan
    CLI -->|"stop / track worker"| PID
    CLI -->|"open & verify chip ID"| Port
    Fan -->|"I2ECRead / I2ECWrite / ReadRPM"| Port
    Cfg -->|"os.ReadFile"| YAML
    Cfg -->|"os.OpenRoot"| DMI
    PID -->|"os.ReadFile / os.WriteFile / /proc"| PIDFile
    Port -->|"os.OpenFile(O_RDWR)"| DevPort
```

## Layer Responsibilities

1. **Entrypoint (`cmd/it5571-fan/main.go`)**
   - Creates a signal-cancellable context for `SIGINT` and `SIGTERM`.
   - Calls `fanctl.Run(ctx, os.Args[1:], fanctl.Deps{})`.
   - Stops signal notification before calling `os.Exit(code)`.
   - Contains no business logic or flag parsing.

2. **CLI Orchestration (`internal/fanctl/cli.go`)**
   - Parses position-independent flags (`-h`/`--help`, `--config`, `--profile`, `-d`/`--duration`, internal `--_worker`) and subcommand (`status` default, `auto`, or `set`).
   - Resolves zero-value `Deps` fields to real OS defaults (`os.Stdout`, `os.Stderr`, `OpenPort`, `DMIDir`, `DefaultPIDPath`, `spawnDetachedWorker`).
   - Coordinates startup: parse args → load & match platform → handle `auto` or validate `set` args against `len(platform.Fans)` → verify `/dev/port` & chip ID → detach worker (when `set` has no duration) or run `PrintStatus`/`Hold` → close port (reporting close errors).

3. **PID Tracking (`internal/fanctl/pid.go`)**
   - Tracks the detached `set` worker in `/run/it5571-fan.pid` (mode `0o600`).
   - Verifies `/proc/<pid>/comm` matches `it5571-fan` before sending `SIGTERM`, cleans up stale PID files, and removes the file on worker exit only if it still owns it.

4. **Configuration & Hardware Matching (`internal/fanctl/config.go`)**
   - Locates `platforms.yaml` (explicit path, next to symlink-resolved executable, or `/etc/it5571-fan/platforms.yaml`).
   - Parses YAML 1.2 via `yaml.Decoder` (`KnownFields(true)`) into typed raw structs with strict `UnmarshalYAML` scalar types so duplicate keys, multi-document files, unknown keys, type mismatches (e.g., unquoted numeric DMI values), and out-of-range registers are strictly rejected.
   - Reads allowed DMI keys from `/sys/class/dmi/id/` using `os.OpenRoot` to prevent symlink/path traversal outside `dmiDir`.
   - Selects exactly one platform profile by `--profile` name or exact DMI match.

5. **Hardware Protocol (`internal/fanctl/port.go`)**
   - Abstracts `/dev/port` behind the `Port` interface (`io.ReaderAt`, `io.WriterAt`, `io.Closer`).
   - Implements Super I/O index/data access on `(sioPort, sioPort+1)`.
   - Implements the I2EC indirect addressing window (`0x2E`/`0x2F` with sub-indices `0x11`, `0x10`, `0x12`) to reach 16-bit EC register space.
   - Implements MSB-rollover-safe tachometer reading (`ReadRPM`).

6. **Fan Control Logic (`internal/fanctl/fan.go`)**
   - Scales between PWM (`0..255`) and hardware DCR (`0..dcr_max`) using round-half-to-even (`math.RoundToEven`).
   - Strictly parses ASCII PWM integers and finite positive durations.
   - Formats and writes fan status lines (`PrintStatus`).
   - Runs the context-aware hold loop (`Hold`), refreshing DCR registers until `ctx` cancellation or deadline expiry, then printing final fan status.

## Design Decisions

| Decision | Rationale | Source |
| --- | --- | --- |
| Single `internal/fanctl` package | Codebase is ~1,260 LOC of production Go; one cohesive internal package avoids premature package fragmentation and keeps `internal` non-importable by external modules. | `internal/fanctl/` |
| `KnownFields(true)` + strict scalar `UnmarshalYAML` types | Uses `go.yaml.in/yaml/v4` for struct decoding, alias resolution, duplicate-key errors, and line-numbered errors, while custom scalar types (`strictString`, `strictInt`, `strictPositiveFloat`) enforce YAML tag strictness (rejecting unquoted numeric DMI strings, bool/float ints, and string/non-finite/non-positive floats). | [`config.go`](../internal/fanctl/config.go) |
| `os.OpenRoot` for DMI reads | Confines sysfs reads to `dmiDir` and blocks symlink or path escape using `(*os.Root).ReadFile`. | [`config.go:344-363`](../internal/fanctl/config.go#L344-L363) |
| `PlatformConfig` passed by value | Treats loaded config as immutable across cold CLI paths (explicitly documented in `.golangci.yml` `gocritic` `hugeParam` disable comment). | [`.golangci.yml:145`](../.golangci.yml#L145) |
| Dependency injection via `Deps` struct | Enables full end-to-end `Run` tests without root privileges, `/dev/port`, real sysfs DMI files, or spawning subprocesses. | [`cli.go`](../internal/fanctl/cli.go) |
| Two-phase `set` argument parsing | `ParseArgs` runs before loading `platforms.yaml` so `--help` and `--config` work immediately; `ResolveSetRequest` validates PWM arity and optional trailing duration once `len(platform.Fans)` is known. | [`cli.go`](../internal/fanctl/cli.go) |
| Immediate exit on `ctx.Done()` in `Hold` | `select` waits on both `ctx.Done()` and `timer.C`, so `SIGINT`/`SIGTERM` exits without waiting for the remainder of `refresh_s`. | [`fan.go:176-179`](../internal/fanctl/fan.go#L176-L179) |
| Detached worker via `os.StartProcess` + `Setsid` | `set` without a duration re-execs the binary with `--_worker` and stdio redirected to `/dev/null` (no `os/exec`, complying with `.golangci.yml`). `auto` or a new `set` stops the previous worker via verified `SIGTERM`. | [`cli.go`](../internal/fanctl/cli.go), [`pid.go`](../internal/fanctl/pid.go) |
| No kernel lock or EC write-back on exit | Userspace `/dev/port` cannot coordinate with kernel drivers; the EC firmware overwrites DCR registers automatically (~50 ms on the bundled Lenovo profile). | [`platforms.yaml:24`](../platforms.yaml#L24), [`README.md:95`](../README.md#L95) |

## Concurrency & Lifecycle

The application is strictly single-threaded in production:
- `main()` registers `signal.NotifyContext` for `SIGINT`/`SIGTERM`, which cancels `ctx` asynchronously from Go's signal runtime.
- `Hold()` reads `ctx.Err()` before each write pass, after each write pass, and blocks on `select { case <-ctx.Done(): case <-timer.C: }` between refreshes.
- `time.Timer` is allocated lazily on the first sleep and reused with `timer.Reset(refresh)`, with `defer timer.Stop()` cleanup.
- No package-level mutable globals or `init()` functions exist (enforced by `gochecknoglobals` and `gochecknoinits` in [`.golangci.yml`](../.golangci.yml)).

## Execution Flow Summary

For step-by-step traces:
- [Startup and Command Dispatch](workflows/startup-and-dispatch.md)
- [Fan Monitoring and Hold Loop](workflows/fan-monitoring-and-hold.md)
