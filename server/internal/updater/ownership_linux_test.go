//go:build linux

package updater_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/backup"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

// The updater runs as root, the server as the data dir's owner. These need root:
// go test ./internal/updater -run ServiceAccount (in a container).
const serviceUID = 1000

// TestBackupAsServiceAccountHelper is the dashboard backup, run in a child process as the
// service account.
func TestBackupAsServiceAccountHelper(t *testing.T) {
	dataDir := os.Getenv("CDX_TEST_BACKUP_DATA_DIR")
	if dataDir == "" {
		t.Skip("run by the ServiceAccount tests")
	}
	r := &backup.Runner{
		DataDir: dataDir, APKDir: filepath.Join(dataDir, "apk"), DefaultDir: filepath.Join(dataDir, "backups"),
		DumpFunc: func(_ context.Context, out string) error { return os.WriteFile(out, []byte("PGDMP"), 0o600) },
	}
	if _, err := r.RunNow(context.Background(), "manual", "test"); err != nil {
		t.Fatal(err)
	}
}

// serviceTree makes a data dir owned by the service account under a root it can enter.
func serviceTree(t *testing.T) (root, dataDir string) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root to create root-owned files and switch account")
	}
	root, err := os.MkdirTemp("", "cdx-own-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	dataDir = filepath.Join(root, "data")
	mkdir(t, root, 0o755)
	mkdir(t, dataDir, 0o750)
	mkdir(t, filepath.Join(dataDir, "backups"), 0o750)
	for _, p := range []string{dataDir, filepath.Join(dataDir, "backups")} {
		if err := os.Chown(p, serviceUID, serviceUID); err != nil {
			t.Fatal(err)
		}
	}
	return root, dataDir
}

func mkdir(t *testing.T, p string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(p, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, p string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, []byte("x"), mode); err != nil {
		t.Fatal(err)
	}
}

func backupAsService(t *testing.T, root, dataDir string) error {
	t.Helper()
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "as-service.test")
	if err := os.WriteFile(bin, self, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-test.run=^TestBackupAsServiceAccountHelper$")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CDX_TEST_BACKUP_DATA_DIR="+dataDir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: serviceUID, Gid: serviceUID}}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	return nil
}

func owner(t *testing.T, p string) (uint32, os.FileMode) {
	t.Helper()
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t).Uid, info.Mode().Perm()
}

// What a 0.4.0 updater leaves behind after publishing the agent APK and recording its run.
func TestStartRepairsRootOwnedFilesForTheServiceAccount(t *testing.T) {
	root, dataDir := serviceTree(t)
	apk := filepath.Join(dataDir, "apk")
	tenant := filepath.Join(apk, "tenant-1")
	dumps := filepath.Join(dataDir, "updater-backups")
	outside := filepath.Join(root, "outside")
	mkdir(t, tenant, 0o750)
	mkdir(t, apk, 0o750)
	mkdir(t, dumps, 0o750)
	mkdir(t, outside, 0o750)
	write(t, filepath.Join(tenant, "agent.apk"), 0o644)
	write(t, filepath.Join(dumps, "pre-update.dump"), 0o600)
	write(t, filepath.Join(outside, "secret"), 0o600)
	write(t, filepath.Join(outside, "linked"), 0o644) // readable, so the backup can pass
	write(t, filepath.Join(dataDir, "updater-history.json"), 0o600)
	write(t, filepath.Join(dataDir, "backups", "cendoryx-pre-upgrade.tar.gz"), 0o600)
	for link, target := range map[string]string{"dir-link": outside, "file-link": filepath.Join(outside, "secret")} {
		if err := os.Symlink(target, filepath.Join(tenant, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(outside, "linked"), filepath.Join(tenant, "hard-link")); err != nil {
		t.Fatal(err)
	}
	if err := backupAsService(t, root, dataDir); err == nil {
		t.Fatal("the broken state must fail the backup before the updater starts")
	}

	updater.NewEngine(updater.Config{Product: release.ProductCendoryx, Mode: "native", DataDir: dataDir, APKDir: apk}, license.KeyRing{}, nil)

	for _, p := range []string{apk, tenant, filepath.Join(tenant, "agent.apk"), filepath.Join(dataDir, "updater-history.json")} {
		if uid, _ := owner(t, p); uid != serviceUID {
			t.Errorf("%s still owned by %d", p, uid)
		}
	}
	for p, mode := range map[string]os.FileMode{apk: 0o750, tenant: 0o750, filepath.Join(tenant, "agent.apk"): 0o644} {
		if _, got := owner(t, p); got != mode {
			t.Errorf("%s mode = %o, want %o", p, got, mode)
		}
	}
	for _, p := range []string{outside, filepath.Join(outside, "secret"), filepath.Join(outside, "linked"), dumps,
		filepath.Join(dumps, "pre-update.dump"), filepath.Join(dataDir, "backups", "cendoryx-pre-upgrade.tar.gz")} {
		if uid, _ := owner(t, p); uid != 0 {
			t.Errorf("%s must stay root's, now %d", p, uid)
		}
	}
	if err := backupAsService(t, root, dataDir); err != nil {
		t.Fatalf("backup as the service account: %v", err)
	}

	// Only the named paths are skipped: any other unreadable file still fails the backup.
	mkdir(t, filepath.Join(dataDir, "pki"), 0o700)
	time.Sleep(1100 * time.Millisecond) // the file name has one-second resolution
	if err := backupAsService(t, root, dataDir); err == nil {
		t.Fatal("a permission error elsewhere must fail the backup")
	}
}

// A dashboard update leaves the backup working whether it succeeds or is rolled back.
func TestBackupWorksForTheServiceAccountAfterAnUpdate(t *testing.T) {
	for name, tc := range map[string]struct{ newBinary, want string }{
		"succeeded":   {"0.2.0", "succeeded"},
		"rolled back": {"0.9.9", "rolled_back"}, // comes up as the wrong version
	} {
		t.Run(name, func(t *testing.T) {
			restoreOS := updater.SetTargetOSForTest("linux")
			t.Cleanup(restoreOS)
			root, dataDir := serviceTree(t)
			binDir, migDir := filepath.Join(root, "bin"), filepath.Join(root, "mig")
			mkdir(t, binDir, 0o755)
			mkdir(t, migDir, 0o755)
			target := filepath.Join(binDir, "cendoryx-license-server")
			if err := os.WriteFile(target, []byte("0.1.0"), 0o755); err != nil {
				t.Fatal(err)
			}
			svc := &fakeVersionService{binPath: target, active: "0.1.0"}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				svc.mu.Lock()
				defer svc.mu.Unlock()
				if r.URL.Path == "/readyz" {
					_, _ = w.Write([]byte(`{"status":"ready"}`))
					return
				}
				_, _ = fmt.Fprintf(w, `{"version":%q}`, svc.active)
			}))
			defer srv.Close()
			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			kr, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))
			if err != nil {
				t.Fatal(err)
			}
			eng := updater.NewEngine(updater.Config{
				Product: release.ProductLicenseServer, Mode: "native", DataDir: dataDir, BinDir: binDir, MigrationsDir: migDir,
				ReadyURL: srv.URL + "/readyz", VersionURL: srv.URL + "/v1/version", HealthTimeout: 2 * time.Second,
			}, kr, svc)
			eng.SetSkipDBForTest(true)
			bundle := buildReleaseBundle(t, priv, release.ProductLicenseServer, "0.2.0",
				map[string][]byte{"cendoryx-license-server": []byte(tc.newBinary)}, nil)
			run, _ := eng.ApplyBundle(context.Background(), bytes.NewReader(bundle), int64(len(bundle)), "up.zip", "manual", "0.1.0", nil)
			if run.Status != tc.want {
				t.Fatalf("run = %+v, want %s", run, tc.want)
			}
			if _, err := os.Stat(filepath.Join(dataDir, "updater-backups")); err != nil {
				t.Fatalf("the run should have created updater-backups: %v", err)
			}
			if err := backupAsService(t, root, dataDir); err != nil {
				t.Fatalf("backup as the service account: %v", err)
			}
		})
	}
}

// The server reads updater-backups (a backup by 0.4.0 archives it) and cannot change it.
func TestBackupsReadableByTheServiceAccountGroup(t *testing.T) {
	_, dataDir := serviceTree(t)
	dumps := filepath.Join(dataDir, "updater-backups")
	mkdir(t, filepath.Join(dumps, "mig-old-1"), 0o700)
	mkdir(t, dumps, 0o700)
	write(t, filepath.Join(dumps, "pre-update.dump"), 0o600)
	write(t, filepath.Join(dumps, "mig-old-1", "0001_base.sql"), 0o600)

	updater.NewEngine(updater.Config{Product: release.ProductCendoryx, Mode: "native", DataDir: dataDir}, license.KeyRing{}, nil)

	for p, mode := range map[string]os.FileMode{
		dumps: 0o750, filepath.Join(dumps, "mig-old-1"): 0o750,
		filepath.Join(dumps, "pre-update.dump"): 0o640, filepath.Join(dumps, "mig-old-1", "0001_base.sql"): 0o640,
	} {
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		st := info.Sys().(*syscall.Stat_t)
		if st.Uid != 0 || st.Gid != serviceUID || info.Mode().Perm() != mode {
			t.Errorf("%s is %d:%d %o, want 0:%d %o", p, st.Uid, st.Gid, info.Mode().Perm(), serviceUID, mode)
		}
	}
}

// The service owns the data dir, so it may have made updater-backups itself and left it writable.
// Once the updater uses it the service must not be able to swap what root runs from it.
func TestClaimedBackupFolderIsClosedToTheService(t *testing.T) {
	for name, mode := range map[string]os.FileMode{"group writable": 0o770, "world writable": 0o777} {
		t.Run(name, func(t *testing.T) {
			linuxTarget(t)
			_, dataDir := serviceTree(t)
			r := newRig(t)
			r.cfg.DataDir = dataDir
			dumps := filepath.Join(dataDir, "updater-backups")
			mkdir(t, dumps, mode)
			if err := os.Chown(dumps, serviceUID, serviceUID); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dumps, "planted"), 0o666)

			if run := r.apply(r.engine(), "0.2.0"); run.Status != "succeeded" {
				t.Fatalf("run = %+v", run)
			}
			if uid, got := owner(t, dumps); uid != 0 || got&0o022 != 0 {
				t.Fatalf("updater-backups is %d %o, want root's and closed", uid, got)
			}
			if _, err := os.Stat(filepath.Join(dumps, "planted")); !os.IsNotExist(err) {
				t.Fatalf("what was there before must be moved aside: %v", err)
			}
		})
	}
}

// Root's own folder left writable: the dump in it may be the service's choice.
func TestDumpInAWritableFolderIsNotRestored(t *testing.T) {
	for name, mode := range map[string]os.FileMode{"group writable": 0o770, "world writable": 0o777} {
		t.Run(name, func(t *testing.T) {
			linuxTarget(t)
			r := newRig(t)
			dumps := filepath.Join(r.cfg.DataDir, "updater-backups")
			mkdir(t, dumps, mode)
			rec := updater.RunRecord{ID: "r1", FromVersion: "0.1.0", ToVersion: "0.2.0", Status: "running"}
			history, _ := json.Marshal([]updater.RunRecord{rec})
			r.write(filepath.Join(r.cfg.DataDir, "updater-history.json"), string(history))
			left, _ := json.Marshal(map[string]any{"step": "migrate", "run": rec, "dump": "pre-update-20250103T000000Z.dump"})
			r.write(r.stepLog(), string(left))
			r.write(filepath.Join(dumps, "pre-update-20250103T000000Z.dump"), `{"Data":"stale"}`)

			r.restart()
			if r.data != "old" || slices.Contains(r.events, "restore") {
				t.Fatalf("restored from a folder others can write: data %q events %v", r.data, r.events)
			}
		})
	}
}
