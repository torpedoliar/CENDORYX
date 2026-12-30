package central

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// The advice on a finished upgrade task means what the update history means: one table pins this
// and web/src/lib/updateAdvice.ts.
func TestReconciledUpgradeAdvice(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "dev", "update-advice-cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name   string `json:"name"`
		Advice string `json:"advice"`
		Kind   string `json:"kind"`
		store.UpdateRun
		// What 0.6.0 updaters record besides.
		Step          string `json:"step"`
		ReasonCode    string `json:"reason_code"`
		Recovered     bool   `json:"recovered"`
		DataUnchanged bool   `json:"data_unchanged"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("read the case table: %d cases, %v", len(cases), err)
	}
	want := map[string]struct{ status, says string }{
		"manual_recovery_required": {StatusManualRecovery, "check the data"},
		"manual_check_required":    {StatusManualCheck, "check the update history"},
		"restored":                 {StatusFailed, "no action needed"},
		"rollback_cancelled":       {StatusFailed, "the rollback did not happen"},
		"":                         {StatusFailed, ""},
	}
	const id = "77777777-7777-4777-8777-777777777777"
	const runID = "00000000-0000-4000-8000-000000000077"
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			w, ok := want[tc.Advice]
			if !ok {
				t.Fatalf("unknown advice %q", tc.Advice)
			}
			if tc.Status == "succeeded" {
				w.status = StatusSucceeded
			}
			out := UpdateRunOutcome{
				Status: tc.Status, Trigger: tc.Trigger, DatabaseMigrated: tc.MigrationsApplied, DatabaseRestored: tc.DBRestored,
				Reason: tc.RollbackReason + " " + tc.ErrorMessage, Step: tc.Step, ReasonCode: tc.ReasonCode,
				Recovered: tc.Recovered, DataUnchanged: tc.DataUnchanged,
			}
			if got := UpdateKind(out); got != tc.Kind {
				t.Fatalf("kind %q, want %q", got, tc.Kind)
			}
			if tc.Step != "" || tc.ReasonCode != "" || tc.Recovered || tc.DataUnchanged {
				// The update_run row does not carry these fields yet, so there is nothing to reconcile.
				advice := updateAdvice(out)
				want := map[string]string{
					"manual_recovery_required": StatusManualRecovery, "manual_check_required": StatusManualCheck,
					"restored": adviceRestored, "rollback_cancelled": adviceRollbackCancelled, "": "",
				}[tc.Advice]
				if tc.Status != "succeeded" && advice != want {
					t.Fatalf("advice %q, want %q", advice, want)
				}
				return
			}
			ctx := context.Background()
			now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
			st := NewMemStore()
			executingUpgrade(t, st, id, runID, now)
			run := tc.UpdateRun
			run.ID = runID
			r, _ := reconcileRunner(st, &stubUpdateRuns{runs: []store.UpdateRun{run}}, now)
			if err := r.ReconcileStartup(ctx); err != nil {
				t.Fatal(err)
			}
			got, _ := st.GetTask(ctx, id)
			if got.Status != w.status || !strings.Contains(got.ErrorMessage, w.says) || w.says == "" && got.ErrorMessage != "" {
				t.Fatalf("status %s, message %q; want %s saying %q", got.Status, got.ErrorMessage, w.status, w.says)
			}
		})
	}
}
