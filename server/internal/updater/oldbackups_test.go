package updater_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/backup"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

func dumpAt(day int) string { return "pre-update-202611" + twoDigits(day) + "T000000Z.dump" }

func twoDigits(n int) string { return string([]byte{byte('0' + n/10), byte('0' + n%10)}) }

// dumpFolder makes one dump per day with its run; days without a status have no run. The history
// is stored newest first.
func dumpFolder(t *testing.T, cfg updater.Config, runs []updater.RunRecord) string {
	t.Helper()
	dir := filepath.Join(cfg.DataDir, "updater-backups")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	var history []updater.RunRecord
	for i, run := range runs {
		day := i + 1
		at := time.Date(2026, 11, day, 0, 0, 0, 0, time.UTC)
		p := filepath.Join(dir, dumpAt(day))
		if err := os.WriteFile(p, []byte("PGDMP"), 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		run.ID, run.StartedAt = "run-"+twoDigits(day), at
		history = append([]updater.RunRecord{run}, history...)
	}
	raw, _ := json.Marshal(history)
	if err := os.WriteFile(filepath.Join(cfg.DataDir, "updater-history.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func names(list []backup.Archive) []string {
	out := []string{}
	for _, a := range list {
		out = append(out, a.Name)
	}
	slices.Sort(out)
	return out
}

func leftIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

var mixedRuns = []updater.RunRecord{
	{Status: "rolled_back", Step: "migrate", Recovered: true}, // 1: superseded by 3
	{Status: "running", Step: "install"},                      // 2: still going, whatever came after
	{Status: "succeeded"},                                     // 3: old success
	{Status: "rolled_back", Step: "migrate", Recovered: true}, // 4: changed something, not superseded
	{Status: "failed", Step: "backup", Recovered: true},       // 5: nothing was replaced
	{Status: "succeeded", Trigger: "rollback"},                // 6: a rollback supersedes nothing
	{Status: "failed", Step: "install"},                       // 7: newest three
	{Status: "failed", Step: "install"},                       // 8
	{Status: "failed", Step: "install"},                       // 9
}

func TestOldDumpsKeepWhatMayStillBeRestored(t *testing.T) {
	cfg := diskConfig(t)
	dir := dumpFolder(t, cfg, mixedRuns)
	// Neither a dump of another name nor the step log is ever offered.
	_ = os.WriteFile(filepath.Join(dir, "manual-copy.dump"), []byte("x"), 0o640)
	// Nor what the updater moved aside because someone else could have written it.
	aside := filepath.Join(dir, "untrusted-1")
	_ = os.MkdirAll(aside, 0o750)
	_ = os.WriteFile(filepath.Join(aside, "pre-update-20250101T000000Z.dump"), []byte("x"), 0o640)
	eng := updater.NewStoppedEngineForTest(cfg, license.KeyRing{}, noStop{t})

	deletable, kept, err := eng.OldDumps()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{dumpAt(1), dumpAt(3), dumpAt(5), dumpAt(6)}; !slices.Equal(names(deletable), want) {
		t.Fatalf("deletable %v, want %v", names(deletable), want)
	}
	if want := []string{dumpAt(2), dumpAt(4), dumpAt(7), dumpAt(8), dumpAt(9)}; !slices.Equal(names(kept), want) {
		t.Fatalf("kept %v, want %v", names(kept), want)
	}
}

func TestDeleteOldBackupsRefusesAnythingElse(t *testing.T) {
	cfg := diskConfig(t)
	dir := dumpFolder(t, cfg, mixedRuns)
	outside := filepath.Join(cfg.DataDir, "pre-update-20251101T000000Z.dump")
	_ = os.WriteFile(outside, []byte("keep"), 0o640)
	link := "pre-update-20251001T000000Z.dump"
	if err := os.Symlink(outside, filepath.Join(dir, link)); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	eng := updater.NewStoppedEngineForTest(cfg, license.KeyRing{}, noStop{t})
	srv := httptest.NewServer(updater.NewHTTPHandler(eng, testToken))
	defer srv.Close()
	c := updater.NewClient(srv.URL, testToken)
	ctx := context.Background()
	// The handler cleaned up once on start; put one removable dump back.
	old := filepath.Join(dir, "pre-update-20261001T000000Z.dump")
	if err := os.WriteFile(old, []byte("PGDMP"), 0o640); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	_ = os.Chtimes(old, at, at)
	before := leftIn(t, dir)

	list, err := c.OldBackups(ctx)
	if err != nil || !slices.Equal(names(list.Deletable), []string{filepath.Base(old)}) || list.FreeAfterBytes == 0 {
		t.Fatalf("list %+v %v", list, err)
	}
	for _, bad := range []string{dumpAt(4), dumpAt(9), link, "journal.json", "../updater-history.json",
		"../pre-update-20251101T000000Z.dump", outside, "./" + filepath.Base(old), "nothing"} {
		// A good name beside a bad one removes nothing either.
		if _, err := c.DeleteOldBackups(ctx, []string{filepath.Base(old), bad}); !errors.Is(err, backup.ErrNotDeletable) {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
	if !slices.Equal(leftIn(t, dir), before) {
		t.Fatalf("files changed: %v", leftIn(t, dir))
	}
	res, err := c.DeleteOldBackups(ctx, []string{filepath.Base(old)})
	if err != nil || len(res) != 1 || !res[0].Deleted {
		t.Fatalf("delete %+v %v", res, err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("not removed: %v", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside file: %v", err)
	}
}

func TestStartingTheHandlerCleansUp(t *testing.T) {
	cfg := diskConfig(t)
	dir := dumpFolder(t, cfg, []updater.RunRecord{{Status: "succeeded"}, {Status: "succeeded"}, {Status: "succeeded"}, {Status: "succeeded"}, {Status: "succeeded"}})
	updater.NewHTTPHandler(updater.NewStoppedEngineForTest(cfg, license.KeyRing{}, noStop{t}), testToken)
	if want := []string{dumpAt(3), dumpAt(4), dumpAt(5)}; !slices.Equal(leftIn(t, dir), want) {
		t.Fatalf("left %v, want %v", leftIn(t, dir), want)
	}
}
