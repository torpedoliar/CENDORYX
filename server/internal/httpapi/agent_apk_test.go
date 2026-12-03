package httpapi

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/agentapk"
	"github.com/cendoryx/cendoryx/server/internal/apkinfo/apkinfotest"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

type agentAPKFixture struct {
	h      http.Handler
	cookie *http.Cookie
	apk    *agentapk.Store
	apps   *fakeAppStore
	enroll *fakeEnrollment
	apkDir string
}

func agentAPKServer(t *testing.T, instanceAdmin bool, withBox bool) agentAPKFixture {
	t.Helper()
	dir := t.TempDir()
	st, err := agentapk.Open(filepath.Join(dir, "agent"))
	if err != nil {
		t.Fatal(err)
	}
	f := agentAPKFixture{apk: st, apps: &fakeAppStore{}, enroll: &fakeEnrollment{}, apkDir: filepath.Join(dir, "apk")}
	f.h, f.cookie, _ = instanceSettingsServerWith(t, instanceAdmin, func(o *Options) {
		o.AgentAPK, o.Apps, o.APKDir, o.Enrollment = st, f.apps, f.apkDir, f.enroll
		o.Network = fakeNetwork{dashboard: "https://mdm.example.com"}
		if withBox {
			k, _ := secretbox.NewKey()
			o.SecretBox, _ = secretbox.New(k)
		}
	})
	return f
}

func uploadAgent(f agentAPKFixture, apk []byte, channel string) *httptest.ResponseRecorder {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if channel != "" {
		_ = mw.WriteField("channel", channel)
	}
	part, _ := mw.CreateFormFile("apk", "agent.apk")
	_, _ = part.Write(apk)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/v1/instance/agent-apk", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", "http://localhost:5173")
	req.AddCookie(f.cookie)
	rr := httptest.NewRecorder()
	f.h.ServeHTTP(rr, req)
	return rr
}

// The instance admin uploads the agent; the server reads its version and signing
// certificate, serves the bytes to anyone at /agent/cendoryx-agent.apk, and publishes the
// same build to the update catalog.
func TestAgentAPKUploadServesAndPublishes(t *testing.T) {
	f := agentAPKServer(t, true, true)
	raw, cert := apkinfotest.Signed("id.cendoryx.agent", 7, "0.7.0")
	rr := uploadAgent(f, raw, "stable")
	if rr.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", rr.Code, rr.Body.String())
	}
	var out agentAPKDTO
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	sum := sha256.Sum256(cert)
	if out.SignatureChecksum != base64.RawURLEncoding.EncodeToString(sum[:]) || out.VersionCode != 7 || out.VersionName != "0.7.0" {
		t.Fatalf("upload view = %+v", out)
	}
	if out.DownloadURL != "https://mdm.example.com/agent/cendoryx-agent.apk" {
		t.Fatalf("download url = %s", out.DownloadURL)
	}
	if out.CatalogRelease == "" || f.apps.created.Package != "id.cendoryx.agent" || f.apps.created.Channel != "stable" || f.apps.created.VersionCode != 7 {
		t.Fatalf("catalog = %+v (%s)", f.apps.created, out.CatalogNote)
	}
	if b, err := os.ReadFile(filepath.Join(f.apkDir, "00000000-0000-0000-0000-000000000011", f.apps.created.StoredName)); err != nil || !bytes.Equal(b, raw) {
		t.Fatalf("catalog copy missing or different: %v", err)
	}
	// Public download, no session: the setup wizard has none.
	get := httptest.NewRecorder()
	f.h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, AgentAPKPath, nil))
	if get.Code != http.StatusOK || !bytes.Equal(get.Body.Bytes(), raw) || get.Header().Get("Content-Type") != "application/vnd.android.package-archive" {
		t.Fatalf("download = %d %q", get.Code, get.Header().Get("Content-Type"))
	}
	head := httptest.NewRecorder()
	f.h.ServeHTTP(head, httptest.NewRequest(http.MethodHead, AgentAPKPath, nil))
	if head.Code != http.StatusOK {
		t.Fatalf("head = %d", head.Code)
	}
}

// An unsigned APK, another package or junk never replaces the served agent.
func TestAgentAPKUploadRejectsUnsignedAndForeign(t *testing.T) {
	f := agentAPKServer(t, true, true)
	good, _ := apkinfotest.Signed("id.cendoryx.agent", 3, "0.3")
	if rr := uploadAgent(f, good, "none"); rr.Code != http.StatusCreated {
		t.Fatalf("good upload = %d %s", rr.Code, rr.Body.String())
	}
	unsigned := apkinfotest.APK(apkinfotest.Manifest("id.cendoryx.agent", 4, "0.4"), nil)
	foreign, _ := apkinfotest.Signed("com.example.other", 9, "9")
	for name, b := range map[string][]byte{"unsigned": unsigned, "foreign": foreign, "junk": []byte("not an apk")} {
		rr := uploadAgent(f, b, "none")
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d %s", name, rr.Code, rr.Body.String())
		}
		if name == "unsigned" && !strings.Contains(rr.Body.String(), "not signed") {
			t.Fatalf("unsigned reason = %s", rr.Body.String())
		}
	}
	if m, _ := f.apk.Current(); m.VersionCode != 3 {
		t.Fatalf("a rejected upload replaced the agent: %+v", m)
	}
	if f.apps.created.Package != "" {
		t.Fatal("channel none must not publish to the catalog")
	}
}

func TestAgentAPKIsForInstanceAdmins(t *testing.T) {
	f := agentAPKServer(t, false, true)
	raw, _ := apkinfotest.Signed("id.cendoryx.agent", 3, "0.3")
	if rr := uploadAgent(f, raw, "none"); rr.Code != http.StatusForbidden {
		t.Fatalf("tenant owner upload = %d", rr.Code)
	}
	if rr := settingsDo(f.h, f.cookie, http.MethodGet, "/v1/instance/agent-apk", "", ""); rr.Code != http.StatusForbidden {
		t.Fatalf("tenant owner read = %d", rr.Code)
	}
	get := httptest.NewRecorder()
	f.h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, AgentAPKPath, nil))
	if get.Code != http.StatusNotFound {
		t.Fatalf("download without an upload = %d", get.Code)
	}
}

// A new token carries the managed APK's URL and checksum and, when asked, Wi-Fi. The
// password is echoed once for the QR and reaches the store only sealed.
func TestTokenCarriesTheAgentAPKAndWifi(t *testing.T) {
	f := agentAPKServer(t, true, true)
	raw, cert := apkinfotest.Signed("id.cendoryx.agent", 5, "0.5")
	if rr := uploadAgent(f, raw, "none"); rr.Code != http.StatusCreated {
		t.Fatalf("upload = %d", rr.Code)
	}
	body := `{"group_id":"` + testGroupID + `","wifi_ssid":"Gudang 2","wifi_password":"rahasia-123","wifi_hidden":true}`
	rr := settingsDo(f.h, f.cookie, http.MethodPost, "/v1/enrollment-tokens", body, "http://localhost:5173")
	if rr.Code != http.StatusCreated {
		t.Fatalf("issue = %d %s", rr.Code, rr.Body.String())
	}
	var out issueEnrollmentResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	sum := sha256.Sum256(cert)
	if out.AgentAPKURL != "https://mdm.example.com/agent/cendoryx-agent.apk" || out.AgentAPKSignatureChecksum != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Fatalf("apk in token = %s %s", out.AgentAPKURL, out.AgentAPKSignatureChecksum)
	}
	if out.WifiPassword != "rahasia-123" {
		t.Fatalf("password not echoed for the QR: %q", out.WifiPassword)
	}
	got := f.enroll.gotReq
	if got.WifiSSID != "Gudang 2" || got.WifiSecurity != "WPA" || !got.WifiHidden {
		t.Fatalf("stored wifi = %+v", got)
	}
	if len(got.WifiPasswordSealed) == 0 || bytes.Contains(got.WifiPasswordSealed, []byte("rahasia")) {
		t.Fatalf("password reached the store unsealed: %q", got.WifiPasswordSealed)
	}
	for name, b := range map[string]string{
		"short wpa":         `{"group_id":"` + testGroupID + `","wifi_ssid":"x","wifi_password":"short"}`,
		"open with pass":    `{"group_id":"` + testGroupID + `","wifi_ssid":"x","wifi_security":"NONE","wifi_password":"rahasia-123"}`,
		"pass without ssid": `{"group_id":"` + testGroupID + `","wifi_password":"rahasia-123"}`,
		"bad security":      `{"group_id":"` + testGroupID + `","wifi_ssid":"x","wifi_security":"WPA3"}`,
		"long ssid":         `{"group_id":"` + testGroupID + `","wifi_ssid":"` + strings.Repeat("s", 33) + `"}`,
	} {
		if rr := settingsDo(f.h, f.cookie, http.MethodPost, "/v1/enrollment-tokens", b, "http://localhost:5173"); rr.Code != http.StatusBadRequest {
			t.Errorf("%s = %d", name, rr.Code)
		}
	}
	// An open network needs no master key.
	open := `{"group_id":"` + testGroupID + `","wifi_ssid":"Tamu"}`
	if rr := settingsDo(f.h, f.cookie, http.MethodPost, "/v1/enrollment-tokens", open, "http://localhost:5173"); rr.Code != http.StatusCreated || f.enroll.gotReq.WifiSecurity != "NONE" {
		t.Fatalf("open network = %d %+v", rr.Code, f.enroll.gotReq)
	}
}

func TestWifiPasswordNeedsAMasterKey(t *testing.T) {
	f := agentAPKServer(t, true, false)
	body := `{"group_id":"` + testGroupID + `","wifi_ssid":"Gudang","wifi_password":"rahasia-123"}`
	if rr := settingsDo(f.h, f.cookie, http.MethodPost, "/v1/enrollment-tokens", body, "http://localhost:5173"); rr.Code != http.StatusConflict {
		t.Fatalf("no master key = %d", rr.Code)
	}
	if f.enroll.calls != 0 {
		t.Fatal("a token was issued without its Wi-Fi password")
	}
}

type stubProxyNet struct {
	dashboard string
	proxies   []netip.Prefix
}

func (s stubProxyNet) AgentPublicURL() string         { return "" }
func (s stubProxyNet) AgentSPKIPins() []string        { return nil }
func (s stubProxyNet) TrustedProxies() []netip.Prefix { return s.proxies }
func (s stubProxyNet) DashboardHTTPS() bool           { return strings.HasPrefix(s.dashboard, "https://") }
func (s stubProxyNet) DashboardURL() string           { return s.dashboard }

func TestAgentAPKURLTrustedProxies(t *testing.T) {
	makeReq := func(remote, host, xfp, xfh string, useTLS bool) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/v1/instance/agent-apk", nil)
		r.RemoteAddr = remote
		r.Host = host
		if xfp != "" {
			r.Header.Set("X-Forwarded-Proto", xfp)
		}
		if xfh != "" {
			r.Header.Set("X-Forwarded-Host", xfh)
		}
		if useTLS {
			r.TLS = &tls.ConnectionState{}
		}
		return r
	}

	// 1. DashboardURL always wins over headers.
	if got := agentAPKURL(
		makeReq("203.0.113.9:4000", "evil.example", "http", "evil2.example", false),
		Options{Network: stubProxyNet{dashboard: "https://dash.example.com/"}},
	); got != "https://dash.example.com/agent/cendoryx-agent.apk" {
		t.Fatalf("dashboard configured = %q", got)
	}

	// 2. Untrusted remote peer without DashboardURL must not trust X-Forwarded-Proto or Host.
	if got := agentAPKURL(
		makeReq("203.0.113.9:4000", "evil.example", "https", "evil2.example", false),
		Options{},
	); got != "" {
		t.Fatalf("untrusted peer without proxy list = %q, want empty", got)
	}

	proxyOpts := Options{Network: stubProxyNet{proxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}}

	// 3. Untrusted peer even when trustedProxies is configured must be ignored.
	if got := agentAPKURL(
		makeReq("203.0.113.9:4000", "evil.example", "https", "evil2.example", false),
		proxyOpts,
	); got != "" {
		t.Fatalf("untrusted peer with proxy list = %q, want empty", got)
	}

	// 4. Trusted proxy with X-Forwarded-Proto: https and Host uses https://Host.
	if got := agentAPKURL(
		makeReq("10.0.0.2:5000", "MDM.Example.com", "https", "", false),
		proxyOpts,
	); got != "https://mdm.example.com/agent/cendoryx-agent.apk" {
		t.Fatalf("trusted proxy host = %q", got)
	}

	// 5. Trusted proxy with X-Forwarded-Host takes first host safely.
	if got := agentAPKURL(
		makeReq("10.0.0.2:5000", "internal:8080", "https", "cdn.example.com, internal", false),
		proxyOpts,
	); got != "https://cdn.example.com/agent/cendoryx-agent.apk" {
		t.Fatalf("trusted proxy xfh = %q", got)
	}

	// 6. Trusted proxy over plain HTTP keeps http://.
	if got := agentAPKURL(
		makeReq("10.0.0.2:5000", "mdm.example.com", "http", "", false),
		proxyOpts,
	); got != "http://mdm.example.com/agent/cendoryx-agent.apk" {
		t.Fatalf("trusted proxy http = %q", got)
	}

	// 7. Loopback dev peer ignores spoofed X-Forwarded-Proto but works for localhost dev.
	if got := agentAPKURL(
		makeReq("127.0.0.1:4321", "localhost:18778", "https", "evil.example", false),
		Options{},
	); got != "http://localhost:18778/agent/cendoryx-agent.apk" {
		t.Fatalf("loopback dev = %q", got)
	}

	// 8. Direct TLS without DashboardURL uses https://Host.
	if got := agentAPKURL(
		makeReq("203.0.113.9:4000", "direct.example.com:8443", "", "", true),
		Options{},
	); got != "https://direct.example.com:8443/agent/cendoryx-agent.apk" {
		t.Fatalf("direct tls = %q", got)
	}
}
