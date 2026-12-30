package backup

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type memBackupStore struct {
	mu      sync.Mutex
	runs    map[string]store.BackupRun
	order   []string
	alerts  []string
	nextSeq int
}

func newMemBackupStore() *memBackupStore {
	return &memBackupStore{runs: make(map[string]store.BackupRun)}
}

func (m *memBackupStore) InsertBackupRun(_ context.Context, run store.BackupRun) (store.BackupRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	run.ID = "00000000-0000-0000-0000-00000000000" + string(rune('0'+m.nextSeq))
	m.runs[run.ID] = run
	m.order = append(m.order, run.ID)
	return run, nil
}

func (m *memBackupStore) FinishBackupRun(_ context.Context, id, status, fileName string, sizeBytes int64, sum, errMsg string, finishedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.runs[id]
	r.Status = status
	r.FileName = fileName
	r.SizeBytes = sizeBytes
	r.SHA256 = sum
	r.ErrorMessage = errMsg
	r.FinishedAt = &finishedAt
	m.runs[id] = r
	return nil
}

func (m *memBackupStore) ListBackupRuns(_ context.Context, limit int) ([]store.BackupRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]store.BackupRun, 0, len(m.order))
	for i := len(m.order) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, m.runs[m.order[i]])
	}
	return out, nil
}

func (m *memBackupStore) RaiseBackupFailedAlert(_ context.Context, summary string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.alerts = append(m.alerts, summary)
	return nil
}

func TestSealAndOpenBootstrap(t *testing.T) {
	plain := []byte("CENDORYX_AUTH_ENABLED=1\nCENDORYX_MASTER_KEY=abc\n")
	sealed, err := SealBootstrap(plain, "correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if bytes.Contains(sealed, []byte("CENDORYX_MASTER_KEY")) {
		t.Fatal("sealed bootstrap contains plaintext")
	}
	got, err := OpenBootstrap(sealed, "correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("opened = %q, want %q", got, plain)
	}
	if _, err := OpenBootstrap(sealed, "wrong-passphrase"); err == nil {
		t.Fatal("wrong passphrase succeeded")
	}
	if _, err := SealBootstrap(plain, ""); err == nil {
		t.Fatal("empty passphrase succeeded")
	}
}

func TestDiskUsage(t *testing.T) {
	dir := t.TempDir()
	total, free, err := DiskUsage(filepath.Join(dir, "missing-subdir"))
	if err != nil {
		t.Fatalf("disk usage: %v", err)
	}
	if total == 0 || free == 0 || free > total {
		t.Fatalf("unexpected disk numbers: total=%d free=%d", total, free)
	}
}

func readArchiveEntries(t *testing.T, archivePath string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	if strings.HasSuffix(archivePath, ".zip") {
		zr, err := zip.OpenReader(archivePath)
		if err != nil {
			t.Fatalf("open zip: %v", err)
		}
		defer zr.Close()
		for _, f := range zr.File {
			rc, err := f.Open()
			if err != nil {
				t.Fatalf("open entry %s: %v", f.Name, err)
			}
			b, err := io.ReadAll(rc)
			_ = rc.Close()
			if err != nil {
				t.Fatalf("read entry %s: %v", f.Name, err)
			}
			out[f.Name] = b
		}
		return out
	}
	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatalf("open tar.gz: %v", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("tar read %s: %v", hdr.Name, err)
		}
		out[strings.TrimPrefix(hdr.Name, "./")] = b
	}
	return out
}

func TestRunnerSuccessEncryptedAndRetention(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	bkDir := filepath.Join(root, "backups")
	if err := os.MkdirAll(filepath.Join(dataDir, "pki"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "backups"), 0o750); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dataDir, "pki", "agent-server-ca.pem"), []byte("CA-PEM"), 0o600)
	_ = os.WriteFile(filepath.Join(dataDir, "backups", "old.zip"), []byte("skip-me"), 0o600)
	_ = os.WriteFile(filepath.Join(dataDir, "setup-code.txt"), []byte("AAAAA-BBBBB"), 0o600)
	confPath := filepath.Join(root, "cendoryx.conf")
	confBytes := []byte("CENDORYX_AUTH_ENABLED=1\nCENDORYX_MASTER_KEY=xyz\n")
	_ = os.WriteFile(confPath, confBytes, 0o600)

	st := newMemBackupStore()
	now := time.Date(2026, 11, 23, 2, 0, 0, 0, time.UTC)
	r := &Runner{
		DataDir:       dataDir,
		BootstrapPath: confPath,
		DefaultDir:    bkDir,
		Store:         st,
		DumpFunc: func(_ context.Context, outFile string) error {
			return os.WriteFile(outFile, []byte("PGDMP-TEST"), 0o600)
		},
		Now: func() time.Time { return now },
	}
	r.RetentionCountOverride = 2 // below MinKeptArchives
	r.DirOverride = bkDir
	r.PassphraseOverride = "secret-pass"

	var lastRun store.BackupRun
	for i := 0; i < 4; i++ {
		now = now.Add(time.Minute)
		run, err := r.RunNow(context.Background(), "manual", "admin:test@example.com")
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		lastRun = run
	}

	files, err := os.ReadDir(bkDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != MinKeptArchives {
		t.Fatalf("retention kept %d files, want %d", len(files), MinKeptArchives)
	}

	fullPath := filepath.Join(bkDir, lastRun.FileName)
	raw, err := os.ReadFile(fullPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if lastRun.SHA256 != hex.EncodeToString(sum[:]) || lastRun.SizeBytes != int64(len(raw)) {
		t.Fatalf("metadata mismatch: sha=%s size=%d", lastRun.SHA256, lastRun.SizeBytes)
	}

	entries := readArchiveEntries(t, fullPath)
	if string(entries["db.dump"]) != "PGDMP-TEST" {
		t.Fatalf("db.dump = %q", entries["db.dump"])
	}
	if _, hasPlain := entries["cendoryx.conf"]; hasPlain {
		t.Fatal("plaintext cendoryx.conf must not be in archive when passphrase is set")
	}
	dec, err := OpenBootstrap(entries["cendoryx.conf.enc"], "secret-pass")
	if err != nil || !bytes.Equal(dec, confBytes) {
		t.Fatalf("decrypted bootstrap mismatch: %v %q", err, dec)
	}

	dataEntry := "data.tar.gz"
	if runtime.GOOS == "windows" {
		dataEntry = "data.zip"
	}
	tmpData := filepath.Join(t.TempDir(), dataEntry)
	if err := os.WriteFile(tmpData, entries[dataEntry], 0o600); err != nil {
		t.Fatal(err)
	}
	dataEntries := readArchiveEntries(t, tmpData)
	if string(dataEntries["pki/agent-server-ca.pem"]) != "CA-PEM" {
		t.Fatalf("missing CA in data archive: %+v", dataEntries)
	}
	if _, skipped := dataEntries["backups/old.zip"]; skipped {
		t.Fatal("backups/ must be excluded from data archive")
	}
	if _, skipped := dataEntries["setup-code.txt"]; skipped {
		t.Fatal("setup-code.txt must be excluded from data archive")
	}
}

func TestRunnerPlaintextAndFailureAlertAndConcurrency(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	_ = os.MkdirAll(dataDir, 0o750)
	confPath := filepath.Join(root, "cendoryx.conf")
	_ = os.WriteFile(confPath, []byte("CENDORYX_AUTH_ENABLED=1\n"), 0o600)

	st := newMemBackupStore()
	r := &Runner{
		DatabaseURL:   "postgres://cendoryx_migrator:my-super-secret@127.0.0.1:5432/cendoryx",
		DataDir:       dataDir,
		BootstrapPath: confPath,
		DefaultDir:    filepath.Join(root, "backups"),
		Store:         st,
		DumpFunc: func(_ context.Context, outFile string) error {
			return os.WriteFile(outFile, []byte("PGDMP"), 0o600)
		},
	}
	run, err := r.RunNow(context.Background(), "manual", "admin:test")
	if err != nil {
		t.Fatalf("plaintext run: %v", err)
	}
	entries := readArchiveEntries(t, filepath.Join(run.Destination, run.FileName))
	if _, ok := entries["cendoryx.conf"]; !ok {
		t.Fatal("expected plaintext cendoryx.conf when no passphrase set")
	}

	// Failure sanitizes DB credentials and raises alert.
	r.DumpFunc = func(_ context.Context, _ string) error {
		return errors.New("pg_dump failed on postgres://cendoryx_migrator:my-super-secret@127.0.0.1:5432/cendoryx")
	}
	failedRun, err := r.RunNow(context.Background(), "scheduled", "scheduler")
	if err == nil {
		t.Fatal("expected backup failure")
	}
	if failedRun.Status != "failed" || strings.Contains(failedRun.ErrorMessage, "my-super-secret") {
		t.Fatalf("failed run not sanitized or wrong status: %+v", failedRun)
	}
	if len(st.alerts) != 1 || strings.Contains(st.alerts[0], "my-super-secret") {
		t.Fatalf("alerts = %+v", st.alerts)
	}

	// Concurrent run returns ErrAlreadyRunning.
	started := make(chan struct{})
	release := make(chan struct{})
	r.DumpFunc = func(_ context.Context, outFile string) error {
		close(started)
		<-release
		return os.WriteFile(outFile, []byte("PGDMP"), 0o600)
	}
	done := make(chan error, 1)
	go func() {
		_, e := r.RunNow(context.Background(), "manual", "admin:1")
		done <- e
	}()
	<-started
	if _, err := r.RunNow(context.Background(), "manual", "admin:2"); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("concurrent run err = %v, want ErrAlreadyRunning", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first run err = %v", err)
	}
}

func TestSchedulerTriggersOncePerDay(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	_ = os.MkdirAll(dataDir, 0o750)
	confPath := filepath.Join(root, "cendoryx.conf")
	_ = os.WriteFile(confPath, []byte("CENDORYX_AUTH_ENABLED=1\n"), 0o600)

	type memSettingsBackend struct {
		rows map[string][]byte
	}
	now := time.Date(2026, 11, 23, 2, 15, 0, 0, time.Local)
	snap := settings.Defaults()
	snap.BackupEnabled = true
	snap.BackupTime = "02:15"
	snap.BackupDir = filepath.Join(root, "backups")
	svc := settings.New(&memSettingsTable{rows: map[string][]byte{}}, nil, snap)

	st := newMemBackupStore()
	r := &Runner{
		DataDir:       dataDir,
		BootstrapPath: confPath,
		DefaultDir:    filepath.Join(root, "backups"),
		Store:         st,
		Settings:      svc,
		DumpFunc: func(_ context.Context, outFile string) error {
			return os.WriteFile(outFile, []byte("PGDMP"), 0o600)
		},
		Now: func() time.Time { return now },
	}
	lastDay := ""
	r.tickSchedule(context.Background(), &lastDay)
	r.tickSchedule(context.Background(), &lastDay) // same minute, same day -> must not repeat
	if len(st.order) != 1 {
		t.Fatalf("runs = %d, want 1", len(st.order))
	}
	now = now.Add(24 * time.Hour)
	r.tickSchedule(context.Background(), &lastDay) // next day -> triggers again
	if len(st.order) != 2 {
		t.Fatalf("runs after 24h = %d, want 2", len(st.order))
	}
}

type memSettingsTable struct {
	rows map[string][]byte
}

func (m *memSettingsTable) ListInstanceSettings(context.Context) (map[string][]byte, error) {
	return m.rows, nil
}

func (m *memSettingsTable) PutInstanceSettings(_ context.Context, values map[string][]byte, _ string, _ store.SettingsAudit, _ bool, _ time.Time) (int, error) {
	for k, v := range values {
		m.rows[k] = v
	}
	return len(values), nil
}

// #64/#68: regenerable data stays out, the APK catalog and the Docker env bootstrap go in,
// and nothing is staged in the OS temp dir (tmpfs in Docker).
func TestRunnerDockerLayoutBackupIsRestorable(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	apkDir := filepath.Join(root, "apk")
	bkDir := filepath.Join(dataDir, "backups")
	for _, f := range []string{"data/pki/ca.pem", "data/maps-cache/snap.pmtiles", "data/maps/id.pmtiles", "data/updater-backups/pre-update.dump", "data/updater-cache/x.msi", "data/update-staging/staged-bundle", "data/updater-logs/msi-1.log", "apk/app.apk", "apk/_backups/old.tar.gz"} {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{"CENDORYX_MASTER_KEY": "master-key-value", "CENDORYX_SMTP_PASS": "smtp", "CENDORYX_LISTEN_ADDR": "0.0.0.0:8080"}
	r := &Runner{
		DataDir: dataDir, APKDir: apkDir, MapDir: filepath.Join(dataDir, "maps"), DefaultDir: bkDir,
		BootstrapEnv: EnvBootstrap(func(k string) string { return env[k] }),
		DumpFunc: func(_ context.Context, outFile string) error {
			return os.WriteFile(outFile, []byte("PGDMP-TEST"), 0o600)
		},
		PassphraseOverride: "secret-pass",
	}
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, filepath.Join(root, "no-such-tmp"))
	}

	open := func(passphraseSet bool) map[string][]byte {
		t.Helper()
		run, err := r.RunNow(context.Background(), "manual", "t")
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		out := readArchiveEntries(t, filepath.Join(bkDir, run.FileName))
		if _, ok := out["cendoryx.conf.enc"]; ok != passphraseSet {
			t.Fatalf("cendoryx.conf.enc present = %v", ok)
		}
		return out
	}
	nested := func(entries map[string][]byte, base string) map[string][]byte {
		t.Helper()
		for name, b := range entries {
			if strings.HasPrefix(name, base+".") {
				p := filepath.Join(root, name)
				if err := os.WriteFile(p, b, 0o600); err != nil {
					t.Fatal(err)
				}
				return readArchiveEntries(t, p)
			}
		}
		t.Fatalf("%s archive missing", base)
		return nil
	}

	out := open(true)
	data := nested(out, "data")
	if len(data) != 1 || data["pki/ca.pem"] == nil {
		t.Fatalf("data archive = %v", slices.Collect(maps.Keys(data)))
	}
	apks := nested(out, "apk")
	if len(apks) != 1 || apks["app.apk"] == nil {
		t.Fatalf("apk archive = %v", slices.Collect(maps.Keys(apks)))
	}
	conf, err := OpenBootstrap(out["cendoryx.conf.enc"], "secret-pass")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(conf), "CENDORYX_MASTER_KEY=\"master-key-value\"\n") || strings.Contains(string(conf), "LISTEN_ADDR") {
		t.Fatalf("bootstrap = %q", conf)
	}
	if !r.RestoreInfo().BootstrapIncluded {
		t.Fatal("bootstrap must be reported as included")
	}

	r.PassphraseOverride = ""
	time.Sleep(1100 * time.Millisecond) // the file name has one-second resolution
	plain := open(false)["cendoryx.conf"]
	if strings.Contains(string(plain), "master-key-value") {
		t.Fatal("MASTER_KEY must never leave unencrypted")
	}
	if r.RestoreInfo().BootstrapIncluded {
		t.Fatal("without a passphrase the bootstrap is not included")
	}
}

// restore.sh copies exactly these settings from a dashboard backup into the new server's
// .env; anything else (a native install's database URL, data dirs, listen addresses) must
// never reach a Docker server.
func TestRestoreScriptAllowsOnlyEnvBootstrapKeys(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "..", "deploy", "restore.sh"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)\n\s*dashboard_keys="\s*([A-Z0-9_\s]+?)\s*"`).FindStringSubmatch(strings.ReplaceAll(string(script), "\r", ""))
	if m == nil {
		t.Fatal(`deploy/restore.sh has no dashboard_keys="..." list`)
	}
	if got := strings.Fields(m[1]); !slices.Equal(got, envBootstrapKeys) {
		t.Fatalf("restore.sh dashboard_keys = %v, envBootstrapKeys = %v", got, envBootstrapKeys)
	}
}

// F9: a retention count of 1 used to remove the last archive taken before an upgrade.
func TestRetentionKeepsThreeNewestAndTheLastPreUpgrade(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	old := []string{"cendoryx-pre-upgrade-20261001T000000Z.zip", "cendoryx-pre-upgrade-20261101T000000Z.zip",
		"cendoryx-scheduled-20261102T000000Z.zip", "cendoryx-scheduled-20261103T000000Z.zip", "cendoryx-scheduled-20261104T000000Z.zip"}
	for i, name := range old {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := base.Add(time.Duration(i) * time.Hour)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	r := &Runner{DefaultDir: dir, DumpFunc: func(_ context.Context, out string) error { return os.WriteFile(out, []byte("PGDMP"), 0o600) }}
	r.RetentionCountOverride = 1
	run, err := r.RunNow(context.Background(), "manual", "test")
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		left = append(left, e.Name())
	}
	want := []string{run.FileName, old[1], old[3], old[4]}
	slices.Sort(want)
	if !slices.Equal(left, want) {
		t.Fatalf("left %v, want %v", left, want)
	}
}

func TestDeleteOldBackupsTakesOnlyOldArchivesByName(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "backups")
	if err := os.MkdirAll(filepath.Join(dir, "cendoryx-folder.zip"), 0o750); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	put := func(path string, hour int) {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := base.Add(time.Duration(hour) * time.Hour)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	old := "cendoryx-scheduled-1.zip"
	put(filepath.Join(dir, old), 1)
	for i := 2; i <= 4; i++ {
		put(filepath.Join(dir, fmt.Sprintf("cendoryx-scheduled-%d.zip", i)), i)
	}
	put(filepath.Join(dir, "notes.txt"), 0)
	outside := filepath.Join(root, "cendoryx-outside.zip")
	put(outside, 0)
	link := "cendoryx-link.zip"
	if err := os.Symlink(outside, filepath.Join(dir, link)); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}

	deletable, kept, err := OldBackups(dir)
	if err != nil || len(deletable) != 1 || deletable[0].Name != old || len(kept) != 3 {
		t.Fatalf("deletable %+v kept %+v %v", deletable, kept, err)
	}
	for _, bad := range []string{link, "notes.txt", "cendoryx-folder.zip", "cendoryx-scheduled-4.zip",
		"../cendoryx-outside.zip", outside, "./" + old, `..\cendoryx-outside.zip`} {
		if _, err := DeleteOldBackups(dir, []string{old, bad}); !errors.Is(err, ErrNotDeletable) {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, old)); err != nil {
		t.Fatalf("a refused request removed %s: %v", old, err)
	}
	res, err := DeleteOldBackups(dir, []string{old})
	if err != nil || len(res) != 1 || !res[0].Deleted {
		t.Fatalf("delete %+v %v", res, err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal(err)
	}
}
