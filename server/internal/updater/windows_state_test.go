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
