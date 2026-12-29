//go:build linux

package runner

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// groups are the cgroups below our service, by name.
var groups = map[string]*os.File{}

// SetupGroups splits the service into cgroups, so a robot program gets the CPU before the
// dashboard does. It needs "Delegate=yes" in the service file; without it everything still works.
func SetupGroups() error {
	own, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return err
	}
	_, path, ok := strings.Cut(strings.TrimSpace(string(own)), "0::")
	path = strings.TrimSuffix(path, "/dash") // newer systemd starts us there (DelegateSubgroup)
	if !ok || !strings.HasSuffix(path, ".service") {
		return fmt.Errorf("not started by systemd, so programs get no CPU priority over the dashboard")
	}
	base := filepath.Join("/sys/fs/cgroup", path)
	write := func(name, value string) error {
		return os.WriteFile(filepath.Join(base, name), []byte(value), 0o644)
	}
	names := []string{"dash", "run", "tools", "shell"}
	for _, name := range names {
		if err := os.Mkdir(filepath.Join(base, name), 0o755); err != nil && !os.IsExist(err) {
			return err
		}
	}
	// A cgroup that shares out CPU may not hold processes itself, so move first.
	if err := write("dash/cgroup.procs", strconv.Itoa(os.Getpid())); err != nil {
		return err
	}
	if err := write("cgroup.subtree_control", "+cpu"); err != nil {
		return err
	}
	for name, weight := range map[string]string{"dash": "5", "run": "1000", "tools": "50", "shell": "50"} {
		if err := write(name+"/cpu.weight", weight); err != nil {
			return err
		}
	}
	for _, name := range names[1:] {
		f, err := os.Open(filepath.Join(base, name))
		if err != nil {
			return err
		}
		groups[name] = f
	}
	return nil
}

func setGroup(cmd *exec.Cmd, name string) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if g := groups[name]; g != nil {
		cmd.SysProcAttr.UseCgroupFD = true
		cmd.SysProcAttr.CgroupFD = int(g.Fd())
	}
}

// killGroup ends every process the command started, including ones that left its process group.
func killGroup(cmd *exec.Cmd, name string) {
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if g := groups[name]; g != nil {
		os.WriteFile(filepath.Join(g.Name(), "cgroup.kill"), []byte("1"), 0o644)
	}
}

func growPipe(f *os.File) {
	const setPipeSize = 1031
	raw, err := f.SyscallConn()
	if err == nil {
		raw.Control(func(fd uintptr) { syscall.Syscall(syscall.SYS_FCNTL, fd, setPipeSize, 1<<20) })
	}
}

func control(f *os.File, request uintptr, arg unsafe.Pointer) error {
	raw, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var e syscall.Errno
	raw.Control(func(fd uintptr) { _, _, e = syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(arg)) })
	if e != 0 {
		return e
	}
	return nil
}

func openTerminal() (terminal, child *os.File, err error) {
	fd, err := syscall.Open("/dev/ptmx", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	terminal = os.NewFile(uintptr(fd), "/dev/ptmx")
	var number, unlock int32
	if err = control(terminal, syscall.TIOCGPTN, unsafe.Pointer(&number)); err == nil {
		err = control(terminal, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock))
	}
	if err == nil {
		child, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0)
	}
	if err != nil {
		terminal.Close()
	}
	return terminal, child, err
}

func resizeTerminal(f *os.File, cols, rows uint16) {
	size := [4]uint16{rows, cols}
	control(f, syscall.TIOCSWINSZ, unsafe.Pointer(&size))
}
