package central

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

// Task 13 Security finding 4 (async mode): the updater run id is persisted at execution, the
// task stays non-terminal until reconciliation, the updater receives the license payload it
// checks the bundle against, and success is never reported before the swap happened.

type memUpdateStore struct {
	inserted []store.UpdateRun
	updater  map[string]string
	finished map[string]string
}

func (m *memUpdateStore) InsertUpdateRun(_ context.Context, run store.UpdateRun) (store.UpdateRun, error) {
	if run.ID == "" {
		run.ID = "00000000-0000-4000-8000-000000000001"
	}
	m.inserted = append(m.inserted, run)
	return run, nil
}

func (m *memUpdateStore) SetUpdaterRunID(_ context.Context, id, updaterRunID, toVersion string) error {
	if m.updater == nil {
		m.updater = map[string]string{}
	}
	m.updater[id] = updaterRunID + "|" + toVersion
	return nil
}

func (m *memUpdateStore) FinishUpdateRun(_ context.Context, id, status, _, _, _, _ string, _ time.Time) error {
	if m.finished == nil {
		m.finished = map[string]string{}
	}
	m.finished[id] = status
	return nil
}

func TestFinalizeAsyncUpgradeFromUpdaterRecord(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	st := NewMemStore()
	rep := &countingReporter{}
	r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return Policy{} }, &TaskExecutor{}, rep)
	r.Now = func() time.Time { return now }

	id := "66666666-6666-4666-8666-666666666666"
	task := Task{
		TaskID: id, InstallationID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", ActionType: ActionUpgradeOfficial,
		Params: json.RawMessage(`{}`), Status: StatusExecuting, ExpiresAt: now.Add(time.Hour),
		UpdaterRunID: "upd-async-1", ResultMeta: json.RawMessage(`{"update_run_id":"00000000-0000-4000-8000-000000000001"}`),
	}
	if _, _, err := st.UpsertPolledTask(ctx, task, now); err != nil {
		t.Fatal(err)
	}

	// A different updater run id must not finalize this task.
	if ok, err := r.FinalizeAsyncUpgrade(ctx, id, "upd-other", UpdateRunOutcome{Status: "succeeded"}, "0.3.0", ""); err != nil || ok {
		t.Fatalf("foreign run finalized: ok=%v err=%v", ok, err)
	}
	// An empty updater run id is refused outright: there is nothing to bind the record to.
	if _, err := r.FinalizeAsyncUpgrade(ctx, id, "", UpdateRunOutcome{Status: "succeeded"}, "", ""); err == nil {
		t.Fatal("empty updater run id accepted")
	}
	// The matching terminal record finalizes the task and reports it, with the update_run id kept.
	ok, err := r.FinalizeAsyncUpgrade(ctx, id, "upd-async-1", UpdateRunOutcome{Status: "succeeded"}, "0.3.0", "")
	if err != nil || !ok {
		t.Fatalf("finalize = %v, %v", ok, err)
	}
	stored, _ := st.GetTask(ctx, id)
	if stored.Status != StatusSucceeded || stored.ReportedAt == nil {
		t.Fatalf("stored = %+v, want succeeded and reported", stored)
	}
	var meta map[string]string
	if err := json.Unmarshal(stored.ResultMeta, &meta); err != nil {
		t.Fatal(err)
	}
	if meta["update_run_id"] != "00000000-0000-4000-8000-000000000001" || meta["updater_run_id"] != "upd-async-1" || meta["to_version"] != "0.3.0" {
		t.Fatalf("meta = %v", meta)
	}

	// A rollback after migrations ran is manual recovery, never a success or a silent downgrade,
	// and the row keeps the pre-upgrade backup reference.
	id2 := "77777777-7777-4777-8777-777777777777"
	task2 := task
	task2.TaskID, task2.UpdaterRunID = id2, "upd-async-2"
	if _, _, err := st.UpsertPolledTask(ctx, task2, now); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.FinalizeAsyncUpgrade(ctx, id2, "upd-async-2", UpdateRunOutcome{
		Status: "rolled_back", DatabaseMigrated: true, BackupRef: "pre-update-20261215T100000Z.dump",
	}, "0.2.0", "health check failed"); err != nil || !ok {
		t.Fatalf("rollback finalize = %v, %v", ok, err)
	}
	stored2, _ := st.GetTask(ctx, id2)
	if stored2.Status != StatusManualRecovery || !strings.HasPrefix(stored2.ErrorMessage, "health check failed; ") || !strings.Contains(stored2.ErrorMessage, "check the data") {
		t.Fatalf("rolled back task = %+v, want manual_recovery_required with the updater's reason", stored2)
	}
	if stored2.BackupRef != "pre-update-20261215T100000Z.dump" {
		t.Fatalf("backup_ref = %q, want the pre-upgrade dump name", stored2.BackupRef)
	}

	// A restored database needs nothing from the admin, and the task says so.
	id4 := "99999999-9999-4999-8999-999999999999"
	task4 := task
	task4.TaskID, task4.UpdaterRunID = id4, "upd-async-4"
	if _, _, err := st.UpsertPolledTask(ctx, task4, now); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.FinalizeAsyncUpgrade(ctx, id4, "upd-async-4", UpdateRunOutcome{
		Status: "rolled_back", DatabaseMigrated: true, DatabaseRestored: true,
	}, "0.2.0", "health check failed"); err != nil || !ok {
		t.Fatalf("restored finalize = %v, %v", ok, err)
	}
	if got, _ := st.GetTask(ctx, id4); got.Status != StatusFailed || got.ErrorMessage != "health check failed; program and data are back on the previous version; no action needed" {
		t.Fatalf("restored task = %+v", got)
	}

	// A rollback that never migrated is a plain failure: the old binaries and schema still match.
	id3 := "88888888-8888-4888-8888-888888888888"
	task3 := task
	task3.TaskID, task3.UpdaterRunID = id3, "upd-async-3"
	if _, _, err := st.UpsertPolledTask(ctx, task3, now); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.FinalizeAsyncUpgrade(ctx, id3, "upd-async-3", UpdateRunOutcome{Status: "failed"}, "0.2.0", "msi failed"); err != nil || !ok {
		t.Fatalf("failed finalize = %v, %v", ok, err)
	}
	stored3, _ := st.GetTask(ctx, id3)
	if stored3.Status != StatusFailed || stored3.BackupRef != "" {
		t.Fatalf("non-migrating failure = %+v, want failed without a backup reference", stored3)
	}
}

func TestOfficialUpgradeAsyncKeepsTaskNonTerminal(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	// Upgrader returning an accepted-but-unfinished run (async daemon).
	upg := &fakeUpgrader{run: UpgradeRun{ID: "upd-async-1", ToVersion: "0.3.0", Applied: false}}
	st := NewMemStore()
	r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return Policy{} }, &TaskExecutor{Upgrade: upg}, &countingReporter{})
	r.Now = func() time.Time { return now }
	task := Task{
		TaskID: "55555555-5555-4555-8555-555555555555", InstallationID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		ActionType: ActionUpgradeOfficial, Params: json.RawMessage(`{"release_id":"99999999-8888-4777-8666-555555555555"}`),
		Status: StatusPendingApproval, ExpiresAt: now.Add(time.Hour),
	}
	if _, _, err := st.UpsertPolledTask(context.Background(), task, now); err != nil {
		t.Fatal(err)
	}
	if err := r.ApproveAndExecute(context.Background(), task.TaskID, "admin@example.com"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	stored, _ := st.GetTask(context.Background(), task.TaskID)
	if stored.Status != StatusExecuting {
		t.Fatalf("async upgrade status = %s, want executing (never succeeded before the swap)", stored.Status)
	}
	if stored.UpdaterRunID != "upd-async-1" {
		t.Fatalf("updater_run_id = %q, want the async run id", stored.UpdaterRunID)
	}
	// The executing transition was sent (Central must see it), but the task is never
	// reported as finished while the updater still runs: no terminal stamp, no finish time.
	if stored.Status == StatusSucceeded || stored.FinishedAt != nil || stored.ReportedAt != nil {
		t.Fatalf("async upgrade was reported as finished: %+v", stored)
	}
}

// TestOfficialUpgradeSendsLicensePayload drives the real updater.Client against a synthetic
// daemon: the multipart request must carry the license payload and the async flag, and the
// returned run id must be persisted before Apply returns.
func TestOfficialUpgradeSendsLicensePayload(t *testing.T) {
	var gotLicense, gotAsync, gotTrigger string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		gotLicense = r.FormValue("license_payload")
		gotAsync = r.FormValue("async")
		gotTrigger = r.FormValue("trigger")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"status":"running","run":{"id":"upd-http-1","to_version":"0.3.0","status":"running"}}`)
	}))
	defer srv.Close()

	ust := &memUpdateStore{}
	maint := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	payload := &license.Payload{
		FormatVersion: 2, InstanceID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		InstanceKeyFingerprint: strings.Repeat("ab", 32), KeyID: "k1", Seats: 5,
		Edition: "enterprise", Term: "perpetual", IssuedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		MaintenanceUntil: &maint,
	}
	u := &OfficialUpgrade{
		UpdateStore:    ust,
		Updater:        updater.NewClient(srv.URL, "upd-token"),
		Now:            func() time.Time { return time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC) },
		LicensePayload: func(context.Context) (*license.Payload, error) { return payload, nil },
	}
	run, err := u.applyStagedBundle(context.Background(), strings.NewReader("fake-bundle"), "run-local-1", "")
	if err != nil {
		t.Fatalf("apply staged bundle: %v", err)
	}
	if gotAsync != "1" || gotTrigger != "manual" {
		t.Fatalf("async=%q trigger=%q", gotAsync, gotTrigger)
	}
	var sent license.Payload
	if err := json.Unmarshal([]byte(gotLicense), &sent); err != nil {
		t.Fatalf("license payload not forwarded: %q", gotLicense)
	}
	if sent.MaintenanceUntil == nil || !sent.MaintenanceUntil.Equal(maint) || sent.InstanceID != payload.InstanceID {
		t.Fatalf("license payload changed in transit: %s", gotLicense)
	}
	if run.ID != "upd-http-1" || run.Applied {
		t.Fatalf("async run = %+v, want accepted (not applied)", run)
	}
	if got := ust.updater["run-local-1"]; got != "upd-http-1|0.3.0" {
		t.Fatalf("updater run id not persisted at apply time: %q", got)
	}

	// A license read failure refuses before the updater is called.
	called := false
	u2 := &OfficialUpgrade{
		UpdateStore: ust,
		Updater:     updater.NewClient(srv.URL, "upd-token"),
		ApplyFunc: func(context.Context, updater.ApplyParams) (updater.RunRecord, error) {
			called = true
			return updater.RunRecord{}, nil
		},
		LicensePayload: func(context.Context) (*license.Payload, error) { return nil, os.ErrPermission },
	}
	if _, err := u2.applyStagedBundle(context.Background(), strings.NewReader("x"), "run-local-2", ""); err == nil {
		t.Fatal("unreadable license was ignored")
	}
	if called {
		t.Fatal("bundle was sent to the updater without its license")
	}
}
