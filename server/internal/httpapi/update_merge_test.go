package httpapi

import (
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

// The history must keep the updater's database evidence: the advice depends on it.
func TestMergeUpdateRunsKeepsDatabaseEvidence(t *testing.T) {
	disk := []updater.RunRecord{
		{ID: "a", Status: "rolled_back", ErrorMessage: "health check failed", MigrationsApplied: true, DBRestored: true},
		{ID: "b", Status: "rolled_back", ErrorMessage: "health check failed", MigrationsApplied: true, DBRestored: true},
	}
	// "a" exists only on disk; "b" has a finished row that never got the evidence.
	runs := mergeMDMUpdateRuns([]store.UpdateRun{{ID: "row-b", UpdaterRunID: "b", Status: "rolled_back"}}, disk)
	if len(runs) != 2 {
		t.Fatalf("runs = %+v", runs)
	}
	for _, r := range runs {
		if !r.MigrationsApplied || !r.DBRestored {
			t.Fatalf("run %s lost the evidence: %+v", r.ID, r)
		}
	}
}
