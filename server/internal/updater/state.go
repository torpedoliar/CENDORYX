package updater

import (
	"context"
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

// Test hooks so recovery can be exercised without a real Windows Installer or foreign ACLs.
var (
	msiCheckFn     = msiInProgress
	stateTrustFn   = statePathTrusted
	stateLockFn    = stateLockHeld
	stateWaitDelay = 100 * time.Millisecond
)

func readPending(e *Engine) (pendingMSIUpdate, bool) {
	var p pendingMSIUpdate
	raw, err := os.ReadFile(e.pendingPath())
	if err != nil || len(raw) == 0 || json.Unmarshal(raw, &p) != nil || p.RunID == "" {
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
	Phase       string    `json:"phase"` // verify | backup | install
	FromVersion string    `json:"from_version,omitempty"`
	ToVersion   string    `json:"to_version,omitempty"`
	Trigger     string    `json:"trigger,omitempty"`
	StartedAt   time.Time `json:"started_at,omitempty"`
}

const (
	stateFileName   = "updater-state.json"
	validConfigName = "updater.conf.valid"
	// recoveryVerdictName is what the boot recovery script (deploy/windows/recovery.ps1) left
	// for the run it finished: verdict ok|rolled_back for a version it saw healthy. Only
	// trusted, only for the pending run, only to skip the long wait for the other version.
	recoveryVerdictName = "recovery.json"
)

// stateDirForEnv is the state folder from the environment or the Windows default.
func stateDirForEnv() string {
	if s := strings.TrimSpace(os.Getenv("CENDORYX_UPDATER_STATE_DIR")); s != "" {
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

// stateDir is empty when the platform keeps no separate state journal (Linux keeps its step log
// beside the programs instead).
func stateDir(cfg Config) string {
	if s := strings.TrimSpace(cfg.StateDir); s != "" {
		return s
	}
	return stateDirForEnv()
}

func (e *Engine) usesState() bool {
	return e.cfg.Mode == "native" && e.effectiveOS() == "windows" && stateDir(e.cfg) != ""
}

func (e *Engine) statePath() string { return filepath.Join(stateDir(e.cfg), stateFileName) }
func (e *Engine) validConfPath() string {
	return filepath.Join(stateDir(e.cfg), validConfigName)
}

// stateTrusted refuses a link even when a test hook makes every owner trusted: a link
// redirects the secrets written to the state folder on any OS.
func stateTrusted(path string) bool {
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	return stateTrustFn(path)
}

// ensureStateDir makes the state folder and refuses one that is not ours: a link, or owned by
// another account, could redirect the secrets written there.
func ensureStateDir(dir string) error {
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() || !stateTrusted(dir) {
			return errors.New("state folder is not trusted")
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if !stateTrusted(dir) {
		return errors.New("state folder is not trusted")
	}
	return nil
}

func (e *Engine) saveState(st upgradeState) error {
	if !e.usesState() {
		return nil
	}
	dir := stateDir(e.cfg)
	if err := ensureStateDir(dir); err != nil {
		return err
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
	dir := stateDir(e.cfg)
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || !stateTrusted(dir) {
		return st, false
	}
	path := e.statePath()
	if !stateTrusted(path) {
		return st, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return st, false
	}
	if json.Unmarshal(raw, &st) != nil || st.RunID == "" || st.Phase == "" || st.StartedAt.IsZero() {
		return upgradeState{}, false
	}
	return st, true
}

func (e *Engine) removeState() {
	dir := stateDir(e.cfg)
	if dir == "" {
		return
	}
	path := e.statePath()
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !stateTrusted(path) {
			return // never follow or remove a link or a file that is not ours
		}
	}
	if err := os.Remove(path); err == nil {
		syncDir(dir)
	}
}

// removeStateFor drops the state only when it belongs to runID.
func (e *Engine) removeStateFor(runID string) {
	st, ok := e.loadState()
	if !ok || (runID != "" && st.RunID != runID) {
		return
	}
	e.removeState()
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

// saveValidConfigCopy keeps the last valid updater.conf in the state folder. It never touches
// the live config: that is only rewritten when it is found unreadable at startup.
func writeValidConfigCopy(state string, raw []byte) error {
	if state == "" {
		return nil
	}
	if err := ensureStateDir(state); err != nil {
		return err
	}
	return writeFileDurable(filepath.Join(state, validConfigName), raw, 0o600)
}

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
	return writeValidConfigCopy(stateDir(e.cfg), raw)
}

// restoreConfigCopy puts the last valid config copy back when the live file cannot be read.
// A healthy live file is never rewritten, and a copy that is a link or owned by another
// account is refused. It returns nil only when the live file parses afterwards.
func restoreConfigCopy(path, copyPath string) error {
	if confValid(path) == nil {
		return nil
	}
	dir := filepath.Dir(copyPath)
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || !stateTrusted(dir) {
		return errors.New("state folder is not trusted")
	}
	if !stateTrusted(copyPath) {
		return errors.New("config copy is not trusted")
	}
	raw, err := os.ReadFile(copyPath)
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 || strings.ContainsRune(string(raw), 0) {
		return errors.New("no valid config copy")
	}
	if err := writeFileDurable(path, raw, 0o600); err != nil {
		return err
	}
	return confValid(path)
}

// waitMSIIdle waits, bounded by ctx, until Windows Installer is not running an installation
// and the boot recovery task is not finishing this run: while it holds the state lock the
// installer work and the verdict belong to it, and closing the run now would be too early.
func waitMSIIdle(ctx context.Context) bool {
	idle := func() bool { return msiCheckFn() == nil && !stateLockFn() }
	for {
		if idle() {
			return true
		}
		select {
		case <-ctx.Done():
			return idle()
		case <-time.After(stateWaitDelay):
		}
	}
}

// recoveryVerdict reads what the boot recovery left for runID: verdict ok|rolled_back and the
// version it saw healthy. Untrusted or missing file => no verdict.
func (e *Engine) recoveryVerdict(runID string) (verdict, version string, ok bool) {
	dir := stateDir(e.cfg)
	if dir == "" || runID == "" {
		return "", "", false
	}
	path := filepath.Join(dir, recoveryVerdictName)
	if !stateTrusted(path) {
		return "", "", false
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 || strings.ContainsRune(string(raw), 0) {
		return "", "", false
	}
	var v struct {
		RunID   string `json:"run_id"`
		Verdict string `json:"verdict"`
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &v) != nil || v.RunID != runID {
		return "", "", false
	}
	if v.Verdict != "ok" && v.Verdict != "rolled_back" {
		return "", "", false
	}
	return v.Verdict, v.Version, true
}

// recoverState finishes a Windows update recorded in the durable state when the run is not
// final yet. It is safe to call again: the final history is written first, and the state is
// removed only after that. While Windows Installer is still working on an installation it
// waits, bounded; if the installer is still active after the wait nothing is started or closed
// and the state stays for the next start.
func (e *Engine) recoverState(ctx context.Context) error {
	if !e.usesState() {
		return nil
	}
	e.reconcileMu.Lock()
	defer e.reconcileMu.Unlock()
	return e.recoverStateLocked(ctx)
}

func (e *Engine) recoverStateLocked(ctx context.Context) error {
	st, ok := e.loadState()
	if !ok {
		return nil
	}
	// A valid pending file is the MSI's own record and belongs to ReconcilePending.
	if p, ok := readPending(e); ok && p.RunID == st.RunID {
		return nil
	}
	if !waitMSIIdle(ctx) {
		slog.Warn("Windows Installer still active; state recovery left for the next start", "run", st.RunID)
		return errors.New("Windows Installer is still active")
	}

	hist := e.History()
	idx := -1
	for i, h := range hist {
		if h.ID == st.RunID {
			idx = i
			break
		}
	}
	now := time.Now().UTC()

	if idx < 0 {
		// The state names a run the history does not know: the history was lost or zeroed.
		// Rebuild a record from what the state itself holds, once, and never again.
		rec := RunRecord{
			ID: st.RunID, Product: st.Product, FromVersion: st.FromVersion, ToVersion: st.ToVersion,
			Trigger: st.Trigger, Status: "running", StartedAt: st.StartedAt, Step: st.Phase,
		}
		e.decideRecovered(&rec, st, e.probeVersion(rec.ToVersion), e.probeVersion(rec.FromVersion), true)
		rec.FinishedAt = &now
		e.recordRun(rec)
		if err := e.saveHistoryStrict(); err != nil {
			return fmt.Errorf("save history of the recovered run: %w", err)
		}
		e.cleanupAfterState(st.RunID)
		return nil
	}

	rec := hist[idx]
	if rec.Status != "running" {
		// Final in the history already: the state is only a leftover.
		e.cleanupAfterState(st.RunID)
		return nil
	}

	if idx != 0 {
		// A newer run exists; this one was replaced before it finished.
		if rec.Detail == nil {
			rec.Detail = &RunDetail{}
		}
		rec.Detail.Superseded = true
		rec.Status = "failed"
		rec.FinishedAt = &now
		rec.ErrorMessage = "interrupted before it finished; a later attempt replaced it, so nothing was restored"
		e.recordRun(rec)
		if err := e.saveHistoryStrict(); err != nil {
			return err
		}
		e.cleanupAfterState(st.RunID)
		return nil
	}

	slog.Warn("finishing an interrupted Windows update from state", "run", st.RunID, "phase", st.Phase)
	toAlive, fromAlive := e.probeVersion(rec.ToVersion), e.probeVersion(rec.FromVersion)
	if !toAlive && !fromAlive {
		if msiCheckFn() != nil || stateLockFn() {
			return errors.New("Windows Installer is still active")
		}
		_ = e.waitDB()
		e.startService()
		_ = e.waitReadyWithTimeout(ctx, "", e.cfg.HealthTimeout)
		toAlive, fromAlive = e.probeVersion(rec.ToVersion), e.probeVersion(rec.FromVersion)
	}
	// Never close the run while an installer is active or boot recovery still holds the
	// state lock: the outcome is not known yet.
	if msiCheckFn() != nil || stateLockFn() {
		return errors.New("Windows Installer is still active")
	}
	e.decideRecovered(&rec, st, toAlive, fromAlive, false)
	rec.FinishedAt = &now
	e.recordRun(rec)
	if err := e.saveHistoryStrict(); err != nil {
		return fmt.Errorf("save final history (state kept for the next start): %w", err)
	}
	e.cleanupAfterState(st.RunID)
	return nil
}

// probeVersion answers whether version is served right now; it starts nothing.
func (e *Engine) probeVersion(version string) bool {
	return e.alive(version, untouchedTimeout)
}

// decideRecovered sets the final fields of a run recovered from the state. The old version
// answering does not prove the database stayed unchanged: only a phase before install does.
func (e *Engine) decideRecovered(rec *RunRecord, st upgradeState, toAlive, fromAlive, orphan bool) {
	phase := st.Phase
	beforeInstall := phase == stepVerify || phase == stepBackup
	if rec.Step == "" {
		rec.Step = phase
	}
	rec.MigrationsApplied, rec.DBRestored = false, false
	switch {
	case toAlive:
		rec.Status = "succeeded"
		rec.ReasonCode, rec.Recovered, rec.DataUnchanged = "", false, false
		rec.ErrorMessage = ""
		if rec.Step == "" || beforeInstall {
			rec.Step = stepInstall
		}
	case fromAlive && beforeInstall:
		rec.Status = "rolled_back"
		rec.Recovered, rec.ReasonCode, rec.DataUnchanged = true, reasonInterrupted, true
		rec.ErrorMessage = fmt.Sprintf("the update was interrupted at %s; nothing was replaced and %s is running", phase, rec.FromVersion)
	case fromAlive:
		// After install began migrations may have run: without proof the data is unchanged
		// this is a check, never "restored" or "not started".
		rec.Status = "rolled_back"
		rec.Recovered, rec.ReasonCode, rec.DataUnchanged = true, reasonInterrupted, false
		rec.Step = stepInstall
		rec.ErrorMessage = fmt.Sprintf("the update was interrupted at %s; %s is running again, migrations may have run: check the data before restoring anything", phase, rec.FromVersion)
	default:
		rec.Status = "failed"
		rec.Recovered, rec.ReasonCode, rec.DataUnchanged = false, reasonInterrupted, false
		if orphan {
			rec.ErrorMessage = fmt.Sprintf("an update state was found without history for run %s (phase %s) and no version answered; check the server and restore from the backup if needed", st.RunID, phase)
		} else {
			rec.ErrorMessage = fmt.Sprintf("the update was interrupted at %s and no version answered after restart; check the server and restore from the backup if needed", phase)
		}
	}
}

// cleanupAfterState removes what the final record replaced: the state, and a pending file
// that was missing, empty or corrupt when recovery began.
func (e *Engine) cleanupAfterState(runID string) {
	if _, ok := readPending(e); !ok {
		if _, err := os.Lstat(e.pendingPath()); err == nil {
			_ = os.Remove(e.pendingPath())
		}
	}
	e.removeStateFor(runID)
	e.removeRecoveryVerdict(runID)
}

// removeRecoveryVerdict drops the boot recovery verdict of runID once the run is final; a
// verdict of another run stays, and an untrusted file is never followed or removed.
func (e *Engine) removeRecoveryVerdict(runID string) {
	dir := stateDir(e.cfg)
	if dir == "" {
		return
	}
	path := filepath.Join(dir, recoveryVerdictName)
	if !stateTrusted(path) {
		return
	}
	if raw, err := os.ReadFile(path); err == nil {
		var v struct {
			RunID string `json:"run_id"`
		}
		if json.Unmarshal(raw, &v) == nil && runID != "" && v.RunID != runID {
			return
		}
	}
	if err := os.Remove(path); err == nil {
		syncDir(dir)
	}
}
