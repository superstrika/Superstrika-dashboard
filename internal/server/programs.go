package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"superstrika/console/internal/runner"
)

// moduleInfo is what helpers/inspect_module.py finds out.
type moduleInfo struct {
	Files     []moduleFile   `json:"files"`
	Constants map[string]any `json:"constants"`
}

type moduleFile struct {
	Path        string            `json:"path"`
	HasMain     bool              `json:"hasMain"`
	Main        string            `json:"main"`
	Flags       []json.RawMessage `json:"flags"`
	How         string            `json:"how"`
	Target      string            `json:"target"`
	ShowsWindow bool              `json:"showsWindow"`
	Error       string            `json:"error"`
}

// signature changes when a Python file is added, removed or edited. It only looks at file names,
// sizes and times.
func signature(folder, mainFile string) string {
	var newest time.Time
	var count, size int64
	look := func(info fs.FileInfo) {
		count++
		size += info.Size()
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && p != folder && (strings.HasPrefix(d.Name(), ".") || d.Name() == "__pycache__") {
			return filepath.SkipDir
		}
		if strings.HasSuffix(p, ".py") {
			if info, err := d.Info(); err == nil {
				look(info)
			}
		}
		return nil
	})
	if info, err := os.Stat(mainFile); err == nil {
		look(info)
	}
	return fmt.Sprint(folder, mainFile, count, size, newest.UnixNano())
}

// moduleInfo starts Python only when a file changed.
func (s *Server) moduleInfo() (*moduleInfo, error) {
	c := s.Store.Get()
	folder, mainFile := c.Path(c.ModuleDir), c.Path(c.MainFile)
	s.infoMu.Lock()
	defer s.infoMu.Unlock()
	key := signature(folder, mainFile)
	if s.info != nil && (key == s.infoKey || s.Runner.Running()) {
		return s.info, nil
	}
	cmd := s.helper("inspect_module.py", c.ProjectDir, folder, mainFile)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = errors.New(lastLines(string(exit.Stderr), 1))
		}
		return nil, fmt.Errorf("the robot files could not be read. Check the folders in Settings. (%w)", err)
	}
	info := &moduleInfo{}
	if err := json.Unmarshal(out, info); err != nil {
		return nil, err
	}
	s.info, s.infoKey = info, key
	return info, nil
}

func (s *Server) file(path string) (*moduleFile, error) {
	info, err := s.moduleInfo()
	if err != nil {
		return nil, err
	}
	for i := range info.Files {
		if info.Files[i].Path == path {
			return &info.Files[i], nil
		}
	}
	return nil, httpError{http.StatusNotFound, path + " is not one of the robot files"}
}

func (s *Server) logPath() string {
	c := s.Store.Get()
	if c.LogPath != "" {
		return c.Path(c.LogPath)
	}
	if info, err := s.moduleInfo(); err == nil {
		if p, ok := info.Constants["LOG_PATH"].(string); ok {
			return c.Path(p)
		}
	}
	return ""
}

func (s *Server) tree(w http.ResponseWriter, r *http.Request) error {
	info, err := s.moduleInfo()
	if err != nil {
		return err
	}
	c := s.Store.Get()
	custom := []string{}
	for _, f := range info.Files {
		if _, err := os.Stat(s.customPath(f.Path)); err == nil {
			custom = append(custom, f.Path)
		}
	}
	out := map[string]any{"files": info.Files, "constants": info.Constants, "custom": custom,
		"mainFile": c.MainFile, "models": s.models(), "config": c}
	if p := s.logPath(); p != "" {
		if _, err := os.Stat(filepath.Dir(p)); err != nil {
			out["warning"] = "The log folder " + filepath.Dir(p) + " does not exist. Programs that write a log, such as hunterV2.py, stop at once without it."
		}
	}
	return send(w, out)
}

// --- custom __main__ blocks: kept in our own folder, never in the robot's ---

func (s *Server) customPath(path string) string {
	return filepath.Join(s.Store.Dir(), "custom", strings.ReplaceAll(path, "/", "~")+".txt")
}

func (s *Server) getCustom(w http.ResponseWriter, r *http.Request) error {
	f, err := s.file(r.URL.Query().Get("path"))
	if err != nil {
		return err
	}
	text, err := os.ReadFile(s.customPath(f.Path))
	return send(w, map[string]any{"code": string(text), "saved": err == nil, "original": f.Main})
}

func (s *Server) putCustom(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Path, Code string }
	if err := body(w, r, &in); err != nil {
		return err
	}
	f, err := s.file(in.Path)
	if err != nil {
		return err
	}
	target := s.customPath(f.Path)
	if strings.TrimSpace(in.Code) == "" {
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	return os.WriteFile(target, []byte(in.Code), 0o600)
}

// --- running ---

// SplitFlags splits text like a shell does, with quotes and backslashes, but expands nothing.
func SplitFlags(text string) ([]string, error) {
	var out []string
	var word strings.Builder
	var quote rune
	inWord, escaped := false, false
	for _, c := range text {
		switch {
		case escaped:
			word.WriteRune(c)
			escaped = false
		case c == '\\' && quote != '\'':
			escaped, inWord = true, true
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				word.WriteRune(c)
			}
		case c == '"' || c == '\'':
			quote, inWord = c, true
		case c == ' ' || c == '\t' || c == '\n':
			if inWord {
				out = append(out, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(c)
			inWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, httpError{http.StatusBadRequest, "A quote in the extra flags is not closed"}
	}
	if inWord {
		out = append(out, word.String())
	}
	return out, nil
}

func (s *Server) start(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Path    string
		Flags   []string
		Extra   string
		Custom  bool
		Preview bool
	}
	if err := body(w, r, &in); err != nil {
		return err
	}
	f, err := s.file(in.Path)
	if err != nil {
		return err
	}
	extra, err := SplitFlags(in.Extra)
	if err != nil {
		return err
	}
	flags := append(in.Flags, extra...)
	c := s.Store.Get()

	target := []string{f.Target}
	if f.How == "module" {
		target = []string{"-m", f.Target}
	}
	args := append(target, flags...)
	shown := strings.Join(append([]string{"python"}, args...), " ")
	if in.Custom || in.Preview || s.Fake {
		// Only these runs go through our launcher. Every other run is plain Python.
		args = []string{filepath.Join(s.Helpers, "launch.py"), f.How, f.Target}
		if in.Custom {
			custom := s.customPath(f.Path)
			if _, err := os.Stat(custom); err != nil {
				return httpError{http.StatusBadRequest, "Save the custom main code first"}
			}
			args = append(args, "--main", custom)
			shown += "   (custom main)"
		}
		args = append(append(args, "--"), flags...)
	}
	cmd := exec.Command(c.Python, args...)
	cmd.Dir = c.ProjectDir
	cmd.Env = s.environment()
	if in.Preview {
		cmd.Env = append(cmd.Env, fmt.Sprintf("SSC_PREVIEW_FPS=%g", c.PreviewFPS), fmt.Sprintf("SSC_PREVIEW_QUALITY=%d", c.PreviewQuality))
	}
	pins := s.outputPins()

	s.useMu.Lock()
	defer s.useMu.Unlock()
	if s.Runner.Running() {
		return runner.ErrRunning
	}
	s.stopHelpers() // the program needs the pins and cameras
	s.markOutputs(pins)
	if err := s.Runner.Start(cmd, f.Path, shown, in.Preview); err != nil {
		s.unmarkOutputs()
		return fmt.Errorf("the program did not start: %w", err)
	}
	return nil
}

// programEnded runs before the Runner reports the end.
func (s *Server) programEnded() {
	if s.Store.Get().StopPinsOnExit {
		if err := s.HW.Safe(s.outputPins()); err != nil {
			s.Runner.Output.Write([]byte("\n[The motor pins could not be switched off: " + err.Error() + "]\n"))
		}
	}
	s.unmarkOutputs()
}

func (s *Server) stop(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Force bool }
	if err := body(w, r, &in); err != nil {
		return err
	}
	s.Runner.Stop(in.Force)
	return nil
}

func (s *Server) input(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Text string }
	if err := body(w, r, &in); err != nil {
		return err
	}
	return s.Runner.Input(in.Text)
}

func (s *Server) key(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Code int }
	if err := body(w, r, &in); err != nil {
		return err
	}
	if p := s.Runner.Preview(); p != nil {
		p.Key(in.Code)
	}
	return nil
}

func (s *Server) clearRun(w http.ResponseWriter, r *http.Request) error {
	s.Runner.Output.Clear()
	return nil
}

func stamp() string { return time.Now().Format("2006-01-02_15-04-05") }

func (s *Server) exportRun(w http.ResponseWriter, r *http.Request) error {
	st := s.Runner.State()
	name := strings.TrimSuffix(filepath.Base(st.Path), ".py")
	if st.ID == 0 {
		name = "empty"
	}
	attachment(w, name+"_"+stamp()+".txt")
	text, _, _ := s.Runner.Output.From(0)
	fmt.Fprintf(w, "# %s\n# started %s, %s\n\n", st.Command, st.Started.Format(time.DateTime), st.Result)
	w.Write(text)
	return errDone
}

func (s *Server) robotLog(w http.ResponseWriter, r *http.Request) error {
	path := s.logPath()
	f, err := os.Open(path)
	if err != nil {
		return httpError{http.StatusNotFound, "There is no log file at " + path}
	}
	defer f.Close()
	attachment(w, "robot-log_"+stamp()+".log")
	http.ServeContent(w, r, "", time.Time{}, f)
	return errDone
}

// --- console ---

func (s *Server) shellCommand() *exec.Cmd {
	c := s.Store.Get()
	shell := "/bin/bash"
	if _, err := os.Stat(shell); err != nil {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell, "-i")
	home, _ := os.UserHomeDir()
	cmd.Dir = home
	if _, err := os.Stat(c.ProjectDir); err == nil {
		cmd.Dir = c.ProjectDir
	}
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	// "python" means the robot's Python, as if its venv was activated.
	if bin := filepath.Dir(c.Python); filepath.Base(bin) == "bin" {
		if _, err := os.Stat(filepath.Join(filepath.Dir(bin), "pyvenv.cfg")); err == nil {
			cmd.Env = append(cmd.Env, "VIRTUAL_ENV="+filepath.Dir(bin), "PATH="+bin+":"+os.Getenv("PATH"))
		}
	}
	return cmd
}

func (s *Server) shellInput(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Text string }
	if err := body(w, r, &in); err != nil {
		return err
	}
	return s.Shell.Input(in.Text)
}

func (s *Server) shellResize(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Cols, Rows uint16 }
	if err := body(w, r, &in); err != nil {
		return err
	}
	s.Shell.Resize(in.Cols, in.Rows)
	return nil
}

func (s *Server) shellClear(w http.ResponseWriter, r *http.Request) error {
	s.Shell.Output.Clear()
	return nil
}

func (s *Server) exportShell(w http.ResponseWriter, r *http.Request) error {
	attachment(w, "console_"+stamp()+".txt")
	text, _, _ := s.Shell.Output.From(0)
	w.Write(runner.PlainText(text))
	return errDone
}
