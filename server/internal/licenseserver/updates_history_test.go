package licenseserver

import (
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/updater"
)

func TestMergeUpdateRunsShowsEachRunOnce(t *testing.T) {
	start := time.Date(2026, 12, 25, 13, 48, 0, 0, time.UTC)
	wib := time.FixedZone("WIB", 7*3600)
	// The updater starts its clock after the bundle upload, seconds after the database row.
	db := func(runID, status, msg string) UpdateRun {
		return UpdateRun{ID: "row", UpdaterRunID: runID, Product: "cendoryx-license-server", ToVersion: "0.4.0", Trigger: "upload",
			Status: status, ErrorMessage: msg, TriggeredBy: "admin", StartedAt: start.In(wib)}
	}
	disk := func(status, msg string) updater.RunRecord {
		return updater.RunRecord{ID: "run", Product: "cendoryx-license-server", ToVersion: "0.4.0", Trigger: "upload",
			Status: status, ErrorMessage: msg, StartedAt: start.Add(3 * time.Second)}
	}

	for name, tc := range map[string]struct {
		db          UpdateRun
		disk        updater.RunRecord
		status, msg string
	}{
		"succeeded": {db("run", "succeeded", ""), disk("succeeded", ""), "succeeded", ""},
		"cause learned after the row was finished": {db("run", "rolled_back", "status 1603"), disk("rolled_back", "status 1603 [installer: x]"), "rolled_back", "status 1603 [installer: x]"},
		"row not yet told the updater's ID":        {db("", "running", ""), disk("succeeded", ""), "succeeded", ""},
	} {
		got := mergeUpdateRuns([]UpdateRun{tc.db}, []updater.RunRecord{tc.disk})
		if len(got) != 1 || got[0].Status != tc.status || got[0].ErrorMessage != tc.msg || got[0].ID != "row" || got[0].TriggeredBy != "admin" {
			t.Errorf("%s: %+v, want one %s row with %q", name, got, tc.status, tc.msg)
		}
	}

	// A request the updater never accepted must not swallow the run that followed it.
	got := mergeUpdateRuns([]UpdateRun{db("", "failed", "rejected")}, []updater.RunRecord{disk("succeeded", "")})
	if len(got) != 2 {
		t.Errorf("refused request and later run = %+v, want two", got)
	}
}
