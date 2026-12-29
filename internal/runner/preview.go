package runner

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"sync"
	"syscall"
)

const maxFrame = 8 << 20

// Preview holds the newest picture of each window of one program.
type Preview struct {
	mu      sync.Mutex
	conn    net.Conn
	windows map[string]*window
	viewers int
	closed  bool
	onNew   func(names []string)
}

type window struct {
	jpeg    []byte
	changed chan struct{}
}

func NewPreview(onNew func([]string)) *Preview {
	return &Preview{windows: map[string]*window{}, onNew: onNew}
}

// open returns the child's end of the socket. The caller closes it after starting the child.
func (p *Preview) open() (*os.File, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(fds[0])
	syscall.CloseOnExec(fds[1])
	ours := os.NewFile(uintptr(fds[0]), "preview")
	conn, err := net.FileConn(ours)
	ours.Close()
	if err != nil {
		syscall.Close(fds[1])
		return nil, err
	}
	p.conn = conn
	go p.read()
	return os.NewFile(uintptr(fds[1]), "preview-child"), nil
}

func (p *Preview) read() {
	defer p.Close()
	r := bufio.NewReader(p.conn)
	head := make([]byte, 5)
	for {
		if _, err := io.ReadFull(r, head); err != nil {
			return
		}
		length := int(binary.BigEndian.Uint32(head)) - 1
		nameLength := int(head[4])
		if length < nameLength || length > maxFrame {
			return
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		name := string(body[:nameLength])
		p.mu.Lock()
		w := p.windows[name]
		isNew := w == nil && len(p.windows) < 8
		if isNew {
			w = &window{changed: make(chan struct{})}
			p.windows[name] = w
		}
		if w != nil {
			w.jpeg = body[nameLength:]
			close(w.changed)
			w.changed = make(chan struct{})
		}
		p.mu.Unlock()
		if isNew {
			p.onNew(p.Names())
		}
	}
}

func (p *Preview) Names() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	names := make([]string, 0, len(p.windows))
	for n := range p.windows {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Frame returns the newest picture, and a channel that closes when there is a newer one or the
// program ended. ok is false when there will be no more pictures.
func (p *Preview) Frame(name string) (jpeg []byte, changed <-chan struct{}, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.windows[name]
	if w == nil || p.closed {
		return nil, nil, false
	}
	return w.jpeg, w.changed, true
}

func (p *Preview) say(text string) {
	if p.conn != nil && !p.closed {
		io.WriteString(p.conn, text)
	}
}

func (p *Preview) Viewers() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.viewers
}

// Watch counts viewers. The program encodes pictures only while there is at least one.
func (p *Preview) Watch(add int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	was := p.viewers > 0
	p.viewers += add
	if is := p.viewers > 0; is != was {
		p.say(fmt.Sprintf("w%d\n", map[bool]int{true: 1}[is]))
	}
}

func (p *Preview) Key(code int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.say(fmt.Sprintf("k%d\n", code))
}

func (p *Preview) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	if p.conn != nil {
		p.conn.Close()
	}
	for _, w := range p.windows {
		close(w.changed)
		w.changed = make(chan struct{})
	}
}
