package updater_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/updater"
)

func hour(h int) time.Time { return time.Date(2026, 12, 30, h, 0, 0, 0, time.UTC) }

func (r *rig) seedHistory(runs ...updater.RunRecord) {
	raw, _ := json.Marshal(runs)
	r.write(filepath.Join(r.cfg.DataDir, "updater-history.json"), string(raw))
}

func waitIdle(t *testing.T, eng *updater.Engine) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); eng.Busy(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("updater stayed busy")
		}
	}
}

// closed: ended without restoring anything, marked as replaced by a later attempt.
func closed(t *testing.T, run updater.RunRecord, finished time.Time) {
	t.Helper()
	raw, _ := json.Marshal(run.Detail)
	if run.Status != "failed" || run.FinishedAt == nil || !run.FinishedAt.Equal(finished) || !strings.Contains(string(raw), `"superseded":true`) {
		t.Fatalf("run %s = %+v detail %s", run.ID, run, raw)
	}
}

// An updater 0.5.0 that was cut off left "running" behind, and a later update already worked.
func TestStartClosesEveryRunningRecordNothingWorksOn(t *testing.T) {
	linuxTarget(t)
	r := newRig(t)
	r.seedHistory(
		updater.RunRecord{ID: "new", Status: "succeeded", StartedAt: hour(3)},
		updater.RunRecord{ID: "cut", Status: "running", StartedAt: hour(2), FromVersion: "0.1.0", ToVersion: "0.2.0"},
		updater.RunRecord{ID: "cut-earlier", Status: "running", StartedAt: hour(1)},
	)
	eng := r.engine()
	h := eng.History()
	closed(t, h[1], hour(3))
	closed(t, h[2], hour(2))
	if h[0].Status != "succeeded" || eng.Busy() || len(r.events) != 0 {
		t.Fatalf("newest %+v busy %v events %v", h[0], eng.Busy(), r.events)
	}
	if again := r.engine().History(); again[1].Status != "failed" {
		t.Fatalf("not saved: %+v", again)
	}
}

func TestStartRecoversTheNewestRunAndClosesTheOthers(t *testing.T) {
	linuxTarget(t)
	r := newRig(t)
	r.cfg.DatabaseURL = ""
	r.seedHistory(
		updater.RunRecord{ID: "r2", Status: "running", StartedAt: hour(2), FromVersion: "0.1.0", ToVersion: "0.2.0"},
		updater.RunRecord{ID: "r1", Status: "running", StartedAt: hour(1)},
	)
	eng := updater.NewEngine(r.cfg, r.keys, r)
	waitIdle(t, eng)
	h := eng.History()
	if h[0].Status != "rolled_back" || !h[0].Recovered {
		t.Fatalf("newest = %+v", h[0])
	}
	closed(t, h[1], hour(2))
}

// The dump of a run a later update has passed holds old data: it must never come back.
func TestStepLogOfASupersededRunRestoresNothing(t *testing.T) {
	linuxTarget(t)
	r := newRig(t)
	rec := updater.RunRecord{ID: "cut", Status: "running", StartedAt: hour(1), FromVersion: "0.1.0", ToVersion: "0.2.0"}
	r.seedHistory(updater.RunRecord{ID: "new", Status: "succeeded", StartedAt: hour(2)}, rec)
	left, _ := json.Marshal(map[string]any{"step": "migrate", "run": rec, "bins": []string{exeName("cendoryx")}, "dump": "pre-update-20261230T010000Z.dump"})
	r.write(r.stepLog(), string(left))
	r.write(filepath.Join(r.cfg.BinDir, exeName("cendoryx")+".old"), "0.0.9")
	if err := os.MkdirAll(filepath.Join(r.cfg.DataDir, "updater-backups"), 0o750); err != nil {
		t.Fatal(err)
	}
	r.write(filepath.Join(r.cfg.DataDir, "updater-backups", "pre-update-20261230T010000Z.dump"), `{"Data":"ancient"}`)

	eng := updater.NewStoppedEngineForTest(r.cfg, r.keys, r)
	eng.SetDBForTest(r.db())
	eng.RecoverForTest()
	closed(t, eng.History()[1], hour(2))
	if r.data != "old" || r.bins()[0] != "0.1.0" || len(r.events) != 0 {
		t.Fatalf("data %q binaries %v events %v", r.data, r.bins(), r.events)
	}
	r.noStepLog()
}

// msiexec may still hold its run, which is not the newest when something was refused after it.
func TestStartLeavesThePendingMSIRunToItsJudge(t *testing.T) {
	t.Cleanup(updater.SetTargetOSForTest("windows"))
	r := newRig(t)
	r.seedHistory(
		updater.RunRecord{ID: "refused", Status: "failed", StartedAt: hour(3)},
		updater.RunRecord{ID: "msi", Status: "running", StartedAt: hour(2), FromVersion: "0.0.9", ToVersion: "0.1.0"},
		updater.RunRecord{ID: "cut", Status: "running", StartedAt: hour(1)},
	)
	r.write(filepath.Join(r.cfg.DataDir, "updater-pending.json"), `{"run_id":"msi","from_version":"0.0.9","to_version":"0.1.0"}`)
	eng := r.engine()
	for end := time.Now().Add(20 * time.Second); eng.History()[1].Status == "running"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("pending run not judged")
		}
	}
	h := eng.History()
	if h[1].Status != "succeeded" || h[1].Detail != nil {
		t.Fatalf("pending run = %+v", h[1])
	}
	closed(t, h[2], hour(2))
}

// A full disk is reported with the volume that is full, not the data volume.
func TestFullDiskNamesTheFolder(t *testing.T) {
	linuxTarget(t)
	for name, tc := range map[string]struct {
		folder string
		free   uint64
		break_ func(r *rig)
	}{
		"program": {folder: "program", free: 3 * mb, break_: func(r *rig) {
			r.t.Cleanup(updater.SetCopyBinaryHookForTest(func(string) error { return syscall.ENOSPC }))
		}},
		"data": {folder: "data", free: 2 * mb, break_: func(r *rig) {
			r.dumpErr = errors.New("pg_dump: could not write to output file: No space left on device")
		}},
		"database": {folder: "database", break_: func(r *rig) {
			r.migrateErr = errors.New("0002_new.sql: ERROR:  53100: could not extend file: No space left on device")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			defer updater.SetDiskForTest(0, nil, func(path string) (uint64, error) {
				switch path {
				case r.cfg.DataDir:
					return 2 * mb, nil
				case r.cfg.BinDir:
					return 3 * mb, nil
				}
				return 900 * gib, nil
			})()
			tc.break_(r)
			run := r.apply(r.engine(), "0.2.0")
			var d struct {
				Folder string `json:"disk_folder"`
				Free   uint64 `json:"disk_free_bytes"`
			}
			raw, _ := json.Marshal(run.Detail)
			_ = json.Unmarshal(raw, &d)
			if run.ReasonCode != "disk_low" || d.Folder != tc.folder || d.Free != tc.free {
				t.Fatalf("run %+v detail %s", run, raw)
			}
		})
	}
}

// The temp folder alone needs what one update really writes there, not a gigabyte on top.
func TestTempFolderNeed(t *testing.T) {
	cfg := diskConfig(t)
	const b = 214 * mb
	defer updater.SetTargetOSForTest("linux")()
	var tempFree uint64
	defer updater.SetDiskForTest(20*mb, volumes(cfg, "tmp", "data", "data", ""), func(path string) (uint64, error) {
		if path == updater.ExistingFolderForTest(os.TempDir()) {
			return tempFree, nil
		}
		return 50 * gib, nil
	})()
	eng := updater.NewStoppedEngineForTest(cfg, nil, noStop{t})
	check := func(free uint64) updater.DiskReport {
		tempFree = free
		rep, err := eng.CheckDisk(context.Background(), b, 0)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	if rep := check(1500 * mb); !rep.OK {
		t.Fatalf("1.5 GB of temp space refused: %+v", rep)
	}
	// The server's download, the upload twice and the unpacked bundle: never less than that.
	rep := check(4*b - 1)
	raw, _ := json.Marshal(rep)
	if rep.OK || !strings.Contains(string(raw), `"folder":"temp"`) {
		t.Fatalf("report %s", raw)
	}
}
