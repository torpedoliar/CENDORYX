package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/attestation"
	"github.com/cendoryx/cendoryx/server/internal/pki"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type recordedRefusal struct {
	tokenHash  []byte
	category   string
	reasonCode string
	serial     string
	deviceKey  string
	attempts   int
	now        time.Time
}

type fakeAgentEnroll struct {
	out          store.EnrolledDevice
	err          error
	beginErr     error
	gotKey       string
	calls        int
	issuedCert   *store.DeviceCertificate
	issueCertErr error
	nonce        string
	consumeErr   error

	mu       sync.Mutex
	refusals []recordedRefusal
	gate     chan struct{}
	entered  chan struct{}
}

func (f *fakeAgentEnroll) RecordTokenRefusalByHash(ctx context.Context, tokenHash []byte, category, reasonCode, serialNumber, deviceKey string, attempts int, now time.Time) error {
	if f.entered != nil {
		select {
		case f.entered <- struct{}{}:
		default:
		}
	}
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := append([]byte(nil), tokenHash...)
	f.refusals = append(f.refusals, recordedRefusal{
		tokenHash: cp, category: category, reasonCode: reasonCode,
		serial: serialNumber, deviceKey: deviceKey, attempts: attempts, now: now,
	})
	return nil
}

func (f *fakeAgentEnroll) snapshotRefusals() []recordedRefusal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRefusal(nil), f.refusals...)
}

func (f *fakeAgentEnroll) EnrollDevice(_ context.Context, _ string, req store.EnrollmentRequest, _ time.Time) (store.EnrolledDevice, error) {
	f.calls++
	f.gotKey = req.DeviceKey
	return f.out, f.err
}

func (f *fakeAgentEnroll) AuthenticateDevice(context.Context, string, time.Time) (store.EnrolledDevice, error) {
	return store.EnrolledDevice{}, errors.New("not used")
}
func (f *fakeAgentEnroll) AuthenticateDeviceByCert(context.Context, []byte, time.Time) (store.EnrolledDevice, error) {
	return store.EnrolledDevice{}, errors.New("not used")
}
func (f *fakeAgentEnroll) IssueDeviceCertificate(_ context.Context, _, _ string, cert store.DeviceCertificate, _ time.Time) error {
	f.issuedCert = &cert
	return f.issueCertErr
}
func (f *fakeAgentEnroll) BeginEnrollmentNonce(context.Context, string, time.Time) (string, time.Time, error) {
	if f.beginErr != nil {
		return "", time.Time{}, f.beginErr
	}
	if f.nonce == "" {
		return "nonce-1", time.Now().Add(10 * time.Minute), nil
	}
	return f.nonce, time.Now().Add(10 * time.Minute), nil
}
func (f *fakeAgentEnroll) ConsumeEnrollmentNonce(context.Context, string, string, time.Time) error {
	return f.consumeErr
}
func (f *fakeAgentEnroll) BeginDeviceNonce(context.Context, string, string, time.Time) (string, time.Time, error) {
	return "device-nonce", time.Now().Add(10 * time.Minute), nil
}
func (f *fakeAgentEnroll) ConsumeDeviceNonce(context.Context, string, string, string, time.Time) error {
	return f.consumeErr
}

func (f *fakeAgentEnroll) IssueEnrollmentToken(context.Context, string, store.IssueEnrollment, time.Time, store.AuditActor) (store.EnrollmentToken, error) {
	return store.EnrollmentToken{}, errors.New("not used")
}
func (f *fakeAgentEnroll) IssueEnrollmentTokens(context.Context, string, []store.IssueEnrollment, time.Time, store.AuditActor) ([]store.EnrollmentToken, error) {
	return nil, errors.New("not used")
}
func (f *fakeAgentEnroll) ListEnrollmentTokens(context.Context, string, int, string) (store.EnrollmentPage, error) {
	return store.EnrollmentPage{}, errors.New("not used")
}
func (f *fakeAgentEnroll) RevokeEnrollmentToken(context.Context, string, string, time.Time, store.AuditActor) (store.EnrollmentToken, error) {
	return store.EnrollmentToken{}, errors.New("not used")
}
func (f *fakeAgentEnroll) RedeemEnrollmentToken(context.Context, string, time.Time) (store.Redemption, error) {
	return store.Redemption{}, errors.New("not used")
}

func enrollPost(h http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/enroll", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestAgentEnrollIssuesACredentialOnce(t *testing.T) {
	f := &fakeAgentEnroll{out: store.EnrolledDevice{
		DeviceID: "dev-1", TenantID: "00000000-0000-0000-0000-000000000011", GroupID: "grp-1",
		Credential: "secret-credential", CredentialUntil: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now})
	rr := enrollPost(h, "raw-token", `{"device_key":"TC52-1234","platform":"android","model":"TC52"}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rr.Code, rr.Body.String())
	}
	var body struct {
		DeviceID   string `json:"device_id"`
		Credential string `json:"credential"`
		ExpiresAt  string `json:"credential_expires_at"`
		Rotated    bool   `json:"rotated"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Credential != "secret-credential" || body.DeviceID != "dev-1" || body.Rotated {
		t.Fatalf("unexpected body: %+v", body)
	}
	if body.ExpiresAt != "2027-01-01T00:00:00Z" {
		t.Fatalf("expires_at = %q", body.ExpiresAt)
	}
	if f.gotKey != "TC52-1234" {
		t.Fatalf("device_key did not reach the store: %q", f.gotKey)
	}
}

// Token refusals (plus pre-token shape checks) must be 100% byte-for-byte identical so
// an unauthenticated caller cannot probe token state (zero oracle).
func TestAgentEnrollTokenRefusalsAreIndistinguishable(t *testing.T) {
	bodies := map[string]string{}
	for name, tc := range map[string]struct {
		token string
		body  string
		err   error
	}{
		"missing_header":  {token: "", body: `{"device_key":"TC52-1234"}`},
		"malformed_body":  {token: "raw-token", body: `not json`},
		"not_found":       {token: "raw-token", body: `{"device_key":"TC52-1234"}`, err: store.ErrEnrollmentNotFound},
		"expired":         {token: "raw-token", body: `{"device_key":"TC52-1234"}`, err: store.ErrEnrollmentExpired},
		"revoked":         {token: "raw-token", body: `{"device_key":"TC52-1234"}`, err: store.ErrEnrollmentRevoked},
		"exhausted":       {token: "raw-token", body: `{"device_key":"TC52-1234"}`, err: store.ErrEnrollmentExhausted},
		"group_not_found": {token: "raw-token", body: `{"device_key":"TC52-1234"}`, err: store.ErrGroupNotFound},
		"badkey":          {token: "raw-token", body: `{"device_key":"!"}`, err: store.ErrDeviceKeyInvalid},
	} {
		f := &fakeAgentEnroll{err: tc.err}
		h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now})
		rr := enrollPost(h, tc.token, tc.body)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s: status = %d, want 403", name, rr.Code)
		}
		bodies[name] = rr.Body.String()
	}
	// /v1/agent/enroll/begin token refusals must also match byte-for-byte.
	for name, tc := range map[string]struct {
		token string
		err   error
		want  int
	}{
		"begin_missing":   {token: ""},
		"begin_not_found": {token: "raw-token", err: store.ErrEnrollmentNotFound},
		"begin_expired":   {token: "raw-token", err: store.ErrEnrollmentExpired, want: 1},
		"begin_revoked":   {token: "raw-token", err: store.ErrEnrollmentRevoked, want: 1},
	} {
		f := &fakeAgentEnroll{beginErr: tc.err}
		q := NewRefusalQueue(f, 32)
		h := New(Options{Devices: &fakeReader{}, Enrollment: f, RefusalQueue: q, Now: time.Now})
		rr := agentDo(h, http.MethodPost, "/v1/agent/enroll/begin", `{}`, tc.token)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s: status = %d, want 403", name, rr.Code)
		}
		if err := q.Close(context.Background()); err != nil {
			t.Fatalf("%s: queue close: %v", name, err)
		}
		if got := len(f.snapshotRefusals()); got != tc.want {
			t.Fatalf("%s: recorded refusals = %d, want count %d", name, got, tc.want)
		}
		bodies[name] = rr.Body.String()
	}
	ref := bodies["not_found"]
	var parsed struct {
		Status   string `json:"status"`
		Reason   string `json:"reason"`
		Category string `json:"category"`
	}
	if err := json.Unmarshal([]byte(ref), &parsed); err != nil {
		t.Fatalf("decode ref: %v", err)
	}
	if parsed.Status != "forbidden" || parsed.Reason != "enrollment was refused" || parsed.Category != "token" {
		t.Fatalf("unexpected token refusal payload: %+v", parsed)
	}
	for name, b := range bodies {
		if b != ref {
			t.Fatalf("%s answered %q, others answered %q", name, b, ref)
		}
	}
}

// Post-token refusals return only a coarse category ("device" or "license") while keeping
// HTTP 403 and the generic reason string unchanged.
func TestAgentEnrollCoarseCategories(t *testing.T) {
	cases := map[string]struct {
		err          error
		wantCategory string
	}{
		"seats":    {err: store.ErrSeatLimitReached, wantCategory: "license"},
		"enrolled": {err: store.ErrDeviceAlreadyEnrolled, wantCategory: "device"},
		"serial":   {err: store.ErrDeviceSerialConflict, wantCategory: "device"},
		"site":     {err: store.ErrDeviceSiteMismatch, wantCategory: "device"},
		"replay":   {err: store.ErrDeviceCredentialInUse, wantCategory: "device"},
	}
	for name, tc := range cases {
		f := &fakeAgentEnroll{err: tc.err}
		h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now})
		rr := enrollPost(h, "raw-token", `{"device_key":"TC52-1234"}`)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s: status = %d, want 403", name, rr.Code)
		}
		var body struct {
			Status   string `json:"status"`
			Reason   string `json:"reason"`
			Category string `json:"category"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: decode: %v", name, err)
		}
		if body.Status != "forbidden" || body.Reason != "enrollment was refused" || body.Category != tc.wantCategory {
			t.Fatalf("%s: body = %+v, want category %q", name, body, tc.wantCategory)
		}
	}
}

func TestAgentEnrollDenyIsNonBlockingAndBounded(t *testing.T) {
	// 1. Slow/blocked recorder MUST NOT delay the HTTP 403 response.
	gate := make(chan struct{})
	entered := make(chan struct{}, 8)
	f := &fakeAgentEnroll{err: store.ErrEnrollmentRevoked, beginErr: store.ErrEnrollmentExpired, gate: gate, entered: entered}
	q := NewRefusalQueue(f, 16)
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, RefusalQueue: q, Now: time.Now})

	start := time.Now()
	rrEnroll := enrollPost(h, "known-tok-1", `{"device_key":"TC52-1234","serial_number":"SN-12345678"}`)
	rrBegin := agentDo(h, http.MethodPost, "/v1/agent/enroll/begin", `{}`, "known-tok-1")
	elapsed := time.Since(start)
	if rrEnroll.Code != http.StatusForbidden || rrBegin.Code != http.StatusForbidden {
		t.Fatalf("codes = %d/%d, want 403/403", rrEnroll.Code, rrBegin.Code)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("403 responses blocked on recorder (%v)", elapsed)
	}
	// Worker entered and is waiting on gate without having blocked HTTP 403.
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("background worker never started")
	}
	close(gate)
	if err := q.Close(context.Background()); err != nil {
		t.Fatalf("close: %v", err)
	}
	if got := len(f.snapshotRefusals()); got != 2 {
		t.Fatalf("recorded refusals = %d, want 2", got)
	}

	// 2. Bounded queue coalesces repeated keys and drops when capacity is full.
	gate2 := make(chan struct{})
	entered2 := make(chan struct{}, 8)
	f2 := &fakeAgentEnroll{gate: gate2, entered: entered2}
	q2 := NewRefusalQueue(f2, 2)
	// First item immediately popped by worker and held at gate2, freeing slot 0.
	if !q2.Enqueue("tok-block", "token", "token_revoked", "SN-00000000", "", time.Now()) {
		t.Fatal("expected initial item to enqueue")
	}
	select {
	case <-entered2:
	case <-time.After(time.Second):
		t.Fatal("worker did not pop initial item")
	}
	// Now pending capacity is 2: enqueue 3 identical key-A attempts (coalesced), 1 key-B, 1 key-C (dropped).
	for i := 0; i < 3; i++ {
		if !q2.Enqueue("tok-A", "token", "token_exhausted", "SN-11112222", "", time.Now()) {
			t.Fatalf("key A attempt %d unexpectedly dropped", i)
		}
	}
	if !q2.Enqueue("tok-B", "device", "device_already_enrolled", "SN-33334444", "", time.Now()) {
		t.Fatal("key B unexpectedly dropped")
	}
	if q2.Enqueue("tok-C", "license", "seat_limit_reached", "SN-55556666", "", time.Now()) {
		t.Fatal("key C should be dropped when queue capacity is full")
	}
	if q2.coalesced.Load() != 2 || q2.dropped.Load() != 1 {
		t.Fatalf("coalesced=%d dropped=%d, want 2/1", q2.coalesced.Load(), q2.dropped.Load())
	}
	close(gate2)
	if err := q2.Close(context.Background()); err != nil {
		t.Fatalf("close q2: %v", err)
	}
	recs := f2.snapshotRefusals()
	if len(recs) != 3 {
		t.Fatalf("recs = %d, want 3 (block + coalesced A + B): %+v", len(recs), recs)
	}
	if recs[1].reasonCode != "token_exhausted" || recs[1].attempts != 3 {
		t.Fatalf("coalesced A = %+v, want attempts=3", recs[1])
	}

	// 3. Clean shutdown on cancelled context drains/stops without leaking goroutines.
	beforeG := runtime.NumGoroutine()
	gate3 := make(chan struct{})
	f3 := &fakeAgentEnroll{gate: gate3}
	q3 := NewRefusalQueue(f3, 4)
	q3.Enqueue("tok-shut", "token", "token_revoked", "", "", time.Now())
	shutCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := q3.Close(shutCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close on blocked worker err = %v, want DeadlineExceeded", err)
	}
	if q3.Enqueue("tok-after-close", "token", "token_revoked", "", "", time.Now()) {
		t.Fatal("enqueue after Close must return false")
	}
	// Allow scheduler to park/exit worker cleanly.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= beforeG {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if afterG := runtime.NumGoroutine(); afterG > beforeG {
		t.Fatalf("goroutine leak after Close: before=%d after=%d", beforeG, afterG)
	}
}

func TestAgentEnrollRejectsBadRequests(t *testing.T) {
	f := &fakeAgentEnroll{out: store.EnrolledDevice{DeviceID: "dev-1", Credential: "c", CredentialUntil: time.Now().Add(time.Hour)}}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now})
	if rr := enrollPost(h, "", `{"device_key":"TC52-1234"}`); rr.Code != http.StatusForbidden {
		t.Fatalf("no token = %d, want 403", rr.Code)
	}
	if rr := enrollPost(h, "raw-token", `not json`); rr.Code != http.StatusForbidden {
		t.Fatalf("bad body = %d, want 403", rr.Code)
	}
	if f.calls != 0 {
		t.Fatalf("the store was called %d times for rejected requests", f.calls)
	}
}

func TestAgentEnrollIsRateLimited(t *testing.T) {
	f := &fakeAgentEnroll{err: store.ErrEnrollmentNotFound}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f,
		EnrollLimiter: ratelimit.New(2, 1), Now: time.Now})
	for i := 0; i < 2; i++ {
		if rr := enrollPost(h, "raw-token", `{"device_key":"TC52-1234"}`); rr.Code != http.StatusForbidden {
			t.Fatalf("attempt %d = %d, want 403", i, rr.Code)
		}
	}
	rr := enrollPost(h, "raw-token", `{"device_key":"TC52-1234"}`)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("third attempt = %d, want 429", rr.Code)
	}
	if rr.Header().Get("Retry-After") == "" {
		t.Fatal("429 without Retry-After")
	}
}

func TestAgentEnrollHidesStorageFailures(t *testing.T) {
	f := &fakeAgentEnroll{err: errors.New("permission denied for table device")}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now})
	rr := enrollPost(h, "raw-token", `{"device_key":"TC52-1234"}`)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "permission denied") {
		t.Fatalf("leaked the store error: %s", rr.Body.String())
	}
}

// The Android agent (stream D) posts {"device": {...}}. Accepting only the flat shape would
// have made the two halves of the product disagree at runtime.
func TestAgentEnrollAcceptsTheAgentNestedShape(t *testing.T) {
	f := &fakeAgentEnroll{out: store.EnrolledDevice{DeviceID: "dev-1", Credential: "c", CredentialUntil: time.Now().Add(time.Hour)}}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now})
	body := `{"device":{"manufacturer":"Zebra","model":"TC52","android_sdk_int":30,"android_release":"11","agent_version":"0.1.0","serial_number":"S123"}}`
	rr := enrollPost(h, "raw-token", body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rr.Code, rr.Body.String())
	}
	if !strings.HasPrefix(f.gotKey, "sn-") || len(f.gotKey) != 67 {
		t.Fatalf("device_key = %q, want the derived sn-<sha256>", f.gotKey)
	}
}

// A newer agent must be able to add a field without breaking against an older server.
func TestAgentEnrollToleratesUnknownFields(t *testing.T) {
	f := &fakeAgentEnroll{out: store.EnrolledDevice{DeviceID: "dev-1", Credential: "c", CredentialUntil: time.Now().Add(time.Hour)}}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now})
	rr := enrollPost(h, "raw-token", `{"device_key":"TC52-1234","future_field":1}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (forward compatible): %s", rr.Code, rr.Body.String())
	}
	if f.calls != 1 {
		t.Fatalf("store calls = %d, want 1", f.calls)
	}
}

// TestAgentEnrollWithCSRIssuesACertificate covers the bootstrap-certificate flow (ADR
// 0032 §3): an enrollment that carries a CSR gets a short-lived client cert back, the
// bearer is cleared from the response, and the cert reaches the store.
func TestAgentEnrollWithCSRIssuesACertificate(t *testing.T) {
	issuer, err := pki.NewIssuerForTest()
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "dev-1"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAgentEnroll{out: store.EnrolledDevice{
		DeviceID: "dev-1", TenantID: "00000000-0000-0000-0000-000000000011", GroupID: "grp-1",
		Credential: "secret", CredentialUntil: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, DeviceIssuer: issuer, Now: time.Now})
	body := `{"device_key":"TC52-X","platform":"android","csr_der":"` + base64.StdEncoding.EncodeToString(csrDER) + `"}`
	rr := enrollPost(h, "raw-token", body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var resp enrollResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Certificate == "" || resp.CertificateExpiresAt == "" {
		t.Fatalf("no certificate in response: %s", rr.Body.String())
	}
	if resp.Credential != "" {
		t.Fatalf("bearer must be cleared once the cert replaces it, got %q", resp.Credential)
	}
	if f.issuedCert == nil {
		t.Fatal("the certificate never reached the store")
	}
}

func TestAgentEnrollCSRDegradesToBearerWhenIssuerAbsent(t *testing.T) {
	f := &fakeAgentEnroll{out: store.EnrolledDevice{
		DeviceID: "dev-1", TenantID: "00000000-0000-0000-0000-000000000011", GroupID: "grp-1",
		Credential: "secret", CredentialUntil: time.Now().Add(time.Hour),
	}}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now})
	rr := enrollPost(h, "raw-token", `{"device_key":"TC52-X","platform":"android","csr_der":"`+base64.StdEncoding.EncodeToString([]byte("not-a-csr"))+`"}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status=%d, want 201 bearer fallback without an issuer", rr.Code)
	}
	var resp enrollResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Credential != "secret" || resp.Certificate != "" {
		t.Fatalf("expected bearer fallback (credential set, no cert), got %s", rr.Body.String())
	}
}

// The Android agent sends csr_der inside the nested {"device":{...}} object; the server
// must fold it into the canonical field or the CSR is silently ignored (this regression was
// caught by the physical-device e2e).
func TestAgentEnrollReadsCSRFromTheNestedDeviceObject(t *testing.T) {
	issuer, err := pki.NewIssuerForTest()
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "dev-1"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAgentEnroll{out: store.EnrolledDevice{
		DeviceID: "dev-1", TenantID: "00000000-0000-0000-0000-000000000011", GroupID: "grp-1",
		Credential: "secret", CredentialUntil: time.Now().Add(time.Hour),
	}}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, DeviceIssuer: issuer, Now: time.Now})
	body := `{"device":{"device_key":"TC22-X","platform":"android","csr_der":"` + base64.StdEncoding.EncodeToString(csrDER) + `"}}`
	rr := enrollPost(h, "raw-token", body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var resp enrollResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Certificate == "" {
		t.Fatalf("nested csr_der was ignored: %s", rr.Body.String())
	}
}

func TestRenewCredentialIssuesANewCertificate(t *testing.T) {
	issuer, err := pki.NewIssuerForTest()
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "dev-1"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeDevice{}
	ag := &fakeAgent{}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, Agent: ag, DeviceIssuer: issuer, Now: time.Now})
	body := `{"csr_der":"` + base64.StdEncoding.EncodeToString(csrDER) + `"}`
	rr := agentDo(h, http.MethodPost, "/v1/agent/credentials/renew", body, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var resp renewResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Certificate == "" || resp.ExpiresAt == "" {
		t.Fatalf("renewal response incomplete: %s", rr.Body.String())
	}
	if f.issuedCert == nil {
		t.Fatal("the renewed certificate never reached the store")
	}
	// Bad CSR is a 400, not a 500.
	if rr := agentDo(h, http.MethodPost, "/v1/agent/credentials/renew", `{"csr_der":"AAAA"}`, "cred"); rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid csr = %d, want 400", rr.Code)
	}
	// No issuer configured: explicit 503.
	h2 := New(Options{Devices: &fakeReader{}, Enrollment: f, Agent: ag, Now: time.Now})
	if rr := agentDo(h2, http.MethodPost, "/v1/agent/credentials/renew", body, "cred"); rr.Code != http.StatusNotFound {
		// The route is not mounted without an issuer; the mux answers 404.
		t.Fatalf("renew without issuer = %d, want 404 (route not mounted)", rr.Code)
	}
}

// The platform key level is a client claim; known values are recorded, anything else is
// stored as unknown rather than trusted (ADR 0032 §1).
func TestAgentEnrollRecordsTheKeySecurityLevelAsAClaim(t *testing.T) {
	issuer, err := pki.NewIssuerForTest()
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "dev-1"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAgentEnroll{out: store.EnrolledDevice{
		DeviceID: "dev-1", TenantID: "00000000-0000-0000-0000-000000000011", GroupID: "grp-1",
		Credential: "secret", CredentialUntil: time.Now().Add(time.Hour),
	}}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, DeviceIssuer: issuer, Now: time.Now})
	body := `{"device":{"device_key":"TC22-Y","platform":"android","key_security_level":"strong_box","csr_der":"` + base64.StdEncoding.EncodeToString(csrDER) + `"}}`
	if rr := enrollPost(h, "raw-token", body); rr.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if f.issuedCert == nil || f.issuedCert.KeySecurityLevel != "strong_box" {
		t.Fatalf("key level = %+v, want strong_box", f.issuedCert)
	}
	// Unknown values are dropped, not stored.
	f.issuedCert = nil
	f.out = store.EnrolledDevice{DeviceID: "dev-2", TenantID: "00000000-0000-0000-0000-000000000011", GroupID: "grp-1", Credential: "s", CredentialUntil: time.Now().Add(time.Hour)}
	bad := `{"device":{"device_key":"TC22-Z","platform":"android","key_security_level":"quantum","csr_der":"` + base64.StdEncoding.EncodeToString(csrDER) + `"}}`
	if rr := enrollPost(h, "raw-token", bad); rr.Code != http.StatusCreated {
		t.Fatalf("status=%d", rr.Code)
	}
	if f.issuedCert == nil || f.issuedCert.KeySecurityLevel != "" {
		t.Fatalf("unknown key level was stored: %+v", f.issuedCert)
	}
}

func TestAgentEnrollBeginIssuesANonce(t *testing.T) {
	f := &fakeDevice{}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now})
	rr := agentDo(h, http.MethodPost, "/v1/agent/enroll/begin", `{}`, "raw-token")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var resp beginEnrollResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || resp.EnrollmentNonce == "" {
		t.Fatalf("body=%s err=%v", rr.Body.String(), err)
	}
	// No token: the same generic refusal as enrollment.
	if rr := agentDo(h, http.MethodPost, "/v1/agent/enroll/begin", `{}`, ""); rr.Code != http.StatusForbidden {
		t.Fatalf("no token = %d, want 403", rr.Code)
	}
}

// ---- synthetic attestation fixtures (the same DER shapes the Android extension uses) ----

func derTLV(tag byte, content []byte) []byte {
	out := []byte{tag}
	l := len(content)
	switch {
	case l < 0x80:
		out = append(out, byte(l))
	case l < 0x100:
		out = append(out, 0x81, byte(l))
	default:
		out = append(out, 0x82, byte(l>>8), byte(l))
	}
	return append(out, content...)
}

func derInt(v int) []byte      { b, _ := asn1.Marshal(v); return b }
func derEnum(v int) []byte     { b, _ := asn1.Marshal(asn1.Enumerated(v)); return b }
func derOctet(b []byte) []byte { return derTLV(0x04, b) }
func derSeq(parts ...[]byte) []byte {
	var body []byte
	for _, p := range parts {
		body = append(body, p...)
	}
	return derTLV(0x30, body)
}
func derExplicit(tag byte, inner []byte) []byte { return derTLV(0xA0|tag, inner) }

func attestationExtension(challenge []byte, bootState int, level int) []byte {
	rot := derSeq(
		derOctet([]byte("boot-key")),
		derTLV(0x01, []byte{0xFF}), // deviceLocked
		derEnum(bootState),
		derOctet([]byte("boot-hash")),
	)
	// RootOfTrust is [704] EXPLICIT, and 704 needs the high-tag-number form BF 85 40.
	// The explicit wrapper carries the full inner SEQUENCE (length + 0x30 TLV).
	rotField := append([]byte{0xBF, 0x85, 0x40}, derTLV(0x00, rot)[1:]...)
	return derSeq(
		derInt(300), derEnum(level), derInt(4), derEnum(level),
		derOctet(challenge), derOctet(nil), derSeq(),
		derSeq(rotField),
	)
}

func attestationFixture(t *testing.T, certKey *ecdsa.PrivateKey, challenge []byte) (*x509.CertPool, string) {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rootTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test Attestation Root"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, BasicConstraintsValid: true,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	rootCert, err := x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "Test Attested Key"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:        x509.KeyUsageDigitalSignature,
		ExtraExtensions: []pkix.Extension{{Id: attestation.ExtensionOID, Value: attestationExtension(challenge, 0, 1)}},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, rootCert, &certKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	rootPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})
	pool := x509.NewCertPool()
	pool.AddCert(rootCert)
	return pool, string(leafPEM) + string(rootPEM)
}

func TestAgentEnrollVerifiesAttestation(t *testing.T) {
	issuer, err := pki.NewIssuerForTest()
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "dev-1"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	roots, chain := attestationFixture(t, key, []byte("nonce-1"))
	f := &fakeAgentEnroll{out: store.EnrolledDevice{
		DeviceID: "dev-1", TenantID: "00000000-0000-0000-0000-000000000011", GroupID: "grp-1",
		Credential: "secret", CredentialUntil: time.Now().Add(time.Hour),
	}}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, DeviceIssuer: issuer, AttestationRoots: roots, Now: time.Now})
	body := `{"device":{"device_key":"TC22-A","platform":"android","enrollment_nonce":"nonce-1","attestation_chain":` + jsonString(chain) +
		`,"csr_der":"` + base64.StdEncoding.EncodeToString(csrDER) + `"}}`
	rr := enrollPost(h, "raw-token", body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if f.issuedCert == nil || f.issuedCert.KeySecurityLevel != "trusted_environment" {
		t.Fatalf("attestation not recorded: %+v", f.issuedCert)
	}
	if !strings.Contains(f.issuedCert.Attestation, "verified_boot_state") {
		t.Fatalf("attestation detail = %q", f.issuedCert.Attestation)
	}

	// Wrong challenge: the nonce does not match the attested one.
	roots2, chain2 := attestationFixture(t, key, []byte("nonce-other"))
	h2 := New(Options{Devices: &fakeReader{}, Enrollment: &fakeAgentEnroll{nonce: "nonce-1", out: store.EnrolledDevice{
		DeviceID: "dev-2", TenantID: "00000000-0000-0000-0000-000000000011", GroupID: "grp-1",
		Credential: "secret", CredentialUntil: time.Now().Add(time.Hour),
	}}, DeviceIssuer: issuer, AttestationRoots: roots2, Now: time.Now})
	bad := `{"device":{"device_key":"TC22-B","platform":"android","enrollment_nonce":"nonce-1","attestation_chain":` + jsonString(chain2) +
		`,"csr_der":"` + base64.StdEncoding.EncodeToString(csrDER) + `"}}`
	if rr := enrollPost(h2, "raw-token", bad); rr.Code != http.StatusBadRequest {
		t.Fatalf("mismatched challenge = %d, want 400", rr.Code)
	}
	// Attestation without a CSR is refused.
	noCsr := `{"device":{"device_key":"TC22-C","platform":"android","enrollment_nonce":"nonce-1","attestation_chain":` + jsonString(chain) + `}}`
	if rr := enrollPost(h, "raw-token", noCsr); rr.Code != http.StatusBadRequest {
		t.Fatalf("attestation without csr = %d, want 400", rr.Code)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
