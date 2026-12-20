# it5571-fan Documentation

`it5571-fan` is a Linux userspace CLI tool for monitoring and manually controlling laptop fans driven by an ITE Super I/O Embedded Controller (default: `IT5571`) through the I2EC register window on `/dev/port`. No kernel module is required.

Supported hardware is declared in [`platforms.yaml`](../platforms.yaml) and matched strictly against Linux sysfs DMI values under `/sys/class/dmi/id/`. Unmatched boards are refused unless overridden with `--profile`.

## Key Features

- **Hardware-gated access**: Matches exact DMI fields before touching I/O ports, then verifies the 16-bit Super I/O chip ID (`0x20`/`0x21`) before issuing any EC read or write.
- **Zero kernel module dependency**: Communicates directly with the EC via `/dev/port` using the standard `io.ReaderAt` / `io.WriterAt` / `io.Closer` interface.
- **Strict YAML 1.2 schema validation**: Uses `go.yaml.in/yaml/v4` with an explicit `yaml.Node` validator rejecting unknown keys, duplicate keys, multi-document files, unquoted numeric DMI strings, and out-of-range registers.
- **Tachometer rollover safety**: Reads the 16-bit tach register pair using an MSB-LSB-MSB check and retries LSB once if the MSB changed mid-read.
- **Round-half-to-even scaling**: Converts between user-facing PWM (`0..255`) and hardware DCR (`0..dcr_max`) using `math.RoundToEven`.
- **Responsive manual hold loop & clean auto handoff**: Without a duration, `set` detaches into the background (tracked via `/run/it5571-fan.pid`); `auto` stops the active worker with `/proc/<pid>/comm` verification and lets the EC resume automatic thermal control. Timed `set` runs in the foreground and exits automatically.
- **Hardware-free testability**: All external dependencies (`/dev/port`, DMI directory, config lookup paths, PID file, worker spawning, stdout/stderr) are injected through `fanctl.Deps`.

## Major Technologies & Dependencies

| Component | Details |
| --- | --- |
| Language & Module | Go `1.27` (`module it5571-fan` in [`go.mod`](../go.mod)) |
| Runtime dependency | `go.yaml.in/yaml/v4 v4.0.0` (single direct dependency) |
| Static analysis | `golangci-lint` v2 (`.golangci.yml`, CI pinned to `v2.16.0`) |
| OS interfaces | Linux `/dev/port` (x86 I/O ports), `/sys/class/dmi/id/` (sysfs DMI) |
| Packaging | Arch Linux [`PKGBUILD`](../PKGBUILD) |
| License | `GPL-2.0-only` |

## Documentation Map

### Overview & Architecture
- [Project Structure](project-structure.md) — Directory layout, module boundaries, build and packaging files.
- [Architecture](architecture.md) — High-level component design, package responsibilities, dependency direction, and lifecycle diagram.

### Configuration & Development
- [Configuration](configuration.md) — `platforms.yaml` schema, defaults, validation rules, config lookup order, DMI matching, and CLI flags.
- [Adding a Platform](adding-a-platform.md) — Step-by-step hardware discovery and verification guide for new laptops.
- [Development Guide](development-guide.md) — Prerequisites, building, installing, Arch packaging, testing, linting, CI checks, and conventions for extending the codebase.

### Package & Code Reference
- [Package `internal/fanctl`](packages/fanctl.md) — Detailed reference for `config.go`, `port.go`, `fan.go`, `pid.go`, and `cli.go`, including key types, constants, invariants, and test seams.

### Application Workflows
- [Startup and Command Dispatch](workflows/startup-and-dispatch.md) — `main()` signal setup, `ParseArgs`, config discovery, platform resolution, EC verification, and exit codes.
- [Fan Monitoring and Hold Loop](workflows/fan-monitoring-and-hold.md) — Status readout, PWM/DCR scaling, duration/refresh handling, hold-loop concurrency, and EC auto handoff.

### External & Hardware Integrations
- [Hardware and OS Interfaces](integrations/hardware-and-os.md) — Linux `/dev/port`, sysfs DMI containment via `os.Root`, ITE Super I/O & I2EC register protocol, tachometer rollover protocol, and safety constraints.

## Important Safety Warnings

- **Vendor-specific EC firmware**: Do not pass `--profile` on an unlisted laptop without first verifying the board's `DCR` register addresses, `dcr_max` ceiling, and tachometer numerator (`tach_num`).
- **Thermal override**: Manual `set` mode overrides EC automatic fan control. Low PWM under heavy load can overheat CPU/GPU.
- **No cross-process locking**: Userspace `/dev/port` access has no kernel mutex against other tools or drivers (for example, unload any `it5571_fan` kernel module before running `set`).
- **Root & lockdown**: Requires root privileges and Linux kernel lockdown disabled (`none`) so `/dev/port` can be opened read/write.
