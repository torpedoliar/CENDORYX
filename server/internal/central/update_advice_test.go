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
		store.UpdateRun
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
