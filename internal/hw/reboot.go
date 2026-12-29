package hw

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"superstrika/console/internal/config"
)

type bootRecord struct {
	Boot  string `json:"boot"`
	Clean bool   `json:"clean"`
}

// Evidence is what is known about the boot that ended without a shutdown.
type Evidence struct {
	Journal []string // last lines, "short-unix" format: seconds since 1970, host, text
	Volt    []VoltEvent
	Reset   uint64 // "vcgencmd get_rsts", 0 when unknown
}

const powerOnReset = 0x1000 // PM_RSTS_HADPOR: the chip lost power

func journalTime(line string) float64 {
	first, _, _ := strings.Cut(line, " ")
	t, _ := strconv.ParseFloat(first, 64)
	return t
}

// ExplainReboot names the most likely cause and the log lines that point to it.
func ExplainReboot(e Evidence) (reason string, detail []string) {
	var last float64
	for _, line := range e.Journal {
		last = max(last, journalTime(line))
	}
	// find returns lines with one of the words, optionally only those shortly before the end.
	find := func(within float64, words ...string) []string {
		var found []string
		for _, line := range e.Journal {
			if within > 0 && last-journalTime(line) > within {
				continue
			}
			lower := strings.ToLower(line)
			for _, w := range words {
				if strings.Contains(lower, w) {
					found = append(found, line)
					break
				}
			}
		}
		if len(found) > 5 {
			found = found[len(found)-5:]
		}
		return found
	}
	if d := find(0, "kernel panic", "internal error: oops", "unable to handle kernel"); d != nil {
		return "a kernel crash", d
	}
	if d := find(120, "critical temperature reached", "thermal shutdown"); d != nil {
		return "overheating", d
	}
	if d := find(120, "undervoltage detected", "under-voltage detected"); d != nil {
		return "low voltage. The power supply or battery could not deliver enough power", d
	}
	if d := find(60, "watchdog did not stop", "watchdog: bug", "soft lockup", "hard lockup"); d != nil {
		return "a system freeze, ended by the watchdog", d
	}
	if d := find(60, "out of memory", "oom-kill", "oom_reaper"); d != nil {
		return "running out of memory (probably)", d
	}
	if n := len(e.Volt); n > 0 {
		when := e.Volt[n-1]
		return "low voltage (probably)", []string{fmt.Sprintf(
			"The dashboard saw low voltage %d time(s) in that session, last at %s, %.0f minutes after start.",
			n, when.Time.Format("15:04:05"), when.Uptime/60)}
	}
	if e.Reset&powerOnReset != 0 {
		return "a loss of power (probably). The chip reports that it was without power, and nothing was logged", nil
	}
	if len(e.Journal) == 0 {
		return "an unknown reason, probably a loss of power. The previous system log was not saved", nil
	}
	return "an unknown reason, probably a loss of power. The log just stops", e.Journal[max(0, len(e.Journal)-3):]
}

// BootWatch keeps the "clean shutdown" marker.
type BootWatch struct {
	path string
	boot string
}

func bootID() string {
	data, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(data))
}

// StartBootWatch reports an unexpected reboot through report, which may take some seconds.
func StartBootWatch(dir, boot string, alerts *Alerts, enabled bool, gather func(boot string) Evidence) *BootWatch {
	w := &BootWatch{path: filepath.Join(dir, "boot.json"), boot: boot}
	var old bootRecord
	err := config.ReadJSON(w.path, &old)
	config.WriteJSON(w.path, bootRecord{Boot: boot})
	if err == nil && old.Boot != boot && !old.Clean && enabled {
		go func() {
			e := gather(old.Boot)
			e.Volt = alerts.Volt(old.Boot)
			reason, detail := ExplainReboot(e)
			for i, line := range detail {
				detail[i] = readableTime(line)
			}
			alerts.Add(Alert{Kind: "reboot", Title: "Unexpected reboot",
				Text: "The Pi rebooted because of " + reason + ".", Detail: detail})
		}()
	}
	return w
}

func readableTime(line string) string {
	t := journalTime(line)
	if t < 1e9 {
		return line
	}
	_, rest, _ := strings.Cut(line, " ")
	return time.Unix(int64(t), 0).Format("15:04:05") + " " + rest
}

// Close marks the shutdown as intended.
func (w *BootWatch) Close() { config.WriteJSON(w.path, bootRecord{Boot: w.boot, Clean: true}) }

func gatherEvidence(boot string) Evidence {
	var e Evidence
	id := strings.ReplaceAll(boot, "-", "")
	if out, err := exec.Command("journalctl", "-b", id, "-n", "600", "--no-pager", "-q", "-o", "short-unix").Output(); err == nil {
		if text := strings.TrimSpace(string(out)); text != "" {
			e.Journal = strings.Split(text, "\n")
		}
	}
	if out, err := exec.Command("vcgencmd", "get_rsts").Output(); err == nil {
		_, value, _ := strings.Cut(strings.TrimSpace(string(out)), "=")
		e.Reset, _ = strconv.ParseUint(strings.TrimPrefix(value, "0x"), 16, 64)
	}
	return e
}
