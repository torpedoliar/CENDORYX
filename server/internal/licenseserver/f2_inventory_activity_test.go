package licenseserver

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func validHealth() ReportedHealth {
	return ReportedHealth{
		DatabaseOK:         true,
		DiskFreeBytes:      10 << 30,
		CertificatesOK:     true,
		UpdaterReachable:   true,
		LastBackupStatus:   "succeeded",
		LastBackupSizeByte: 2048,
		LastBackupSHA256:   "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		LastBackupAt:       "2026-12-14T09:00:00Z",
	}
}

// newRegistrationThroughAPI creates a customer and registers a synthetic installation, so
// every inventory test starts from the real registration contract instead of raw store rows.
func newRegistrationThroughAPI(t *testing.T, h *testHarness, customerName string) (Customer, string, string, ed25519.PrivateKey) {
	t.Helper()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	recCust := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": customerName}, op)
	if recCust.Code != http.StatusCreated {
		t.Fatalf("create customer = %d %s", recCust.Code, recCust.Body.String())
	}
	var cust Customer
	if err := json.Unmarshal(recCust.Body.Bytes(), &cust); err != nil {
		t.Fatal(err)
	}
	recCode := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID}, op)
	var codeOut struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(recCode.Body.Bytes(), &codeOut); err != nil {
		t.Fatal(err)
	}
	pub, priv, fp := newInstKeys(t)
	instID := newUUIDString()
	reg, err := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: codeOut.Code, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if rec := h.do(http.MethodPost, "/v1/installations/register", reg, nil); rec.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
	}
	return cust, instID, fp, priv
}

// signedCheckIn posts a signed check-in with the given payload.
func signedCheckIn(t *testing.T, h *testHarness, instID, fp string, priv ed25519.PrivateKey, health *ReportedHealth, seats int, version string) *httptest.ResponseRecorder {
	t.Helper()
	req, err := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, ServerVersion: version, SeatsUsed: seats,
		Timestamp: h.now.Format(time.RFC3339), Health: health,
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	return h.do(http.MethodPost, "/v1/installations/checkin", req, nil)
}

// TestCheckInMetadataOnlyAndStateDiff drives the HTTP check-in contract: metadata-only health
// is stored, a changed check-in records a checkin_diff carrying the previous snapshot, an
// identical one adds nothing, and a legacy payload keeps everything it cannot describe.
func TestCheckInMetadataOnlyAndStateDiff(t *testing.T) {
	h := newTestHarness(t)
	st := h.store
	ctx := context.Background()
	cust, instID, fp, priv := newRegistrationThroughAPI(t, h, "Diff Cust")

	first := validHealth()
	if rec := signedCheckIn(t, h, instID, fp, priv, &first, 5, "0.2.7"); rec.Code != http.StatusOK {
		t.Fatalf("first check-in = %d %s", rec.Code, rec.Body.String())
	}
	inst, err := st.GetInstallation(ctx, instID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if inst.LastHealth == nil || inst.LastHealth.LastBackupStatus != "succeeded" {
		t.Fatalf("LastHealth not stored: %+v", inst.LastHealth)
	}
	if inst.CurrentSnapshot.SeatsUsed != 5 || inst.CurrentSnapshot.ServerVersion != "0.2.7" {
		t.Fatalf("CurrentSnapshot = %+v", inst.CurrentSnapshot)
	}
	if acts, err := st.ListInstallationActivity(ctx, instID, cust.ID, 10); err != nil || len(acts) != 0 {
		t.Fatalf("first check-in wrote activity: %d %v", len(acts), err)
	}

	second := first
	second.LastBackupStatus = "failed"
	h.advance(time.Minute)
	if rec := signedCheckIn(t, h, instID, fp, priv, &second, 9, "0.2.8"); rec.Code != http.StatusOK {
		t.Fatalf("second check-in = %d %s", rec.Code, rec.Body.String())
	}
	inst, err = st.GetInstallation(ctx, instID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if inst.PreviousSnapshot.SeatsUsed != 5 || inst.PreviousSnapshot.ServerVersion != "0.2.7" ||
		inst.PreviousSnapshot.LastBackupStatus != "succeeded" {
		t.Fatalf("PreviousSnapshot = %+v", inst.PreviousSnapshot)
	}
	if inst.CurrentSnapshot.SeatsUsed != 9 || inst.CurrentSnapshot.LastBackupStatus != "failed" {
		t.Fatalf("CurrentSnapshot after change = %+v", inst.CurrentSnapshot)
	}
	acts, err := st.ListInstallationActivity(ctx, instID, cust.ID, 10)
	if err != nil || len(acts) != 1 {
		t.Fatalf("activity rows = %d, %v, want 1", len(acts), err)
	}
	if acts[0].Kind != "checkin_diff" || acts[0].CustomerID != cust.ID {
		t.Fatalf("activity = %+v", acts[0])
	}
	var oldState, newState InstallationSnapshot
	if err := json.Unmarshal(acts[0].OldState, &oldState); err != nil {
		t.Fatalf("old_state: %v", err)
	}
	if err := json.Unmarshal(acts[0].NewState, &newState); err != nil {
		t.Fatalf("new_state: %v", err)
	}
	if oldState.SeatsUsed != 5 || newState.SeatsUsed != 9 {
		t.Fatalf("diff = %+v -> %+v", oldState, newState)
	}
	for _, raw := range []string{string(acts[0].OldState), string(acts[0].NewState)} {
		for _, forbidden := range []string{"backup_contents", "credentials", "devices", "password"} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("activity leaked %q: %s", forbidden, raw)
			}
		}
	}

	h.advance(time.Minute)
	if rec := signedCheckIn(t, h, instID, fp, priv, &second, 9, "0.2.8"); rec.Code != http.StatusOK {
		t.Fatalf("third check-in = %d %s", rec.Code, rec.Body.String())
	}
	if acts, err := st.ListInstallationActivity(ctx, instID, cust.ID, 10); err != nil || len(acts) != 1 {
		t.Fatalf("identical check-in added activity: %d %v", len(acts), err)
	}

	h.advance(time.Minute)
	if rec := signedCheckIn(t, h, instID, fp, priv, nil, 9, "0.2.8"); rec.Code != http.StatusOK {
		t.Fatalf("legacy check-in = %d %s", rec.Code, rec.Body.String())
	}
	inst, err = st.GetInstallation(ctx, instID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if inst.LastHealth == nil || inst.LastHealth.LastBackupStatus != "failed" {
		t.Fatalf("legacy check-in erased LastHealth: %+v", inst.LastHealth)
	}
	if inst.CurrentSnapshot.SeatsUsed != 9 || inst.PreviousSnapshot.SeatsUsed != 5 {
		t.Fatalf("legacy check-in erased snapshots: prev=%+v cur=%+v", inst.PreviousSnapshot, inst.CurrentSnapshot)
	}
	if acts, err := st.ListInstallationActivity(ctx, instID, cust.ID, 10); err != nil || len(acts) != 1 {
		t.Fatalf("legacy check-in added activity: %d %v", len(acts), err)
	}
}

// TestCheckInRejectsNonMetadataPayloads covers the allowlist: unknown fields anywhere in the
// body (including inside health) are refused with 400 invalid_request.
func TestCheckInRejectsNonMetadataPayloads(t *testing.T) {
	h := newTestHarness(t)
	_, instID, fp, priv := newRegistrationThroughAPI(t, h, "Reject Cust")

	_ = priv
	// Unknown or forbidden fields anywhere in the payload are refused by the strict decoder
	// before any store mutation; no signature is needed to prove that contract.
	bad := []map[string]any{
		{"health": map[string]any{"database_ok": true, "devices": []string{"serial-1"}}},
		{"health": map[string]any{"backup_contents": "dump-bytes"}},
		{"health": map[string]any{"credentials": "admin:hunter2"}},
		{"health": map[string]any{"last_backup_file": "cendoryx-backup-2026-12-14.dump"}},
		{"health": map[string]any{"last_backup_file": "../../etc/shadow"}},
		{"health": map[string]any{"last_backup_status": "succeeded", "last_backup_sha256": "not-a-hash"}},
		{"health": map[string]any{"last_backup_status": "weird"}},
		{"health": map[string]any{"disk_free_bytes": -1}},
		{"users": []string{"operator@example.com"}},
	}
	for i, example := range bad {
		body := map[string]any{
			"instance_id": instID, "key_fingerprint": fp, "device_count": 1, "seats_used": 1,
			"timestamp": h.now.Format(time.RFC3339),
		}
		for k, v := range example {
			body[k] = v
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rec := h.do(http.MethodPost, "/v1/installations/checkin", string(raw), nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("payload %d accepted: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	// A well-formed but health-invalid payload is rejected after decoding, before the store.
	signedInvalid, err := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, SeatsUsed: 1,
		Timestamp: h.now.Format(time.RFC3339),
		Health:    &ReportedHealth{LastBackupStatus: "succeeded", LastBackupSHA256: "not-a-hash"},
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", signedInvalid, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("signed invalid health = %d %s, want 400", rec.Code, rec.Body.String())
	}
	inst, err := h.store.GetInstallation(context.Background(), instID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if inst.LastHealth != nil || inst.LastCheckinAt != nil {
		t.Fatalf("rejected payload mutated installation: %+v", inst)
	}
}

// TestInstallationConnectionStatus proves the operator-facing label never says "dead" and
// that customer-scoped listing stays isolated.
func TestInstallationConnectionStatus(t *testing.T) {
	h := newTestHarness(t)
	st := h.store
	ctx := context.Background()
	cust, instID, fp, priv := newRegistrationThroughAPI(t, h, "Conn Cust")

	inst, err := st.GetInstallation(ctx, instID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if inst.ConnectionState != "never_connected" {
		t.Fatalf("state = %q, want never_connected", inst.ConnectionState)
	}
	if rec := signedCheckIn(t, h, instID, fp, priv, nil, 1, "0.2.7"); rec.Code != http.StatusOK {
		t.Fatalf("check-in = %d %s", rec.Code, rec.Body.String())
	}
	inst, _ = st.GetInstallation(ctx, instID, h.now.Add(time.Hour))
	if inst.ConnectionState != "connected" {
		t.Fatalf("state = %q, want connected", inst.ConnectionState)
	}
	instList, err := st.ListCustomerInstallations(ctx, cust.ID, h.now.Add(27*time.Hour))
	if err != nil || len(instList) != 1 || instList[0].ID != instID {
		t.Fatalf("ListCustomerInstallations = %+v, %v", instList, err)
	}
	if instList[0].ConnectionState != "disconnected" {
		t.Fatalf("state = %q, want disconnected", instList[0].ConnectionState)
	}
	other, err := st.CreateCustomer(ctx, CustomerInput{Name: "Other"}, "", "", h.now)
	if err != nil {
		t.Fatal(err)
	}
	if otherInsts, err := st.ListCustomerInstallations(ctx, other.ID, h.now); err != nil || len(otherInsts) != 0 {
		t.Fatalf("customer isolation broken: %+v, %v", otherInsts, err)
	}
	if _, err := st.ListInstallationActivity(ctx, instID, cust.ID, 10); err != nil {
		t.Fatalf("ListInstallationActivity: %v", err)
	}
}

// newRegistrationThroughAPIWithCookie is the same setup as newRegistrationThroughAPI but
// reuses an existing operator session, because TOTP steps cannot be replayed within one test.
func newRegistrationThroughAPIWithCookie(t *testing.T, h *testHarness, customerName string, op *http.Cookie) (Customer, string, string, ed25519.PrivateKey) {
	t.Helper()
	recCust := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": customerName}, op)
	if recCust.Code != http.StatusCreated {
		t.Fatalf("create customer = %d %s", recCust.Code, recCust.Body.String())
	}
	var cust Customer
	if err := json.Unmarshal(recCust.Body.Bytes(), &cust); err != nil {
		t.Fatal(err)
	}
	recCode := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID}, op)
	var codeOut struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(recCode.Body.Bytes(), &codeOut); err != nil {
		t.Fatal(err)
	}
	pub, priv, fp := newInstKeys(t)
	instID := newUUIDString()
	reg, err := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: codeOut.Code, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if rec := h.do(http.MethodPost, "/v1/installations/register", reg, nil); rec.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
	}
	return cust, instID, fp, priv
}
