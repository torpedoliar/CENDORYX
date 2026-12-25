package licenseserver

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// The MDM approves a sync_license task, reports "executing", then repeats "approved" to fetch
// the license. A task that ends without success must leave no license behind, and a package
// (v3) server must never get a v2 license at all.
func runSyncLicenseSuite(t *testing.T, st revokeSetStore, now time.Time) {
	ctx := context.Background()
	authMgr, err := LoadOrInitAuthority(ctx, st, testBox(t), now)
	if err != nil {
		t.Fatal(err)
	}
	issue := Options{Authority: authMgr}.taskLicenseIssuer()

	approved := func(instID string, ttl time.Duration) (RemoteTask, *IssuedLicense) {
		t.Helper()
		inst, err := st.GetInstallation(ctx, instID, now)
		if err != nil {
			t.Fatal(err)
		}
		task, err := st.CreateRemoteTask(ctx, RemoteTask{
			InstallationID: instID, CustomerID: inst.CustomerID, ActionType: TaskActionSyncLicense,
			Params:           []byte(`{"seats":10,"edition":"enterprise","term":"annual","months":12}`),
			RequiresApproval: true, ProposedByLabel: "ops", ExpiresAt: now.Add(ttl),
		}, map[string]any{}, now)
		if err != nil {
			t.Fatalf("CreateRemoteTask: %v", err)
		}
		if _, err := st.PollRemoteTasks(ctx, instID, now); err != nil {
			t.Fatal(err)
		}
		var lic *IssuedLicense
		for _, status := range []string{TaskStatusPendingCustomerApprove, TaskStatusApproved} {
			got, l, err := st.ReportRemoteTask(ctx, taskReport(instID, task.ID, status), now, issue)
			if err != nil {
				t.Fatalf("report %s: %v", status, err)
			}
			task, lic = got, l
		}
		return task, lic
	}
	report := func(task RemoteTask, status string) *IssuedLicense {
		t.Helper()
		_, lic, err := st.ReportRemoteTask(ctx, taskReport(task.InstallationID, task.ID, status), now, issue)
		if err != nil {
			t.Fatalf("report %s: %v", status, err)
		}
		return lic
	}
	wantLicenses := func(step, instID string, n int, state string) {
		t.Helper()
		list, err := st.ListLicenses(ctx, GlobalLicenseFilter{Limit: 500}, now)
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		for _, l := range list.Licenses {
			if l.InstallationID == instID && l.FormatVersion == 2 {
				got++
			}
		}
		inst, err := st.GetInstallation(ctx, instID, now)
		if err != nil || got != n || inst.LicenseState != state {
			t.Fatalf("%s: %d licenses, state %q (%v); want %d, %q", step, got, inst.LicenseState, err, n, state)
		}
	}

	// v2 server: the fetch while executing returns the license issued at approval.
	ok := seedInstallation(t, st, now, "SYNCOK")
	task, first := approved(ok, time.Hour)
	report(task, TaskStatusExecuting)
	again := report(task, TaskStatusApproved)
	if first == nil || again == nil || again.ID != first.ID {
		t.Fatalf("fetch while executing = %+v, want the license issued at approval", again)
	}
	report(task, TaskStatusSucceeded)
	wantLicenses("succeeded", ok, 1, "valid")

	failed := seedInstallation(t, st, now, "SYNCFAIL")
	task, _ = approved(failed, time.Hour)
	report(task, TaskStatusExecuting)
	report(task, TaskStatusFailed)
	wantLicenses("failed", failed, 0, "unlicensed")

	cancelled := seedInstallation(t, st, now, "SYNCCANCEL")
	task, _ = approved(cancelled, time.Hour)
	if got, err := st.CancelRemoteTask(ctx, cancelled, task.ID, "", "ops", now); err != nil || got.LicenseID != "" {
		t.Fatalf("cancel = license %q, %v; want none", got.LicenseID, err)
	}
	wantLicenses("cancelled", cancelled, 0, "unlicensed")

	expired := seedInstallation(t, st, now, "SYNCEXP")
	approved(expired, time.Minute)
	if _, err := st.ListRemoteTasks(ctx, expired, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	wantLicenses("expired", expired, 0, "unlicensed")

	// Packaged after the approval: the leftover goes, the stored state stays the packages'.
	converted := seedInstallation(t, st, now, "SYNCCONV")
	task, _ = approved(converted, time.Hour)
	report(task, TaskStatusExecuting)
	if _, err := st.InsertLicenseSet(ctx, LicenseSetRecord{
		InstallationID: converted, Sequence: 1, KeyID: "k1", FormatVersion: 3, IssuedAt: now,
		SignedFile: []byte(`{}`), SHA256: "x", Reason: "issue",
	}, "", "", now); err != nil {
		t.Fatal(err)
	}
	got, _, err := st.ReportRemoteTask(ctx, taskReport(converted, task.ID, TaskStatusFailed), now, issue)
	if err != nil || got.LicenseID != "" {
		t.Fatalf("failed report = license %q, %v; want none", got.LicenseID, err)
	}
	if state := storedLicenseState(t, st, converted); state != "valid" {
		t.Fatalf("stored state on a package server = %q, want the untouched valid", state)
	}

	// Package server: approval issues nothing, so nothing can cover its packages.
	v3, _ := revokeFixture(t, st, now, "SYNCV3")
	_, lic := approved(v3, time.Hour)
	if lic != nil {
		t.Fatalf("package server got a v2 license: %+v", lic)
	}
	wantLicenses("package server", v3, 1, "valid")
}

// storedLicenseState reads the column itself; GetInstallation derives it from the set on v3.
func storedLicenseState(t *testing.T, st revokeSetStore, instID string) (state string) {
	t.Helper()
	switch s := st.(type) {
	case *MemStore:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.installations[instID].LicenseState
	case *PGStore:
		if err := s.pool.QueryRow(context.Background(), `SELECT license_state FROM license_installation WHERE id = $1::uuid`, instID).Scan(&state); err != nil {
			t.Fatal(err)
		}
	}
	return state
}

func taskReport(instID, taskID, status string) TaskReportRequest {
	return TaskReportRequest{TaskReportPayload: TaskReportPayload{InstanceID: instID, TaskID: taskID, Status: status}}
}

func TestSyncLicenseTaskMem(t *testing.T) {
	runSyncLicenseSuite(t, NewMemStore(), time.Now().UTC().Truncate(time.Second))
}

func TestSyncLicenseTaskPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	runSyncLicenseSuite(t, NewPGStore(pool), time.Now().UTC().Truncate(time.Second))
}

func TestSyncLicenseRefusedForPackageServer(t *testing.T) {
	f := newGuardFixture(t, true)
	r := f.h.do(http.MethodPost, "/v1/installations/"+f.instID+"/tasks", map[string]any{
		"action_type": "sync_license",
		"params":      map[string]any{"seats": 10, "edition": "enterprise", "term": "annual", "months": 12},
	}, f.cookie)
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "license_is_packaged") {
		t.Fatalf("propose sync_license = %d %s", r.Code, r.Body.String())
	}
}
