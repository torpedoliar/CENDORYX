package updater_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

// rig is a server whose "binary" is a text file holding its version ("bad" never gets ready), a
// database held in memory, and an updater in front of both. A dead updater is runtime.Goexit.
type rig struct {
	t    *testing.T
	cfg  updater.Config
	keys license.KeyRing
	priv ed25519.PrivateKey

	mu       sync.Mutex
	serving  string // "" while down
	refuse   string // a version that will not get ready
	events   []string
	data     string
	applied  []string
	deadline map[string]time.Duration // what each database call was given
	dumps    []string                 // paths restored from

	dumpErr, checkErr, migrateErr error
	dieIn                         string    // database call that kills the updater, once
	dbReady                       time.Time // PostgreSQL does not answer before this
	migrateTakes                  time.Duration
	updaterBin                    string // the bundle's cendoryx-updater, when it ships one
}

func newRig(t *testing.T) *rig {
	t.Helper()
	t.Cleanup(updater.SetStateTrustForTest(true))
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	r := &rig{t: t, keys: keys, priv: priv, serving: "0.1.0", data: "old",
		applied: []string{"0001_base.sql"}, deadline: map[string]time.Duration{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.serving == "" || time.Now().Before(r.dbReady) {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprintf(w, `{"version":%q}`, r.serving)
	}))
	t.Cleanup(srv.Close)
	r.cfg = updater.Config{
		Product: release.ProductCendoryx, Mode: "native",
		DataDir: filepath.Join(root, "data"), BinDir: filepath.Join(root, "bin"), MigrationsDir: filepath.Join(root, "mig"),
		DatabaseURL: "fake", ReadyURL: srv.URL + "/readyz", VersionURL: srv.URL + "/v1/version",
		HealthTimeout: time.Second,
		StateDir:      filepath.Join(root, "state"),
	}
	for _, d := range []string{r.cfg.DataDir, r.cfg.BinDir, r.cfg.MigrationsDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	r.write(filepath.Join(r.cfg.BinDir, exeName("cendoryx")), "0.1.0")
	r.write(filepath.Join(r.cfg.BinDir, exeName("cendoryx-admin")), "0.1.0")
	r.write(filepath.Join(r.cfg.MigrationsDir, "0001_base.sql"), "-- base")
	return r
}

func (r *rig) write(path, content string) {
	r.t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o640); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) read(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "missing"
	}
	return string(raw)
}

func (r *rig) bins() [2]string {
	return [2]string{r.read(filepath.Join(r.cfg.BinDir, exeName("cendoryx"))), r.read(filepath.Join(r.cfg.BinDir, exeName("cendoryx-admin")))}
}

func (r *rig) log(event string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *rig) Stop(context.Context) error {
	r.log("stop")
	r.mu.Lock()
	r.serving = ""
	r.mu.Unlock()
	return nil
}

func (r *rig) Start(context.Context) error {
	r.log("start")
	v := r.read(filepath.Join(r.cfg.BinDir, exeName("cendoryx")))
	r.mu.Lock()
	defer r.mu.Unlock()
	if v == "bad" || v == r.refuse || v == "missing" {
		v = ""
	}
	r.serving = v
	return nil
}

func (r *rig) die(call string) bool {
	if r.dieIn != call {
		return false
	}
	r.dieIn = ""
	return true
}

func (r *rig) db() updater.DBForTest {
	given := func(ctx context.Context, call string) {
		if d, ok := ctx.Deadline(); ok {
			r.deadline[call] = time.Until(d)
		}
	}
	type state struct {
		Data    string
		Applied []string
	}
	return updater.DBForTest{
		Ping: func(context.Context) error {
			if time.Now().Before(r.dbReady) {
				return errors.New("the database system is starting up")
			}
			return nil
		},
		Dump: func(ctx context.Context, path string) error {
			r.log("dump")
			given(ctx, "dump")
			if r.die("dump") {
				r.write(path, "half")
				runtime.Goexit()
			}
			if r.dumpErr != nil {
				r.write(path, "half")
				return r.dumpErr
			}
			raw, _ := json.Marshal(state{r.data, r.applied})
			r.write(path, string(raw))
			return nil
		},
		Check: func(_ context.Context, path string) error {
			if r.checkErr != nil {
				return r.checkErr
			}
			var s state
			return json.Unmarshal([]byte(r.read(path)), &s)
		},
		Restore: func(ctx context.Context, path string) error {
			r.log("restore")
			given(ctx, "restore")
			r.dumps = append(r.dumps, path)
			if r.die("restore") {
				r.data = "half restored"
				runtime.Goexit()
			}
			var s state
			if err := json.Unmarshal([]byte(r.read(path)), &s); err != nil {
				return err
			}
			r.data, r.applied = s.Data, s.Applied
			return nil
		},
		Applied: func(context.Context) ([]string, error) { return slices.Clone(r.applied), nil },
		Migrate: func(context.Context, string) (bool, error) {
			r.log("migrate")
			r.data = "migrated"
			time.Sleep(r.migrateTakes)
			if r.die("migrate") {
				runtime.Goexit()
			}
			if r.migrateErr != nil {
				return true, r.migrateErr
			}
			r.applied = append(r.applied, "0002_new.sql")
			return true, nil
		},
	}
}

func (r *rig) engine() *updater.Engine {
	eng := updater.NewEngine(r.cfg, r.keys, r)
	eng.SetDBForTest(r.db())
	return eng
}

// apply installs 0.2.0, whose binaries hold newBin. It returns even if the updater "died".
func (r *rig) apply(eng *updater.Engine, newBin string) (run updater.RunRecord) {
	r.t.Helper()
	files := map[string][]byte{
		exeName("cendoryx"):        []byte(newBin),
		exeName("cendoryx-admin"):  []byte(newBin),
		"migrations/0001_base.sql": []byte("-- base"),
		"migrations/0002_new.sql":  []byte("-- new"),
	}
	if r.updaterBin != "" {
		files["cendoryx-updater"] = []byte(r.updaterBin)
	}
	bundle := buildReleaseBundle(r.t, r.priv, release.ProductCendoryx, "0.2.0", files, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		run, _ = eng.ApplyBundle(context.Background(), bytes.NewReader(bundle), int64(len(bundle)), "up.zip", "manual", "0.1.0", nil)
	}()
	<-done
	return run
}

// restart is the updater coming back after it died.
func (r *rig) restart() updater.RunRecord {
	r.t.Helper()
	eng := updater.NewStoppedEngineForTest(r.cfg, r.keys, r)
	eng.SetDBForTest(r.db())
	eng.RecoverForTest()
	h := eng.History()
	if len(h) != 1 {
		r.t.Fatalf("history = %+v, want one run", h)
	}
	return h[0]
}

// stepLog is beside the programs, outside the data dir the service owns.
func (r *rig) stepLog() string { return filepath.Join(r.cfg.BinDir, "updater-journal.json") }

func (r *rig) dumpFiles() []string {
	m, _ := filepath.Glob(filepath.Join(r.cfg.DataDir, "updater-backups", "*.dump"))
	return m
}

func (r *rig) noStepLog() {
	r.t.Helper()
	if _, err := os.Stat(r.stepLog()); !os.IsNotExist(err) {
		r.t.Fatalf("step log left behind: %v", err)
	}
}

func linuxTarget(t *testing.T) { t.Cleanup(updater.SetTargetOSForTest("linux")) }

func TestServerStopsBeforeTheBackup(t *testing.T) {
	linuxTarget(t)
	r := newRig(t)
	run := r.apply(r.engine(), "0.2.0")
	if run.Status != "succeeded" || run.Step != "check" || run.StepAt == nil || run.ReasonCode != "" {
		t.Fatalf("run = %+v", run)
	}
	if want := []string{"stop", "dump", "migrate", "start"}; !slices.Equal(r.events, want) {
		t.Fatalf("order = %v, want %v", r.events, want)
	}
	// The dump is not squeezed into the ten minutes of the other steps.
	if r.deadline["dump"] < 50*time.Minute {
		t.Fatalf("dump was given %v, want an hour", r.deadline["dump"])
	}
	r.noStepLog()
}

func TestSecondBinaryCopyFailureKeepsOldPair(t *testing.T) {
	linuxTarget(t)
	for reason, fail := range map[string]error{
		"disk_low":       errors.New("write: no space left on device"),
		"install_failed": errors.New("write: input/output error"),
	} {
		t.Run(reason, func(t *testing.T) {
			r := newRig(t)
			copies := 0
			t.Cleanup(updater.SetCopyBinaryHookForTest(func(string) error {
				if copies++; copies == 2 {
					return fail
				}
				return nil
			}))
			run := r.apply(r.engine(), "0.2.0")
			if run.Status != "rolled_back" || !run.Recovered || !run.DataUnchanged || run.Step != "install" || run.ReasonCode != reason {
				t.Fatalf("run = %+v", run)
			}
			if got := r.bins(); got != [2]string{"0.1.0", "0.1.0"} {
				t.Fatalf("binaries = %v, want the old pair", got)
			}
			if r.serving != "0.1.0" || slices.Contains(r.events, "restore") {
				t.Fatalf("serving %q, events %v", r.serving, r.events)
			}
			r.noStepLog()
		})
	}
}

func TestOldVersionThatStaysDownIsNotRolledBack(t *testing.T) {
	linuxTarget(t)
	r := newRig(t)
	r.refuse = "0.1.0"
	r.migrateErr = errors.New("0002_new.sql: exit status 3: psql:x.sql:1: NOTICE:  42P07: skipping\npsql:x.sql:2: ERROR:  42P01: relation does not exist")
	run := r.apply(r.engine(), "0.2.0")
	if run.Status != "failed" || run.Recovered || !run.DBRestored || run.ReasonCode != "migration_failed" || run.Step != "migrate" {
		t.Fatalf("run = %+v", run)
	}
	if run.Detail == nil || run.Detail.Migration != "0002_new.sql" || run.Detail.SQLState != "42P01" {
		t.Fatalf("detail = %+v", run.Detail)
	}
	if r.deadline["restore"] < 50*time.Minute {
		t.Fatalf("restore was given %v, want an hour", r.deadline["restore"])
	}
}

func TestBackupFailureReplacesNothing(t *testing.T) {
	linuxTarget(t)
	for reason, set := range map[string]func(*rig){
		"disk_low":      func(r *rig) { r.dumpErr = errors.New("could not write to output file: No space left on device") },
		"backup_failed": func(r *rig) { r.checkErr = errors.New("pg_restore: error: input file is too short") },
	} {
		t.Run(reason, func(t *testing.T) {
			r := newRig(t)
			set(r)
			run := r.apply(r.engine(), "0.2.0")
			if run.Status != "failed" || run.ReasonCode != reason || run.Step != "backup" || !run.Recovered || !run.DataUnchanged || run.BackupFile != "" {
				t.Fatalf("run = %+v", run)
			}
			if got := r.dumpFiles(); len(got) != 0 {
				t.Fatalf("half dump left: %v", got)
			}
			if r.serving != "0.1.0" || r.bins() != [2]string{"0.1.0", "0.1.0"} || slices.Contains(r.events, "migrate") {
				t.Fatalf("serving %q, binaries %v, events %v", r.serving, r.bins(), r.events)
			}
		})
	}
}

// Contract section 4: a new updater after a death at each logged step.
func TestInterruptedUpdateIsFinishedOnce(t *testing.T) {
	linuxTarget(t)
	old, next := [2]string{"0.1.0", "0.1.0"}, [2]string{"0.2.0", "0.2.0"}
	for name, tc := range map[string]struct {
		atStep   string // the updater dies once this step is logged
		inCall   string // or inside this database call
		atCopy   int    // or at this binary copy
		newBin   string
		staleOld bool // an earlier update left .old files behind

		status, step, reason string
		bins                 [2]string
		data                 string
		dbRestored           bool
	}{
		"verify":                     {atStep: "verify", status: "failed", step: "verify", reason: "interrupted", bins: old, data: "old"},
		"backup":                     {atStep: "backup", status: "failed", step: "backup", reason: "interrupted", bins: old, data: "old"},
		"half a dump":                {inCall: "dump", status: "failed", step: "backup", reason: "interrupted", bins: old, data: "old"},
		"install":                    {atStep: "install", status: "rolled_back", step: "install", reason: "interrupted", bins: old, data: "old", dbRestored: true},
		"install with a stale .old":  {atStep: "install", staleOld: true, status: "rolled_back", step: "install", reason: "interrupted", bins: old, data: "old", dbRestored: true},
		"first binary half swapped":  {atCopy: 1, staleOld: true, status: "rolled_back", step: "install", reason: "interrupted", bins: old, data: "old", dbRestored: true},
		"second binary half swapped": {atCopy: 2, staleOld: true, status: "rolled_back", step: "install", reason: "interrupted", bins: old, data: "old", dbRestored: true},
		"migrate logged":             {atStep: "migrate", status: "rolled_back", step: "migrate", reason: "interrupted", bins: old, data: "old", dbRestored: true},
		"half migrated":              {inCall: "migrate", status: "rolled_back", step: "migrate", reason: "interrupted", bins: old, data: "old", dbRestored: true},
		"check, new version healthy": {atStep: "check", status: "succeeded", step: "check", bins: next, data: "migrated"},
		"check, new version broken":  {atStep: "check", newBin: "bad", status: "rolled_back", step: "check", reason: "interrupted", bins: old, data: "old", dbRestored: true},
		"while restoring":            {inCall: "restore", newBin: "bad", status: "rolled_back", step: "check", reason: "not_healthy", bins: old, data: "old", dbRestored: true},
		"restore logged":             {atStep: "restore", newBin: "bad", status: "rolled_back", step: "check", reason: "not_healthy", bins: old, data: "old", dbRestored: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			if tc.staleOld {
				r.write(filepath.Join(r.cfg.BinDir, exeName("cendoryx")+".old"), "0.0.9")
				r.write(filepath.Join(r.cfg.BinDir, exeName("cendoryx-admin")+".old"), "0.0.9")
			}
			eng := r.engine()
			eng.SetStepHookForTest(func(step string) {
				if step == tc.atStep {
					runtime.Goexit()
				}
			})
			r.dieIn = tc.inCall
			copies := 0
			restoreCopy := updater.SetCopyBinaryHookForTest(func(dst string) error {
				if copies++; copies == tc.atCopy {
					r.write(dst, "half")
					runtime.Goexit()
				}
				return nil
			})
			newBin := tc.newBin
			if newBin == "" {
				newBin = "0.2.0"
			}
			r.apply(eng, newBin)
			restoreCopy()
			if _, err := os.Stat(r.stepLog()); err != nil {
				t.Fatalf("no step log after the death: %v", err)
			}

			run := r.restart()
			if run.Status != tc.status || run.Step != tc.step || run.ReasonCode != tc.reason || run.DBRestored != tc.dbRestored || run.FinishedAt == nil {
				t.Fatalf("run = %+v", run)
			}
			if tc.status != "succeeded" && !run.Recovered {
				t.Fatalf("the old version answers, so recovered: %+v", run)
			}
			if got := r.bins(); got != tc.bins {
				t.Fatalf("binaries = %v, want %v", got, tc.bins)
			}
			if r.data != tc.data || r.serving != tc.bins[0] {
				t.Fatalf("data %q serving %q", r.data, r.serving)
			}
			if tc.step == "verify" || tc.step == "backup" {
				if got := r.dumpFiles(); len(got) != 0 || run.BackupFile != "" {
					t.Fatalf("half dump kept: %v %+v", got, run)
				}
			}
			if tc.dbRestored {
				if got := r.dumpFiles(); len(got) != 1 {
					t.Fatalf("the dump must stay: %v", got)
				}
				for _, p := range r.dumps {
					if p != r.dumps[0] {
						t.Fatalf("restored from different dumps: %v", r.dumps)
					}
				}
			}
			if tc.inCall == "restore" && len(r.dumps) != 2 {
				t.Fatalf("restore ran %d times, want again", len(r.dumps))
			}
			r.noStepLog()

			events := len(r.events)
			if again := r.restart(); again.Status != tc.status || len(r.events) != events {
				t.Fatalf("finished twice: %+v, events %v", again, r.events[events:])
			}
		})
	}
}

// diedAtCheck leaves an update that died with the new version installed and holding new data.
func diedAtCheck(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	eng := r.engine()
	eng.SetStepHookForTest(func(step string) {
		if step == "check" {
			runtime.Goexit()
		}
	})
	r.apply(eng, "0.2.0")
	r.data = "written by 0.2.0"
	return r
}

// After a power cut PostgreSQL may take longer than the health timeout. The new version must not
// be judged, and its data thrown away, before the database is up.
func TestHealthyNewVersionSurvivesASlowDatabaseStart(t *testing.T) {
	linuxTarget(t)
	r := diedAtCheck(t)
	r.dbReady = time.Now().Add(3 * time.Second) // the health timeout is 1s
	run := r.restart()
	if run.Status != "succeeded" || r.data != "written by 0.2.0" || slices.Contains(r.events, "restore") {
		t.Fatalf("run %+v data %q events %v", run, r.data, r.events)
	}
}

func TestDatabaseThatNeverStartsRestoresNothing(t *testing.T) {
	linuxTarget(t)
	r := diedAtCheck(t)
	t.Cleanup(updater.SetTimeoutsForTest(time.Minute, 100*time.Millisecond))
	r.dbReady = time.Now().Add(time.Hour)
	run := r.restart()
	if run.Status != "failed" || run.Recovered || run.DBRestored || run.Step != "check" {
		t.Fatalf("run = %+v", run)
	}
	if r.data != "written by 0.2.0" || slices.Contains(r.events, "restore") || r.bins() != [2]string{"0.2.0", "0.2.0"} {
		t.Fatalf("data %q events %v binaries %v", r.data, r.events, r.bins())
	}
	if got := r.dumpFiles(); len(got) != 1 {
		t.Fatalf("the dump must stay: %v", got)
	}
	r.noStepLog()
}

// Migrations that used up their budget must not fail the health check of a version that serves.
func TestHealthCheckHasItsOwnTime(t *testing.T) {
	linuxTarget(t)
	r := newRig(t)
	t.Cleanup(updater.SetTimeoutsForTest(200*time.Millisecond, time.Minute))
	r.migrateTakes = 500 * time.Millisecond
	run := r.apply(r.engine(), "0.2.0")
	if run.Status != "succeeded" || slices.Contains(r.events, "restore") {
		t.Fatalf("run %+v events %v", run, r.events)
	}
}

// A binary that cannot be put back must not be reported as recovered, even if the server answers.
func TestBinaryThatCannotBeRestoredIsNotRecovered(t *testing.T) {
	linuxTarget(t)
	r := newRig(t)
	eng := r.engine()
	admin := filepath.Join(r.cfg.BinDir, exeName("cendoryx-admin"))
	eng.SetStepHookForTest(func(step string) {
		if step == "check" { // a folder that is not empty can be neither removed nor replaced
			_ = os.Remove(admin)
			if err := os.MkdirAll(filepath.Join(admin, "x"), 0o750); err != nil {
				panic(err)
			}
		}
	})
	run := r.apply(eng, "bad")
	if run.Status != "failed" || run.Recovered || !strings.Contains(run.ErrorMessage, "program restore failed") {
		t.Fatalf("run = %+v", run)
	}
}

// link makes a symbolic link, or on Windows (where that needs a privilege) a junction, which
// only points at folders.
func link(t *testing.T, target, path string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		return
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", path, target).CombinedOutput(); err != nil {
		t.Fatalf("junction: %v %s", err, out)
	}
}

// Recovery runs as root or SYSTEM on what the step log names. Anything but a known program and a
// plain entry in its own folder means nothing is restored and a person has to look.
func TestStepLogThatPointsElsewhereIsNotFollowed(t *testing.T) {
	linuxTarget(t)
	const dump = "pre-update-20261230T000000Z.dump"
	for name, bend := range map[string]func(t *testing.T, r *rig, victim string, log map[string]any){
		"unknown program": func(_ *testing.T, r *rig, _ string, log map[string]any) {
			r.write(filepath.Join(r.cfg.BinDir, "other.old"), "planted")
			log["bins"] = []string{"other"}
		},
		"program outside its folder": func(_ *testing.T, r *rig, _ string, log map[string]any) {
			r.write(filepath.Join(r.cfg.MigrationsDir, "0001_base.sql.old"), "planted")
			log["bins"] = []string{"../mig/0001_base.sql"}
		},
		"temp folder elsewhere": func(_ *testing.T, _ *rig, victim string, log map[string]any) {
			log["temp_dir"] = victim
		},
		"temp folder is a link": func(t *testing.T, _ *rig, victim string, log map[string]any) {
			path := filepath.Join(os.TempDir(), fmt.Sprintf("cdx-upd-test-%d", time.Now().UnixNano()))
			link(t, victim, path)
			t.Cleanup(func() { _ = os.Remove(path) })
			log["temp_dir"] = path
		},
		"dump outside its folder": func(_ *testing.T, _ *rig, _ string, log map[string]any) {
			log["dump"] = "../" + dump
		},
		"dump is a link": func(t *testing.T, r *rig, victim string, log map[string]any) {
			path := filepath.Join(r.cfg.DataDir, "updater-backups", "pre-update-20250102T000000Z.dump")
			target := victim
			if runtime.GOOS != "windows" {
				target = filepath.Join(victim, "keep")
			}
			link(t, target, path)
			log["dump"] = "pre-update-20250102T000000Z.dump"
		},
		"migration backup outside its folder": func(_ *testing.T, _ *rig, _ string, log map[string]any) {
			log["mig_backup"] = "../mig-old-1"
		},
		"migration backup is a link": func(t *testing.T, r *rig, victim string, log map[string]any) {
			link(t, victim, filepath.Join(r.cfg.DataDir, "updater-backups", "mig-old-linked"))
			log["mig_backup"] = "mig-old-linked"
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			victim := filepath.Join(t.TempDir(), "victim")
			dumps := filepath.Join(r.cfg.DataDir, "updater-backups")
			for _, d := range []string{victim, dumps} {
				if err := os.MkdirAll(d, 0o750); err != nil {
					t.Fatal(err)
				}
			}
			r.write(filepath.Join(victim, "keep"), "planted")
			r.write(filepath.Join(dumps, dump), `{"Data":"stale"}`)
			for _, n := range []string{"cendoryx", "cendoryx-admin"} {
				r.write(filepath.Join(r.cfg.BinDir, exeName(n)+".old"), "0.0.9")
			}
			rec := updater.RunRecord{ID: "r1", FromVersion: "0.1.0", ToVersion: "0.2.0", Status: "running", Step: "migrate"}
			history, _ := json.Marshal([]updater.RunRecord{rec})
			r.write(filepath.Join(r.cfg.DataDir, "updater-history.json"), string(history))
			log := map[string]any{"step": "migrate", "run": rec, "dump": dump,
				"bins": []string{exeName("cendoryx"), exeName("cendoryx-admin")}}
			bend(t, r, victim, log)
			raw, _ := json.Marshal(log)
			r.write(r.stepLog(), string(raw))

			run := r.restart()
			if run.Status != "failed" || run.Recovered || run.ReasonCode != "interrupted" {
				t.Fatalf("run = %+v", run)
			}
			if r.data != "old" || slices.Contains(r.events, "restore") || slices.Contains(r.events, "stop") {
				t.Fatalf("restored anyway: data %q events %v", r.data, r.events)
			}
			if r.bins() != [2]string{"0.1.0", "0.1.0"} || r.read(filepath.Join(r.cfg.BinDir, exeName("cendoryx")+".old")) != "0.0.9" {
				t.Fatalf("programs changed: %v", r.bins())
			}
			if got := r.read(filepath.Join(r.cfg.MigrationsDir, "0001_base.sql")); got != "-- base" {
				t.Fatalf("migrations changed: %q", got)
			}
			if _, err := os.Stat(filepath.Join(r.cfg.MigrationsDir, "keep")); !os.IsNotExist(err) {
				t.Fatal("a linked folder was copied into the migrations")
			}
			if r.read(filepath.Join(victim, "keep")) != "planted" {
				t.Fatal("the link target was touched")
			}
		})
	}
}

// Nothing but a terminal brings back an updater whose file is gone, so a power cut at any point
// of its self-replacement must leave the old or the new one under its name.
func TestUpdaterFileIsNeverMissing(t *testing.T) {
	t.Cleanup(updater.SetExitFnForTest(func(int) {}))
	for _, noLinks := range []bool{false, true} {
		t.Run(fmt.Sprintf("hard links refused=%v", noLinks), func(t *testing.T) {
			if noLinks {
				t.Cleanup(updater.SetNoHardLinksForTest())
			}
			for cut, died := 1, true; died; cut++ {
				dir := t.TempDir()
				dst := filepath.Join(dir, "cendoryx-updater")
				src := filepath.Join(t.TempDir(), "cendoryx-updater")
				for path, content := range map[string]string{dst: "old updater", dst + ".old": "older updater", src: "new updater"} {
					if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
						t.Fatal(err)
					}
				}
				points := 0
				died = false
				restore := updater.SetReplacePointForTest(func() {
					if points++; points == cut {
						died = true
						runtime.Goexit()
					}
				})
				done := make(chan struct{})
				go func() {
					defer close(done)
					if err := updater.SelfUpdateUpdater(dir, src, nil); err != nil {
						t.Error(err)
					}
				}()
				<-done
				restore()
				got, err := os.ReadFile(dst)
				if err != nil || string(got) != "old updater" && string(got) != "new updater" {
					t.Fatalf("after a cut at point %d the updater is %q (%v)", cut, got, err)
				}
				// The next update can still replace it, whatever was left behind.
				if err := updater.SelfUpdateUpdater(dir, src, nil); err != nil {
					t.Fatal(err)
				}
				if got, _ := os.ReadFile(dst); string(got) != "new updater" {
					t.Fatalf("after a cut at point %d the next replacement gave %q", cut, got)
				}
				if !died {
					if old, _ := os.ReadFile(dst + ".old"); string(old) != "new updater" {
						t.Fatalf(".old = %q, want the file that was replaced", old)
					}
					if cut < 3 {
						t.Fatalf("only %d cut points", cut-1)
					}
				}
			}
		})
	}
}

// rigWithUpdater ships a new updater in the bundle and records each exit the engine asks for.
func rigWithUpdater(t *testing.T) (*rig, *[]int) {
	t.Helper()
	linuxTarget(t)
	exits := &[]int{}
	t.Cleanup(updater.SetExitFnForTest(func(code int) { *exits = append(*exits, code) }))
	r := newRig(t)
	r.updaterBin = "new updater"
	r.write(filepath.Join(r.cfg.BinDir, "cendoryx-updater"), "old updater")
	return r, exits
}

func (r *rig) updaterFiles() (current, staged string) {
	dst := filepath.Join(r.cfg.BinDir, "cendoryx-updater")
	return r.read(dst), r.read(dst + ".new")
}

// Wherever the power goes, the updater must end up as old or as new as the server: an old updater
// beside a new server blocks every later update (updater_outdated) until someone uses a terminal.
func TestUpdaterKeepsPaceWithTheServerAfterAPowerCut(t *testing.T) {
	for cut, died := 1, true; died; cut++ {
		r, exits := rigWithUpdater(t)
		points := 0
		died = false
		restore := updater.SetReplacePointForTest(func() {
			if points++; points == cut {
				died = true
				runtime.Goexit()
			}
		})
		r.apply(r.engine(), "0.2.0")
		restore()
		if got, _ := r.updaterFiles(); got != "old updater" && got != "new updater" {
			t.Fatalf("cut %d: updater = %q", cut, got)
		}
		if !died {
			if cut < 4 || len(*exits) != 1 {
				t.Fatalf("%d cut points, exits %v", cut-1, *exits)
			}
			continue
		}
		run := r.restart()
		want := "old updater" // nothing was replaced yet
		if run.Status == "succeeded" {
			want = "new updater"
		}
		if got, staged := r.updaterFiles(); got != want || staged != "missing" || r.serving == "0.2.0" != (want == "new updater") {
			t.Fatalf("cut %d: run %s, updater %q (want %q), staged %q, server %q", cut, run.Status, got, want, staged, r.serving)
		}
	}
}

func TestPowerCutBeforeTheRenameInstallsTheStagedUpdater(t *testing.T) {
	for name, tc := range map[string]struct {
		changed bool
		want    string
		exits   int
	}{
		"as staged": {want: "new updater", exits: 1},
		"changed":   {changed: true, want: "old updater"},
	} {
		t.Run(name, func(t *testing.T) {
			r, exits := rigWithUpdater(t)
			eng := r.engine()
			eng.SetStepHookForTest(func(step string) {
				if step == "check" {
					runtime.Goexit()
				}
			})
			r.apply(eng, "0.2.0")
			if tc.changed {
				r.write(filepath.Join(r.cfg.BinDir, "cendoryx-updater.new"), "not what was verified")
			}
			run := r.restart()
			if got, _ := r.updaterFiles(); run.Status != "succeeded" || got != tc.want || len(*exits) != tc.exits {
				t.Fatalf("run %s, updater %q, exits %v", run.Status, got, *exits)
			}
		})
	}
}

func TestUpdateThatIsUndoneDropsTheStagedUpdater(t *testing.T) {
	for name, tc := range map[string]struct {
		newBin, dieAt string
		set           func(*rig)
	}{
		"backup failed":               {newBin: "0.2.0", set: func(r *rig) { r.dumpErr = errors.New("disk full") }},
		"rolled back":                 {newBin: "bad"},
		"rolled back after the death": {newBin: "bad", dieAt: "check"},
	} {
		t.Run(name, func(t *testing.T) {
			r, exits := rigWithUpdater(t)
			if tc.set != nil {
				tc.set(r)
			}
			eng := r.engine()
			eng.SetStepHookForTest(func(step string) {
				if step == tc.dieAt {
					runtime.Goexit()
				}
			})
			r.apply(eng, tc.newBin)
			if tc.dieAt != "" {
				r.restart()
			}
			if got, staged := r.updaterFiles(); got != "old updater" || staged != "missing" || len(*exits) != 0 {
				t.Fatalf("updater %q staged %q exits %v", got, staged, *exits)
			}
		})
	}
}

func TestNewEngineFinishesAnInterruptedRun(t *testing.T) {
	linuxTarget(t)
	r := newRig(t)
	r.cfg.DatabaseURL = "" // the engine built by NewEngine has the real database calls
	eng := r.engine()
	eng.SetStepHookForTest(func(step string) {
		if step == "backup" {
			runtime.Goexit()
		}
	})
	r.apply(eng, "0.2.0")

	back := updater.NewEngine(r.cfg, r.keys, r)
	for end := time.Now().Add(20 * time.Second); back.Busy() && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	if h := back.History(); back.Busy() || len(h) != 1 || h[0].Status != "failed" || h[0].ReasonCode != "interrupted" {
		t.Fatalf("busy %v history %+v", back.Busy(), h)
	}
	r.noStepLog()
}

func TestStepLogOfAFinishedRunChangesNothing(t *testing.T) {
	linuxTarget(t)
	r := newRig(t)
	rec := updater.RunRecord{ID: "11111111-1111-4111-8111-111111111111", FromVersion: "0.1.0", ToVersion: "0.2.0", Status: "succeeded"}
	history, _ := json.Marshal([]updater.RunRecord{rec})
	r.write(filepath.Join(r.cfg.DataDir, "updater-history.json"), string(history))
	if err := os.MkdirAll(filepath.Dir(r.stepLog()), 0o750); err != nil {
		t.Fatal(err)
	}
	left, _ := json.Marshal(map[string]any{"step": "migrate", "run": rec, "bins": []string{exeName("cendoryx")}})
	r.write(r.stepLog(), string(left))
	r.write(filepath.Join(r.cfg.BinDir, exeName("cendoryx")+".old"), "0.0.9")

	if run := r.restart(); run.Status != "succeeded" || len(r.events) != 0 || r.bins()[0] != "0.1.0" {
		t.Fatalf("run %+v events %v binaries %v", run, r.events, r.bins())
	}
	r.noStepLog()
}

// A rollback has no step log: only its half renamed binary is put back.
func TestRunningRecordWithoutStepLog(t *testing.T) {
	linuxTarget(t)
	r := newRig(t)
	history, _ := json.Marshal([]updater.RunRecord{{ID: "r1", FromVersion: "0.2.0", ToVersion: "0.1.0", Trigger: "rollback", Status: "running"}})
	r.write(filepath.Join(r.cfg.DataDir, "updater-history.json"), string(history))
	cur := filepath.Join(r.cfg.BinDir, exeName("cendoryx"))
	r.write(cur+".old", "0.1.0")
	r.write(cur+".rb-tmp", "0.2.0")
	if err := os.Remove(cur); err != nil {
		t.Fatal(err)
	}
	r.serving = ""

	run := r.restart()
	if run.Status != "rolled_back" || !run.Recovered || run.ReasonCode != "interrupted" || r.serving != "0.2.0" {
		t.Fatalf("run %+v serving %q", run, r.serving)
	}
}

// Windows: nothing is restored by hand, and a log without a pending MSI replaced nothing.
func TestWindowsDeathBeforeMsiexec(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	for _, logged := range []string{"backup", "install"} {
		t.Run(logged, func(t *testing.T) {
			r := newRig(t)
			if err := os.MkdirAll(filepath.Dir(r.stepLog()), 0o750); err != nil {
				t.Fatal(err)
			}
			left, _ := json.Marshal(map[string]any{"step": logged, "bins": []string{exeName("cendoryx")},
				"run": updater.RunRecord{ID: "r1", FromVersion: "0.1.0", ToVersion: "0.2.0", Status: "running", Step: logged}})
			r.write(r.stepLog(), string(left))
			r.write(filepath.Join(r.cfg.BinDir, exeName("cendoryx")+".old"), "0.0.9")

			run := r.restart()
			if run.Status != "failed" || run.Step != "backup" || !run.Recovered || !run.DataUnchanged || run.ReasonCode != "interrupted" {
				t.Fatalf("run = %+v", run)
			}
			if r.bins()[0] != "0.1.0" || slices.Contains(r.events, "stop") {
				t.Fatalf("binaries %v events %v", r.bins(), r.events)
			}
		})
	}
}

func TestWindowsMSIFailureFacts(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	const stamp = "WixQuietExec:  2026-12-30T01:00:00Z "
	const failed = "Installation success or error status: 1603.\r\n"
	for name, tc := range map[string]struct {
		log, reason string
		unchanged   bool
	}{
		// A truncated log proves nothing: the same snapshot alone is not "data unchanged".
		"truncated log": {log: failed, reason: "install_failed", unchanged: false},
		"none pending":  {log: stamp + "applying database migrations\r\n" + stamp + "migrations applied: 0\r\n" + failed, reason: "install_failed", unchanged: true},
		"migrations failed": {log: stamp + "applying database migrations\r\n" + stamp +
			"FAILED: 0071_notification_read.sql: relation already exists\r\n" + failed, reason: "migration_failed"},
		"wait ready after migrations": {log: stamp + "applying database migrations\r\n" + stamp + "migrations applied: 1\r\n" +
			stamp + "ERROR the server did not become ready on port 8080\r\n" + stamp + "FAILED: the server did not become ready on port 8080\r\n" + failed,
			reason: "not_healthy"},
		"backup failed": {log: "WixQuietExec:  ERROR the update was stopped: the backup before it did not succeed\r\n" + failed,
			reason: "backup_failed", unchanged: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			t.Cleanup(updater.SetStartMSIFnForTest(func(_, logPath string, _ func(int)) error {
				return os.WriteFile(logPath, []byte(tc.log), 0o600)
			}))
			eng := r.engine()
			bundle := buildWindowsMSIBundle(t, r.priv, "0.2.0", []byte("msi"))
			run, err := eng.ApplyBundle(context.Background(), bytes.NewReader(bundle), int64(len(bundle)), "up.zip", "manual", "0.1.0", nil)
			if err != nil || run.Status != "running" || run.Step != "install" {
				t.Fatalf("apply = %+v, %v", run, err)
			}
			r.noStepLog() // updater-pending.json is the record now
			pending := r.read(filepath.Join(r.cfg.DataDir, "updater-pending.json"))
			if !strings.Contains(pending, "0001_base.sql") {
				t.Fatalf("pending has no migration list: %s", pending)
			}
			if err := eng.ReconcilePending(context.Background()); err != nil {
				t.Fatal(err)
			}
			got := eng.History()[0]
			if got.Status != "rolled_back" || !got.Recovered || got.Step != "install" || got.ReasonCode != tc.reason || got.DataUnchanged != tc.unchanged {
				t.Fatalf("run = %+v", got)
			}
			if got.Detail == nil || got.Detail.InstallerCode != 1603 {
				t.Fatalf("detail = %+v", got.Detail)
			}
		})
	}
}
