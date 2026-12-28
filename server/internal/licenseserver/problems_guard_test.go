package licenseserver

import (
	"context"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// A backup or update problem ends at the first success after the failure; later successes
// must not move that moment (the resolved list keeps it for 7 days from then).
func TestRunProblemEndsAtFirstSuccess(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	run := func(status string, ago time.Duration) BackupRun {
		at := now.Add(-ago)
		return BackupRun{Status: status, FinishedAt: &at}
	}
	got := func(runs ...BackupRun) []problem {
		return runProblem(problemBackupFailed, now, len(runs), func(i int) (string, *time.Time) { return runs[i].Status, runs[i].FinishedAt })
	}
	if p := got(run("succeeded", day), run("succeeded", 2*day), run("failed", 3*day)); len(p) != 1 || p[0].ResolvedAt == nil || !p[0].ResolvedAt.Equal(now.Add(-2*day)) {
		t.Fatalf("resolved at the first success: %+v", p)
	}
	if p := got(run("succeeded", day), run("succeeded", 9*day), run("failed", 10*day)); p != nil {
		t.Fatalf("fixed 9 days ago, a later success must not bring it back: %+v", p)
	}
}

// Both stores must date a failed task the same way when it has no finish time.
func TestAttentionTaskFallbackTimeParity(t *testing.T) {
	proposed := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	now := proposed.Add(3 * time.Hour)
	updated := proposed.Add(time.Hour)
	check := func(t *testing.T, st Store) {
		tasks, err := st.ListAttentionTasks(context.Background(), now)
		if err != nil || len(tasks) != 1 || !tasks[0].EndedAt.Equal(proposed) {
			t.Fatalf("ended_at = %+v (err %v), want %v", tasks, err, proposed)
		}
	}
	t.Run("mem", func(t *testing.T) {
		st := NewMemStore()
		st.remoteTasks["t"] = RemoteTask{ID: "t", InstallationID: "i", ActionType: TaskActionRefreshStatus, Status: TaskStatusFailed,
			ProposedAt: proposed, ExpiresAt: now.Add(time.Hour)}
		check(t, st)
	})
	t.Run("pg", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		var customer string
		if err := pool.QueryRow(ctx, `INSERT INTO license_customer (id, name) VALUES ($1::uuid, 'x') RETURNING id::text`, newUUIDString()).Scan(&customer); err != nil {
			t.Fatal(err)
		}
		inst := newUUIDString()
		if _, err := pool.Exec(ctx, `INSERT INTO license_installation (id, customer_id, public_key, key_fingerprint) VALUES ($1::uuid, $2::uuid, 'k', repeat('a', 64))`, inst, customer); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO license_remote_task (id, installation_id, customer_id, action_type, params_json, requires_approval, status,
			proposed_by_label, proposed_at, expires_at, updated_at) VALUES ($1::uuid, $2::uuid, $3::uuid, 'refresh_status', '{}', false, 'failed', 'x', $4, $5, $6)`,
			newUUIDString(), inst, customer, proposed, now.Add(time.Hour), updated); err != nil {
			t.Fatal(err)
		}
		check(t, NewPGStore(pool))
	})
}
