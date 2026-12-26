package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

const (
	testPolicyID = "00000000-0000-0000-0000-000000000401"
	testGroupID  = "00000000-0000-0000-0000-000000000031"
	testTokenID  = "00000000-0000-0000-0000-000000000501"
)

type fakePolicies struct {
	detail         store.PolicyDetail
	preflight      store.KioskPreflightReport
	err            error
	gotTenant      string
	gotID          string
	gotRevision    int64
	gotRules       string
	gotPreflightIn string
	gotActor       store.AuditActor
	calls          int
}

func (f *fakePolicies) ListPolicies(_ context.Context, tenantID string, _ int, _ string) (store.PolicyPage, error) {
	f.gotTenant = tenantID
	return store.PolicyPage{Policies: []store.Policy{f.detail.Policy}}, f.err
}

func (f *fakePolicies) GetPolicy(_ context.Context, tenantID, id string) (store.PolicyDetail, error) {
	f.gotTenant, f.gotID = tenantID, id
	return f.detail, f.err
}

func (f *fakePolicies) SaveDraft(_ context.Context, tenantID, id string, rev int64, rules []byte, _ time.Time, actor store.AuditActor) (store.PolicyDetail, error) {
	f.calls++
	f.gotTenant, f.gotID, f.gotRevision, f.gotRules, f.gotActor = tenantID, id, rev, string(rules), actor
	return f.detail, f.err
}

func (f *fakePolicies) PublishPolicy(_ context.Context, tenantID, id string, rev int64, _ time.Time, actor store.AuditActor) (store.PolicyDetail, error) {
	f.calls++
	f.gotTenant, f.gotID, f.gotRevision, f.gotActor = tenantID, id, rev, actor
	return f.detail, f.err
}

func (f *fakePolicies) PreflightKiosk(_ context.Context, tenantID, id string, rules []byte, _ time.Time) (store.KioskPreflightReport, error) {
	f.calls++
	f.gotTenant, f.gotID, f.gotPreflightIn = tenantID, id, string(rules)
	return f.preflight, f.err
}

type fakeEnrollment struct {
	issued    store.EnrollmentToken
	list      []store.EnrollmentToken
	err       error
	gotTenant string
	gotReq    store.IssueEnrollment
	gotID     string
	calls     int
}

func (f *fakeEnrollment) IssueEnrollmentToken(_ context.Context, tenantID string, req store.IssueEnrollment, _ time.Time, _ store.AuditActor) (store.EnrollmentToken, error) {
	f.calls++
	f.gotTenant, f.gotReq = tenantID, req
	t := f.issued
	t.GroupID, t.ServerAddress, t.MaxUses = req.GroupID, req.ServerAddress, &req.MaxUses
	exp := req.ExpiresAt
	t.ExpiresAt = &exp
	return t, f.err
}

func (f *fakeEnrollment) IssueEnrollmentTokens(ctx context.Context, tenantID string, reqs []store.IssueEnrollment, now time.Time, actor store.AuditActor) ([]store.EnrollmentToken, error) {
	out := make([]store.EnrollmentToken, 0, len(reqs))
	for _, req := range reqs {
		t, err := f.IssueEnrollmentToken(ctx, tenantID, req, now, actor)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func (f *fakeEnrollment) ListEnrollmentTokens(_ context.Context, tenantID string, _ int, _ string) (store.EnrollmentPage, error) {
	f.gotTenant = tenantID
	return store.EnrollmentPage{Tokens: f.list}, f.err
}

func (f *fakeEnrollment) RevokeEnrollmentToken(_ context.Context, tenantID, id string, now time.Time, _ store.AuditActor) (store.EnrollmentToken, error) {
	f.calls++
	f.gotTenant, f.gotID = tenantID, id
	return store.EnrollmentToken{ID: id, GroupID: testGroupID, RevokedAt: &now, CreatedAt: now}, f.err
}

func (f *fakeEnrollment) RedeemEnrollmentToken(context.Context, string, time.Time) (store.Redemption, error) {
	return store.Redemption{}, errors.New("not used by the HTTP layer")
}

func (f *fakeEnrollment) EnrollDevice(context.Context, string, store.EnrollmentRequest, time.Time) (store.EnrolledDevice, error) {
	return store.EnrolledDevice{}, errors.New("not used by the admin HTTP layer")
}

func (f *fakeEnrollment) AuthenticateDevice(context.Context, string, time.Time) (store.EnrolledDevice, error) {
	return store.EnrolledDevice{}, errors.New("not used by the admin HTTP layer")
}
func (f *fakeEnrollment) AuthenticateDeviceByCert(context.Context, []byte, time.Time) (store.EnrolledDevice, error) {
	return store.EnrolledDevice{}, errors.New("not used by the admin HTTP layer")
}
func (f *fakeEnrollment) IssueDeviceCertificate(context.Context, string, string, store.DeviceCertificate, time.Time) error {
	return errors.New("not used by the admin HTTP layer")
}
func (f *fakeEnrollment) BeginEnrollmentNonce(context.Context, string, time.Time) (string, time.Time, error) {
	return "", time.Time{}, errors.New("not used by the admin HTTP layer")
}
func (f *fakeEnrollment) ConsumeEnrollmentNonce(context.Context, string, string, time.Time) error {
	return errors.New("not used by the admin HTTP layer")
}
func (f *fakeEnrollment) BeginDeviceNonce(context.Context, string, string, time.Time) (string, time.Time, error) {
	return "device-nonce", time.Now().Add(10 * time.Minute), nil
}
func (f *fakeEnrollment) ConsumeDeviceNonce(context.Context, string, string, string, time.Time) error {
	return nil
}

func policyServer(t *testing.T, pol *fakePolicies, en *fakeEnrollment, role string) (http.Handler, *fakeAuth, *http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, role)
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Policies: pol, Enrollment: en, AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login = %d", login.Code)
	}
	return h, fa, login.Result().Cookies()[0]
}

func do(h http.Handler, c *http.Cookie, method, path, body string, hdr ...string) *httptest.ResponseRecorder {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	if c != nil {
		req.AddCookie(c)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func samplePolicy() store.PolicyDetail {
	now := time.Date(2026, 11, 2, 7, 0, 0, 0, time.UTC)
	v := 1
	return store.PolicyDetail{
		Policy: store.Policy{ID: testPolicyID, TenantID: "00000000-0000-0000-0000-000000000011", GroupID: testGroupID, Name: "Warehouse",
			Revision: 3, CreatedAt: now, UpdatedAt: now, PublishedVersion: &v},
		Versions: []store.PolicyVersion{{ID: "00000000-0000-0000-0000-000000000402", VersionNumber: 1, State: "published",
			Rules: []byte(`{"camera":{"disabled":false}}`), PublishedAt: &now, CreatedAt: now}},
	}
}

func TestPolicyReadUsesSessionTenantAndReturnsVersions(t *testing.T) {
	pol := &fakePolicies{detail: samplePolicy()}
	h, fa, c := policyServer(t, pol, &fakeEnrollment{}, "viewer")
	rr := do(h, c, "GET", "/v1/policies/"+testPolicyID+"?tenant_id=00000000-0000-0000-0000-000000000012", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if pol.gotTenant != fa.session.TenantID {
		t.Fatalf("tenant = %q, want the session's", pol.gotTenant)
	}
	var body policyDetailDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || body.Revision != 3 || len(body.Versions) != 1 || body.Versions[0].State != "published" {
		t.Fatalf("body = %s", rr.Body.String())
	}
	if !strings.Contains(string(body.Versions[0].Rules), "camera") {
		t.Fatalf("rules = %s", body.Versions[0].Rules)
	}
	if rr := do(h, c, "GET", "/v1/policies", ""); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"policies"`) {
		t.Fatalf("list = %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(h, c, "GET", "/v1/policies?page_size=0", ""); rr.Code != http.StatusBadRequest {
		t.Fatalf("page_size=0 = %d", rr.Code)
	}
	if rr := do(h, c, "GET", "/v1/policies/not-a-uuid", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("bad id = %d", rr.Code)
	}
	pol.err = store.ErrPolicyNotFound
	if rr := do(h, c, "GET", "/v1/policies/"+testPolicyID, ""); rr.Code != http.StatusNotFound {
		t.Fatalf("missing = %d", rr.Code)
	}
}

func TestPolicyRoleGates(t *testing.T) {
	draft := `{"revision":3,"rules":{"camera":{"disabled":true}}}`
	for _, tc := range []struct {
		role           string
		draft, publish int
	}{
		{"owner", 200, 200},
		{"admin", 200, 200},
		{"operator_manager", 403, 403},
		{"helpdesk", 403, 403},
		{"viewer", 403, 403},
	} {
		t.Run(tc.role, func(t *testing.T) {
			pol := &fakePolicies{detail: samplePolicy()}
			h, _, c := policyServer(t, pol, &fakeEnrollment{}, tc.role)
			if rr := do(h, c, "GET", "/v1/policies", ""); rr.Code != http.StatusOK {
				t.Fatalf("read = %d, every role holds devices.read", rr.Code)
			}
			if rr := do(h, c, "PUT", "/v1/policies/"+testPolicyID+"/draft", draft); rr.Code != tc.draft {
				t.Fatalf("draft = %d, want %d", rr.Code, tc.draft)
			}
			if rr := do(h, c, "POST", "/v1/policies/"+testPolicyID+"/publish", `{"revision":3}`); rr.Code != tc.publish {
				t.Fatalf("publish = %d, want %d", rr.Code, tc.publish)
			}
			if tc.draft == 403 && pol.calls != 0 {
				t.Fatalf("store was reached %d times for a forbidden role", pol.calls)
			}
		})
	}
}

func TestPolicyDraftValidationAndConflict(t *testing.T) {
	pol := &fakePolicies{detail: samplePolicy()}
	h, fa, c := policyServer(t, pol, &fakeEnrollment{}, "admin")
	path := "/v1/policies/" + testPolicyID + "/draft"
	for name, body := range map[string]string{
		"not json":        `not json`,
		"missing rev":     `{"rules":{}}`,
		"negative rev":    `{"revision":-1,"rules":{}}`,
		"rules array":     `{"revision":1,"rules":[1,2]}`,
		"rules string":    `{"revision":1,"rules":"x"}`,
		"rules missing":   `{"revision":1}`,
		"unknown field":   `{"revision":1,"rules":{},"tenant_id":"00000000-0000-0000-0000-000000000012"}`,
		"trailing values": `{"revision":1,"rules":{}} {}`,
	} {
		if rr := do(h, c, "PUT", path, body); rr.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, rr.Code)
		}
	}
	if pol.calls != 0 {
		t.Fatalf("store reached on invalid input: %d", pol.calls)
	}
	huge := `{"revision":1,"rules":{"k":"` + strings.Repeat("a", maxPolicyBody) + `"}}`
	if rr := do(h, c, "PUT", path, huge); rr.Code != http.StatusBadRequest {
		t.Fatalf("oversized body = %d", rr.Code)
	}

	rr := do(h, c, "PUT", path, `{"revision":3,"rules":{ "camera" : { "disabled" : true } }}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("save = %d %s", rr.Code, rr.Body.String())
	}
	if pol.gotTenant != fa.session.TenantID || pol.gotRevision != 3 || pol.gotRules != `{"camera":{"disabled":true}}` {
		t.Fatalf("store got tenant=%q rev=%d rules=%q", pol.gotTenant, pol.gotRevision, pol.gotRules)
	}
	if pol.gotActor.Identifier != fa.session.Email || pol.gotActor.ID != fa.session.AdminID || pol.gotActor.Kind != "admin" {
		t.Fatalf("actor = %+v", pol.gotActor)
	}

	pol.err = store.ErrPolicyRevisionConflict
	if rr := do(h, c, "PUT", path, `{"revision":1,"rules":{}}`); rr.Code != http.StatusConflict {
		t.Fatalf("stale save = %d, want 409", rr.Code)
	}
	if rr := do(h, c, "POST", "/v1/policies/"+testPolicyID+"/publish", `{"revision":1}`); rr.Code != http.StatusConflict {
		t.Fatalf("stale publish = %d, want 409", rr.Code)
	}
	pol.err = store.ErrPolicyNoDraft
	if rr := do(h, c, "POST", "/v1/policies/"+testPolicyID+"/publish", `{"revision":3}`); rr.Code != http.StatusConflict {
		t.Fatalf("publish without draft = %d, want 409", rr.Code)
	}
	pol.err = &store.KioskPreflightError{
		Report: store.KioskPreflightReport{
			Ready:                false,
			PublishBlockedReason: store.PublishBlockedAgentUpgradeRequired,
			TargetDeviceCount:    1,
			SatisfiedCount:       0,
			UnmetDevices: []store.KioskPreflightUnmetDevice{{
				DeviceID:   "00000000-0000-0000-0000-0000000000d2",
				DeviceName: "TC52-OLD",
				Reason:     "agent_unsupported",
			}},
		},
	}
	if rr := do(h, c, "POST", "/v1/policies/"+testPolicyID+"/publish", `{"revision":3}`); rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("preflight failed publish = %d, want 422", rr.Code)
	} else {
		var body kioskPreflightErrorResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || body.Status != "kiosk_preflight_failed" || body.Preflight.PublishBlockedReason != store.PublishBlockedAgentUpgradeRequired {
			t.Fatalf("422 body = %s (%v)", rr.Body.String(), err)
		}
		// The 422 names the blocking device so the operator can find and upgrade it.
		if len(body.Preflight.UnmetDevices) != 1 || body.Preflight.UnmetDevices[0].DeviceID != "00000000-0000-0000-0000-0000000000d2" || body.Preflight.UnmetDevices[0].DeviceName != "TC52-OLD" {
			t.Fatalf("422 body must carry the blocking device id and name: %s", rr.Body.String())
		}
	}
	if rr := do(h, c, "POST", "/v1/policies/"+testPolicyID+"/publish", `{}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("publish without revision = %d, want 400", rr.Code)
	}
	pol.err = errors.New("pq: permission denied for table policy")
	rr = do(h, c, "POST", "/v1/policies/"+testPolicyID+"/publish", `{"revision":3}`)
	if rr.Code != http.StatusInternalServerError || strings.Contains(rr.Body.String(), "permission denied") {
		t.Fatalf("storage failure = %d %s", rr.Code, rr.Body.String())
	}
}

func TestPolicyAndEnrollmentWritesRequireOrigin(t *testing.T) {
	pol := &fakePolicies{detail: samplePolicy()}
	en := &fakeEnrollment{}
	h, _, c := policyServer(t, pol, en, "owner")
	evil := []string{"Origin", "https://evil.example"}
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/v1/policies/" + testPolicyID + "/draft", `{"revision":3,"rules":{}}`},
		{"POST", "/v1/policies/" + testPolicyID + "/publish", `{"revision":3}`},
		{"POST", "/v1/enrollment-tokens", `{"group_id":"` + testGroupID + `"}`},
		{"POST", "/v1/enrollment-tokens/" + testTokenID + "/revoke", ""},
	} {
		if rr := do(h, c, tc.method, tc.path, tc.body, evil...); rr.Code != http.StatusForbidden {
			t.Errorf("%s %s from foreign origin = %d", tc.method, tc.path, rr.Code)
		}
	}
	if pol.calls != 0 || en.calls != 0 {
		t.Fatalf("store reached from a foreign origin: policies=%d enrollment=%d", pol.calls, en.calls)
	}
	if rr := do(h, c, "POST", "/v1/policies/"+testPolicyID+"/publish", `{"revision":3}`, "Origin", "http://localhost:5173"); rr.Code != http.StatusOK {
		t.Fatalf("listed origin = %d", rr.Code)
	}
	if rr := do(h, nil, "POST", "/v1/enrollment-tokens", `{"group_id":"`+testGroupID+`"}`); rr.Code != http.StatusUnauthorized {
		t.Fatalf("no session = %d", rr.Code)
	}
}

func TestEnrollmentIssueReturnsRawTokenOnce(t *testing.T) {
	created := time.Now().UTC()
	en := &fakeEnrollment{issued: store.EnrollmentToken{ID: testTokenID, TenantID: "00000000-0000-0000-0000-000000000011", CreatedAt: created}}
	h, fa, c := policyServer(t, &fakePolicies{}, en, "admin")
	before := time.Now()
	rr := do(h, c, "POST", "/v1/enrollment-tokens", `{"group_id":"`+testGroupID+`"}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("issue = %d %s", rr.Code, rr.Body.String())
	}
	var body issueEnrollmentResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Token) < 43 {
		t.Fatalf("raw token too short: %q", body.Token)
	}
	// The store receives only the hash of what the caller got, never the raw token.
	if string(en.gotReq.TokenHash) != string(store.HashEnrollmentToken(body.Token)) {
		t.Fatal("stored hash does not match the returned raw token")
	}
	if en.gotTenant != fa.session.TenantID || en.gotReq.MaxUses != 1 || en.gotReq.ServerAddress == "" {
		t.Fatalf("defaults: tenant=%q req=%+v", en.gotTenant, en.gotReq)
	}
	if ttl := en.gotReq.ExpiresAt.Sub(before); ttl < 24*time.Hour-time.Minute || ttl > 24*time.Hour+time.Minute {
		t.Fatalf("default ttl = %v, want 24h", ttl)
	}
	if body.Status != "active" || body.MaxUses == nil || *body.MaxUses != 1 {
		t.Fatalf("issue body = %s", rr.Body.String())
	}

	// A second issue produces a different secret.
	rr2 := do(h, c, "POST", "/v1/enrollment-tokens", `{"group_id":"`+testGroupID+`","ttl_seconds":604800,"max_uses":25}`)
	var body2 issueEnrollmentResponse
	_ = json.Unmarshal(rr2.Body.Bytes(), &body2)
	if rr2.Code != http.StatusCreated || body2.Token == body.Token || en.gotReq.MaxUses != 25 {
		t.Fatalf("second issue = %d %s", rr2.Code, rr2.Body.String())
	}

	// Listing never carries a token field.
	exp := created.Add(time.Hour)
	one := 1
	en.list = []store.EnrollmentToken{{ID: testTokenID, GroupID: testGroupID, ServerAddress: "http://example", ExpiresAt: &exp, MaxUses: &one, CreatedAt: created}}
	rr = do(h, c, "GET", "/v1/enrollment-tokens", "")
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), `"token":`) || !strings.Contains(rr.Body.String(), `"tokens"`) {
		t.Fatalf("list = %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), body.Token) || strings.Contains(rr.Body.String(), "token_hash") {
		t.Fatalf("list leaked a secret: %s", rr.Body.String())
	}
}

func TestEnrollmentValidationAndRoleGates(t *testing.T) {
	en := &fakeEnrollment{}
	h, _, c := policyServer(t, &fakePolicies{}, en, "owner")
	for name, body := range map[string]string{
		"not json":      `{`,
		"bad group":     `{"group_id":"nope"}`,
		"ttl too long":  `{"group_id":"` + testGroupID + `","ttl_seconds":604801}`,
		"ttl too short": `{"group_id":"` + testGroupID + `","ttl_seconds":59}`,
		"zero uses":     `{"group_id":"` + testGroupID + `","max_uses":0}`,
		"unknown field": `{"group_id":"` + testGroupID + `","tenant_id":"x"}`,
	} {
		if rr := do(h, c, "POST", "/v1/enrollment-tokens", body); rr.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, rr.Code)
		}
	}
	if en.calls != 0 {
		t.Fatalf("store reached on invalid input")
	}
	en.err = store.ErrGroupNotFound
	if rr := do(h, c, "POST", "/v1/enrollment-tokens", `{"group_id":"`+testGroupID+`"}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("foreign group = %d, want 400", rr.Code)
	}
	en.err = store.ErrEnrollmentNotFound
	if rr := do(h, c, "POST", "/v1/enrollment-tokens/"+testTokenID+"/revoke", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("revoke missing = %d", rr.Code)
	}
	en.err = nil
	if rr := do(h, c, "POST", "/v1/enrollment-tokens/"+testTokenID+"/revoke", ""); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"status":"revoked"`) {
		t.Fatalf("revoke = %d %s", rr.Code, rr.Body.String())
	}

	for _, role := range []string{"operator_manager", "helpdesk", "viewer"} {
		en := &fakeEnrollment{}
		h, _, c := policyServer(t, &fakePolicies{}, en, role)
		for _, tc := range []struct{ method, path, body string }{
			{"GET", "/v1/enrollment-tokens", ""},
			{"POST", "/v1/enrollment-tokens", `{"group_id":"` + testGroupID + `"}`},
			{"POST", "/v1/enrollment-tokens/" + testTokenID + "/revoke", ""},
		} {
			if rr := do(h, c, tc.method, tc.path, tc.body); rr.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", role, tc.method, tc.path, rr.Code)
			}
		}
		if en.calls != 0 {
			t.Errorf("%s reached the store", role)
		}
	}
}

func TestKioskPreflightEndpoint(t *testing.T) {
	ver := "0.2.0-pr1"
	verCode := int64(2)
	pol := &fakePolicies{
		detail: samplePolicy(),
		preflight: store.KioskPreflightReport{
			Ready:                false,
			PublishBlockedReason: store.PublishBlockedAgentUpgradeRequired,
			TargetDeviceCount:    2,
			SatisfiedCount:       1,
			OfflineCachedCount:   1,
			UnmetDevices: []store.KioskPreflightUnmetDevice{{
				DeviceID:         "00000000-0000-0000-0000-0000000000d1",
				DeviceName:       "TC52-001",
				AgentVersion:     &ver,
				AgentVersionCode: &verCode,
				ConnectionState:  "online",
				Reason:           "agent_unsupported",
				UnmetItems:       []store.KioskPreflightUnmetItem{{Type: "category", Category: "camera", Reason: "agent_unsupported"}},
			}},
		},
	}
	h, _, c := policyServer(t, pol, &fakeEnrollment{}, "admin")
	path := "/v1/policies/" + testPolicyID + "/kiosk-preflight"

	if rr := do(h, c, "POST", path, `{"rules":{"kiosk":{"items":[{"type":"category","category":"camera"}]}}}`); rr.Code != http.StatusOK {
		t.Fatalf("preflight = %d %s", rr.Code, rr.Body.String())
	} else if !strings.Contains(rr.Body.String(), `"publish_blocked_reason":"agent_upgrade_required"`) ||
		!strings.Contains(rr.Body.String(), `"agent_version":"0.2.0-pr1"`) ||
		!strings.Contains(rr.Body.String(), `"device_id":"00000000-0000-0000-0000-0000000000d1"`) ||
		!strings.Contains(rr.Body.String(), `"device_name":"TC52-001"`) {
		t.Fatalf("missing guardrail/agent_version/device fields: %s", rr.Body.String())
	}
	if !strings.Contains(pol.gotPreflightIn, `"camera"`) {
		t.Fatalf("rules not forwarded: %q", pol.gotPreflightIn)
	}

	if rr := do(h, c, "POST", path, `{}`); rr.Code != http.StatusOK || pol.gotPreflightIn != "" {
		t.Fatalf("empty rules preflight = %d got=%q", rr.Code, pol.gotPreflightIn)
	}
	if rr := do(h, c, "POST", path, `{"rules":{"kiosk":{}}}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid rules = %d, want 400", rr.Code)
	}
	if rr := do(h, c, "POST", "/v1/policies/not-a-uuid/kiosk-preflight", `{}`); rr.Code != http.StatusNotFound {
		t.Fatalf("bad id = %d, want 404", rr.Code)
	}
}

func TestPublishPolicyWithPrerequisitesRequiresPublishAndCommandCaps(t *testing.T) {
	now := time.Date(2026, 12, 3, 2, 0, 0, 0, time.UTC)
	pol := &fakePolicies{
		detail: store.PolicyDetail{
			Policy: store.Policy{
				ID: testPolicyID, TenantID: "00000000-0000-0000-0000-000000000011",
				GroupID: testGroupID, Name: "Kiosk Prereq", Revision: 3, CreatedAt: now, UpdatedAt: now,
			},
			Versions: []store.PolicyVersion{{
				ID: "00000000-0000-0000-0000-000000000402", VersionNumber: 2, State: "draft",
				Rules:     []byte(`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}],"prerequisites":[{"for_type":"package","package":"com.sli.qc","release_id":"00000000-0000-0000-0000-0000000000b1"}]}}`),
				CreatedAt: now,
			}},
		},
	}
	// helpdesk holds CapDevicesCommand but lacks CapPoliciesPublish -> 403.
	hHelp, _, cHelp := policyServer(t, pol, &fakeEnrollment{}, "helpdesk")
	if rr := do(hHelp, cHelp, "POST", "/v1/policies/"+testPolicyID+"/publish", `{"revision":3}`); rr.Code != http.StatusForbidden {
		t.Fatalf("helpdesk publish status = %d, want 403", rr.Code)
	}
	// owner/admin holds both CapPoliciesPublish and CapDevicesCommand -> 200.
	hAdmin, _, cAdmin := policyServer(t, pol, &fakeEnrollment{}, "admin")
	if rr := do(hAdmin, cAdmin, "POST", "/v1/policies/"+testPolicyID+"/publish", `{"revision":3}`); rr.Code != http.StatusOK {
		t.Fatalf("admin publish status = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}
}
