// SPDX-License-Identifier: GPL-2.0-only

package fanctl

import (
	"bytes"
	"context"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestPWMToDCRBoundsAndRounding(t *testing.T) {
	if got := PWMToDCR(0, DefaultDCRMax); got != 0 {
		t.Fatalf("got %d", got)
	}
	if got := PWMToDCR(255, DefaultDCRMax); got != 0x7F {
		t.Fatalf("got %d", got)
	}
	if got := PWMToDCR(128, DefaultDCRMax); got != 64 {
		t.Fatalf("got %d", got)
	}
	if got := PWMToDCR(255, 0xFF); got != 0xFF {
		t.Fatalf("got %d", got)
	}
}

func TestDCRToPWMClampsAndUsesRoundToEven(t *testing.T) {
	if got := DCRToPWM(0, DefaultDCRMax); got != 0 {
		t.Fatalf("got %d", got)
	}
	if got := DCRToPWM(0x7F, DefaultDCRMax); got != 255 {
		t.Fatalf("got %d", got)
	}
	if got := DCRToPWM(0xFF, DefaultDCRMax); got != 255 {
		t.Fatalf("got %d", got)
	}
	if got := DCRToPWM(128, 0xFF); got != 128 {
		t.Fatalf("got %d", got)
	}
	// 1 * 255 / 6 = 42.5 -> Python round(42.5) == 42 (banker's rounding).
	if got := DCRToPWM(1, 6); got != 42 {
		t.Fatalf("expected round-half-to-even 42, got %d", got)
	}
	if got := DCRToPWM(1, 0); got != 0 {
		t.Fatalf("expected 0 for dcrMax=0, got %d", got)
	}
}

func TestParsePWMValidAndInvalid(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want uint8
	}{
		{"0", 0},
		{"-0", 0},
		{"255", 255},
	} {
		got, err := ParsePWM(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ParsePWM(%q) = %d, %v; want %d", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "-", "--1", "-1", "256", "abc", "1_0", "١٢٨", " 128 ", "+50", "999999999999999999999999"} {
		if _, err := ParsePWM(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestPrintStatusFormat(t *testing.T) {
	platform := makePlatform(0x4E)
	fp := newFakePort(0x4E)
	fp.ecRegs[0x1804] = 0x40
	fp.ecRegs[0x181E] = 0x00
	fp.ecRegs[0x181F] = 0x02
	fp.ecRegs[0x1805] = 0x00
	fp.ecRegs[0x1820] = 0xFF
	fp.ecRegs[0x1821] = 0xFF
	ec := mustNewEC(t, fp, 0x4E)

	var buf bytes.Buffer
	if err := PrintStatus(&buf, ec, platform); err != nil {
		t.Fatalf("PrintStatus: %v", err)
	}
	want := "fan1: 4211 RPM  pwm=129/255  (dcr=0x40)\nfan2:    0 RPM  pwm=  0/255  (dcr=0x00)\n"
	if buf.String() != want {
		t.Fatalf("got:\n%q\nwant:\n%q", buf.String(), want)
	}
}

func TestHoldRespectsDeadlineAndCancel(t *testing.T) {
	platform := makePlatform(0x2E)
	platform.RefreshS = 10 // Large refresh proves no sleep happens on expired deadline or cancel.

	// Deadline already elapsed after first write pass.
	fp := newFakePort(0x2E)
	ec := mustNewEC(t, fp, 0x2E)
	var out bytes.Buffer
	dur := 1e-12
	if err := Hold(t.Context(), &out, ec, platform, []uint8{128, 64}, &dur); err != nil {
		t.Fatalf("Hold deadline: %v", err)
	}
	if fp.ecRegs[0x1804] != PWMToDCR(128, 0x7F) || fp.ecRegs[0x1805] != PWMToDCR(64, 0x7F) {
		t.Fatalf("unexpected DCR writes: %+v", fp.ecRegs)
	}
	if !strings.HasPrefix(out.String(), "Holding pwm=128/64 (dcr=0x40/0x20); Ctrl+C to return to EC auto\n") {
		t.Fatalf("unexpected header: %q", out.String())
	}

	// Cancel arrives while writing fans.
	fp2 := newFakePort(0x2E)
	ctx, cancel := context.WithCancel(t.Context())
	fp2.onWrite = func(_ int64, _ uint8) { cancel() }
	ec2 := mustNewEC(t, fp2, 0x2E)
	out.Reset()
	if err := Hold(ctx, &out, ec2, platform, []uint8{128, 128}, nil); err != nil {
		t.Fatalf("Hold cancel: %v", err)
	}
	if fp2.ecRegs[0x1804] != PWMToDCR(128, 0x7F) || fp2.ecRegs[0x1805] != PWMToDCR(128, 0x7F) {
		t.Fatalf("expected both fans written once before exit, got %+v", fp2.ecRegs)
	}

	// Mismatched PWM slice length rejected.
	if err := Hold(t.Context(), &out, ec, platform, []uint8{128}, nil); err == nil {
		t.Fatal("expected fan count mismatch error")
	}

	// Invalid refresh_s and duration rejected before entering loop.
	badRefresh := platform
	badRefresh.RefreshS = math.NaN()
	if err := Hold(t.Context(), &out, ec, badRefresh, []uint8{128, 128}, nil); err == nil {
		t.Fatal("expected refresh_s validation error")
	}
	negDur := -1.0
	if err := Hold(t.Context(), &out, ec, platform, []uint8{128, 128}, &negDur); err == nil {
		t.Fatal("expected duration validation error")
	}

	// Write error propagates cleanly.
	boom := errors.New("write boom")
	fp3 := newFakePort(0x2E)
	fp3.writeFn = func(_ []byte, _ int64) (int, error) { return 0, boom }
	ec3 := mustNewEC(t, fp3, 0x2E)
	if err := Hold(t.Context(), &out, ec3, platform, []uint8{128, 128}, nil); !errors.Is(err, boom) {
		t.Fatalf("expected write boom, got %v", err)
	}

	// Multiple refresh ticks complete cleanly when duration elapses across iterations.
	fast := makePlatform(0x2E)
	fast.RefreshS = 0.002
	fp4 := newFakePort(0x2E)
	var writes int
	fp4.onWrite = func(port int64, _ uint8) {
		if port == 0x2F {
			writes++
		}
	}
	ec4 := mustNewEC(t, fp4, 0x2E)
	out.Reset()
	multiDur := 0.015
	if err := Hold(t.Context(), &out, ec4, fast, []uint8{128, 64}, &multiDur); err != nil {
		t.Fatalf("Hold multi-tick: %v", err)
	}
	if writes < 2 {
		t.Fatalf("expected multiple write cycles, got %d writes to data port", writes)
	}

	// Concurrent cancellation during Hold finishes cleanly under -race.
	enteredWrite := make(chan struct{})
	fp5 := newFakePort(0x2E)
	var closedOnce bool
	fp5.onWrite = func(_ int64, _ uint8) {
		if !closedOnce {
			closedOnce = true
			close(enteredWrite)
		}
	}
	ec5 := mustNewEC(t, fp5, 0x2E)
	ctxSleep, cancelSleep := context.WithCancel(t.Context())
	go func() {
		<-enteredWrite
		cancelSleep()
	}()
	out.Reset()
	if err := Hold(ctxSleep, &out, ec5, platform, []uint8{128, 128}, nil); err != nil {
		t.Fatalf("Hold sleep cancel: %v", err)
	}
}
