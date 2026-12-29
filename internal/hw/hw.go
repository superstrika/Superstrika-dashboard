// Package hw reads the Pi's state. It writes nothing except the "all outputs off" call in Safe.
package hw

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type HW struct {
	Fake   bool
	Alerts *Alerts

	mu        sync.Mutex
	lastBusy  uint64
	lastTotal uint64
	low       bool
	fakePins  map[int]string
	FakeADC   [4]float64 // volts at A0 to A3 for --fake
}

func New(fake bool, alerts *Alerts) *HW {
	return &HW{Fake: fake, Alerts: alerts, fakePins: map[int]string{}, FakeADC: [4]float64{3, 2, 2.6, 0}}
}

type Stats struct {
	Hostname  string  `json:"hostname"`
	Model     string  `json:"model"`
	Uptime    float64 `json:"uptime"`
	Temp      float64 `json:"temp"`
	CPU       float64 `json:"cpu"`
	MemUsed   int     `json:"memUsed"` // MB
	MemTotal  int     `json:"memTotal"`
	DiskFree  float64 `json:"diskFree"` // GB
	LowNow    bool    `json:"lowNow"`
	Throttled string  `json:"throttled"`
}

func readString(path string) string {
	data, _ := os.ReadFile(path)
	return strings.Trim(string(data), "\x00\n ")
}

func readFloat(path string) float64 {
	v, _ := strconv.ParseFloat(readString(path), 64)
	return v
}

func (h *HW) Identity() (hostname, model string) {
	hostname, _ = os.Hostname()
	if h.Fake {
		return "superstrika.local", "Raspberry Pi 4 Model B Rev 1.5"
	}
	if !strings.Contains(hostname, ".") {
		hostname += ".local"
	}
	return hostname, readString("/proc/device-tree/model")
}

func uptime() float64 {
	first, _, _ := strings.Cut(readString("/proc/uptime"), " ")
	v, _ := strconv.ParseFloat(first, 64)
	return v
}

func (h *HW) Stats() Stats {
	s := Stats{}
	s.Hostname, s.Model = h.Identity()
	h.mu.Lock()
	defer h.mu.Unlock()
	s.LowNow = h.low
	if h.Fake {
		t := float64(time.Now().Unix() % 60)
		s.Uptime, s.Temp, s.CPU, s.MemUsed, s.MemTotal, s.DiskFree = 5400+t, 52+t/20, 8+t/6, 912, 3794, 17.4
		return s
	}
	s.Uptime = uptime()
	s.Temp = readFloat("/sys/class/thermal/thermal_zone0/temp") / 1000
	s.DiskFree = diskFree("/")
	mem := map[string]int{}
	for _, line := range strings.Split(readString("/proc/meminfo"), "\n") {
		if f := strings.Fields(line); len(f) >= 2 {
			mem[f[0]], _ = strconv.Atoi(f[1])
		}
	}
	s.MemTotal = mem["MemTotal:"] / 1024
	s.MemUsed = s.MemTotal - mem["MemAvailable:"]/1024
	line, _, _ := strings.Cut(readString("/proc/stat"), "\n")
	var total, idle uint64
	for i, f := range strings.Fields(line) {
		if v, err := strconv.ParseUint(f, 10, 64); err == nil && i <= 8 {
			total += v
			if i == 4 || i == 5 {
				idle += v
			}
		}
	}
	busy := total - idle
	if total > h.lastTotal && h.lastTotal > 0 {
		s.CPU = 100 * float64(busy-h.lastBusy) / float64(total-h.lastTotal)
	}
	h.lastBusy, h.lastTotal = busy, total
	return s
}

// --- pins ---

type Pin struct {
	GPIO  int    `json:"gpio"`
	Func  string `json:"func"` // "in", "out", "alt" or "none"
	Level string `json:"level"`
	Pull  string `json:"pull"`
	Note  string `json:"note"`
}

var pinLine = regexp.MustCompile(`^\s*(\d+):\s+(\S+)\s+(?:(dh|dl)\s+)?(?:(p[udn])\s*)?\|\s*(hi|lo|--)\s*(?://\s*(.*))?$`)

// ParsePins reads the output of "pinctrl get".
func ParsePins(text string) []Pin {
	var pins []Pin
	for _, line := range strings.Split(text, "\n") {
		m := pinLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		if n > 27 {
			continue
		}
		p := Pin{GPIO: n, Level: strings.Trim(m[5], "-"), Pull: map[string]string{"pu": "up", "pd": "down"}[m[4]]}
		switch {
		case m[2] == "ip":
			p.Func = "in"
		case m[2] == "op":
			p.Func = "out"
		case m[2] == "no":
			p.Func = "none"
		default:
			p.Func = "alt"
			if _, name, ok := strings.Cut(m[6], "= "); ok {
				p.Note = strings.TrimSpace(name)
			}
		}
		pins = append(pins, p)
	}
	return pins
}

func command(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func (h *HW) Pins() ([]Pin, error) {
	if h.Fake {
		var b strings.Builder
		for i := range 28 {
			switch {
			case i == 2 || i == 3:
				fmt.Fprintf(&b, "%2d: a0    pu | hi // GPIO%d = SDA1\n", i, i)
			case i == 14 || i == 15:
				fmt.Fprintf(&b, "%2d: a5    pn | hi // GPIO%d = TXD1\n", i, i)
			default:
				fmt.Fprintf(&b, "%2d: ip    pd | lo // GPIO%d = input\n", i, i)
			}
		}
		return ParsePins(b.String()), nil
	}
	out, err := command("pinctrl", "get", "0-27")
	return ParsePins(out), err
}

// Safe drives the given pins low as plain outputs, so nothing keeps spinning after a program that
// was killed. It does not need Python, so it works at once.
func (h *HW) Safe(pins []int) error {
	if h.Fake || len(pins) == 0 {
		return nil
	}
	list := make([]string, len(pins))
	for i, p := range pins {
		list[i] = strconv.Itoa(p)
	}
	_, err := command("pinctrl", "set", strings.Join(list, ","), "op", "dl")
	return err
}

// --- devices ---

type Device struct {
	Bus     string `json:"bus"` // "i2c", "usb", "serial" or "camera"
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Where   string `json:"where"`
	Address int    `json:"address,omitempty"`
	I2CBus  int    `json:"i2cBus,omitempty"`
	Index   int    `json:"index"`
	Port    string `json:"port,omitempty"`
}

type Scan struct {
	Devices []Device `json:"devices"`
	Notes   []string `json:"notes"`
	Time    string   `json:"time"`
}

func (h *HW) Scan() Scan {
	s := Scan{Devices: []Device{}, Notes: []string{}, Time: time.Now().Format("15:04:05")}
	if h.Fake {
		s.Devices = []Device{
			{Bus: "i2c", Kind: "mpu6050", Name: "MPU6050 gyro and accelerometer", Where: "I2C 1, 0x68", Address: 0x68, I2CBus: 1},
			{Bus: "i2c", Kind: "hmc5883l", Name: "HMC5883L compass", Where: "I2C 1, 0x1E", Address: 0x1E, I2CBus: 1},
			{Bus: "i2c", Kind: "vcnl4040", Name: "VCNL4040 proximity sensor", Where: "I2C 1, 0x60", Address: 0x60, I2CBus: 1},
			{Bus: "i2c", Kind: "ads1x15", Name: "ADS1x15 analog converter", Where: "I2C 1, 0x48", Address: 0x48, I2CBus: 1},
			{Bus: "camera", Kind: "camera-pi", Name: "imx708 (Camera Module 3)", Where: "Camera connector 0"},
			{Bus: "camera", Kind: "camera-usb", Name: "USB 2.0 Camera", Where: "/dev/video0"},
			{Bus: "serial", Kind: "serial", Name: "OpenMV Cam", Where: "/dev/ttyACM0", Port: "/dev/ttyACM0"},
			{Bus: "usb", Kind: "usb", Name: "OpenMV Virtual Comm Port", Where: "USB 1-1.2, 37c5:1206"},
		}
		return s
	}
	buses, _ := filepath.Glob("/dev/i2c-*")
	found := false
	for _, bus := range buses {
		n, _ := strconv.Atoi(strings.TrimPrefix(bus, "/dev/i2c-"))
		if n > 6 { // 20 and up are the HDMI and camera buses inside the Pi
			continue
		}
		found = true
		devices, err := scanI2C(bus, n)
		if err != nil {
			s.Notes = append(s.Notes, err.Error())
		}
		s.Devices = append(s.Devices, devices...)
	}
	if !found {
		s.Notes = append(s.Notes, "I2C is off. Turn it on with raspi-config.")
	}
	cameras, err := h.piCameras()
	if err != nil {
		s.Notes = append(s.Notes, "Pi cameras could not be listed: "+err.Error())
	}
	s.Devices = append(s.Devices, cameras...)
	s.Devices = append(s.Devices, usbCameras("/sys/class/video4linux")...)
	s.Devices = append(s.Devices, serialPorts()...)
	s.Devices = append(s.Devices, usbDevices("/sys/bus/usb/devices")...)
	return s
}

var cameraLine = regexp.MustCompile(`(?m)^(\d+) : (\S+) \[[^\]]*\] \((.*)\)`)

func ParseCameras(text string) []Device {
	var found []Device
	for _, m := range cameraLine.FindAllStringSubmatch(text, -1) {
		if strings.Contains(m[3], "usb") {
			continue // listed by usbCameras
		}
		n, _ := strconv.Atoi(m[1])
		name := m[2]
		if strings.HasPrefix(name, "imx708") {
			name += " (Camera Module 3)"
		}
		found = append(found, Device{Bus: "camera", Kind: "camera-pi", Name: name, Where: "Camera " + m[1], Index: n})
	}
	return found
}

func (h *HW) piCameras() ([]Device, error) {
	for _, tool := range []string{"rpicam-hello", "libcamera-hello"} {
		if _, err := exec.LookPath(tool); err == nil {
			out, err := command(tool, "--list-cameras")
			return ParseCameras(out), err
		}
	}
	return nil, fmt.Errorf("rpicam-hello is not installed")
}

// usbCameras lists the capture node of each USB camera (index 0; the others carry metadata).
func usbCameras(root string) []Device {
	var found []Device
	nodes, _ := filepath.Glob(root + "/video*")
	sort.Strings(nodes)
	for _, node := range nodes {
		target, _ := filepath.EvalSymlinks(node)
		if !strings.Contains(target, "/usb") || readString(node+"/index") != "0" {
			continue
		}
		n, _ := strconv.Atoi(strings.TrimPrefix(filepath.Base(node), "video"))
		found = append(found, Device{Bus: "camera", Kind: "camera-usb", Name: readString(node + "/name"),
			Where: "/dev/" + filepath.Base(node), Index: n})
	}
	return found
}

func serialPorts() []Device {
	var found []Device
	for _, pattern := range []string{"/dev/ttyACM*", "/dev/ttyUSB*", "/dev/serial0"} {
		ports, _ := filepath.Glob(pattern)
		for _, port := range ports {
			name := "Serial port"
			if port == "/dev/serial0" {
				name = "UART pins (GPIO 14 and 15)"
			} else if dev, err := filepath.EvalSymlinks("/sys/class/tty/" + filepath.Base(port) + "/device"); err == nil {
				if product := readString(filepath.Dir(dev) + "/product"); product != "" {
					name = product
				}
			}
			found = append(found, Device{Bus: "serial", Kind: "serial", Name: name, Where: port, Port: port})
		}
	}
	return found
}

func usbDevices(root string) []Device {
	var found []Device
	entries, _ := filepath.Glob(root + "/*")
	for _, e := range entries {
		id := readString(e + "/idVendor")
		if id == "" || readString(e+"/bDeviceClass") == "09" { // class 09: hubs
			continue
		}
		name := strings.TrimSpace(readString(e+"/manufacturer") + " " + readString(e+"/product"))
		if name == "" {
			name = "USB device"
		}
		found = append(found, Device{Bus: "usb", Kind: "usb", Name: name,
			Where: fmt.Sprintf("USB %s, %s:%s", filepath.Base(e), id, readString(e+"/idProduct"))})
	}
	return found
}

// --- voltage ---

// WatchVoltage blocks. It sleeps in the kernel until the voltage alarm changes.
func (h *HW) WatchVoltage(enabled func() bool) {
	if h.Fake {
		return
	}
	if names, _ := filepath.Glob("/sys/class/hwmon/hwmon*/name"); runtime.GOOS == "linux" {
		for _, name := range names {
			if readString(name) == "rpi_volt" {
				err := waitAlarm(filepath.Dir(name)+"/in0_lcrit_alarm", func(low bool) { h.SetLow(low, enabled()) })
				fmt.Fprintln(os.Stderr, "voltage alarm:", err, "- checking with vcgencmd instead")
			}
		}
	}
	for {
		out, err := command("vcgencmd", "get_throttled")
		if err != nil {
			fmt.Fprintln(os.Stderr, "low voltage cannot be detected:", err)
			return
		}
		_, value, _ := strings.Cut(strings.TrimSpace(out), "=")
		bits, _ := strconv.ParseUint(strings.TrimPrefix(value, "0x"), 16, 64)
		h.SetLow(bits&1 != 0, enabled())
		time.Sleep(20 * time.Second)
	}
}

// SetLow handles a change of the voltage alarm.
func (h *HW) SetLow(low, alert bool) {
	h.mu.Lock()
	changed := low != h.low
	h.low = low
	h.mu.Unlock()
	if !changed || !low {
		return
	}
	if alert {
		h.Alerts.Add(Alert{Kind: "voltage", Title: "Low voltage",
			Text: "The Pi is not getting enough power. It slows down and may reboot. Check the battery, the regulator and the cable."})
	}
	h.Alerts.AddVolt(VoltEvent{Boot: bootID(), Time: time.Now(), Uptime: uptime()})
}

func (h *HW) WatchBoot(dir string, enabled bool) *BootWatch {
	boot := bootID()
	if h.Fake && boot == "" {
		boot = "fake"
	}
	return StartBootWatch(dir, boot, h.Alerts, enabled, gatherEvidence)
}

// Power reboots or turns off the Pi.
func (h *HW) Power(action string) error {
	if action != "reboot" && action != "poweroff" {
		return fmt.Errorf("unknown action %q", action)
	}
	if h.Fake {
		return nil
	}
	_, err := command("sudo", "-n", "/usr/bin/systemctl", action)
	return err
}
