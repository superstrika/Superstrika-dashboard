// Package server is the web side: login, routes and live events.
package server

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"superstrika/console/internal/config"
	"superstrika/console/internal/hw"
	"superstrika/console/internal/runner"
)

type Server struct {
	Store   *config.Store
	HW      *hw.HW
	Alerts  *hw.Alerts
	Power   *hw.PowerMeter
	Runner  *runner.Runner
	Shell   *runner.Shell
	Helpers string // folder with the Python helpers
	Runtime string // folder for the "outputs in use" marker
	Fake    bool

	web fs.FS
	hub hub

	captureMu sync.Mutex
	batches   map[string][]string // zip id -> the photos in it

	files   sync.Map // path -> *asset
	loginMu sync.Mutex
	fails   map[string]failure

	infoMu  sync.Mutex
	info    *moduleInfo
	infoKey string

	useMu  sync.Mutex // held while a program or helper starts or stops
	gpio   *runner.Agent
	camera *runner.Agent
}

type failure struct {
	count int
	until time.Time
}

func New(store *config.Store, fake bool, helpers, runtime string, web fs.FS) *Server {
	s := &Server{Store: store, Fake: fake, Helpers: helpers, Runtime: runtime, web: web, fails: map[string]failure{}, batches: map[string][]string{}}
	s.Alerts = hw.NewAlerts(store.Dir(), func(a hw.Alert) { s.hub.send("alert", a) })
	s.Alerts.OnClear = func(id string) { s.hub.send("dismissed", id) }
	s.HW = hw.New(fake, s.Alerts)
	s.Power = hw.NewPowerMeter(s.HW, func() config.Power { return store.Get().Power }, func() bool { return s.Runner.Running() })
	s.Runner = runner.New(func(st runner.State) { s.hub.send("run", st) }, s.programEnded)
	s.Shell = runner.NewShell(s.shellCommand)
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	open := func(pattern string, h func(http.ResponseWriter, *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { answer(w, h(w, r)) })
	}
	private := func(pattern string, h func(http.ResponseWriter, *http.Request) error) {
		open(pattern, func(w http.ResponseWriter, r *http.Request) error {
			if !s.Store.ValidSession(sessionToken(r)) {
				return httpError{http.StatusUnauthorized, "Log in first"}
			}
			return h(w, r)
		})
	}
	open("GET /", s.static)
	open("POST /api/login", s.login)
	private("POST /api/logout", s.logout)
	private("POST /api/password", s.password)
	private("GET /api/session", s.session)
	private("GET /api/events", s.events)
	private("GET /api/config", s.getConfig)
	private("PUT /api/config", s.putConfig)
	private("POST /api/alerts/dismiss", s.dismiss)

	private("GET /api/stats", s.stats)
	private("GET /api/pins", s.pins)
	private("GET /api/measurements", s.measurements)
	private("GET /api/measurements/input", s.adcInput)
	private("POST /api/scan", s.scan)
	private("POST /api/hw", s.hardware)
	private("POST /api/hw/release", s.release)
	private("POST /api/camera/start", s.cameraStart)
	private("POST /api/camera/command", s.cameraCommand)
	private("POST /api/camera/stop", s.cameraStop)
	private("POST /api/stopall", s.stopAll)
	private("POST /api/power", s.power)
	private("GET /api/stream", s.stream)

	private("GET /api/capture", s.captures)
	private("GET /api/capture/zip", s.captureZip)
	private("POST /api/capture/delete", s.captureDelete)

	private("GET /api/runner/tree", s.tree)
	private("POST /api/runner/start", s.start)
	private("POST /api/runner/stop", s.stop)
	private("POST /api/runner/input", s.input)
	private("POST /api/runner/key", s.key)
	private("POST /api/runner/clear", s.clearRun)
	private("GET /api/runner/output", s.exportRun)
	private("GET /api/runner/log", s.robotLog)
	private("GET /api/runner/custom", s.getCustom)
	private("PUT /api/runner/custom", s.putCustom)

	private("POST /api/shell/input", s.shellInput)
	private("POST /api/shell/resize", s.shellResize)
	private("POST /api/shell/clear", s.shellClear)
	private("GET /api/shell/output", s.exportShell)
	if s.Fake {
		private("POST /api/fake/voltage", func(w http.ResponseWriter, r *http.Request) error {
			s.HW.SetLow(false, true)
			s.HW.SetLow(true, true)
			return nil
		})
		private("POST /api/fake/adc", func(w http.ResponseWriter, r *http.Request) error {
			var in struct{ Volts [4]float64 }
			if err := body(w, r, &in); err != nil {
				return err
			}
			s.HW.SetFakeADC(in.Volts)
			return nil
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'")
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
			answer(w, httpError{http.StatusForbidden, "This request came from another website"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// sameOrigin stops other websites from sending commands through a logged-in browser.
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && origin.Host != "" && origin.Host == r.Host
}

// --- answers ---

type httpError struct {
	code int
	text string
}

func (e httpError) Error() string { return e.text }

type fieldErrors map[string]string

func (fieldErrors) Error() string { return "Some settings cannot be used" }

// errDone means that the handler wrote its own answer.
var errDone = errors.New("done")

func answer(w http.ResponseWriter, err error) {
	if err == errDone {
		return
	}
	if err == nil {
		reply(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	code := http.StatusBadRequest
	var known httpError
	var fields fieldErrors
	if errors.As(err, &known) {
		code = known.code
	} else if errors.Is(err, runner.ErrRunning) {
		code = http.StatusConflict
	}
	text := err.Error()
	body := map[string]any{"error": strings.ToUpper(text[:1]) + text[1:]}
	if errors.As(err, &fields) {
		body["fields"] = fields
	}
	reply(w, code, body)
}

func reply(w http.ResponseWriter, code int, value any) error {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(value)
	return errDone
}

func send(w http.ResponseWriter, value any) error { return reply(w, http.StatusOK, value) }

func body(w http.ResponseWriter, r *http.Request, into any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(into); err != nil {
		return httpError{http.StatusBadRequest, "The request could not be read: " + err.Error()}
	}
	return nil
}

// --- web files ---

type asset struct {
	gz   []byte
	kind string
	tag  string
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) error {
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	cached, ok := s.files.Load(name)
	if !ok {
		data, err := fs.ReadFile(s.web, name)
		if err != nil {
			return httpError{http.StatusNotFound, "Not found"}
		}
		var b bytes.Buffer
		z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
		z.Write(data)
		z.Close()
		sum := sha256.Sum256(data)
		kind := mime.TypeByExtension(path.Ext(name))
		if strings.HasSuffix(name, ".mjs") {
			kind = "text/javascript"
		}
		cached = &asset{gz: bytes.Clone(b.Bytes()), kind: kind, tag: `"` + hex.EncodeToString(sum[:8]) + `"`}
		s.files.Store(name, cached)
	}
	a := cached.(*asset)
	h := w.Header()
	h.Set("Cache-Control", "no-cache") // the browser asks, and gets a short "not modified"
	h.Set("ETag", a.tag)
	h.Set("Vary", "Accept-Encoding")
	if r.Header.Get("If-None-Match") == a.tag {
		w.WriteHeader(http.StatusNotModified)
		return errDone
	}
	h.Set("Content-Type", a.kind)
	if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		z, err := gzip.NewReader(bytes.NewReader(a.gz))
		if err != nil {
			return err
		}
		io.Copy(w, z)
		return errDone
	}
	h.Set("Content-Encoding", "gzip")
	h.Set("Content-Length", strconv.Itoa(len(a.gz)))
	w.Write(a.gz)
	return errDone
}

// --- login ---

const cookieName = "superstrika_console"

func sessionToken(r *http.Request) string {
	if c, err := r.Cookie(cookieName); err == nil {
		return c.Value
	}
	return ""
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Password string }
	if err := body(w, r, &in); err != nil {
		return err
	}
	if len(in.Password) > 1000 {
		return httpError{http.StatusUnauthorized, "Wrong password"}
	}
	who, _, _ := net.SplitHostPort(r.RemoteAddr)
	s.loginMu.Lock() // one check at a time: hashing is slow on purpose
	defer s.loginMu.Unlock()
	f := s.fails[who]
	if wait := time.Until(f.until); wait > 0 {
		return httpError{http.StatusTooManyRequests, fmt.Sprintf("Too many attempts. Try again in %d seconds", int(wait.Seconds())+1)}
	}
	if !s.Store.CheckPassword(in.Password) {
		f.count++
		if f.count >= 5 {
			f.until = time.Now().Add(min(time.Duration(f.count-4)*15*time.Second, 5*time.Minute))
		}
		if len(s.fails) > 1000 {
			clear(s.fails)
		}
		s.fails[who] = f
		return httpError{http.StatusUnauthorized, "Wrong password"}
	}
	delete(s.fails, who)
	return s.newSession(w)
}

func (s *Server) newSession(w http.ResponseWriter) error {
	token, err := s.Store.NewSession()
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: 180 * 24 * 3600})
	return nil
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) error {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1})
	return s.Store.EndSession(sessionToken(r))
}

func (s *Server) password(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Old, New string }
	if err := body(w, r, &in); err != nil {
		return err
	}
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if !s.Store.CheckPassword(in.Old) {
		return httpError{http.StatusBadRequest, "The current password is wrong"}
	}
	if err := s.Store.SetPassword(in.New); err != nil {
		return err
	}
	return s.newSession(w)
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) error {
	host, model := s.HW.Identity()
	return send(w, map[string]any{"hostname": host, "model": model, "fake": s.Fake, "run": s.Runner.State(), "alerts": s.Alerts.List()})
}

// --- settings ---

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) error {
	c := s.Store.Get()
	out := map[string]any{"config": c, "fields": c.Check(), "pinNames": config.PinNames}
	if info, err := s.moduleInfo(); err == nil {
		out["constants"] = info.Constants
	} else {
		out["warning"] = err.Error()
	}
	return send(w, out)
}

func (s *Server) putConfig(w http.ResponseWriter, r *http.Request) error {
	old := s.Store.Get()
	c := old
	// Maps must not be shared with the old settings, or decoding would change those too.
	c.Pins, c.PinLabels, c.Matches = nil, nil, nil
	if err := body(w, r, &c); err != nil {
		return err
	}
	if bad := c.Check(); len(bad) > 0 {
		return fieldErrors(bad)
	}
	if err := s.Store.Set(c); err != nil {
		return err
	}
	return send(w, map[string]any{"ok": true, "restart": c.Port != old.Port})
}

func (s *Server) dismiss(w http.ResponseWriter, r *http.Request) error {
	var in struct{ ID string }
	if err := body(w, r, &in); err != nil {
		return err
	}
	s.Alerts.Dismiss(in.ID)
	s.hub.send("dismissed", in.ID)
	return nil
}

// --- marker for outputs in use ---

func (s *Server) marker() string { return filepath.Join(s.Runtime, "outputs.json") }

// markOutputs remembers which pins may be on, for the case that the dashboard itself crashes.
func (s *Server) markOutputs(pins []int) {
	data, _ := json.Marshal(pins)
	os.WriteFile(s.marker(), data, 0o600)
}

func (s *Server) unmarkOutputs() { os.Remove(s.marker()) }

// Recover turns off pins that a crashed dashboard may have left on.
func (s *Server) Recover() {
	var pins []int
	if config.ReadJSON(s.marker(), &pins) == nil {
		s.HW.Safe(pins)
		s.unmarkOutputs()
	}
}

// Close stops everything that was started here.
func (s *Server) Close() {
	s.Runner.Stop(false)
	for i := 0; i < 70 && s.Runner.Running(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	s.useMu.Lock()
	defer s.useMu.Unlock()
	s.stopHelpers()
	s.Shell.Close()
}
