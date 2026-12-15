package licenseserver

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Task 12 Central-side rule: a report's metadata may only carry the narrow backup allowlist.
// Path-, archive- and dump-shaped fields are refused so installation internals never reach the
// console.
func TestTaskReportMetadataAllowlist(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	_, instID, fp, priv := newRegistrationThroughAPIWithCookie(t, h, "Backup Meta Cust", op)

	// A refresh_status task is enough to exercise the meta gate; the reports below never apply.
	rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{"action_type": "refresh_status"}, op)
	var task RemoteTask
	if err := json.Unmarshal(rec.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}

	report := func(meta map[string]any) int {
		raw, _ := json.Marshal(meta)
		req, err := SignTaskReport(TaskReportPayload{
			InstanceID: instID, KeyFingerprint: fp, TaskID: task.ID, Status: TaskStatusDelivered,
			Meta: raw, Timestamp: h.now.Format(time.RFC3339),
		}, priv)
		if err != nil {
			t.Fatal(err)
		}
		return h.do(http.MethodPost, "/v1/installations/tasks/"+task.ID+"/report", req, nil).Code
	}

	// Allowed set passes the gate (and then the normal state machine decides the rest).
	allowed := map[string]any{
		"backup_run_id": "88888888-8888-4888-8888-888888888888",
		"status":        "succeeded",
		"file_name":     "cendoryx-manual-20261215T100000Z.tar.gz",
		"size_bytes":    2048,
		"sha256":        strings.Repeat("cd", 32),
		"finished_at":   "2026-12-15T10:05:00Z",
	}
	if code := report(allowed); code != http.StatusOK {
		t.Fatalf("allowed meta = %d, want 200", code)
	}

	// Forbidden keys are refused with 400, whichever shape they take.
	for i, key := range []string{"path", "destination", "archive_bytes", "contents", "dump_sql", "file_path", "error_detail"} {
		meta := map[string]any{"status": "succeeded", key: "x"}
		code := report(meta)
		if code != http.StatusBadRequest {
			t.Fatalf("forbidden key %q (#%d) = %d, want 400", key, i, code)
		}
	}

	// A non-object payload is refused too.
	bad := []byte(`["path","x"]`)
	req, _ := SignTaskReport(TaskReportPayload{
		InstanceID: instID, KeyFingerprint: fp, TaskID: task.ID, Status: TaskStatusDelivered,
		Meta: bad, Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if code := h.do(http.MethodPost, "/v1/installations/tasks/"+task.ID+"/report", req, nil).Code; code != http.StatusBadRequest {
		t.Fatalf("non-object meta = %d, want 400", code)
	}
	_ = ed25519.PublicKeySize
}

// TestTaskReportMetadataTypeValidation covers the per-key type and format checks: a wrong
// scalar type, a nested object, a path-shaped file name, a malformed hash/timestamp or an
// unknown status is refused, not coerced.
func TestTaskReportMetadataTypeValidation(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	_, instID, fp, priv := newRegistrationThroughAPIWithCookie(t, h, "Meta Type Cust", op)
	rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/tasks", map[string]any{"action_type": "refresh_status"}, op)
	var task RemoteTask
	if err := json.Unmarshal(rec.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	post := func(metaJSON string) int {
		req, err := SignTaskReport(TaskReportPayload{
			InstanceID: instID, KeyFingerprint: fp, TaskID: task.ID, Status: TaskStatusDelivered,
			Meta: []byte(metaJSON), Timestamp: h.now.Format(time.RFC3339),
		}, priv)
		if err != nil {
			t.Fatal(err)
		}
		return h.do(http.MethodPost, "/v1/installations/tasks/"+task.ID+"/report", req, nil).Code
	}
	sep := string(rune(92))
	// Build the JSON with an escaped backslash so the payload itself is valid JSON.
	pathName := `{"file_name":"C:` + sep + sep + `var` + sep + sep + `b.tar.gz"}`
	bad := []string{
		`{"status":123}`,
		`{"status":"unknown_state"}`,
		`{"status":{"nested":true}}`,
		`{"status":["succeeded"]}`,
		`{"backup_run_id":"not-a-uuid"}`,
		`{"backup_run_id":{"id":"x"}}`,
		pathName,
		`{"file_name":["b.tar.gz"]}`,
		`{"sha256":"zz"}`,
		`{"sha256":12345}`,
		`{"size_bytes":"2048"}`,
		`{"size_bytes":-1}`,
		`{"size_bytes":{"n":1}}`,
		`{"finished_at":"yesterday"}`,
		`{"finished_at":1700000000}`,
	}
	for i, meta := range bad {
		if code := post(meta); code != http.StatusBadRequest {
			t.Fatalf("meta #%d %s = %d, want 400", i, meta, code)
		}
	}
	// The correctly typed allowlist still passes.
	good := `{"status":"succeeded","backup_run_id":"88888888-8888-4888-8888-888888888888","file_name":"b.tar.gz","sha256":"` + strings.Repeat("ab", 32) + `","size_bytes":2048,"finished_at":"2026-12-15T10:05:00Z"}`
	if code := post(good); code != http.StatusOK {
		t.Fatalf("well-typed meta = %d, want 200", code)
	}
}
