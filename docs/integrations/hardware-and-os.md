# Hardware and OS Integrations

`it5571-fan` interacts with two Linux kernel interfaces and one embedded-controller register protocol. It exposes no network API, RPC server, or IPC socket.

## 1. Linux sysfs DMI (`/sys/class/dmi/id`)

Implemented in `ReadDMI` ([`internal/fanctl/config.go:207-239`](../../internal/fanctl/config.go#L207-L239)).

- **Purpose**: Identify the host motherboard/system so only known-safe EC register layouts are used automatically.
- **Containment**: Opens `dmiDir` with `os.OpenRoot(dmiDir)` to prevent symlink traversal or path escape outside the DMI directory.
- **Allowed files**: Only the six keys in `allowedDMIKeys()` are read (`sys_vendor`, `product_name`, `product_version`, `board_name`, `board_vendor`, `bios_version`). Keys are iterated in sorted order for determinism.
- **Error handling**: Missing or unreadable DMI files, or files containing only whitespace, are silently skipped. If `os.OpenRoot` itself fails, an empty map is returned (causing `ResolvePlatform` to fail with `DMI: <none>`).

## 2. Linux x86 I/O Ports (`/dev/port`)

Implemented in `OpenPort` and `EC` ([`internal/fanctl/port.go:34-86`](../../internal/fanctl/port.go#L34-L86)).

- **Device**: `/dev/port` (`DevPortPath`), opened with `os.OpenFile(path, os.O_RDWR, 0)`.
- **Access pattern**: Each x86 I/O port access is performed as a 1-byte `ReadAt` or `WriteAt` at offset `int64(port)`.
- **Short I/O checks**: Both `readByte` and `writeByte` verify `n == 1` and return explicit errors on short transfers.
- **Kernel requirements**:
  - Root privileges (`CAP_SYS_RAWIO` / `sudo`).
  - Kernel lockdown disabled (`kernel lockdown = none`).
  - No kernel mutex coordinates `/dev/port` access between userspace tools and kernel drivers. Unload any conflicting driver (such as `it5571_fan`) before running `set`.

## 3. ITE Super I/O & I2EC Register Protocol

Implemented in [`internal/fanctl/port.go:88-147`](../../internal/fanctl/port.go#L88-L147).

The ITE Super I/O chip exposes an index/data port pair `(sioPort, sioPort+1)` (default `0x4E` / `0x4F`).

### Direct Super I/O Access

| Operation | Steps |
| --- | --- |
| `SIORead(reg)` | `WriteAt([reg], sioPort)` → `ReadAt(buf, sioPort+1)` |
| `SIOWrite(reg, val)` | `WriteAt([reg], sioPort)` → `WriteAt([val], sioPort+1)` |
| `ReadChipID()` | `hi = SIORead(0x20)`, `lo = SIORead(0x21)`, return `(hi << 8) \| lo` |

### Indirect 16-bit EC Access (I2EC Window)

Because Super I/O registers are 8-bit indexed, accessing 16-bit EC addresses (like `0x1804` or `0x181E`) goes through the I2EC bridge registers (`0x2E`/`0x2F`):

```mermaid
flowchart LR
    A["1. Select High Byte<br/>SIOWrite(0x2E, 0x11)<br/>SIOWrite(0x2F, addr >> 8)"]
    B["2. Select Low Byte<br/>SIOWrite(0x2E, 0x10)<br/>SIOWrite(0x2F, addr & 0xFF)"]
    C["3. Select Data Window<br/>SIOWrite(0x2E, 0x12)"]
    D["4a. I2ECRead:<br/>SIORead(0x2F)"]
    E["4b. I2ECWrite:<br/>SIOWrite(0x2F, val)"]

    A --> B --> C
    C --> D
    C --> E
```

Each single EC byte read or write therefore performs 5 Super I/O writes (10 `/dev/port` writes) to select the address, followed by 1 `SIORead` or `SIOWrite` on `SIOI2ECDataReg` (`0x2F`).

### Bundled Lenovo Register Map

From [`platforms.yaml`](../../platforms.yaml) (`lenovo-ideapad-pro-5-14irh8`, chip ID `0x5571`):

| Register | Address | Description |
| --- | --- | --- |
| `DCR2` (`fan1.dcr`) | `0x1804` | Fan 1 duty-cycle register (`0x00..0x7F`; values `> 0x7F` wrap modulo 128). |
| `F1TLRR/MR` (`fan1.tach`) | `0x181E` (LSB), `0x181F` (MSB) | Fan 1 tachometer raw period counter. |
| `DCR3` (`fan2.dcr`) | `0x1805` | Fan 2 duty-cycle register (`0x00..0x7F`). |
| `F2TLRR/MR` (`fan2.tach`) | `0x1820` (LSB), `0x1821` (MSB) | Fan 2 tachometer raw period counter. |

## 4. Rollover-Safe Tachometer Read (`ReadRPM`)

Implemented in [`internal/fanctl/port.go:151-183`](../../internal/fanctl/port.go#L151-L183).

Because the 16-bit tachometer counter updates asynchronously while read one byte at a time over I2EC, a naive `MSB` then `LSB` read can tear across a byte rollover (e.g. `0x0200` → `0x01FF` read as `0x02FF`).

Protocol:
1. Validate `lsbAddr <= 0xFFFE` and `tachNum > 0`.
2. `msb1 = I2ECRead(lsbAddr + 1)`
3. `lsb  = I2ECRead(lsbAddr)`
4. `msb2 = I2ECRead(lsbAddr + 1)`
5. If `msb1 != msb2`, retry once: `lsb = I2ECRead(lsbAddr)`.
6. Combine `raw = (uint16(msb2) << 8) | uint16(lsb)`.
7. If `raw == 0` or `raw == 0xFFFF` (`TachMaxRaw`), return `0` RPM.
8. Otherwise return integer division `tachNum / int64(raw)`.

## Assumptions & Limits

- **No concurrency locking**: Because `it5571-fan` opens `/dev/port` directly, running two instances simultaneously or alongside an EC kernel driver can interleave I2EC address selection (`0x2E`/`0x2F`) and corrupt reads/writes.
- **No automatic EC restore write**: Relies on vendor EC firmware overwriting DCR registers once userspace stops refreshing them. This behavior is verified/noted for the bundled Lenovo profile (`~50 ms` interval in [`platforms.yaml:24`](../../platforms.yaml#L24)); other laptops must be verified before adding a profile.
