package central

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// The dashboard reads snake_case names; without them it shows no status, date, or buttons.
func TestTaskJSONMatchesDashboard(t *testing.T) {
	now := time.Now().UTC()
	raw, err := json.Marshal(Task{TaskID: "t", ActionType: ActionSyncLicense, Status: StatusPendingApproval, ApprovedAt: &now, ExpiresAt: now, CreatedAt: now, ReportError: "x"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "installation_id", "action_type", "status", "proposed_at", "expires_at", "decided_at"} {
		if _, ok := m[key]; !ok {
			t.Errorf("missing %q in %s", key, raw)
		}
	}
	if _, ok := m["ReportError"]; ok {
		t.Errorf("internal field exposed: %s", raw)
	}
}

// Run records the poll source, so the dashboard's manual refresh works.
func TestRunWiresManualRefresh(t *testing.T) {
	r, _, _, _ := secRunner(t, Policy{}, &syntheticExecutor{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Run(ctx, func(context.Context) ([]Task, error) { return nil, nil }, time.Hour)
	if err := r.PollOnceFromServer(context.Background()); err != nil {
		t.Fatalf("manual refresh = %v", err)
	}
}

// emptyIDStore fails like PostgreSQL does when asked for the installation "".
type emptyIDStore struct{ Store }

func (s emptyIDStore) ListTasks(ctx context.Context, id string) ([]Task, error) {
	if id == "" {
		return nil, errors.New("invalid input syntax for type uuid")
	}
	return s.Store.ListTasks(ctx, id)
}

func (s emptyIDStore) ListExecutingTasks(ctx context.Context, id string) ([]Task, error) {
	if id == "" {
		return nil, errors.New("invalid input syntax for type uuid")
	}
	return s.Store.ListExecutingTasks(ctx, id)
}

func TestFreshServerQueueIsEmptyThenFollowsIdentity(t *testing.T) {
	ctx := context.Background()
	r, st, _, _ := secRunner(t, Policy{}, &syntheticExecutor{})
	want := r.InstallationID
	id := ""
	r.InstallationID = ""
	r.CurrentID = func() string { return id }
	r.Store = emptyIDStore{st}
	r.Poll = func(context.Context) ([]Task, error) {
		return nil, errors.New("must not be called without an identity")
	}

	if err := r.ReconcileStartup(ctx); err != nil {
		t.Fatalf("reconcile = %v", err)
	}
	if list, err := r.ListTasks(ctx); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("list = %v, %v; want empty", list, err)
	}
	if err := r.PollOnceFromServer(ctx); err != nil {
		t.Fatalf("refresh without identity = %v", err)
	}

	id = want
	r.Poll = func(context.Context) ([]Task, error) { return nil, ErrNotConnected }
	if err := r.PollOnceFromServer(ctx); err != nil {
		t.Fatalf("refresh while not connected = %v", err)
	}
	task := polledTask("22222222-2222-4222-8222-222222222222", ActionRefreshStatus, time.Now().Add(time.Hour))
	task.InstallationID = want
	r.Now = time.Now
	if err := r.PollOnce(ctx, []Task{task}); err != nil {
		t.Fatalf("poll after setup = %v", err)
	}
	if list, err := r.ListTasks(ctx); err != nil || len(list) != 1 {
		t.Fatalf("list after setup = %v, %v", list, err)
	}
	// Central still reporting "approved" for a task we hold must not fail the whole refresh.
	task.Status = StatusApproved
	if err := r.PollOnce(ctx, []Task{task}); err != nil {
		t.Fatalf("poll of an already approved task = %v", err)
	}
}
