package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	en     *fakeEnrollment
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
		en: &fakeEnrollment{
			issued: store.EnrollmentToken{
				ID:        testTokenID,
				TenantID:  fa.session.TenantID,
				CreatedAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC),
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
	valid := provisioningConfig{
		AgentPublicURL:            "https://10.10.6.9:8443",
		ServerSPKIPins:            []string{"9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70="},
		AgentAPKURL:               "https://10.10.6.9/agent/cendoryx-agent.apk",
		AgentAPKSHA256:            strings.Repeat("01234567", 8),
		AgentAPKSignatureChecksum: "2Hu8SBsZ1pdRCrKUG1W-iVGzyo-5a3XpYyEXnwmT8AY",
	}
	if issues := validateProvisioningConfig(valid); len(issues) != 0 {
		t.Fatalf("valid config had issues: %+v", issues)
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
	// Misconfigured: localhost + no APK uploaded.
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

	// Ready once agent URL is reachable HTTPS and APK is uploaded with HTTPS dashboard URL.
	f2 := newScriptTestServer(t, "owner", nil)
	seedUploadedAPK(t, f2)
	rr2 := do(f2.h, f2.cookie, http.MethodGet, "/v1/enrollment/config", "")
	if rr2.Code != http.StatusOK {
		t.Fatalf("GET ready = %d %s", rr2.Code, rr2.Body.String())
	}
	var ready enrollmentConfigResponse
	_ = json.Unmarshal(rr2.Body.Bytes(), &ready)
	if !ready.ReadyForADBScript || !ready.ReadyForBlankQR || len(ready.Issues) != 0 {
		t.Fatalf("expected ready config, got %+v", ready)
	}
	if ready.AgentAPKVersion != "0.9.0" {
		t.Fatalf("AgentAPKVersion = %q, want 0.9.0", ready.AgentAPKVersion)
	}
}

func TestEnrollmentScriptsValidationRBACAndCSRF(t *testing.T) {
	f := newScriptTestServer(t, "owner", nil)
	seedUploadedAPK(t, f)

	// Unauth and wrong origin.
	if rr := do(f.h, nil, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"windows"}`, "Origin", "http://localhost:5173"); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauth POST = %d, want 401", rr.Code)
	}
	if rr := do(f.h, f.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"windows"}`, "Origin", "https://evil.example"); rr.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d, want 403", rr.Code)
	}

	// Non-enrollment roles forbidden.
	for _, role := range []string{"viewer", "helpdesk", "operator_manager"} {
		rf := newScriptTestServer(t, role, nil)
		seedUploadedAPK(t, rf)
		if rr := do(rf.h, rf.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"windows"}`, "Origin", "http://localhost:5173"); rr.Code != http.StatusForbidden {
			t.Fatalf("role %s POST = %d, want 403", role, rr.Code)
		}
	}

	// 400 validation errors.
	badBodies := map[string]string{
		"invalid json":  `{`,
		"unknown field": `{"group_id":"` + testGroupID + `","platform":"windows","extra":1}`,
		"bad uuid":      `{"group_id":"not-a-uuid","platform":"windows"}`,
		"foreign group": `{"group_id":"00000000-0000-0000-0000-000000000099","platform":"windows"}`,
		"bad platform":  `{"group_id":"` + testGroupID + `","platform":"macos"}`,
		"ttl too low":   `{"group_id":"` + testGroupID + `","platform":"unix","ttl_seconds":299}`,
		"ttl too high":  `{"group_id":"` + testGroupID + `","platform":"unix","ttl_seconds":3601}`,
		"max_uses low":  `{"group_id":"` + testGroupID + `","platform":"unix","max_uses":0}`,
		"max_uses high": `{"group_id":"` + testGroupID + `","platform":"unix","max_uses":11}`,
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

	// 409 when server is misconfigured (localhost / missing APK).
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

func TestEnrollmentScriptsWindowsAndUnixGenerationAndAudit(t *testing.T) {
	f := newScriptTestServer(t, "admin", nil)
	meta := seedUploadedAPK(t, f)

	// 1) Windows .ps1
	rrWin := do(f.h, f.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"windows"}`, "Origin", "http://localhost:5173")
	if rrWin.Code != http.StatusOK {
		t.Fatalf("windows script = %d %s", rrWin.Code, rrWin.Body.String())
	}
	if ct := rrWin.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cd := rrWin.Header().Get("Content-Disposition"); cd != `attachment; filename="cendoryx-provision-gudang-utama-1-20261203.ps1"` {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	if cc := rrWin.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if rrWin.Header().Get("Pragma") != "no-cache" || rrWin.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: pragma=%q nosniff=%q", rrWin.Header().Get("Pragma"), rrWin.Header().Get("X-Content-Type-Options"))
	}
	if rrWin.Header().Get("X-Cendoryx-Token-Id") != testTokenID || rrWin.Header().Get("X-Cendoryx-Expires-At") == "" {
		t.Fatalf("missing token headers: id=%q exp=%q", rrWin.Header().Get("X-Cendoryx-Token-Id"), rrWin.Header().Get("X-Cendoryx-Expires-At"))
	}

	psBody := rrWin.Body.String()
	psToken := extractQuotedValue(t, psBody, `\$Token = '([^']+)'`)
	if string(f.en.gotReq.TokenHash) != string(store.HashEnrollmentToken(psToken)) {
		t.Fatal("stored token hash does not match token embedded in .ps1")
	}
	if f.en.gotReq.MaxUses != 1 || f.en.gotReq.ServerAddress != "https://10.10.6.9:8443" {
		t.Fatalf("unexpected token request: %+v", f.en.gotReq)
	}
	for _, want := range []string{
		"https://10.10.6.9:8443",
		"https://10.10.6.9/agent/cendoryx-agent.apk",
		meta.SHA256,
		"9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70=",
		"UsbProvisionReceiver",
		"BEGIN CERTIFICATE",
		"| & $adb -s $Serial shell",
		"$MaxUses -eq 1 -and -not $KeepScript",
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

	// Verify PowerShell syntax when powershell/pwsh is installed.
	if psBin, err := exec.LookPath("pwsh"); err == nil {
		checkPowerShellSyntax(t, psBin, psBody)
	} else if psBin, err := exec.LookPath("powershell"); err == nil {
		checkPowerShellSyntax(t, psBin, psBody)
	}

	// 2) Unix .sh
	rrUnix := do(f.h, f.cookie, http.MethodPost, "/v1/enrollment-scripts", `{"group_id":"`+testGroupID+`","platform":"unix","ttl_seconds":900,"max_uses":3}`, "Origin", "http://localhost:5173")
	if rrUnix.Code != http.StatusOK {
		t.Fatalf("unix script = %d %s", rrUnix.Code, rrUnix.Body.String())
	}
	if cd := rrUnix.Header().Get("Content-Disposition"); cd != `attachment; filename="cendoryx-provision-gudang-utama-1-20261203.sh"` {
		t.Fatalf("unix Content-Disposition = %q", cd)
	}
	shBytes := rrUnix.Body.Bytes()
	if bytes.Contains(shBytes, []byte("\r")) {
		t.Fatal(".sh script contains CR (\\r); LF only is required")
	}
	shBody := string(shBytes)
	shToken := extractQuotedValue(t, shBody, `TOKEN='([^']+)'`)
	if shToken == psToken {
		t.Fatal("reused raw token across requests")
	}
	if string(f.en.gotReq.TokenHash) != string(store.HashEnrollmentToken(shToken)) {
		t.Fatal("stored token hash does not match token embedded in .sh")
	}
	if f.en.gotReq.MaxUses != 3 {
		t.Fatalf("max_uses = %d, want 3", f.en.gotReq.MaxUses)
	}
	for _, want := range []string{
		"#!/usr/bin/env bash",
		"set -euo pipefail",
		"MAX_USES=3",
		"https://10.10.6.9:8443",
		"https://10.10.6.9/agent/cendoryx-agent.apk",
		meta.SHA256,
		"UsbProvisionReceiver",
		"BEGIN CERTIFICATE",
		`| "$adb_cmd" -s "$SERIAL" shell`,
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

	// Verify bash syntax when bash is available (skip Windows WSL stub if not real bash).
	if bashBin, err := exec.LookPath("bash"); err == nil && !strings.Contains(strings.ToLower(bashBin), `system32\bash.exe`) {
		shFile := filepath.Join(t.TempDir(), "provision.sh")
		if err := os.WriteFile(shFile, shBytes, 0o700); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(bashBin, "-n", shFile).CombinedOutput(); err != nil {
			t.Fatalf("bash -n failed: %v\n%s", err, out)
		}
	}

	// Verify audit trail recorded enrollment.adb_script without raw token.
	if len(f.au.events) != 2 {
		t.Fatalf("audit events = %d, want 2", len(f.au.events))
	}
	for i, ev := range f.au.events {
		if ev.action != "enrollment.adb_script" {
			t.Errorf("audit[%d].action = %q, want enrollment.adb_script", i, ev.action)
		}
		if ev.details["token_id"] != testTokenID || ev.details["group_id"] != testGroupID {
			t.Errorf("audit[%d].details missing ids: %+v", i, ev.details)
		}
		rawJSON, _ := json.Marshal(ev.details)
		if strings.Contains(string(rawJSON), psToken) || strings.Contains(string(rawJSON), shToken) {
			t.Fatalf("audit[%d] leaked raw token!", i)
		}
	}
	if f.au.events[0].details["platform"] != "windows" || f.au.events[1].details["platform"] != "unix" {
		t.Fatalf("unexpected platforms in audit: %+v %+v", f.au.events[0].details, f.au.events[1].details)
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

func extractQuotedValue(t *testing.T, body, pattern string) string {
	t.Helper()
	re := regexp.MustCompile(pattern)
	m := re.FindStringSubmatch(body)
	if len(m) < 2 {
		t.Fatalf("pattern %q not found in script", pattern)
	}
	return m[1]
}

func checkPowerShellSyntax(t *testing.T, psBin, script string) {
	t.Helper()
	psFile := filepath.Join(t.TempDir(), "provision.ps1")
	if err := os.WriteFile(psFile, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	checkCmd := `$errs = $null; [void][System.Management.Automation.Language.Parser]::ParseFile('` + strings.ReplaceAll(psFile, "'", "''") + `', [ref]$null, [ref]$errs); if ($errs -and $errs.Count -gt 0) { $errs | ForEach-Object { Write-Error $_.ToString() }; exit 1 }`
	if out, err := exec.Command(psBin, "-NoProfile", "-NonInteractive", "-Command", checkCmd).CombinedOutput(); err != nil {
		t.Fatalf("PowerShell syntax parse failed (%s): %v\n%s", psBin, err, out)
	}
}
