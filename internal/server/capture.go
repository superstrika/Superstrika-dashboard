package server

import (
	"archive/zip"
	"crypto/rand"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"superstrika/console/internal/runner"
)

// Photos for training the model. helpers/camera_agent.py saves them here.
func (s *Server) captureDir() string { return filepath.Join(s.Store.Dir(), "captures") }

var photoName = regexp.MustCompile(`^(pi|usb)_\d{8}_\d{6}_\d{6}\.jpg$`)

type photo struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

func (s *Server) photos() ([]photo, error) {
	entries, err := os.ReadDir(s.captureDir()) // sorted by name
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	found := []photo{}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && photoName.MatchString(e.Name()) {
			found = append(found, photo{e.Name(), info.Size()})
		}
	}
	return found, nil
}

func (s *Server) captures(w http.ResponseWriter, r *http.Request) error {
	found, err := s.photos()
	if err != nil {
		return err
	}
	return send(w, map[string]any{"photos": found, "folder": s.captureDir()})
}

// captureZip sends all photos. It deletes nothing: the page asks for that once it has the whole
// file. If something fails half way, the connection is cut, so the page sees an error and not a
// short file.
func (s *Server) captureZip(w http.ResponseWriter, r *http.Request) error {
	if s.Runner.Running() {
		return runner.ErrRunning
	}
	found, err := s.photos()
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return httpError{http.StatusNotFound, "There are no photos yet"}
	}
	names := make([]string, len(found))
	for i, p := range found {
		names[i] = p.Name
	}
	id := rand.Text()
	s.captureMu.Lock()
	if len(s.batches) > 20 {
		clear(s.batches)
	}
	s.batches[id] = names
	s.captureMu.Unlock()

	name := "frames_" + stamp()
	attachment(w, name+".zip")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Batch", id)
	rc := http.NewResponseController(w)
	z := zip.NewWriter(w)
	fail := func(err error) {
		log.Print("photo download stopped: ", err)
		panic(http.ErrAbortHandler) // cuts the connection without a log entry
	}
	for _, n := range names {
		rc.SetWriteDeadline(time.Now().Add(2 * time.Minute))
		// JPEGs are compressed already. Trying again would only heat the Pi.
		entry, err := z.CreateHeader(&zip.FileHeader{Name: name + "/" + n, Method: zip.Store, Modified: time.Now()})
		if err != nil {
			fail(err)
		}
		f, err := os.Open(filepath.Join(s.captureDir(), n))
		if err != nil {
			fail(err)
		}
		_, err = io.Copy(entry, f)
		f.Close()
		if err != nil {
			fail(err)
		}
	}
	if err := z.Close(); err != nil {
		fail(err)
	}
	return errDone
}

// captureDelete deletes the photos of one downloaded zip, or single photos by name.
func (s *Server) captureDelete(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Batch string
		Names []string
	}
	if err := body(w, r, &in); err != nil {
		return err
	}
	if in.Batch != "" {
		s.captureMu.Lock()
		names, ok := s.batches[in.Batch]
		delete(s.batches, in.Batch)
		s.captureMu.Unlock()
		if !ok {
			return httpError{http.StatusNotFound, "The dashboard restarted during the download, so the photos were kept"}
		}
		in.Names = names
	}
	for _, n := range in.Names {
		if !photoName.MatchString(n) {
			return httpError{http.StatusBadRequest, n + " is not a photo"}
		}
	}
	for _, n := range in.Names {
		if err := os.Remove(filepath.Join(s.captureDir(), n)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return s.captures(w, r)
}
