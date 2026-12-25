package httpapi

import (
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

func TestMergeMDMUpdateRunsShowsEachRunOnce(t *testing.T) {
	start := time.Date(2026, 12, 25, 13, 48, 0, 0, time.UTC)
	wib := time.FixedZone("WIB", 7*3600)
	// The updater starts its clock after the bundle upload, seconds after the database row.
	db := func(id, runID, status, msg string) store.UpdateRun {
		return store.UpdateRun{ID: id, UpdaterRunID: runID, Product: "cendoryx", ToVersion: "0.4.0", Trigger: "upload",
			Status: status, ErrorMessage: msg, RollbackReason: msg, TriggeredBy: "admin", StartedAt: start.In(wib)}
	}
	disk := func(id, status, msg string) updater.RunRecord {
		return updater.RunRecord{ID: id, Product: "cendoryx", ToVersion: "0.4.0", Trigger: "upload",
			Status: status, ErrorMessage: msg, StartedAt: start.Add(3 * time.Second)}
	}

	for name, tc := range map[string]struct {
		db     []store.UpdateRun
		disk   []updater.RunRecord
		status string
		msg    string
	}{
		"succeeded": {
			db:     []store.UpdateRun{db("row", "run", "succeeded", "")},
			disk:   []updater.RunRecord{disk("run", "succeeded", "")},
			status: "succeeded",
		},
		"cause learned after the row was finished": {
			db:     []store.UpdateRun{db("row", "run", "rolled_back", "status 1603")},
			disk:   []updater.RunRecord{disk("run", "rolled_back", "status 1603 [installer: x]")},
			status: "rolled_back", msg: "status 1603 [installer: x]",
		},
		"row not yet told the updater's ID": {
			db:     []store.UpdateRun{db("row", "", "running", "")},
			disk:   []updater.RunRecord{disk("run", "succeeded", "")},
			status: "succeeded",
		},
	} {
		got := mergeMDMUpdateRuns(tc.db, tc.disk)
		if len(got) != 1 || got[0].Status != tc.status || got[0].ErrorMessage != tc.msg {
			t.Errorf("%s: %+v, want one %s run with %q", name, got, tc.status, tc.msg)
		}
	}

	// A request the updater never accepted must not swallow the run that followed it.
	got := mergeMDMUpdateRuns(
		[]store.UpdateRun{db("refused", "", "failed", "rejected")},
		[]updater.RunRecord{disk("run", "succeeded", "")})
	if len(got) != 2 {
		t.Errorf("refused request and later run = %+v, want two", got)
	}
}
