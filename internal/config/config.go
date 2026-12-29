// Package config loads, checks and saves the dashboard's settings and password.
package config

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Config is what the Settings page edits.
type Config struct {
	Port       int    `json:"port"`
	ProjectDir string `json:"projectDir"`
	ModuleDir  string `json:"moduleDir"` // relative to ProjectDir
	MainFile   string `json:"mainFile"`  // relative to ProjectDir
	Python     string `json:"python"`
	ModelsDir  string `json:"modelsDir"` // relative to ProjectDir
	LogPath    string `json:"logPath"`   // empty: LOG_PATH from consts/data.py
	PiModel    string `json:"piModel"`   // "auto" or a key of web/pinouts.json

	PreviewFPS     float64 `json:"previewFps"`
	PreviewQuality int     `json:"previewQuality"`

	LowVoltageAlert bool `json:"lowVoltageAlert"`
	RebootAlert     bool `json:"rebootAlert"`
	StopPinsOnExit  bool `json:"stopPinsOnExit"`

	// Pins replaces constants of consts/data.py, for example "SERVO_PIN": [6].
	Pins       map[string][]int `json:"pins"`
	MotorNames []string         `json:"motorNames"`
	MotorFlip  []bool           `json:"motorFlip"`
	// PinLabels names what is wired to a GPIO that the robot code does not know about.
	PinLabels map[string]string `json:"pinLabels"`
	// Matches lists the programs offered for a device kind, for example "mpu6050".
	Matches map[string][]string `json:"matches"`

	Power Power `json:"power"`
}

// Power says what is measured on the inputs of the ADS1x15 analog converter.
type Power struct {
	Bus       int     `json:"bus"`
	Address   int     `json:"address"`
	Battery   Meter   `json:"battery"`
	Kicker    Meter   `json:"kicker"`
	Current   Meter   `json:"current"`
	Cells     int     `json:"cells"` // LiPo cells in series, for the battery level
	Warn      float64 `json:"warn"`
	Alarm     float64 `json:"alarm"`
	DuringRun bool    `json:"duringRun"`
}

// Meter turns the voltage at an ADC input into a value: (voltage - Offset) * Factor.
type Meter struct {
	Input  int     `json:"input"` // 0 to 3 for A0 to A3, -1 when nothing is connected
	Factor float64 `json:"factor"`
	Offset float64 `json:"offset"`
}

func (p Power) Used() bool {
	return p.Battery.Input >= 0 || p.Kicker.Input >= 0 || p.Current.Input >= 0
}

func (p Power) check(bad map[string]string) {
	if p.Bus < 0 || p.Bus > 6 {
		bad["power.bus"] = "Enter an I2C bus from 0 to 6"
	}
	if p.Address < 0x48 || p.Address > 0x4B {
		bad["power.address"] = "The address must be 0x48 to 0x4B"
	}
	if p.Cells < 1 || p.Cells > 8 {
		bad["power.cells"] = "Enter 1 to 8 cells"
	}
	if !(p.Alarm > 0 && p.Alarm < p.Warn && p.Warn < 100) {
		bad["power.alarm"] = "The alert must be below the warning, and both above 0"
	}
	used := map[int]bool{}
	for _, m := range []struct {
		name string
		Meter
	}{{"battery", p.Battery}, {"kicker", p.Kicker}, {"current", p.Current}} {
		if m.Input < -1 || m.Input > 3 {
			bad["power."+m.name+".input"] = "Choose A0 to A3"
		} else if m.Input >= 0 && used[m.Input] {
			bad["power."+m.name+".input"] = "This input is used twice"
		}
		used[m.Input] = true
		if m.Factor == 0 {
			bad["power."+m.name+".factor"] = "Enter a number other than 0"
		}
	}
}

// PinNames are the constants that may be overridden, and how many pins each one holds.
var PinNames = map[string]int{"MOTOR_PINS": 8, "DRIBBLER_PIN": 2, "KICKER_PIN": 1, "SERVO_PIN": 1,
	"RELAY_PIN": 1, "START_BUTTON_PIN": 1, "TCRT_PINS": 3}

func Default() Config {
	return Config{
		Port: 8090, ProjectDir: "/home/admin/Superstrika", ModuleDir: "robot", MainFile: "main.py",
		Python: "/home/admin/Superstrika/venv/bin/python", ModelsDir: "robot/models", PiModel: "auto",
		PreviewFPS: 5, PreviewQuality: 70, LowVoltageAlert: true, RebootAlert: true, StopPinsOnExit: true,
		Pins: map[string][]int{}, PinLabels: map[string]string{},
		MotorNames: []string{"Front right", "Front left", "Back left", "Back right"},
		MotorFlip:  []bool{false, true, true, false}, // as in processes/MultipleMotors.py
		Matches: map[string][]string{
			"mpu6050":    {"robot/components/gyro.py", "robot/processes/gyroMovement.py"},
			"hmc5883l":   {"robot/components/compass.py"},
			"vcnl4040":   {"robot/components/vcnl.py"},
			"ads1x15":    {"robot/components/tcrt5000.py"},
			"serial":     {"robot/components/openmvCamera.py", "robot/tests/uart.py"},
			"camera-pi":  {"robot/components/raspiCamera.py", "robot/calibration/focus_tuner.py", "robot/tests/captureRaspiFrame.py"},
			"camera-usb": {"robot/components/webcamera.py", "robot/tests/captureWebFrames.py"},
		},
		Power: Power{Bus: 1, Address: 0x48, Battery: Meter{-1, 1, 0}, Kicker: Meter{-1, 1, 0}, Current: Meter{-1, 1, 0},
			Cells: 3, Warn: 11.4, Alarm: 11.1, DuringRun: true},
	}
}

func (c Config) Path(relative string) string {
	if filepath.IsAbs(relative) {
		return filepath.Clean(relative)
	}
	return filepath.Join(c.ProjectDir, relative)
}

// Package is the Python name of the module folder.
func (c Config) Package() string { return filepath.Base(c.ModuleDir) }

// Check returns one message per field that cannot be used.
func (c Config) Check() map[string]string {
	bad := map[string]string{}
	need := func(field, path string, dir bool) {
		info, err := os.Stat(path)
		switch {
		case err != nil:
			bad[field] = path + " was not found"
		case info.IsDir() != dir && dir:
			bad[field] = path + " is not a folder"
		case info.IsDir() != dir:
			bad[field] = path + " is a folder, not a file"
		}
	}
	if !filepath.IsAbs(c.ProjectDir) {
		bad["projectDir"] = "Enter the full path, starting with /"
	} else {
		need("projectDir", c.ProjectDir, true)
	}
	if filepath.Dir(filepath.Clean(c.ModuleDir)) != "." || c.ModuleDir == "" || strings.HasPrefix(c.ModuleDir, ".") {
		bad["moduleDir"] = "Enter the name of a folder directly inside the project folder"
	} else {
		need("moduleDir", c.Path(c.ModuleDir), true)
	}
	need("mainFile", c.Path(c.MainFile), false)
	need("python", c.Python, false)
	need("modelsDir", c.Path(c.ModelsDir), true)
	if c.Port < 1 || c.Port > 65535 {
		bad["port"] = "Enter a port from 1 to 65535"
	}
	if c.PreviewFPS < 0.5 || c.PreviewFPS > 30 {
		bad["previewFps"] = "Enter a value from 0.5 to 30"
	}
	if c.PreviewQuality < 10 || c.PreviewQuality > 95 {
		bad["previewQuality"] = "Enter a value from 10 to 95"
	}
	for name, pins := range c.Pins {
		want, known := PinNames[name]
		if !known {
			bad["pins"] = "Unknown pin setting " + name
			continue
		}
		if len(pins) != want {
			bad["pins."+name] = fmt.Sprintf("Enter %d GPIO number(s)", want)
		}
		seen := map[int]bool{}
		for _, p := range pins {
			if p < 0 || p > 27 || seen[p] {
				bad["pins."+name] = "GPIO numbers must be different and from 0 to 27"
			}
			seen[p] = true
		}
	}
	if len(c.MotorNames) != 4 || len(c.MotorFlip) != 4 {
		bad["motorNames"] = "There must be exactly four motors"
	}
	c.Power.check(bad)
	return bad
}

// Store keeps the settings and password files.
type Store struct {
	dir  string
	mu   sync.RWMutex
	cfg  Config
	auth auth
}

type auth struct {
	Salt     string   `json:"salt"`
	Hash     string   `json:"hash"`
	Sessions []string `json:"sessions"` // SHA-256 of each session token
}

const (
	iterations  = 300_000
	maxSessions = 30
	MinPassword = 8
)

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, cfg: Default()}
	if err := ReadJSON(filepath.Join(dir, "config.json"), &s.cfg); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := ReadJSON(filepath.Join(dir, "auth.json"), &s.auth); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

func (s *Store) Dir() string { return s.dir }

func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *Store) Set(c Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := WriteJSON(filepath.Join(s.dir, "config.json"), c); err != nil {
		return err
	}
	s.cfg = c
	return nil
}

func (s *Store) HasPassword() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.auth.Hash != ""
}

func hash(password string, salt []byte) string {
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	if err != nil {
		panic(err)
	}
	return hex.EncodeToString(key)
}

// SetPassword also logs every browser out.
func (s *Store) SetPassword(password string) error {
	if len(password) < MinPassword {
		return fmt.Errorf("the password needs at least %d characters", MinPassword)
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	a := auth{Salt: hex.EncodeToString(salt), Hash: hash(password, salt)}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.auth = a
	return WriteJSON(filepath.Join(s.dir, "auth.json"), a)
}

func (s *Store) CheckPassword(password string) bool {
	s.mu.RLock()
	a := s.auth
	s.mu.RUnlock()
	salt, err := hex.DecodeString(a.Salt)
	return err == nil && a.Hash != "" && subtle.ConstantTimeCompare([]byte(hash(password, salt)), []byte(a.Hash)) == 1
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *Store) NewSession() (string, error) {
	token := rand.Text()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.auth.Sessions = append(s.auth.Sessions, tokenHash(token))
	if n := len(s.auth.Sessions); n > maxSessions {
		s.auth.Sessions = s.auth.Sessions[n-maxSessions:]
	}
	return token, WriteJSON(filepath.Join(s.dir, "auth.json"), s.auth)
}

func (s *Store) ValidSession(token string) bool {
	if token == "" {
		return false
	}
	want := tokenHash(token)
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, h := range s.auth.Sessions {
		if h == want {
			return true
		}
	}
	return false
}

func (s *Store) EndSession(token string) error {
	want := tokenHash(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.auth.Sessions[:0]
	for _, h := range s.auth.Sessions {
		if h != want {
			kept = append(kept, h)
		}
	}
	s.auth.Sessions = kept
	return WriteJSON(filepath.Join(s.dir, "auth.json"), s.auth)
}

func ReadJSON(path string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// WriteJSON replaces the file in one step and waits for the disk, so a power cut leaves the old or
// the new version, never half of one.
func WriteJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*") // created with mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(data, '\n')); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		dir.Sync()
		dir.Close()
	}
	return nil
}
