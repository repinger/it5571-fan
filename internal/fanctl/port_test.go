// SPDX-License-Identifier: GPL-2.0-only

package fanctl

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type portOp struct {
	write bool
	port  int64
	val   uint8
}

// fakePort emulates ITE Super I/O + I2EC register transactions.
type fakePort struct {
	sioPort   uint16
	sioReg    uint8
	sioRegs   map[uint8]uint8
	ecAddrHi  uint8
	ecAddrLo  uint8
	ecRegs    map[uint16]uint8
	readQueue map[uint16][]uint8
	ops       []portOp
	closed    bool
	closeErr  error
	onWrite   func(port int64, val uint8)
	writeFn   func(p []byte, off int64) (int, error)
	readFn    func(p []byte, off int64) (int, error)
}

func newFakePort(sioPort uint16) *fakePort {
	return &fakePort{
		sioPort:   sioPort,
		sioRegs:   make(map[uint8]uint8),
		ecRegs:    make(map[uint16]uint8),
		readQueue: make(map[uint16][]uint8),
	}
}

func (f *fakePort) WriteAt(p []byte, off int64) (int, error) {
	if f.writeFn != nil {
		return f.writeFn(p, off)
	}
	f.ops = append(f.ops, portOp{write: true, port: off, val: p[0]})
	if off == int64(f.sioPort) {
		f.sioReg = p[0]
	} else if off == int64(f.sioPort+1) {
		val := p[0]
		switch f.sioReg {
		case SIOI2ECDataReg:
			switch f.sioRegs[SIOI2ECAddrReg] {
			case I2ECAddrHi:
				f.ecAddrHi = val
			case I2ECAddrLo:
				f.ecAddrLo = val
			case I2ECData:
				addr := (uint16(f.ecAddrHi) << 8) | uint16(f.ecAddrLo)
				f.ecRegs[addr] = val
			}
		default:
			f.sioRegs[f.sioReg] = val
		}
	}
	if f.onWrite != nil {
		f.onWrite(off, p[0])
	}
	return len(p), nil
}

func (f *fakePort) ReadAt(p []byte, off int64) (int, error) {
	if f.readFn != nil {
		return f.readFn(p, off)
	}
	var val uint8
	if off == int64(f.sioPort+1) {
		if f.sioReg == SIOI2ECDataReg && f.sioRegs[SIOI2ECAddrReg] == I2ECData {
			addr := (uint16(f.ecAddrHi) << 8) | uint16(f.ecAddrLo)
			if q := f.readQueue[addr]; len(q) > 0 {
				val = q[0]
				f.readQueue[addr] = q[1:]
			} else {
				val = f.ecRegs[addr]
			}
		} else {
			val = f.sioRegs[f.sioReg]
		}
	}
	p[0] = val
	f.ops = append(f.ops, portOp{write: false, port: off, val: val})
	return 1, nil
}

func (f *fakePort) Close() error {
	f.closed = true
	return f.closeErr
}

func mustNewEC(t *testing.T, port Port, sioPort uint16) *EC {
	t.Helper()
	ec, err := NewEC(port, sioPort)
	if err != nil {
		t.Fatalf("NewEC: %v", err)
	}
	return ec
}

func TestSIOUsesCustomPort(t *testing.T) {
	fp := newFakePort(0x2E)
	fp.sioRegs[SIOChipIDHi] = 0x55
	ec, err := NewEC(fp, 0x2E)
	if err != nil {
		t.Fatalf("NewEC: %v", err)
	}
	val, err := ec.SIORead(SIOChipIDHi)
	if err != nil {
		t.Fatalf("SIORead: %v", err)
	}
	if val != 0x55 {
		t.Fatalf("expected 0x55, got 0x%02x", val)
	}
	if len(fp.ops) != 2 || fp.ops[0] != (portOp{write: true, port: 0x2E, val: 0x20}) || fp.ops[1] != (portOp{write: false, port: 0x2F, val: 0x55}) {
		t.Fatalf("unexpected ops: %+v", fp.ops)
	}
}

func TestShortWriteAndReadReturnErrors(t *testing.T) {
	fp := newFakePort(0x4E)
	fp.writeFn = func(_ []byte, _ int64) (int, error) { return 0, nil }
	ec := mustNewEC(t, fp, 0x4E)
	if _, err := ec.SIORead(0x20); err == nil {
		t.Fatal("expected short write error")
	}

	fp2 := newFakePort(0x4E)
	fp2.readFn = func(_ []byte, _ int64) (int, error) { return 0, nil }
	ec2 := mustNewEC(t, fp2, 0x4E)
	if _, err := ec2.SIORead(0x20); err == nil {
		t.Fatal("expected short read error")
	}

	boom := errors.New("io fail")
	fp3 := newFakePort(0x4E)
	fp3.readFn = func(_ []byte, _ int64) (int, error) { return 0, boom }
	ec3 := mustNewEC(t, fp3, 0x4E)
	if _, err := ec3.SIORead(0x20); !errors.Is(err, boom) {
		t.Fatalf("expected io fail, got %v", err)
	}
}

func TestNewECAndReadRPMBounds(t *testing.T) {
	if _, err := NewEC(nil, 0x4E); err == nil {
		t.Fatal("expected error for nil port")
	}
	fp := newFakePort(0x4E)
	if _, err := NewEC(fp, AddrMax); err == nil {
		t.Fatal("expected error for sio_port=0xFFFF")
	}
	ec := mustNewEC(t, fp, 0x4E)
	if _, err := ec.ReadRPM(AddrMax, DefaultTachNum); err == nil {
		t.Fatal("expected error for lsbAddr=0xFFFF")
	}
	if _, err := ec.ReadRPM(0x181E, 0); err == nil {
		t.Fatal("expected error for tachNum=0")
	}
}

func TestI2ECReadWriteAndChipID(t *testing.T) {
	fp := newFakePort(0x4E)
	fp.sioRegs[SIOChipIDHi] = 0x55
	fp.sioRegs[SIOChipIDLo] = 0x71
	ec := mustNewEC(t, fp, 0x4E)

	id, err := ec.ReadChipID()
	if err != nil || id != 0x5571 {
		t.Fatalf("expected 0x5571, got 0x%04x err=%v", id, err)
	}
	if writeErr := ec.I2ECWrite(0x1804, 0x40); writeErr != nil {
		t.Fatalf("I2ECWrite: %v", writeErr)
	}
	got, err := ec.I2ECRead(0x1804)
	if err != nil || got != 0x40 {
		t.Fatalf("expected 0x40, got 0x%02x err=%v", got, err)
	}
}

func TestReadRPMSentinelsAndRollover(t *testing.T) {
	cases := []struct {
		name   string
		msbSeq []uint8
		lsbSeq []uint8
		want   int64
	}{
		{"zero", []uint8{0x00, 0x00}, []uint8{0x00}, 0},
		{"ffff", []uint8{0xFF, 0xFF}, []uint8{0xFF}, 0},
		{"steady", []uint8{0x02, 0x02}, []uint8{0x00}, 2156250 / 0x0200},
		{"rollover", []uint8{0x02, 0x01}, []uint8{0x00, 0xF4}, 2156250 / 0x01F4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fp := newFakePort(0x4E)
			fp.readQueue[0x181F] = tc.msbSeq
			fp.readQueue[0x181E] = tc.lsbSeq
			ec := mustNewEC(t, fp, 0x4E)
			got, err := ec.ReadRPM(0x181E, 2156250)
			if err != nil {
				t.Fatalf("ReadRPM: %v", err)
			}
			if got != tc.want {
				t.Fatalf("expected %d, got %d", tc.want, got)
			}
			if len(fp.readQueue[0x181E]) != 0 || len(fp.readQueue[0x181F]) != 0 {
				t.Fatalf("unconsumed reads: lsb=%v msb=%v", fp.readQueue[0x181E], fp.readQueue[0x181F])
			}
		})
	}
}

func TestOpenPortReadWriteClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "port")
	if err := os.WriteFile(path, []byte{0x00, 0x00}, 0o600); err != nil {
		t.Fatalf("write temp port: %v", err)
	}
	p, err := OpenPort(path)
	if err != nil {
		t.Fatalf("OpenPort: %v", err)
	}
	if n, err := p.WriteAt([]byte{0xAB}, 1); err != nil || n != 1 {
		t.Fatalf("WriteAt: n=%d err=%v", n, err)
	}
	var buf [1]byte
	if n, err := p.ReadAt(buf[:], 1); err != nil || n != 1 || buf[0] != 0xAB {
		t.Fatalf("ReadAt: n=%d val=0x%02x err=%v", n, buf[0], err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
