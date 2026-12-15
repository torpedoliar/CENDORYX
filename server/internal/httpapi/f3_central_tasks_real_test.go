package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/central"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// realTaskAPI wires the actual central.TaskRunner (MemStore + in-process TaskExecutor) behind
// the HTTP surface. Nothing here is a fake runner: the test exercises the same gate, state
// machine, and audit path production uses, with a synthetic no-op executor.
type realTaskAPI struct {
	runner *central.TaskRunner
	mu     sync.Mutex
	audits []auditRecord
}

type auditRecord struct {
	Outcome string
	Actor   string
	Mode    string
	TaskID  string
	Action  string
}

func (a *realTaskAPI) ListTasks(ctx context.Context) ([]central.Task, error) {
	return a.runner.ListTasks(ctx)
}
func (a *realTaskAPI) ApproveAndExecute(ctx context.Context, taskID, actor string) error {
	return a.runner.ApproveAndExecute(ctx, taskID, actor)
}
func (a *realTaskAPI) Reject(ctx context.Context, taskID, actor, reason string) error {
	return a.runner.Reject(ctx, taskID, actor, reason)
}
func (a *realTaskAPI) PollOnce(ctx context.Context) error { return a.runner.PollOnce(ctx, nil) }

func newRealTaskAPI(t *testing.T, policy central.Policy, executor central.Executor) (*realTaskAPI, *central.MemStore, *time.Time) {
	return newRealTaskAPIWith(t, policy, executor)
}

func newRealTaskAPIWith(t *testing.T, policy central.Policy, executor central.Executor) (*realTaskAPI, *central.MemStore, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	st := central.NewMemStore()
	api := &realTaskAPI{}
	api.runner = central.NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() central.Policy { return policy }, executor, nil)
	api.runner.Now = func() time.Time { return now }
	api.runner.Audit = func(_ context.Context, outcome string, task central.Task) {
		api.mu.Lock()
		defer api.mu.Unlock()
		api.audits = append(api.audits, auditRecord{Outcome: outcome, Actor: task.ApprovedBy, Mode: task.ApprovalMode, TaskID: task.TaskID, Action: task.ActionType})
	}
	return api, st, &now
}

func (a *realTaskAPI) auditsFor(taskID string) []auditRecord {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []auditRecord{}
	for _, r := range a.audits {
		if r.TaskID == taskID {
			out = append(out, r)
		}
	}
	return out
}

// seedTask stores a delivered task directly in the runner's store, as a poll would.
func seedTask(t *testing.T, st *central.MemStore, action, status string, now time.Time) central.Task {
	t.Helper()
	// A stable, valid UUID per action so different actions never collide in one store.
	sum := sha256.Sum256([]byte(action))
	id := fmt.Sprintf("11111111-1111-4111-8111-%012x", sum[:6])
	task := central.Task{
		TaskID: id, InstallationID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", ActionType: action,
		Params: json.RawMessage(`{}`), Status: status, ExpiresAt: now.Add(time.Hour),
	}
	if _, _, err := st.UpsertPolledTask(context.Background(), task, now); err != nil {
		t.Fatal(err)
	}
	return task
}

// TestCentralTasksRealRunnerRefusesUnexecutable proves through the real runner and executor
// that upgrade_official (and any unknown action) never transitions, stays
// pending_customer_approval, and answers approve with an explicit 409 instead of 204 or a failed
// task. backup_local is executable since Task 12 and is covered separately.
func TestCentralTasksRealRunnerUpgradeFailsClosedWithoutUpgrader(t *testing.T) {
	// upgrade_official is executable since Task 13, but this executor has no Upgrader wiring:
	// the run must end in failed with a clear error, never as a silent success.
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	// The real executor, deliberately without its Upgrader.
	api, st, _ := newRealTaskAPI(t, central.Policy{}, &central.TaskExecutor{})
	task := seedTask(t, st, central.ActionUpgradeOfficial, central.StatusPendingApproval, now)
	f := newCentralHarness(t, api)
	if rec := f.post("/v1/instance/central-tasks/" + task.TaskID + "/approve"); rec.Code != http.StatusNoContent {
		t.Fatalf("approve upgrade = %d %s, want 204", rec.Code, rec.Body.String())
	}
	stored, _ := st.GetTask(context.Background(), task.TaskID)
	if stored.Status != central.StatusFailed || !strings.Contains(stored.ErrorMessage, "upgrade_official is not wired") {
		t.Fatalf("unwired upgrade = %+v, want failed with a clear reason", stored)
	}

	// Auto-approval for upgrade follows the same policy path as any mutating action (window
	// required); with no executor it still cannot succeed, so it must end failed, not delivered.
	autoAPI, autoStore, _ := newRealTaskAPI(t, central.Policy{
		AutoApproveUpgrade: true, WindowEnabled: true, WindowStart: "08:00", WindowEnd: "12:00", Timezone: "UTC",
	}, &central.TaskExecutor{})
	polled := central.Task{
		TaskID: "22222222-2222-4222-8222-222222222222", InstallationID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		ActionType: central.ActionUpgradeOfficial, Params: json.RawMessage(`{"release_id":"99999999-8888-4777-8666-555555555555"}`),
		Status: central.StatusDelivered, ExpiresAt: now.Add(time.Hour),
	}
	_ = autoAPI.runner.PollOnce(context.Background(), []central.Task{polled})
	storedAuto, _ := autoStore.GetTask(context.Background(), polled.TaskID)
	if storedAuto.Status != central.StatusFailed {
		t.Fatalf("auto-approved unwired upgrade status = %s, want failed", storedAuto.Status)
	}
}

// fakeBackup implements central.Backup with a synthetic local run: no pg_dump, no files.
type fakeBackup struct {
	calls     int
	trigger   string
	triggered string
}

func (f *fakeBackup) RunNow(_ context.Context, trigger, triggeredBy string) (central.BackupRunResult, error) {
	f.calls++
	f.trigger, f.triggered = trigger, triggeredBy
	finished := time.Date(2026, 12, 15, 10, 5, 0, 0, time.UTC)
	sep := string(rune(92))
	return central.BackupRunResult{
		ID: "88888888-8888-4888-8888-888888888888", Status: "succeeded",
		FileName:  "C:" + sep + "srv" + sep + "backups" + sep + "cendoryx-manual-20261215T100000Z.tar.gz",
		SizeBytes: 2048, SHA256: strings.Repeat("cd", 32), FinishedAt: &finished,
	}, nil
}

// TestCentralTasksRealRunnerExecutesApprovedBackup proves the whole path: a backup_local task
// provided through the real runner, approved by the instance admin over HTTP, runs the backup
// runner exactly once with the verified trigger, and reports only the narrow metadata.
func TestCentralTasksRealRunnerExecutesApprovedBackup(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	backup := &fakeBackup{}
	ex := &central.TaskExecutor{Backup: backup}
	api, st, _ := newRealTaskAPIWith(t, central.Policy{}, ex)
	task := seedTask(t, st, central.ActionBackupLocal, central.StatusPendingApproval, now)

	f := newCentralHarness(t, api)
	if rec := f.post("/v1/instance/central-tasks/" + task.TaskID + "/approve"); rec.Code != http.StatusNoContent {
		t.Fatalf("approve backup = %d %s", rec.Code, rec.Body.String())
	}
	stored, _ := st.GetTask(context.Background(), task.TaskID)
	if stored.Status != central.StatusSucceeded || stored.ErrorMessage != "" {
		t.Fatalf("backup task = %+v", stored)
	}
	if backup.calls != 1 || backup.trigger != "manual" || backup.triggered != "central:"+task.TaskID {
		t.Fatalf("backup runner call = %d %q %q", backup.calls, backup.trigger, backup.triggered)
	}
	// The reported metadata never carries the directory, only the basename.
	meta := string(stored.ResultMeta)
	sep := string(rune(92))
	for _, leak := range []string{"C:" + sep + "srv", "backups" + sep, "/backups/"} {
		if strings.Contains(meta, leak) {
			t.Fatalf("result_meta leaked a path: %s", meta)
		}
	}
	if !strings.Contains(meta, "cendoryx-manual-20261215T100000Z.tar.gz") {
		t.Fatalf("result_meta missing the basename: %s", meta)
	}
}

// TestCentralTasksRealRunnerAuditsActorAndMode proves the approved/rejected/executed/
// execution_failed trail carries the real admin actor and the approval mode.
func TestCentralTasksRealRunnerAuditsActorAndMode(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	// Approved then executed: both rows carry admin:<email> and mode admin.
	okAPI, okStore, _ := newRealTaskAPI(t, central.Policy{}, &noopExecutor{})
	task := seedTask(t, okStore, central.ActionRefreshStatus, central.StatusPendingApproval, now)
	f := newCentralHarness(t, okAPI)
	if rec := f.post("/v1/instance/central-tasks/" + task.TaskID + "/approve"); rec.Code != http.StatusNoContent {
		t.Fatalf("approve = %d %s", rec.Code, rec.Body.String())
	}
	audits := okAPI.auditsFor(task.TaskID)
	if len(audits) != 2 || audits[0].Outcome != "approved" || audits[1].Outcome != "executed" {
		t.Fatalf("audits = %+v", audits)
	}
	for _, a := range audits {
		if a.Actor != "admin:owner@example.com" || a.Mode != "admin" {
			t.Fatalf("audit row missing actor/mode: %+v", a)
		}
	}

	// Execution failure: an executor error must be audited as execution_failed with the actor.
	failAPI, failStore, _ := newRealTaskAPI(t, central.Policy{}, &failingExecutor{})
	failTask := seedTask(t, failStore, central.ActionRefreshStatus, central.StatusPendingApproval, now)
	f2 := newCentralHarness(t, failAPI)
	f2.post("/v1/instance/central-tasks/" + failTask.TaskID + "/approve")
	fails := failAPI.auditsFor(failTask.TaskID)
	var sawFailure bool
	for _, a := range fails {
		if a.Outcome == "execution_failed" && a.Actor == "admin:owner@example.com" && a.Mode == "admin" {
			sawFailure = true
		}
	}
	if !sawFailure {
		t.Fatalf("execution_failed audit missing actor/mode: %+v", fails)
	}

	// Rejection: audited as rejected with the actor, and the license is untouched.
	rejAPI, rejStore, _ := newRealTaskAPI(t, central.Policy{}, &noopExecutor{})
	rejTask := seedTask(t, rejStore, central.ActionSyncLicense, central.StatusPendingApproval, now)
	f3 := newCentralHarness(t, rejAPI)
	if rec := f3.post("/v1/instance/central-tasks/"+rejTask.TaskID+"/reject", `{"reason":"not now"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("reject = %d %s", rec.Code, rec.Body.String())
	}
	rejAudits := rejAPI.auditsFor(rejTask.TaskID)
	if len(rejAudits) != 1 || rejAudits[0].Outcome != "rejected" || rejAudits[0].Actor != "admin:owner@example.com" || rejAudits[0].Mode != "admin" {
		t.Fatalf("rejection audit = %+v", rejAudits)
	}
}

func containsJSON(body, needle string) bool { return strings.Contains(body, needle) }

// noopExecutor counts calls and never touches anything.
type noopExecutor struct {
	mu   sync.Mutex
	runs int
}

func (e *noopExecutor) Execute(context.Context, central.Task) (string, json.RawMessage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.runs++
	return "no-op", json.RawMessage(`{}`), nil
}

func (e *noopExecutor) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runs
}

type failingExecutor struct{}

func (failingExecutor) Execute(context.Context, central.Task) (string, json.RawMessage, error) {
	return "", nil, fmt.Errorf("synthetic failure")
}

// centralHarness is a minimal authenticated HTTP surface over the real task API.
type centralHarness struct {
	h      http.Handler
	cookie *http.Cookie
}

func newCentralHarness(t *testing.T, tasks CentralTasks) *centralHarness {
	t.Helper()
	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{
		AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Role: "owner", Email: "owner@example.com", InstanceAdmin: true,
	}
	const tok = "central-real-token"
	fa.created[string(auth.HashToken(tok))] = true
	return &centralHarness{
		h:      New(Options{Auth: fa, CentralTasks: tasks, AllowedOrigins: []string{"http://localhost:5173"}}),
		cookie: &http.Cookie{Name: SessionCookie, Value: tok},
	}
}

func (c *centralHarness) post(path string, body ...string) *httptest.ResponseRecorder {
	var payload string
	if len(body) > 0 {
		payload = body[0]
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload))
	req.AddCookie(c.cookie)
	req.Header.Set("Origin", "http://localhost:5173")
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}
