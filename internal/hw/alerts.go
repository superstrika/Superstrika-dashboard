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
	Kind   string    `json:"kind"` // "voltage" or "reboot"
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
	saved  struct {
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

// Add shows an alert. A second alert of the same kind within ten minutes updates the first one.
func (a *Alerts) Add(alert Alert) {
	alert.ID, alert.Count = rand.Text(), 1
	if alert.Time.IsZero() {
		alert.Time = time.Now()
	}
	a.mu.Lock()
	isNew := true
	for i := range a.saved.Open {
		old := &a.saved.Open[i]
		if old.Kind == alert.Kind && alert.Kind == "voltage" && alert.Time.Sub(old.Time) < 10*time.Minute {
			old.Count++
			old.Time = alert.Time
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
