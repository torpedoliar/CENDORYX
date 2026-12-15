package central

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

// Task 12 Security follow-up: the report sent to Central must carry the sanitized result
// metadata and a safe summary, never a raw error or a path; Central must reject wrong-typed or
// path-shaped values; and the executed audit must fire exactly once.

func TestBackupResultMetaNormalizesPathsAndEmptyBasename(t *testing.T) {
	finished := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	sep := string(rune(92))

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"windows path", "C:" + sep + "srv" + sep + "backups" + sep + "b.tar.gz", "b.tar.gz"},
		{"unix path", "/var/backups/b.tar.gz", "b.tar.gz"},
		{"already basename", "b.tar.gz", "b.tar.gz"},
		{"empty stays empty", "", ""},
		{"trailing separator", "C:" + sep + "srv" + sep + "backups" + sep, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			meta := BackupResultMeta(BackupRunResult{ID: "x", Status: "succeeded", FileName: tc.in, FinishedAt: &finished})
			var payload map[string]any
			if err := json.Unmarshal(meta, &payload); err != nil {
				t.Fatal(err)
			}
			if got, _ := payload["file_name"].(string); got != tc.want {
				t.Fatalf("file_name = %q, want %q", got, tc.want)
			}
		})
	}
}

// recordingCentral is a synthetic report endpoint that captures the exact payload the MDM sent
// and answers with an authority-signed acknowledgement.
type recordingCentral struct {
	mu       sync.Mutex
	payloads []licenseserver.TaskReportPayload
	server   *httptest.Server
}

func newRecordingCentral(t *testing.T) (*recordingCentral, license.KeyRing) {
	t.Helper()
	key, _ := secretbox.NewKey()
	box, _ := secretbox.New(key)
	st := licenseserver.NewMemStore()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	auth, err := licenseserver.LoadOrInitAuthority(context.Background(), st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	rc := &recordingCentral{}
	rc.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req licenseserver.TaskReportRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		rc.mu.Lock()
		rc.payloads = append(rc.payloads, req.TaskReportPayload)
		rc.mu.Unlock()
		resp := licenseserver.TaskReportResponse{
			Task:       licenseserver.RemoteTask{ID: req.TaskID, Status: req.Status},
			ReportedAt: now,
		}
		if err := auth.SignTaskReportResponse(req, &resp); err != nil {
			http.Error(w, "sign", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(rc.server.Close)
	return rc, auth.KeyRing()
}

func TestChannelReportForwardsSanitizedMetaAndSummaryOnly(t *testing.T) {
	rc, ring := newRecordingCentral(t)
	pub, priv, err := genInstKey()
	if err != nil {
		t.Fatal(err)
	}
	id := identity.Identity{ID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", PublicKey: pub, PrivateKey: priv, Fingerprint: instFingerprint(pub)}
	channel := &Channel{
		ServerURL: func(context.Context) string { return rc.server.URL },
		Identity:  func() identity.Identity { return id },
		Ring:      ring,
	}

	finished := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	task := Task{
		TaskID: "11111111-1111-4111-8111-111111111111", Status: StatusSucceeded,
		ResultMeta: BackupResultMeta(BackupRunResult{
			ID: "88888888-8888-4888-8888-888888888888", Status: "succeeded",
			FileName: "/var/backups/cendoryx-manual.tar.gz", SizeBytes: 2048,
			SHA256: strings.Repeat("ab", 32), FinishedAt: &finished,
		}),
		ResultSummary: "local backup succeeded",
		// A raw error that must never be forwarded.
		ErrorMessage: "pg_dump failed: /var/backups/cendoryx-manual.tar.gz open EACCES",
	}
	if err := channel.Report(context.Background(), task); err != nil {
		t.Fatalf("report: %v", err)
	}
	rc.mu.Lock()
	sent := rc.payloads
	rc.mu.Unlock()
	if len(sent) != 1 {
		t.Fatalf("payloads = %d", len(sent))
	}
	raw, _ := json.Marshal(sent[0])
	body := string(raw)
	for _, forbidden := range []string{"/var/backups", "EACCES", "pg_dump failed"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("report leaked %q: %s", forbidden, body)
		}
	}
	if !strings.Contains(body, "cendoryx-manual.tar.gz") {
		t.Fatalf("report missing sanitized basename: %s", body)
	}
	var meta map[string]any
	if err := json.Unmarshal(sent[0].Meta, &meta); err != nil {
		t.Fatalf("meta not an object: %v (%s)", err, sent[0].Meta)
	}
	if _, ok := meta["file_name"]; !ok {
		t.Fatalf("meta missing file_name: %s", sent[0].Meta)
	}
	if sent[0].Summary != "local backup succeeded" {
		t.Fatalf("summary = %q", sent[0].Summary)
	}
}

func TestChannelReportDropsNonAllowlistedMeta(t *testing.T) {
	rc, ring := newRecordingCentral(t)
	pub, priv, _ := genInstKey()
	id := identity.Identity{ID: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", PublicKey: pub, PrivateKey: priv, Fingerprint: instFingerprint(pub)}
	channel := &Channel{
		ServerURL: func(context.Context) string { return rc.server.URL },
		Identity:  func() identity.Identity { return id },
		Ring:      ring,
	}
	task := Task{
		TaskID: "22222222-2222-4222-8222-222222222222", Status: StatusSucceeded,
		ResultMeta: json.RawMessage(`{"path":"/var/backups/x","contents":"dump","status":"succeeded"}`),
	}
	if err := channel.Report(context.Background(), task); err != nil {
		t.Fatalf("report: %v", err)
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	raw, _ := json.Marshal(rc.payloads[0])
	body := string(raw)
	for _, forbidden := range []string{"/var/backups", "contents", "dump"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("non-allowlisted meta leaked %q: %s", forbidden, body)
		}
	}
	if !strings.Contains(body, `\"status\":\"succeeded\"`) && !strings.Contains(body, `"status":"succeeded"`) {
		t.Fatalf("allowed status field was dropped: %s", body)
	}
}

// Task 13 Security finding 3: the narrow upgrade metadata (update_run_id, updater_run_id,
// to_version) must survive the Channel end to end with typed validation, not be stripped.

func TestChannelReportForwardsUpgradeMeta(t *testing.T) {
	rc, ring := newRecordingCentral(t)
	pub, priv, _ := genInstKey()
	id := identity.Identity{ID: "dddddddd-dddd-4ddd-8ddd-dddddddddddd", PublicKey: pub, PrivateKey: priv, Fingerprint: instFingerprint(pub)}
	channel := &Channel{
		ServerURL: func(context.Context) string { return rc.server.URL },
		Identity:  func() identity.Identity { return id },
		Ring:      ring,
	}
	updateRunID := "33333333-3333-4333-8333-333333333333"
	task := Task{
		TaskID: "44444444-4444-4444-8444-444444444444", Status: StatusSucceeded,
		ResultMeta: json.RawMessage(`{"update_run_id":"` + updateRunID + `","updater_run_id":"upd-7","to_version":"0.3.0","path":"/srv/x"}`),
	}
	if err := channel.Report(context.Background(), task); err != nil {
		t.Fatalf("report: %v", err)
	}
	rc.mu.Lock()
	sent := rc.payloads[0]
	rc.mu.Unlock()
	var meta map[string]any
	if err := json.Unmarshal(sent.Meta, &meta); err != nil {
		t.Fatalf("meta not an object: %v (%s)", err, sent.Meta)
	}
	if meta["update_run_id"] != updateRunID || meta["updater_run_id"] != "upd-7" || meta["to_version"] != "0.3.0" {
		t.Fatalf("upgrade meta was dropped or changed: %s", sent.Meta)
	}
	if _, ok := meta["path"]; ok {
		t.Fatalf("non-allowlisted key forwarded: %s", sent.Meta)
	}
}

func TestNoDuplicateExecutedAudit(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	st := NewMemStore()
	var mu sync.Mutex
	var outcomes []string
	ex := &TaskExecutor{Backup: &countingBackup{}} // executor also has its own audit hook set below
	ex.Audit = func(_ context.Context, _, _, outcome, _, _ string) {
		mu.Lock()
		defer mu.Unlock()
		outcomes = append(outcomes, "executor:"+outcome)
	}
	r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return Policy{} }, ex, nil)
	r.Now = func() time.Time { return now }
	r.Audit = func(_ context.Context, outcome string, _ Task) {
		mu.Lock()
		defer mu.Unlock()
		outcomes = append(outcomes, "runner:"+outcome)
	}
	task := Task{
		TaskID: "33333333-3333-4333-8333-333333333333", InstallationID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		ActionType: ActionBackupLocal, Params: json.RawMessage(`{}`), Status: StatusPendingApproval,
		ExpiresAt: now.Add(time.Hour),
	}
	if _, _, err := st.UpsertPolledTask(ctx, task, now); err != nil {
		t.Fatal(err)
	}
	if err := r.ApproveAndExecute(ctx, task.TaskID, "owner@example.com"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	executed := 0
	for _, o := range outcomes {
		if strings.HasSuffix(o, ":executed") {
			executed++
		}
	}
	if executed != 1 {
		t.Fatalf("executed audit fired %d times (%v), want exactly once", executed, outcomes)
	}
}

type countingBackup struct{ calls int }

func (c *countingBackup) RunNow(context.Context, string, string) (BackupRunResult, error) {
	c.calls++
	return BackupRunResult{ID: "88888888-8888-4888-8888-888888888888", Status: "succeeded"}, nil
}

func genInstKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

func instFingerprint(pub ed25519.PublicKey) string {
	return identity.Fingerprint(pub)
}
