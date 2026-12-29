package hw

import (
	"crypto/rand"
	"path/filepath"
	"sync"
	"time"

	"superstrika/console/internal/config"
)

// Alert is a pop-up. It stays until someone dismisses it.
type Alert struct {
	ID     string    `json:"id"`
	Kind   string    `json:"kind"`  // "voltage", "reboot", "battery-warning" or "battery-low"
	Level  string    `json:"level"` // "warning", or empty for a serious alert
	Title  string    `json:"title"`
	Text   string    `json:"text"`
	Time   time.Time `json:"time"`
	Count  int       `json:"count"`
	Detail []string  `json:"detail,omitempty"`
}

// VoltEvent remembers a low-voltage moment, to explain a reboot that follows.
type VoltEvent struct {
	Boot   string    `json:"boot"`
	Time   time.Time `json:"time"`
	Uptime float64   `json:"uptime"`
}

type Alerts struct {
	mu     sync.Mutex
	path   string
	notify func(Alert)
	// OnClear is told about alerts that ended by themselves.
	OnClear func(id string)
	saved   struct {
		Open []Alert     `json:"open"`
		Volt []VoltEvent `json:"volt"`
	}
	lastSave time.Time
}

func NewAlerts(dir string, notify func(Alert)) *Alerts {
	a := &Alerts{path: filepath.Join(dir, "alerts.json"), notify: notify}
	config.ReadJSON(a.path, &a.saved) // a missing or broken file only loses old alerts
	return a
}

func (a *Alerts) List() []Alert {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Alert{}, a.saved.Open...)
}

func (a *Alerts) Volt(boot string) []VoltEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	var found []VoltEvent
	for _, e := range a.saved.Volt {
		if e.Boot == boot {
			found = append(found, e)
		}
	}
	return found
}

func (a *Alerts) save() {
	a.lastSave = time.Now()
	config.WriteJSON(a.path, a.saved)
}

// merges says whether a repeated alert updates the open one instead of adding another.
func merges(old, next Alert) bool {
	switch {
	case old.Kind != next.Kind:
		return false
	case next.Kind == "voltage":
		return next.Time.Sub(old.Time) < 10*time.Minute
	}
	return next.Kind == "battery-warning" || next.Kind == "battery-low"
}

// Clear removes open alerts of one kind, because their cause is gone.
func (a *Alerts) Clear(kind string) {
	a.mu.Lock()
	var kept []Alert
	var gone []string
	for _, alert := range a.saved.Open {
		if alert.Kind == kind {
			gone = append(gone, alert.ID)
		} else {
			kept = append(kept, alert)
		}
	}
	if gone != nil {
		a.saved.Open = kept
		a.save()
	}
	a.mu.Unlock()
	for _, id := range gone {
		if a.OnClear != nil {
			a.OnClear(id)
		}
	}
}

// Add shows an alert, or updates the open one of the same kind.
func (a *Alerts) Add(alert Alert) {
	alert.ID, alert.Count = rand.Text(), 1
	if alert.Time.IsZero() {
		alert.Time = time.Now()
	}
	a.mu.Lock()
	isNew := true
	for i := range a.saved.Open {
		old := &a.saved.Open[i]
		if merges(*old, alert) {
			old.Count++
			old.Time, old.Text = alert.Time, alert.Text
			alert, isNew = *old, false
			break
		}
	}
	if isNew {
		a.saved.Open = append(a.saved.Open, alert)
		if n := len(a.saved.Open); n > 20 {
			a.saved.Open = a.saved.Open[n-20:]
		}
	}
	// Tell the browsers before touching the SD card, which may be slow.
	a.mu.Unlock()
	a.notify(alert)
	a.mu.Lock()
	defer a.mu.Unlock()
	if isNew || time.Since(a.lastSave) > time.Minute {
		a.save()
	}
}

// AddVolt records a low-voltage moment, writing to disk at most every ten seconds.
func (a *Alerts) AddVolt(e VoltEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.saved.Volt = append(a.saved.Volt, e)
	if n := len(a.saved.Volt); n > 50 {
		a.saved.Volt = a.saved.Volt[n-50:]
	}
	if time.Since(a.lastSave) > 10*time.Second {
		a.save()
	}
}

func (a *Alerts) Dismiss(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, alert := range a.saved.Open {
		if alert.ID == id {
			a.saved.Open = append(a.saved.Open[:i], a.saved.Open[i+1:]...)
			a.save()
			return
		}
	}
}
