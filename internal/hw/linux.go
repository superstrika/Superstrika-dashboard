//go:build linux

package hw

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

func diskFree(path string) float64 {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) != nil {
		return 0
	}
	return float64(s.Bavail) * float64(s.Bsize) / 1e9
}

const (
	i2cSlave = 0x0703
	i2cSmbus = 0x0720
)

type smbusCall struct {
	read, command uint8
	size          uint32
	data          unsafe.Pointer
}

type i2c struct{ f *os.File }

func (b i2c) ioctl(request, arg uintptr) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, b.f.Fd(), request, arg); e != 0 {
		return e
	}
	return nil
}

// writeWord sends the low byte first, as SMBus wants it.
func (b i2c) writeWord(register uint8, value uint16) error {
	data := [34]byte{byte(value), byte(value >> 8)}
	call := smbusCall{read: 0, command: register, size: 3, data: unsafe.Pointer(&data)}
	err := b.ioctl(i2cSmbus, uintptr(unsafe.Pointer(&call)))
	runtime.KeepAlive(&data)
	return err
}

type adsPort struct{ b i2c }

// The ADS1x15 sends the high byte first.
func swap(v uint16) uint16 { return v<<8 | v>>8 }

func (p adsPort) read(register uint8) (uint16, error) {
	v, err := p.b.transfer(3, register)
	return swap(v), err
}

func (p adsPort) write(register uint8, value uint16) error {
	return p.b.writeWord(register, swap(value))
}

func readADC(bus, address int, inputs []int) ([]float64, error) {
	path := fmt.Sprintf("/dev/i2c-%d", bus)
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := i2c{f}
	if err := b.ioctl(i2cSlave, uintptr(address)); err != nil {
		return nil, fmt.Errorf("the ADC at 0x%02X is used by a system driver: %w", address, err)
	}
	volts := make([]float64, len(inputs))
	for i, input := range inputs {
		if volts[i], err = convert(adsPort{b}, input); err != nil {
			return nil, fmt.Errorf("the ADC at 0x%02X on I2C %d did not answer: %w", address, bus, err)
		}
	}
	return volts, nil
}

// transfer reads size 1 (a bare byte), 2 (byte register) or 3 (word register).
func (b i2c) transfer(size uint32, register uint8) (uint16, error) {
	var data [34]byte
	call := smbusCall{read: 1, command: register, size: size, data: unsafe.Pointer(&data)}
	err := b.ioctl(i2cSmbus, uintptr(unsafe.Pointer(&call)))
	runtime.KeepAlive(&data)
	return uint16(data[0]) | uint16(data[1])<<8, err
}

// scanI2C only reads. It names the chips that can be told apart by an ID register.
func scanI2C(path string, bus int) ([]Device, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("%s could not be opened: %w", path, err)
	}
	defer f.Close()
	b := i2c{f}
	var found []Device
	for address := 0x08; address <= 0x77; address++ {
		where := fmt.Sprintf("I2C %d, 0x%02X", bus, address)
		if err := b.ioctl(i2cSlave, uintptr(address)); err != nil {
			if err == syscall.EBUSY {
				found = append(found, Device{Bus: "i2c", Kind: "unknown", Name: "Used by a system driver", Where: where, Address: address, I2CBus: bus})
			}
			continue
		}
		if _, err := b.transfer(1, 0); err != nil {
			continue
		}
		kind, name := "unknown", "Unknown I2C device"
		switch {
		case address == 0x68 || address == 0x69:
			if id, err := b.transfer(2, 0x75); err == nil {
				if id&0x7E == 0x68 {
					kind, name = "mpu6050", "MPU6050 gyro and accelerometer"
				} else {
					name = fmt.Sprintf("Motion sensor or clock (ID 0x%02X)", id&0xFF)
				}
			}
		case address == 0x1E:
			if id, err := b.transfer(2, 0x0A); err == nil && id&0xFF == 'H' {
				kind, name = "hmc5883l", "HMC5883L compass"
			}
		case address == 0x60:
			if id, err := b.transfer(3, 0x0C); err == nil && id == 0x0186 {
				kind, name = "vcnl4040", "VCNL4040 proximity sensor"
			}
		case address >= 0x48 && address <= 0x4B:
			kind, name = "ads1x15", "ADS1x15 analog converter (from its address)"
		}
		found = append(found, Device{Bus: "i2c", Kind: kind, Name: name, Where: where, Address: address, I2CBus: bus})
	}
	return found, nil
}

type pollFd struct {
	fd              int32
	events, revents int16
}

// waitAlarm calls report with the alarm's state now and after each change. The kernel driver
// signals changes on the file, so this thread uses no CPU in between. The 5 minute limit is a
// safety net in case a signal is missed.
func waitAlarm(path string, report func(low bool)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fd := int(f.Fd())
	buffer := make([]byte, 8)
	for {
		n, err := syscall.Pread(fd, buffer, 0)
		if err != nil {
			return err
		}
		report(n > 0 && buffer[0] == '1')
		p := pollFd{fd: int32(fd), events: 0x2 | 0x8} // POLLPRI | POLLERR
		timeout := syscall.Timespec{Sec: 300}
		_, _, e := syscall.Syscall6(syscall.SYS_PPOLL, uintptr(unsafe.Pointer(&p)), 1, uintptr(unsafe.Pointer(&timeout)), 0, 0, 0)
		if e != 0 && e != syscall.EINTR {
			return e
		}
	}
}
