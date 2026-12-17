package licenseserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// capturedCheckIns records every signed payload the lifecycle sends, and answers with a
// signed check-in response built from the harness authority.
type capturedCheckIns struct {
	mu       sync.Mutex
	requests []CheckInRequest
	srv      *httptest.Server
}

func newCapturedCheckIns(t *testing.T, authority *Authority) *capturedCheckIns {
	t.Helper()
	return newCapturedCheckInsAfter(t, authority, nil)
}

// newCapturedCheckInsAfter also runs a hook when a check-in arrives, so a test can prove the
// outbound request survived a health deadline.
func newCapturedCheckInsAfter(t *testing.T, authority *Authority, onRequest func()) *capturedCheckIns {
	t.Helper()
	c := &capturedCheckIns{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if onRequest != nil {
			onRequest()
		}
		var req CheckInRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		c.mu.Lock()
		c.requests = append(c.requests, req)
		c.mu.Unlock()
		// check() requires either a license or an explicit revocation in the reply.
		resp := CheckInResponse{Status: "ok", CheckedInAt: time.Now().UTC(), Revoked: true}
		if err := authority.signCheckInResponse(req, &resp); err != nil {
			http.Error(w, "sign", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *capturedCheckIns) last(t *testing.T) CheckInRequest {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.requests) == 0 {
		t.Fatal("no check-in captured")
	}
	return c.requests[len(c.requests)-1]
}

// TestLifecycleCheckSendsHealthMetadataOnly proves the MDM side of the Task 6 contract: the
// lifecycle asks its local health source for a report, the payload carries exactly the
// allowlisted fields, and the checksum is normalized so a casing change cannot look like a
// state change on the console.
func TestLifecycleCheckSendsHealthMetadataOnly(t *testing.T) {
	h := newTestHarness(t)
	instPub, instPriv, fp := newInstKeys(t)
	instID := identity.Identity{
		ID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", PublicKey: instPub, PrivateKey: instPriv, Fingerprint: fp,
	}
	holder := new(identity.Holder)
	holder.Set(instID)

	capture := newCapturedCheckIns(t, h.authority)
	const upperSHA = "ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789"

	db := &fakeLifecycleDB{settings: map[string][]byte{}}
	lc := &Lifecycle{
		DB: db, Identity: holder, Ring: h.authority.KeyRing(), Version: "0.2.7-test",
		LastHealthFunc: func(context.Context) *ReportedHealth {
			return &ReportedHealth{
				DatabaseOK:         true,
				DiskFreeBytes:      123456789,
				CertificatesOK:     true,
				UpdaterReachable:   false,
				LastBackupStatus:   " Succeeded ",
				LastBackupSizeByte: 2048,
				LastBackupSHA256:   upperSHA,
				LastBackupAt:       "2026-12-14T09:00:00Z",
			}
		},
	}

	if _, err := lc.check(context.Background(), Connection{URL: capture.srv.URL}, store.SettingsAudit{}, time.Now().UTC()); err != nil {
		t.Fatalf("check: %v", err)
	}
	got := capture.last(t)
	if got.Health == nil {
		t.Fatal("check-in payload missing health")
	}
	if !got.Health.DatabaseOK || got.Health.DiskFreeBytes != 123456789 || !got.Health.CertificatesOK || got.Health.UpdaterReachable {
		t.Fatalf("health flags changed in transit: %+v", got.Health)
	}
	if got.Health.LastBackupStatus != "succeeded" {
		t.Fatalf("backup status = %q, want normalized succeeded", got.Health.LastBackupStatus)
	}
	if got.Health.LastBackupSHA256 != strings.ToLower(upperSHA) {
		t.Fatalf("checksum = %q, want lowercase hex", got.Health.LastBackupSHA256)
	}
	if got.Health.LastBackupSizeByte != 2048 || got.Health.LastBackupAt != "2026-12-14T09:00:00Z" {
		t.Fatalf("backup metadata = %+v", got.Health)
	}
}

// TestLifecycleCheckHealthPayloadCarriesNoSensitiveFields walks the serialized payload and
// fails if anything outside the allowlist (path, file name, contents, error, device/user
// identity) appears, including values the local health source might hand over by mistake.
func TestLifecycleCheckHealthPayloadCarriesNoSensitiveFields(t *testing.T) {
	h := newTestHarness(t)
	instPub, instPriv, fp := newInstKeys(t)
	holder := new(identity.Holder)
	holder.Set(identity.Identity{
		ID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", PublicKey: instPub, PrivateKey: instPriv, Fingerprint: fp,
	})
	capture := newCapturedCheckIns(t, h.authority)

	lc := &Lifecycle{
		DB: &fakeLifecycleDB{settings: map[string][]byte{}}, Identity: holder, Version: "0.2.7-test",
		Ring: h.authority.KeyRing(),
		LastHealthFunc: func(context.Context) *ReportedHealth {
			return &ReportedHealth{
				DatabaseOK:         true,
				DiskFreeBytes:      1 << 30,
				CertificatesOK:     true,
				UpdaterReachable:   true,
				LastBackupStatus:   "failed",
				LastBackupSizeByte: 10,
				// A malformed checksum must be dropped, not shipped.
				LastBackupSHA256: "not-a-hash",
				LastBackupAt:     "2026-12-14T09:00:00Z",
			}
		},
	}
	if _, err := lc.check(context.Background(), Connection{URL: capture.srv.URL}, store.SettingsAudit{}, time.Now().UTC()); err != nil {
		t.Fatalf("check: %v", err)
	}
	raw, err := json.Marshal(capture.last(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		`"last_backup_file"`, `"backup_path"`, `"backup_contents"`, `"path"`,
		`"credentials"`, `"devices"`, `"users"`, `"error"`, `"password"`, "/backups/", ".dump",
	} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("outbound payload leaked %s: %s", forbidden, raw)
		}
	}
	// An invalid checksum is dropped rather than sent.
	if strings.Contains(string(raw), "not-a-hash") {
		t.Fatalf("outbound payload kept an invalid checksum: %s", raw)
	}
}

// TestLifecycleCheckWithoutHealthStaysCompatible proves a lifecycle with no local health
// source still sends the legacy payload, unchanged.
func TestLifecycleCheckWithoutHealthStaysCompatible(t *testing.T) {
	h := newTestHarness(t)
	instPub, instPriv, fp := newInstKeys(t)
	holder := new(identity.Holder)
	holder.Set(identity.Identity{
		ID: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", PublicKey: instPub, PrivateKey: instPriv, Fingerprint: fp,
	})
	capture := newCapturedCheckIns(t, h.authority)
	lc := &Lifecycle{DB: &fakeLifecycleDB{settings: map[string][]byte{}}, Identity: holder, Version: "0.2.7-test", Ring: h.authority.KeyRing()}
	if _, err := lc.check(context.Background(), Connection{URL: capture.srv.URL}, store.SettingsAudit{}, time.Now().UTC()); err != nil {
		t.Fatalf("check: %v", err)
	}
	if got := capture.last(t); got.Health != nil {
		t.Fatalf("legacy check-in must omit health, got %+v", got.Health)
	}
}

// TestSanitizeReportedHealthNormalizesAndDrops pins the helper rules directly.
func TestSanitizeReportedHealthNormalizesAndDrops(t *testing.T) {
	if sanitizeReportedHealth(nil) != nil {
		t.Fatal("nil health must stay nil")
	}
	cases := []struct {
		name string
		in   ReportedHealth
		want *ReportedHealth
	}{
		{
			name: "lowercases status and checksum",
			in: ReportedHealth{
				LastBackupStatus: "SUCCEEDED",
				LastBackupSHA256: strings.Repeat("A", 64),
			},
			want: &ReportedHealth{LastBackupStatus: "succeeded", LastBackupSHA256: strings.Repeat("a", 64)},
		},
		{
			name: "clamps negative counters and omits orphan fields",
			in:   ReportedHealth{DiskFreeBytes: -5, LastBackupSizeByte: -9, LastBackupSHA256: strings.Repeat("a", 64)},
			want: &ReportedHealth{},
		},
		{
			name: "drops invalid checksum",
			in:   ReportedHealth{LastBackupStatus: "failed", LastBackupSHA256: "zzz"},
			want: &ReportedHealth{LastBackupStatus: "failed"},
		},
		{
			name: "drops invalid timestamp",
			in:   ReportedHealth{LastBackupStatus: "failed", LastBackupAt: "yesterday"},
			want: &ReportedHealth{LastBackupStatus: "failed"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sanitizeReportedHealth(&tc.in)
			if got == nil {
				t.Fatalf("sanitized health = nil, want %+v", tc.want)
			}
			if got.LastBackupStatus != tc.want.LastBackupStatus || got.LastBackupSHA256 != tc.want.LastBackupSHA256 {
				t.Fatalf("sanitized = %+v, want %+v", got, tc.want)
			}
			if got.LastBackupSizeByte != tc.want.LastBackupSizeByte || got.DiskFreeBytes != tc.want.DiskFreeBytes {
				t.Fatalf("sanitized counters = %+v, want %+v", got, tc.want)
			}
			if err := got.Validate(); err != nil {
				t.Fatalf("sanitized health fails Validate: %v", err)
			}
		})
	}
	_ = license.KeyRing{}
}

// TestSanitizeReportedHealthKeepsMetricsOnUnknownBackupStatus is the reviewer regression: a
// backup status this build does not know must blank only the backup block, never the
// database/disk/certificate/updater facts.
func TestSanitizeReportedHealthKeepsMetricsOnUnknownBackupStatus(t *testing.T) {
	in := ReportedHealth{
		DatabaseOK:         true,
		DiskFreeBytes:      4096,
		CertificatesOK:     true,
		UpdaterReachable:   true,
		LastBackupStatus:   "quarantined",
		LastBackupSizeByte: 99,
		LastBackupSHA256:   strings.Repeat("a", 64),
		LastBackupAt:       "2026-12-14T09:00:00Z",
	}
	got := sanitizeReportedHealth(&in)
	if got == nil {
		t.Fatal("unknown backup status erased the whole report")
	}
	if !got.DatabaseOK || got.DiskFreeBytes != 4096 || !got.CertificatesOK || !got.UpdaterReachable {
		t.Fatalf("non-backup health was lost: %+v", got)
	}
	if got.LastBackupStatus != "" || got.LastBackupSizeByte != 0 || got.LastBackupSHA256 != "" || got.LastBackupAt != "" {
		t.Fatalf("unknown status must blank the backup block: %+v", got)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("sanitized health fails Validate: %v", err)
	}
}

// TestSanitizeReportedHealthValidatesChecksumAndTimestampIndependently proves one malformed
// backup field cannot erase its valid sibling.
func TestSanitizeReportedHealthValidatesChecksumAndTimestampIndependently(t *testing.T) {
	const at = "2026-12-14T09:00:00Z"
	const sha = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	badChecksum := ReportedHealth{DatabaseOK: true, LastBackupStatus: "failed", LastBackupSHA256: "zzz", LastBackupAt: at}
	got := sanitizeReportedHealth(&badChecksum)
	if got == nil || got.LastBackupSHA256 != "" || got.LastBackupAt != at {
		t.Fatalf("invalid checksum erased the valid timestamp: %+v", got)
	}
	if !got.DatabaseOK || got.LastBackupStatus != "failed" {
		t.Fatalf("invalid checksum erased other metrics: %+v", got)
	}

	badTimestamp := ReportedHealth{DatabaseOK: true, LastBackupStatus: "failed", LastBackupSHA256: sha, LastBackupAt: "yesterday"}
	got = sanitizeReportedHealth(&badTimestamp)
	if got == nil || got.LastBackupAt != "" || got.LastBackupSHA256 != sha {
		t.Fatalf("invalid timestamp erased the valid checksum: %+v", got)
	}
	if got.LastBackupStatus != "failed" || !got.DatabaseOK {
		t.Fatalf("invalid timestamp erased other metrics: %+v", got)
	}
}

// TestLifecycleCheckBoundsUnresponsiveHealthCollection proves a stuck local dependency cannot
// hold the check-in hostage, and the outbound request still uses the parent context.
func TestLifecycleCheckBoundsUnresponsiveHealthCollection(t *testing.T) {
	h := newTestHarness(t)
	instPub, instPriv, fp := newInstKeys(t)
	holder := new(identity.Holder)
	holder.Set(identity.Identity{
		ID: "dddddddd-dddd-4ddd-8ddd-dddddddddddd", PublicKey: instPub, PrivateKey: instPriv, Fingerprint: fp,
	})
	capture := newCapturedCheckIns(t, h.authority)

	var sawDeadline bool
	lc := &Lifecycle{
		DB: &fakeLifecycleDB{settings: map[string][]byte{}}, Identity: holder, Version: "0.2.7-test",
		Ring: h.authority.KeyRing(),
		// A dependency that only answers when its context is cancelled/timed out.
		HealthTimeout: 120 * time.Millisecond,
		LastHealthFunc: func(c context.Context) *ReportedHealth {
			_, sawDeadline = c.Deadline()
			<-c.Done()
			// The naive implementation would hand this partial, invented report to the server.
			return &ReportedHealth{DatabaseOK: false, DiskFreeBytes: 1}
		},
	}
	start := time.Now()
	if _, err := lc.check(context.Background(), Connection{URL: capture.srv.URL}, store.SettingsAudit{}, time.Now().UTC()); err != nil {
		t.Fatalf("check with unresponsive health dependency: %v", err)
	}
	elapsed := time.Since(start)
	if !sawDeadline {
		t.Fatal("health collection did not receive a bounded context")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("check-in took %v, budget not enforced", elapsed)
	}
	// Reaching the server at all proves the network call did not inherit the expired child.
	got := capture.last(t)
	if got.Health != nil {
		t.Fatalf("timed-out collection must not ship invented metrics: %+v", got.Health)
	}
	if got.Timestamp == "" {
		t.Fatal("check-in payload lost its timestamp")
	}
}

// TestLifecycleCheckDoesNotUseChildContextForCheckIn pins the context split: a health budget
// that expires mid-collection must not cancel the outbound check-in itself.
func TestLifecycleCheckDoesNotUseChildContextForCheckIn(t *testing.T) {
	h := newTestHarness(t)
	instPub, instPriv, fp := newInstKeys(t)
	holder := new(identity.Holder)
	holder.Set(identity.Identity{
		ID: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", PublicKey: instPub, PrivateKey: instPriv, Fingerprint: fp,
	})
	var parentAlive bool
	capture := newCapturedCheckInsAfter(t, h.authority, func() { parentAlive = true })
	lc := &Lifecycle{
		DB: &fakeLifecycleDB{settings: map[string][]byte{}}, Identity: holder, Version: "0.2.7-test",
		Ring: h.authority.KeyRing(), HealthTimeout: 80 * time.Millisecond,
		LastHealthFunc: func(c context.Context) *ReportedHealth {
			<-c.Done()
			return nil
		},
	}
	if _, err := lc.check(context.Background(), Connection{URL: capture.srv.URL}, store.SettingsAudit{}, time.Now().UTC()); err != nil {
		t.Fatalf("check: %v", err)
	}
	if !parentAlive {
		t.Fatal("check-in never reached the server")
	}
}

// TestHealthReportFromLocalMetricsDropsBackupDetails proves the local-to-payload adapter keeps
// only the allowed backup fields: the file name, destination path, trigger and raw error
// message in the backup row must never become part of the report.
func TestHealthReportFromLocalMetricsDropsBackupDetails(t *testing.T) {
	finished := time.Date(2026, 12, 14, 9, 5, 0, 0, time.UTC)
	run := &store.BackupRun{
		ID:           "11111111-1111-4111-8111-111111111111",
		Trigger:      "scheduled",
		Status:       "FAILED",
		StartedAt:    finished.Add(-2 * time.Minute),
		FinishedAt:   &finished,
		Destination:  `D:\Cendoryx\data\backups`,
		FileName:     "Cendoryx-full-2026-12-14.dump",
		SizeBytes:    4096,
		SHA256:       strings.Repeat("AB", 32),
		ErrorMessage: "pg_dump: connection to server at 10.0.0.5 failed: password authentication failed",
		TriggeredBy:  "operator:hr@example.com",
	}
	got := HealthReportFromLocalMetrics(true, 1<<30, true, false, run)
	if got == nil {
		t.Fatal("report = nil")
	}
	if got.LastBackupStatus != "failed" || got.LastBackupSizeByte != 4096 {
		t.Fatalf("backup summary = %+v", got)
	}
	if got.LastBackupSHA256 != strings.ToLower(run.SHA256) {
		t.Fatalf("checksum = %q, want lowercase", got.LastBackupSHA256)
	}
	if got.LastBackupAt != "2026-12-14T09:05:00Z" {
		t.Fatalf("last_backup_at = %q, want finish time", got.LastBackupAt)
	}
	raw, _ := json.Marshal(got)
	for _, forbidden := range []string{run.FileName, run.Destination, run.ErrorMessage, run.TriggeredBy, "Cendoryx-full", ".dump", "10.0.0.5"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("report leaked %q: %s", forbidden, raw)
		}
	}

	// A running backup without finish time falls back to the start time.
	running := &store.BackupRun{Status: "running", StartedAt: finished, SizeBytes: 0}
	got = HealthReportFromLocalMetrics(false, 0, true, true, running)
	if got.LastBackupStatus != "running" || got.LastBackupAt != "2026-12-14T09:05:00Z" {
		t.Fatalf("running report = %+v", got)
	}
	// No backup row at all still reports database/disk/certificate/updater facts.
	got = HealthReportFromLocalMetrics(true, 512, true, true, nil)
	if got == nil || got.LastBackupStatus != "" || got.DiskFreeBytes != 512 {
		t.Fatalf("bare report = %+v", got)
	}
}
