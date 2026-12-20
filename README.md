# it5571-fan

Userspace fan monitor and controller for laptops with an ITE Super I/O Embedded Controller (default: IT5571) via the I2EC window on `/dev/port`. No kernel module required.

Supported hardware is defined in [platforms.yaml](platforms.yaml) and matched against `/sys/class/dmi/id/`. Unmatched boards are refused by default.

## Requirements

- Linux with root access and `/dev/port` enabled (`kernel lockdown = none`)
- Go 1.27+ (for building from source; single runtime dependency: `go.yaml.in/yaml/v4`)

## Build & Install

```bash
go build -o it5571-fan ./cmd/it5571-fan
sudo install -m 755 it5571-fan /usr/local/bin/it5571-fan
sudo install -Dm 644 platforms.yaml /etc/it5571-fan/platforms.yaml
```

Config lookup order (unless `--config` is passed):
1. `platforms.yaml` next to the executable (resolved through symlinks)
2. `/etc/it5571-fan/platforms.yaml`

No environment variables are used for configuration; all options are passed via CLI flags and `platforms.yaml`.

## Usage

```bash
sudo it5571-fan                  # print fan RPM and current PWM
sudo it5571-fan set 128          # hold all fans at 128/255 in the background
sudo it5571-fan set 128 64       # hold fan1=128, fan2=64 in the background
sudo it5571-fan auto             # stop background hold and return to EC auto
sudo it5571-fan set 128 64 10    # hold in foreground for 10 seconds, then exit
sudo it5571-fan set 128 -d 10    # hold all fans at 128 in foreground for 10 seconds
sudo it5571-fan --config custom.yaml --profile my-laptop status
```

Without a duration, `set` detaches into the background (recording its PID in `/run/it5571-fan.pid`); run `sudo it5571-fan auto` to stop it, or pass a duration to run in the foreground and exit automatically. Running `set` again stops any previous hold first. In either case, stopping the hold stops refreshing the duty registers, and the EC resumes automatic thermal control.

Approximate RPMs on IdeaPad Pro 5 14IRH8: `0` = off, `64` ≈ 1900 RPM, `128` ≈ 3600 RPM, `160` ≈ 4300 RPM, `255` ≈ 6000–6200 RPM.

## Adding a platform

Add an entry to `platforms.yaml` (quote numeric DMI strings like `"8300"` in YAML):

```yaml
platforms:
  - name: example-laptop
    match:
      sys_vendor: ACME
      board_name: MB1234
      product_name: "8300"
    sio_port: 0x4E      # optional, default 0x4E
    chip_id: 0x5571     # optional, default 0x5571
    dcr_max: 0x7F       # optional, default 0x7F (1..0xFF)
    tach_num: 2156250   # optional, default 2156250
    refresh_s: 0.01     # optional, default 0.01
    fans:
      - name: cpu       # optional, defaults to fan1, fan2, ...
        dcr: 0x1804
        tach: 0x181E
```

Allowed `match` keys: `sys_vendor`, `product_name`, `product_version`, `board_name`, `board_vendor`, `bios_version`.

For step-by-step instructions to discover and verify registers on a new laptop, see [docs/adding-a-platform.md](docs/adding-a-platform.md).

## Architecture

- `cmd/it5571-fan/main.go`: Thin CLI entrypoint wiring `SIGINT`/`SIGTERM` via `signal.NotifyContext` into `fanctl.Run`.
- `internal/fanctl/config.go`: `PlatformConfig`/`FanConfig` types, strict `yaml.Node`-based loader and schema validator, config path discovery, sysfs DMI reading, and profile resolution.
- `internal/fanctl/port.go`: `Port` interface (`io.ReaderAt`/`io.WriterAt`/`io.Closer`), `/dev/port` opener, and `EC` Super I/O + I2EC register operations including MSB-rollover-safe tachometer reads.
- `internal/fanctl/fan.go`: Round-half-to-even PWM/DCR scaling, strict PWM and duration parsing, status formatting, and context-aware fan hold loop.
- `internal/fanctl/cli.go`: Position-independent flag/subcommand parsing, fan-count-aware set-request validation, and testable `Run` orchestration.

## Development & Tests

```bash
gofmt -l cmd internal
go vet ./...
golangci-lint config verify
golangci-lint run ./...
go test -race -cover ./...
```

Linting uses `golangci-lint` v2 (`.golangci.yml`, pinned to `v2.16.0` in CI) with an explicit allowlist covering correctness, security, concurrency/determinism, complexity, documentation, and test standards.

## Notes

- YAML parsing uses `go.yaml.in/yaml/v4` (YAML 1.2): quote numeric DMI values (e.g. `"8300"`); multi-document files and duplicate mapping keys are rejected.
- PWM/DCR scaling uses round-half-to-even (`math.RoundToEven`).
- During `set`, `SIGINT`/`SIGTERM` wakes the hold loop immediately rather than waiting for the remainder of `refresh_s`.

## Warnings

- IT5571 runs vendor-specific 8051 firmware. Do **not** run on other boards with `--profile` without verifying the `DCR` channels, `CTR` ceiling, and tachometer clock first.
- Manual mode overrides EC thermal protection; low PWM under load can overheat CPU/GPU.
- Userspace `/dev/port` access has no kernel mutex against other tools or drivers (unload `it5571_fan` before using `set`).

## License

GPL-2.0-only
