// SPDX-License-Identifier: GPL-2.0-only

package fanctl

import (
	"context"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// PWMToDCR scales PWM (0..255) to an EC duty register value (0..dcrMax)
// using round-half-to-even to match Python 3's round().
func PWMToDCR(pwm, dcrMax uint8) uint8 {
	return uint8(math.RoundToEven(float64(pwm) * float64(dcrMax) / float64(PWMMax)))
}

// DCRToPWM scales an EC duty register value (clamped to dcrMax) to PWM (0..255)
// using round-half-to-even to match Python 3's round().
func DCRToPWM(dcr, dcrMax uint8) uint8 {
	if dcrMax == 0 {
		return 0
	}
	clamped := min(dcr, dcrMax)
	return uint8(math.RoundToEven(float64(clamped) * float64(PWMMax) / float64(dcrMax)))
}

// ParsePWM parses and validates an ASCII integer PWM argument in 0..255.
func ParsePWM(arg string) (uint8, error) {
	digits := strings.TrimPrefix(arg, "-")
	if digits == "" {
		return 0, fmt.Errorf("PWM must be an integer 0..%d, got %q", PWMMax, arg)
	}
	for i := range len(digits) {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, fmt.Errorf("PWM must be an integer 0..%d, got %q", PWMMax, arg)
		}
	}
	val, err := strconv.Atoi(arg)
	if err != nil || val < 0 || val > PWMMax {
		if err != nil {
			return 0, fmt.Errorf("PWM must be 0..%d, got %s", PWMMax, arg)
		}
		return 0, fmt.Errorf("PWM must be 0..%d, got %d", PWMMax, val)
	}
	return uint8(val), nil
}

func isPositiveFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

// ParseDuration parses and validates a positive finite duration in seconds.
func ParseDuration(arg string) (float64, error) {
	duration, err := strconv.ParseFloat(arg, 64)
	if err != nil || !isPositiveFinite(duration) {
		return 0, fmt.Errorf("seconds must be a finite number > 0")
	}
	return duration, nil
}

func secondsToDuration(s float64) time.Duration {
	ns := s * float64(time.Second)
	if ns >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return time.Duration(math.Ceil(ns))
}

// PrintStatus prints RPM, PWM, and raw DCR for all fans on the platform.
func PrintStatus(out io.Writer, ec *EC, platform PlatformConfig) error {
	for _, fan := range platform.Fans {
		dcr, err := ec.I2ECRead(fan.DCR)
		if err != nil {
			return err
		}
		rpm, err := ec.ReadRPM(fan.Tach, platform.TachNum)
		if err != nil {
			return err
		}
		pwm := DCRToPWM(dcr, platform.DCRMax)
		if _, err := fmt.Fprintf(out, "%s: %4d RPM  pwm=%3d/255  (dcr=0x%02x)\n", fan.Name, rpm, pwm, dcr); err != nil {
			return err
		}
	}
	return nil
}

func prepareHoldTargets(pwms []uint8, dcrMax uint8) (dcrs []uint8, header string) {
	dcrs = make([]uint8, len(pwms))
	pwmParts := make([]string, len(pwms))
	dcrParts := make([]string, len(pwms))
	for i, pwm := range pwms {
		dcrs[i] = PWMToDCR(pwm, dcrMax)
		pwmParts[i] = strconv.Itoa(int(pwm))
		dcrParts[i] = fmt.Sprintf("0x%02x", dcrs[i])
	}
	header = fmt.Sprintf(
		"Holding pwm=%s (dcr=%s); Ctrl+C to return to EC auto\n",
		strings.Join(pwmParts, "/"),
		strings.Join(dcrParts, "/"),
	)
	return dcrs, header
}

func writeFanDCRs(ec *EC, fans []FanConfig, dcrs []uint8) error {
	for i, fan := range fans {
		if err := ec.I2ECWrite(fan.DCR, dcrs[i]); err != nil {
			return err
		}
	}
	return nil
}

func validateHoldArgs(platform PlatformConfig, pwms []uint8, duration *float64) error {
	if len(pwms) != len(platform.Fans) {
		return fmt.Errorf("expected %d PWM value(s), got %d", len(platform.Fans), len(pwms))
	}
	if !isPositiveFinite(platform.RefreshS) {
		return fmt.Errorf("refresh_s must be a finite number > 0")
	}
	if duration != nil && !isPositiveFinite(*duration) {
		return fmt.Errorf("seconds must be a finite number > 0")
	}
	return nil
}

// Hold continuously refreshes EC fan duty registers until ctx is cancelled
// or duration (if non-nil) elapses, then prints the final fan status.
func Hold(
	ctx context.Context,
	out io.Writer,
	ec *EC,
	platform PlatformConfig,
	pwms []uint8,
	duration *float64,
) error {
	if err := validateHoldArgs(platform, pwms, duration); err != nil {
		return err
	}

	dcrs, header := prepareHoldTargets(pwms, platform.DCRMax)
	if _, err := io.WriteString(out, header); err != nil {
		return err
	}

	var deadline time.Time
	hasDeadline := duration != nil
	if hasDeadline {
		deadline = time.Now().Add(secondsToDuration(*duration))
	}

	refresh := secondsToDuration(platform.RefreshS)
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	for ctx.Err() == nil {
		if err := writeFanDCRs(ec, platform.Fans, dcrs); err != nil {
			return err
		}
		if (hasDeadline && !time.Now().Before(deadline)) || ctx.Err() != nil {
			break
		}
		if timer == nil {
			timer = time.NewTimer(refresh)
		} else {
			timer.Reset(refresh)
		}
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	}

	return PrintStatus(out, ec, platform)
}
