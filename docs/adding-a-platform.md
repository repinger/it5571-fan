# Adding a Platform

Step-by-step guide to discovering, verifying, and adding a new laptop profile to [`platforms.yaml`](../platforms.yaml).

> **Safety warning**: ITE Super I/O chips run vendor-specific 8051 firmware. Writing unknown EC registers can misconfigure power, battery, or thermal control. Start with read-only probes, watch CPU/GPU temperatures during every write test, and do not keep manual fan overrides active unattended.

## 1. Prerequisites

- Linux on x86/x86_64 with root access.
- Kernel lockdown disabled (`none`):
  ```bash
  cat /sys/kernel/security/lockdown
  ```
  Must show `[none]`. Otherwise `/dev/port` cannot be opened read/write.
- No competing EC fan driver or tool running (for example, unload `it5571_fan` if loaded).

## 2. Collect DMI Identifiers

`it5571-fan` matches profiles against exact, stripped values from `/sys/class/dmi/id/` using these six keys:

```bash
for k in sys_vendor product_name product_version board_name board_vendor bios_version; do
  printf '%s: %s\n' "$k" "$(cat "/sys/class/dmi/id/$k" 2>/dev/null)"
done
```

Pick enough keys to uniquely identify the model without tying it to a single BIOS revision unless the EC register map actually changed across BIOS versions (usually `sys_vendor`, `board_name`, and `product_name`).

> **YAML 1.2 note**: Quote purely numeric values such as `product_name: "8300"`. Unquoted numbers are rejected as `!!int`.

## 3. Check `sio_port` and `chip_id`

Default Super I/O port pair is `0x4E`/`0x4F` (some boards use `0x2E`/`0x2F`). Chip ID lives at Super I/O registers `0x20` (high byte) and `0x21` (low byte).

Run a read-only probe as root to read the chip ID on both ports:

```bash
sudo python3 - <<'EOF'
import os

with open("/dev/port", "r+b", buffering=0) as f:
    for sio in (0x4E, 0x2E):
        def sio_read(reg):
            f.seek(sio)
            f.write(bytes([reg]))
            f.seek(sio + 1)
            return f.read(1)[0]
        cid = (sio_read(0x20) << 8) | sio_read(0x21)
        print(f"sio_port=0x{sio:02X} chip_id=0x{cid:04X}")
EOF
```

Use the `sio_port` that returns an ITE chip ID (e.g. `0x5571` rather than `0xFFFF` or `0x0000`).

## 4. Identify Fan `dcr` and `tach` Registers

`it5571-fan` accesses 16-bit EC registers through the I2EC window on the Super I/O chip (`0x2E` index / `0x2F` data):
- Select `0x11` = address high byte
- Select `0x10` = address low byte
- Select `0x12` = data read/write

On the bundled Lenovo IT5571 profile (`lenovo-ideapad-pro-5-14irh8`), fan registers sit in `0x1800..0x182F`:
- `fan1`: `dcr: 0x1804` (`DCR2`), `tach: 0x181E` (`F1TLRR` LSB, `0x181F` MSB)
- `fan2`: `dcr: 0x1805` (`DCR3`), `tach: 0x1820` (`F2TLRR` LSB, `0x1821` MSB)

Dump the PWM/tach range while the laptop is idle, then again under light CPU load when the fans visibly spin up:

```bash
sudo python3 - <<'EOF'
import os

SIO_PORT = 0x4E  # update from step 3

with open("/dev/port", "r+b", buffering=0) as f:
    def sio_write(reg, val):
        f.seek(SIO_PORT); f.write(bytes([reg]))
        f.seek(SIO_PORT + 1); f.write(bytes([val]))

    def sio_read(reg):
        f.seek(SIO_PORT); f.write(bytes([reg]))
        f.seek(SIO_PORT + 1); return f.read(1)[0]

    def i2ec_read(addr):
        sio_write(0x2E, 0x11); sio_write(0x2F, (addr >> 8) & 0xFF)
        sio_write(0x2E, 0x10); sio_write(0x2F, addr & 0xFF)
        sio_write(0x2E, 0x12)
        return sio_read(0x2F)

    for base in range(0x1800, 0x1830, 8):
        vals = " ".join(f"{i2ec_read(base + i):02X}" for i in range(8))
        print(f"0x{base:04X}: {vals}")
EOF
```

Compare the idle and loaded dumps (and cross-check with your chip's datasheet or existing Linux EC docs if available):
- **`dcr`**: bytes that increase monotonically as fan speed rises.
- **`tach`**: 16-bit little-endian `(LSB, MSB)` pairs that *decrease* as fan speed rises (period counters). `0x0000` or `0xFFFF` means stopped/invalid. Record the **LSB** address as `tach` (`it5571-fan` reads `tach` and `tach + 1`).

## 5. Determine `dcr_max`, `tach_num`, and `refresh_s`

Use the defaults first only if they match your measurements:
- `dcr_max` (default `0x7F`, range `1..0xFF`): Highest raw DCR byte before speed plateaus or wraps. On the bundled Lenovo profile, values above `0x7F` wrap modulo 128.
- `tach_num` (default `2156250`, positive `int64`): Numerator in `RPM = tach_num / raw_tach`. For a known fan RPM and observed `raw = (msb << 8) | lsb`, check `raw * known_rpm`. Keep `2156250` if it yields plausible RPMs (~1500–6500 RPM across idle to full speed).
- `refresh_s` (default `0.01`, positive float in seconds): How often `it5571-fan` rewrites `dcr` during manual hold. It must be shorter than the interval at which the EC firmware overwrites `dcr` back to its automatic value (~50 ms on the bundled Lenovo profile).

Verify EC reclaim behavior **before** adding a profile:
- Write a single safe mid-range value (e.g. half of `dcr_max`) to the candidate `dcr` once, then poll that register every `5 ms` for `0.5 s` without writing again.
- Confirm the EC restores its own value automatically. `it5571-fan` does **not** write a restore value on exit; it relies on the EC reclaiming `dcr`.
- Set `refresh_s` comfortably below the measured reclaim interval (for example, `0.01` for a ~50 ms reclaim interval).

## 6. Add the Profile to `platforms.yaml`

Append your entry under `platforms:` in [`platforms.yaml`](../platforms.yaml):

```yaml
  - name: vendor-model-name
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
      - name: fan1      # optional, defaults to fan1, fan2, ...
        dcr: 0x1804
        tach: 0x181E
      - name: fan2
        dcr: 0x1805
        tach: 0x1820
```

See [Configuration](configuration.md#platformsyaml-schema) for full schema validation rules.

## 7. Verify End-to-End

1. Read-only status check using your local file (verifies YAML schema, DMI match, `chip_id`, and RPM readout without writing EC registers):
   ```bash
   sudo ./it5571-fan --config ./platforms.yaml status
   ```
2. Short foreground hold test at a safe medium speed (automatically exits and lets EC reclaim):
   ```bash
   sudo ./it5571-fan --config ./platforms.yaml set 128 5
   ```
   Confirm the fans respond audibly and RPM matches expectations, then confirm status returns to automatic control after exit.
3. Optional per-fan check on multi-fan laptops (confirm `fan1` and `fan2` order matches physical fans):
   ```bash
   sudo ./it5571-fan --config ./platforms.yaml set 160 64 5
   ```
4. If contributing the profile back, run the repository checks:
   ```bash
   go test -race -cover ./...
   ```
