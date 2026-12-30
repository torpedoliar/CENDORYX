package updater_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/central"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

const (
	testToken = "test-updater-secret-token-123456"
	gib       = uint64(1 << 30)
	mb        = uint64(1_000_000)
)

type noStop struct{ t *testing.T }

func (s noStop) Stop(context.Context) error {
	s.t.Error("the server was stopped")
	return nil
}
func (s noStop) Start(context.Context) error {
	s.t.Error("the server was started")
	return nil
}

func diskConfig(t *testing.T) updater.Config {
	root := t.TempDir()
	cfg := updater.Config{
		Product: release.ProductCendoryx, AuthToken: testToken, Mode: "native", MinDiskBytes: gib,
		DataDir: filepath.Join(root, "data"), BinDir: filepath.Join(root, "bin"),
		DatabaseURL: "postgres://unused", ReadyURL: "http://127.0.0.1:1/readyz", VersionURL: "http://127.0.0.1:1/v1/version",
	}
	for _, d := range []string{cfg.DataDir, cfg.BinDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	return cfg
}

// volumes puts temp, data, program and the Windows Installer folder where the names say.
func volumes(cfg updater.Config, temp, data, program, installer string) func(string) (string, error) {
	return func(path string) (string, error) {
		switch path {
		case updater.ExistingFolderForTest(os.TempDir()):
			return temp, nil
		case cfg.DataDir:
			return data, nil
		case cfg.BinDir:
			return program, nil
		}
		return installer, nil
	}
}

func TestCheckDiskSumsFoldersPerVolume(t *testing.T) {
	const b, d = 300 * mb, 200 * mb
	cfg := diskConfig(t)
	check := func(goos string, held uint64, vol func(string) (string, error), free uint64) updater.DiskReport {
		t.Helper()
		defer updater.SetTargetOSForTest(goos)()
		defer updater.SetDiskForTest(d, vol, func(string) (uint64, error) { return free, nil })()
		rep, err := updater.NewStoppedEngineForTest(cfg, license.KeyRing{}, noStop{t}).CheckDisk(context.Background(), b, held)
		if err != nil {
			t.Fatal(err)
		}
		if rep.DBSizeBytes != d || rep.FreeBytes != free || rep.OK != (free >= rep.NeedBytes) {
			t.Fatalf("report %+v", rep)
		}
		return rep
	}
	one := volumes(cfg, "a", "a", "a", "a")
	apart := volumes(cfg, "a", "b", "c", "d")

	// Linux, one volume: 4B temp + (B+2D) data + B program + one reserve.
	if got := check("linux", 0, one, 10*gib).NeedBytes; got != 6*b+2*d+gib {
		t.Errorf("one volume need %d, want %d", got, 6*b+2*d+gib)
	}
	if check("linux", 0, one, 6*b+2*d+gib-1).OK {
		t.Error("one byte short must not be ready")
	}
	// Separate volumes are not summed, each has its own reserve: the data volume asks the most.
	if got := check("linux", 0, apart, 10*gib); got.NeedBytes != b+2*d+gib || got.Folder != "data" {
		t.Errorf("separate volumes need %d in %s, want %d", got.NeedBytes, got.Folder, b+2*d+gib)
	}
	// Temp and program together.
	if got := check("linux", 0, volumes(cfg, "a", "b", "a", ""), 10*gib); got.NeedBytes != 5*b+gib || got.Folder != "program" {
		t.Errorf("shared temp and program need %d in %s, want %d", got.NeedBytes, got.Folder, 5*b+gib)
	}
	// What the upload already holds is not asked for again.
	if got := check("linux", 2*b, one, 10*gib).NeedBytes; got != 4*b+2*d+gib {
		t.Errorf("need with upload held %d, want %d", got, 4*b+2*d+gib)
	}

	// Windows: the pre-upgrade zip takes the data dir without what setup.ps1 skips.
	const f = 1500 * mb
	for name, size := range map[string]uint64{"maps/a.bin": f, "backups/old.zip": mb, "updater-cache/x.msi": mb, "update-staging/staged-bundle": mb} {
		p := filepath.Join(cfg.DataDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		file, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Truncate(int64(size)); err != nil {
			t.Fatal(err)
		}
		_ = file.Close()
	}
	temp := b + d + f // more than 4B
	want := temp + (b + 2*d + f) + b + 2*b + gib
	if got := check("windows", 0, one, 20*gib).NeedBytes; got != want {
		t.Errorf("windows one volume need %d, want %d", got, want)
	}
	if got := check("windows", 0, apart, 20*gib).NeedBytes; got != b+2*d+f+gib { // the data volume is the largest
		t.Errorf("windows separate volumes need %d, want %d", got, b+2*d+f+gib)
	}
}

func TestVolumeIDIsSharedByFoldersOfOneVolume(t *testing.T) {
	root := t.TempDir()
	a, err := updater.VolumeIDForTest(root)
	if err != nil {
		t.Fatal(err)
	}
	b, err := updater.VolumeIDForTest(updater.ExistingFolderForTest(filepath.Join(root, "not", "there")))
	if err != nil || a != b {
		t.Fatalf("volume %q and %q: %v", a, b, err)
	}
}

func TestPreflightRouteOnlyReads(t *testing.T) {
	cfg := diskConfig(t)
	defer updater.SetDiskForTest(0, nil, nil)()
	eng := updater.NewEngine(cfg, license.KeyRing{}, noStop{t})
	srv := httptest.NewServer(updater.NewHTTPHandler(eng, testToken))
	defer srv.Close()
	c := updater.NewClient(srv.URL, testToken)

	rep, err := c.Preflight(context.Background(), 1000)
	if err != nil || rep.NeedBytes < gib || rep.FreeBytes == 0 {
		t.Fatalf("preflight %+v %v", rep, err)
	}
	for _, bad := range []int64{0, -1, 1<<30 + 1} {
		if _, err := c.Preflight(context.Background(), bad); err == nil {
			t.Errorf("bundle_bytes=%d accepted", bad)
		}
	}
	if eng.Busy() || len(eng.History()) != 0 {
		t.Fatalf("preflight started something: %+v", eng.History())
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "updater-backups")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preflight wrote to the data dir: %v", err)
	}
	if _, err := updater.NewClient(srv.URL, "wrong-token-wrong-token").Preflight(context.Background(), 1); err == nil {
		t.Error("wrong token accepted")
	}
}

func TestOlderUpdaterWithoutTheRoutes(t *testing.T) {
	srv := httptest.NewServer(http.NewServeMux()) // what 0.5.0 answers for an unknown path
	defer srv.Close()
	c := updater.NewClient(srv.URL, testToken)
	ctx := context.Background()
	_, e1 := c.Preflight(ctx, 1)
	_, e2 := c.OldBackups(ctx)
	_, e3 := c.DeleteOldBackups(ctx, []string{"x"})
	for _, err := range []error{e1, e2, e3} {
		if !errors.Is(err, updater.ErrUpdaterOutdated) {
			t.Errorf("err = %v, want updater_outdated", err)
		}
	}
}

func TestApplyRefusedWhenDiskIsShort(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.5.0"})
	}))
	defer server.Close()
	cfg := diskConfig(t)
	cfg.ReadyURL, cfg.VersionURL = server.URL+"/readyz", server.URL+"/v1/version"
	defer updater.SetDiskForTest(0, nil, func(string) (uint64, error) { return 100 * mb, nil })()
	eng := updater.NewEngine(cfg, license.KeyRing{}, noStop{t})
	srv := httptest.NewServer(updater.NewHTTPHandler(eng, testToken))
	defer srv.Close()

	for _, async := range []bool{false, true} {
		run, err := updater.NewClient(srv.URL, testToken).Apply(context.Background(), updater.ApplyParams{
			Bundle: bytes.NewReader(make([]byte, 1000)), CurrentVersion: "0.5.0", Async: async,
		})
		if err == nil || !strings.Contains(err.Error(), "insufficient disk space") {
			t.Fatalf("async=%v err = %v", async, err)
		}
		if run.ReasonCode != "disk_low" || run.Status != "failed" || !run.Recovered || !run.DataUnchanged ||
			run.Detail == nil || run.Detail.DiskFreeBytes != 100*mb || run.Detail.DiskNeedBytes <= gib || run.Detail.DiskFolder == "" {
			t.Fatalf("run %+v %+v", run, run.Detail)
		}
		kind := central.UpdateKind(central.UpdateRunOutcome{Status: run.Status, Trigger: run.Trigger, Reason: run.ErrorMessage,
			Step: run.Step, ReasonCode: run.ReasonCode, Recovered: run.Recovered, DataUnchanged: run.DataUnchanged})
		if kind != "not_started" {
			t.Fatalf("kind = %q", kind)
		}
	}
	if len(eng.History()) != 2 || eng.Busy() {
		t.Fatalf("history %+v", eng.History())
	}
}

func TestCheckDiskReadsDatabaseSizePG(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL not set")
	}
	cfg := diskConfig(t)
	cfg.DatabaseURL = url
	rep, err := updater.NewStoppedEngineForTest(cfg, license.KeyRing{}, noStop{t}).CheckDisk(context.Background(), 1000, 0)
	if err != nil || rep.DBSizeBytes < 1<<20 || rep.NeedBytes < gib+2*rep.DBSizeBytes {
		t.Fatalf("report %+v %v", rep, err)
	}
}
