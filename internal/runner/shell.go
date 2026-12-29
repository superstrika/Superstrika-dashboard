package runner

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// Shell is the Console page's terminal. It keeps running when the page is closed.
type Shell struct {
	Output  *Ring
	Command func() *exec.Cmd

	mu       sync.Mutex
	terminal *os.File
	cmd      *exec.Cmd
	cols     uint16
	rows     uint16
}

func NewShell(command func() *exec.Cmd) *Shell {
	return &Shell{Output: NewRing(1 << 20), Command: command, cols: 100, rows: 30}
}

// Ensure starts the shell unless it is running.
func (s *Shell) Ensure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminal != nil {
		return nil
	}
	terminal, child, err := openTerminal()
	if err != nil {
		return err
	}
	defer child.Close()
	cmd := s.Command()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = child, child, child
	setGroup(cmd, "shell")
	cmd.SysProcAttr.Setpgid = false
	cmd.SysProcAttr.Setsid = true
	cmd.SysProcAttr.Setctty = true
	resizeTerminal(terminal, s.cols, s.rows)
	if err := cmd.Start(); err != nil {
		terminal.Close()
		return err
	}
	s.terminal, s.cmd = terminal, cmd
	go func() {
		buffer := make([]byte, 32<<10)
		for {
			n, err := terminal.Read(buffer)
			if n > 0 {
				s.Output.Write(buffer[:n])
			}
			if err != nil {
				break
			}
			time.Sleep(4 * time.Millisecond) // collect more before waking up again
		}
		cmd.Wait()
		s.mu.Lock()
		s.terminal = nil
		terminal.Close()
		s.mu.Unlock()
		s.Output.Write([]byte("\r\n[The shell ended. Press Enter for a new one.]\r\n"))
	}()
	return nil
}

func (s *Shell) Input(text string) error {
	if err := s.Ensure(); err != nil {
		return err
	}
	s.mu.Lock()
	terminal := s.terminal
	s.mu.Unlock()
	if terminal == nil {
		return nil
	}
	_, err := terminal.WriteString(text)
	return err
}

func (s *Shell) Resize(cols, rows uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cols < 2 || rows < 2 || cols > 1000 || rows > 1000 {
		return
	}
	s.cols, s.rows = cols, rows
	if s.terminal != nil {
		resizeTerminal(s.terminal, cols, rows)
	}
}

func (s *Shell) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminal != nil {
		syscall.Kill(-s.cmd.Process.Pid, syscall.SIGHUP)
	}
}
