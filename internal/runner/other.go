//go:build darwin

package runner

import (
	"bytes"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

// The dashboard runs on Linux. This file lets it start on a Mac for development.

func SetupGroups() error { return nil }

func setGroup(cmd *exec.Cmd, _ string) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func killGroup(cmd *exec.Cmd, _ string) { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

func growPipe(*os.File) {}

func control(f *os.File, request uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), request, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

func openTerminal() (terminal, child *os.File, err error) {
	if terminal, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0); err != nil {
		return nil, nil, err
	}
	name := make([]byte, 128)
	for _, step := range []struct {
		request uintptr
		arg     unsafe.Pointer
	}{{syscall.TIOCPTYGRANT, nil}, {syscall.TIOCPTYUNLK, nil}, {syscall.TIOCPTYGNAME, unsafe.Pointer(&name[0])}} {
		if err = control(terminal, step.request, step.arg); err != nil {
			terminal.Close()
			return nil, nil, err
		}
	}
	path, _, _ := bytes.Cut(name, []byte{0})
	child, err = os.OpenFile(string(path), os.O_RDWR|syscall.O_NOCTTY, 0)
	return terminal, child, err
}

func resizeTerminal(f *os.File, cols, rows uint16) {
	size := [4]uint16{rows, cols}
	control(f, syscall.TIOCSWINSZ, unsafe.Pointer(&size))
}
