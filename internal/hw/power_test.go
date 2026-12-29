package hw

import (
	"math"
	"testing"

	"superstrika/console/internal/config"
)

// chip behaves like an ADS1x15. intruder, when set, changes the input once in the middle.
type chip struct {
	settings uint16
	volts    [4]float64
	intruder int
	writes   int
}

func (c *chip) write(register uint8, v uint16) error {
	c.settings = v
	c.writes++
	return nil
}

func (c *chip) read(register uint8) (uint16, error) {
	if c.intruder > 0 && c.writes == 1 {
		c.settings = c.settings&^0x3000 | uint16(c.intruder)<<12
		c.intruder = 0
	}
	if register == 1 {
		return c.settings | adcReady, nil
	}
	return uint16(int16(math.Round(c.volts[c.settings>>12&3] / 6.144 * 32768))), nil
}

func TestConvert(t *testing.T) {
	for input, want := range []float64{3.15, 0.5, -0.2, 5} {
		c := &chip{volts: [4]float64{3.15, 0.5, -0.2, 5}}
		if got, err := convert(c, input); err != nil || math.Abs(got-want) > 0.001 {
			t.Errorf("A%d: got %v %v, want %v", input, got, err, want)
		}
	}
	c := &chip{volts: [4]float64{3, 1, 0, 0}, intruder: 1}
	if got, err := convert(c, 0); err != nil || math.Abs(got-3) > 0.001 || c.writes != 2 {
		t.Errorf("another program switched the input: got %v %v after %d tries", got, err, c.writes)
	}
}

func TestBatteryAlerts(t *testing.T) {
	c := config.Default().Power
	open := ""
	alerts := NewAlerts(t.TempDir(), func(Alert) {})
	var g batteryGuard
	for _, step := range []struct {
		volts []float64
		want  string
		why   string
	}{
		{[]float64{12, 12, 12}, "", "full"},
		{[]float64{11.0, 12, 11.0, 11.0, 12}, "", "motors start: short drops do not count"},
		{[]float64{11.4, 11.4, 11.4}, "", "exactly at the limit is not below it"},
		{[]float64{11.39, 11.39}, "", "not confirmed yet"},
		{[]float64{11.39}, "battery-warning", "below 11.4"},
		{[]float64{11.5, 11.5, 11.5}, "battery-warning", "just above the limit again"},
		{[]float64{11.05, 11.2, 11.05, 11.2}, "battery-warning", "not steadily below 11.1"},
		{[]float64{11.09, 11.09, 11.09}, "battery-low", "below 11.1"},
		{[]float64{0.1, 0.1, 0.1}, "battery-low", "battery taken out"},
		{[]float64{12.4, 12.4, 12.4}, "", "charged battery"},
		{[]float64{10.9, 10.9, 10.9}, "battery-low", "straight to empty"},
	} {
		for _, v := range step.volts {
			g.check(v, c, alerts)
		}
		open = ""
		for _, a := range alerts.List() {
			open += a.Kind
		}
		if open != step.want {
			t.Errorf("%s: got %q, want %q", step.why, open, step.want)
		}
	}
	// After a restart with a charged battery, the saved alert goes away.
	var fresh batteryGuard
	for range 3 {
		fresh.check(12.3, c, alerts)
	}
	if len(alerts.List()) != 0 {
		t.Error("an old battery alert stayed")
	}
}

func TestPowerMeter(t *testing.T) {
	c := config.Default().Power
	running := false
	h := New(true, NewAlerts(t.TempDir(), func(Alert) {}))
	p := NewPowerMeter(h, func() config.Power { return c }, func() bool { return running })
	if m := p.Now(); m.Used || m.Battery != nil {
		t.Errorf("nothing is connected: %+v", m)
	}
	c.Battery, c.Current = config.Meter{Input: 0, Factor: 4}, config.Meter{Input: 2, Factor: 10, Offset: 2.5}
	h.SetFakeADC([4]float64{2.8, 0, 2.7, 0})
	p = NewPowerMeter(h, func() config.Power { return c }, func() bool { return running })
	m := p.Now()
	if m.Battery == nil || math.Abs(*m.Battery-11.2) > 0.05 || m.State != "warning" || m.Kicker != nil || math.Abs(*m.Current-2) > 0.1 {
		t.Errorf("got %+v", m)
	}
	running = true
	h.SetFakeADC([4]float64{})
	if again := p.Now(); *again.Battery != *m.Battery || !again.Slow {
		t.Error("opening the page during a run must not touch the ADC")
	}
}

func TestBatteryLevel(t *testing.T) {
	for v, want := range map[float64]int{12.6: 100, 13: 100, 11.4: 40, 9: 0} {
		if got := BatteryLevel(v, 3); got != want {
			t.Errorf("%v V: got %d %%, want %d", v, got, want)
		}
	}
	if got := BatteryLevel(11.1, 3); got < 10 || got > 20 {
		t.Errorf("11.1 V: got %d %%", got)
	}
}
