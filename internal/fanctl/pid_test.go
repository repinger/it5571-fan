// SPDX-License-Identifier: GPL-2.0-only

package fanctl

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPIDReadWriteAndOwnerRemove(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "fan.pid")

	pid, err := readPID(pidPath)
	if err != nil || pid != 0 {
		t.Fatalf("missing file: pid=%d err=%v", pid, err)
	}

	if err = writePID(pidPath, 1234); err != nil {
		t.Fatalf("writePID: %v", err)
	}
	pid, err = readPID(pidPath)
	if err != nil || pid != 1234 {
		t.Fatalf("readPID: pid=%d err=%v", pid, err)
	}

	removePIDIfOwner(pidPath, 9999)
	if pid, err = readPID(pidPath); err != nil || pid != 1234 {
		t.Fatalf("non-owner remove deleted file: pid=%d err=%v", pid, err)
	}

	removePIDIfOwner(pidPath, 1234)
	if _, err := os.Stat(pidPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owner remove did not delete file: %v", err)
	}
}

func TestReadPIDInvalidContent(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "fan.pid")
	for _, content := range []string{"abc\n", "0\n", "-5\n", "\n"} {
		if err := os.WriteFile(pidPath, []byte(content), pidFilePerm); err != nil {
			t.Fatalf("write: %v", err)
		}
		if _, err := readPID(pidPath); err == nil {
			t.Fatalf("expected error for %q", content)
		}
	}
}

func TestStopExistingHoldEdgeCases(t *testing.T) {
	t.Run("missing_file", func(t *testing.T) {
		pidPath := filepath.Join(t.TempDir(), "missing.pid")
		stopped, err := stopExistingHold(pidPath, defaultProcName, 100*time.Millisecond)
		if err != nil || stopped != 0 {
			t.Fatalf("stopped=%d err=%v", stopped, err)
		}
	})

	t.Run("stale_dead_pid_removed", func(t *testing.T) {
		pidPath := filepath.Join(t.TempDir(), "stale.pid")
		if err := writePID(pidPath, 99999999); err != nil {
			t.Fatalf("writePID: %v", err)
		}
		stopped, err := stopExistingHold(pidPath, defaultProcName, 100*time.Millisecond)
		if err != nil || stopped != 0 {
			t.Fatalf("stopped=%d err=%v", stopped, err)
		}
		if _, statErr := os.Stat(pidPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("stale PID file not removed: %v", statErr)
		}
	})

	t.Run("refuses_mismatched_comm", func(t *testing.T) {
		pidPath := filepath.Join(t.TempDir(), "self.pid")
		if err := writePID(pidPath, os.Getpid()); err != nil {
			t.Fatalf("writePID: %v", err)
		}
		_, err := stopExistingHold(pidPath, "definitely-not-this-process", 100*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "refusing to stop pid") {
			t.Fatalf("expected mismatch error, got %v", err)
		}
	})
}
