# Package `internal/fanctl`

`it5571-fan/internal/fanctl` contains the entire implementation of `it5571-fan`, split into five cohesive files by concern.

```mermaid
flowchart LR
    CLI["cli.go<br/>CLI & Run()"]
    PID["pid.go<br/>PID file & SIGTERM"]
    Cfg["config.go<br/>YAML & DMI"]
    Fan["fan.go<br/>PWM/DCR & Hold"]
    Port["port.go<br/>Port & EC"]

    CLI --> Cfg
    CLI --> Fan
    CLI --> PID
    CLI --> Port
    Fan --> Port
    Fan --> Cfg
```

## `config.go` — Configuration, Validation, and DMI Matching

Source: [`internal/fanctl/config.go`](../../internal/fanctl/config.go) | Tests: [`internal/fanctl/config_test.go`](../../internal/fanctl/config_test.go)

### Core Types

- **`FanConfig`**: `{ Name string, DCR uint16, Tach uint16 }` — register layout for one fan channel.
- **`PlatformConfig`**: `{ Name string, Match map[string]string, SIOPort uint16, ChipID uint16, DCRMax uint8, TachNum int64, RefreshS float64, Fans []FanConfig }` — validated hardware profile.

### Exported Constants

| Constant | Value | Meaning |
| --- | --- | --- |
| `DefaultSIOPort` | `0x4E` | Default x86 Super I/O index port. |
| `DefaultChipID` | `0x5571` | Default expected ITE chip ID. |
| `DefaultDCRMax` | `0x7F` | Default maximum duty-cycle register value. |
| `DefaultTachNum` | `2156250` | Default tachometer RPM numerator. |
| `DefaultRefreshS` | `0.01` | Default hold-loop refresh interval (seconds). |
| `ByteMax` | `0xFF` | Max unsigned 8-bit register value. |
| `AddrMax` | `0xFFFF` | Max 16-bit EC address. |
| `TachMaxRaw` | `0xFFFF` | Tachometer sentinel indicating `0 RPM`. |
| `PWMMax` | `255` | Max user-facing PWM duty value. |
| `DMIDir` | `"/sys/class/dmi/id"` | Default Linux sysfs DMI directory. |
| `SystemConfigPath` | `"/etc/it5571-fan/platforms.yaml"` | Fallback system-wide config path. |

### Key Functions

- **`LoadPlatforms(path string) ([]PlatformConfig, error)`**: Reads the file, enforces single-document decoding (`decodeSingleYAML`), decodes into `rawConfigFile`/`rawPlatform`/`rawFan` with `KnownFields(true)`, validates values and bounds, enforces unique platform names, and applies defaults.
- **`DefaultConfigPaths() []string`**: Returns `[<resolved-exe-dir>/platforms.yaml, SystemConfigPath]`.
- **`FindConfigPath(explicit *string, defaults ...string) (string, error)`**: Returns `*explicit` directly if non-nil, or the first candidate where `os.Stat` succeeds and `info.Mode().IsRegular()` is true.
- **`ReadDMI(dmiDir string) map[string]string`**: Opens `dmiDir` via `os.OpenRoot` (symlink/path-escape containment), reads each allowed key with `root.ReadFile`, trims whitespace, and omits missing/empty values.
- **`ResolvePlatform(platforms []PlatformConfig, profileName *string, dmiDir string) (PlatformConfig, error)`**: Matches by explicit name or exact DMI equality; refuses zero matches or ambiguous (>1) matches.

### Validation Types & Helpers

- `strictString`: `UnmarshalYAML` requiring `!!str` (so unquoted numeric DMI values fail) and non-empty after `strings.TrimSpace`.
- `strictInt`: `UnmarshalYAML` requiring `!!int` that decodes into `int64`.
- `strictPositiveFloat`: `UnmarshalYAML` accepting `!!int` or `!!float` that decodes to a finite number `> 0` (reusing `isPositiveFinite`).
- `decodeSingleYAML`: Decodes with `KnownFields(true)` and rejects empty files or trailing YAML documents.
- `intInRange`: Applies optional default when nil and enforces `[lo, hi]` bounds.
- `rawPlatform.build` / `buildMatch` / `buildFans`: Enforce required keys, allowed DMI keys (`allowedDMIKeys()`), non-empty `match`/`fans`, and default fan names (`fan1`, `fan2`, ...).

---

## `port.go` — Super I/O, I2EC Window, and Tachometer Reads

Source: [`internal/fanctl/port.go`](../../internal/fanctl/port.go) | Tests: [`internal/fanctl/port_test.go`](../../internal/fanctl/port_test.go)

### Register Constants

- Super I/O indices: `SIOChipIDHi` (`0x20`), `SIOChipIDLo` (`0x21`), `SIOI2ECAddrReg` (`0x2E`), `SIOI2ECDataReg` (`0x2F`).
- I2EC sub-indices: `I2ECAddrHi` (`0x11`), `I2ECAddrLo` (`0x10`), `I2ECData` (`0x12`).
- Device path: `DevPortPath` (`"/dev/port"`).

### Types & Interface

- **`Port`**: Interface embedding `io.ReaderAt`, `io.WriterAt`, and `io.Closer`.
- **`OpenPort(path string) (Port, error)`**: Opens `path` with `os.OpenFile(path, os.O_RDWR, 0)`.
- **`EC`**: Holds `{ port Port, sioPort uint16 }`. Constructed via **`NewEC(port Port, sioPort uint16) (*EC, error)`**, which rejects `nil` port and `sioPort > AddrMax-1`.

### Methods on `*EC`

- **`SIORead(reg uint8) (uint8, error)`**: Writes `reg` to `sioPort`, reads 1 byte from `sioPort+1`.
- **`SIOWrite(reg, val uint8) error`**: Writes `reg` to `sioPort`, writes `val` to `sioPort+1`.
- **`ReadChipID() (uint16, error)`**: Reads `SIOChipIDHi` and `SIOChipIDLo`, returns `(hi << 8) | lo`.
- **`I2ECRead(addr uint16) (uint8, error)`**: Selects `addr` via `i2ecSelect`, reads `SIOI2ECDataReg`.
- **`I2ECWrite(addr uint16, val uint8) error`**: Selects `addr` via `i2ecSelect`, writes `val` to `SIOI2ECDataReg`.
- **`ReadRPM(lsbAddr uint16, tachNum int64) (int64, error)`**: Validates `lsbAddr <= AddrMax-1` and `tachNum > 0`. Reads MSB (`lsbAddr+1`), LSB (`lsbAddr`), MSB again; if `msb1 != msb2`, re-reads LSB once. Returns `0` for raw `0x0000` or `0xFFFF`, otherwise `tachNum / int64(raw)`.

Internal `readByte` and `writeByte` also detect short reads/writes (`n != 1`) and return explicit errors.

---

## `fan.go` — PWM/DCR Scaling, Parsing, Status, and Hold Loop

Source: [`internal/fanctl/fan.go`](../../internal/fanctl/fan.go) | Tests: [`internal/fanctl/fan_test.go`](../../internal/fanctl/fan_test.go)

### Key Functions

- **`PWMToDCR(pwm, dcrMax uint8) uint8`**: `uint8(math.RoundToEven(float64(pwm) * float64(dcrMax) / float64(PWMMax)))`.
- **`DCRToPWM(dcr, dcrMax uint8) uint8`**: Returns `0` if `dcrMax == 0`; clamps `dcr` to `dcrMax`, then scales to `0..255` via `math.RoundToEven`.
- **`ParsePWM(arg string) (uint8, error)`**: Strict ASCII digit check (allows optional leading `-` so `-0` parses to `0` and `-1` reports range error; rejects `+50`, whitespace, underscores, non-ASCII digits like `١٢٨`, and values outside `0..255`).
- **`ParseDuration(arg string) (float64, error)`**: Parses via `strconv.ParseFloat(arg, 64)` and rejects `NaN`, `±Inf`, and values `<= 0`.
- **`PrintStatus(out io.Writer, ec *EC, platform PlatformConfig) error`**: For each fan, reads DCR (`I2ECRead`) and RPM (`ReadRPM`), converts DCR to PWM, and writes:
  ```text
  <name>: %4d RPM  pwm=%3d/255  (dcr=0x%02x)
  ```
- **`Hold(ctx context.Context, out io.Writer, ec *EC, platform PlatformConfig, pwms []uint8, duration *float64) error`**: Validates arguments (`len(pwms) == len(platform.Fans)`, finite positive `RefreshS` and optional `duration`), prints the hold header, repeatedly writes DCRs and waits on `ctx.Done()` or a reused `time.Timer`, and finishes with `PrintStatus`.

---

## `pid.go` — PID File Tracking and Safe Stop Helpers

Source: [`internal/fanctl/pid.go`](../../internal/fanctl/pid.go) | Tests: [`internal/fanctl/pid_test.go`](../../internal/fanctl/pid_test.go)

### Exported Constant

- **`DefaultPIDPath`**: `"/run/it5571-fan.pid"` — default PID file path for the detached background hold worker (written with mode `0o600`).

### Internal Helpers

- **`readPID(path string) (int, error)`**: Returns `0, nil` if the file does not exist; parses a positive integer PID otherwise.
- **`writePID(path string, pid int) error`**: Writes `<pid>\n` with mode `0o600`.
- **`removePIDIfOwner(path string, ownerPID int)`**: Removes `path` only if it still contains `ownerPID`.
- **`stopExistingHold(path, expectedComm string, timeout time.Duration) (int, error)`**: Verifies `/proc/<pid>/comm` matches `expectedComm` (`"it5571-fan"` by default) before sending `SIGTERM`, polls every `50ms` up to `timeout` (`2s` default), cleans up stale files, and removes the PID file on exit.

---

## `cli.go` — Argument Parsing, Dependency Injection, and `Run`

Source: [`internal/fanctl/cli.go`](../../internal/fanctl/cli.go) | Tests: [`internal/fanctl/cli_test.go`](../../internal/fanctl/cli_test.go)

### Types & Sentinel

- **`ErrHelp`**: Returned by `ParseArgs` for `-h`/`--help` or invalid subcommands; `Run` prints `Usage` to `stderr` and returns exit code `2`.
- **`CLIOptions`**: `{ ConfigPath *string, ProfileName *string, RawSetArgs []string, Duration *float64, Auto bool, Worker bool }`.
- **`Deps`**: `{ OpenPort func(string) (Port, error), SpawnWorker func([]string) (int, error), DMIDir string, ConfigPaths []string, PIDFile string, Stdout io.Writer, Stderr io.Writer }`. Zero values resolve to real OS defaults in `resolveDeps` / `Run`.

### Key Functions

- **`Usage(w io.Writer)`**: Writes CLI usage summary to `w`.
- **`ParseArgs(args []string) (CLIOptions, error)`**: Position-independent flag parsing (including internal `--_worker`) followed by subcommand validation (`status` default or `auto` with no extra args or duration; `set` with ≥1 positional args).
- **`ResolveSetRequest(rawArgs []string, duration *float64, fanCount int) ([]uint8, *float64, error)`**: Expands 1 PWM to all fans, validates `fanCount` PWMs, or parses `fanCount` PWMs plus a trailing positional duration when `-d`/`--duration` was not already passed.
- **`Run(ctx context.Context, args []string, deps Deps) int`**: Orchestrates the full CLI lifecycle (`status`, `auto`, detached `set`, foreground timed `set`, and `--_worker`) and returns exit code `0`, `1`, or `2`.

### Test Double (`port_test.go`)

[`port_test.go`](../../internal/fanctl/port_test.go#L18-L100) defines `fakePort`, an in-memory Super I/O + I2EC emulator supporting:
- Register storage for `sioRegs` and `ecRegs`.
- Per-address `readQueue` for deterministic MSB-rollover simulation.
- Operation recording (`ops []portOp`).
- Fault injection hooks (`writeFn`, `readFn`, `onWrite`, `closeErr`).
