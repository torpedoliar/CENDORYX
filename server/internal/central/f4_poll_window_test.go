package central

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

// Task 13 Security finding 1: the maintenance window Central stores on a proposal must reach
// the runner through the poll, or an upgrade could run outside the window the operator chose.

func TestChannelPollCarriesMaintenanceWindow(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	winStart := now.Add(30 * time.Minute)
	winEnd := now.Add(90 * time.Minute)
	expires := now.Add(2 * time.Hour)

	// The stubbed poll response carries the window exactly as the License Server serializes it.
	polled := licenseserver.RemoteTask{
		ID: "11111111-1111-4111-8111-111111111111", InstallationID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		ActionType: ActionUpgradeOfficial, Status: licenseserver.TaskStatusDelivered,
		Params:    json.RawMessage(`{"release_id":"99999999-8888-4777-8666-555555555555"}`),
		ExpiresAt: expires, WindowStart: &winStart, WindowEnd: &winEnd,
	}
	raw, err := json.Marshal(polled)
	if err != nil {
		t.Fatal(err)
	}
	var roundTripped licenseserver.RemoteTask
	if err := json.Unmarshal(raw, &roundTripped); err != nil {
		t.Fatal(err)
	}
	if roundTripped.WindowStart == nil || !roundTripped.WindowStart.Equal(winStart) {
		t.Fatalf("fixture window did not round-trip: %s", raw)
	}

	key, _ := secretbox.NewKey()
	box, _ := secretbox.New(key)
	st := licenseserver.NewMemStore()
	auth, err := licenseserver.LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req licenseserver.TaskPollRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		resp := licenseserver.TaskPollResponse{Tasks: []licenseserver.RemoteTask{polled}, PolledAt: now}
		if err := auth.SignTaskPollResponse(req, &resp); err != nil {
			http.Error(w, "sign", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)

	pub, priv, err := genInstKey()
	if err != nil {
		t.Fatal(err)
	}
	id := identity.Identity{ID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", PublicKey: pub, PrivateKey: priv, Fingerprint: instFingerprint(pub)}
	channel := &Channel{
		ServerURL: func(context.Context) string { return srv.URL },
		Identity:  func() identity.Identity { return id },
		Ring:      auth.KeyRing(),
		Now:       func() time.Time { return now },
	}
	tasks, err := channel.Poll(ctx)
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("tasks = %d", len(tasks))
	}
	got := tasks[0]
	if got.WindowStart == nil || !got.WindowStart.Equal(winStart) {
		t.Fatalf("window_start = %v, want %v", got.WindowStart, winStart)
	}
	if got.WindowEnd == nil || !got.WindowEnd.Equal(winEnd) {
		t.Fatalf("window_end = %v, want %v", got.WindowEnd, winEnd)
	}
	if !got.ExpiresAt.Equal(expires) {
		t.Fatalf("expires_at = %v", got.ExpiresAt)
	}
}

// The converted window is enforced by the runner: a polled upgrade before its window is not
// executed, and the stored row keeps the window so a later approval is judged against it.
func TestPolledUpgradeWindowIsEnforcedByRunner(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	st := NewMemStore()
	upg := &fakeUpgrader{}
	r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return Policy{} }, &TaskExecutor{Upgrade: upg}, nil)
	r.Now = func() time.Time { return now }

	start := now.Add(30 * time.Minute)
	end := now.Add(90 * time.Minute)
	task := Task{
		TaskID: "22222222-2222-4222-8222-222222222222", InstallationID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		ActionType: ActionUpgradeOfficial, Params: json.RawMessage(`{"release_id":"99999999-8888-4777-8666-555555555555"}`),
		Status: StatusDelivered, ExpiresAt: now.Add(2 * time.Hour), WindowStart: &start, WindowEnd: &end,
	}
	if err := r.PollOnce(context.Background(), []Task{task}); err != nil {
		t.Fatal(err)
	}
	stored, _ := st.GetTask(context.Background(), task.TaskID)
	// Before the window: the task is not due, so it expires rather than running early.
	if stored.Status != StatusExpired {
		t.Fatalf("before-window status = %s, want expired", stored.Status)
	}
	if upg.applied != 0 || upg.recorded != 0 {
		t.Fatal("task executed before its window")
	}
}

var _ = errors.Is
var _ = license.KeyRing{}
