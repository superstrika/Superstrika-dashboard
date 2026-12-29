package hw

import (
	"errors"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"superstrika/console/internal/config"
)

// adc is the part of an ADS1x15 that convert needs. Register 0 is the result, 1 the settings.
type adc interface {
	read(register uint8) (uint16, error)
	write(register uint8, value uint16) error
}

const (
	adcReady = 0x8000 // read: no conversion is running. write: start one
	// one input to ground, +-6.144 V, single conversion, 128 per second (1600 on an ADS1015),
	// comparator off
	adcSettings = 0x4000 | 0x0100 | 0x0080 | 0x0003
)

var errADCBusy = errors.New("something else keeps using it")

// convert measures one input in volts. The chip has one converter for four inputs, and the robot
// code may use it too. So this waits for a free moment, and checks that the result is its own.
func convert(a adc, input int) (float64, error) {
	want := uint16(adcSettings | input<<12)
	ready := func() (uint16, bool, error) {
		for range 12 {
			v, err := a.read(1)
			if err != nil || v&adcReady != 0 {
				return v, err == nil, err
			}
			time.Sleep(time.Millisecond)
		}
		return 0, false, nil
	}
	for range 4 {
		if _, _, err := ready(); err != nil {
			return 0, err
		}
		if err := a.write(1, want|adcReady); err != nil {
			return 0, err
		}
		time.Sleep(8 * time.Millisecond)
		settings, ok, err := ready()
		if err != nil {
			return 0, err
		}
		if !ok || settings != want|adcReady {
			continue
		}
		raw, err := a.read(0)
		return float64(int16(raw)) * 6.144 / 32768, err
	}
	return 0, errADCBusy
}

func (h *HW) SetFakeADC(volts [4]float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.FakeADC = volts
}

func (h *HW) adc(bus, address int, inputs []int) ([]float64, error) {
	if !h.Fake {
		return readADC(bus, address, inputs)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	volts := make([]float64, len(inputs))
	for i, input := range inputs {
		volts[i] = h.FakeADC[input] * (1 + (rand.Float64()-0.5)/500)
	}
	return volts, nil
}

// Measurement is one reading. A missing value is nil.
type Measurement struct {
	Used    bool      `json:"used"`
	Time    time.Time `json:"time"`
	Battery *float64  `json:"battery"`
	Level   *int      `json:"level"` // percent
	State   string    `json:"state"` // "ok", "warning", "low", or "none" when no battery is connected
	Kicker  *float64  `json:"kicker"`
	Current *float64  `json:"current"`
	Paused  bool      `json:"paused"`
	Slow    bool      `json:"slow"` // a program runs, so this is up to watchEvery old
	Error   string    `json:"error"`
	Warn    float64   `json:"warn"`
	Alarm   float64   `json:"alarm"`
}

const (
	watchEvery = 5 * time.Second
	// Starting motors pull the voltage down for a moment. Only this many readings in a row count.
	confirmations = 3
	recovery      = 0.2 // volts above a limit before it can trigger again
	noBattery     = 3.0 // below this, the Pi runs from another supply
)

type PowerMeter struct {
	hw      *HW
	config  func() config.Power
	running func() bool

	mu   sync.Mutex // one reading at a time
	last Measurement

	guard batteryGuard
}

func NewPowerMeter(h *HW, get func() config.Power, running func() bool) *PowerMeter {
	return &PowerMeter{hw: h, config: get, running: running}
}

// Now returns a fresh reading, or the last one of Watch while a program runs.
func (p *PowerMeter) Now() Measurement {
	if p.running() {
		p.mu.Lock()
		defer p.mu.Unlock()
		m, c := p.last, p.config()
		m.Used, m.Warn, m.Alarm, m.Slow, m.Paused = c.Used(), c.Warn, c.Alarm, true, !c.DuringRun
		return m
	}
	return p.measure()
}

func (p *PowerMeter) measure() Measurement {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.config()
	if time.Since(p.last.Time) < 150*time.Millisecond && p.last.Error == "" {
		return p.last // several open pages share one reading
	}
	m := Measurement{Used: c.Used(), Time: time.Now(), State: "none", Warn: c.Warn, Alarm: c.Alarm}
	var inputs []int
	var meters []config.Meter
	var targets []**float64
	for _, x := range []struct {
		meter  config.Meter
		target **float64
	}{{c.Battery, &m.Battery}, {c.Kicker, &m.Kicker}, {c.Current, &m.Current}} {
		if x.meter.Input >= 0 {
			inputs, meters, targets = append(inputs, x.meter.Input), append(meters, x.meter), append(targets, x.target)
		}
	}
	if len(inputs) > 0 {
		volts, err := p.hw.adc(c.Bus, c.Address, inputs)
		if err != nil {
			m.Error = "The power could not be measured: " + err.Error()
		}
		for i, v := range volts {
			value := (v - meters[i].Offset) * meters[i].Factor
			*targets[i] = &value
		}
	}
	if m.Battery != nil && *m.Battery >= noBattery {
		level := BatteryLevel(*m.Battery, c.Cells)
		m.Level = &level
		m.State = [...]string{"ok", "warning", "low"}[rank(*m.Battery, c)]
	}
	p.last = m
	return m
}

// Average reads one input for calibration.
func (p *PowerMeter) Average(bus, address, input int) (float64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	const n = 16
	volts, err := p.hw.adc(bus, address, slices.Repeat([]int{input}, n))
	sum := 0.0
	for _, v := range volts {
		sum += v
	}
	return sum / n, err
}

// Watch blocks. It checks the battery all the time, also when no page is open.
func (p *PowerMeter) Watch() {
	failed := ""
	for {
		wait := watchEvery
		c := p.config()
		if c.Battery.Input >= 0 && (c.DuringRun || !p.running()) {
			m := p.measure()
			if m.Error != failed && m.Error != "" {
				log.Print(m.Error)
			}
			failed = m.Error
			if m.Battery != nil && p.guard.check(*m.Battery, c, p.hw.Alerts) {
				wait = time.Second
			}
		} else if c.Used() && c.DuringRun && p.running() {
			p.measure()
		}
		time.Sleep(wait)
	}
}

func rank(v float64, c config.Power) int {
	switch {
	case v < c.Alarm:
		return 2
	case v < c.Warn:
		return 1
	}
	return 0
}

// batteryGuard decides when to show and when to end an alert.
type batteryGuard struct {
	state   int // 0 ok, 1 warning shown, 2 alert shown
	settled bool
	streak  []float64
}

// check returns true when it wants the next reading soon, to confirm a change.
func (g *batteryGuard) check(v float64, c config.Power, alerts *Alerts) bool {
	if v < noBattery {
		g.streak = nil
		return false
	}
	next := rank(v, c)
	if next < g.state && v < [...]float64{0, c.Warn, c.Alarm}[g.state]+recovery {
		next = g.state
	}
	if next == g.state && g.settled {
		g.streak = nil
		return false
	}
	// A reading in the other direction starts over.
	if n := len(g.streak); n > 0 && (rank(g.streak[n-1], c) > g.state) != (next > g.state) {
		g.streak = nil
	}
	g.streak = append(g.streak, v)
	if len(g.streak) < confirmations {
		return true
	}
	best := slices.Max(g.streak) // the change that all of them agree on
	g.streak = nil
	g.settled = true
	if next > g.state {
		next = rank(best, c)
	}
	g.state = next
	switch next {
	case 0:
		alerts.Clear("battery-warning")
		alerts.Clear("battery-low")
	case 1:
		alerts.Clear("battery-low")
		alerts.Add(Alert{Kind: "battery-warning", Level: "warning", Title: "Battery is getting low",
			Text: fmt.Sprintf("The battery is at %.2f V, below %.2f V. Charge or change it soon.", v, c.Warn)})
	case 2:
		alerts.Clear("battery-warning")
		alerts.Add(Alert{Kind: "battery-low", Title: "Battery is empty",
			Text: fmt.Sprintf("The battery is at %.2f V, below %.2f V. Stop the robot and change the battery now, or it may be damaged.", v, c.Alarm)})
	}
	return false
}

// Resting voltage of one LiPo cell. Under load the voltage is lower, so the level reads lower too.
var cellCurve = []struct{ volts, percent float64 }{
	{3.27, 0}, {3.61, 5}, {3.69, 10}, {3.73, 20}, {3.77, 30}, {3.80, 40}, {3.84, 50},
	{3.87, 60}, {3.95, 70}, {4.02, 80}, {4.11, 90}, {4.20, 100},
}

// BatteryLevel estimates the charge in percent.
func BatteryLevel(volts float64, cells int) int {
	v := volts / float64(cells)
	if v <= cellCurve[0].volts {
		return 0
	}
	for i := 1; i < len(cellCurve); i++ {
		a, b := cellCurve[i-1], cellCurve[i]
		if v < b.volts {
			return int(math.Round(a.percent + (b.percent-a.percent)*(v-a.volts)/(b.volts-a.volts)))
		}
	}
	return 100
}
