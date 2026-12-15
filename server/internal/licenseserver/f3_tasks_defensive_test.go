package licenseserver

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// Defensive invariants after the Task 8 Security review:
//  - the license reference lives in the server-side task field, not in report metadata;
//  - the license lookup is scoped to the task's own installation;
//  - expiry is judged before the same-status idempotent shortcut for non-terminal tasks;
//  - MemStore audits with the stored previous status.

func taskLicenseRef(t RemoteTask) string { return t.LicenseID }

// TestPGTaskLicenseReferenceIsServerSideAndOwnerScoped proves the license id is persisted in
// license_remote_task.license_id, never derived from the MDM's report_meta, and that a lookup
// for one installation cannot return another installation's license.
func TestPGTaskLicenseReferenceIsServerSideAndOwnerScoped(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	box := testBox(t)
	now := time.Now().UTC().Truncate(time.Second)
	authMgr, err := LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	cust, instA, fpA, _ := newPGSyntheticInstallation(t, st, now)
	_, instB, _, _ := newPGSyntheticInstallation(t, st, now)

	task, err := st.CreateRemoteTask(ctx, RemoteTask{
		InstallationID: instA, CustomerID: cust.ID, ActionType: TaskActionSyncLicense,
		Params:           []byte(`{"seats":7,"edition":"professional","term":"monthly","months":1}`),
		RequiresApproval: true, ProposedByLabel: "ops", ExpiresAt: now.Add(time.Hour),
	}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PollRemoteTasks(ctx, instA, now); err != nil {
		t.Fatal(err)
	}
	issue := func(task RemoteTask, inst Installation) (IssuedLicense, error) {
		lf, raw, keyID, err := authMgr.SignLicenseV2(inst.ID, inst.KeyFingerprint, 7, "professional", "monthly", 1, 0, now)
		if err != nil {
			return IssuedLicense{}, err
		}
		return IssuedLicense{InstallationID: inst.ID, KeyID: keyID, FormatVersion: 2, Seats: lf.License.Seats,
			Edition: lf.License.Edition, Term: lf.License.Term, IssuedAt: lf.License.IssuedAt,
			ExpiresAt: lf.License.ExpiresAt, SignedFile: raw}, nil
	}
	// Walk the approval path: pending, then approved. The approved report carries a bogus
	// license id in meta, which must not influence which license is returned.
	pending := TaskReportRequest{TaskReportPayload: TaskReportPayload{
		InstanceID: instA, TaskID: task.ID, Status: TaskStatusPendingCustomerApprove,
	}}
	if _, _, err := st.ReportRemoteTask(ctx, pending, now, issue); err != nil {
		t.Fatalf("pending: %v", err)
	}
	approved := TaskReportRequest{TaskReportPayload: TaskReportPayload{
		InstanceID: instA, TaskID: task.ID, Status: TaskStatusApproved,
		Meta: []byte(`{"license_id":"00000000-0000-4000-8000-000000000000"}`),
	}}
	updated, lic, err := st.ReportRemoteTask(ctx, approved, now, issue)
	if err != nil {
		t.Fatalf("approved: %v", err)
	}
	if lic == nil || updated.LicenseID == "" || updated.LicenseID != lic.ID {
		t.Fatalf("task license reference = %+v, license = %+v", updated, lic)
	}
	if updated.LicenseID == "00000000-0000-4000-8000-000000000000" {
		t.Fatal("report metadata controlled the license reference")
	}
	// The column is the server-side source of truth.
	var storedID string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(license_id::text, '') FROM license_remote_task WHERE id = $1::uuid`, task.ID).Scan(&storedID); err != nil {
		t.Fatal(err)
	}
	if storedID != lic.ID {
		t.Fatalf("stored license_id = %q, want %q", storedID, lic.ID)
	}
	// result_meta no longer carries the license reference at all.
	var metaHasID bool
	if err := pool.QueryRow(ctx, `SELECT COALESCE(result_meta ? 'license_id', false) FROM license_remote_task WHERE id = $1::uuid`, task.ID).Scan(&metaHasID); err != nil {
		t.Fatal(err)
	}
	if metaHasID {
		t.Fatal("license reference still stored in report metadata")
	}

	// Owner-scoped lookup: asking as the other installation is a not-found, never the license.
	if got, err := st.issuedLicenseForTask(ctx, pool, task.ID, instB); got != nil || !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign lookup = %+v, %v, want ErrNotFound", got, err)
	}
	if got, err := st.issuedLicenseForTask(ctx, pool, task.ID, instA); err != nil || got == nil || got.ID != lic.ID {
		t.Fatalf("owner lookup = %+v, %v, want %s", got, err, lic.ID)
	}
	_ = fpA
}

// TestReportExpiryPrecedesIdempotency proves a same-status report on a non-terminal task past
// its deadline expires the task instead of being acknowledged.
func TestReportExpiryPrecedesIdempotency(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Now().UTC().Truncate(time.Second)
	cust, instID, _, _ := newPGSyntheticInstallation(t, st, now)

	task, err := st.CreateRemoteTask(ctx, RemoteTask{
		InstallationID: instID, CustomerID: cust.ID, ActionType: TaskActionRefreshStatus,
		Params: []byte(`{}`), ExpiresAt: now.Add(time.Minute),
	}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PollRemoteTasks(ctx, instID, now); err != nil {
		t.Fatal(err)
	}
	// Same-status replay ("delivered") after the deadline: must expire, not ack.
	later := now.Add(2 * time.Minute)
	same := TaskReportRequest{TaskReportPayload: TaskReportPayload{
		InstanceID: instID, TaskID: task.ID, Status: TaskStatusDelivered,
	}}
	if _, _, err := st.ReportRemoteTask(ctx, same, later, nil); err == nil {
		t.Fatal("same-status report after expiry was acknowledged")
	}
	tasks, err := st.ListRemoteTasks(ctx, instID, later)
	if err != nil || len(tasks) != 1 || tasks[0].Status != TaskStatusExpired {
		t.Fatalf("task after late same-status report = %+v, %v", tasks, err)
	}

	// Terminal tasks keep the idempotent acknowledgement: a finished task is not re-expired.
	task2, err := st.CreateRemoteTask(ctx, RemoteTask{
		InstallationID: instID, CustomerID: cust.ID, ActionType: TaskActionRefreshStatus,
		Params: []byte(`{}`), ExpiresAt: now.Add(time.Hour),
	}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PollRemoteTasks(ctx, instID, now); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{TaskStatusExecuting, TaskStatusSucceeded} {
		rep := TaskReportRequest{TaskReportPayload: TaskReportPayload{InstanceID: instID, TaskID: task2.ID, Status: status}}
		if _, _, err := st.ReportRemoteTask(ctx, rep, now, nil); err != nil {
			t.Fatalf("report %s: %v", status, err)
		}
	}
	// Past the deadline, replaying the terminal status is still an idempotent ack.
	done := TaskReportRequest{TaskReportPayload: TaskReportPayload{InstanceID: instID, TaskID: task2.ID, Status: TaskStatusSucceeded}}
	if _, _, err := st.ReportRemoteTask(ctx, done, now.Add(2*time.Hour), nil); err != nil {
		t.Fatalf("terminal replay after expiry = %v, want idempotent ack", err)
	}
}

// TestMemStoreReportAuditsPreviousStatus pins that the MemStore activity/audit records the
// status before the transition, not a status already overwritten.
func TestMemStoreReportAuditsPreviousStatus(t *testing.T) {
	m := NewMemStore()
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	inst := Installation{ID: newUUIDString(), CustomerID: newUUIDString(), CreatedAt: now}
	inst.KeyFingerprint = "abc"
	m.installations[inst.ID] = inst
	task := RemoteTask{ID: newUUIDString(), InstallationID: inst.ID, CustomerID: inst.CustomerID,
		ActionType: TaskActionRefreshStatus, Status: TaskStatusDelivered, ExpiresAt: now.Add(time.Hour)}
	m.remoteTasks[task.ID] = task

	report := TaskReportRequest{TaskReportPayload: TaskReportPayload{InstanceID: inst.ID, TaskID: task.ID, Status: TaskStatusExecuting}}
	updated, _, err := m.ReportRemoteTask(ctx, report, now, nil)
	if err != nil || updated.Status != TaskStatusExecuting {
		t.Fatalf("report = %+v, %v", updated, err)
	}
	finish := TaskReportRequest{TaskReportPayload: TaskReportPayload{InstanceID: inst.ID, TaskID: task.ID, Status: TaskStatusSucceeded}}
	if _, _, err := m.ReportRemoteTask(ctx, finish, now, nil); err != nil {
		t.Fatal(err)
	}
	acts, err := m.ListInstallationActivity(ctx, inst.ID, inst.CustomerID, 10)
	if err != nil || len(acts) != 1 {
		t.Fatalf("activity = %+v, %v", acts, err)
	}
	var oldState, newState map[string]string
	if err := json.Unmarshal(acts[0].OldState, &oldState); err != nil {
		t.Fatalf("old_state: %v (%s)", err, acts[0].OldState)
	}
	if err := json.Unmarshal(acts[0].NewState, &newState); err != nil {
		t.Fatalf("new_state: %v", err)
	}
	if oldState["status"] != TaskStatusExecuting {
		t.Fatalf("activity old status = %q, want the previous %q", oldState["status"], TaskStatusExecuting)
	}
	if newState["status"] != TaskStatusSucceeded {
		t.Fatalf("activity new status = %q", newState["status"])
	}
}
