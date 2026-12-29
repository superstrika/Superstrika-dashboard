// Package runner starts programs, helpers and the shell, and carries their output.
package runner

import "sync"

// Ring keeps the newest output in memory. Offsets count from the first byte ever written.
type Ring struct {
	mu      sync.Mutex
	max     int
	data    []byte
	start   int64
	changed chan struct{}
}

func NewRing(max int) *Ring { return &Ring{max: max, changed: make(chan struct{})} }

func (r *Ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(p)
	if n > r.max {
		r.start += int64(n - r.max)
		p = p[n-r.max:]
	}
	if over := len(r.data) + len(p) - r.max; over > 0 {
		// Drop a quarter at once, so a full buffer is not moved for every line.
		drop := min(len(r.data), max(over, r.max/4))
		r.data = r.data[:copy(r.data, r.data[drop:])]
		r.start += int64(drop)
	}
	r.data = append(r.data, p...)
	close(r.changed)
	r.changed = make(chan struct{})
	return n, nil
}

// Clear forgets the text. Offsets go on counting, so readers notice.
func (r *Ring) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.start += int64(len(r.data))
	r.data = nil
	close(r.changed)
	r.changed = make(chan struct{})
}

// From returns the bytes since offset, the offset after them, and a channel that closes on new
// output. If that part is gone already, it starts at the oldest byte left.
func (r *Ring) From(offset int64) (data []byte, next int64, changed <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	end := r.start + int64(len(r.data))
	if offset < r.start || offset > end {
		offset = r.start
	}
	return append([]byte(nil), r.data[offset-r.start:]...), end, r.changed
}
