package runner

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// Agent is a Python helper that takes JSON commands. It only lives while a page needs it.
type Agent struct {
	Preview *Preview

	mu      sync.Mutex
	writeMu sync.Mutex
	stdin   io.WriteCloser
	cmd     *exec.Cmd
	waiting map[int]chan json.RawMessage
	nextID  int
	done    chan struct{}
	errTail *Ring
}

// StartAgent runs a helper. onEvent gets every message that is not an answer.
func StartAgent(cmd *exec.Cmd, preview *Preview, onEvent func(json.RawMessage)) (*Agent, error) {
	a := &Agent{Preview: preview, cmd: cmd, waiting: map[int]chan json.RawMessage{},
		done: make(chan struct{}), errTail: NewRing(8192)}
	var err error
	if a.stdin, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = a.errTail
	cmd.WaitDelay = time.Second
	setGroup(cmd, "tools")
	var child *os.File
	if preview != nil {
		if child, err = preview.open(); err != nil {
			return nil, err
		}
		cmd.ExtraFiles = []*os.File{child}
		cmd.Env = append(cmd.Env, "SSC_PREVIEW_FD=3")
	}
	err = cmd.Start()
	if child != nil {
		child.Close()
	}
	if err != nil {
		if preview != nil {
			preview.Close()
		}
		return nil, err
	}
	go func() {
		lines := bufio.NewScanner(stdout)
		lines.Buffer(nil, 1<<20)
		for lines.Scan() {
			line := append(json.RawMessage(nil), lines.Bytes()...)
			var head struct {
				ID *int `json:"id"`
			}
			if json.Unmarshal(line, &head) != nil {
				continue
			}
			if head.ID == nil {
				onEvent(line)
				continue
			}
			a.mu.Lock()
			answer := a.waiting[*head.ID]
			delete(a.waiting, *head.ID)
			a.mu.Unlock()
			if answer != nil {
				answer <- line
			}
		}
		cmd.Wait()
		if preview != nil {
			preview.Close()
		}
		close(a.done)
	}()
	return a, nil
}

func (a *Agent) Done() <-chan struct{} { return a.done }

// Errors returns the end of the helper's error output.
func (a *Agent) Errors() string {
	text, _, _ := a.errTail.From(0)
	return string(text)
}

// Call sends a command and waits for the answer.
func (a *Agent) Call(message map[string]any, timeout time.Duration) (json.RawMessage, error) {
	answer := make(chan json.RawMessage, 1)
	a.mu.Lock()
	a.nextID++
	id := a.nextID
	a.waiting[id] = answer
	a.mu.Unlock()
	message["id"] = id
	line, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	a.writeMu.Lock()
	_, err = a.stdin.Write(append(line, '\n'))
	a.writeMu.Unlock()
	if err != nil {
		return nil, errors.New("the hardware helper has stopped")
	}
	select {
	case m := <-answer:
		return m, nil
	case <-a.done:
		return nil, errors.New("the hardware helper stopped: " + lastLine(a.Errors()))
	case <-time.After(timeout):
		a.mu.Lock()
		delete(a.waiting, id)
		a.mu.Unlock()
		return nil, errors.New("the hardware helper did not answer in time")
	}
}

// Stop lets the helper release its pins, then makes sure it is gone.
func (a *Agent) Stop() {
	a.stdin.Close()
	select {
	case <-a.done:
	case <-time.After(1500 * time.Millisecond):
		syscall.Kill(-a.cmd.Process.Pid, syscall.SIGKILL)
		<-a.done
	}
}

func lastLine(text string) string {
	end := len(text)
	for end > 0 && text[end-1] == '\n' {
		end--
	}
	start := end
	for start > 0 && text[start-1] != '\n' {
		start--
	}
	return text[start:end]
}
