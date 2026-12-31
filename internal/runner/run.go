package runner

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// State describes the current or the last program.
type State struct {
	ID       int       `json:"id"`
	Running  bool      `json:"running"`
	Stopping bool      `json:"stopping"`
	Path     string    `json:"path"`
	Command  string    `json:"command"`
	Started  time.Time `json:"started"`
	Seconds  float64   `json:"seconds"`
	Result   string    `json:"result"`
	Failed   bool      `json:"failed"`
	Windows  []string  `json:"windows"`
	Preview  bool      `json:"preview"`
}

// Runner runs one program at a time.
type Runner struct {
	Output *Ring

	mu      sync.Mutex
	state   State
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	preview *Preview
	done    chan struct{}
	killed  bool

	onState func(State)
	onEnd   func() // runs after the program is gone and before the state changes to stopped
}

func New(onState func(State), onEnd func()) *Runner {
	return &Runner{Output: NewRing(2 << 20), onState: onState, onEnd: onEnd}
}

func (r *Runner) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshot()
}

func (r *Runner) snapshot() State {
	s := r.state
	if s.Running {
		s.Seconds = time.Since(s.Started).Seconds()
	}
	s.Windows = []string{}
	if r.preview != nil {
		s.Windows = r.preview.Names()
	}
	return s
}

func (r *Runner) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state.Running
}

func (r *Runner) Preview() *Preview {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.preview
}

func (r *Runner) changed() { r.onState(r.State()) }

var ErrRunning = errors.New("A program is running. Stop it first")

// Start runs cmd. Its output goes through a large pipe that is emptied at most ten times a second:
// the program hardly ever waits for the dashboard, and the dashboard hardly ever wakes up.
func (r *Runner) Start(cmd *exec.Cmd, path, shown string, withPreview bool) error {
	r.mu.Lock()
	if r.state.Running {
		r.mu.Unlock()
		return ErrRunning
	}
	err := r.start(cmd, path, shown, withPreview)
	r.mu.Unlock()
	if err == nil {
		r.changed()
	}
	return err
}

func (r *Runner) start(cmd *exec.Cmd, path, shown string, withPreview bool) error {
	out, in, err := os.Pipe()
	if err != nil {
		return err
	}
	defer in.Close()
	growPipe(in)
	cmd.Stdout, cmd.Stderr = in, in
	stdin, err := cmd.StdinPipe()
	if err != nil {
		out.Close()
		return err
	}
	setGroup(cmd, "run")
	var preview *Preview
	if withPreview {
		preview = NewPreview(func([]string) { r.changed() })
		child, err := preview.open()
		if err != nil {
			out.Close()
			return err
		}
		defer child.Close()
		cmd.ExtraFiles = []*os.File{child}
		cmd.Env = append(cmd.Env, "SSC_PREVIEW_FD=3")
	}
	if err := cmd.Start(); err != nil {
		out.Close()
		if preview != nil {
			preview.Close()
		}
		return err
	}
	if r.preview != nil {
		r.preview.Close()
	}
	r.Output.Clear()
	r.cmd, r.stdin, r.preview, r.killed, r.done = cmd, stdin, preview, false, make(chan struct{})
	r.state = State{ID: r.state.ID + 1, Running: true, Path: path, Command: shown, Started: time.Now(), Preview: withPreview}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		defer out.Close()
		buffer := make([]byte, 64<<10)
		for {
			n, err := out.Read(buffer)
			if n > 0 {
				r.Output.Write(buffer[:n])
			}
			if err != nil {
				return
			}
			if n < len(buffer) {
				time.Sleep(100 * time.Millisecond)
			}
		}
	}()
	go r.wait(cmd, out, drained, r.done)
	return nil
}

func (r *Runner) wait(cmd *exec.Cmd, out *os.File, drained, done chan struct{}) {
	err := cmd.Wait()
	killGroup(cmd, "run") // whatever the program left behind
	out.SetReadDeadline(time.Now().Add(2 * time.Second))
	<-drained
	r.onEnd()

	r.mu.Lock()
	r.state.Seconds = time.Since(r.state.Started).Seconds()
	r.state.Running = false
	r.state.Failed = err != nil && !r.state.Stopping
	var exit *exec.ExitError
	switch {
	case r.killed:
		r.state.Result = "Stopped by force"
	case r.state.Stopping:
		r.state.Result = "Stopped"
	case err == nil:
		r.state.Result = "Finished"
	case errors.As(err, &exit) && exit.ExitCode() < 0:
		r.state.Result = "Ended by signal: " + exit.Sys().(syscall.WaitStatus).Signal().String()
	default:
		r.state.Result = fmt.Sprintf("Failed (%v)", err)
	}
	r.state.Stopping = false
	if r.preview != nil {
		r.preview.Close()
	}
	r.mu.Unlock()
	close(done)
	r.changed()
}

// Input sends text to the program and shows it in the output, as a terminal would.
func (r *Runner) Input(text string) error {
	r.mu.Lock()
	running, stdin := r.state.Running, r.stdin
	r.mu.Unlock()
	if !running {
		return errors.New("no program is running")
	}
	r.Output.Write([]byte(text))
	_, err := io.WriteString(stdin, text)
	return err
}

// Stop asks with Ctrl+C, then with SIGTERM, then uses force. With force it does not ask.
func (r *Runner) Stop(force bool) {
	r.mu.Lock()
	if !r.state.Running {
		r.mu.Unlock()
		return
	}
	cmd, done, already := r.cmd, r.done, r.state.Stopping
	r.state.Stopping = true
	r.killed = r.killed || force
	r.mu.Unlock()
	kill := func() {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		killGroup(cmd, "run")
		<-done
	}
	if force {
		kill()
		return
	}
	if already {
		return
	}
	r.changed()
	go func() {
		for _, step := range []struct {
			signal syscall.Signal
			wait   time.Duration
		}{{syscall.SIGINT, 3 * time.Second}, {syscall.SIGTERM, 2 * time.Second}} {
			syscall.Kill(-cmd.Process.Pid, step.signal)
			select {
			case <-done:
				return
			case <-time.After(step.wait):
			}
		}
		r.mu.Lock()
		r.killed = true
		r.mu.Unlock()
		kill()
	}()
}

// killListed ends the processes in a cgroup.procs file, and looks again for ones they started meanwhile.
// Writing to cgroup.kill would be simpler, but some 6.x kernels then also kill every program that is
// started in that cgroup later (see kill_seq in the kernel's cgroup.c).
func killListed(file string) {
	for range 50 {
		list, err := os.ReadFile(file)
		if err != nil || len(list) == 0 {
			return
		}
		for _, line := range strings.Fields(string(list)) {
			// 0 and 1 are not programs: 0 would be the dashboard's own process group.
			if pid, err := strconv.Atoi(line); err == nil && pid > 1 {
				syscall.Kill(pid, syscall.SIGKILL)
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
}
