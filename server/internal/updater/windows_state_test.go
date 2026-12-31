package updater_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

// A power cut during a Windows update back from the dashboard has to end the run cleanly on
// the next start: the state folder keeps the run ID, phase and versions where the data folder
// cannot zero it.

func stateDirOf(cfg updater.Config) string { return cfg.StateDir }

func readState(t *testing.T, cfg updater.Config) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(stateDirOf(cfg), "updater-state.json"))
	if err != nil {
		t.Fatalf("state file: %v", err)
	}
	var st map[string]any
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("state file is not JSON: %v (%q)", err, raw)
	}
	return st
}

// A Windows run is accepted only after its state is on disk; every phase it reaches updates
// the state; the state goes only after the final history is saved.
func TestWindowsRunSavesStateBeforeStarting(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	r := newRig(t)
	t.Cleanup(updater.SetStartMSIFnForTest(func(_, logPath string, _ func(int)) error {
		return os.WriteFile(logPath, []byte("Installation success or error status: 0.\r\n"), 0o600)
	}))
	eng := r.engine()
	eng.SetReconcileTimeoutForTest(200 * time.Millisecond)
	bundle := buildWindowsMSIBundle(t, r.priv, "0.2.0", []byte("msi"))
	run, err := eng.ApplyBundle(context.Background(), bytes.NewReader(bundle), int64(len(bundle)), "up.zip", "manual", "0.1.0", nil)
	if err != nil || run.Status != "running" {
		t.Fatalf("apply = %+v, %v", run, err)
	}
	st := readState(t, r.cfg)
	if st["run_id"] != run.ID || st["phase"] != "install" || st["from_version"] != "0.1.0" || st["to_version"] != "0.2.0" {
		t.Fatalf("state = %v", st)
	}
	if err := eng.ReconcilePending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(stateDirOf(r.cfg), "updater-state.json")); !os.IsNotExist(err) {
		t.Fatalf("state left after the final result was saved: %v", err)
	}
}

// Refusing before any action: when the state cannot be written the run is refused, not started.
func TestWindowsRunRefusedWhenStateCannotBeWritten(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	r := newRig(t)
	// A file where the state folder should be: every write under it fails.
	if err := os.WriteFile(stateDirOf(r.cfg), []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	started := false
	t.Cleanup(updater.SetStartMSIFnForTest(func(_, _ string, _ func(int)) error {
		started = true
		return nil
	}))
	bundle := buildWindowsMSIBundle(t, r.priv, "0.2.0", []byte("msi"))
	run, err := r.engine().ApplyBundle(context.Background(), bytes.NewReader(bundle), int64(len(bundle)), "up.zip", "manual", "0.1.0", nil)
	if err == nil || run.Status != "failed" || started {
		t.Fatalf("run = %+v, err = %v, started = %v", run, err, started)
	}
	if _, err := os.Stat(filepath.Join(r.cfg.DataDir, "updater-pending.json")); !os.IsNotExist(err) {
		t.Fatalf("pending file written for a refused run")
	}
}

// A power cut right after acceptance leaves the run "running" in the data history and the run
// ID, phase and versions in the state; the next start closes the run once.
func TestWindowsPowerCutAfterAcceptIsClosedOnce(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	r := newRig(t)
	eng := r.engine()
	t.Cleanup(updater.SetStartMSIFnForTest(func(_, _ string, _ func(int)) error {
		return os.ErrDeadlineExceeded // never reached: the test dies first
	}))
	// Simulate: run accepted, the process dies before msiexec starts.
	run := updater.RunRecord{ID: "5b8f3e1a-1111-4111-8111-111111111111", Product: release.ProductCendoryx, FromVersion: "0.1.0", ToVersion: "0.2.0", Trigger: "upload", Status: "running", StartedAt: time.Now().UTC(), Step: "verify"}
	r.seedHistory(run)
	state, _ := json.Marshal(map[string]any{"run_id": run.ID, "product": run.Product, "phase": "verify", "from_version": "0.1.0", "to_version": "0.2.0", "trigger": "upload", "started_at": run.StartedAt})
	if err := os.MkdirAll(stateDirOf(r.cfg), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDirOf(r.cfg), "updater-state.json"), state, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = eng
	back := r.engine()
	// The state-driven recovery is asynchronous; give it time to finish.
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		if _, err := os.Stat(filepath.Join(stateDirOf(r.cfg), "updater-state.json")); os.IsNotExist(err) && !back.Busy() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	h := back.History()
	if len(h) != 1 || h[0].Status != "rolled_back" || !h[0].Recovered || h[0].ReasonCode != "interrupted" || h[0].FinishedAt == nil {
		t.Fatalf("history = %+v", h)
	}
	if r.serving != "0.1.0" || slicesContains(r.events, "stop") {
		t.Fatalf("serving %q events %v", r.serving, r.events)
	}
	if _, err := os.Stat(filepath.Join(stateDirOf(r.cfg), "updater-state.json")); !os.IsNotExist(err) {
		t.Fatalf("state left behind after the run closed: %v", err)
	}
	// A second start reads the final history and changes nothing.
	again := r.engine()
	for end := time.Now().Add(5 * time.Second); again.Busy() && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	if h2 := again.History(); len(h2) != 1 || h2[0].Status != "rolled_back" || !h2[0].FinishedAt.Equal(*h[0].FinishedAt) {
		t.Fatalf("second start changed the run: %+v", h2)
	}
}

func slicesContains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// A state file that is empty or garbage, or one whose run ID is not in the (zero-filled)
// history, is ignored: no run is invented and no record is touched.
func TestWindowsStateEmptyOrCorruptIsIgnored(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	for name, content := range map[string]string{
		"empty":     "",
		"zeros":     strings.Repeat("\x00", 128),
		"garbage":   "{\"run_id\":",
		"unknownID": `{"run_id":"6c9f4e2b-2222-4222-8222-222222222222","phase":"install","from_version":"0.1.0","to_version":"0.2.0","started_at":"2026-12-30T01:00:00Z"}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			// A power cut zeroed the history file: no record survives.
			r.write(filepath.Join(r.cfg.DataDir, "updater-history.json"), strings.Repeat("\x00", 64))
			if err := os.MkdirAll(stateDirOf(r.cfg), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stateDirOf(r.cfg), "updater-state.json"), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			back := r.engine()
			for end := time.Now().Add(5 * time.Second); back.Busy() && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			}
			if h := back.History(); len(h) != 0 {
				t.Fatalf("history = %+v, want none invented from an untrusted state", h)
			}
			if slicesContains(r.events, "stop") {
				t.Fatalf("recovery touched the service: %v", r.events)
			}
		})
	}
}

// A zero-filled updater.conf is replaced from the valid copy kept with the state.
func TestZeroedConfigRestoredFromValidCopy(t *testing.T) {
	t.Cleanup(updater.SetStateTrustForTest(true))
	t.Setenv("CENDORYX_UPDATER_STATE_DIR", t.TempDir())
	cfg := `
CENDORYX_UPDATER_PRODUCT=cendoryx
CENDORYX_UPDATER_LISTEN_ADDR=127.0.0.1:18910
CENDORYX_UPDATER_TOKEN=0123456789abcdef
CENDORYX_UPDATER_MODE=native
CENDORYX_UPDATER_DATA_DIR=(temp)
CENDORYX_UPDATER_BIN_DIR=(temp)
CENDORYX_UPDATER_MIGRATIONS_DIR=(temp)\migrations
CENDORYX_UPDATER_DATABASE_URL=postgres://u:p@127.0.0.1:5432/db
CENDORYX_UPDATER_READY_URL=http://127.0.0.1:8080/readyz
CENDORYX_UPDATER_VERSION_URL=http://127.0.0.1:8080/v1/version
`
	dir := t.TempDir()
	conf := filepath.Join(dir, "updater.conf")
	_ = os.WriteFile(conf, []byte(strings.ReplaceAll(cfg, "(temp)", dir)), 0o600)
	if _, _, err := updater.LoadConfig(conf); err != nil {
		t.Fatalf("load: %v", err)
	}
	backup := filepath.Join(os.Getenv("CENDORYX_UPDATER_STATE_DIR"), "updater.conf.valid")
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("valid copy not written: %v", err)
	}
	// Power cut: the file is the right length, all zeros.
	_ = os.WriteFile(conf, make([]byte, 700), 0o600)
	got, _, err := updater.LoadConfig(conf)
	if err != nil || got.Product != release.ProductCendoryx || got.AuthToken != "0123456789abcdef" {
		t.Fatalf("load after zero fill = %+v, %v", got, err)
	}
}

func writeStateFile(t *testing.T, cfg updater.Config, st map[string]any) {
	t.Helper()
	if err := os.MkdirAll(stateDirOf(cfg), 0o750); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(st)
	if err := os.WriteFile(filepath.Join(stateDirOf(cfg), "updater-state.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func waitRecovery(t *testing.T, cfg updater.Config, eng *updater.Engine) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		if _, err := os.Stat(filepath.Join(stateDirOf(cfg), "updater-state.json")); os.IsNotExist(err) && !eng.Busy() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("state recovery did not finish")
}

// Guard (1): the old version answering after install began does not prove the data is unchanged.
func TestStateRecoveryAfterInstallDoesNotClaimDataUnchanged(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	r := newRig(t)
	run := updater.RunRecord{ID: "7d1e2f3a-3333-4333-8333-333333333333", Product: release.ProductCendoryx, FromVersion: "0.1.0", ToVersion: "0.2.0", Trigger: "upload", Status: "running", StartedAt: time.Now().UTC(), Step: "install"}
	r.seedHistory(run)
	writeStateFile(t, r.cfg, map[string]any{"run_id": run.ID, "product": run.Product, "phase": "install", "from_version": "0.1.0", "to_version": "0.2.0", "trigger": "upload", "started_at": run.StartedAt})
	back := r.engine()
	waitRecovery(t, r.cfg, back)
	h := back.History()
	if len(h) != 1 || h[0].Status != "rolled_back" || !h[0].Recovered || h[0].DataUnchanged || h[0].Step != "install" {
		t.Fatalf("history = %+v, want rolled_back with DataUnchanged=false and step install (check, not restored)", h)
	}
	if h[0].ErrorMessage == "" || strings.Contains(h[0].ErrorMessage, "nothing was replaced") {
		t.Fatalf("message = %q", h[0].ErrorMessage)
	}
}

// Guard (2): a pending file that is missing, empty or corrupt lets the valid state do the recovery.
func TestStateRecoveryWhenPendingIsMissingEmptyOrCorrupt(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	for name, content := range map[string]*string{
		"missing": nil,
		"empty":   ptr(""),
		"zeros":   ptr(strings.Repeat("\x00", 64)),
		"corrupt": ptr(`{"run_id":`),
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			run := updater.RunRecord{ID: "8e2f3a4b-4444-4444-8444-444444444444", Product: release.ProductCendoryx, FromVersion: "0.1.0", ToVersion: "0.2.0", Trigger: "upload", Status: "running", StartedAt: time.Now().UTC(), Step: "install"}
			r.seedHistory(run)
			writeStateFile(t, r.cfg, map[string]any{"run_id": run.ID, "product": run.Product, "phase": "install", "from_version": "0.1.0", "to_version": "0.2.0", "trigger": "upload", "started_at": run.StartedAt})
			pending := filepath.Join(r.cfg.DataDir, "updater-pending.json")
			if content != nil {
				if err := os.WriteFile(pending, []byte(*content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			back := r.engine()
			waitRecovery(t, r.cfg, back)
			h := back.History()
			if len(h) != 1 || h[0].Status != "rolled_back" || !h[0].Recovered || h[0].ReasonCode != "interrupted" {
				t.Fatalf("history = %+v", h)
			}
			// The damaged pending file is gone once the run is final.
			if _, err := os.Stat(pending); !os.IsNotExist(err) {
				t.Fatalf("damaged pending file left behind: %v", err)
			}
		})
	}
}

// Guard (2): while Windows Installer is still active the run is not closed and no service started.
func TestStateRecoveryWaitsWhileMSIActive(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	r := newRig(t)
	// Installer stays active past the short test budget: never idle.
	t.Cleanup(updater.SetMSICheckForTest(func() error { return os.ErrDeadlineExceeded }))
	run := updater.RunRecord{ID: "9f3a4b5c-5555-4555-8555-555555555555", Product: release.ProductCendoryx, FromVersion: "0.1.0", ToVersion: "0.2.0", Trigger: "upload", Status: "running", StartedAt: time.Now().UTC(), Step: "install"}
	r.seedHistory(run)
	writeStateFile(t, r.cfg, map[string]any{"run_id": run.ID, "product": run.Product, "phase": "install", "from_version": "0.1.0", "to_version": "0.2.0", "trigger": "upload", "started_at": run.StartedAt})
	back := r.engine()
	back.SetReconcileTimeoutForTest(300 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if err := back.RecoverStateForTest(ctx); err == nil {
		t.Fatal("recovery closed the run while Windows Installer was active")
	}
	h := back.History()
	if len(h) != 1 || h[0].Status != "running" || slicesContains(r.events, "start") || slicesContains(r.events, "stop") {
		t.Fatalf("history = %+v events = %v", h, r.events)
	}
	if _, err := os.Stat(filepath.Join(stateDirOf(r.cfg), "updater-state.json")); err != nil {
		t.Fatalf("state removed while installer active: %v", err)
	}
}

// Boot recovery (recovery.ps1) holds the state lock while it inspects/repairs the run: the
// service must wait instead of closing the run before the repair has settled.
func TestStateRecoveryWaitsWhileBootRecoveryHoldsStateLock(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	r := newRig(t)
	locked := true
	t.Cleanup(updater.SetStateLockForTest(func() bool { return locked }))
	run := updater.RunRecord{ID: "c26d7e8f-8888-4888-8888-888888888888", Product: release.ProductCendoryx, FromVersion: "0.1.0", ToVersion: "0.2.0", Trigger: "upload", Status: "running", StartedAt: time.Now().UTC(), Step: "install"}
	r.seedHistory(run)
	writeStateFile(t, r.cfg, map[string]any{"run_id": run.ID, "product": run.Product, "phase": "install", "from_version": "0.1.0", "to_version": "0.2.0", "trigger": "upload", "started_at": run.StartedAt})
	back := r.engine()
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	if err := back.RecoverStateForTest(ctx); err == nil {
		t.Fatal("recovery closed the run while boot recovery held the state lock")
	}
	h := back.History()
	if len(h) != 1 || h[0].Status != "running" || slicesContains(r.events, "start") || slicesContains(r.events, "stop") {
		t.Fatalf("history = %+v events = %v", h, r.events)
	}
	if _, err := os.Stat(filepath.Join(stateDirOf(r.cfg), "updater-state.json")); err != nil {
		t.Fatalf("state removed while boot recovery held the lock: %v", err)
	}
	// Once boot recovery lets go, the same start closes the run.
	locked = false
	if err := back.RecoverStateForTest(context.Background()); err != nil {
		t.Fatalf("recovery after unlock: %v", err)
	}
	h = back.History()
	if len(h) != 1 || h[0].Status != "rolled_back" || !h[0].Recovered || h[0].ReasonCode != "interrupted" {
		t.Fatalf("history after unlock = %+v", h)
	}
}

// A reboot after the pending run was finalized once must not judge or change it again: the
// second start finds no pending file and leaves the recorded result, including DataUnchanged,
// untouched.
func TestWindowsPendingRebootJudgesOnce(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	r := newRig(t)
	const stamp = "WixQuietExec:  2026-12-30T07:37:58Z "
	log := stamp + "applying database migrations\r\n" + stamp + "migrations applied: 1\r\n" +
		stamp + "ERROR the server did not become ready on port 8080\r\n" + stamp + "FAILED: the server did not become ready on port 8080\r\n" +
		"Installation success or error status: 1603.\r\n"
	t.Cleanup(updater.SetStartMSIFnForTest(func(_, logPath string, _ func(int)) error {
		return os.WriteFile(logPath, []byte(log), 0o600)
	}))
	eng := r.engine()
	eng.SetReconcileTimeoutForTest(300 * time.Millisecond)
	bundle := buildWindowsMSIBundle(t, r.priv, "0.2.0", []byte("msi"))
	if _, err := eng.ApplyBundle(context.Background(), bytes.NewReader(bundle), int64(len(bundle)), "up.zip", "manual", "0.1.0", nil); err != nil {
		t.Fatal(err)
	}
	r.noStepLog()
	if err := eng.ReconcilePending(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := eng.History()
	if len(h) != 1 || h[0].Status != "rolled_back" || h[0].ReasonCode != "not_healthy" || h[0].DataUnchanged {
		t.Fatalf("history = %+v, want rolled_back/not_healthy with data_unchanged=false", h)
	}
	finished := *h[0].FinishedAt
	if _, err := os.Stat(filepath.Join(stateDirOf(r.cfg), "updater-state.json")); !os.IsNotExist(err) {
		t.Fatalf("state left after the run closed: %v", err)
	}
	// Reboot: a fresh engine reconciles again from disk; pending and state are gone, so the
	// recorded run stays exactly as it was finished.
	again := r.engine()
	if err := again.ReconcilePending(context.Background()); err != nil {
		t.Fatal(err)
	}
	h2 := again.History()
	if len(h2) != 1 || h2[0].Status != h[0].Status || h2[0].ReasonCode != h[0].ReasonCode || h2[0].DataUnchanged != h[0].DataUnchanged || !h2[0].FinishedAt.Equal(finished) {
		t.Fatalf("second boot changed the run: %+v (was %+v)", h2, h)
	}
}

// Boot recovery (deploy/windows/recovery.ps1) left a verdict for the pending run: the service
// does not wait the long reconcile timeout, and a "rolled_back" verdict records the interrupted
// rollback instead of "update verification failed".
func TestPendingHonoursBootRecoveryVerdict(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	for _, tc := range []struct{ verdict, want string }{{"ok", "succeeded"}, {"rolled_back", "rolled_back"}} {
		t.Run(tc.verdict, func(t *testing.T) {
			r := newRig(t)
			run := updater.RunRecord{ID: "d37e8f90-9999-4999-8999-999999999999", Product: release.ProductCendoryx, FromVersion: "0.1.0", ToVersion: "0.2.0", Trigger: "upload", Status: "running", StartedAt: time.Now().UTC(), Step: "install"}
			r.seedHistory(run)
			if err := os.MkdirAll(stateDirOf(r.cfg), 0o750); err != nil {
				t.Fatal(err)
			}
			pending, _ := json.Marshal(map[string]any{"run_id": run.ID, "product": run.Product, "from_version": "0.1.0", "to_version": "0.2.0", "trigger": "upload", "msi_path": "x.msi", "log_path": "", "started_at": run.StartedAt})
			if err := os.WriteFile(filepath.Join(r.cfg.DataDir, "updater-pending.json"), pending, 0o600); err != nil {
				t.Fatal(err)
			}
			verVersion := "0.2.0"
			if tc.verdict == "rolled_back" {
				verVersion = "0.1.0"
			}
			ver := verVersion
			verdict, _ := json.Marshal(map[string]any{"run_id": run.ID, "verdict": tc.verdict, "version": verVersion})
			if err := os.WriteFile(filepath.Join(stateDirOf(r.cfg), "recovery.json"), verdict, 0o600); err != nil {
				t.Fatal(err)
			}
			r.mu.Lock()
			r.serving = ver
			r.mu.Unlock()
			// NewStoppedEngineForTest: no startRecovery goroutine competes for the reconcile lock.
			eng := updater.NewStoppedEngineForTest(r.cfg, r.keys, r)
			eng.SetDBForTest(r.db())
			// The reconcile timeout stays long: a verdict must shorten the wait.
			eng.SetReconcileTimeoutForTest(10 * time.Minute)
			start := time.Now()
			if err := eng.ReconcilePending(context.Background()); err != nil {
				t.Fatalf("reconcile: %v", err)
			}
			if time.Since(start) > 5*time.Second {
				t.Fatalf("reconcile waited %v despite the boot recovery verdict", time.Since(start))
			}
			h := eng.History()
			if len(h) != 1 || h[0].Status != tc.want {
				t.Fatalf("history = %+v, want %s", h, tc.want)
			}
			if tc.verdict == "rolled_back" && (h[0].ReasonCode != "interrupted" || !h[0].Recovered || h[0].DataUnchanged) {
				t.Fatalf("rolled_back verdict: reason=%q recovered=%v data_unchanged=%v", h[0].ReasonCode, h[0].Recovered, h[0].DataUnchanged)
			}
			if _, err := os.Stat(filepath.Join(stateDirOf(r.cfg), "recovery.json")); !os.IsNotExist(err) {
				t.Fatalf("verdict left after the run closed: %v", err)
			}
			if _, err := os.Stat(filepath.Join(r.cfg.DataDir, "updater-pending.json")); !os.IsNotExist(err) {
				t.Fatalf("pending left after the run closed: %v", err)
			}
		})
	}
}

// The boot task may acquire the state lock after the service starts reconciling; the verdict
// written later must still shorten the wait instead of waiting the full reconcile timeout.
func TestPendingLateBootRecoveryVerdictShortensWait(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	r := newRig(t)
	run := updater.RunRecord{ID: "d37e8f90-8888-4888-8888-888888888888", Product: release.ProductCendoryx, FromVersion: "0.1.0", ToVersion: "0.2.0", Trigger: "upload", Status: "running", StartedAt: time.Now().UTC(), Step: "install"}
	r.seedHistory(run)
	if err := os.MkdirAll(stateDirOf(r.cfg), 0o750); err != nil {
		t.Fatal(err)
	}
	pending, _ := json.Marshal(map[string]any{"run_id": run.ID, "product": run.Product, "from_version": "0.1.0", "to_version": "0.2.0", "trigger": "upload", "msi_path": "x.msi", "log_path": "", "started_at": run.StartedAt})
	if err := os.WriteFile(filepath.Join(r.cfg.DataDir, "updater-pending.json"), pending, 0o600); err != nil {
		t.Fatal(err)
	}
	verdictPath := filepath.Join(stateDirOf(r.cfg), "recovery.json")
	go func() {
		time.Sleep(300 * time.Millisecond)
		verdict, _ := json.Marshal(map[string]any{"run_id": run.ID, "verdict": "rolled_back", "version": "0.1.0"})
		_ = os.WriteFile(verdictPath, verdict, 0o600)
	}()
	eng := updater.NewStoppedEngineForTest(r.cfg, r.keys, r)
	eng.SetDBForTest(r.db())
	eng.SetReconcileTimeoutForTest(10 * time.Minute)
	start := time.Now()
	if err := eng.ReconcilePending(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("reconcile waited %v despite the late boot recovery verdict", time.Since(start))
	}
	h := eng.History()
	if len(h) != 1 || h[0].Status != "rolled_back" || h[0].ReasonCode != "interrupted" || !h[0].Recovered {
		t.Fatalf("history = %+v, want rolled_back/interrupted/recovered", h)
	}
	if _, err := os.Stat(verdictPath); !os.IsNotExist(err) {
		t.Fatalf("verdict left after the run closed: %v", err)
	}
}

// Guard (3): a state whose run ID is not in the (lost or zeroed) history is settled once,
// recorded in the rebuilt history, and the next boot does nothing.
func TestStateOrphanSettledOnceWhenHistoryLost(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	r := newRig(t)
	r.write(filepath.Join(r.cfg.DataDir, "updater-history.json"), strings.Repeat("\x00", 64))
	started := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	writeStateFile(t, r.cfg, map[string]any{"run_id": "a04b5c6d-6666-4666-8666-666666666666", "product": release.ProductCendoryx, "phase": "install", "from_version": "0.1.0", "to_version": "0.2.0", "trigger": "upload", "started_at": started})
	first := r.engine()
	waitRecovery(t, r.cfg, first)
	h := first.History()
	if len(h) != 1 || h[0].ID != "a04b5c6d-6666-4666-8666-666666666666" || h[0].Status == "succeeded" || h[0].DataUnchanged {
		t.Fatalf("history after orphan recovery = %+v", h)
	}
	if _, err := os.Stat(filepath.Join(stateDirOf(r.cfg), "updater-state.json")); !os.IsNotExist(err) {
		t.Fatalf("orphan state left behind: %v", err)
	}
	finished := *h[0].FinishedAt
	events := len(r.events)
	second := r.engine()
	for end := time.Now().Add(5 * time.Second); second.Busy() && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	h2 := second.History()
	if len(h2) != 1 || h2[0].Status != h[0].Status || !h2[0].FinishedAt.Equal(finished) || len(r.events) != events {
		t.Fatalf("second boot changed the run: %+v (was %+v)", h2, h)
	}
}

// Guard (4): the state stays when the final history cannot be saved, and is removed on the
// next start once it can.
func TestStateKeptWhenFinalHistoryWriteFails(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	r := newRig(t)
	run := updater.RunRecord{ID: "b15c6d7e-7777-4777-8777-777777777777", Product: release.ProductCendoryx, FromVersion: "0.1.0", ToVersion: "0.2.0", Trigger: "upload", Status: "running", StartedAt: time.Now().UTC(), Step: "verify"}
	r.seedHistory(run)
	writeStateFile(t, r.cfg, map[string]any{"run_id": run.ID, "product": run.Product, "phase": "verify", "from_version": "0.1.0", "to_version": "0.2.0", "trigger": "upload", "started_at": run.StartedAt})
	// A non-empty folder where the history tmp file must go: the durable write fails without
	// removing it.
	hist := filepath.Join(r.cfg.DataDir, "updater-history.json")
	if err := os.MkdirAll(filepath.Join(hist+".tmp", "hold"), 0o750); err != nil {
		t.Fatal(err)
	}
	back := r.engine()
	back.SetReconcileTimeoutForTest(time.Second)
	if err := back.RecoverStateForTest(context.Background()); err == nil {
		t.Fatal("recovery reported success although the history could not be saved")
	}
	if _, err := os.Stat(filepath.Join(stateDirOf(r.cfg), "updater-state.json")); err != nil {
		t.Fatalf("state removed although the final history was not saved: %v", err)
	}
	// Once the folder is writable, the next start finishes the run and the state goes.
	if err := os.RemoveAll(hist + ".tmp"); err != nil {
		t.Fatal(err)
	}
	again := r.engine()
	waitRecovery(t, r.cfg, again)
	h := again.History()
	// The record the history had before was "running"; the recovered verdict is judgeable by
	// its own fields even without DataUnchanged.
	if len(h) == 0 || h[0].Status != "rolled_back" || !h[0].Recovered || h[0].ReasonCode != "interrupted" {
		t.Fatalf("history after writable again = %+v", h)
	}
	if _, err := os.Stat(filepath.Join(stateDirOf(r.cfg), "updater-state.json")); !os.IsNotExist(err) {
		t.Fatalf("state left after the history was saved: %v", err)
	}
}

// Config copy: a healthy live file is never rewritten; an untrusted copy is refused; a failed
// write is reported.
func TestConfigCopySafety(t *testing.T) {
	state := t.TempDir()
	t.Setenv("CENDORYX_UPDATER_STATE_DIR", state)
	dir := t.TempDir()
	conf := filepath.Join(dir, "updater.conf")
	body := "CENDORYX_UPDATER_PRODUCT=cendoryx\nCENDORYX_UPDATER_TOKEN=0123456789abcdef\nCENDORYX_UPDATER_LISTEN_ADDR=127.0.0.1:18910\nCENDORYX_UPDATER_DATA_DIR=" + dir + "\nCENDORYX_UPDATER_BIN_DIR=" + dir + "\nCENDORYX_UPDATER_MIGRATIONS_DIR=" + dir + "\\m\nCENDORYX_UPDATER_DATABASE_URL=postgres://u:p@127.0.0.1:5432/d\nCENDORYX_UPDATER_READY_URL=http://127.0.0.1:8080/readyz\nCENDORYX_UPDATER_VERSION_URL=http://127.0.0.1:8080/v1/version\n"
	_ = os.WriteFile(conf, []byte(body), 0o600)
	// Healthy config: LoadConfig succeeds but writes no copy when the state folder is not trusted.
	t.Cleanup(updater.SetStateTrustForTest(false))
	before, _ := os.Stat(conf)
	if _, _, err := updater.LoadConfig(conf); err != nil {
		t.Fatalf("healthy load: %v", err)
	}
	after, _ := os.Stat(conf)
	if !before.ModTime().Equal(after.ModTime()) || before.Size() != after.Size() {
		t.Fatalf("healthy config rewritten: %v -> %v", before.ModTime(), after.ModTime())
	}
	// Zeroed config + untrusted state folder: the copy is not used and the live file not written.
	_ = os.WriteFile(conf, make([]byte, 128), 0o600)
	if _, _, err := updater.LoadConfig(conf); err == nil {
		t.Fatal("zeroed config accepted from an untrusted state folder")
	}
	if raw, _ := os.ReadFile(conf); len(raw) != 128 {
		t.Fatal("untrusted copy rewrote the live config")
	}
	// A valid copy that is a link is refused too.
	t.Cleanup(updater.SetStateTrustForTest(true))
	real := filepath.Join(t.TempDir(), "real")
	_ = os.WriteFile(real, []byte(body), 0o600)
	_ = os.Remove(filepath.Join(state, "updater.conf.valid"))
	link(t, filepath.Join(real), filepath.Join(state, "updater.conf.valid"))
	if err := updater.LoadConfigErrorForTest(conf); err == nil {
		t.Fatal("a linked config copy was used")
	}
}

func ptr(s string) *string { return &s }
