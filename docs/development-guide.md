# Development Guide

## Prerequisites

- **Go**: `1.27+` (declared in [`go.mod`](../go.mod); CI reads `go-version-file: go.mod`).
- **golangci-lint**: `v2.16.0` (matches [`.github/workflows/ci.yml`](../.github/workflows/ci.yml) and [`.golangci.yml`](../.golangci.yml)).
- **Hardware (optional for development)**: All unit tests use `fakePort` and temporary DMI/config directories, so development and testing do **not** require root privileges, `/dev/port`, or an ITE EC.

## Build and Install

From the repository root:

```bash
go build -o it5571-fan ./cmd/it5571-fan
sudo install -m 755 it5571-fan /usr/local/bin/it5571-fan
sudo install -Dm 644 platforms.yaml /etc/it5571-fan/platforms.yaml
```

The compiled binary `/it5571-fan` is listed in [`.gitignore`](../.gitignore).

### Arch Linux Package (`PKGBUILD`)

[`PKGBUILD`](../PKGBUILD) builds and packages `it5571-fan` (`pkgver=0.1.0`, `arch=('x86_64')`, `license=('GPL-2.0-only')`):

- `build()`: Compiles `./cmd/it5571-fan` with `GOFLAGS="-buildmode=pie -trimpath -ldflags=-linkmode=external -mod=readonly -modcacherw"` and system `CGO_*` flags.
- `check()`: Runs `go test ./...`.
- `package()`: Installs:
  - `/usr/bin/it5571-fan` (`0755`)
  - `/etc/it5571-fan/platforms.yaml` (`0644`, tracked in `backup=`)
  - `/usr/share/doc/it5571-fan/README.md` (`0644`)

## Verification Commands

These match the checks in [`README.md`](../README.md) and [`.github/workflows/ci.yml`](../.github/workflows/ci.yml):

```bash
gofmt -l cmd internal
go vet ./...
golangci-lint config verify
golangci-lint run ./...
go test -race -cover ./...
go build ./cmd/it5571-fan
```

CI runs `go test -race -v ./...` and requires `gofmt -l cmd internal` to produce empty output.

## Linting & Code Conventions

[`.golangci.yml`](../.golangci.yml) configures `golangci-lint` v2 with `default: none` and an explicit allowlist of linters. Key rules to follow when writing code:

- **SPDX header**: Every Go file must start with `// SPDX-License-Identifier: GPL-2.0-only` (enforced by `goheader`).
- **Doc comments**: Exported declarations require complete Go doc comments ending with a period (`godoclint`, `godot`, `revive`).
- **No globals / no `init()`**: Avoid package-level mutable variables and `init()` functions (`gochecknoglobals`, `gochecknoinits`).
- **Restricted imports (`depguard`)**:
  - Forbidden everywhere: `unsafe`, `os/exec`, `net`, `net/http`, `crypto/md5`, `crypto/sha1`, `math/rand`, `math/rand/v2`.
  - Forbidden in production code (`!$test`): `reflect`.
- **Complexity & length budgets** (production code):
  - `cyclop`: max cyclomatic complexity `15`.
  - `gocognit`: min complexity `18`.
  - `nestif`: min complexity `4`.
  - `funlen`: max `90` lines / `60` statements (ignoring comments).
- **Error handling**: All errors, type assertions, and blank-identifier assignments are checked (`errcheck` with `disable-default-exclusions: true`).
- **`nolint` directives**: Must specify the linter name, include an explanation, and not be unused (`nolintlint`).
- **Formatters**: `gofmt`, `gofumpt` (`module-path: it5571-fan`), and `goimports` (`local-prefixes: it5571-fan`).
- **Test standards**: Use `t.Context()`, `t.TempDir()`, and `t.Helper()` (`usetesting`, `thelper`, `tparallel`). `_test.go` files are excluded from `cyclop`, `funlen`, `gocognit`, `goconst`, `godoclint`, `nestif`, and `gosec`.

## Adding or Modifying Components

### Adding a Laptop Platform Profile

1. Identify your board's DMI strings from `/sys/class/dmi/id/`:
   - `sys_vendor`, `product_name`, `product_version`, `board_name`, `board_vendor`, `bios_version`.
2. Verify hardware parameters before writing to any register:
   - Super I/O port (`sio_port`, default `0x4E`).
   - Expected chip ID (`chip_id`, default `0x5571`).
   - Duty-cycle register ceiling (`dcr_max`, default `0x7F`).
   - Tachometer clock numerator (`tach_num`, default `2156250`).
   - EC refresh interval (`refresh_s`, default `0.01`).
   - Per-fan `dcr` and `tach` (LSB address; MSB is `tach + 1`).
3. Append the entry to [`platforms.yaml`](../platforms.yaml) (quote numeric DMI values like `"8300"`).
4. Run `go test -race ./...` — `TestRepoPlatformsYAMLLoadsAndMatchesLenovo` in [`config_test.go`](../internal/fanctl/config_test.go#L49-L75) loads the repo's `platforms.yaml` and asserts `len(platforms) == 1`; update that assertion if adding a shipped platform.

### Extending CLI or Hardware Logic

- **New CLI flag**: Add a case in `parseFlag` in [`cli.go`](../internal/fanctl/cli.go), update `Usage`, and add cases in [`cli_test.go`](../internal/fanctl/cli_test.go).
- **New `platforms.yaml` field**: Add the field with a `yaml:"..."` tag to `rawPlatform` or `rawFan` in [`config.go`](../internal/fanctl/config.go#L129-L144) (using `strictString`, `strictInt`, or `strictPositiveFloat`), add a field on `PlatformConfig`/`FanConfig`, validate/default it in `rawPlatform.build` or `buildFans` (using `intInRange` for integers), update [`platforms.yaml`](../platforms.yaml) docs, and add valid/invalid schema tests in [`config_test.go`](../internal/fanctl/config_test.go).
- **New EC operation**: Add a method on `*EC` in [`port.go`](../internal/fanctl/port.go) built on `SIORead`/`SIOWrite` or `I2ECRead`/`I2ECWrite`, and test with `fakePort` in [`port_test.go`](../internal/fanctl/port_test.go).
- **New external dependency**: Add a field to `Deps` in [`cli.go`](../internal/fanctl/cli.go) and default it in `resolveDeps` (or `Run`) so tests stay hardware-free.
