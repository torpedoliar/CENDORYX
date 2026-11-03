package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/pki"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeAgentEnroll struct {
	out          store.EnrolledDevice
	err          error
	gotKey       string
	calls        int
	issuedCert   *store.DeviceCertificate
	issueCertErr error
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

func (f *fakeAgentEnroll) IssueEnrollmentToken(context.Context, string, store.IssueEnrollment, time.Time, store.AuditActor) (store.EnrollmentToken, error) {
	return store.EnrollmentToken{}, errors.New("not used")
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

// Every refusal must look identical, or the endpoint becomes an oracle for token state.
func TestAgentEnrollRefusalsAreIndistinguishable(t *testing.T) {
	bodies := map[string]string{}
	for name, err := range map[string]error{
		"missing":   store.ErrEnrollmentNotFound,
		"expired":   store.ErrEnrollmentExpired,
		"revoked":   store.ErrEnrollmentRevoked,
		"exhausted": store.ErrEnrollmentExhausted,
		"enrolled":  store.ErrDeviceAlreadyEnrolled,
		"badkey":    store.ErrDeviceKeyInvalid,
	} {
		f := &fakeAgentEnroll{err: err}
		h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now})
		rr := enrollPost(h, "raw-token", `{"device_key":"TC52-1234"}`)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s: status = %d, want 403", name, rr.Code)
		}
		bodies[name] = rr.Body.String()
	}
	ref := bodies["missing"]
	for name, b := range bodies {
		if b != ref {
			t.Fatalf("%s answered %q, others answered %q", name, b, ref)
		}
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
