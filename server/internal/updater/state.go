package updater

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/config"
)

func readPending(e *Engine) (pendingMSIUpdate, bool) {
	var p pendingMSIUpdate
	raw, err := os.ReadFile(e.pendingPath())
	if err != nil || json.Unmarshal(raw, &p) != nil || p.RunID == "" {
		return p, false
	}
	return p, true
}

// Windows upgrade state kept where only SYSTEM and Administrators can write it, outside the
// service's data folder: the updater runs as SYSTEM, and a power cut during an update can leave
// a data file filled with zeros. What it holds is names and versions only; recovery never reads
// a path from it.
type upgradeState struct {
	RunID       string    `json:"run_id"`
	Product     string    `json:"product,omitempty"`
	Phase       string    `json:"phase"`
	FromVersion string    `json:"from_version,omitempty"`
	ToVersion   string    `json:"to_version,omitempty"`
	Trigger     string    `json:"trigger,omitempty"`
	StartedAt   time.Time `json:"started_at,omitempty"`
}

const (
	stateFileName   = "updater-state.json"
	validConfigName = "updater.conf.valid"
)

// stateDir is empty when the platform keeps no separate state journal (Linux keeps its step log
// beside the programs instead).
func stateDir(cfg Config) string {
	if s := strings.TrimSpace(cfg.StateDir); s != "" {
		return s
	}
	if runtime.GOOS == "windows" {
		base := os.Getenv("ProgramData")
		if base == "" {
			base = `C:\ProgramData`
		}
		return filepath.Join(base, "Cendoryx", "updater-state")
	}
	return ""
}

func (e *Engine) usesState() bool {
	return e.cfg.Mode == "native" && e.effectiveOS() == "windows" && stateDir(e.cfg) != ""
}

func (e *Engine) statePath() string { return filepath.Join(stateDir(e.cfg), stateFileName) }
func (e *Engine) validConfPath() string {
	return filepath.Join(stateDir(e.cfg), validConfigName)
}

func (e *Engine) saveState(st upgradeState) error {
	if !e.usesState() {
		return nil
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileDurable(e.statePath(), b, 0o600)
}

func (e *Engine) loadState() (upgradeState, bool) {
	var st upgradeState
	if !e.usesState() {
		return st, false
	}
	raw, err := os.ReadFile(e.statePath())
	if err != nil {
		return st, false
	}
	if json.Unmarshal(raw, &st) != nil || st.RunID == "" || st.Phase == "" || st.StartedAt.IsZero() {
		return upgradeState{}, false
	}
	return st, true
}

func (e *Engine) removeState() {
	if stateDir(e.cfg) == "" {
		return
	}
	if err := os.Remove(e.statePath()); err == nil {
		syncDir(filepath.Dir(e.statePath()))
	}
}

func (e *Engine) stateFor(rec RunRecord, phase string) upgradeState {
	return upgradeState{
		RunID: rec.ID, Product: rec.Product, Phase: phase,
		FromVersion: rec.FromVersion, ToVersion: rec.ToVersion, Trigger: rec.Trigger, StartedAt: rec.StartedAt,
	}
}

// confValid reports whether path is a config file the updater can read, without writing it.
func confValid(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 || strings.ContainsRune(string(raw), 0) {
		return errors.New("config is empty or filled with zeros")
	}
	_, err = config.ReadBootstrapFile(path)
	return err
}

// saveConfigCopy keeps the last valid updater.conf in the state folder and flushes the live
// file. A live file that no longer parses is replaced from the copy when the updater starts.
func (e *Engine) saveConfigCopy() error {
	if stateDir(e.cfg) == "" || e.cfg.ConfigPath == "" {
		return nil
	}
	if err := confValid(e.cfg.ConfigPath); err != nil {
		return err
	}
	raw, err := os.ReadFile(e.cfg.ConfigPath)
	if err != nil {
		return err
	}
	if err := writeFileDurable(e.validConfPath(), raw, 0o600); err != nil {
		return err
	}
	return writeFileDurable(e.cfg.ConfigPath, raw, 0o600)
}

// restoreConfigCopy puts the last valid config copy back when the live file cannot be read.
// It returns nil only when the live file parses afterwards.
func restoreConfigCopy(path, copyPath string) error {
	if confValid(path) == nil {
		return nil
	}
	raw, err := os.ReadFile(copyPath)
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		return errors.New("no valid config copy")
	}
	if err := writeFileDurable(path, raw, 0o600); err != nil {
		return err
	}
	return confValid(path)
}

// recoverState finishes a Windows update recorded in the durable state when the run is not
// final yet. It runs once per run ID: the state is marked "recovering" before anything is
// judged, and a finished run is never touched again.
func (e *Engine) recoverState() {
	if !e.usesState() {
		return
	}
	st, ok := e.loadState()
	if !ok {
		return
	}
	if strings.HasPrefix(st.Phase, "final:") {
		// The final history is on disk; only the cleanup was cut off.
		e.removeState()
		return
	}
	// The run can only be finished from what this updater itself recorded; the state names
	// the ID, phase and versions and nothing else.
	hist := e.History()
	idx := -1
	for i, h := range hist {
		if h.ID == st.RunID {
			idx = i
			break
		}
	}
	if idx < 0 {
		// The state names a run this history does not know: only a "running" state can mean
		// something is half done; anything else is a leftover to drop.
		if !strings.HasPrefix(st.Phase, "final:") && st.Phase != "recovering:"+st.Phase {
			return
		}
		e.removeState()
		return
	}
	rec := hist[idx]
	if rec.Status != "running" {
		// The run is already final in the history: the state is only a leftover.
		e.removeState()
		return
	}
	// A pending MSI record is judged by ReconcilePending (it knows the log); the state only
	// covers the window before msiexec ran or after the pending file was lost.
	if _, ok := readPending(e); ok {
		return
	}
	if idx != 0 {
		// A newer run exists; this one was superseded. closeStale already ended it.
		e.removeState()
		return
	}
	slog.Warn("finishing an interrupted Windows update from state", "run", st.RunID, "phase", st.Phase)
	_ = e.waitDB()
	e.startService()
	_ = e.waitReadyWithTimeout(nil, "", e.cfg.HealthTimeout)
	status := "failed"
	switch {
	case e.alive(rec.ToVersion, untouchedTimeout):
		status = "succeeded"
		rec.ReasonCode = ""
	case e.alive(rec.FromVersion, untouchedTimeout):
		status = "rolled_back"
		rec.Recovered = true
		rec.ReasonCode = reasonInterrupted
		rec.DataUnchanged = true
		rec.ErrorMessage = fmt.Sprintf("the update was interrupted at %s; the installed version is running again, nothing was restored", st.Phase)
	default:
		rec.ReasonCode = reasonInterrupted
		rec.ErrorMessage = fmt.Sprintf("the update was interrupted at %s and no version answered after restart", st.Phase)
	}
	now := time.Now().UTC()
	rec.FinishedAt = &now
	rec.Status = status
	e.recordRun(rec)
	if e.saveHistoryStrict() == nil {
		e.removeState()
	}
}
