package runner

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRing(t *testing.T) {
	r := NewRing(100)
	r.Write([]byte("hello"))
	data, next, changed := r.From(2)
	if string(data) != "llo" || next != 5 {
		t.Fatalf("got %q, %d", data, next)
	}
	r.Write([]byte(strings.Repeat("x", 98)))
	<-changed
	data, next, _ = r.From(5)
	if len(data) > 100 || next != 103 || next-int64(len(data)) <= 0 {
		t.Fatalf("overflow: %d bytes, next %d", len(data), next)
	}
	r.Write([]byte(strings.Repeat("y", 500)))
	if data, next, _ = r.From(0); len(data) != 100 || next != 603 {
		t.Fatalf("huge write: %d bytes, next %d", len(data), next)
	}
	r.Clear()
	if data, next, _ = r.From(603); len(data) != 0 || next != 603 {
		t.Fatal("clear must keep the offset")
	}
}

func newRunner() (*Runner, *int) {
	ends := 0
	return New(func(State) {}, func() { ends++ }), &ends
}

func wait(t *testing.T, r *Runner) State {
	t.Helper()
	for range 1000 {
		if !r.Running() {
			return r.State()
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the program did not end")
	return State{}
}

func text(r *Runner) string { data, _, _ := r.Output.From(0); return string(data) }

func TestInputAndExit(t *testing.T) {
	t.Parallel()
	r, ends := newRunner()
	if err := r.Start(exec.Command("sh", "-c", `printf "name? "; read n; echo "hi $n"; exit 3`), "a.py", "a", false); err != nil {
		t.Fatal(err)
	}
	if r.Start(exec.Command("true"), "b.py", "b", false) != ErrRunning {
		t.Error("a second program could start")
	}
	time.Sleep(50 * time.Millisecond)
	r.Input("Noa\n")
	s := wait(t, r)
	if text(r) != "name? Noa\nhi Noa\n" || !s.Failed || *ends != 1 {
		t.Errorf("got %q, %+v, ends %d", text(r), s, *ends)
	}
}

func TestStop(t *testing.T) {
	t.Parallel()
	r, _ := newRunner()
	r.Start(exec.Command("sh", "-c", `trap 'echo bye; exit 0' INT; while :; do sleep 0.05; done`), "a.py", "a", false)
	time.Sleep(200 * time.Millisecond)
	r.Stop(false)
	if s := wait(t, r); s.Result != "Stopped" || s.Failed || !strings.Contains(text(r), "bye") {
		t.Errorf("got %+v %q", s, text(r))
	}
}

func TestStopStubbornProgram(t *testing.T) {
	t.Parallel()
	r, _ := newRunner()
	r.Start(exec.Command("sh", "-c", `trap '' INT TERM; while :; do sleep 0.05; done`), "a.py", "a", false)
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	r.Stop(false)
	if s := wait(t, r); s.Result != "Stopped by force" || time.Since(start) < 4*time.Second {
		t.Errorf("got %+v after %v", s, time.Since(start))
	}
}

func TestForceStopsChildrenAtOnce(t *testing.T) {
	t.Parallel()
	r, _ := newRunner()
	r.Start(exec.Command("sh", "-c", `trap '' INT TERM; sleep 60 & sleep 60`), "a.py", "a", false)
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	r.Stop(true)
	if time.Since(start) > time.Second || r.Running() {
		t.Error("force stop was slow:", time.Since(start))
	}
}

func TestKillListed(t *testing.T) {
	t.Parallel()
	child := exec.Command("sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "cgroup.procs")
	os.WriteFile(file, fmt.Appendf(nil, "0\n%d\n", child.Process.Pid), 0o644)
	start := time.Now()
	killListed(file) // this list never gets empty, so it also has to give up
	if child.Wait(); time.Since(start) > 5*time.Second {
		t.Error("the process was not killed")
	}
}

func TestSecondProgramRuns(t *testing.T) {
	t.Parallel()
	r, _ := newRunner()
	for i := range 3 {
		if err := r.Start(exec.Command("sh", "-c", "echo hello"), "a.py", "a", false); err != nil {
			t.Fatal(err)
		}
		if s := wait(t, r); s.Result != "Finished" || text(r) != "hello\n" {
			t.Errorf("run %d: %+v %q", i+1, s, text(r))
		}
	}
}

// A program that prints a lot must neither wait for us nor lose its last lines.
func TestFastOutput(t *testing.T) {
	t.Parallel()
	r, _ := newRunner()
	r.Start(exec.Command("sh", "-c", `i=0; while [ $i -lt 20000 ]; do echo "line $i"; i=$((i+1)); done`), "a.py", "a", false)
	wait(t, r)
	if !strings.HasSuffix(text(r), "line 19999\n") {
		t.Errorf("the end is missing: %q", text(r)[max(0, len(text(r))-40):])
	}
}

func TestShell(t *testing.T) {
	t.Parallel()
	s := NewShell(func() *exec.Cmd { return exec.Command("/bin/sh") })
	s.Resize(77, 20)
	if err := s.Input("cd /; stty size; echo now=$PWD\n"); err != nil {
		t.Fatal(err)
	}
	has := func(want string) bool {
		for range 300 {
			if data, _, _ := s.Output.From(0); strings.Contains(string(data), want) {
				return true
			}
			time.Sleep(10 * time.Millisecond)
		}
		return false
	}
	if !has("now=/") || !has("20 77") {
		data, _, _ := s.Output.From(0)
		t.Errorf("got %q", data)
	}
	s.Input("exit\n")
	if !has("shell ended") {
		t.Error("the end of the shell was not noticed")
	}
}

func TestPlainText(t *testing.T) {
	if got := string(PlainText([]byte("\x1b[1;31mred\x1b[0m\r\n\x1b]0;title\x07$ \x1b[?2004hls\r\n"))); got != "red\n$ ls\n" {
		t.Errorf("got %q", got)
	}
}
