# Workflow: Fan Monitoring and Hold Loop

This workflow documents the two runtime modes after chip ID verification succeeds: `status` (`PrintStatus`) and `set` (`Hold`).

Sources: [`internal/fanctl/fan.go`](../../internal/fanctl/fan.go), [`internal/fanctl/port.go`](../../internal/fanctl/port.go).

## Status Readout (`PrintStatus`)

For each fan in `platform.Fans` (in YAML declaration order):

1. Read the current duty-cycle register via `ec.I2ECRead(fan.DCR)`.
2. Read the tachometer register pair via `ec.ReadRPM(fan.Tach, platform.TachNum)`.
3. Convert the raw DCR byte to user-facing PWM (`0..255`) using `DCRToPWM(dcr, platform.DCRMax)`.
4. Write one formatted line to `out`:

```text
fan1: 4211 RPM  pwm=129/255  (dcr=0x40)
fan2: 2105 RPM  pwm= 64/255  (dcr=0x20)
```

If any I2EC read, RPM read, or write to `out` fails, `PrintStatus` returns that error immediately.

## PWM ↔ DCR Scaling

Both conversions use round-half-to-even (`math.RoundToEven`, matching Python 3's `round()`):

- **Write path (`PWMToDCR`)**:
  ```text
  dcr = round_to_even(pwm * dcrMax / 255)
  ```
- **Read path (`DCRToPWM`)**:
  ```text
  if dcrMax == 0: return 0
  clamped = min(dcr, dcrMax)
  pwm = round_to_even(clamped * 255 / dcrMax)
  ```

Example with `dcrMax = 0x7F` (`127`):
- `pwm = 0` → `dcr = 0x00`
- `pwm = 128` → `dcr = 64` (`0x40`); reading `0x40` back gives `pwm = 129`
- `pwm = 255` → `dcr = 0x7F` (`127`)

Example banker's rounding case verified by [`fan_test.go:42-45`](../../internal/fanctl/fan_test.go#L42-L45):
- `DCRToPWM(1, 6)`: `1 * 255 / 6 = 42.5` → rounds to even `42`.

## Manual Hold Loop (`Hold`)

On platforms like the bundled Lenovo IdeaPad Pro 5 14IRH8, the EC firmware overwrites DCR registers approximately every `50 ms` ([`platforms.yaml:24`](../../platforms.yaml#L24)). Holding a manual fan speed therefore requires repeatedly writing the target DCR values faster than the EC firmware reclaims them (default `refresh_s: 0.01`, i.e., `10 ms`).

### Flowchart

```mermaid
flowchart TD
    Start["Hold(ctx, out, ec, platform, pwms, duration)"]
    Validate["validateHoldArgs()<br/>len(pwms) == len(Fans), finite positive refresh_s & duration"]
    Header["prepareHoldTargets() & write header:<br/>Holding pwm=... (dcr=...); Ctrl+C to return to EC auto"]
    Deadline["If duration != nil:<br/>deadline = time.Now().Add(secondsToDuration(*duration))"]
    LoopCheck{"ctx.Err() == nil?"}
    Write["writeFanDCRs(ec, platform.Fans, dcrs)"]
    PostCheck{"(hasDeadline && !time.Now().Before(deadline))<br/>|| ctx.Err() != nil?"}
    Timer["Create or Reset reused time.Timer(refresh)"]
    Wait{"select:<br/>ctx.Done() or timer.C"}
    Final["defer timer.Stop()<br/>PrintStatus(out, ec, platform)"]

    Start --> Validate --> Header --> Deadline --> LoopCheck
    LoopCheck -- yes --> Write
    LoopCheck -- no --> Final
    Write --> PostCheck
    PostCheck -- yes --> Final
    PostCheck -- no --> Timer --> Wait
    Wait --> LoopCheck
```

### Timing and Responsiveness Details

- **First write happens immediately**: The loop writes all fan DCRs before waiting on `timer.C`.
- **Deadline overflow clamping (`secondsToDuration`)**: Converts float seconds to `time.Duration` using `math.Ceil(s * float64(time.Second))`, clamping values `>= float64(math.MaxInt64)` to `math.MaxInt64`.
- **Immediate wakeup on cancel**: Between refreshes, `select` waits on both `<-ctx.Done()` and `<-timer.C`, so `SIGINT`/`SIGTERM` breaks out immediately without waiting for `refresh_s` to finish.
- **Cancel during write**: If `ctx` is cancelled while `writeFanDCRs` is executing, the current pass finishes writing all fans, `PostCheck` sees `ctx.Err() != nil`, and the loop exits without creating/resetting the timer.
- **Timer reuse**: Allocates `time.NewTimer(refresh)` once on the first sleep and calls `timer.Reset(refresh)` on subsequent iterations; `defer timer.Stop()` ensures cleanup on exit.
- **Returning control to EC**: When `Hold` exits (due to `auto`/`SIGTERM`, `SIGINT`, or duration expiry), it does **not** write a special "auto mode" register. It simply stops refreshing the DCR registers (and the detached `--_worker` removes `/run/it5571-fan.pid` if it still owns it), then calls `PrintStatus` to report the final state; the EC firmware automatically resumes thermal control on its next internal cycle.
- **Detached background mode**: Calling `set` without a duration re-execs the binary with `--_worker` and `Setsid: true`, recording the child PID in `/run/it5571-fan.pid`. Calling `auto` sends `SIGTERM` after verifying `/proc/<pid>/comm`, waits for exit (up to `2s`), removes the PID file, and prints current status. Calling `set` again stops any existing hold before starting the new one.
- **Error propagation**: Any write error in `writeFanDCRs` exits immediately and returns that error without calling `PrintStatus`.

## Approximate Hardware Reference

From [`README.md:39`](../../README.md#L39) for the bundled IdeaPad Pro 5 14IRH8:

| PWM | Approximate RPM |
| --- | --- |
| `0` | Off |
| `64` | ~1900 RPM |
| `128` | ~3600 RPM |
| `160` | ~4300 RPM |
| `255` | ~6000–6200 RPM |
