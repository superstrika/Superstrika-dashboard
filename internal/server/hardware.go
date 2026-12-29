package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"superstrika/console/internal/runner"
)

// helper prepares one of the Python helpers.
func (s *Server) helper(name string, args ...string) *exec.Cmd {
	c := s.Store.Get()
	cmd := exec.Command(c.Python, append([]string{filepath.Join(s.Helpers, name)}, args...)...)
	cmd.Dir = c.ProjectDir
	cmd.Env = append(s.environment(), "PYTHONDONTWRITEBYTECODE=1")
	return cmd
}

func (s *Server) environment() []string {
	env := append(os.Environ(), "PYTHONUNBUFFERED=1")
	if s.Fake {
		env = append(env, "SSC_FAKE=1", "PYTHONDONTWRITEBYTECODE=1", "PYTHONPATH="+filepath.Join(s.Helpers, "fakes"))
	}
	return env
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) error { return send(w, s.HW.Stats()) }

func (s *Server) measurements(w http.ResponseWriter, r *http.Request) error {
	return send(w, s.Power.Now())
}

// adcInput reads one input as plain volts, to calibrate it in Settings before saving.
func (s *Server) adcInput(w http.ResponseWriter, r *http.Request) error {
	if s.Runner.Running() {
		return runner.ErrRunning
	}
	var bus, address, input int
	q := r.URL.Query()
	if _, err := fmt.Sscan(q.Get("bus")+" "+q.Get("address")+" "+q.Get("input"), &bus, &address, &input); err != nil ||
		bus < 0 || bus > 6 || address < 0x48 || address > 0x4B || input < 0 || input > 3 {
		return httpError{http.StatusBadRequest, "Choose the ADC address and input first"}
	}
	volts, err := s.Power.Average(bus, address, input)
	if err != nil {
		return err
	}
	return send(w, map[string]float64{"volts": volts})
}

func (s *Server) pins(w http.ResponseWriter, r *http.Request) error {
	if s.Runner.Running() {
		return runner.ErrRunning
	}
	pins, err := s.HW.Pins()
	if err != nil {
		return fmt.Errorf("the pins could not be read. %w", err)
	}
	return send(w, pins)
}

func (s *Server) scan(w http.ResponseWriter, r *http.Request) error {
	s.useMu.Lock()
	defer s.useMu.Unlock()
	if s.Runner.Running() {
		return runner.ErrRunning
	}
	return send(w, s.HW.Scan())
}

// outputPins are the pins that move something: motors, dribbler and kicker.
func (s *Server) outputPins() []int {
	constants := map[string]any{}
	if info, err := s.moduleInfo(); err == nil {
		constants = info.Constants
	}
	c := s.Store.Get()
	var pins []int
	for _, name := range []string{"MOTOR_PINS", "DRIBBLER_PIN", "KICKER_PIN"} {
		if own := c.Pins[name]; len(own) > 0 {
			pins = append(pins, own...)
			// A program still uses the pins from data.py, so turn those off too.
		}
		switch v := constants[name].(type) {
		case float64:
			pins = append(pins, int(v))
		case []any:
			for _, p := range v {
				if n, ok := p.(float64); ok {
					pins = append(pins, int(n))
				}
			}
		}
	}
	slices.Sort(pins)
	pins = slices.Compact(pins)
	return slices.DeleteFunc(pins, func(p int) bool { return p < 0 || p > 27 })
}

var hardwareCommands = []string{"pin", "motor", "stop", "servo", "arm", "kick", "sensor", "serial_open", "serial_write", "serial_close", "ping"}

func (s *Server) hardware(w http.ResponseWriter, r *http.Request) error {
	var in map[string]any
	if err := body(w, r, &in); err != nil {
		return err
	}
	command, _ := in["cmd"].(string)
	if !slices.Contains(hardwareCommands, command) {
		return httpError{http.StatusBadRequest, "Unknown command"}
	}
	s.useMu.Lock()
	if s.Runner.Running() {
		s.useMu.Unlock()
		return runner.ErrRunning
	}
	agent := s.gpio
	if agent == nil {
		if command == "ping" || command == "stop" {
			s.useMu.Unlock()
			return nil // nothing is on
		}
		pins := s.outputPins()
		var err error
		c := s.Store.Get()
		agent, err = runner.StartAgent(s.helper("gpio_agent.py", c.ProjectDir, c.Package()), nil,
			func(m json.RawMessage) { s.hub.send("hw", m) })
		if err != nil {
			s.useMu.Unlock()
			return fmt.Errorf("the hardware helper did not start: %w", err)
		}
		s.markOutputs(pins)
		s.gpio = agent
		go func() {
			<-agent.Done()
			s.useMu.Lock()
			defer s.useMu.Unlock()
			if s.gpio == agent {
				s.gpio = nil
				s.unmarkOutputs()
				s.hub.send("released", true)
			}
		}()
	}
	s.useMu.Unlock()
	message, err := agent.Call(in, 15*time.Second)
	if err != nil {
		return err
	}
	return passOn(w, message)
}

// passOn turns a helper's answer into ours.
func passOn(w http.ResponseWriter, message json.RawMessage) error {
	var m struct {
		OK    bool
		Error string
	}
	json.Unmarshal(message, &m)
	if !m.OK {
		return httpError{http.StatusBadRequest, m.Error}
	}
	return send(w, message)
}

func (s *Server) release(w http.ResponseWriter, r *http.Request) error {
	s.useMu.Lock()
	defer s.useMu.Unlock()
	s.stopGpio()
	return nil
}

// The callers of these hold useMu.
func (s *Server) stopGpio() {
	if agent := s.gpio; agent != nil {
		s.gpio = nil
		agent.Stop()
		s.unmarkOutputs()
		s.hub.send("released", true)
	}
}

func (s *Server) stopCamera() {
	if agent := s.camera; agent != nil {
		s.camera = nil
		agent.Stop()
	}
}

func (s *Server) stopHelpers() {
	s.stopGpio()
	s.stopCamera()
}

// stopAll is the emergency button: no questions, no waiting.
func (s *Server) stopAll(w http.ResponseWriter, r *http.Request) error {
	if agent := s.currentGpio(); agent != nil {
		agent.Call(map[string]any{"cmd": "stop"}, 300*time.Millisecond)
	}
	s.Runner.Stop(true)
	pins := s.outputPins()
	s.useMu.Lock()
	defer s.useMu.Unlock()
	s.stopGpio()
	if err := s.HW.Safe(pins); err != nil {
		return fmt.Errorf("the program was stopped, but the pins could not be switched off: %w", err)
	}
	return nil
}

func (s *Server) currentGpio() *runner.Agent {
	s.useMu.Lock()
	defer s.useMu.Unlock()
	return s.gpio
}

func (s *Server) power(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Action string }
	if err := body(w, r, &in); err != nil {
		return err
	}
	return s.HW.Power(in.Action)
}

// --- camera ---

func (s *Server) cameraStart(w http.ResponseWriter, r *http.Request) error {
	var in map[string]any
	if err := body(w, r, &in); err != nil {
		return err
	}
	c := s.Store.Get()
	kind, _ := in["kind"].(string)
	if kind != "pi" && kind != "usb" {
		return httpError{http.StatusBadRequest, "Unknown camera"}
	}
	if index, ok := in["index"].(float64); !ok || index < 0 || index > 99 {
		return httpError{http.StatusBadRequest, "Unknown camera"}
	}
	if in["mode"] == "test" {
		name, _ := in["model"].(string)
		if !slices.Contains(s.models(), name) {
			return httpError{http.StatusBadRequest, "Choose a model"}
		}
		in["model"] = filepath.Join(c.Path(c.ModelsDir), name)
	}
	in["project"], in["package"] = c.ProjectDir, c.Package()
	in["captureDir"] = s.captureDir()
	options, _ := json.Marshal(in)

	s.useMu.Lock()
	defer s.useMu.Unlock()
	if s.Runner.Running() {
		return runner.ErrRunning
	}
	s.stopCamera()
	cmd := s.helper("camera_agent.py", string(options))
	cmd.Env = append(cmd.Env, "SSC_PREVIEW_FPS=12", fmt.Sprintf("SSC_PREVIEW_QUALITY=%d", c.PreviewQuality))
	preview := runner.NewPreview(func(names []string) { s.hub.send("camerawindows", names) })
	agent, err := runner.StartAgent(cmd, preview, func(m json.RawMessage) { s.hub.send("camera", m) })
	if err != nil {
		return fmt.Errorf("the camera helper did not start: %w", err)
	}
	s.camera = agent
	go s.watchCamera(agent)
	return nil
}

// watchCamera stops the camera when nobody has looked at it for a while.
func (s *Server) watchCamera(agent *runner.Agent) {
	alone := 0
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-agent.Done():
			s.useMu.Lock()
			mine := s.camera == agent
			if mine {
				s.camera = nil
			}
			s.useMu.Unlock()
			if mine {
				s.hub.send("camera", map[string]string{"event": "closed", "error": lastLines(agent.Errors(), 3)})
			}
			return
		case <-tick.C:
			// Loading a model can take a minute on the Pi. Before its first picture nobody can watch.
			if agent.Preview.Viewers() > 0 || len(agent.Preview.Names()) == 0 {
				alone = 0
			} else if alone++; alone >= 3 {
				s.useMu.Lock()
				if s.camera == agent {
					s.stopCamera()
					s.hub.send("camera", map[string]string{"event": "closed"})
				}
				s.useMu.Unlock()
				return
			}
		}
	}
}

func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

func (s *Server) cameraCommand(w http.ResponseWriter, r *http.Request) error {
	var in map[string]any
	if err := body(w, r, &in); err != nil {
		return err
	}
	s.useMu.Lock()
	agent := s.camera
	s.useMu.Unlock()
	if agent == nil {
		return httpError{http.StatusConflict, "The camera is off"}
	}
	message, err := agent.Call(in, 10*time.Second)
	if err != nil {
		return err
	}
	return passOn(w, message)
}

func (s *Server) cameraStop(w http.ResponseWriter, r *http.Request) error {
	s.useMu.Lock()
	defer s.useMu.Unlock()
	s.stopCamera()
	return nil
}

func (s *Server) models() []string {
	c := s.Store.Get()
	found, _ := filepath.Glob(filepath.Join(c.Path(c.ModelsDir), "*.onnx"))
	names := make([]string, len(found))
	for i, f := range found {
		names[i] = filepath.Base(f)
	}
	return names
}
