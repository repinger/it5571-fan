// SPDX-License-Identifier: GPL-2.0-only

package fanctl

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// Super I/O and I2EC register indices and default Linux port device path.
const (
	// SIOChipIDHi is the Super I/O chip ID high-byte register index.
	SIOChipIDHi uint8 = 0x20
	// SIOChipIDLo is the Super I/O chip ID low-byte register index.
	SIOChipIDLo uint8 = 0x21
	// SIOI2ECAddrReg is the Super I/O index register for I2EC addressing.
	SIOI2ECAddrReg uint8 = 0x2E
	// SIOI2ECDataReg is the Super I/O data register for I2EC access.
	SIOI2ECDataReg uint8 = 0x2F

	// I2ECAddrHi selects the high byte of the 16-bit EC address.
	I2ECAddrHi uint8 = 0x11
	// I2ECAddrLo selects the low byte of the 16-bit EC address.
	I2ECAddrLo uint8 = 0x10
	// I2ECData reads or writes the selected 16-bit EC address.
	I2ECData uint8 = 0x12

	// DevPortPath is the Linux device node exposing x86 I/O ports.
	DevPortPath = "/dev/port"
)

// Port is the random-access byte interface exposed by /dev/port.
type Port interface {
	io.ReaderAt
	io.WriterAt
	io.Closer
}

// OpenPort opens a port device (typically /dev/port) for read/write access.
func OpenPort(path string) (Port, error) {
	//nolint:gosec // G304: path is caller-controlled (DevPortPath in CLI, temp file in tests).
	return os.OpenFile(path, os.O_RDWR, 0)
}

// EC provides Super I/O and I2EC register access over a Port pair.
type EC struct {
	port    Port
	sioPort uint16
}

// NewEC creates an EC controller bound to the Super I/O port pair
// (sioPort, sioPort+1).
func NewEC(port Port, sioPort uint16) (*EC, error) {
	if port == nil {
		return nil, errors.New("port must not be nil")
	}
	if sioPort > AddrMax-1 {
		return nil, fmt.Errorf("sio_port must be in 0..0x%x, got 0x%x", AddrMax-1, sioPort)
	}
	return &EC{port: port, sioPort: sioPort}, nil
}

func (ec *EC) writeByte(port uint16, val uint8) error {
	n, err := ec.port.WriteAt([]byte{val}, int64(port))
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("short write to port 0x%02x: wrote %d bytes, expected 1", port, n)
	}
	return nil
}

func (ec *EC) readByte(port uint16) (uint8, error) {
	var buf [1]byte
	n, err := ec.port.ReadAt(buf[:], int64(port))
	if err != nil {
		return 0, err
	}
	if n != 1 {
		return 0, fmt.Errorf("short read from port 0x%02x: read %d bytes, expected 1", port, n)
	}
	return buf[0], nil
}

// SIORead reads one byte from a Super I/O register.
func (ec *EC) SIORead(reg uint8) (uint8, error) {
	if err := ec.writeByte(ec.sioPort, reg); err != nil {
		return 0, err
	}
	return ec.readByte(ec.sioPort + 1)
}

// SIOWrite writes one byte to a Super I/O register.
func (ec *EC) SIOWrite(reg, val uint8) error {
	if err := ec.writeByte(ec.sioPort, reg); err != nil {
		return err
	}
	return ec.writeByte(ec.sioPort+1, val)
}

// ReadChipID reads the 16-bit Super I/O chip identification register.
func (ec *EC) ReadChipID() (uint16, error) {
	hi, err := ec.SIORead(SIOChipIDHi)
	if err != nil {
		return 0, err
	}
	lo, err := ec.SIORead(SIOChipIDLo)
	if err != nil {
		return 0, err
	}
	return (uint16(hi) << 8) | uint16(lo), nil
}

func (ec *EC) i2ecSelect(addr uint16) error {
	if err := ec.SIOWrite(SIOI2ECAddrReg, I2ECAddrHi); err != nil {
		return err
	}
	if err := ec.SIOWrite(SIOI2ECDataReg, uint8(addr>>8)); err != nil {
		return err
	}
	if err := ec.SIOWrite(SIOI2ECAddrReg, I2ECAddrLo); err != nil {
		return err
	}
	if err := ec.SIOWrite(SIOI2ECDataReg, uint8(addr&ByteMax)); err != nil {
		return err
	}
	return ec.SIOWrite(SIOI2ECAddrReg, I2ECData)
}

// I2ECRead reads one byte from a 16-bit EC address through the I2EC window.
func (ec *EC) I2ECRead(addr uint16) (uint8, error) {
	if err := ec.i2ecSelect(addr); err != nil {
		return 0, err
	}
	return ec.SIORead(SIOI2ECDataReg)
}

// I2ECWrite writes one byte to a 16-bit EC address through the I2EC window.
func (ec *EC) I2ECWrite(addr uint16, val uint8) error {
	if err := ec.i2ecSelect(addr); err != nil {
		return err
	}
	return ec.SIOWrite(SIOI2ECDataReg, val)
}

// ReadRPM reads a fan tachometer register pair, retrying LSB once on MSB
// rollover.
func (ec *EC) ReadRPM(lsbAddr uint16, tachNum int64) (int64, error) {
	if lsbAddr > AddrMax-1 {
		return 0, fmt.Errorf("tach address must be in 0..0x%x, got 0x%x", AddrMax-1, lsbAddr)
	}
	if tachNum <= 0 {
		return 0, fmt.Errorf("tach_num must be a positive integer")
	}

	msb1, err := ec.I2ECRead(lsbAddr + 1)
	if err != nil {
		return 0, err
	}
	lsb, err := ec.I2ECRead(lsbAddr)
	if err != nil {
		return 0, err
	}
	msb2, err := ec.I2ECRead(lsbAddr + 1)
	if err != nil {
		return 0, err
	}
	if msb1 != msb2 {
		lsb, err = ec.I2ECRead(lsbAddr)
		if err != nil {
			return 0, err
		}
	}

	raw := (uint16(msb2) << 8) | uint16(lsb)
	if raw == 0 || raw == TachMaxRaw {
		return 0, nil
	}
	return tachNum / int64(raw), nil
}
