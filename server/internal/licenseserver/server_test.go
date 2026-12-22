package licenseserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

type testHarness struct {
	t           *testing.T
	store       *MemStore
	box         *secretbox.Box
	authority   *Authority
	handler     http.Handler
	mu          sync.Mutex
	now         time.Time
	ownerEmail  string
	ownerPass   string
	ownerTOTP   string
	opEmail     string
	opPass      string
	opTOTP      string
	viewerEmail string
	viewerPass  string
	viewerTOTP  string
}

func newTestHarness(t *testing.T) *testHarness {
	t.Helper()
	now := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	box := testBox(t)
	st := NewMemStore()
	ctx := context.Background()
	authMgr, err := LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		t.Fatal(err)
	}

	h := &testHarness{
		t:           t,
		store:       st,
		box:         box,
		authority:   authMgr,
		now:         now,
		ownerEmail:  "owner@vendor.example",
		ownerPass:   "owner-secret-password-1",
		opEmail:     "ops@vendor.example",
		opPass:      "operator-secret-password-1",
		viewerEmail: "viewer@vendor.example",
		viewerPass:  "viewer-secret-password-1",
	}
	h.ownerTOTP = h.seedOperator("Owner", h.ownerEmail, h.ownerPass, RoleOwner)
	h.opTOTP = h.seedOperator("Operator", h.opEmail, h.opPass, RoleOperator)
	h.viewerTOTP = h.seedOperator("Viewer", h.viewerEmail, h.viewerPass, RoleViewer)

	h.handler = NewHandler(Options{
		Store:        st,
		Authority:    authMgr,
		Box:          box,
		SessionTTL:   8 * time.Hour,
		LoginPolicy:  auth.DefaultLoginPolicy,
		LoginLimiter: ratelimit.New(50, 120),
		Now: func() time.Time {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.now
		},
	})
	return h
}

func (h *testHarness) advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.now = h.now.Add(d)
}

func (h *testHarness) withOpStepUp(body map[string]any) map[string]any {
	h.t.Helper()
	out := make(map[string]any, len(body)+2)
	for k, v := range body {
		out[k] = v
	}
	if _, ok := out["password"]; !ok {
		h.advance(30 * time.Second)
		h.mu.Lock()
		now := h.now
		h.mu.Unlock()
		code, err := auth.TOTPCode(h.opTOTP, uint64(now.Unix()/30))
		if err != nil {
			h.t.Fatalf("totp step-up: %v", err)
		}
		out["password"] = h.opPass
		out["totp_code"] = code
	}
	return out
}

func (h *testHarness) seedOperator(name, email, pass, role string) string {
	h.t.Helper()
	hash, err := auth.HashPassword(pass)
	if err != nil {
		h.t.Fatal(err)
	}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		h.t.Fatal(err)
	}
	sealed, err := h.box.Seal([]byte(secret), "operator_totp:"+email)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.store.CreateOperator(context.Background(), OperatorCreate{
		Email:            email,
		DisplayName:      name,
		Role:             role,
		PasswordHash:     hash,
		TOTPSecretSealed: sealed,
	}, h.now); err != nil {
		h.t.Fatal(err)
	}
	return secret
}

func (h *testHarness) do(method, path string, body any, cookie *http.Cookie, headers ...string) *httptest.ResponseRecorder {
	h.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if raw, ok := body.(string); ok {
			buf.WriteString(raw)
		} else if err := json.NewEncoder(&buf).Encode(body); err != nil {
			h.t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func (h *testHarness) signIn(email, pass, totpSecret string) *http.Cookie {
	h.t.Helper()
	h.mu.Lock()
	now := h.now
	h.mu.Unlock()
	code, err := auth.TOTPCode(totpSecret, uint64(now.Unix()/30))
	if err != nil {
		h.t.Fatal(err)
	}
	rec := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": email, "password": pass, "totp_code": code,
	}, nil)
	if rec.Code != http.StatusOK {
		h.t.Fatalf("signIn(%s) = %d %s", email, rec.Code, rec.Body.String())
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == SessionCookie {
			return c
		}
	}
	h.t.Fatal("missing session cookie")
	return nil
}

func newInstKeys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pub)
	return pub, priv, hex.EncodeToString(sum[:])
}

func TestOperatorAuth2FAAndThrottling(t *testing.T) {
	h := newTestHarness(t)

	if rec := h.do(http.MethodGet, "/v1/customers", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/customers = %d, want 401", rec.Code)
	}

	// Missing TOTP rejected even when password is valid (2FA is mandatory).
	if rec := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": h.ownerEmail, "password": h.ownerPass,
	}, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing totp = %d, want 401", rec.Code)
	}

	// Wrong TOTP rejected.
	if rec := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": h.ownerEmail, "password": h.ownerPass, "totp_code": "000000",
	}, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong totp = %d, want 401", rec.Code)
	}

	// Repeated failed attempts lock the operator email.
	for i := 0; i < 4; i++ {
		_ = h.do(http.MethodPost, "/v1/auth/login", map[string]string{
			"email": h.ownerEmail, "password": "wrong-password-1234", "totp_code": "123456",
		}, nil)
	}
	if rec := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": h.ownerEmail, "password": "wrong-password-1234", "totp_code": "123456",
	}, nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("throttled login = %d, want 429", rec.Code)
	}

	// Advance past lockout and sign in successfully.
	h.advance(2 * time.Minute)
	cookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("weak session cookie flags: %+v", cookie)
	}

	me := h.do(http.MethodGet, "/v1/auth/me", nil, cookie)
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), h.ownerEmail) {
		t.Fatalf("/v1/auth/me = %d %s", me.Code, me.Body.String())
	}

	// Logout revokes session.
	if out := h.do(http.MethodPost, "/v1/auth/logout", nil, cookie); out.Code != http.StatusNoContent {
		t.Fatalf("logout = %d, want 204", out.Code)
	}
	if after := h.do(http.MethodGet, "/v1/auth/me", nil, cookie); after.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout = %d, want 401", after.Code)
	}

	// Deactivated operator cannot sign in.
	inactSecret := h.seedOperator("Disabled", "disabled@vendor.example", "disabled-password-123", RoleOperator)
	ops, _ := h.store.ListOperators(context.Background())
	var disabledID string
	for _, op := range ops {
		if op.Email == "disabled@vendor.example" {
			disabledID = op.ID
		}
	}
	activeFalse := false
	if _, err := h.store.UpdateOperator(context.Background(), disabledID, OperatorUpdate{Active: &activeFalse}, h.now); err != nil {
		t.Fatal(err)
	}
	code, _ := auth.TOTPCode(inactSecret, uint64(h.now.Unix()/30))
	if rec := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": "disabled@vendor.example", "password": "disabled-password-123", "totp_code": code,
	}, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("inactive login = %d, want 401", rec.Code)
	}
}

func TestOperatorRBACAndCSRF(t *testing.T) {
	h := newTestHarness(t)
	owner := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	operator := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	viewer := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)

	// Cross-origin CSRF attempt rejected even for owner.
	if rec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Evil"}, owner, "Origin", "https://evil.example"); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin mutation = %d, want 403", rec.Code)
	}

	// Viewer: read allowed, mutations denied.
	for _, p := range []string{"/v1/customers", "/v1/installations", "/v1/activation-codes", "/v1/audit", "/v1/authority-keys"} {
		if rec := h.do(http.MethodGet, p, nil, viewer); rec.Code != http.StatusOK {
			t.Fatalf("viewer GET %s = %d, want 200", p, rec.Code)
		}
	}
	for _, m := range []struct{ method, path string }{
		{http.MethodPost, "/v1/customers"},
		{http.MethodPost, "/v1/activation-codes"},
		{http.MethodPost, "/v1/installations/11111111-1111-4111-8111-111111111111/licenses"},
		{http.MethodPost, "/v1/licenses/11111111-1111-4111-8111-111111111111/revoke"},
		{http.MethodPost, "/v1/offline/sign"},
		{http.MethodPost, "/v1/operators"},
		{http.MethodPost, "/v1/authority-keys/rotate"},
	} {
		if rec := h.do(m.method, m.path, map[string]any{}, viewer); rec.Code != http.StatusForbidden {
			t.Fatalf("viewer %s %s = %d, want 403", m.method, m.path, rec.Code)
		}
	}

	// Operator: can manage customers, denied on operator management & key rotation.
	if rec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "PT Operator"}, operator); rec.Code != http.StatusCreated {
		t.Fatalf("operator create customer = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodGet, "/v1/operators", nil, operator); rec.Code != http.StatusForbidden {
		t.Fatalf("operator GET /v1/operators = %d, want 403", rec.Code)
	}
	if rec := h.do(http.MethodPost, "/v1/operators", map[string]any{}, operator); rec.Code != http.StatusForbidden {
		t.Fatalf("operator POST /v1/operators = %d, want 403", rec.Code)
	}
	if rec := h.do(http.MethodPost, "/v1/authority-keys/rotate", map[string]any{}, operator); rec.Code != http.StatusForbidden {
		t.Fatalf("operator rotate key = %d, want 403", rec.Code)
	}

	// Owner: can create operator (returns TOTP secret when enable_2fa=true) and rotate key.
	opRec := h.do(http.MethodPost, "/v1/operators", map[string]any{
		"email": "newop@vendor.example", "display_name": "New Op", "role": RoleOperator, "password": "strong-password-123", "enable_2fa": true,
	}, owner)
	if opRec.Code != http.StatusCreated || !strings.Contains(opRec.Body.String(), "totp_secret") {
		t.Fatalf("owner create operator = %d %s", opRec.Code, opRec.Body.String())
	}
	h.advance(30 * time.Second)
	totpOwner, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	if rot := h.do(http.MethodPost, "/v1/authority-keys/rotate", map[string]any{
		"password":  h.ownerPass,
		"totp_code": totpOwner,
	}, owner); rot.Code != http.StatusCreated {
		t.Fatalf("owner rotate = %d %s", rot.Code, rot.Body.String())
	}
}

func TestActivationCodeOneTimeAndSignedActivate(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	// Create customer "PT X".
	custRec := h.do(http.MethodPost, "/v1/customers", map[string]string{
		"name": "PT X", "contact_name": "Budi", "contact_email": "budi@ptx.example",
	}, op)
	if custRec.Code != http.StatusCreated {
		t.Fatalf("create customer = %d %s", custRec.Code, custRec.Body.String())
	}
	var cust Customer
	_ = json.Unmarshal(custRec.Body.Bytes(), &cust)

	// Create one-time activation code.
	codeRec := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": cust.ID, "label": "Site 1", "seats": 100, "edition": "enterprise", "term": "annual", "duration_months": 12, "valid_hours": 48,
	}, op)
	if codeRec.Code != http.StatusCreated {
		t.Fatalf("create code = %d %s", codeRec.Code, codeRec.Body.String())
	}
	var createdCode struct {
		Code           string         `json:"code"`
		ActivationCode ActivationCode `json:"activation_code"`
	}
	if err := json.Unmarshal(codeRec.Body.Bytes(), &createdCode); err != nil || createdCode.Code == "" {
		t.Fatalf("decode code = %v %s", err, codeRec.Body.String())
	}

	// Listing codes must never leak the raw secret code.
	listCodes := h.do(http.MethodGet, "/v1/activation-codes", nil, op)
	if strings.Contains(listCodes.Body.String(), createdCode.Code) {
		t.Fatal("activation code secret leaked in list response")
	}

	// Tampered signature rejected without consuming the code.
	pub, priv, fp := newInstKeys(t)
	instID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	badReq, err := SignActivationRequest(ActivationPayload{
		ActivationCode: createdCode.Code,
		InstanceID:     instID,
		PublicKey:      base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint: fp,
		Name:           "PT X Prod",
		Platform:       "linux",
		Region:         "id-jkt",
		ServerVersion:  "0.2.0",
		Timestamp:      h.now.Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	badReq.Name = "Tampered Name"
	if rec := h.do(http.MethodPost, "/v1/installations/activate", badReq, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("tampered activate = %d, want 401", rec.Code)
	}

	// Valid signed activation succeeds and returns verifiable v2 license.
	goodReq, err := SignActivationRequest(ActivationPayload{
		ActivationCode: createdCode.Code,
		InstanceID:     instID,
		PublicKey:      base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint: fp,
		Name:           "PT X Prod",
		Platform:       "linux",
		Region:         "id-jkt",
		ServerVersion:  "0.2.0",
		Timestamp:      h.now.Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	actRec := h.do(http.MethodPost, "/v1/installations/activate", goodReq, nil)
	if actRec.Code != http.StatusCreated {
		t.Fatalf("activate = %d %s", actRec.Code, actRec.Body.String())
	}
	var actResp struct {
		Installation Installation    `json:"installation"`
		License      json.RawMessage `json:"license"`
	}
	if err := json.Unmarshal(actRec.Body.Bytes(), &actResp); err != nil {
		t.Fatal(err)
	}
	lp, err := license.VerifyForInstallation(actResp.License, h.authority.KeyRing(), instID, fp)
	if err != nil {
		t.Fatalf("issued license failed VerifyForInstallation: %v", err)
	}
	if lp.Seats != 100 || lp.Edition != "enterprise" {
		t.Fatalf("license payload = %+v", lp)
	}

	// Second use of the same activation code is rejected (409).
	_, priv2, fp2 := newInstKeys(t)
	pub2 := priv2.Public().(ed25519.PublicKey)
	reuseReq, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: createdCode.Code,
		InstanceID:     "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
		PublicKey:      base64.StdEncoding.EncodeToString(pub2),
		KeyFingerprint: fp2,
		Timestamp:      h.now.Format(time.RFC3339),
	}, priv2)
	if rec := h.do(http.MethodPost, "/v1/installations/activate", reuseReq, nil); rec.Code != http.StatusConflict {
		t.Fatalf("reuse activation code = %d, want 409", rec.Code)
	}

	// Expired code rejected (410).
	expRec := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": cust.ID, "seats": 10, "edition": "essential", "term": "monthly", "duration_months": 1, "valid_hours": 1,
	}, op)
	var expCode struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(expRec.Body.Bytes(), &expCode)
	h.advance(2 * time.Hour)
	expReq, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: expCode.Code,
		InstanceID:     "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
		PublicKey:      base64.StdEncoding.EncodeToString(pub2),
		KeyFingerprint: fp2,
		Timestamp:      h.now.Format(time.RFC3339),
	}, priv2)
	if rec := h.do(http.MethodPost, "/v1/installations/activate", expReq, nil); rec.Code != http.StatusGone {
		t.Fatalf("expired code activate = %d, want 410", rec.Code)
	}

	// Revoked code rejected (410).
	revCreate := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": cust.ID, "seats": 10, "edition": "essential", "term": "monthly", "duration_months": 1, "valid_hours": 24,
	}, op)
	var revCode struct {
		Code           string         `json:"code"`
		ActivationCode ActivationCode `json:"activation_code"`
	}
	_ = json.Unmarshal(revCreate.Body.Bytes(), &revCode)
	if rec := h.do(http.MethodPost, "/v1/activation-codes/"+revCode.ActivationCode.ID+"/revoke", map[string]any{}, op); rec.Code != http.StatusOK {
		t.Fatalf("revoke code = %d %s", rec.Code, rec.Body.String())
	}
	revReq, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: revCode.Code,
		InstanceID:     "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
		PublicKey:      base64.StdEncoding.EncodeToString(pub2),
		KeyFingerprint: fp2,
		Timestamp:      h.now.Format(time.RFC3339),
	}, priv2)
	if rec := h.do(http.MethodPost, "/v1/installations/activate", revReq, nil); rec.Code != http.StatusGone {
		t.Fatalf("revoked code activate = %d, want 410", rec.Code)
	}
}

func TestSignedCheckinRevocationAndDuplicateWarning(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	// Setup customer + installation via activation.
	custRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "PT Checkin"}, op)
	var cust Customer
	_ = json.Unmarshal(custRec.Body.Bytes(), &cust)
	codeRec := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": cust.ID, "seats": 50, "edition": "professional", "term": "monthly", "duration_months": 1, "valid_hours": 24,
	}, op)
	var createdCode struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(codeRec.Body.Bytes(), &createdCode)

	pub, priv, fp := newInstKeys(t)
	instID := "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	actReq, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: createdCode.Code,
		InstanceID:     instID,
		PublicKey:      base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint: fp,
		Name:           "Site Checkin",
		Platform:       "windows",
		Timestamp:      h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/activate", actReq, nil); rec.Code != http.StatusCreated {
		t.Fatalf("activate = %d %s", rec.Code, rec.Body.String())
	}

	// Bad signature check-in rejected.
	ciBad, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, ServerVersion: "0.2.0", AgentVersion: "0.2.0-agent",
		DeviceCount: 12, SeatsUsed: 12, LicenseState: "valid", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	ciBad.DeviceCount = 999
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", ciBad, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("tampered checkin = %d, want 401", rec.Code)
	}

	// Stale timestamp (> 15 min) rejected.
	ciStale, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, Timestamp: h.now.Add(-20 * time.Minute).Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", ciStale, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("stale checkin = %d, want 401", rec.Code)
	}

	// Valid check-in updates telemetry and returns license + expiring_soon (1 month = <= 30d or close).
	h.advance(5 * 24 * time.Hour)
	ciOK, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, ServerVersion: "0.2.0", AgentVersion: "0.2.0-agent",
		DeviceCount: 18, SeatsUsed: 18, LicenseState: "valid", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	ciRec := h.do(http.MethodPost, "/v1/installations/checkin", ciOK, nil)
	if ciRec.Code != http.StatusOK {
		t.Fatalf("checkin = %d %s", ciRec.Code, ciRec.Body.String())
	}
	var ciResp CheckInResponse
	if err := json.Unmarshal(ciRec.Body.Bytes(), &ciResp); err != nil {
		t.Fatal(err)
	}
	if ciResp.Revoked || len(ciResp.License) == 0 {
		t.Fatalf("unexpected checkin response: %+v", ciResp)
	}
	// The response must authenticate all fields, including revocation, and bind
	// to the exact request so a stale response cannot replace a current one.
	var signed struct {
		KeyID     string `json:"key_id"`
		Signature string `json:"signature"`
	}
	if err := json.Unmarshal(ciRec.Body.Bytes(), &signed); err != nil {
		t.Fatal(err)
	}
	if signed.KeyID != "k1" || signed.Signature == "" {
		t.Fatalf("check-in response has no authority signature: key_id %q", signed.KeyID)
	}
	if err := ciResp.Verify(ciOK, h.authority.KeyRing()); err != nil {
		t.Fatalf("check-in response verification: %v", err)
	}
	if err := ciResp.Verify(ciStale, h.authority.KeyRing()); err == nil {
		t.Fatal("response accepted for another request")
	}
	tampered := ciResp
	tampered.Revoked = true
	if err := tampered.Verify(ciOK, h.authority.KeyRing()); err == nil {
		t.Fatal("response accepted after revocation field changed")
	}
	if _, err := license.VerifyForInstallation(ciResp.License, h.authority.KeyRing(), instID, fp); err != nil {
		t.Fatalf("checkin license failed verify: %v", err)
	}

	// Installation list reflects telemetry & expiring_soon (monthly license minus 5 days < 30 days).
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	instList := h.do(http.MethodGet, "/v1/installations", nil, op)
	if instList.Code != http.StatusOK {
		t.Fatalf("GET /v1/installations = %d %s", instList.Code, instList.Body.String())
	}
	var listWrap struct {
		Installations []Installation `json:"installations"`
	}
	_ = json.Unmarshal(instList.Body.Bytes(), &listWrap)
	if len(listWrap.Installations) != 1 || listWrap.Installations[0].DeviceCount != 18 || !listWrap.Installations[0].ExpiringSoon {
		t.Fatalf("unexpected installation list: %+v", listWrap.Installations)
	}

	// Renew/upgrade to perpetual enterprise 200 seats.
	issRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 200, "edition": "enterprise", "term": "perpetual", "maintenance_months": 24,
	}), op)
	if issRec.Code != http.StatusCreated {
		t.Fatalf("issue perpetual = %d %s", issRec.Code, issRec.Body.String())
	}
	var issued IssuedLicense
	_ = json.Unmarshal(issRec.Body.Bytes(), &issued)

	ci2, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, ServerVersion: "0.2.0", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	ci2Rec := h.do(http.MethodPost, "/v1/installations/checkin", ci2, nil)
	var ci2Resp CheckInResponse
	_ = json.Unmarshal(ci2Rec.Body.Bytes(), &ci2Resp)
	lp2, err := license.VerifyForInstallation(ci2Resp.License, h.authority.KeyRing(), instID, fp)
	if err != nil || lp2.Seats != 200 || lp2.Term != "perpetual" {
		t.Fatalf("renewed license check = %+v err=%v", lp2, err)
	}

	// Revoke license -> recorded and check-in reports revoked=true.
	h.advance(30 * time.Second)
	totpRev, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	revRec := h.do(http.MethodPost, "/v1/licenses/"+issued.ID+"/revoke", map[string]any{"reason": "contract cancelled", "password": h.opPass, "totp_code": totpRev}, op)
	if revRec.Code != http.StatusOK {
		t.Fatalf("revoke license = %d %s", revRec.Code, revRec.Body.String())
	}
	ci3, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, ServerVersion: "0.2.0", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	ci3Rec := h.do(http.MethodPost, "/v1/installations/checkin", ci3, nil)
	var ci3Resp CheckInResponse
	_ = json.Unmarshal(ci3Rec.Body.Bytes(), &ci3Resp)
	if !ci3Resp.Revoked || ci3Resp.RevokedReason != "contract cancelled" || len(ci3Resp.License) != 0 {
		t.Fatalf("revoked checkin response = %+v", ci3Resp)
	}

	// Unauthenticated check-in with wrong key returns 401 without mutating duplicate_warning or audit log.
	_, roguePriv, rogueFP := newInstKeys(t)
	rogueCI, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: rogueFP, Timestamp: h.now.Format(time.RFC3339),
	}, roguePriv)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", rogueCI, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("rogue key checkin = %d, want 401", rec.Code)
	}
	instAfter := h.do(http.MethodGet, "/v1/installations/"+instID, nil, op)
	var gotInst Installation
	_ = json.Unmarshal(instAfter.Body.Bytes(), &gotInst)
	if gotInst.DuplicateWarning {
		t.Fatalf("expected DuplicateWarning=false after unauthenticated key mismatch check-in, got %+v", gotInst)
	}

	// Audit log contains revocation and no unauthenticated duplicate_identity mutation.
	aud := h.do(http.MethodGet, "/v1/audit", nil, op)
	if !strings.Contains(aud.Body.String(), "license.revoke") {
		t.Fatalf("audit missing license.revoke: %s", aud.Body.String())
	}
	if strings.Contains(aud.Body.String(), "installation.duplicate_identity") {
		t.Fatalf("unauthenticated check-in must not write installation.duplicate_identity: %s", aud.Body.String())
	}
}

func TestCheckInPersistsLastUpdateStatus(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	custRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "PT Update Status"}, op)
	var cust Customer
	if err := json.Unmarshal(custRec.Body.Bytes(), &cust); custRec.Code != http.StatusCreated || err != nil {
		t.Fatalf("create customer: %d %v", custRec.Code, err)
	}
	codeRec := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": cust.ID, "seats": 10, "edition": "professional", "term": "monthly", "duration_months": 1, "valid_hours": 24,
	}, op)
	var code struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(codeRec.Body.Bytes(), &code); codeRec.Code != http.StatusCreated || err != nil {
		t.Fatalf("create activation code: %d %v", codeRec.Code, err)
	}

	instID := "ffffffff-ffff-4fff-8fff-ffffffffffff"
	pub, priv, fp := newInstKeys(t)
	actReq, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: code.Code,
		InstanceID:     instID,
		PublicKey:      base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint: fp,
		Name:           "Update Status Site",
		Platform:       "linux",
		Timestamp:      h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/activate", actReq, nil); rec.Code != http.StatusCreated {
		t.Fatalf("activate = %d %s", rec.Code, rec.Body.String())
	}

	// Invalid last_update_status rejected with 400.
	badStatus, _ := SignCheckIn(CheckInPayload{
		InstanceID:       instID,
		KeyFingerprint:   fp,
		LastUpdateStatus: "bogus",
		Timestamp:        h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", badStatus, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid last_update_status = %d %s, want 400", rec.Code, rec.Body.String())
	}

	updAt := h.now.Add(-5 * time.Minute).UTC().Truncate(time.Second)
	ci, _ := SignCheckIn(CheckInPayload{
		InstanceID:        instID,
		KeyFingerprint:    fp,
		ServerVersion:     "0.3.0",
		DeviceCount:       5,
		SeatsUsed:         5,
		LicenseState:      "valid",
		LastUpdateStatus:  "succeeded",
		LastUpdateVersion: "0.3.0",
		LastUpdateAt:      updAt.Format(time.RFC3339),
		Timestamp:         h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", ci, nil); rec.Code != http.StatusOK {
		t.Fatalf("checkin = %d %s", rec.Code, rec.Body.String())
	}

	got, err := h.store.GetInstallation(context.Background(), instID, h.now)
	if err != nil {
		t.Fatalf("GetInstallation: %v", err)
	}
	if got.LastUpdateStatus != "succeeded" || got.LastUpdateVersion != "0.3.0" || got.LastUpdateAt == nil || !got.LastUpdateAt.Equal(updAt) {
		t.Fatalf("last update fields = status:%q version:%q at:%v, want succeeded / 0.3.0 / %v",
			got.LastUpdateStatus, got.LastUpdateVersion, got.LastUpdateAt, updAt)
	}
}

func TestOfflineSignRequest(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	custRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "PT Offline"}, op)
	var cust Customer
	_ = json.Unmarshal(custRec.Body.Bytes(), &cust)

	pub, priv, fp := newInstKeys(t)
	instID := "ffffffff-ffff-4fff-8fff-ffffffffffff"
	offReq, err := ExportOfflineRequest(identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}, "0.2.0", h.now)
	if err != nil {
		t.Fatal(err)
	}

	// Tampered request fails verification.
	bad := offReq
	bad.Name = "Tampered"
	if rec := h.do(http.MethodPost, "/v1/offline/sign", map[string]any{
		"customer_id": cust.ID, "seats": 30, "edition": "professional", "term": "annual", "months": 12, "request": bad,
	}, op); rec.Code != http.StatusBadRequest {
		t.Fatalf("tampered offline sign = %d, want 400", rec.Code)
	}

	// Valid request returns signed v2 license bound to the installation.
	rec := h.do(http.MethodPost, "/v1/offline/sign", h.withOpStepUp(map[string]any{
		"customer_id": cust.ID, "seats": 30, "edition": "professional", "term": "annual", "months": 12, "request": offReq,
	}), op)
	if rec.Code != http.StatusCreated {
		t.Fatalf("offline sign = %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Installation Installation    `json:"installation"`
		License      json.RawMessage `json:"license"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	got, err := license.VerifyForInstallation(resp.License, h.authority.KeyRing(), instID, fp)
	if err != nil {
		t.Fatalf("offline license verify failed: %v", err)
	}
	if got.Seats != 30 || got.Edition != "professional" {
		t.Fatalf("offline license payload = %+v", got)
	}
}
