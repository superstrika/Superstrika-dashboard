package server

import (
	"archive/zip"
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCaptures(t *testing.T) {
	s, h := newServer(t)
	cookie := login(t, h)
	get := func(path string) (int, []byte, http.Header) {
		w := call{method: "GET", path: path, cookie: cookie}.do(h)
		return w.Code, w.Body.Bytes(), w.Header()
	}
	remove := func(body string) int {
		return call{method: "POST", path: "/api/capture/delete", cookie: cookie, body: body}.do(h).Code
	}
	left := func() (names []string) {
		entries, _ := os.ReadDir(s.captureDir())
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	if code, _, _ := get("/api/capture/zip"); code != http.StatusNotFound {
		t.Errorf("empty zip: got %d", code)
	}
	first, second, late := "pi_20260101_120000_000001.jpg", "usb_20260101_120001_000002.jpg", "pi_20260101_120002_000003.jpg"
	os.MkdirAll(s.captureDir(), 0o755)
	write := func(n string) { os.WriteFile(filepath.Join(s.captureDir(), n), []byte("photo "+n), 0o644) }
	write(first)
	write(second)
	write(late + ".part")

	code, data, header := get("/api/capture/zip")
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if code != 200 || err != nil || len(z.File) != 2 || !strings.HasSuffix(z.File[1].Name, "/"+second) {
		t.Fatalf("zip: %d %v", code, err)
	}
	if len(left()) != 3 {
		t.Fatal("downloading alone must not delete anything")
	}
	os.Rename(filepath.Join(s.captureDir(), late+".part"), filepath.Join(s.captureDir(), late)) // taken during the download
	batch := `{"batch":"` + header.Get("X-Batch") + `"}`
	if code := remove(batch); code != 200 || strings.Join(left(), ",") != late {
		t.Errorf("want only the late photo left, got %d %v", code, left())
	}
	if code := remove(batch); code != http.StatusNotFound {
		t.Errorf("unknown zip: got %d", code)
	}
	for _, bad := range []string{"../auth.json", "pi_20260101_120002_000003.jpg/../../auth.json", ""} {
		if code := remove(`{"names":["` + bad + `"]}`); code != http.StatusBadRequest {
			t.Errorf("%q: got %d", bad, code)
		}
	}
	if code := remove(`{"names":["` + late + `"]}`); code != 200 || len(left()) != 0 {
		t.Errorf("single delete: %d %v", code, left())
	}
}
