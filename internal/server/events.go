package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"superstrika/console/internal/runner"
)

type event struct {
	name string
	data []byte
}

// hub passes events to every open page.
type hub struct {
	mu    sync.Mutex
	pages map[chan event]bool
}

func (h *hub) send(name string, value any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.pages) == 0 {
		return
	}
	data, _ := json.Marshal(value)
	for page := range h.pages {
		select {
		case page <- event{name, data}:
		default: // a page that does not keep up loses events, nothing waits for it
		}
	}
}

func (h *hub) join() chan event {
	page := make(chan event, 64)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pages == nil {
		h.pages = map[chan event]bool{}
	}
	h.pages[page] = true
	return page
}

func (h *hub) leave(page chan event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.pages, page)
}

// follower sends the new part of one output buffer, collected over delay.
type follower struct {
	name    string
	ring    *runner.Ring
	offset  int64
	delay   time.Duration
	changed <-chan struct{}
	timer   <-chan time.Time
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) error {
	rc := http.NewResponseController(w)
	page := s.hub.join()
	defer s.hub.leave(page)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")

	// Exactly one of the two may be followed: the Runner page or the Console page shows it.
	f := &follower{name: "output"}
	switch r.URL.Query().Get("follow") {
	case "run":
		f.ring, f.delay = s.Runner.Output, 250*time.Millisecond
	case "shell":
		if err := s.Shell.Ensure(); err != nil {
			return err
		}
		f.ring, f.delay = s.Shell.Output, 15*time.Millisecond
	}
	fmt.Sscan(r.Header.Get("Last-Event-ID"), &f.offset) // set by the browser when it reconnects

	put := func(name string, data []byte) error {
		rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data); err != nil {
			return err
		}
		return rc.Flush()
	}
	flush := func() error {
		if f.ring == nil {
			return nil
		}
		data, next, changed := f.ring.From(f.offset)
		reset := f.offset > 0 && next-int64(len(data)) != f.offset
		f.offset, f.changed, f.timer = next, changed, nil
		if len(data) == 0 && !reset {
			return nil
		}
		message, _ := json.Marshal(map[string]any{"data": base64.StdEncoding.EncodeToString(data), "reset": reset})
		rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if _, err := fmt.Fprintf(w, "id: %d\n", next); err != nil {
			return err
		}
		return put(f.name, message)
	}
	state, _ := json.Marshal(s.Runner.State())
	if put("run", state) != nil {
		return errDone
	}
	open, _ := json.Marshal(s.Alerts.List())
	if put("alerts", open) != nil || flush() != nil {
		return errDone
	}
	beat := time.NewTicker(30 * time.Second)
	defer beat.Stop()
	for {
		var err error
		select {
		case <-r.Context().Done():
			return errDone
		case e := <-page:
			err = put(e.name, e.data)
		case <-f.changed:
			f.changed, f.timer = nil, time.After(f.delay)
		case <-f.timer:
			err = flush()
		case <-beat.C:
			err = put("beat", []byte("0"))
		}
		if err != nil {
			return errDone
		}
	}
}

// stream sends the newest pictures of a window as motion JPEG. It skips pictures while the network
// is slow.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) error {
	var p *runner.Preview
	if r.URL.Query().Get("from") == "camera" {
		s.useMu.Lock()
		if s.camera != nil {
			p = s.camera.Preview
		}
		s.useMu.Unlock()
	} else {
		p = s.Runner.Preview()
	}
	name := r.URL.Query().Get("window")
	if p == nil {
		return httpError{http.StatusNotFound, "There is no picture"}
	}
	p.Watch(1)
	defer p.Watch(-1)
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
	w.Header().Set("Cache-Control", "no-store")
	for {
		jpeg, changed, ok := p.Frame(name)
		if !ok {
			return errDone
		}
		rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprintf(w, "--frame\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(jpeg))
		w.Write(jpeg)
		// The closing boundary makes the browser show this picture now, not when the next one comes.
		if _, err := w.Write([]byte("\r\n--frame\r\n")); err != nil || rc.Flush() != nil {
			return errDone
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return errDone
		}
	}
}

func attachment(w http.ResponseWriter, name string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(name, `"`, "")+`"`)
}
