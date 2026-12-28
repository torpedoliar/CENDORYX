package central

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// The advice on a finished upgrade task follows web/src/lib/updateAdvice.ts.
func TestReconciledUpgradeAdvice(t *testing.T) {
	const id = "77777777-7777-4777-8777-777777777777"
	const runID = "00000000-0000-4000-8000-000000000077"
	for name, tc := range map[string]struct {
		run    store.UpdateRun
		status string
		says   string
		never  string
	}{
		"database restored": {
			run:    store.UpdateRun{Status: "rolled_back", MigrationsApplied: true, DBRestored: true, ErrorMessage: "health check failed"},
			status: StatusFailed, says: "no action needed", never: "restore from",
		},
		"database not restored": {
			run:    store.UpdateRun{Status: "rolled_back", MigrationsApplied: true, ErrorMessage: "health check failed (also DB restore failed: x)"},
			status: StatusManualRecovery, says: "check the data",
		},
		"Windows installer records no evidence": {
			run:    store.UpdateRun{Status: "rolled_back", RollbackReason: "msi installation failed with status 1603; rolled back to 0.4.0: context canceled"},
			status: StatusManualCheck, says: "check the update history", never: "no action needed",
		},
		"Windows installer, version unknown": {
			run:    store.UpdateRun{Status: "failed", ErrorMessage: "update verification failed: context canceled"},
			status: StatusManualCheck, says: "check the update history",
		},
		"backup failed, nothing replaced": {
			run:    store.UpdateRun{Status: "rolled_back", ErrorMessage: "pre-update backup failed, nothing was replaced (see logs\\setup.log): msi installation failed with status 1603"},
			status: StatusFailed, never: "action",
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
			st := NewMemStore()
			executingUpgrade(t, st, id, runID, now)
			tc.run.ID = runID
			r, _ := reconcileRunner(st, &stubUpdateRuns{runs: []store.UpdateRun{tc.run}}, now)
			if err := r.ReconcileStartup(ctx); err != nil {
				t.Fatal(err)
			}
			got, _ := st.GetTask(ctx, id)
			if got.Status != tc.status || !strings.Contains(got.ErrorMessage, tc.says) || tc.never != "" && strings.Contains(got.ErrorMessage, tc.never) {
				t.Fatalf("status %s, message %q; want %s saying %q, never %q", got.Status, got.ErrorMessage, tc.status, tc.says, tc.never)
			}
		})
	}
}
