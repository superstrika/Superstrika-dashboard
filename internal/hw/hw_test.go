package hw

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestExplainReboot(t *testing.T) {
	quiet := "1000.0 pi systemd[1]: Started something."
	at := func(second int, text string) string { return fmt.Sprintf("%d.5 pi kernel: %s", second, text) }
	volt := []VoltEvent{{Time: time.Unix(990, 0), Uptime: 600}}
	for name, c := range map[string]struct {
		e    Evidence
		want string
	}{
		"panic":            {Evidence{Journal: []string{at(900, "Undervoltage detected!"), at(1000, "Kernel panic - not syncing")}}, "kernel crash"},
		"voltage at end":   {Evidence{Journal: []string{at(990, "hwmon hwmon1: Undervoltage detected!"), quiet}}, "low voltage. The power"},
		"old voltage":      {Evidence{Journal: []string{at(100, "Undervoltage detected!"), quiet}}, "unknown reason"},
		"heat":             {Evidence{Journal: []string{at(999, "thermal thermal_zone0: critical temperature reached")}}, "overheating"},
		"memory":           {Evidence{Journal: []string{at(999, "Out of memory: Killed process 12 (python)")}}, "running out of memory"},
		"only our event":   {Evidence{Volt: volt}, "low voltage (probably)"},
		"power on reset":   {Evidence{Reset: 0x1000, Journal: []string{quiet}}, "loss of power (probably)"},
		"warm reset":       {Evidence{Reset: 0x1020 &^ 0x1000, Journal: []string{quiet}}, "The log just stops"},
		"nothing is known": {Evidence{}, "previous system log was not saved"},
	} {
		if got, _ := ExplainReboot(c.e); !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want it to contain %q", name, got, c.want)
		}
	}
}

func TestBootWatch(t *testing.T) {
	dir := t.TempDir()
	shown := make(chan Alert, 5)
	alerts := NewAlerts(dir, func(a Alert) { shown <- a })
	gather := func(string) Evidence { return Evidence{} }
	expect := func(step string, want bool) {
		t.Helper()
		select {
		case <-shown:
			if !want {
				t.Fatal(step, ": unexpected alert")
			}
		case <-time.After(300 * time.Millisecond):
			if want {
				t.Fatal(step, ": no alert")
			}
		}
	}
	StartBootWatch(dir, "one", alerts, true, gather)
	expect("first start ever", false)
	w := StartBootWatch(dir, "one", alerts, true, gather)
	expect("dashboard restart in the same boot", false)
	w.Close()
	StartBootWatch(dir, "two", alerts, true, gather)
	expect("clean reboot", false)
	StartBootWatch(dir, "three", alerts, true, gather)
	expect("reboot without shutdown", true)
	time.Sleep(300 * time.Millisecond) // the pop-up is shown first, then saved
	if again := NewAlerts(dir, func(Alert) {}); len(again.List()) != 1 {
		t.Error("the alert was not saved for the next visit")
	}
}

func TestLowVoltage(t *testing.T) {
	var shown []Alert
	alerts := NewAlerts(t.TempDir(), func(a Alert) { shown = append(shown, a) })
	h := New(true, alerts)
	for _, low := range []bool{true, true, false, true} {
		h.SetLow(low, true)
	}
	if len(shown) != 2 || shown[1].Count != 2 || len(alerts.List()) != 1 {
		t.Errorf("want one alert counted twice, got %+v", shown)
	}
	alerts.Dismiss(shown[0].ID)
	if len(alerts.List()) != 0 {
		t.Error("dismissing did not remove the alert")
	}
}

func TestParsers(t *testing.T) {
	pins := ParsePins(" 2: a0    pu | hi // GPIO2 = SDA1\n 4: ip    pn | lo // GPIO4 = input\n17: op dh pd | hi // GPIO17 = output\n22: no    pd | -- // GPIO22 = none\n40: ip pn | lo // x\n")
	want := []Pin{{2, "alt", "hi", "up", "SDA1"}, {4, "in", "lo", "", ""}, {17, "out", "hi", "down", ""}, {22, "none", "", "down", ""}}
	if fmt.Sprint(pins) != fmt.Sprint(want) {
		t.Errorf("pins: got %+v", pins)
	}
	cameras := ParseCameras("Available cameras\n-----------------\n0 : imx708_wide [4608x2592 10-bit RGGB] (/base/soc/i2c0mux/i2c@1/imx708@1a)\n    Modes: 'SRGGB10_CSI2P' : 1536x864\n1 : USB Camera [640x480] (/base/scb/pcie/usb@0,1.1:1.0)\n")
	if len(cameras) != 1 || cameras[0].Index != 0 || !strings.Contains(cameras[0].Name, "Module 3") {
		t.Errorf("cameras: got %+v", cameras)
	}
}
