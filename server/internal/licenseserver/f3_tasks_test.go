package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestCentralTaskQueueContract pins the Task 8 contract end to end over HTTP.
func TestCentralTaskQueueContract(t *testing.T) {
	h := newTestHarness(t)
	st := h.store
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	viewer := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)

	cust, instID, fp, priv := newRegistrationThroughAPIWithCookie(t, h, "Task Queue Cust", op)

	// 1. Closed action enum: anything outside the four official actions is refused.
	for _, action := range []string{"shell", "exec", "download_url", ""} {
		rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{"action_type": action}, op)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("action %q = %d %s, want 400", action, rec.Code, rec.Body.String())
		}
	}
	// Unknown fields anywhere are refused by the strict decoder.
	rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", string(`{"action_type":"refresh_status","command":"rm -rf /"}`), op)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d %s, want 400", rec.Code, rec.Body.String())
	}
	// Read-only action must not claim to need approval; mutating actions always get it.
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{
		"action_type": "refresh_status", "requires_approval": true,
	}, op); rec.Code != http.StatusBadRequest {
		t.Fatalf("refresh with approval = %d %s, want 400", rec.Code, rec.Body.String())
	}
	// Viewer may read but not propose.
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{"action_type": "refresh_status"}, viewer); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer propose = %d %s, want 403", rec.Code, rec.Body.String())
	}

	// 2. refresh_status proposal: no approval required, status pending_delivery.
	rec = h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{
		"action_type": "refresh_status", "expires_in_minutes": 15,
	}, op)
	if rec.Code != http.StatusCreated {
		t.Fatalf("propose refresh = %d %s", rec.Code, rec.Body.String())
	}
	var refreshTask RemoteTask
	if err := json.Unmarshal(rec.Body.Bytes(), &refreshTask); err != nil {
		t.Fatal(err)
	}
	if refreshTask.RequiresApproval || refreshTask.Status != TaskStatusPendingDelivery || refreshTask.CustomerID != cust.ID {
		t.Fatalf("refresh task = %+v", refreshTask)
	}

	// 3. sync_license proposal requires approval and validates its closed params.
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{
		"action_type": "sync_license", "params": map[string]any{"seats": 10, "edition": "enterprise", "term": "annual", "months": 12, "extra": 1},
	}, op); rec.Code != http.StatusBadRequest {
		t.Fatalf("sync extra param = %d %s, want 400", rec.Code, rec.Body.String())
	}
	rec = h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{
		"action_type": "sync_license", "params": map[string]any{"seats": 25, "edition": "enterprise", "term": "annual", "months": 12},
	}, op)
	if rec.Code != http.StatusCreated {
		t.Fatalf("propose sync = %d %s", rec.Code, rec.Body.String())
	}
	var syncTask RemoteTask
	_ = json.Unmarshal(rec.Body.Bytes(), &syncTask)
	if !syncTask.RequiresApproval {
		t.Fatalf("sync_license must require approval: %+v", syncTask)
	}
	// No license is issued at proposal time.
	if _, err := st.GetInstallation(ctx, instID, h.now); err != nil {
		t.Fatal(err)
	}
	instBefore, _ := st.GetInstallation(ctx, instID, h.now)
	if instBefore.LatestLicense != nil && instBefore.LatestLicense.Seats == 25 {
		t.Fatal("sync_license issued a license before customer approval")
	}

	// Read-only actions never take approval states, even from the owning installation.
	ownerApproval, _ := SignTaskReport(TaskReportPayload{
		InstanceID: instID, KeyFingerprint: fp, TaskID: refreshTask.ID, Status: TaskStatusApproved,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/tasks/"+refreshTask.ID+"/report", ownerApproval, nil); rec.Code != http.StatusConflict {
		t.Fatalf("refresh approval report = %d %s, want 409", rec.Code, rec.Body.String())
	}

	// 4. Listing works for viewers and is customer/installation scoped.
	recList := h.do(http.MethodGet, "/v1/installations/"+instID+"/tasks", nil, viewer)
	if recList.Code != http.StatusOK {
		t.Fatalf("viewer list = %d %s", recList.Code, recList.Body.String())
	}
	var listOut struct {
		Tasks []RemoteTask `json:"tasks"`
	}
	_ = json.Unmarshal(recList.Body.Bytes(), &listOut)
	if len(listOut.Tasks) != 2 {
		t.Fatalf("tasks = %d, want 2", len(listOut.Tasks))
	}

	// 5. Signed poll: only this installation's tasks, response verifies against the ring.
	pollReq, err := SignTaskPoll(TaskPollPayload{
		InstanceID: instID, KeyFingerprint: fp, Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	recPoll := h.do(http.MethodPost, "/v1/installations/tasks/poll", pollReq, nil)
	if recPoll.Code != http.StatusOK {
		t.Fatalf("poll = %d %s", recPoll.Code, recPoll.Body.String())
	}
	var pollOut TaskPollResponse
	if err := json.Unmarshal(recPoll.Body.Bytes(), &pollOut); err != nil {
		t.Fatal(err)
	}
	if err := pollOut.Verify(pollReq, h.authority.KeyRing()); err != nil {
		t.Fatalf("poll response does not verify: %v", err)
	}
	if len(pollOut.Tasks) != 2 || pollOut.KeyID != h.authority.ActiveKeyID() {
		t.Fatalf("poll tasks = %d key=%q", len(pollOut.Tasks), pollOut.KeyID)
	}

	// 6. Cross-customer isolation: another installation cannot poll or report these tasks.
	_, otherInst, otherFP, otherPriv := newRegistrationThroughAPIWithCookie(t, h, "Other Task Cust", op)
	pollOther, _ := SignTaskPoll(TaskPollPayload{InstanceID: otherInst, KeyFingerprint: otherFP, Timestamp: h.now.Format(time.RFC3339)}, otherPriv)
	recPollOther := h.do(http.MethodPost, "/v1/installations/tasks/poll", pollOther, nil)
	if recPollOther.Code != http.StatusOK {
		t.Fatalf("other poll = %d %s", recPollOther.Code, recPollOther.Body.String())
	}
	var otherOut TaskPollResponse
	_ = json.Unmarshal(recPollOther.Body.Bytes(), &otherOut)
	if len(otherOut.Tasks) != 0 {
		t.Fatalf("other installation saw %d foreign tasks", len(otherOut.Tasks))
	}
	reportForeign, _ := SignTaskReport(TaskReportPayload{
		InstanceID: otherInst, KeyFingerprint: otherFP, TaskID: syncTask.ID, Status: TaskStatusApproved,
		Timestamp: h.now.Format(time.RFC3339),
	}, otherPriv)
	if rec := h.do(http.MethodPost, "/v1/installations/tasks/"+syncTask.ID+"/report", reportForeign, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign report = %d %s, want 404", rec.Code, rec.Body.String())
	}

	// 7. The owning installation reports approval; the response is signed.
	approve, _ := SignTaskReport(TaskReportPayload{
		InstanceID: instID, KeyFingerprint: fp, TaskID: syncTask.ID, Status: TaskStatusPendingCustomerApprove,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/tasks/"+syncTask.ID+"/report", approve, nil); rec.Code != http.StatusOK {
		t.Fatalf("report pending = %d %s", rec.Code, rec.Body.String())
	}
	approve2, _ := SignTaskReport(TaskReportPayload{
		InstanceID: instID, KeyFingerprint: fp, TaskID: syncTask.ID, Status: TaskStatusApproved,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	recApprove := h.do(http.MethodPost, "/v1/installations/tasks/"+syncTask.ID+"/report", approve2, nil)
	if recApprove.Code != http.StatusOK {
		t.Fatalf("report approved = %d %s", recApprove.Code, recApprove.Body.String())
	}
	var reportOut TaskReportResponse
	_ = json.Unmarshal(recApprove.Body.Bytes(), &reportOut)
	if reportOut.Task.Status != TaskStatusApproved {
		t.Fatalf("task status after approval = %q", reportOut.Task.Status)
	}
	if err := reportOut.Verify(approve2, h.authority.KeyRing()); err != nil {
		t.Fatalf("report response does not verify: %v", err)
	}

	// 8. Replay cannot overwrite a terminal state: finish then try to rewind.
	executing, _ := SignTaskReport(TaskReportPayload{
		InstanceID: instID, KeyFingerprint: fp, TaskID: syncTask.ID, Status: TaskStatusExecuting,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/tasks/"+syncTask.ID+"/report", executing, nil); rec.Code != http.StatusOK {
		t.Fatalf("executing = %d %s", rec.Code, rec.Body.String())
	}
	succeeded, _ := SignTaskReport(TaskReportPayload{
		InstanceID: instID, KeyFingerprint: fp, TaskID: syncTask.ID, Status: TaskStatusSucceeded, Summary: "applied",
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/tasks/"+syncTask.ID+"/report", succeeded, nil); rec.Code != http.StatusOK {
		t.Fatalf("succeeded = %d %s", rec.Code, rec.Body.String())
	}
	// Identical replay is acknowledged idempotently.
	if rec := h.do(http.MethodPost, "/v1/installations/tasks/"+syncTask.ID+"/report", succeeded, nil); rec.Code != http.StatusOK {
		t.Fatalf("idempotent replay = %d %s", rec.Code, rec.Body.String())
	}
	// A different status on a terminal task is refused, not applied.
	rewind, _ := SignTaskReport(TaskReportPayload{
		InstanceID: instID, KeyFingerprint: fp, TaskID: syncTask.ID, Status: TaskStatusExecuting,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/tasks/"+syncTask.ID+"/report", rewind, nil); rec.Code != http.StatusConflict {
		t.Fatalf("rewind terminal = %d %s, want 409", rec.Code, rec.Body.String())
	}
	tasks, _ := st.ListRemoteTasks(ctx, instID, h.now)
	for _, task := range tasks {
		if task.ID == syncTask.ID && task.Status != TaskStatusSucceeded {
			t.Fatalf("terminal task was overwritten: %+v", task)
		}
	}

	// 9. Cancel works before terminal, refused after.
	recNew := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{"action_type": "backup_local"}, op)
	var backupTask RemoteTask
	_ = json.Unmarshal(recNew.Body.Bytes(), &backupTask)
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks/"+backupTask.ID+"/cancel", nil, op); rec.Code != http.StatusOK {
		t.Fatalf("cancel = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks/"+backupTask.ID+"/cancel", nil, op); rec.Code != http.StatusConflict {
		t.Fatalf("double cancel = %d %s, want 409", rec.Code, rec.Body.String())
	}

	// 10. Unsigned/foreign-key poll responses are rejected by Verify.
	if err := (TaskPollResponse{Tasks: nil}).Verify(pollReq, h.authority.KeyRing()); err == nil {
		t.Fatal("unsigned poll response must not verify")
	}
	unknown := pollOut
	unknown.KeyID = "k-not-trusted"
	if err := unknown.Verify(pollReq, h.authority.KeyRing()); err == nil {
		t.Fatal("poll response with unknown key id must not verify")
	}

	// 11. Audit trail has the expected append-only events.
	audit, err := st.ListAudit(ctx, 200)
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]bool{}
	for _, e := range audit {
		actions[e.Action] = true
	}
	for _, want := range []string{"task.propose", "task.cancel", "task.customer_approved", "task.succeeded"} {
		if !actions[want] {
			t.Fatalf("audit action %q missing", want)
		}
	}

	// 12. No endpoint mutates the audit log.
	for _, method := range []string{http.MethodPatch, http.MethodPut, http.MethodDelete} {
		if rec := h.do(method, "/v1/audit", nil, op); rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
			t.Fatalf("%s /v1/audit = %d, want 405/404", method, rec.Code)
		}
	}
}

// TestTaskPollReportSignatureBinding proves signatures bind instance, task, and timestamp.
func TestTaskPollReportSignatureBinding(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	_, instID, fp, priv := newRegistrationThroughAPIWithCookie(t, h, "Sig Task Cust", op)
	_ = base64.StdEncoding

	// Stale timestamp is rejected.
	stale, _ := SignTaskPoll(TaskPollPayload{InstanceID: instID, KeyFingerprint: fp, Timestamp: h.now.Add(-time.Hour).Format(time.RFC3339)}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/tasks/poll", stale, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("stale poll = %d %s, want 401", rec.Code, rec.Body.String())
	}
	// A signature made for another instance id does not transfer.
	_, otherInst, otherFP, otherPriv := newRegistrationThroughAPIWithCookie(t, h, "Sig Task Cust 2", op)
	signed, _ := SignTaskPoll(TaskPollPayload{InstanceID: otherInst, KeyFingerprint: otherFP, Timestamp: h.now.Format(time.RFC3339)}, otherPriv)
	tampered := signed
	tampered.InstanceID = instID
	if rec := h.do(http.MethodPost, "/v1/installations/tasks/poll", tampered, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("transplanted poll = %d %s, want 401", rec.Code, rec.Body.String())
	}
	// Wrong fingerprint is refused before the signature is even considered.
	wrongFP := fp
	if wrongFP[0] == 'a' {
		wrongFP = "b" + wrongFP[1:]
	} else {
		wrongFP = "a" + wrongFP[1:]
	}
	badFP, _ := SignTaskPoll(TaskPollPayload{InstanceID: instID, KeyFingerprint: wrongFP, Timestamp: h.now.Format(time.RFC3339)}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/tasks/poll", badFP, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong fingerprint poll = %d %s, want 401", rec.Code, rec.Body.String())
	}
	// Reports also validate their status enum.
	proposal := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{"action_type": "refresh_status"}, op)
	var task RemoteTask
	_ = json.Unmarshal(proposal.Body.Bytes(), &task)
	bogus, _ := SignTaskReport(TaskReportPayload{
		InstanceID: instID, KeyFingerprint: fp, TaskID: task.ID, Status: "approved_by_operator",
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/tasks/"+task.ID+"/report", bogus, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bogus report status = %d %s, want 400", rec.Code, rec.Body.String())
	}
	_ = strings.TrimSpace
}
