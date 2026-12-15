package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/central"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// fakeCentralTasks implements the CentralTasks interface without any real executor.
type fakeCentralTasks struct {
	tasks      []central.Task
	approveErr error
	rejectErr  error
	pollErr    error
	approved   []string
	rejected   []string
}

func (f *fakeCentralTasks) ListTasks(context.Context) ([]central.Task, error) {
	return f.tasks, nil
}

func (f *fakeCentralTasks) ApproveAndExecute(_ context.Context, taskID, actor string) error {
	if f.approveErr != nil {
		return f.approveErr
	}
	f.approved = append(f.approved, taskID+"|"+actor)
	return nil
}

func (f *fakeCentralTasks) Reject(_ context.Context, taskID, actor, reason string) error {
	if f.rejectErr != nil {
		return f.rejectErr
	}
	f.rejected = append(f.rejected, taskID+"|"+actor+"|"+reason)
	return nil
}

func (f *fakeCentralTasks) PollOnce(context.Context) error { return f.pollErr }

func centralTasksOptions(t *testing.T, tasks CentralTasks, instanceAdmin bool) (*fakeAuth, Options, *http.Cookie) {
	t.Helper()
	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{
		AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Role: "owner", Email: "owner@example.com", InstanceAdmin: instanceAdmin,
	}
	const tok = "central-tasks-token"
	fa.created[string(auth.HashToken(tok))] = true
	return fa, Options{
		Auth:           fa,
		CentralTasks:   tasks,
		AllowedOrigins: []string{"http://localhost:5173"},
	}, &http.Cookie{Name: SessionCookie, Value: tok}
}

func doCentralTask(t *testing.T, h http.Handler, cookie *http.Cookie, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if cookie != nil {
		req.AddCookie(cookie)
	}
	req.Header.Set("Origin", "http://localhost:5173")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestCentralTaskRoutesRequireInstanceAdmin(t *testing.T) {
	tasks := &fakeCentralTasks{}
	_, opts, cookie := centralTasksOptions(t, tasks, false)
	h := New(opts)
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/v1/instance/central-tasks", ""},
		{http.MethodPost, "/v1/instance/central-tasks/11111111-1111-4111-8111-111111111111/approve", ""},
		{http.MethodPost, "/v1/instance/central-tasks/11111111-1111-4111-8111-111111111111/reject", `{"reason":"no"}`},
		{http.MethodPost, "/v1/instance/central-tasks/poll", ""},
	} {
		rec := doCentralTask(t, h, cookie, tc.method, tc.path, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s non-admin = %d %s, want 403", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	// Anonymous is refused too.
	if rec := doCentralTask(t, h, nil, http.MethodGet, "/v1/instance/central-tasks", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous listing = %d, want 401", rec.Code)
	}
	if len(tasks.approved)+len(tasks.rejected) != 0 {
		t.Fatal("non-admin request reached the runner")
	}
}

func TestCentralTaskApprovalFlowAndSafeRefusal(t *testing.T) {
	tasks := &fakeCentralTasks{tasks: []central.Task{{TaskID: "11111111-1111-4111-8111-111111111111", ActionType: central.ActionSyncLicense, Status: central.StatusPendingApproval}}}
	_, opts, cookie := centralTasksOptions(t, tasks, true)
	h := New(opts)

	// Listing shows the pending task.
	rec := doCentralTask(t, h, cookie, http.MethodGet, "/v1/instance/central-tasks", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "sync_license") {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}

	// Approval runs and reports the actor.
	if rec := doCentralTask(t, h, cookie, http.MethodPost, "/v1/instance/central-tasks/11111111-1111-4111-8111-111111111111/approve", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("approve = %d %s", rec.Code, rec.Body.String())
	}
	if len(tasks.approved) != 1 || tasks.approved[0] != "11111111-1111-4111-8111-111111111111|owner@example.com" {
		t.Fatalf("approved = %v", tasks.approved)
	}

	// Backup/upgrade are refused safely with a non-executable status.
	tasks.approveErr = central.ErrActionNotExecutable
	if rec := doCentralTask(t, h, cookie, http.MethodPost, "/v1/instance/central-tasks/11111111-1111-4111-8111-111111111111/approve", ""); rec.Code != http.StatusConflict {
		t.Fatalf("not-executable approve = %d %s, want 409", rec.Code, rec.Body.String())
	}
	tasks.approveErr = central.ErrTaskExpired
	if rec := doCentralTask(t, h, cookie, http.MethodPost, "/v1/instance/central-tasks/11111111-1111-4111-8111-111111111111/approve", ""); rec.Code != http.StatusConflict {
		t.Fatalf("expired approve = %d, want 409", rec.Code)
	}
	tasks.approveErr = nil

	// Rejection records the reason and the actor.
	if rec := doCentralTask(t, h, cookie, http.MethodPost, "/v1/instance/central-tasks/11111111-1111-4111-8111-111111111111/reject", `{"reason":"not now"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("reject = %d %s", rec.Code, rec.Body.String())
	}
	if len(tasks.rejected) != 1 || tasks.rejected[0] != "11111111-1111-4111-8111-111111111111|owner@example.com|not now" {
		t.Fatalf("rejected = %v", tasks.rejected)
	}
	// Unknown body fields are refused.
	if rec := doCentralTask(t, h, cookie, http.MethodPost, "/v1/instance/central-tasks/11111111-1111-4111-8111-111111111111/reject", `{"reason":"x","exec":"rm"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d, want 400", rec.Code)
	}
	// Manual poll trigger needs the admin session too.
	if rec := doCentralTask(t, h, cookie, http.MethodPost, "/v1/instance/central-tasks/poll", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("poll = %d %s", rec.Code, rec.Body.String())
	}
}

var _ = time.Now
