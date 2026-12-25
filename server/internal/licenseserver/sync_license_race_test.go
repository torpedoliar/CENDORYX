package licenseserver

import (
	"context"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// raceAgainstInstallationWriter holds the installation row the way check-in and license changes
// do, runs write inside that transaction, starts second concurrently, and commits only once
// second is waiting on a lock (or has finished without waiting).
func raceAgainstInstallationWriter(t *testing.T, ctx context.Context, pool *pgxpool.Pool, instID string, write func(pgx.Tx) error, second func() error) {
	t.Helper()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM license_installation WHERE id = $1::uuid FOR UPDATE`, instID); err != nil {
		t.Fatal(err)
	}
	if err := write(tx); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- second() }()
	finished := false
	for waiting := 0; waiting == 0 && !finished; {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		select {
		case err = <-done:
			finished = true
		case <-time.After(20 * time.Millisecond):
		}
	}
	if cerr := tx.Commit(ctx); cerr != nil {
		t.Fatal(cerr)
	}
	if !finished {
		err = <-done
	}
	if err != nil {
		t.Fatalf("concurrent call: %v", err)
	}
}

func syncRaceFixture(t *testing.T, ctx context.Context, st *PGStore, now time.Time, label string) (string, RemoteTask, TaskLicenseIssuer) {
	t.Helper()
	authMgr, err := LoadOrInitAuthority(ctx, st, testBox(t), now)
	if err != nil {
		t.Fatal(err)
	}
	instID := seedInstallation(t, st, now, label)
	inst, err := st.GetInstallation(ctx, instID, now)
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateRemoteTask(ctx, RemoteTask{
		InstallationID: instID, CustomerID: inst.CustomerID, ActionType: TaskActionSyncLicense,
		Params:           []byte(`{"seats":10,"edition":"enterprise","term":"annual","months":12}`),
		RequiresApproval: true, ProposedByLabel: "ops", ExpiresAt: now.Add(time.Hour),
	}, map[string]any{}, now)
	if err != nil {
		t.Fatal(err)
	}
	issue := Options{Authority: authMgr}.taskLicenseIssuer()
	if _, err := st.PollRemoteTasks(ctx, instID, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ReportRemoteTask(ctx, taskReport(instID, task.ID, TaskStatusPendingCustomerApprove), now, issue); err != nil {
		t.Fatal(err)
	}
	return instID, task, issue
}

func countRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query, instID string) (n int) {
	t.Helper()
	if err := pool.QueryRow(ctx, query, instID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

const countIssued = `SELECT count(*) FROM license_issued WHERE installation_id = $1::uuid`

// A check-in that records the license as installed while the task is being cancelled must keep
// that license.
func TestDiscardTaskLicenseWaitsForCheckInPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Now().UTC().Truncate(time.Second)
	instID, task, issue := syncRaceFixture(t, ctx, st, now, "RACEDISCARD")
	if _, _, err := st.ReportRemoteTask(ctx, taskReport(instID, task.ID, TaskStatusApproved), now, issue); err != nil {
		t.Fatal(err)
	}
	raceAgainstInstallationWriter(t, ctx, pool, instID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE license_installation SET installed_issued_at =
			(SELECT issued_at FROM license_issued WHERE installation_id = $1::uuid) WHERE id = $1::uuid`, instID)
		return err
	}, func() error {
		_, err := st.CancelRemoteTask(ctx, instID, task.ID, "", "ops", now)
		return err
	})
	if n := countRows(t, ctx, pool, countIssued, instID); n != 1 {
		t.Fatalf("installed license deleted by the concurrent cancel: %d rows", n)
	}
}

// A first package set committed while a sync approval is being recorded must stop the v2 license.
func TestSyncApprovalWaitsForFirstPackageSetPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Now().UTC().Truncate(time.Second)
	instID, task, issue := syncRaceFixture(t, ctx, st, now, "RACEPACKAGE")
	raceAgainstInstallationWriter(t, ctx, pool, instID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO license_license_set (id, installation_id, sequence, key_id, format_version, issued_at, signed_file, sha256, reason, created_at)
			VALUES ($1::uuid, $2::uuid, 1, 'k1', 3, $3, '{}'::jsonb, 'race', 'issue', $3)`, newUUIDString(), instID, now)
		return err
	}, func() error {
		_, _, err := st.ReportRemoteTask(ctx, taskReport(instID, task.ID, TaskStatusApproved), now, issue)
		return err
	})
	if n := countRows(t, ctx, pool, countIssued, instID); n != 0 {
		t.Fatalf("v2 license slipped in beside the first package set: %d rows", n)
	}
}
