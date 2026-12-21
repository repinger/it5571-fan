# Configuration

`it5571-fan` does **not** use any environment variables. All runtime configuration comes from:

1. Command-line flags (`--config`, `--profile`, `-d`/`--duration`, `-h`/`--help`).
2. A single-document YAML 1.2 platform definition file (`platforms.yaml`).

## Configuration File Discovery

When `--config PATH` is **not** passed, `FindConfigPath` searches `DefaultConfigPaths()` in order and picks the first existing **regular file** (`info.Mode().IsRegular()`):

1. `<dir-of-resolved-executable>/platforms.yaml` — uses `os.Executable()`, resolved through symlinks via `filepath.EvalSymlinks`.
2. `/etc/it5571-fan/platforms.yaml` (`fanctl.SystemConfigPath`).

If neither exists (or neither is a regular file, e.g. a directory is skipped), execution fails with exit code `1`:
```text
error: no platforms.yaml found (searched: <path1>, <path2>)
```

When `--config PATH` **is** passed, it is used directly without falling back to default paths.

## CLI Flags and Arguments

Flags are position-independent (parsed in a single scan over `os.Args[1:]` before checking positionals).

| Flag | Argument | Effect |
| --- | --- | --- |
| `-h`, `--help` | none | Prints usage to `stderr` and exits with code `2`. |
| `--config` | `PATH` | Uses explicit `platforms.yaml` path. |
| `--profile` | `NAME` | Selects a named profile from `platforms.yaml`, bypassing DMI auto-matching. |
| `-d`, `--duration` | `SECONDS` | Hold duration for `set` (positive finite float). Runs in the foreground and exits to EC auto when elapsed. Rejected for `status`, `auto`, or when combined with a trailing positional duration. |
| `--_worker` | none | Internal flag used when `set` re-execs itself as a detached background worker. |

### Subcommands

| Invocation | Mode | Notes |
| --- | --- | --- |
| `it5571-fan` | `status` | Default when no positional arguments are supplied. |
| `it5571-fan status` | `status` | Rejects extra positionals or `-d`/`--duration` with usage + exit `2`. |
| `it5571-fan auto` | `auto` | Stops any active background hold tracked in `/run/it5571-fan.pid` (verifying `/proc/<pid>/comm`), then prints current fan status. Rejects extra positionals or `-d`/`--duration`. |
| `it5571-fan set <pwm>` | `set` | Stops any previous hold and detaches into the background, applying `<pwm>` (`0..255`) to **all** fans until `auto` (or `SIGTERM`). |
| `it5571-fan set <pwm1> ... <pwmN>` | `set` | Stops any previous hold and detaches into the background, setting each of the `N` fans individually (`N = len(platform.Fans)`). |
| `it5571-fan set <pwm1> ... <pwmN> <seconds>` | `set` | Stops any previous hold, sets all `N` fans in the **foreground** for `<seconds>`, then prints status and exits. |
| `it5571-fan set <pwm> -d <seconds>` | `set` | Stops any previous hold, sets all fans to `<pwm>` in the **foreground** for `<seconds>`. Also works with `N` PWM values. |

> Passing `N+1` positional args to `set` together with `-d`/`--duration` is rejected as a duplicate duration error. For a 1-fan platform, `set <pwm> <seconds>` (2 args) is accepted because `fanCount + 1 == 2`.

## `platforms.yaml` Schema

For discovering and verifying registers on a new laptop, see [Adding a Platform](adding-a-platform.md).

Implemented in [`internal/fanctl/config.go`](../internal/fanctl/config.go). Parsing uses `go.yaml.in/yaml/v4` struct decoding with `KnownFields(true)` and strict `UnmarshalYAML` scalar types:

- Must contain **exactly one** YAML document (empty files and multi-document `---` streams are rejected).
- Duplicate keys and unknown keys are rejected; non-string keys are rejected by `KnownFields(true)` or `allowedDMIKeys()` validation.
- YAML aliases (`&anchor` / `*alias`) are supported natively by `yaml.Decoder`.
- Explicit `null` on optional fields (`sio_port`, `chip_id`, `dcr_max`, `tach_num`, `refresh_s`, fan `name`) falls back to the field default.
- Top-level mapping allows only one key: `platforms` (must be a non-empty sequence).

### Platform Entry Fields

| Key | Required | Type | Range / Rule | Default |
| --- | --- | --- | --- | --- |
| `name` | Yes | string (`!!str`) | Non-empty after trimming whitespace; unique across file. | — |
| `match` | Yes | mapping | Non-empty map of allowed DMI keys to non-empty strings. | — |
| `sio_port` | No | integer (`!!int`) | `0..0xFFFE` (`AddrMax - 1`, because `sio_port + 1` is the data port). | `0x4E` |
| `chip_id` | No | integer (`!!int`) | `0..0xFFFF` (`AddrMax`). | `0x5571` |
| `dcr_max` | No | integer (`!!int`) | `1..0xFF` (`ByteMax`). | `0x7F` |
| `tach_num` | No | integer (`!!int`) | Positive `int64` (`> 0`). | `2156250` |
| `refresh_s` | No | int or float (`!!int`/`!!float`) | Finite number `> 0` (rejects `.nan`, `.inf`, `0`, strings). | `0.01` |
| `fans` | Yes | sequence | Non-empty list of fan entries. | — |

### Allowed `match` Keys (DMI)

Only these six Linux sysfs filenames under `/sys/class/dmi/id/` are permitted:

- `sys_vendor`
- `product_name`
- `product_version`
- `board_name`
- `board_vendor`
- `bios_version`

Values must be quoted strings when they look like numbers in YAML 1.2 (for example `product_name: "8300"`, not `8300`). Matching is exact and case-sensitive against stripped sysfs file contents.

### Fan Entry Fields

| Key | Required | Type | Range / Rule | Default |
| --- | --- | --- | --- | --- |
| `name` | No | string (`!!str`) | Non-empty after trimming whitespace. | `fan1`, `fan2`, ... (1-based index) |
| `dcr` | Yes | integer (`!!int`) | `0..0xFFFF` (`AddrMax`). | — |
| `tach` | Yes | integer (`!!int`) | `0..0xFFFE` (`AddrMax - 1`, because `tach` and `tach + 1` are read). | — |

## Bundled Hardware Profile

From [`platforms.yaml`](../platforms.yaml):

```yaml
platforms:
  - name: lenovo-ideapad-pro-5-14irh8
    match:
      sys_vendor: LENOVO
      board_name: LNVNB161216
      product_name: 83AL
    sio_port: 0x4E
    chip_id: 0x5571
    dcr_max: 0x7F  # values > 0x7f wrap modulo 128
    tach_num: 2156250
    refresh_s: 0.01  # EC overwrites DCR every ~50 ms
    fans:
      - name: fan1
        dcr: 0x1804  # DCR2
        tach: 0x181E  # F1TLRR/MR
      - name: fan2
        dcr: 0x1805  # DCR3
        tach: 0x1820  # F2TLRR/MR
```

> Note on `83AL`: Because it contains letters, YAML 1.2 parses `83AL` as `!!str`. Purely numeric IDs like `8300` parse as `!!int` unless quoted.

## Profile Matching Behavior

`ResolvePlatform` handles profile selection as follows:

1. If `--profile NAME` is set: returns the profile with `profile.Name == NAME`, or fails listing available profile names. Empty `--profile ""` is rejected.
2. Otherwise: reads all allowed DMI keys from `/sys/class/dmi/id/` (skipping unreadable or whitespace-only files).
3. Selects every profile where **all** keys in `profile.Match` exist in the read DMI map with equal stripped string values.
4. Outcomes:
   - **1 match**: returns that profile.
   - **>1 matches**: fails with `multiple profiles match this machine: ...; pass --profile`.
   - **0 matches**: fails with `unsupported platform (DMI: ...); add a profile to platforms.yaml or pass --profile <name>` (shows `<none>` if no DMI fields were readable).

## Runtime Requirements

- Linux on x86/x86_64 with `/dev/port` available and accessible.
- Root privileges (`sudo`) for opening `/dev/port` with `O_RDWR`.
- Kernel lockdown disabled (`kernel lockdown = none`), otherwise opening `/dev/port` fails with permission/operation error.
