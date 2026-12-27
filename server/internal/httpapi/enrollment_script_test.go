package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/agentapk"
	"github.com/cendoryx/cendoryx/server/internal/apkinfo/apkinfotest"
	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type scriptAuditEvent struct {
	tenantID string
	actor    store.AuditActor
	action   string
	details  map[string]string
}

type capturingAudit struct {
	fakeAudit
	events []scriptAuditEvent
}

func (c *capturingAudit) RecordAdminAudit(_ context.Context, tenantID string, actor store.AuditActor, action string, details map[string]string, _ time.Time) error {
	copyDetails := make(map[string]string, len(details))
	for k, v := range details {
		copyDetails[k] = v
	}
	c.events = append(c.events, scriptAuditEvent{tenantID: tenantID, actor: actor, action: action, details: copyDetails})
	return nil
}

type batchEnrollment struct {
	fakeEnrollment
	reqs []store.IssueEnrollment
	ids  []string
}

func (b *batchEnrollment) IssueEnrollmentToken(ctx context.Context, tenantID string, req store.IssueEnrollment, now time.Time, actor store.AuditActor) (store.EnrollmentToken, error) {
	b.reqs = append(b.reqs, req)
	t, err := b.fakeEnrollment.IssueEnrollmentToken(ctx, tenantID, req, now, actor)
	if err != nil {
		return t, err
	}
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", len(b.reqs)+500)
	t.ID = id
	b.ids = append(b.ids, id)
	return t, nil
}

func (b *batchEnrollment) IssueEnrollmentTokens(ctx context.Context, tenantID string, reqs []store.IssueEnrollment, now time.Time, actor store.AuditActor) ([]store.EnrollmentToken, error) {
	out := make([]store.EnrollmentToken, 0, len(reqs))
	for _, req := range reqs {
		t, err := b.IssueEnrollmentToken(ctx, tenantID, req, now, actor)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func selfSignedCAPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Cendoryx Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

type scriptTestFixture struct {
	h      http.Handler
	cookie *http.Cookie
	en     *batchEnrollment
	au     *capturingAudit
	tax    *fakeTaxonomy
	apk    *agentapk.Store
	apkRaw []byte
	caPEM  string
}

func newScriptTestServer(t *testing.T, role string, configure func(*Options, *scriptTestFixture)) scriptTestFixture {
	t.Helper()
	dir := t.TempDir()
	apkStore, err := agentapk.Open(filepath.Join(dir, "agent"))
	if err != nil {
		t.Fatal(err)
	}
	rawAPK, _ := apkinfotest.Signed("id.cendoryx.agent", 9, "0.9.0")
	caPEM := selfSignedCAPEM(t)
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, role)
	fa.session = store.Session{
		AdminID:     "admin-1",
		TenantID:    "00000000-0000-0000-0000-000000000011",
		Email:       "owner@example.com",
		DisplayName: "Owner",
		Role:        role,
		ExpiresAt:   time.Now().Add(time.Hour),
	}
	f := scriptTestFixture{
		en: &batchEnrollment{
			fakeEnrollment: fakeEnrollment{
				issued: store.EnrollmentToken{
					ID:        testTokenID,
					TenantID:  fa.session.TenantID,
					CreatedAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC),
				},
			},
		},
		au: &capturingAudit{},
		tax: &fakeTaxonomy{
			groups: store.GroupPage{
				Groups: []store.Group{
					{ID: testGroupID, SiteID: "00000000-0000-0000-0000-000000000021", Name: "Gudang Utama #1", DeviceMode: "dedicated"},
				},
			},
		},
		apk:    apkStore,
		apkRaw: rawAPK,
		caPEM:  caPEM,
	}
	fixedNow := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	opts := Options{
		Auth:           fa,
		Devices:        &fakeReader{},
		Enrollment:     f.en,
		Audit:          f.au,
		Taxonomy:       f.tax,
		AgentAPK:       f.apk,
		AllowedOrigins: []string{"http://localhost:5173"},
		Now:            func() time.Time { return fixedNow },
		AgentPublicURL: "https://10.10.6.9:8443",
		AgentSPKIPins:  []string{"9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70="},
		Network:        fakeNetwork{dashboard: "https://10.10.6.9"},
		NetworkStatus:  func() NetworkStatus { return NetworkStatus{ManagedPKI: true, ServerCAPEM: caPEM} },
	}
	if configure != nil {
		configure(&opts, &f)
	}
	f.h = New(opts)
	now := opts.Now()
	code, _ := auth.TOTPCode(secret, uint64(now.Unix()/30))
	login := loginReq(t, f.h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login = %d", login.Code)
	}
	f.au.events = nil
	f.cookie = login.Result().Cookies()[0]
	return f
}

func seedUploadedAPK(t *testing.T, f scriptTestFixture) agentapk.Meta {
	t.Helper()
	staged := filepath.Join(f.apk.Dir(), "staged.apk")
	if err := os.WriteFile(staged, f.apkRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	meta := agentapk.Meta{
		Package:           "id.cendoryx.agent",
		VersionCode:       9,
		VersionName:       "0.9.0",
		SHA256:            strings.Repeat("a1b2c3d4", 8),
		SizeBytes:         int64(len(f.apkRaw)),
		SignatureChecksum: "2Hu8SBsZ1pdRCrKUG1W-iVGzyo-5a3XpYyEXnwmT8AY",
		SignatureScheme:   3,
		UploadedAt:        time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC),
		UploadedBy:        "owner@example.com",
	}
	if err := f.apk.Replace(staged, meta); err != nil {
		t.Fatal(err)
	}
	return meta
}

func TestValidateProvisioningConfig(t *testing.T) {
	caPEM := selfSignedCAPEM(t)
	valid := provisioningConfig{
		AgentPublicURL:            "https://10.10.6.9:8443",
		ServerSPKIPins:            []string{"9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70="},
		AgentAPKURL:               "https://10.10.6.9/agent/cendoryx-agent.apk",
		AgentAPKSHA256:            strings.Repeat("01234567", 8),
		AgentAPKSignatureChecksum: "2Hu8SBsZ1pdRCrKUG1W-iVGzyo-5a3XpYyEXnwmT8AY",
		ServerCAPEM:               caPEM,
	}
	if issues := validateProvisioningConfig(valid); len(issues) != 0 {
		t.Fatalf("valid config had issues: %+v", issues)
	}
	// Public hostname without embedded CA uses the system trust store cleanly.
	publicHost := valid
	publicHost.AgentAPKURL = "https://cdn.example.com/agent/cendoryx-agent.apk"
	publicHost.ServerCAPEM = ""
	if issues := validateProvisioningConfig(publicHost); len(issues) != 0 {
		t.Fatalf("public host config had issues: %+v", issues)
	}

	cases := []struct {
		name     string
		mutate   func(*provisioningConfig)
		wantCode string
	}{
		{"empty agent url", func(c *provisioningConfig) { c.AgentPublicURL = "" }, "agent_public_url_missing"},
		{"http agent url", func(c *provisioningConfig) { c.AgentPublicURL = "http://10.10.6.9:8443" }, "agent_public_url_not_https"},
		{"localhost agent url", func(c *provisioningConfig) { c.AgentPublicURL = "https://localhost:9443" }, "agent_public_url_localhost"},
		{"127.0.0.1 agent url", func(c *provisioningConfig) { c.AgentPublicURL = "https://127.0.0.1:8443" }, "agent_public_url_localhost"},
		{"ipv6 loopback agent url", func(c *provisioningConfig) { c.AgentPublicURL = "https://[::1]:8443" }, "agent_public_url_localhost"},
		{"0.0.0.0 agent url", func(c *provisioningConfig) { c.AgentPublicURL = "https://0.0.0.0:8443" }, "agent_public_url_localhost"},
		{"subdomain localhost", func(c *provisioningConfig) { c.AgentPublicURL = "https://mdm.localhost:8443" }, "agent_public_url_localhost"},
		{"empty pins", func(c *provisioningConfig) { c.ServerSPKIPins = nil }, "spki_pins_missing"},
		{"empty apk url", func(c *provisioningConfig) { c.AgentAPKURL = ""; c.AgentAPKSHA256 = "" }, "agent_apk_url_missing"},
		{"http apk url", func(c *provisioningConfig) { c.AgentAPKURL = "http://10.10.6.9/agent/cendoryx-agent.apk" }, "agent_apk_url_not_https"},
		{"localhost apk url", func(c *provisioningConfig) { c.AgentAPKURL = "https://localhost/agent/cendoryx-agent.apk" }, "agent_apk_url_localhost"},
		{"private ip apk without ca", func(c *provisioningConfig) { c.ServerCAPEM = "" }, "agent_apk_ca_missing"},
		{"internal hostname apk without ca", func(c *provisioningConfig) {
			c.AgentAPKURL = "https://mdm.internal/agent/cendoryx-agent.apk"
			c.ServerCAPEM = ""
		}, "agent_apk_ca_missing"},
		{"same server-tls host without ca", func(c *provisioningConfig) {
			c.AgentPublicURL = "https://mdm.example.com:8443"
			c.AgentAPKURL = "https://mdm.example.com/agent/cendoryx-agent.apk"
			c.HasPrivateServerTLS = true
			c.ServerCAPEM = ""
		}, "agent_apk_ca_missing"},
		{"ca load error surfaced", func(c *provisioningConfig) {
			c.AgentAPKURL = "https://cdn.example.com/agent/cendoryx-agent.apk"
			c.ServerCAPEM = ""
			c.ServerCAPEMError = "static TLS certificate file could not be read"
		}, "agent_apk_ca_missing"},
		{"missing apk sha256", func(c *provisioningConfig) { c.AgentAPKSHA256 = "" }, "agent_apk_sha256_missing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := valid
			tc.mutate(&cfg)
			issues := validateProvisioningConfig(cfg)
			if len(issues) == 0 || issues[0].Code != tc.wantCode {
				t.Fatalf("issues = %+v, want %q", issues, tc.wantCode)
			}
		})
	}
}

func TestEnrollmentConfigEndpointRBACAndReadiness(t *testing.T) {
	f := newScriptTestServer(t, "admin", func(o *Options, _ *scriptTestFixture) {
		o.AgentPublicURL = "https://localhost:9443"
		o.Network = fakeNetwork{}
	})

	if rr := do(f.h, nil, http.MethodGet, "/v1/enrollment/config", ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /v1/enrollment/config = %d, want 401", rr.Code)
	}
	for _, role := range []string{"viewer", "helpdesk", "operator_manager"} {
		rf := newScriptTestServer(t, role, nil)
		if rr := do(rf.h, rf.cookie, http.MethodGet, "/v1/enrollment/config", ""); rr.Code != http.StatusForbidden {
			t.Fatalf("role %s GET /v1/enrollment/config = %d, want 403", role, rr.Code)
		}
	}

	rr := do(f.h, f.cookie, http.MethodGet, "/v1/enrollment/config", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /v1/enrollment/config = %d %s", rr.Code, rr.Body.String())
	}
	if cc := rr.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	var cfgResp enrollmentConfigResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &cfgResp); err != nil {
		t.Fatal(err)
	}
	if cfgResp.ReadyForADBScript || cfgResp.ReadyForBlankQR || !cfgResp.HasSPKIPins {
		t.Fatalf("unexpected readiness: %+v", cfgResp)
	}
	if len(cfgResp.Issues) != 2 {
		t.Fatalf("issues = %+v, want 2 issues", cfgResp.Issues)
	}

	// Combination 1: Private APK host with CA -> ADB script ready, blank QR NOT ready (agent_apk_private_ca_qr_unsupported).
	f2 := newScriptTestServer(t, "owner", nil)
	seedUploadedAPK(t, f2)
	rr2 := do(f2.h, f2.cookie, http.MethodGet, "/v1/enrollment/config", "")
	if rr2.Code != http.StatusOK {
		t.Fatalf("GET private-ca ready = %d %s", rr2.Code, rr2.Body.String())
	}
	var privWithCA enrollmentConfigResponse
	_ = json.Unmarshal(rr2.Body.Bytes(), &privWithCA)
	if !privWithCA.ReadyForADBScript || privWithCA.ReadyForBlankQR || len(privWithCA.Issues) != 1 || privWithCA.Issues[0].Code != "agent_apk_private_ca_qr_unsupported" {
		t.Fatalf("expected ADB-ready/QR-blocked private-CA config, got %+v", privWithCA)
	}
	if privWithCA.AgentAPKVersion != "0.9.0" {
		t.Fatalf("AgentAPKVersion = %q, want 0.9.0", privWithCA.AgentAPKVersion)
	}
	// ADB script POST must still succeed (not blocked by agent_apk_private_ca_qr_unsupported).
	rrADB := do(f2.h, f2.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"windows"}`, "Origin", "http://localhost:5173")
	if rrADB.Code != http.StatusOK {
		t.Fatalf("POST /v1/enrollment-scripts with private CA = %d %s, want 200", rrADB.Code, rrADB.Body.String())
	}

	// Combination 2: Public APK host without CA -> both ADB script and blank QR ready with 0 issues.
	fPub := newScriptTestServer(t, "owner", func(o *Options, _ *scriptTestFixture) {
		o.Network = fakeNetwork{dashboard: "https://mdm.example.com"}
		o.NetworkStatus = func() NetworkStatus { return NetworkStatus{ManagedPKI: true} }
	})
	seedUploadedAPK(t, fPub)
	rrPub := do(fPub.h, fPub.cookie, http.MethodGet, "/v1/enrollment/config", "")
	if rrPub.Code != http.StatusOK {
		t.Fatalf("GET public ready = %d %s", rrPub.Code, rrPub.Body.String())
	}
	var pubReady enrollmentConfigResponse
	_ = json.Unmarshal(rrPub.Body.Bytes(), &pubReady)
	if !pubReady.ReadyForADBScript || !pubReady.ReadyForBlankQR || len(pubReady.Issues) != 0 {
		t.Fatalf("expected public host both ready with 0 issues, got %+v", pubReady)
	}

	// Combination 3: Private APK host without CA -> both ADB script and blank QR NOT ready (agent_apk_ca_missing).
	fNoCA := newScriptTestServer(t, "owner", func(o *Options, _ *scriptTestFixture) {
		o.NetworkStatus = func() NetworkStatus { return NetworkStatus{ManagedPKI: true, ServerCAPEM: ""} }
	})
	seedUploadedAPK(t, fNoCA)
	rrNoCA := do(fNoCA.h, fNoCA.cookie, http.MethodGet, "/v1/enrollment/config", "")
	if rrNoCA.Code != http.StatusOK {
		t.Fatalf("GET private-no-ca = %d %s", rrNoCA.Code, rrNoCA.Body.String())
	}
	var noCA enrollmentConfigResponse
	_ = json.Unmarshal(rrNoCA.Body.Bytes(), &noCA)
	if noCA.ReadyForADBScript || noCA.ReadyForBlankQR || len(noCA.Issues) != 1 || noCA.Issues[0].Code != "agent_apk_ca_missing" {
		t.Fatalf("expected both not ready with agent_apk_ca_missing, got %+v", noCA)
	}
}

func TestEnrollmentScriptsValidationRBACAndCSRF(t *testing.T) {
	f := newScriptTestServer(t, "owner", nil)
	seedUploadedAPK(t, f)

	if rr := do(f.h, nil, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"windows"}`, "Origin", "http://localhost:5173"); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauth POST = %d, want 401", rr.Code)
	}
	if rr := do(f.h, f.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"windows"}`, "Origin", "https://evil.example"); rr.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d, want 403", rr.Code)
	}

	for _, role := range []string{"viewer", "helpdesk", "operator_manager"} {
		rf := newScriptTestServer(t, role, nil)
		seedUploadedAPK(t, rf)
		if rr := do(rf.h, rf.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"windows"}`, "Origin", "http://localhost:5173"); rr.Code != http.StatusForbidden {
			t.Fatalf("role %s POST = %d, want 403", role, rr.Code)
		}
	}

	badBodies := map[string]string{
		"invalid json":     `{`,
		"unknown field":    `{"group_id":"` + testGroupID + `","platform":"windows","extra":1}`,
		"bad uuid":         `{"group_id":"not-a-uuid","platform":"windows"}`,
		"foreign group":    `{"group_id":"00000000-0000-0000-0000-000000000099","platform":"windows"}`,
		"bad platform":     `{"group_id":"` + testGroupID + `","platform":"macos"}`,
		"ttl too low":      `{"group_id":"` + testGroupID + `","platform":"unix","ttl_seconds":299}`,
		"ttl too high":     `{"group_id":"` + testGroupID + `","platform":"unix","ttl_seconds":3601}`,
		"max_uses 0":       `{"group_id":"` + testGroupID + `","platform":"unix","max_uses":0}`,
		"max_uses > 1":     `{"group_id":"` + testGroupID + `","platform":"unix","max_uses":2}`,
		"device_count 0":   `{"group_id":"` + testGroupID + `","platform":"unix","device_count":0}`,
		"device_count neg": `{"group_id":"` + testGroupID + `","platform":"unix","device_count":-3}`,
		"device_count 51":  `{"group_id":"` + testGroupID + `","platform":"unix","device_count":51}`,
	}
	for name, body := range badBodies {
		rr := do(f.h, f.cookie, http.MethodPost, "/v1/enrollment-scripts", body, "Origin", "http://localhost:5173")
		if rr.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", name, rr.Code, rr.Body.String())
		}
	}
	if f.en.calls != 0 || len(f.au.events) != 0 {
		t.Fatalf("no token or audit should be written on 400: en=%d au=%d", f.en.calls, len(f.au.events))
	}

	fBad := newScriptTestServer(t, "admin", func(o *Options, _ *scriptTestFixture) {
		o.AgentPublicURL = "https://localhost:9443"
		o.Network = fakeNetwork{}
	})
	rr409 := do(fBad.h, fBad.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"windows"}`, "Origin", "http://localhost:5173")
	if rr409.Code != http.StatusConflict {
		t.Fatalf("misconfigured POST = %d %s, want 409", rr409.Code, rr409.Body.String())
	}
	var conflict provisioningConflictResponse
	_ = json.Unmarshal(rr409.Body.Bytes(), &conflict)
	if len(conflict.Issues) == 0 || fBad.en.calls != 0 {
		t.Fatalf("expected conflict issues and 0 token calls, got %+v calls=%d", conflict, fBad.en.calls)
	}
}

func TestEnrollmentScriptsWindowsAndUnixBatchGenerationAndAudit(t *testing.T) {
	f := newScriptTestServer(t, "admin", nil)
	meta := seedUploadedAPK(t, f)

	// 1) Windows .ps1 with device_count=3 and max_uses=1
	rrWin := do(f.h, f.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"windows","device_count":3,"max_uses":1}`, "Origin", "http://localhost:5173")
	if rrWin.Code != http.StatusOK {
		t.Fatalf("windows script = %d %s", rrWin.Code, rrWin.Body.String())
	}
	if ct := rrWin.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cd := rrWin.Header().Get("Content-Disposition"); cd != `attachment; filename="cendoryx-provision-gudang-utama-1-20261203.ps1"` {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	if rrWin.Header().Get("Cache-Control") != "no-store" || rrWin.Header().Get("Pragma") != "no-cache" || rrWin.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers")
	}
	if rrWin.Header().Get("X-Cendoryx-Device-Count") != "3" || len(strings.Split(rrWin.Header().Get("X-Cendoryx-Token-Ids"), ",")) != 3 {
		t.Fatalf("batch headers: count=%q ids=%q", rrWin.Header().Get("X-Cendoryx-Device-Count"), rrWin.Header().Get("X-Cendoryx-Token-Ids"))
	}

	psBody := rrWin.Body.String()
	psTokens := extractAllQuotedTokens(t, psBody, `\$Tokens = @\(\s*([^)]+)\)`)
	if len(psTokens) != 3 {
		t.Fatalf("psTokens len = %d, want 3", len(psTokens))
	}
	seen := map[string]bool{}
	for i, tok := range psTokens {
		if seen[tok] {
			t.Fatalf("duplicate token in .ps1: %d", i)
		}
		seen[tok] = true
		if string(f.en.reqs[i].TokenHash) != string(store.HashEnrollmentToken(tok)) {
			t.Fatalf("stored hash[%d] does not match token in .ps1", i)
		}
		if f.en.reqs[i].MaxUses != 1 {
			t.Fatalf("req[%d].MaxUses = %d, want 1", i, f.en.reqs[i].MaxUses)
		}
	}
	for _, want := range []string{
		"https://10.10.6.9:8443",
		"https://10.10.6.9/agent/cendoryx-agent.apk",
		meta.SHA256,
		"9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70=",
		"UsbProvisionReceiver",
		"BEGIN CERTIFICATE",
		"| & $adb -s $dev shell",
		"$DeviceCount = 3",
		"AllowAutoRedirect = false",
		"CertSha256Hex",
		"chain.ChainElements",
		"$TokenIds = @(",
	} {
		if !strings.Contains(psBody, want) {
			t.Errorf(".ps1 missing %q", want)
		}
	}
	for _, forbidden := range []string{"PRIVATE KEY", "SkipCertificateCheck", "master_key"} {
		if strings.Contains(psBody, forbidden) {
			t.Errorf(".ps1 contains forbidden %q", forbidden)
		}
	}

	for _, psBin := range findPowerShells() {
		checkPowerShellSyntax(t, psBin, psBody)
	}

	// 2) Unix .sh with device_count=2
	rrUnix := do(f.h, f.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"unix","ttl_seconds":900,"device_count":2}`, "Origin", "http://localhost:5173")
	if rrUnix.Code != http.StatusOK {
		t.Fatalf("unix script = %d %s", rrUnix.Code, rrUnix.Body.String())
	}
	if cd := rrUnix.Header().Get("Content-Disposition"); cd != `attachment; filename="cendoryx-provision-gudang-utama-1-20261203.sh"` {
		t.Fatalf("unix Content-Disposition = %q", cd)
	}
	if rrUnix.Header().Get("X-Cendoryx-Device-Count") != "2" || len(strings.Split(rrUnix.Header().Get("X-Cendoryx-Token-Ids"), ",")) != 2 {
		t.Fatalf("unix batch headers: count=%q ids=%q", rrUnix.Header().Get("X-Cendoryx-Device-Count"), rrUnix.Header().Get("X-Cendoryx-Token-Ids"))
	}
	shBytes := rrUnix.Body.Bytes()
	if bytes.Contains(shBytes, []byte("\r")) {
		t.Fatal(".sh script contains CR (\\r); LF only is required")
	}
	shBody := string(shBytes)
	shTokens := extractAllQuotedTokens(t, shBody, `TOKENS=\(\s*([^)]+)\)`)
	if len(shTokens) != 2 {
		t.Fatalf("shTokens len = %d, want 2", len(shTokens))
	}
	for i, tok := range shTokens {
		if seen[tok] {
			t.Fatalf("token reused in .sh: %d", i)
		}
		seen[tok] = true
		reqIdx := 3 + i
		if string(f.en.reqs[reqIdx].TokenHash) != string(store.HashEnrollmentToken(tok)) {
			t.Fatalf("stored hash[%d] does not match token in .sh", i)
		}
		if f.en.reqs[reqIdx].MaxUses != 1 {
			t.Fatalf("req[%d].MaxUses = %d, want 1", reqIdx, f.en.reqs[reqIdx].MaxUses)
		}
	}
	for _, want := range []string{
		"#!/usr/bin/env bash",
		"chmod 600",
		"set -euo pipefail",
		"DEVICE_COUNT=2",
		"TOKEN_IDS=(",
		"https://10.10.6.9:8443",
		"https://10.10.6.9/agent/cendoryx-agent.apk",
		meta.SHA256,
		"UsbProvisionReceiver",
		"BEGIN CERTIFICATE",
		`--proto-redir '=https'`,
		`| "$adb_cmd" -s "$dev" shell`,
	} {
		if !strings.Contains(shBody, want) {
			t.Errorf(".sh missing %q", want)
		}
	}
	for _, forbidden := range []string{"PRIVATE KEY", "curl -k", "--insecure", "master_key"} {
		if strings.Contains(shBody, forbidden) {
			t.Errorf(".sh contains forbidden %q", forbidden)
		}
	}

	if bashBin := findRealBash(); bashBin != "" {
		shFile := filepath.Join(t.TempDir(), "provision.sh")
		if err := os.WriteFile(shFile, shBytes, 0o700); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(bashBin, "-n", shFile).CombinedOutput(); err != nil {
			t.Fatalf("bash -n failed: %v\n%s", err, out)
		}
	}

	// Verify audit trail records device_count and token_ids without raw tokens.
	if len(f.au.events) != 2 {
		t.Fatalf("audit events = %d, want 2", len(f.au.events))
	}
	wantCounts := []string{"3", "2"}
	wantPlatforms := []string{"windows", "unix"}
	for i, ev := range f.au.events {
		if ev.action != "enrollment.adb_script" {
			t.Errorf("audit[%d].action = %q, want enrollment.adb_script", i, ev.action)
		}
		if ev.details["device_count"] != wantCounts[i] || ev.details["platform"] != wantPlatforms[i] {
			t.Errorf("audit[%d].details = %+v", i, ev.details)
		}
		if len(strings.Split(ev.details["token_ids"], ",")) != len(psTokens) && i == 0 {
			t.Errorf("audit[0] token_ids = %q", ev.details["token_ids"])
		}
		rawJSON, _ := json.Marshal(ev.details)
		for tok := range seen {
			if strings.Contains(string(rawJSON), tok) {
				t.Fatalf("audit[%d] leaked raw token!", i)
			}
		}
	}

	// Boundary test: device_count=50 succeeds and generates 50 unique single-use tokens.
	rr50 := do(f.h, f.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"unix","device_count":50}`, "Origin", "http://localhost:5173")
	if rr50.Code != http.StatusOK {
		t.Fatalf("device_count=50 = %d %s", rr50.Code, rr50.Body.String())
	}
	if len(extractAllQuotedTokens(t, rr50.Body.String(), `TOKENS=\(\s*([^)]+)\)`)) != 50 {
		t.Fatalf("device_count=50 did not embed 50 tokens")
	}
}

func TestEnrollmentScriptsRejectInvalidServerCAPEM(t *testing.T) {
	f := newScriptTestServer(t, "owner", func(o *Options, _ *scriptTestFixture) {
		o.NetworkStatus = func() NetworkStatus {
			return NetworkStatus{ManagedPKI: true, ServerCAPEM: "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----"}
		}
	})
	seedUploadedAPK(t, f)
	rr := do(f.h, f.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"unix"}`, "Origin", "http://localhost:5173")
	if rr.Code != http.StatusConflict || f.en.calls != 0 {
		t.Fatalf("invalid CA PEM = %d calls=%d, want 409/0", rr.Code, f.en.calls)
	}
}

// TestEnrollmentScriptsBatchSimulation executes the generated .ps1 and .sh scripts against
// a local HTTPS server and a simulated `adb` binary containing multiple `device`s,
// `unauthorized`, `offline`, and one preflight-failing device.
func TestEnrollmentScriptsBatchSimulation(t *testing.T) {
	apkBytes := []byte("fake-signed-cendoryx-agent-apk-bytes")
	apkSum := sha256.Sum256(apkBytes)
	apkSHA := hex.EncodeToString(apkSum[:])

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveEnrollResult(w, r) {
			return
		}
		if r.URL.Path == AgentAPKPath {
			w.Header().Set("Content-Type", "application/vnd.android.package-archive")
			_, _ = w.Write(apkBytes)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(ts.Close)
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw}))

	mockAdb := buildMockAdbBinary(t)

	runCase := func(t *testing.T, runner string, isPS bool, devicesSpec string, tokens []string, keepFlag bool, wantExit int, wantRemaining string, wantConsumedTokens []string, wantMaskedInOut []string, forbidRaw []string, wantDeleted bool) {
		t.Helper()
		t.Parallel()
		dir := t.TempDir()
		stateDir := filepath.Join(dir, "state")
		logFile := filepath.Join(dir, "adb.log")
		tokIDs := make([]string, len(tokens))
		for i := range tokens {
			tokIDs[i] = fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
		}
		data := adbScriptData{
			GroupName:         "Gudang Sim",
			TokenIDs:          tokIDs,
			ExpiresAt:         "2026-12-03T12:00:00Z",
			DeviceCount:       len(tokens),
			ServerURL:         ts.URL,
			Tokens:            append([]string(nil), tokens...),
			SPKIPins:          "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70=",
			AgentAPKURL:       ts.URL + AgentAPKPath,
			ExpectedAPKSHA256: apkSHA,
			ServerCAPEM:       caPEM,
		}

		var scriptPath string
		var args []string
		if isPS {
			scriptPath = filepath.Join(dir, "provision.ps1")
			if err := os.WriteFile(scriptPath, []byte(renderPowerShellProvisionScript(data)), 0o600); err != nil {
				t.Fatal(err)
			}
			args = []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath}
			if keepFlag {
				args = append(args, "-KeepScript")
			}
		} else {
			scriptPath = filepath.Join(dir, "provision.sh")
			if err := os.WriteFile(scriptPath, []byte(renderBashProvisionScript(data)), 0o700); err != nil {
				t.Fatal(err)
			}
			args = []string{scriptPath}
			if keepFlag {
				args = append(args, "--keep-script")
			}
		}

		outBytes, err := runProvisionScript(t, runner, args, mockAdb, devicesSpec, logFile, stateDir, "")
		exitCode := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				exitCode = ee.ExitCode()
			} else {
				t.Fatalf("exec failed: %v\n%s", err, outBytes)
			}
		}
		out := string(outBytes)
		if exitCode != wantExit {
			t.Fatalf("exitCode = %d, want %d\noutput:\n%s", exitCode, wantExit, out)
		}
		if !strings.Contains(out, wantRemaining) {
			t.Fatalf("output missing remaining %q:\n%s", wantRemaining, out)
		}
		if wantExit != 0 {
			wantName := filepath.Base(scriptPath)
			if !strings.Contains(out, wantName) || (!strings.Contains(out, "SECURITY WARNING:") && !strings.Contains(out, "PERINGATAN KEAMANAN:")) {
				t.Errorf("expected leftover token warning with script filename %q in output:\n%s", wantName, out)
			}
		}
		for _, m := range wantMaskedInOut {
			if !strings.Contains(out, m) {
				t.Errorf("output missing masked serial %q:\n%s", m, out)
			}
		}
		for _, raw := range forbidRaw {
			if strings.Contains(out, raw) {
				t.Errorf("output leaked raw serial/secret %q:\n%s", raw, out)
			}
		}

		logBytes, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("read mock adb log: %v", err)
		}
		logText := string(logBytes)
		for _, line := range strings.Split(logText, "\n") {
			if strings.HasPrefix(line, "ARGS:") {
				for _, tok := range tokens {
					if strings.Contains(line, tok) {
						t.Fatalf("token %q appeared in adb host CLI args: %s", tok, line)
					}
				}
			}
		}
		for _, tok := range wantConsumedTokens {
			if !strings.Contains(logText, "STDIN:"+tok) && !strings.Contains(logText, "--es token '"+tok+"'") {
				t.Errorf("expected token %q delivered via stdin in log:\n%s", tok, logText)
			}
		}
		for _, tok := range tokens {
			isConsumed := false
			for _, c := range wantConsumedTokens {
				if c == tok {
					isConsumed = true
					break
				}
			}
			if !isConsumed && strings.Contains(logText, tok) {
				t.Errorf("unconsumed token %q appeared in adb log:\n%s", tok, logText)
			}
		}

		_, statErr := os.Stat(scriptPath)
		if wantDeleted && !os.IsNotExist(statErr) {
			t.Errorf("expected script %s to self-delete, statErr=%v", scriptPath, statErr)
		}
		if !wantDeleted && statErr != nil {
			t.Errorf("expected script %s to remain, statErr=%v", scriptPath, statErr)
		}
	}

	mixedDevices := "SER-OK-1001:device,SER-UNAUTH-2002:unauthorized,SER-OFFLINE-3003:offline,SER-ACCOUNTS-4004:device,SER-OK-5005:device"
	okOnlyDevices := "SER-OK-1001:device,SER-OK-5005:device"

	for _, psBin := range findPowerShells() {
		psBin := psBin
		tag := strings.TrimSuffix(strings.ToLower(filepath.Base(psBin)), filepath.Ext(psBin))
		t.Run(tag+"_mixed_batch_continues_and_exits_nonzero", func(t *testing.T) {
			runCase(t, psBin, true, mixedDevices, []string{"tokBatch1", "tokBatch2", "tokBatch3"}, false, 1,
				"1 / 3",
				[]string{"tokBatch1", "tokBatch2"},
				[]string{"****1001", "****2002", "****3003", "****4004", "****5005"},
				[]string{"SER-OK-1001", "SER-UNAUTH-2002", "SER-OFFLINE-3003", "SER-ACCOUNTS-4004", "SER-OK-5005", "tokBatch1", "tokBatch2", "tokBatch3"},
				false,
			)
		})
		t.Run(tag+"_happy_batch_self_deletes", func(t *testing.T) {
			runCase(t, psBin, true, okOnlyDevices, []string{"tokHappy1", "tokHappy2"}, false, 0,
				"0 / 2",
				[]string{"tokHappy1", "tokHappy2"},
				[]string{"****1001", "****5005"},
				[]string{"SER-OK-1001", "SER-OK-5005", "tokHappy1", "tokHappy2"},
				true,
			)
		})
	}

	if bashBin := findRealBash(); bashBin != "" {
		t.Run("bash_mixed_batch_continues_and_exits_nonzero", func(t *testing.T) {
			runCase(t, bashBin, false, mixedDevices, []string{"tokBash1", "tokBash2", "tokBash3"}, false, 1,
				"1 / 3",
				[]string{"tokBash1", "tokBash2"},
				[]string{"****1001", "****2002", "****3003", "****4004", "****5005"},
				[]string{"SER-OK-1001", "SER-UNAUTH-2002", "SER-OFFLINE-3003", "SER-ACCOUNTS-4004", "SER-OK-5005", "tokBash1", "tokBash2", "tokBash3"},
				false,
			)
		})
		t.Run("bash_happy_batch_self_deletes", func(t *testing.T) {
			runCase(t, bashBin, false, okOnlyDevices, []string{"tokBashOk1", "tokBashOk2"}, false, 0,
				"0 / 2",
				[]string{"tokBashOk1", "tokBashOk2"},
				[]string{"****1001", "****5005"},
				[]string{"SER-OK-1001", "SER-OK-5005", "tokBashOk1", "tokBashOk2"},
				true,
			)
		})
	}

	// Re-running a leftover script skips tokens already dispatched in the first run and cleans
	// up the non-secret state file once the final token is consumed and the script auto-deletes.
	runRerunCase := func(t *testing.T, runner string, isPS bool) {
		t.Helper()
		t.Parallel()
		dir := t.TempDir()
		stateDir := filepath.Join(dir, "state")
		tokens := []string{"tokRerun1", "tokRerun2", "tokRerun3"}
		tokIDs := []string{
			"00000000-0000-4000-8000-000000000701",
			"00000000-0000-4000-8000-000000000702",
			"00000000-0000-4000-8000-000000000703",
		}
		data := adbScriptData{
			GroupName:         "Gudang \u2018A\u2019 \u201aB\u201b; Write-Output (1111+2222) #>",
			TokenIDs:          tokIDs,
			ExpiresAt:         "2026-12-03T12:00:00Z",
			DeviceCount:       len(tokens),
			ServerURL:         ts.URL,
			Tokens:            tokens,
			SPKIPins:          "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70=",
			AgentAPKURL:       ts.URL + AgentAPKPath,
			ExpectedAPKSHA256: apkSHA,
			ServerCAPEM:       caPEM,
		}
		var scriptPath string
		var args []string
		if isPS {
			scriptPath = filepath.Join(dir, "rerun.ps1")
			if err := os.WriteFile(scriptPath, []byte(renderPowerShellProvisionScript(data)), 0o600); err != nil {
				t.Fatal(err)
			}
			args = []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath}
		} else {
			scriptPath = filepath.Join(dir, "rerun.sh")
			if err := os.WriteFile(scriptPath, []byte(renderBashProvisionScript(data)), 0o700); err != nil {
				t.Fatal(err)
			}
			args = []string{scriptPath}
		}

		// Run 1: two OK devices and one preflight failure consume tokRerun1 and tokRerun2.
		log1 := filepath.Join(dir, "adb-run1.log")
		out1Bytes, err1 := runProvisionScript(t, runner, args, mockAdb, "SER-OK-1001:device,SER-ACCOUNTS-4004:device,SER-OK-5005:device", log1, stateDir, "")
		if err1 == nil {
			t.Fatalf("run 1 expected non-zero exit:\n%s", string(out1Bytes))
		}
		if strings.Contains(string(out1Bytes), "3333") {
			t.Fatalf("group name executed injected expression:\n%s", string(out1Bytes))
		}
		// Ensure batch state file stores ONLY token IDs and NEVER raw tokens.
		var stateFiles []string
		_ = filepath.WalkDir(stateDir, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && (strings.HasSuffix(d.Name(), ".used") || strings.HasSuffix(d.Name(), ".used.txt")) {
				stateFiles = append(stateFiles, path)
				rawState, _ := os.ReadFile(path)
				for _, secret := range tokens {
					if strings.Contains(string(rawState), secret) {
						t.Fatalf("state file %s leaked raw token %q", path, secret)
					}
				}
				if !strings.Contains(string(rawState), tokIDs[0]) || !strings.Contains(string(rawState), tokIDs[1]) || strings.Contains(string(rawState), tokIDs[2]) {
					t.Fatalf("state file %s unexpected contents:\n%s", path, string(rawState))
				}
			}
			return nil
		})
		if len(stateFiles) != 1 {
			t.Fatalf("expected 1 non-secret state file after run 1, got %v", stateFiles)
		}

		// Run 2 on the leftover script with 1 newly ready device skips tokRerun1 & tokRerun2 and consumes only tokRerun3.
		log2 := filepath.Join(dir, "adb-run2.log")
		out2Bytes, err2 := runProvisionScript(t, runner, args, mockAdb, "SER-OK-6006:device", log2, stateDir, "")
		out2 := string(out2Bytes)
		if err2 != nil {
			t.Fatalf("run 2 expected exit 0, got %v\n%s", err2, out2)
		}
		if !strings.Contains(out2, tokIDs[0]) || !strings.Contains(out2, tokIDs[1]) || !strings.Contains(out2, "Skipping already-used token") {
			t.Errorf("run 2 missing skip messages for used token IDs:\n%s", out2)
		}
		if !strings.Contains(out2, "0 / 3") {
			t.Errorf("run 2 expected remaining 0 / 3:\n%s", out2)
		}
		log2Text, err := os.ReadFile(log2)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(log2Text), "tokRerun1") || strings.Contains(string(log2Text), "tokRerun2") || !strings.Contains(string(log2Text), "tokRerun3") {
			t.Fatalf("run 2 adb log must contain ONLY tokRerun3:\n%s", string(log2Text))
		}
		if _, err := os.Stat(scriptPath); !os.IsNotExist(err) {
			t.Errorf("expected exhausted script %s to auto-delete", scriptPath)
		}
		if _, err := os.Stat(stateFiles[0]); !os.IsNotExist(err) {
			t.Errorf("expected state file %s to clean up on auto-delete", stateFiles[0])
		}
	}

	for _, psBin := range findPowerShells() {
		psBin := psBin
		tag := strings.TrimSuffix(strings.ToLower(filepath.Base(psBin)), filepath.Ext(psBin))
		t.Run(tag+"_rerun_skips_used_tokens", func(t *testing.T) {
			runRerunCase(t, psBin, true)
		})
	}
	if bashBin := findRealBash(); bashBin != "" {
		t.Run("bash_rerun_skips_used_tokens", func(t *testing.T) {
			runRerunCase(t, bashBin, false)
		})
	}
}

func TestUnicodeSingleQuoteAndURLValidation(t *testing.T) {
	// Smart single quotes (U+2018..U+201B) and non-ASCII URLs must never bypass quoting or URL validation.
	for _, bad := range []string{
		"https://mdm.example/path\u2019",
		"https://mdm.example/café",
		"https://mdm.example/\n",
		"http://mdm.example/agent.apk",
	} {
		if isSafeHTTPSURL(bad) {
			t.Errorf("isSafeHTTPSURL accepted unsafe URL %q", bad)
		}
	}
	if !isSafeHTTPSURL("https://mdm.example:8443/agent/cendoryx-agent.apk?v=1") {
		t.Error("isSafeHTTPSURL rejected valid ASCII HTTPS URL")
	}

	evilGroup := "Gudang \u2018A\u2019 \u201aB\u201b; Write-Output (1111+2222); #>"
	quoted := psSingleQuote(evilGroup)
	for _, q := range []rune{'\u2018', '\u2019', '\u201a', '\u201b'} {
		if strings.ContainsRune(quoted, q) {
			t.Errorf("psSingleQuote left smart quote %U in %q", q, quoted)
		}
	}
	commentSafe := sanitizeCommentText(evilGroup)
	if strings.ContainsAny(commentSafe, "#<>") || strings.ContainsAny(commentSafe, "\u2018\u2019\u201a\u201b") {
		t.Errorf("sanitizeCommentText left unsafe chars in %q", commentSafe)
	}

	data := adbScriptData{
		GroupName:         evilGroup,
		TokenIDs:          []string{"00000000-0000-4000-8000-000000000801"},
		ExpiresAt:         "2026-12-03T12:00:00Z",
		DeviceCount:       1,
		ServerURL:         "https://10.10.6.9:8443",
		Tokens:            []string{"tok_smart_quote_test"},
		SPKIPins:          "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70=",
		AgentAPKURL:       "https://10.10.6.9/agent/cendoryx-agent.apk",
		ExpectedAPKSHA256: strings.Repeat("a1b2c3d4", 8),
	}
	ps := renderPowerShellProvisionScript(data)
	for _, psBin := range findPowerShells() {
		checkPowerShellSyntax(t, psBin, ps)
		// Verify PowerShell parses $GroupName cleanly as literal text without executing injected expression.
		probeFile := filepath.Join(t.TempDir(), "probe.ps1")
		probeBody := strings.Split(ps, "$ScriptFileName =")[0] + "\nWrite-Output (\"GROUP=\" + $GroupName)\n"
		if err := os.WriteFile(probeFile, []byte(probeBody), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(psBin, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", probeFile).CombinedOutput()
		if err != nil {
			t.Fatalf("%s failed smart-quote probe: %v\n%s", psBin, err, string(out))
		}
		if !strings.Contains(string(out), "GROUP=Gudang 'A' 'B'; Write-Output (1111+2222);") {
			t.Errorf("%s unexpected $GroupName evaluation: %s", psBin, string(out))
		}
	}
}

func TestEnrollmentScriptsRedirectDowngradeBlocked(t *testing.T) {
	plainHits := 0
	plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainHits++
		_, _ = w.Write([]byte("downgraded-apk"))
	}))
	defer plainSrv.Close()

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plainSrv.URL+AgentAPKPath, http.StatusFound)
	}))
	defer ts.Close()
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw}))

	mockAdb := buildMockAdbBinary(t)
	checkBlocked := func(t *testing.T, runner string, isPS bool) {
		t.Helper()
		plainHits = 0
		dir := t.TempDir()
		stateDir := filepath.Join(dir, "state")
		logFile := filepath.Join(dir, "adb.log")
		data := adbScriptData{
			GroupName:         "Redirect Test",
			TokenIDs:          []string{"00000000-0000-4000-8000-000000000811"},
			ExpiresAt:         "2026-12-03T12:00:00Z",
			DeviceCount:       1,
			ServerURL:         "https://10.10.6.9:8443",
			Tokens:            []string{"tokRedirect1"},
			SPKIPins:          "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70=",
			AgentAPKURL:       ts.URL + AgentAPKPath,
			ExpectedAPKSHA256: strings.Repeat("00", 32),
			ServerCAPEM:       caPEM,
		}
		var scriptPath string
		var args []string
		if isPS {
			scriptPath = filepath.Join(dir, "redir.ps1")
			if err := os.WriteFile(scriptPath, []byte(renderPowerShellProvisionScript(data)), 0o600); err != nil {
				t.Fatal(err)
			}
			args = []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath}
		} else {
			scriptPath = filepath.Join(dir, "redir.sh")
			if err := os.WriteFile(scriptPath, []byte(renderBashProvisionScript(data)), 0o700); err != nil {
				t.Fatal(err)
			}
			args = []string{scriptPath}
		}
		out, err := runProvisionScript(t, runner, args, mockAdb, "SER-OK-1001:device", logFile, stateDir, "")
		if err == nil {
			t.Fatalf("%s expected error on http:// redirect downgrade, got exit 0:\n%s", runner, string(out))
		}
		if plainHits != 0 {
			t.Fatalf("%s followed redirect to plain http:// (%d hits)", runner, plainHits)
		}
		if !strings.Contains(string(out), filepath.Base(scriptPath)) {
			t.Errorf("%s early failure missing leftover warning with script filename:\n%s", runner, string(out))
		}
	}

	for _, psBin := range findPowerShells() {
		psBin := psBin
		tag := strings.TrimSuffix(strings.ToLower(filepath.Base(psBin)), filepath.Ext(psBin))
		t.Run(tag, func(t *testing.T) {
			checkBlocked(t, psBin, true)
		})
	}
	if bashBin := findRealBash(); bashBin != "" {
		t.Run("bash", func(t *testing.T) {
			checkBlocked(t, bashBin, false)
		})
	}
}

func TestEnrollmentScriptsTLSConsistencyRejectsUntrustedCA(t *testing.T) {
	// Neither .ps1 nor .sh may accept an APK server whose certificate is signed by an
	// untrusted CA not present in ServerCAPEM or the system trust store.
	apkHits := 0
	untrustedSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apkHits++
		_, _ = w.Write([]byte("apk"))
	}))
	defer untrustedSrv.Close()

	otherCaPEM := selfSignedCAPEM(t)
	mockAdb := buildMockAdbBinary(t)
	checkRejected := func(t *testing.T, runner string, isPS bool) {
		t.Helper()
		apkHits = 0
		dir := t.TempDir()
		stateDir := filepath.Join(dir, "state")
		data := adbScriptData{
			GroupName:         "TLS Consistency",
			TokenIDs:          []string{"00000000-0000-4000-8000-000000000831"},
			ExpiresAt:         "2026-12-03T12:00:00Z",
			DeviceCount:       1,
			ServerURL:         "https://10.10.6.9:8443",
			Tokens:            []string{"tokUntrusted1"},
			SPKIPins:          "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70=",
			AgentAPKURL:       untrustedSrv.URL + AgentAPKPath,
			ExpectedAPKSHA256: strings.Repeat("aa", 32),
			ServerCAPEM:       otherCaPEM,
		}
		var scriptPath string
		var args []string
		if isPS {
			scriptPath = filepath.Join(dir, "untrusted.ps1")
			if err := os.WriteFile(scriptPath, []byte(renderPowerShellProvisionScript(data)), 0o600); err != nil {
				t.Fatal(err)
			}
			args = []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath}
		} else {
			scriptPath = filepath.Join(dir, "untrusted.sh")
			if err := os.WriteFile(scriptPath, []byte(renderBashProvisionScript(data)), 0o700); err != nil {
				t.Fatal(err)
			}
			args = []string{scriptPath}
		}
		out, err := runProvisionScript(t, runner, args, mockAdb, "SER-OK-1001:device", filepath.Join(dir, "adb.log"), stateDir, "")
		if err == nil {
			t.Fatalf("%s accepted untrusted CA server:\n%s", runner, string(out))
		}
		if apkHits != 0 {
			t.Fatalf("%s downloaded APK from untrusted CA (%d hits)", runner, apkHits)
		}
	}
	for _, psBin := range findPowerShells() {
		psBin := psBin
		tag := strings.TrimSuffix(strings.ToLower(filepath.Base(psBin)), filepath.Ext(psBin))
		t.Run(tag, func(t *testing.T) {
			checkRejected(t, psBin, true)
		})
	}
	if bashBin := findRealBash(); bashBin != "" {
		t.Run("bash", func(t *testing.T) {
			checkRejected(t, bashBin, false)
		})
	}
}

func TestBashBroadcastSingleQuoteEscaping(t *testing.T) {
	bashBin := findRealBash()
	if bashBin == "" {
		t.Skip("bash not found")
	}
	data := adbScriptData{
		GroupName:         "Escape Test",
		TokenIDs:          []string{"00000000-0000-4000-8000-000000000821"},
		ExpiresAt:         "2026-12-03T12:00:00Z",
		DeviceCount:       1,
		ServerURL:         "https://10.10.6.9:8443/o'reilly",
		Tokens:            []string{"tok'quoted"},
		SPKIPins:          "pin'one",
		AgentAPKURL:       "https://10.10.6.9/agent/cendoryx-agent.apk",
		ExpectedAPKSHA256: strings.Repeat("aa", 32),
	}
	sh := renderBashProvisionScript(data)
	if !strings.Contains(sh, "sh_sq()") || !strings.Contains(sh, `q_tok="$(sh_sq "$tok")"`) {
		t.Fatalf(".sh missing sh_sq broadcast quoting")
	}
	snippet := `set -euo pipefail
sh_sq() {
  local s="$1"
  local esc="'\''"
  printf "'%s'" "${s//\'/$esc}"
}
tok="tok'with'quotes"
q_tok="$(sh_sq "$tok")"
got="$(sh -c "printf '%s' $q_tok")"
test "$got" = "$tok"
`
	if out, err := exec.Command(bashBin, "-c", snippet).CombinedOutput(); err != nil {
		t.Fatalf("sh_sq roundtrip failed: %v\n%s", err, string(out))
	}
}

func TestEnrollmentScriptsStaticTLSModeAndReadiness(t *testing.T) {
	// Static TLS (ManagedPKI=false, StaticTLS=true) with public ServerCAPEM is ready and embeds the CA.
	caPEM := selfSignedCAPEM(t)
	fOk := newScriptTestServer(t, "admin", func(o *Options, _ *scriptTestFixture) {
		o.NetworkStatus = func() NetworkStatus { return NetworkStatus{StaticTLS: true, ServerCAPEM: caPEM} }
	})
	seedUploadedAPK(t, fOk)
	rrCfg := do(fOk.h, fOk.cookie, http.MethodGet, "/v1/enrollment/config", "")
	if rrCfg.Code != http.StatusOK {
		t.Fatalf("GET config = %d %s", rrCfg.Code, rrCfg.Body.String())
	}
	var cfgResp enrollmentConfigResponse
	_ = json.Unmarshal(rrCfg.Body.Bytes(), &cfgResp)
	if !cfgResp.ReadyForADBScript || cfgResp.ReadyForBlankQR || len(cfgResp.Issues) != 1 || cfgResp.Issues[0].Code != "agent_apk_private_ca_qr_unsupported" {
		t.Fatalf("static TLS with private-IP CA should be ADB-ready and QR-blocked, got %+v", cfgResp)
	}
	rrPs := do(fOk.h, fOk.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"windows"}`, "Origin", "http://localhost:5173")
	if rrPs.Code != http.StatusOK || !strings.Contains(rrPs.Body.String(), "BEGIN CERTIFICATE") || strings.Contains(rrPs.Body.String(), "PRIVATE KEY") {
		t.Fatalf("static TLS ps1 failed (%d) or leaked private key", rrPs.Code)
	}

	// Static TLS with missing/unreadable CA on private APK host blocks readiness and returns 409 agent_apk_ca_missing.
	fBad := newScriptTestServer(t, "admin", func(o *Options, _ *scriptTestFixture) {
		o.NetworkStatus = func() NetworkStatus {
			return NetworkStatus{StaticTLS: true, ServerCAPEMError: "static TLS certificate file could not be read"}
		}
	})
	seedUploadedAPK(t, fBad)
	rrBadCfg := do(fBad.h, fBad.cookie, http.MethodGet, "/v1/enrollment/config", "")
	var badCfg enrollmentConfigResponse
	_ = json.Unmarshal(rrBadCfg.Body.Bytes(), &badCfg)
	if badCfg.ReadyForADBScript || len(badCfg.Issues) == 0 || badCfg.Issues[0].Code != "agent_apk_ca_missing" {
		t.Fatalf("expected agent_apk_ca_missing, got %+v", badCfg)
	}
	rr409 := do(fBad.h, fBad.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"unix"}`, "Origin", "http://localhost:5173")
	if rr409.Code != http.StatusConflict || !strings.Contains(rr409.Body.String(), "agent_apk_ca_missing") {
		t.Fatalf("expected 409 agent_apk_ca_missing, got %d %s", rr409.Code, rr409.Body.String())
	}
}

func staticPrivateCATLSServer(t *testing.T, apkBytes []byte) (*httptest.Server, string, string) {
	t.Helper()
	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(10),
		Subject:               pkix.Name{CommonName: "Cendoryx Lab Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}

	leafKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(11),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveEnrollResult(w, r) {
			return
		}
		if r.URL.Path == AgentAPKPath {
			w.Header().Set("Content-Type", "application/vnd.android.package-archive")
			_, _ = w.Write(apkBytes)
			return
		}
		http.NotFound(w, r)
	}))
	ts.TLS = &tls.Config{
		MinVersion: tls.VersionTLS12,
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{leafDER, caDER},
			PrivateKey:  leafKey,
		}},
	}
	ts.StartTLS()
	t.Cleanup(ts.Close)

	leafPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}))
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))
	return ts, leafPEM + caPEM, leafPEM
}

func TestEnrollmentScriptsPrivateCAFullchainAndLeafSimulation(t *testing.T) {
	apkBytes := []byte("static-tls-private-ca-apk-payload")
	apkSum := sha256.Sum256(apkBytes)
	apkSHA := hex.EncodeToString(apkSum[:])
	ts, fullchainPEM, leafOnlyPEM := staticPrivateCATLSServer(t, apkBytes)
	mockAdb := buildMockAdbBinary(t)

	runStaticCase := func(t *testing.T, runner string, isPS bool, caBundle, tok string) {
		t.Helper()
		t.Parallel()
		dir := t.TempDir()
		stateDir := filepath.Join(dir, "state")
		data := adbScriptData{
			GroupName:         "Lab Smoke TLS",
			TokenIDs:          []string{"00000000-0000-4000-8000-000000000841"},
			ExpiresAt:         "2026-12-03T12:00:00Z",
			DeviceCount:       1,
			ServerURL:         ts.URL,
			Tokens:            []string{tok},
			SPKIPins:          "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70=",
			AgentAPKURL:       ts.URL + AgentAPKPath,
			ExpectedAPKSHA256: apkSHA,
			ServerCAPEM:       caBundle,
		}
		var scriptPath string
		var args []string
		if isPS {
			scriptPath = filepath.Join(dir, "static.ps1")
			if err := os.WriteFile(scriptPath, []byte(renderPowerShellProvisionScript(data)), 0o600); err != nil {
				t.Fatal(err)
			}
			args = []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath}
		} else {
			scriptPath = filepath.Join(dir, "static.sh")
			if err := os.WriteFile(scriptPath, []byte(renderBashProvisionScript(data)), 0o700); err != nil {
				t.Fatal(err)
			}
			args = []string{scriptPath}
		}
		out, err := runProvisionScript(t, runner, args, mockAdb, "SER-LAB-1001:device", filepath.Join(dir, "adb.log"), stateDir, "")
		if err != nil {
			t.Fatalf("%s failed static private CA download: %v\n%s", runner, err, string(out))
		}
	}

	for _, psBin := range findPowerShells() {
		psBin := psBin
		tag := strings.TrimSuffix(strings.ToLower(filepath.Base(psBin)), filepath.Ext(psBin))
		t.Run(tag+"_fullchain", func(t *testing.T) {
			runStaticCase(t, psBin, true, fullchainPEM, "tokStaticFull")
		})
		t.Run(tag+"_leaf_pin", func(t *testing.T) {
			runStaticCase(t, psBin, true, leafOnlyPEM, "tokStaticLeaf")
		})
	}
	if bashBin := findRealBash(); bashBin != "" {
		t.Run("bash_fullchain", func(t *testing.T) {
			runStaticCase(t, bashBin, false, fullchainPEM, "tokStaticBashFull")
		})
	}
}

func TestEnrollmentScriptsAndroidSerialEnvAndOverride(t *testing.T) {
	apkBytes := []byte("android-serial-test-apk")
	apkSum := sha256.Sum256(apkBytes)
	apkSHA := hex.EncodeToString(apkSum[:])
	ts, fullchainPEM, _ := staticPrivateCATLSServer(t, apkBytes)
	mockAdb := buildMockAdbBinary(t)

	runSerialCase := func(t *testing.T, runner string, isPS bool, extraFlag string, androidSerialEnv string, wantConsumedDevice string, forbidDevice string) {
		t.Helper()
		t.Parallel()
		dir := t.TempDir()
		stateDir := filepath.Join(dir, "state")
		logFile := filepath.Join(dir, "adb.log")
		data := adbScriptData{
			GroupName:         "Serial Env",
			TokenIDs:          []string{"00000000-0000-4000-8000-000000000851", "00000000-0000-4000-8000-000000000852"},
			ExpiresAt:         "2026-12-03T12:00:00Z",
			DeviceCount:       2,
			ServerURL:         ts.URL,
			Tokens:            []string{"tokSerial1", "tokSerial2"},
			SPKIPins:          "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70=",
			AgentAPKURL:       ts.URL + AgentAPKPath,
			ExpectedAPKSHA256: apkSHA,
			ServerCAPEM:       fullchainPEM,
		}
		var scriptPath string
		var args []string
		if isPS {
			scriptPath = filepath.Join(dir, "serial.ps1")
			if err := os.WriteFile(scriptPath, []byte(renderPowerShellProvisionScript(data)), 0o600); err != nil {
				t.Fatal(err)
			}
			args = []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath}
			if extraFlag != "" {
				args = append(args, "-Serial", extraFlag)
			}
		} else {
			scriptPath = filepath.Join(dir, "serial.sh")
			if err := os.WriteFile(scriptPath, []byte(renderBashProvisionScript(data)), 0o700); err != nil {
				t.Fatal(err)
			}
			args = []string{scriptPath}
			if extraFlag != "" {
				args = append(args, "--serial", extraFlag)
			}
		}
		out, err := runProvisionScript(t, runner, args, mockAdb, "SER-OK-1001:device,SER-OK-5005:device", logFile, stateDir, androidSerialEnv)
		if err != nil {
			t.Fatalf("%s failed: %v\n%s", runner, err, string(out))
		}
		logBytes, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatal(err)
		}
		logText := string(logBytes)
		if !strings.Contains(logText, "ARGS:-s "+wantConsumedDevice) || strings.Contains(logText, forbidDevice) {
			t.Fatalf("%s wrong target device selected (want %s, forbid %s):\n%s", runner, wantConsumedDevice, forbidDevice, logText)
		}
		if !strings.Contains(string(out), "1 / 2") {
			t.Errorf("%s expected 1 / 2 remaining tokens when targeting single serial:\n%s", runner, string(out))
		}
	}

	for _, psBin := range findPowerShells() {
		psBin := psBin
		tag := strings.TrimSuffix(strings.ToLower(filepath.Base(psBin)), filepath.Ext(psBin))
		t.Run(tag+"_env_default", func(t *testing.T) {
			runSerialCase(t, psBin, true, "", "SER-OK-5005", "SER-OK-5005", "SER-OK-1001")
		})
		t.Run(tag+"_flag_wins", func(t *testing.T) {
			runSerialCase(t, psBin, true, "SER-OK-1001", "SER-OK-5005", "SER-OK-1001", "SER-OK-5005")
		})
	}
	if bashBin := findRealBash(); bashBin != "" {
		t.Run("bash_env_default", func(t *testing.T) {
			runSerialCase(t, bashBin, false, "", "SER-OK-5005", "SER-OK-5005", "SER-OK-1001")
		})
		t.Run("bash_flag_wins", func(t *testing.T) {
			runSerialCase(t, bashBin, false, "SER-OK-1001", "SER-OK-5005", "SER-OK-1001", "SER-OK-5005")
		})
	}
}

func TestEnrollmentScriptsVc9ProvisioningVerification(t *testing.T) {
	apkBytes := []byte("vc9-verification-apk")
	apkSum := sha256.Sum256(apkBytes)
	apkSHA := hex.EncodeToString(apkSum[:])
	ts, fullchainPEM, _ := staticPrivateCATLSServer(t, apkBytes)
	mockAdb := buildMockAdbBinary(t)

	type vc9Case struct {
		name           string
		devicesSpec    string
		reprovision    bool
		wantExitZero   bool
		wantStatus     string
		wantSubstrings []string
		wantNoSub      []string
		wantBroadcast  bool
		wantTokenUsed  bool
		wantDeleted    bool
	}

	cases := []vc9Case{
		{
			name:           "a_our_do_skipped_without_reprovision",
			devicesSpec:    "SER-OURDO-1001:device",
			reprovision:    false,
			wantExitZero:   true,
			wantStatus:     "[SKIPPED]",
			wantSubstrings: []string{"Sudah dikelola Cendoryx", "Already managed by Cendoryx", "1 / 1"},
			wantBroadcast:  false,
			wantTokenUsed:  false,
			wantDeleted:    false,
		},
		{
			name:           "b1_refused_then_logcat_ok_sticky_failed",
			devicesSpec:    "SER-REFUSED_THEN_OK-2002:device",
			reprovision:    false,
			wantExitZero:   false,
			wantStatus:     "[FAILED]",
			wantSubstrings: []string{"refused", "0 / 1"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    false,
		},
		{
			name:           "b2_refused_logcat_with_data_ok_sticky_failed",
			devicesSpec:    "SER-REFUSED_DATAOK-2003:device",
			reprovision:    false,
			wantExitZero:   false,
			wantStatus:     "[FAILED]",
			wantSubstrings: []string{"refused", "0 / 1"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    false,
		},
		{
			name:           "b3_broadcast_err_data_failed",
			devicesSpec:    "SER-BCAST_ERR-2004:device",
			reprovision:    false,
			wantExitZero:   false,
			wantStatus:     "[FAILED]",
			wantSubstrings: []string{"ERR_ALREADY_ENROLLED", "0 / 1"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    false,
		},
		{
			name:           "c1_old_agent_without_data_ok_is_ok_when_the_server_has_it",
			devicesSpec:    "SER-OLD_LOGCATOK-3001:device",
			reprovision:    false,
			wantExitZero:   true,
			wantStatus:     "[OK]",
			wantSubstrings: []string{"0 / 1", "SUKSES / OK"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    true,
		},
		{
			name:           "c2_new_logcat_ok_without_data_ok",
			devicesSpec:    "SER-LOGCATOK-3002:device",
			reprovision:    false,
			wantExitZero:   true,
			wantStatus:     "[OK]",
			wantSubstrings: []string{"0 / 1", "SUKSES / OK"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    true,
		},
		{
			name:           "g1_seats_full",
			devicesSpec:    "SER-SEAT-DATAOK-7001:device",
			wantExitZero:   false,
			wantStatus:     "[FAILED]",
			wantSubstrings: []string{"jatah perangkat penuh", "GAGAL / FAILED", "0 / 1"},
			wantNoSub:      []string{"SUKSES", "[OK]"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    false,
		},
		{
			name:           "g2_still_registered",
			devicesSpec:    "SER-STILLREG-DATAOK-7002:device",
			wantExitZero:   false,
			wantStatus:     "[FAILED]",
			wantSubstrings: []string{"masih terdaftar", "GAGAL / FAILED", "0 / 1"},
			wantNoSub:      []string{"SUKSES", "[OK]"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    false,
		},
		{
			name:           "g3_token_used_up",
			devicesSpec:    "SER-DEADTOK-DATAOK-7003:device",
			wantExitZero:   false,
			wantStatus:     "[FAILED]",
			wantSubstrings: []string{"token habis", "GAGAL / FAILED", "0 / 1"},
			wantNoSub:      []string{"SUKSES", "[OK]"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    false,
		},
		{
			name:           "g5_unnamed_refusal_is_only_a_likely_cause",
			devicesSpec:    "SER-MAYBE-DATAOK-7005:device",
			wantExitZero:   false,
			wantStatus:     "[FAILED]",
			wantSubstrings: []string{"Tidak ada jawaban dari server", "Kemungkinan sebab: jatah perangkat penuh", "0 / 1"},
			wantNoSub:      []string{"Server menolak", "SUKSES"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    false,
		},
		{
			name:           "g4_server_never_confirms",
			devicesSpec:    "SER-NOANSWER-DATAOK-7004:device",
			wantExitZero:   false,
			wantStatus:     "[FAILED]",
			wantSubstrings: []string{"Tidak ada jawaban dari server", "GAGAL / FAILED", "0 / 1"},
			wantNoSub:      []string{"SUKSES", "[OK]"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    false,
		},
		{
			name:           "d1_data_ok_without_rejection_self_deletes",
			devicesSpec:    "SER-DATAOK-4001:device",
			reprovision:    false,
			wantExitZero:   true,
			wantStatus:     "[OK]",
			wantSubstrings: []string{"0 / 1", "SUKSES / OK"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    true,
		},
		{
			name:           "d2_reprovision_our_do_with_data_ok_self_deletes",
			devicesSpec:    "SER-OURDO-DATAOK-4002:device",
			reprovision:    true,
			wantExitZero:   true,
			wantStatus:     "[OK]",
			wantSubstrings: []string{"0 / 1", "SUKSES / OK"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    true,
		},
		{
			name:           "d3_reprovision_our_do_old_agent",
			devicesSpec:    "SER-OURDO-4003:device",
			reprovision:    true,
			wantExitZero:   true,
			wantStatus:     "[OK]",
			wantSubstrings: []string{"0 / 1", "SUKSES / OK"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    true,
		},
		{
			name:           "e1_pid_filter_ignores_different_pid",
			devicesSpec:    "SER-PID_OTHER-DATAOK-5001:device",
			reprovision:    false,
			wantExitZero:   true,
			wantStatus:     "[OK]",
			wantSubstrings: []string{"0 / 1", "SUKSES / OK"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    true,
		},
		{
			name:           "e2_pid_filter_catches_matching_pid_time_format",
			devicesSpec:    "SER-PID_MATCH-DATAOK-5002:device",
			reprovision:    false,
			wantExitZero:   false,
			wantStatus:     "[FAILED]",
			wantSubstrings: []string{"refused", "0 / 1"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    false,
		},
		{
			name:           "f1_t200_fallback_ignores_old_refused",
			devicesSpec:    "SER-T200_OLDREFUSED-DATAOK-6001:device",
			reprovision:    false,
			wantExitZero:   true,
			wantStatus:     "[OK]",
			wantSubstrings: []string{"0 / 1", "SUKSES / OK"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    true,
		},
		{
			name:           "f2_t200_fallback_catches_new_refused",
			devicesSpec:    "SER-T200_NEWREFUSED-DATAOK-6002:device",
			reprovision:    false,
			wantExitZero:   false,
			wantStatus:     "[FAILED]",
			wantSubstrings: []string{"refused", "0 / 1"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    false,
		},
		{
			name:           "f3_no_timestamp_leaves_the_verdict_to_the_server",
			devicesSpec:    "SER-NODATE_REFUSED-6003:device",
			reprovision:    false,
			wantExitZero:   true,
			wantStatus:     "[OK]",
			wantSubstrings: []string{"0 / 1", "SUKSES / OK"},
			wantBroadcast:  true,
			wantTokenUsed:  true,
			wantDeleted:    true,
		},
	}

	runCase := func(t *testing.T, runner string, isPS bool, tc vc9Case) {
		t.Helper()
		t.Parallel()
		dir := t.TempDir()
		stateDir := filepath.Join(dir, "state")
		logFile := filepath.Join(dir, "adb.log")
		tok := "tokVc9Secret1"
		data := adbScriptData{
			GroupName:         "Lab vc9",
			TokenIDs:          []string{"00000000-0000-4000-8000-000000000861"},
			ExpiresAt:         "2026-12-03T12:00:00Z",
			DeviceCount:       1,
			ServerURL:         ts.URL,
			Tokens:            []string{tok},
			SPKIPins:          "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70=",
			AgentAPKURL:       ts.URL + AgentAPKPath,
			ExpectedAPKSHA256: apkSHA,
			ServerCAPEM:       fullchainPEM,
		}

		var scriptPath string
		var args []string
		if isPS {
			scriptPath = filepath.Join(dir, "vc9.ps1")
			if err := os.WriteFile(scriptPath, []byte(renderPowerShellProvisionScript(data)), 0o600); err != nil {
				t.Fatal(err)
			}
			args = []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath}
			if tc.reprovision {
				args = append(args, "-Reprovision")
			}
		} else {
			scriptPath = filepath.Join(dir, "vc9.sh")
			if err := os.WriteFile(scriptPath, []byte(renderBashProvisionScript(data)), 0o700); err != nil {
				t.Fatal(err)
			}
			args = []string{scriptPath}
			if tc.reprovision {
				args = append(args, "--reprovision")
			}
		}

		outBytes, err := runProvisionScript(t, runner, args, mockAdb, tc.devicesSpec, logFile, stateDir, "")
		out := string(outBytes)
		if tc.wantExitZero && err != nil {
			t.Fatalf("%s (%s) expected exit 0, got %v\n%s", runner, tc.name, err, out)
		}
		if !tc.wantExitZero && err == nil {
			t.Fatalf("%s (%s) expected non-zero exit, got 0\n%s", runner, tc.name, out)
		}
		if !strings.Contains(out, tc.wantStatus) {
			t.Errorf("%s (%s) missing status %q:\n%s", runner, tc.name, tc.wantStatus, out)
		}
		for _, sub := range tc.wantSubstrings {
			if !strings.Contains(out, sub) {
				t.Errorf("%s (%s) missing %q:\n%s", runner, tc.name, sub, out)
			}
		}
		for _, sub := range tc.wantNoSub {
			if strings.Contains(out, sub) {
				t.Errorf("%s (%s) unexpectedly contained %q:\n%s", runner, tc.name, sub, out)
			}
		}

		logBytes, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatal(err)
		}
		logText := string(logBytes)
		hasBroadcast := strings.Contains(logText, "am broadcast")
		if hasBroadcast != tc.wantBroadcast {
			t.Errorf("%s (%s) broadcast called=%v, want %v\nlog:\n%s", runner, tc.name, hasBroadcast, tc.wantBroadcast, logText)
		}
		hasTokInStdin := strings.Contains(logText, tok)
		if hasTokInStdin != tc.wantTokenUsed {
			t.Errorf("%s (%s) token consumed=%v, want %v\nlog:\n%s", runner, tc.name, hasTokInStdin, tc.wantTokenUsed, logText)
		}
		if tc.reprovision && strings.Contains(logText, "dpm set-device-owner") {
			t.Errorf("%s (%s) should not call dpm set-device-owner when already DO:\n%s", runner, tc.name, logText)
		}

		_, statErr := os.Stat(scriptPath)
		if tc.wantDeleted && !os.IsNotExist(statErr) {
			t.Errorf("%s (%s) expected script deleted, statErr=%v", runner, tc.name, statErr)
		}
		if !tc.wantDeleted && statErr != nil {
			t.Errorf("%s (%s) expected script kept, statErr=%v", runner, tc.name, statErr)
		}
	}

	for _, psBin := range findPowerShells() {
		psBin := psBin
		tag := strings.TrimSuffix(strings.ToLower(filepath.Base(psBin)), filepath.Ext(psBin))
		for _, tc := range cases {
			tc := tc
			t.Run(tag+"_"+tc.name, func(t *testing.T) {
				runCase(t, psBin, true, tc)
			})
		}
	}
	if bashBin := findRealBash(); bashBin != "" {
		for _, tc := range cases {
			tc := tc
			t.Run("bash_"+tc.name, func(t *testing.T) {
				runCase(t, bashBin, false, tc)
			})
		}
	}
}

func TestEnrollmentScriptDetectsUpdateIncompatible(t *testing.T) {
	apkBytes := []byte("fake-apk-payload-for-install-detection")
	apkSum := sha256.Sum256(apkBytes)
	apkSHA := hex.EncodeToString(apkSum[:])
	ts, fullchainPEM, _ := staticPrivateCATLSServer(t, apkBytes)

	data := adbScriptData{
		GroupName:         "Lab P2",
		TokenIDs:          []string{"00000000-0000-4000-8000-000000000899"},
		ExpiresAt:         "2026-12-03T12:00:00Z",
		DeviceCount:       1,
		ServerURL:         "https://10.10.6.9:8443",
		Tokens:            []string{"tokP2InstallErr1"},
		SPKIPins:          "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70=",
		AgentAPKURL:       ts.URL + AgentAPKPath,
		ExpectedAPKSHA256: apkSHA,
		ServerCAPEM:       fullchainPEM,
	}

	psScript := renderPowerShellProvisionScript(data)
	shScript := renderBashProvisionScript(data)
	for name, body := range map[string]string{"ps1": psScript, "sh": shScript} {
		for _, want := range []string{
			"INSTALL_FAILED_UPDATE_INCOMPATIBLE",
			"INSTALL_FAILED_VERSION_DOWNGRADE",
			"beda kunci tanda tangan",
			"perlu reset pabrik",
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s script missing %q", name, want)
			}
		}
	}
	if strings.Contains(shScript, `install -r "$tmp_apk" >/dev/null 2>&1`) {
		t.Fatal("sh script still redirects adb install -r output to /dev/null")
	}

	mockAdb := buildMockAdbBinary(t)
	runInstallErr := func(t *testing.T, runner string, isPS bool, serial, wantSub string) {
		t.Helper()
		dir := t.TempDir()
		stateDir := filepath.Join(dir, "state")
		logFile := filepath.Join(dir, "adb.log")
		var scriptPath string
		var args []string
		if isPS {
			scriptPath = filepath.Join(dir, "p2.ps1")
			if err := os.WriteFile(scriptPath, []byte(psScript), 0o600); err != nil {
				t.Fatal(err)
			}
			args = []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath}
		} else {
			scriptPath = filepath.Join(dir, "p2.sh")
			if err := os.WriteFile(scriptPath, []byte(shScript), 0o700); err != nil {
				t.Fatal(err)
			}
			args = []string{scriptPath}
		}
		outBytes, err := runProvisionScript(t, runner, args, mockAdb, serial+":device", logFile, stateDir, "")
		out := string(outBytes)
		t.Logf("%s (%s) simulation output:\n%s", filepath.Base(runner), serial, out)
		if err == nil {
			t.Fatalf("%s (%s) expected non-zero exit on install failure, got 0\n%s", runner, serial, out)
		}
		if !strings.Contains(out, wantSub) {
			t.Fatalf("%s (%s) output missing %q:\n%s", runner, serial, wantSub, out)
		}
		logBytes, rerr := os.ReadFile(logFile)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if strings.Contains(string(logBytes), "tokP2InstallErr1") {
			t.Fatalf("%s (%s) consumed token despite install failure", runner, serial)
		}
	}

	for _, psBin := range findPowerShells() {
		psBin := psBin
		tag := strings.TrimSuffix(strings.ToLower(filepath.Base(psBin)), filepath.Ext(psBin))
		t.Run(tag+"_update_incompatible", func(t *testing.T) {
			runInstallErr(t, psBin, true, "SER-INCOMPAT_1", "beda kunci tanda tangan")
		})
		t.Run(tag+"_version_downgrade", func(t *testing.T) {
			runInstallErr(t, psBin, true, "SER-DOWNGRADE_1", "INSTALL_FAILED_VERSION_DOWNGRADE")
		})
	}
	if bashBin := findRealBash(); bashBin != "" {
		t.Run("bash_update_incompatible", func(t *testing.T) {
			runInstallErr(t, bashBin, false, "SER-INCOMPAT_1", "beda kunci tanda tangan")
		})
		t.Run("bash_version_downgrade", func(t *testing.T) {
			runInstallErr(t, bashBin, false, "SER-DOWNGRADE_1", "INSTALL_FAILED_VERSION_DOWNGRADE")
		})
	}
}

func buildMockAdbBinary(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cdx-mock-adb-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for i := 0; i < 10; i++ {
			if os.RemoveAll(dir) == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	src := filepath.Join(dir, "mock_adb.go")
	binName := "adb"
	if runtime.GOOS == "windows" {
		binName = "adb.exe"
	}
	bin := filepath.Join(dir, binName)
	code := `package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	logPath := os.Getenv("MOCK_ADB_LOG")
	argsLine := "ARGS:" + strings.Join(os.Args[1:], " ") + "\n"
	appendLog(logPath, argsLine)

	args := os.Args[1:]
	if len(args) == 1 && args[0] == "devices" {
		fmt.Println("List of devices attached")
		for _, entry := range strings.Split(os.Getenv("MOCK_ADB_DEVICES"), ",") {
			if entry == "" {
				continue
			}
			parts := strings.SplitN(entry, ":", 2)
			fmt.Printf("%s\t%s\n", parts[0], parts[1])
		}
		return
	}

	if len(args) >= 3 && args[0] == "-s" {
		serial := args[1]
		rest := strings.Join(args[2:], " ")
		switch {
		case rest == "shell dumpsys device_policy":
			fmt.Println("Current Device Policy Manager state:")
			if strings.Contains(serial, "OURDO") {
				fmt.Println("  Current Device Owner:")
				fmt.Println("    admin=ComponentInfo{id.cendoryx.agent/id.cendoryx.agent.admin.CendoryxAdminReceiver}")
				fmt.Println("    package=id.cendoryx.agent")
			} else if strings.Contains(serial, "OTHERDO") {
				fmt.Println("  Current Device Owner:")
				fmt.Println("    admin=ComponentInfo{com.other.mdm/.AdminReceiver}")
				fmt.Println("    package=com.other.mdm")
			}
			return
		case rest == "shell dumpsys account":
			if strings.Contains(serial, "ACCOUNTS") {
				fmt.Println("Accounts: 1")
				fmt.Println("  Account {name=user@example.com, type=com.google}")
			} else {
				fmt.Println("Accounts: 0")
			}
			return
		case strings.HasPrefix(rest, "install -r "):
			if strings.Contains(serial, "INCOMPAT_") {
				fmt.Fprintln(os.Stderr, "adb: failed to install agent.apk: Failure [INSTALL_FAILED_UPDATE_INCOMPATIBLE: Existing package id.cendoryx.agent signatures do not match newer version; ignoring!]")
				os.Exit(1)
			}
			if strings.Contains(serial, "DOWNGRADE_") {
				fmt.Fprintln(os.Stderr, "adb: failed to install agent.apk: Failure [INSTALL_FAILED_VERSION_DOWNGRADE]")
				os.Exit(1)
			}
			fmt.Println("Success")
			return
		case rest == "shell dpm set-device-owner id.cendoryx.agent/.admin.CendoryxAdminReceiver":
			fmt.Println("Success: Device owner set to package id.cendoryx.agent")
			return
		case rest == "shell pidof id.cendoryx.agent":
			if strings.Contains(serial, "PID_") {
				fmt.Println("1234")
			} else {
				os.Exit(1)
			}
			return
		case rest == "shell date '+%m-%d %H:%M:%S.000'":
			if strings.Contains(serial, "NODATE") {
				fmt.Fprintln(os.Stderr, "date: failed")
				os.Exit(1)
			}
			fmt.Println("12-04 01:55:00.000")
			return
		case strings.HasPrefix(rest, "logcat -d "):
			if strings.Contains(serial, "T200_") && strings.Contains(rest, " -T ") {
				fmt.Fprintln(os.Stderr, "logcat: invalid option -- T")
				os.Exit(1)
			}
			switch {
			case strings.Contains(serial, "REFUSED_THEN_OK"):
				fmt.Println("12-04 01:55:01.100  1234  1234 W CendoryxUsbProvision: usb provisioning refused: deviceOwner=true phase=ENROLLED")
				fmt.Println("12-04 01:55:01.200  1234  1234 I CendoryxUsbProvision: usb provisioning processed: Ok; token redacted")
			case strings.Contains(serial, "REFUSED_DATAOK"):
				fmt.Println("12-04 01:55:01.100  1234  1234 W CendoryxUsbProvision: usb provisioning refused: deviceOwner=true phase=ENROLLED")
			case strings.Contains(serial, "OLD_LOGCATOK"):
				fmt.Println("12-04 01:50:00.000  1234  1234 I CendoryxUsbProvision: usb provisioning processed: Ok; token redacted")
			case strings.Contains(serial, "LOGCATOK") || (strings.Contains(serial, "OURDO") && !strings.Contains(serial, "DATAOK")):
				fmt.Println("12-04 01:55:01.123  1234  1234 I CendoryxUsbProvision: usb provisioning processed: Ok; token redacted")
			case strings.Contains(serial, "PID_OTHER"):
				fmt.Println("12-04 01:55:01.123  9999  9999 W CendoryxUsbProvision: usb provisioning refused: other process")
			case strings.Contains(serial, "PID_MATCH"):
				fmt.Println("12-04 01:55:01.123 W/CendoryxUsbProvision( 1234): usb provisioning refused: deviceOwner=true phase=ENROLLED")
			case strings.Contains(serial, "T200_OLDREFUSED"):
				fmt.Println("12-04 01:54:59.999  1234  1234 W CendoryxUsbProvision: usb provisioning refused: stale entry")
			case strings.Contains(serial, "T200_NEWREFUSED") || strings.Contains(serial, "NODATE_REFUSED"):
				fmt.Println("12-04 01:55:01.000  1234  1234 W CendoryxUsbProvision: usb provisioning refused: deviceOwner=true phase=ENROLLED")
			}
			return
		case rest == "shell getprop ro.serialno":
			fmt.Println(serial)
			return
		case rest == "shell am start -n id.cendoryx.agent/.ui.StatusActivity":
			fmt.Println("Starting: Intent { cmp=id.cendoryx.agent/.ui.StatusActivity }")
			return
		case rest == "shell":
			inBytes, _ := io.ReadAll(os.Stdin)
			appendLog(logPath, "STDIN:"+serial+":"+string(inBytes)+"\n")
			fmt.Println("Broadcasting: Intent { act=id.cendoryx.agent.USB_PROVISION (has extras) }")
			if strings.Contains(serial, "BCAST_ERR") {
				fmt.Println("Broadcast completed: result=0, data=\"ERR_ALREADY_ENROLLED\"")
			} else if strings.Contains(serial, "DATAOK") || strings.HasPrefix(serial, "SER-OK-") || strings.HasPrefix(serial, "SER-LAB-") {
				fmt.Println("Broadcast completed: result=-1, data=\"OK\"")
			} else {
				fmt.Println("Broadcast completed: result=0")
			}
			return
		}
	}
	fmt.Fprintf(os.Stderr, "unexpected mock adb args: %v\n", args)
	os.Exit(2)
}

func appendLog(path, line string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line)
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", bin, src).CombinedOutput(); err != nil {
		t.Fatalf("build mock adb: %v\n%s", err, out)
	}
	return bin
}

// serveEnrollResult is the mock of POST /v1/agent/enroll/result: the serial picks the verdict.
func serveEnrollResult(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/v1/agent/enroll/result" {
		return false
	}
	var req struct {
		SerialNumber string `json:"serial_number"`
	}
	if r.Method != http.MethodPost || bearerToken(r) == "" || json.NewDecoder(r.Body).Decode(&req) != nil || req.SerialNumber == "" {
		w.WriteHeader(http.StatusBadRequest)
		return true
	}
	answer := `{"result":"accepted"}`
	for marker, verdict := range map[string]string{
		"SEAT": `{"result":"refused","category":"license"}`, "STILLREG": `{"result":"refused","category":"device"}`,
		"DEADTOK": `{"result":"refused","category":"token"}`, "NOANSWER": `{"result":"pending"}`,
		"MAYBE": `{"result":"pending","possible":"license"}`,
	} {
		if strings.Contains(req.SerialNumber, marker) {
			answer = verdict
		}
	}
	_, _ = io.WriteString(w, answer)
	return true
}

func findPowerShells() []string {
	var out []string
	for _, name := range []string{"powershell", "pwsh"} {
		if p, err := exec.LookPath(name); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func findRealBash() string {
	if runtime.GOOS == "windows" {
		gitBash := `C:\Program Files\Git\bin\bash.exe`
		if _, err := os.Stat(gitBash); err == nil {
			return gitBash
		}
	}
	if p, err := exec.LookPath("bash"); err == nil && !strings.Contains(strings.ToLower(p), `system32\bash.exe`) {
		return p
	}
	return ""
}

func extractAllQuotedTokens(t *testing.T, body, blockPattern string) []string {
	t.Helper()
	reBlock := regexp.MustCompile(blockPattern)
	bm := reBlock.FindStringSubmatch(body)
	if len(bm) < 2 {
		t.Fatalf("block pattern %q not found in script", blockPattern)
	}
	reTok := regexp.MustCompile(`'([A-Za-z0-9_-]+)'`)
	matches := reTok.FindAllStringSubmatch(bm[1], -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, m[1])
	}
	return out
}

func runProvisionScript(t *testing.T, runner string, args []string, mockAdb, devicesSpec, logFile, stateDir, androidSerial string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, runner, args...)
	cmd.WaitDelay = 3 * time.Second
	cmd.Env = append(os.Environ(),
		"ADB="+mockAdb,
		"MOCK_ADB_DEVICES="+devicesSpec,
		"MOCK_ADB_LOG="+logFile,
		"LOCALAPPDATA="+stateDir,
		"HOME="+stateDir,
		"XDG_STATE_HOME="+stateDir,
		"ANDROID_SERIAL="+androidSerial,
		"CENDORYX_ENROLL_WAIT_SECONDS=3",
		"POWERSHELL_TELEMETRY_OPTOUT=1",
		"POWERSHELL_UPDATECHECK=Off",
		"DOTNET_CLI_TELEMETRY_OPTOUT=1",
	)
	return outputOfScript(t, cmd)
}

// outputOfScript is cmd.CombinedOutput, except that it does not wait for a process that has
// already exited but never goes away: antivirus hook DLLs (seen: Panda's PSNInj*.dll) can
// spin inside ExitProcess after PowerShell has finished. The script's own exit code is used.
func outputOfScript(t *testing.T, cmd *exec.Cmd) ([]byte, error) {
	t.Helper()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for lingering := 0; ; {
		select {
		case err := <-done:
			return out.Bytes(), err
		case <-tick.C:
		}
		code, exited := exitCodeSet(cmd.Process.Pid)
		if !exited {
			continue
		}
		if lingering++; lingering < 5 { // a normal exit is gone well within this
			continue
		}
		_ = cmd.Process.Kill()
		<-done
		t.Logf("pid %d exited with code %d but never went away (hung in ExitProcess); killed it", cmd.Process.Pid, code)
		if code != 0 {
			return out.Bytes(), fmt.Errorf("exit status %d", code)
		}
		return out.Bytes(), nil
	}
}

func checkPowerShellSyntax(t *testing.T, psBin, script string) {
	t.Helper()
	psFile := filepath.Join(t.TempDir(), "provision.ps1")
	if err := os.WriteFile(psFile, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	checkCmd := `$errs = $null; [void][System.Management.Automation.Language.Parser]::ParseFile('` + strings.ReplaceAll(psFile, "'", "''") + `', [ref]$null, [ref]$errs); if ($errs -and $errs.Count -gt 0) { $errs | ForEach-Object { Write-Error $_.ToString() }; exit 1 }`
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, psBin, "-NoProfile", "-NonInteractive", "-Command", checkCmd)
	cmd.WaitDelay = 3 * time.Second
	cmd.Env = append(os.Environ(), "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("PowerShell syntax parse failed (%s): %v\n%s", psBin, err, out)
	}
}

// Every way out of the per-device loop drops the token, and the wait cannot be stretched
// without bound.
func TestEnrollmentScriptsClearTheTokenAndBoundTheWait(t *testing.T) {
	data := adbScriptData{Tokens: []string{"tok"}, TokenIDs: []string{"id"}, DeviceCount: 1}
	for name, c := range map[string]struct{ script, from, clear, bound string }{
		"ps1": {renderPowerShellProvisionScript(data), "Save-UsedTokenId -Tid $tid", "$tok = ''", "600)"},
		"sh":  {renderBashProvisionScript(data), `mark_token_used "$tid"`, `tok=""`, "wait=600"},
	} {
		if !strings.Contains(c.script, c.bound) {
			t.Errorf("%s: the wait is not capped at 600 s", name)
		}
		_, loop, found := strings.Cut(c.script, c.from)
		loop, _, _ = strings.Cut(loop, "am start -n id.cendoryx.agent")
		parts := regexp.MustCompile(`(?m)^\s+continue\s*$`).Split(loop, -1)
		if !found || len(parts) < 5 {
			t.Fatalf("%s: found %d exits after the token was taken, want 4", name, len(parts)-1)
		}
		for i, block := range parts[:len(parts)-1] {
			if !strings.Contains(block, c.clear) {
				t.Errorf("%s: exit %d keeps the token", name, i+1)
			}
		}
	}
}
