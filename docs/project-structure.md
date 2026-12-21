# Project Structure

`it5571-fan` is a single-module Go repository with one thin CLI entrypoint and one internal implementation package.

## Directory Layout

```text
it5571-fan/
├── cmd/
│   └── it5571-fan/
│       └── main.go              # Thin CLI entrypoint; wires SIGINT/SIGTERM into fanctl.Run
├── internal/
│   └── fanctl/
│       ├── cli.go               # Flag/subcommand parsing, set-arg validation, Deps, Run orchestration
│       ├── cli_test.go          # CLI parsing and end-to-end Run tests with fakePort
│       ├── config.go            # YAML schema loader, validator, config lookup, DMI reader, matching
│       ├── config_test.go       # Schema rejection, defaults, alias, DMI, and path discovery tests
│       ├── fan.go               # PWM/DCR scaling, strict parsers, PrintStatus, Hold loop
│       ├── fan_test.go          # Scaling, ParsePWM, PrintStatus, Hold deadline/cancel/race tests
│       ├── pid.go               # PID file read/write/owner-remove and safe SIGTERM stop helpers
│       ├── pid_test.go          # PID file, invalid content, stale cleanup, and comm-mismatch tests
│       ├── port.go              # Port interface, OpenPort, EC Super I/O & I2EC ops, ReadRPM
│       └── port_test.go         # fakePort test double, SIO/I2EC, bounds, rollover, OpenPort tests
├── .github/
│   └── workflows/
│       └── ci.yml               # GitHub Actions CI: format, vet, golangci-lint v2.16.0, test -race, build
├── .gitignore                   # Ignores compiled /it5571-fan binary
├── .golangci.yml                # Strict golangci-lint v2 allowlist and formatter config
├── go.mod                       # Go 1.27 module definition; requires go.yaml.in/yaml/v4 v4.0.0
├── go.sum                       # Module checksums
├── PKGBUILD                     # Arch Linux package build script (pkgver=0.1.0, x86_64)
├── platforms.yaml               # Built-in hardware profiles (lenovo-ideapad-pro-5-14irh8)
├── README.md                    # Top-level project overview and quickstart
└── docs/                        # Technical documentation (this directory)
```

> Note: A pre-built `it5571-fan` binary may exist in the repository root after running `go build -o it5571-fan ./cmd/it5571-fan`; it is excluded from Git by [`.gitignore`](../.gitignore).

## File Roles

| Path | Responsibility |
| --- | --- |
| [`cmd/it5571-fan/main.go`](../cmd/it5571-fan/main.go) | Only `package main` file. Traps `SIGINT`/`SIGTERM`, invokes `fanctl.Run`, cleans up signal context, exits with returned code. |
| [`internal/fanctl/cli.go`](../internal/fanctl/cli.go) | Owns the package doc comment, `ErrHelp`, `CLIOptions`, `Deps`, `Usage`, `ParseArgs`, `ResolveSetRequest`, detached worker spawn, `auto` dispatch, and `Run`. |
| [`internal/fanctl/pid.go`](../internal/fanctl/pid.go) | Defines `DefaultPIDPath` and helpers to read/write/owner-remove the PID file, verify `/proc/<pid>/comm`, and stop an existing hold process via `SIGTERM`. |
| [`internal/fanctl/config.go`](../internal/fanctl/config.go) | Defines `PlatformConfig`, `FanConfig`, hardware defaults, strict YAML struct decoder/validator, `DefaultConfigPaths`, `FindConfigPath`, `ReadDMI`, and `ResolvePlatform`. |
| [`internal/fanctl/port.go`](../internal/fanctl/port.go) | Defines `Port`, `OpenPort`, `EC`, Super I/O & I2EC register constants, `ReadChipID`, `I2ECRead`, `I2ECWrite`, and `ReadRPM`. |
| [`internal/fanctl/fan.go`](../internal/fanctl/fan.go) | Pure conversion/parsing helpers (`PWMToDCR`, `DCRToPWM`, `ParsePWM`, `ParseDuration`), `PrintStatus`, and `Hold`. |
| [`platforms.yaml`](../platforms.yaml) | Ships the default hardware definition for `lenovo-ideapad-pro-5-14irh8`. |
| [`.golangci.yml`](../.golangci.yml) | Enforces correctness, security, concurrency, complexity, doc, and test rules via an explicit linter allowlist. |
| [`.github/workflows/ci.yml`](../.github/workflows/ci.yml) | Runs formatting, `go vet`, `golangci-lint`, `go test -race -v ./...`, and `go build ./cmd/it5571-fan`. |
| [`PKGBUILD`](../PKGBUILD) | Builds a PIE binary with external linking, runs `go test ./...`, and installs binary, config, and README. |

## Dependency Surface

The module intentionally minimizes supply-chain and privilege exposure:

- **One external dependency**: `go.yaml.in/yaml/v4 v4.0.0` (used exclusively by [`internal/fanctl/config.go`](../internal/fanctl/config.go)).
- **Denied packages** (enforced by `depguard` in [`.golangci.yml`](../.golangci.yml)): `unsafe`, `os/exec`, `net`, `net/http`, `crypto/md5`, `crypto/sha1`, `math/rand`, `math/rand/v2`, and `reflect` in production code (`reflect` is allowed in `_test.go` files).
