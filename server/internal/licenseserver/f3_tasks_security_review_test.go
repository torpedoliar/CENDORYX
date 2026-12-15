package licenseserver

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// These tests pin the Security review findings for Task 8:
//  1. refresh_status runs delivered -> executing -> succeeded without approval states.
//  2. ReportRemoteTask checks expires_at inside the transaction before approved/executing.
//  3. First sync_license approval issues exactly one bound v2 license, returned to the MDM.
//  4. sync_license edition/term are trimmed and validated against the official values.

func taskByAction(t *testing.T, tasks []RemoteTask, action string) RemoteTask {
	t.Helper()
	for _, task := range tasks {
		if task.ActionType == action {
			return task
		}
	}
	t.Fatalf("no task with action %s in %+v", action, tasks)
	return RemoteTask{}
}

func reportStatus(t *testing.T, h *testHarness, priv ed25519.PrivateKey, instID, fp, taskID, status string) *httptest.ResponseRecorder {
	t.Helper()
	req, err := SignTaskReport(TaskReportPayload{
		InstanceID: instID, KeyFingerprint: fp, TaskID: taskID, Status: status,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	return h.do(http.MethodPost, "/v1/installations/tasks/"+taskID+"/report", req, nil)
}

// TestRefreshStatusRunsWithoutApproval proves a read-only task goes straight from delivered to
// executing to a terminal result.
func TestRefreshStatusRunsWithoutApproval(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	_, instID, fp, priv := newRegistrationThroughAPIWithCookie(t, h, "Refresh Run Cust", op)

	rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{"action_type": "refresh_status"}, op)
	var task RemoteTask
	_ = json.Unmarshal(rec.Body.Bytes(), &task)

	pollReq, _ := SignTaskPoll(TaskPollPayload{InstanceID: instID, KeyFingerprint: fp, Timestamp: h.now.Format(time.RFC3339)}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/tasks/poll", pollReq, nil); rec.Code != http.StatusOK {
		t.Fatalf("poll = %d %s", rec.Code, rec.Body.String())
	}

	// delivered -> executing directly: no approval state anywhere on this path.
	if rec := reportStatus(t, h, priv, instID, fp, task.ID, TaskStatusExecuting); rec.Code != http.StatusOK {
		t.Fatalf("executing = %d %s", rec.Code, rec.Body.String())
	}
	// executing -> succeeded.
	if rec := reportStatus(t, h, priv, instID, fp, task.ID, TaskStatusSucceeded); rec.Code != http.StatusOK {
		t.Fatalf("succeeded = %d %s", rec.Code, rec.Body.String())
	}
	tasks, err := h.store.ListRemoteTasks(context.Background(), instID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if got := taskByAction(t, tasks, "refresh_status"); got.Status != TaskStatusSucceeded {
		t.Fatalf("refresh task status = %q, want succeeded", got.Status)
	}
	// A mutating task may still not skip approval: delivered -> executing is refused.
	rec = h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{
		"action_type": "backup_local",
	}, op)
	var mutating RemoteTask
	_ = json.Unmarshal(rec.Body.Bytes(), &mutating)
	pollReq2, _ := SignTaskPoll(TaskPollPayload{InstanceID: instID, KeyFingerprint: fp, Timestamp: h.now.Format(time.RFC3339)}, priv)
	_ = h.do(http.MethodPost, "/v1/installations/tasks/poll", pollReq2, nil)
	if rec := reportStatus(t, h, priv, instID, fp, mutating.ID, TaskStatusExecuting); rec.Code != http.StatusConflict {
		t.Fatalf("mutating skip-approval = %d %s, want 409", rec.Code, rec.Body.String())
	}
}

// TestPGReportAfterExpiryIsRejectedInTransaction proves the expiry check happens on the locked
// row: a late approved/executing report is refused with 409 after the task is marked expired
// and audited, never applied.
func TestPGReportAfterExpiryIsRejectedInTransaction(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Now().UTC().Truncate(time.Second)
	cust, instID, _, _ := newPGSyntheticInstallation(t, st, now)

	task, err := st.CreateRemoteTask(ctx, RemoteTask{
		InstallationID: instID, CustomerID: cust.ID, ActionType: TaskActionSyncLicense,
		Params:           []byte(`{"seats":5,"edition":"enterprise","term":"annual","months":12}`),
		RequiresApproval: true, ProposedByLabel: "ops", ExpiresAt: now.Add(time.Minute),
	}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	later := now.Add(2 * time.Minute)
	if _, err := st.PollRemoteTasks(ctx, instID, now); err != nil {
		t.Fatal(err)
	}
	// The deadline passed: an approved report is refused and the row is expired + audited.
	report := TaskReportRequest{TaskReportPayload: TaskReportPayload{
		InstanceID: instID, TaskID: task.ID, Status: TaskStatusApproved,
	}}
	if _, _, err := st.ReportRemoteTask(ctx, report, later, nil); !errors.Is(err, ErrTaskExpired) {
		t.Fatalf("late approved report = %v, want ErrTaskExpired", err)
	}
	tasks, err := st.ListRemoteTasks(ctx, instID, later)
	if err != nil || len(tasks) != 1 || tasks[0].Status != TaskStatusExpired {
		t.Fatalf("task after late report = %+v, %v", tasks, err)
	}
	audit, _ := st.ListAudit(ctx, 100)
	sawExpired := false
	for _, e := range audit {
		if e.Action == "task.expired" {
			sawExpired = true
		}
	}
	if !sawExpired {
		t.Fatal("expiry was not audited")
	}
	// The installation may report expiry itself from a relevant status.
	task2, err := st.CreateRemoteTask(ctx, RemoteTask{
		InstallationID: instID, CustomerID: cust.ID, ActionType: TaskActionBackupLocal,
		Params: []byte(`{}`), RequiresApproval: true, ExpiresAt: later.Add(time.Hour),
	}, nil, later)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PollRemoteTasks(ctx, instID, later); err != nil {
		t.Fatal(err)
	}
	selfExpired := TaskReportRequest{TaskReportPayload: TaskReportPayload{
		InstanceID: instID, TaskID: task2.ID, Status: TaskStatusExpired,
	}}
	updated, _, err := st.ReportRemoteTask(ctx, selfExpired, later, nil)
	if err != nil || updated.Status != TaskStatusExpired {
		t.Fatalf("self-reported expiry = %+v, %v", updated, err)
	}
}

// TestPGSyncLicenseApprovalIssuesOnce proves the first approved report for sync_license writes
// exactly one license_issued row bound to the installation, returns it, and that a replay
// returns the same license without issuing a second one.
func TestPGSyncLicenseApprovalIssuesOnce(t *testing.T) {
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
	cust, instID, fp, _ := newPGSyntheticInstallation(t, st, now)

	task, err := st.CreateRemoteTask(ctx, RemoteTask{
		InstallationID: instID, CustomerID: cust.ID, ActionType: TaskActionSyncLicense,
		Params:           []byte(`{"seats":25,"edition":"enterprise","term":"annual","months":12}`),
		RequiresApproval: true, ProposedByLabel: "ops", ExpiresAt: now.Add(time.Hour),
	}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PollRemoteTasks(ctx, instID, now); err != nil {
		t.Fatal(err)
	}
	pending := TaskReportRequest{TaskReportPayload: TaskReportPayload{
		InstanceID: instID, TaskID: task.ID, Status: TaskStatusPendingCustomerApprove,
	}}
	if _, _, err := st.ReportRemoteTask(ctx, pending, now, nil); err != nil {
		t.Fatal(err)
	}

	issueFn := func(task RemoteTask, inst Installation) (IssuedLicense, error) {
		var p TaskSyncLicenseParams
		if err := json.Unmarshal(task.Params, &p); err != nil {
			return IssuedLicense{}, err
		}
		lf, raw, keyID, err := authMgr.SignLicenseV2(inst.ID, inst.KeyFingerprint, p.Seats, p.Edition, p.Term, p.Months, 0, now)
		if err != nil {
			return IssuedLicense{}, err
		}
		return IssuedLicense{
			InstallationID: inst.ID, KeyID: keyID, FormatVersion: 2, Seats: lf.License.Seats,
			Edition: lf.License.Edition, Term: lf.License.Term, IssuedAt: lf.License.IssuedAt,
			ExpiresAt: lf.License.ExpiresAt, SignedFile: raw,
		}, nil
	}
	approved := TaskReportRequest{TaskReportPayload: TaskReportPayload{
		InstanceID: instID, TaskID: task.ID, Status: TaskStatusApproved,
	}}
	updated, lic, err := st.ReportRemoteTask(ctx, approved, now, issueFn)
	if err != nil {
		t.Fatalf("approved report: %v", err)
	}
	if updated.Status != TaskStatusApproved {
		t.Fatalf("approved = %+v", updated)
	}
	if lic == nil {
		t.Fatal("approval did not return the issued license")
	}
	if _, err := license.VerifyForInstallation(lic.SignedFile, authMgr.KeyRing(), instID, fp); err != nil {
		t.Fatalf("returned license does not verify for the installation: %v", err)
	}

	// Replay of the approved report returns the same license and issues no second one.
	_, lic2, err := st.ReportRemoteTask(ctx, approved, now, issueFn)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if lic2 == nil || lic2.ID != lic.ID {
		t.Fatalf("replay returned %+v, want the first license %s", lic2, lic.ID)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*)::int FROM license_issued WHERE installation_id = $1::uuid`, instID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("license_issued rows = %d, want exactly 1", count)
	}

	// Terminal transition records an activity row.
	executing := TaskReportRequest{TaskReportPayload: TaskReportPayload{InstanceID: instID, TaskID: task.ID, Status: TaskStatusExecuting}}
	if _, _, err := st.ReportRemoteTask(ctx, executing, now, issueFn); err != nil {
		t.Fatal(err)
	}
	succeeded := TaskReportRequest{TaskReportPayload: TaskReportPayload{InstanceID: instID, TaskID: task.ID, Status: TaskStatusSucceeded, Summary: "applied"}}
	if _, _, err := st.ReportRemoteTask(ctx, succeeded, now, issueFn); err != nil {
		t.Fatal(err)
	}
	acts, err := st.ListInstallationActivity(ctx, instID, cust.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	var sawTerminal bool
	for _, a := range acts {
		if a.Kind == "task" && strings.Contains(a.Summary, "succeeded") {
			sawTerminal = true
		}
	}
	if !sawTerminal {
		t.Fatalf("terminal transition activity missing: %+v", acts)
	}
}

// TestSyncLicenseParamsTrimAndValidateEditionTerm pins the official value check.
func TestSyncLicenseParamsTrimAndValidateEditionTerm(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	_, instID, _, _ := newRegistrationThroughAPIWithCookie(t, h, "Params Cust", op)

	for _, bad := range []map[string]any{
		{"seats": 5, "edition": "enterprise", "term": "annual", "months": 12, "shell": "x"},
		{"seats": 5, "edition": "ultimate", "term": "annual", "months": 12},
		{"seats": 5, "edition": "enterprise", "term": "forever", "months": 12},
		{"seats": 0, "edition": "enterprise", "term": "annual", "months": 12},
		{"seats": 5, "edition": "enterprise", "term": "annual", "months": 121},
	} {
		if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{
			"action_type": "sync_license", "params": bad,
		}, op); rec.Code != http.StatusBadRequest {
			t.Fatalf("params %v = %d %s, want 400", bad, rec.Code, rec.Body.String())
		}
	}

	rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{
		"action_type": "sync_license",
		"params":      map[string]any{"seats": 5, "edition": "  enterprise  ", "term": " annual ", "months": 12},
	}, op)
	if rec.Code != http.StatusCreated {
		t.Fatalf("padded params = %d %s, want 201", rec.Code, rec.Body.String())
	}
	var task RemoteTask
	if err := json.Unmarshal(rec.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	var stored TaskSyncLicenseParams
	if err := json.Unmarshal(task.Params, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Edition != "enterprise" || stored.Term != "annual" {
		t.Fatalf("stored params not trimmed: %+v", stored)
	}
}

// TestTaskResponseKeyIDMatchesSignature proves the key id in a signed poll/report response is
// the id of the key that actually produced the signature (read and signed under one lock).
func TestTaskResponseKeyIDMatchesSignature(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()
	// Rotate so there is more than one key and the active id is not the first one.
	if _, err := h.authority.RotateKey(ctx, h.now); err != nil {
		t.Fatal(err)
	}
	req := TaskPollRequest{TaskPollPayload: TaskPollPayload{InstanceID: newUUIDString(), Timestamp: h.now.Format(time.RFC3339)}}
	resp := TaskPollResponse{PolledAt: h.now}
	if err := h.authority.SignTaskPollResponse(req, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.KeyID != h.authority.ActiveKeyID() {
		t.Fatalf("response key id = %q, want active %q", resp.KeyID, h.authority.ActiveKeyID())
	}
	// Verify with a ring that contains every key: a mismatched key id/signature pair fails.
	if err := resp.Verify(req, h.authority.KeyRing()); err != nil {
		t.Fatalf("response does not verify: %v", err)
	}
}
