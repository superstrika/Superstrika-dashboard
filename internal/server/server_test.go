package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"superstrika/console/internal/config"
)

const secret = "test-password"

func newServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	store, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetPassword(secret); err != nil {
		t.Fatal(err)
	}
	s := New(store, true, "../../helpers", t.TempDir(), fstest.MapFS{"index.html": {Data: []byte("<p>hi")}})
	return s, s.Handler()
}

type call struct {
	method, path, body, cookie string
	headers                    map[string]string
}

func (c call) do(h http.Handler) *httptest.ResponseRecorder {
	r := httptest.NewRequest(c.method, "http://pi.local:8090"+c.path, strings.NewReader(c.body))
	r.Header.Set("Origin", "http://pi.local:8090")
	for k, v := range c.headers {
		r.Header.Set(k, v)
	}
	if c.cookie != "" {
		r.AddCookie(&http.Cookie{Name: cookieName, Value: c.cookie})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func login(t *testing.T, h http.Handler) string {
	t.Helper()
	w := call{method: "POST", path: "/api/login", body: `{"password":"` + secret + `"}`}.do(h)
	cookies := w.Result().Cookies()
	if w.Code != 200 || len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("login: %d %s %v", w.Code, w.Body, cookies)
	}
	return cookies[0].Value
}

func TestEverythingNeedsALogin(t *testing.T) {
	_, h := newServer(t)
	source, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, line := range strings.Split(string(source), "\n") {
		_, rest, ok := strings.Cut(line, `("`)
		if !ok || !strings.Contains(line, "/api/") || strings.Contains(line, "/api/login") {
			continue
		}
		pattern, _, _ := strings.Cut(rest, `"`)
		method, path, ok := strings.Cut(pattern, " ")
		if !ok {
			continue
		}
		if w := (call{method: method, path: path, body: "{}"}).do(h); w.Code != http.StatusUnauthorized {
			t.Errorf("%s answered %d without a login", pattern, w.Code)
		}
		checked++
	}
	if checked < 30 {
		t.Errorf("only %d routes were checked", checked)
	}
}

func TestOtherWebsitesAreRefused(t *testing.T) {
	_, h := newServer(t)
	cookie := login(t, h)
	for _, headers := range []map[string]string{{"Origin": "http://evil.example"}, {"Origin": "null"}, {"Origin": ""}, {"Sec-Fetch-Site": "cross-site"}} {
		if w := (call{method: "POST", path: "/api/stopall", body: "{}", cookie: cookie, headers: headers}).do(h); w.Code != http.StatusForbidden {
			t.Errorf("%v: got %d", headers, w.Code)
		}
	}
	if w := (call{method: "POST", path: "/api/alerts/dismiss", body: "{}", cookie: cookie}).do(h); w.Code != 200 {
		t.Errorf("our own page: got %d %s", w.Code, w.Body)
	}
}

func TestLoginLimitAndLogout(t *testing.T) {
	s, h := newServer(t)
	cookie := login(t, h)
	for range 5 {
		if w := (call{method: "POST", path: "/api/login", body: `{"password":"wrong"}`}).do(h); w.Code != http.StatusUnauthorized {
			t.Fatalf("got %d", w.Code)
		}
	}
	if w := (call{method: "POST", path: "/api/login", body: `{"password":"` + secret + `"}`}).do(h); w.Code != http.StatusTooManyRequests {
		t.Errorf("no limit after five wrong passwords: %d", w.Code)
	}
	call{method: "POST", path: "/api/logout", body: "{}", cookie: cookie}.do(h)
	if s.Store.ValidSession(cookie) {
		t.Error("the session works after logging out")
	}
}

func TestSettings(t *testing.T) {
	s, h := newServer(t)
	cookie := login(t, h)
	w := call{method: "PUT", path: "/api/config", cookie: cookie, body: `{"projectDir":"/nope","pins":{"SERVO_PIN":[99]},"previewFps":500,"power":{"warn":11,"alarm":12,"battery":{"input":1},"kicker":{"input":1}}}`}.do(h)
	for _, want := range []string{"projectDir", "pins.SERVO_PIN", "previewFps", "power.alarm", "power.kicker.input"} {
		if w.Code != 400 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("no error for %s: %s", want, w.Body)
		}
	}
	project := t.TempDir()
	os.MkdirAll(filepath.Join(project, "robot", "models"), 0o755)
	os.WriteFile(filepath.Join(project, "main.py"), nil, 0o644)
	w = call{method: "PUT", path: "/api/config", cookie: cookie, body: `{"projectDir":"` + project + `","python":"/bin/sh","pins":{"SERVO_PIN":[12]}}`}.do(h)
	if w.Code != 200 {
		t.Fatalf("good settings were refused: %s", w.Body)
	}
	again, err := config.Open(s.Store.Dir())
	if err != nil || again.Get().Pins["SERVO_PIN"][0] != 12 || again.Get().Port != 8090 {
		t.Errorf("not saved: %+v %v", again.Get(), err)
	}
	if info, _ := os.Stat(filepath.Join(s.Store.Dir(), "auth.json")); info.Mode().Perm() != 0o600 {
		t.Error("the password file is readable by others")
	}
}

func TestStaticFiles(t *testing.T) {
	_, h := newServer(t)
	w := call{method: "GET", path: "/"}.do(h)
	if body, _ := io.ReadAll(w.Body); string(body) != "<p>hi" {
		t.Errorf("got %q", body)
	}
	w = call{method: "GET", path: "/", headers: map[string]string{"If-None-Match": w.Header().Get("ETag")}}.do(h)
	if w.Code != http.StatusNotModified {
		t.Errorf("got %d", w.Code)
	}
	if w = (call{method: "GET", path: "/../server.go"}).do(h); w.Code == 200 {
		t.Error("a file outside web/ was sent")
	}
}

func TestSplitFlags(t *testing.T) {
	got, err := SplitFlags(`--a 1  --name "two words" 'it''s' x\ y ""`)
	if want := []string{"--a", "1", "--name", "two words", "its", "x y", ""}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %q %v", got, err)
	}
	if _, err := SplitFlags(`"open`); err == nil {
		t.Error("an open quote was accepted")
	}
}
