// SPDX-License-Identifier: GPL-2.0-only

package fanctl

import (
	"bytes"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestStatusDefaultAndExplicit(t *testing.T) {
	opts, err := ParseArgs(nil)
	if err != nil {
		t.Fatalf("ParseArgs(nil): %v", err)
	}
	if opts.RawSetArgs != nil || opts.ConfigPath != nil || opts.ProfileName != nil || opts.Duration != nil {
		t.Fatalf("unexpected opts: %+v", opts)
	}

	opts2, err := ParseArgs([]string{"--config", "custom.yaml", "--profile", "p1", "status"})
	if err != nil {
		t.Fatalf("ParseArgs: %v", err)
	}
	if opts2.ConfigPath == nil || *opts2.ConfigPath != "custom.yaml" {
		t.Fatalf("unexpected ConfigPath: %v", opts2.ConfigPath)
	}
	if opts2.ProfileName == nil || *opts2.ProfileName != "p1" {
		t.Fatalf("unexpected ProfileName: %v", opts2.ProfileName)
	}
	if opts2.RawSetArgs != nil {
		t.Fatalf("expected status mode, got RawSetArgs=%v", opts2.RawSetArgs)
	}
}

func TestSetVariantsForTwoFans(t *testing.T) {
	pwms, dur, err := ResolveSetRequest([]string{"128"}, nil, 2)
	if err != nil || !reflect.DeepEqual(pwms, []uint8{128, 128}) || dur != nil {
		t.Fatalf("got %v %v %v", pwms, dur, err)
	}
	pwms, dur, err = ResolveSetRequest([]string{"128", "64"}, nil, 2)
	if err != nil || !reflect.DeepEqual(pwms, []uint8{128, 64}) || dur != nil {
		t.Fatalf("got %v %v %v", pwms, dur, err)
	}
	pwms, dur, err = ResolveSetRequest([]string{"128", "64", "2.5"}, nil, 2)
	if err != nil || !reflect.DeepEqual(pwms, []uint8{128, 64}) || dur == nil || *dur != 2.5 {
		t.Fatalf("got %v %v %v", pwms, dur, err)
	}
	d := 3.0
	pwms, dur, err = ResolveSetRequest([]string{"128"}, &d, 2)
	if err != nil || !reflect.DeepEqual(pwms, []uint8{128, 128}) || dur == nil || *dur != 3.0 {
		t.Fatalf("got %v %v %v", pwms, dur, err)
	}
}

func TestSetVariantsForOneAndThreeFans(t *testing.T) {
	pwms, dur, err := ResolveSetRequest([]string{"128"}, nil, 1)
	if err != nil || !reflect.DeepEqual(pwms, []uint8{128}) || dur != nil {
		t.Fatalf("got %v %v %v", pwms, dur, err)
	}
	pwms, dur, err = ResolveSetRequest([]string{"128", "2.0"}, nil, 1)
	if err != nil || !reflect.DeepEqual(pwms, []uint8{128}) || dur == nil || *dur != 2.0 {
		t.Fatalf("got %v %v %v", pwms, dur, err)
	}
	pwms, dur, err = ResolveSetRequest([]string{"128"}, nil, 3)
	if err != nil || !reflect.DeepEqual(pwms, []uint8{128, 128, 128}) || dur != nil {
		t.Fatalf("got %v %v %v", pwms, dur, err)
	}
	pwms, dur, err = ResolveSetRequest([]string{"10", "20", "30"}, nil, 3)
	if err != nil || !reflect.DeepEqual(pwms, []uint8{10, 20, 30}) || dur != nil {
		t.Fatalf("got %v %v %v", pwms, dur, err)
	}
	if _, _, err := ResolveSetRequest([]string{"10", "20"}, nil, 3); err == nil {
		t.Fatal("expected arity error")
	}
	d := 1.0
	if _, _, err := ResolveSetRequest([]string{"128", "64", "2.5"}, &d, 2); err == nil {
		t.Fatal("expected duplicate duration error")
	}
}

func TestInvalidDurationsRejected(t *testing.T) {
	for _, bad := range []string{"0", "-1", "nan", "inf", "-inf", "1e309"} {
		if _, _, err := ResolveSetRequest([]string{"128", "128", bad}, nil, 2); err == nil {
			t.Fatalf("expected positional duration error for %q", bad)
		}
		if _, err := ParseArgs([]string{"set", "128", "-d", bad}); err == nil {
			t.Fatalf("expected flag duration error for %q", bad)
		}
	}
}

func TestInvalidModeAndOptionsRejected(t *testing.T) {
	for _, badArgs := range [][]string{
		{"bogus"},
		{"set"},
		{"status", "-d", "1"},
		{"status", "extra"},
		{"auto", "-d", "1"},
		{"auto", "extra"},
		{"--config"},
		{"--profile"},
		{"set", "128", "-d"},
	} {
		if _, err := ParseArgs(badArgs); err == nil {
			t.Fatalf("expected error for %v", badArgs)
		}
	}
}

func TestAutoAndWorkerParseArgs(t *testing.T) {
	opts, err := ParseArgs([]string{"auto"})
	if err != nil || !opts.Auto || opts.RawSetArgs != nil || opts.Worker {
		t.Fatalf("unexpected auto opts=%+v err=%v", opts, err)
	}
	opts, err = ParseArgs([]string{"--_worker", "set", "128"})
	if err != nil || !opts.Worker || !reflect.DeepEqual(opts.RawSetArgs, []string{"128"}) {
		t.Fatalf("unexpected worker opts=%+v err=%v", opts, err)
	}
}

func TestRunEndToEnd(t *testing.T) {
	cfg := repoPlatformsYAML(t)
	dmi := makeDMI(t, map[string]string{
		"sys_vendor":   "LENOVO",
		"board_name":   "LNVNB161216",
		"product_name": "83AL",
	})

	newMockPort := func(chipLo uint8) *fakePort {
		fp := newFakePort(0x4E)
		fp.sioRegs[SIOChipIDHi] = 0x55
		fp.sioRegs[SIOChipIDLo] = chipLo
		fp.ecRegs[0x1804] = 0x40
		fp.ecRegs[0x181E] = 0x00
		fp.ecRegs[0x181F] = 0x02
		fp.ecRegs[0x1805] = 0x20
		fp.ecRegs[0x1820] = 0x00
		fp.ecRegs[0x1821] = 0x04
		return fp
	}

	t.Run("help", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := Run(t.Context(), []string{"--help"}, Deps{Stdout: &out, Stderr: &errBuf})
		if code != 2 || !strings.Contains(errBuf.String(), "Usage:") {
			t.Fatalf("code=%d stderr=%q", code, errBuf.String())
		}
	})

	t.Run("status_ok", func(t *testing.T) {
		fp := newMockPort(0x71)
		var out, errBuf bytes.Buffer
		code := Run(t.Context(), []string{"--config", cfg}, Deps{
			OpenPort: func(string) (Port, error) { return fp, nil },
			DMIDir:   dmi,
			Stdout:   &out,
			Stderr:   &errBuf,
		})
		if code != 0 || errBuf.Len() != 0 || !fp.closed {
			t.Fatalf("code=%d closed=%v stderr=%q", code, fp.closed, errBuf.String())
		}
		want := "fan1: 4211 RPM  pwm=129/255  (dcr=0x40)\nfan2: 2105 RPM  pwm= 64/255  (dcr=0x20)\n"
		if out.String() != want {
			t.Fatalf("got:\n%q\nwant:\n%q", out.String(), want)
		}
	})

	t.Run("set_ok_with_duration", func(t *testing.T) {
		fp := newMockPort(0x71)
		pidPath := filepath.Join(t.TempDir(), "fan.pid")
		var out, errBuf bytes.Buffer
		code := Run(t.Context(), []string{"--config", cfg, "set", "128", "64", "-d", "1e-12"}, Deps{
			OpenPort: func(string) (Port, error) { return fp, nil },
			DMIDir:   dmi,
			PIDFile:  pidPath,
			Stdout:   &out,
			Stderr:   &errBuf,
		})
		if code != 0 || errBuf.Len() != 0 || !fp.closed {
			t.Fatalf("code=%d closed=%v stderr=%q", code, fp.closed, errBuf.String())
		}
		if fp.ecRegs[0x1804] != 0x40 || fp.ecRegs[0x1805] != 0x20 {
			t.Fatalf("unexpected DCR writes: %+v", fp.ecRegs)
		}
		if !strings.HasPrefix(out.String(), "Holding pwm=128/64 (dcr=0x40/0x20); Ctrl+C to return to EC auto\n") {
			t.Fatalf("unexpected stdout: %q", out.String())
		}
	})

	t.Run("set_detached_writes_pid", func(t *testing.T) {
		fp := newMockPort(0x71)
		pidPath := filepath.Join(t.TempDir(), "fan.pid")
		var spawnedArgs []string
		var out, errBuf bytes.Buffer
		code := Run(t.Context(), []string{"--config", cfg, "set", "128", "64"}, Deps{
			OpenPort: func(string) (Port, error) { return fp, nil },
			SpawnWorker: func(args []string) (int, error) {
				spawnedArgs = args
				return 4321, nil
			},
			DMIDir:  dmi,
			PIDFile: pidPath,
			Stdout:  &out,
			Stderr:  &errBuf,
		})
		if code != 0 || errBuf.Len() != 0 || !fp.closed {
			t.Fatalf("code=%d closed=%v stderr=%q", code, fp.closed, errBuf.String())
		}
		wantArgs := []string{"--config", cfg, "set", "128", "64"}
		if !reflect.DeepEqual(spawnedArgs, wantArgs) {
			t.Fatalf("spawnedArgs=%v want=%v", spawnedArgs, wantArgs)
		}
		gotPID, err := readPID(pidPath)
		if err != nil || gotPID != 4321 {
			t.Fatalf("pid=%d err=%v", gotPID, err)
		}
		wantOut := "Holding pwm=128/64 (dcr=0x40/0x20, pid=4321); run 'sudo it5571-fan auto' to return to EC auto\n"
		if out.String() != wantOut {
			t.Fatalf("got:\n%q\nwant:\n%q", out.String(), wantOut)
		}
	})

	t.Run("auto_no_active_hold", func(t *testing.T) {
		fp := newMockPort(0x71)
		pidPath := filepath.Join(t.TempDir(), "fan.pid")
		var out, errBuf bytes.Buffer
		code := Run(t.Context(), []string{"--config", cfg, "auto"}, Deps{
			OpenPort: func(string) (Port, error) { return fp, nil },
			DMIDir:   dmi,
			PIDFile:  pidPath,
			Stdout:   &out,
			Stderr:   &errBuf,
		})
		if code != 0 || errBuf.Len() != 0 || !fp.closed {
			t.Fatalf("code=%d closed=%v stderr=%q", code, fp.closed, errBuf.String())
		}
		if !strings.HasPrefix(out.String(), "Already in EC auto (no active hold)\n") {
			t.Fatalf("unexpected stdout: %q", out.String())
		}
		if !strings.Contains(out.String(), "fan1: 4211 RPM") {
			t.Fatalf("expected status readout, got: %q", out.String())
		}
	})

	t.Run("chip_id_mismatch", func(t *testing.T) {
		fp := newMockPort(0x99)
		var out, errBuf bytes.Buffer
		code := Run(t.Context(), []string{"--config", cfg}, Deps{
			OpenPort: func(string) (Port, error) { return fp, nil },
			DMIDir:   dmi,
			Stdout:   &out,
			Stderr:   &errBuf,
		})
		if code != 1 || !fp.closed || !strings.Contains(errBuf.String(), "expected 0x5571") {
			t.Fatalf("code=%d closed=%v stderr=%q", code, fp.closed, errBuf.String())
		}
	})

	t.Run("close_error_exit_1", func(t *testing.T) {
		fp := newMockPort(0x71)
		fp.closeErr = errors.New("close boom")
		var out, errBuf bytes.Buffer
		code := Run(t.Context(), []string{"--config", cfg}, Deps{
			OpenPort: func(string) (Port, error) { return fp, nil },
			DMIDir:   dmi,
			Stdout:   &out,
			Stderr:   &errBuf,
		})
		if code != 1 || !fp.closed || !strings.Contains(errBuf.String(), "closing /dev/port") {
			t.Fatalf("code=%d closed=%v stderr=%q", code, fp.closed, errBuf.String())
		}
	})

	t.Run("open_port_error", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := Run(t.Context(), []string{"--config", cfg}, Deps{
			OpenPort: func(string) (Port, error) { return nil, errors.New("permission denied") },
			DMIDir:   dmi,
			Stdout:   &out,
			Stderr:   &errBuf,
		})
		if code != 1 || !strings.Contains(errBuf.String(), "cannot open /dev/port") {
			t.Fatalf("code=%d stderr=%q", code, errBuf.String())
		}
	})

	t.Run("bad_set_pwm_exit_2", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := Run(t.Context(), []string{"--config", cfg, "set", "999"}, Deps{
			OpenPort: func(string) (Port, error) {
				t.Fatal("should not open port")
				return nil, errors.New("unexpected open")
			},
			DMIDir: dmi,
			Stdout: &out,
			Stderr: &errBuf,
		})
		if code != 2 || !strings.Contains(errBuf.String(), "PWM must be") {
			t.Fatalf("code=%d stderr=%q", code, errBuf.String())
		}
	})

	t.Run("missing_config_exit_1", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := Run(t.Context(), nil, Deps{
			ConfigPaths: []string{"/nonexistent/platforms.yaml"},
			Stdout:      &out,
			Stderr:      &errBuf,
		})
		if code != 1 || !strings.Contains(errBuf.String(), "no platforms.yaml found") {
			t.Fatalf("code=%d stderr=%q", code, errBuf.String())
		}
	})
}
