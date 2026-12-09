package licenseserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

func newA7ReleaseHarness(t *testing.T) (*testHarness, string, ed25519.PrivateKey, license.KeyRing) {
	t.Helper()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	box := testBox(t)
	st := NewMemStore()
	dataDir := t.TempDir()
	authMgr, err := LoadOrInitAuthority(context.Background(), st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	relPriv, relPubEntry, err := release.GenerateSigningKeyPair("r1")
	if err != nil {
		t.Fatal(err)
	}
	relKR, err := license.ParseKeyRing(relPubEntry)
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
		Store:           st,
		Authority:       authMgr,
		Box:             box,
		DataDir:         dataDir,
		ReleaseKeys:     relKR,
		SessionTTL:      8 * time.Hour,
		LoginPolicy:     auth.DefaultLoginPolicy,
		LoginLimiter:    ratelimit.New(50, 120),
		DownloadLimiter: ratelimit.New(50, 120),
		Now: func() time.Time {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.now
		},
	})
	return h, dataDir, relPriv, relKR
}

func buildA7UploadBody(t *testing.T, rawManifest []byte, parts map[string][]byte) (string, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("manifest", string(rawManifest)); err != nil {
		t.Fatal(err)
	}
	for fname, data := range parts {
		fw, err := mw.CreateFormFile("artifact", fname)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return mw.FormDataContentType(), &buf
}

func TestBundleSelectsArtifactsFromSignedManifestNotDB(t *testing.T) {
	h, dataDir, relPriv, _ := newA7ReleaseHarness(t)
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	ownerOp, err := h.store.GetOperatorByEmail(context.Background(), h.ownerEmail)
	if err != nil {
		t.Fatal(err)
	}
	rec, _, _ := seedA6ReleaseFixture(t, h.store, dataDir, ownerOp, relPriv, release.ProductCendoryx, "0.2.0", h.now)

	// Tamper the DB-side artifact column only; the signed manifest stays intact.
	ms := h.store
	ms.mu.Lock()
	tampered := ms.releases[rec.ID]
	tampered.Artifacts = []release.ArtifactSpec{{
		OS: "linux", Arch: "amd64", Variant: "online", Kind: "tar.gz",
		Filename: "tampered.tar.gz", SizeBytes: 11, SHA256: "deadbeef",
	}}
	ms.releases[rec.ID] = tampered
	ms.mu.Unlock()

	res := h.do(http.MethodGet, "/v1/releases/"+rec.ID+"/bundle?target=linux-amd64", nil, ownerCookie)
	if res.Code != http.StatusOK {
		t.Fatalf("GET /bundle = %d %s, want 200 using signed manifest", res.Code, res.Body.String())
	}
	if bytes.Contains(res.Body.Bytes(), []byte("tampered.tar.gz")) {
		t.Fatal("bundle used DB artifact column instead of the signed manifest")
	}
}

func TestYankCheckedBeforeCacheAndInvalidatesCache(t *testing.T) {
	h, dataDir, relPriv, _ := newA7ReleaseHarness(t)
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	opCookie := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	ownerOp, err := h.store.GetOperatorByEmail(context.Background(), h.ownerEmail)
	if err != nil {
		t.Fatal(err)
	}

	rec, _, _ := seedA6ReleaseFixture(t, h.store, dataDir, ownerOp, relPriv, release.ProductCendoryx, "0.2.0", h.now)
	inst := seedA6Installation(t, h.store, h.authority, ownerOp, "11111111-1111-4111-8111-111111111111", h.now)

	// Warm the bundle cache on disk via installation download before yank.
	dlBody1, err := SignInstallationReleasesRequest(InstallationReleasesPayload{
		InstanceID:     inst.ID,
		KeyFingerprint: inst.Fingerprint,
		Product:        release.ProductCendoryx,
		CurrentVersion: "0.1.0",
		Timestamp:      h.now.Format(time.RFC3339),
	}, inst.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	dl1 := h.do(http.MethodPost, "/v1/installations/releases/"+rec.ID+"/download", dlBody1, nil)
	if dl1.Code != http.StatusOK {
		t.Fatalf("pre-yank download = %d %s", dl1.Code, dl1.Body.String())
	}

	storageRoot := defaultReleasesDir(dataDir)
	cacheDir, ok := releaseBundleCacheDir(storageRoot, release.ProductCendoryx, "0.2.0")
	if !ok {
		t.Fatal("releaseBundleCacheDir failed")
	}
	entriesBefore, err := os.ReadDir(cacheDir)
	if err != nil || len(entriesBefore) == 0 {
		t.Fatalf("expected populated bundle cache at %s, err=%v entries=%d", cacheDir, err, len(entriesBefore))
	}

	// Yank release via API -> must invalidate .bundle-cache/<product>/<version>.
	yankRec := h.do(http.MethodPost, "/v1/releases/"+rec.ID+"/yank", map[string]string{"reason": "security regression"}, opCookie)
	if yankRec.Code != http.StatusOK {
		t.Fatalf("yank = %d %s", yankRec.Code, yankRec.Body.String())
	}
	if _, err := os.Stat(cacheDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected bundle cache %s to be invalidated after yank, stat err=%v", cacheDir, err)
	}

	// Re-plant a stale cache file AND install a failing buildFn to prove POST /installations/releases/{id}/download
	// checks YankedAt BEFORE touching .bundle-cache, singleflight, or build semaphore.
	if err := os.MkdirAll(cacheDir, 0o750); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rec.Manifest)
	staleCache := filepath.Join(cacheDir, "installation-"+hex.EncodeToString(sum[:])+".tar.gz")
	if err := os.WriteFile(staleCache, []byte("stale-cached-bundle"), 0o640); err != nil {
		t.Fatal(err)
	}
	origBuildFn := defaultBundleBuilder.buildFn
	defaultBundleBuilder.buildFn = func(_ context.Context, _ string, _ release.Manifest, _ []byte, _ io.Writer) error {
		t.Fatal("bundle builder called for yanked release")
		return nil
	}
	defer func() { defaultBundleBuilder.buildFn = origBuildFn }()

	dlBody2, err := SignInstallationReleasesRequest(InstallationReleasesPayload{
		InstanceID:     inst.ID,
		KeyFingerprint: inst.Fingerprint,
		Product:        release.ProductCendoryx,
		CurrentVersion: "0.1.0",
		Timestamp:      h.now.Format(time.RFC3339),
	}, inst.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	dl2 := h.do(http.MethodPost, "/v1/installations/releases/"+rec.ID+"/download", dlBody2, nil)
	if dl2.Code != http.StatusForbidden || !strings.Contains(dl2.Body.String(), "release_yanked") {
		t.Fatalf("yanked installation download = %d %s, want 403 release_yanked", dl2.Code, dl2.Body.String())
	}
	_ = ownerCookie
}

func TestAllowYankedRequiresOwnerAndAudits(t *testing.T) {
	h, dataDir, relPriv, _ := newA7ReleaseHarness(t)
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	opCookie := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	viewerCookie := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)
	ownerOp, err := h.store.GetOperatorByEmail(context.Background(), h.ownerEmail)
	if err != nil {
		t.Fatal(err)
	}

	rec, _, fname := seedA6ReleaseFixture(t, h.store, dataDir, ownerOp, relPriv, release.ProductCendoryx, "0.2.0", h.now)
	yankRec := h.do(http.MethodPost, "/v1/releases/"+rec.ID+"/yank", map[string]string{"reason": "recalled"}, opCookie)
	if yankRec.Code != http.StatusOK {
		t.Fatalf("yank = %d %s", yankRec.Code, yankRec.Body.String())
	}

	// Without allow_yanked=1: owner, operator, viewer all get 403 release_yanked on /bundle and /artifacts.
	for _, tc := range []struct {
		name   string
		cookie *http.Cookie
	}{
		{"owner", ownerCookie},
		{"operator", opCookie},
		{"viewer", viewerCookie},
	} {
		bRes := h.do(http.MethodGet, "/v1/releases/"+rec.ID+"/bundle?target=linux-amd64", nil, tc.cookie)
		if bRes.Code != http.StatusForbidden || !strings.Contains(bRes.Body.String(), "release_yanked") {
			t.Fatalf("%s GET /bundle without allow_yanked = %d %s, want 403 release_yanked", tc.name, bRes.Code, bRes.Body.String())
		}
		aRes := h.do(http.MethodGet, "/v1/releases/"+rec.ID+"/artifacts/"+fname, nil, tc.cookie)
		if aRes.Code != http.StatusForbidden || !strings.Contains(aRes.Body.String(), "release_yanked") {
			t.Fatalf("%s GET /artifacts without allow_yanked = %d %s, want 403 release_yanked", tc.name, aRes.Code, aRes.Body.String())
		}
	}

	// With allow_yanked=1: viewer and operator MUST be rejected (403 forbidden).
	for _, tc := range []struct {
		name   string
		cookie *http.Cookie
	}{
		{"viewer", viewerCookie},
		{"operator", opCookie},
	} {
		bRes := h.do(http.MethodGet, "/v1/releases/"+rec.ID+"/bundle?target=linux-amd64&allow_yanked=1", nil, tc.cookie)
		if bRes.Code != http.StatusForbidden {
			t.Fatalf("%s GET /bundle?allow_yanked=1 = %d %s, want 403", tc.name, bRes.Code, bRes.Body.String())
		}
		aRes := h.do(http.MethodGet, "/v1/releases/"+rec.ID+"/artifacts/"+fname+"?allow_yanked=1", nil, tc.cookie)
		if aRes.Code != http.StatusForbidden {
			t.Fatalf("%s GET /artifacts?allow_yanked=1 = %d %s, want 403", tc.name, aRes.Code, aRes.Body.String())
		}
	}

	// With allow_yanked=1: owner succeeds on both /bundle and /artifacts and records release.yanked_download audits.
	ownerBundle := h.do(http.MethodGet, "/v1/releases/"+rec.ID+"/bundle?target=linux-amd64&allow_yanked=1", nil, ownerCookie)
	if ownerBundle.Code != http.StatusOK {
		t.Fatalf("owner GET /bundle?allow_yanked=1 = %d %s", ownerBundle.Code, ownerBundle.Body.String())
	}
	ownerArtifact := h.do(http.MethodGet, "/v1/releases/"+rec.ID+"/artifacts/"+fname+"?allow_yanked=1", nil, ownerCookie)
	if ownerArtifact.Code != http.StatusOK {
		t.Fatalf("owner GET /artifacts?allow_yanked=1 = %d %s", ownerArtifact.Code, ownerArtifact.Body.String())
	}

	audits, err := h.store.ListAudit(context.Background(), 20)
	if err != nil {
		t.Fatal(err)
	}
	var sawBundleAudit, sawArtifactAudit bool
	for _, a := range audits {
		if a.Action != "release.yanked_download" || a.TargetID != rec.ID {
			continue
		}
		var d map[string]any
		_ = json.Unmarshal(a.Details, &d)
		if d["actor"] != h.ownerEmail || d["release_id"] != rec.ID {
			t.Fatalf("unexpected yanked_download audit details: %s", string(a.Details))
		}
		if d["target"] == "linux-amd64" {
			sawBundleAudit = true
		}
		if d["filename"] == fname {
			sawArtifactAudit = true
		}
	}
	if !sawBundleAudit || !sawArtifactAudit {
		t.Fatalf("missing release.yanked_download audit entries: bundle=%v artifact=%v", sawBundleAudit, sawArtifactAudit)
	}
}

func TestJanitorPreservesBundleCacheAndRecoversOrphanReleaseDir(t *testing.T) {
	h, dataDir, relPriv, _ := newA7ReleaseHarness(t)
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	storageRoot := defaultReleasesDir(dataDir)
	if err := os.MkdirAll(storageRoot, 0o750); err != nil {
		t.Fatal(err)
	}

	// 1. Janitor removes .staging-* > 1h, keeps fresh .staging-*, and NEVER touches .bundle-cache or its .tmp-* files.
	staleStaging := filepath.Join(storageRoot, ".staging-stale")
	freshStaging := filepath.Join(storageRoot, ".staging-fresh")
	cacheDir := filepath.Join(storageRoot, ".bundle-cache", release.ProductCendoryx, "0.2.0")
	cacheTmp := filepath.Join(cacheDir, ".tmp-inflight.tar.gz")
	cacheDone := filepath.Join(cacheDir, "linux-amd64-abc.tar.gz")
	for _, d := range []string{staleStaging, freshStaging, cacheDir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(staleStaging, "partial.bin"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cacheTmp, []byte("tmp"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cacheDone, []byte("done"), 0o640); err != nil {
		t.Fatal(err)
	}
	oldTime := h.now.Add(-2 * time.Hour)
	freshTime := h.now.Add(-15 * time.Minute)
	if err := os.Chtimes(staleStaging, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(freshStaging, freshTime, freshTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(cacheDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(cacheTmp, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	if err := cleanupOrphanReleaseDirs(storageRoot, time.Hour, h.now); err != nil {
		t.Fatalf("cleanupOrphanReleaseDirs: %v", err)
	}
	if _, err := os.Stat(staleStaging); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale staging dir removed, stat err=%v", err)
	}
	if _, err := os.Stat(freshStaging); err != nil {
		t.Fatalf("expected fresh staging dir preserved, err=%v", err)
	}
	if _, err := os.Stat(cacheTmp); err != nil {
		t.Fatalf("expected .bundle-cache/.tmp-* preserved, err=%v", err)
	}
	if _, err := os.Stat(cacheDone); err != nil {
		t.Fatalf("expected .bundle-cache bundle preserved, err=%v", err)
	}

	// 2. Orphan finalDir on disk (without DB row) + stale bundle cache for (cendoryx, 0.3.0) must be recovered under lock.
	orphanFinal := filepath.Join(storageRoot, release.ProductCendoryx, "0.3.0")
	orphanCache, _ := releaseBundleCacheDir(storageRoot, release.ProductCendoryx, "0.3.0")
	if err := os.MkdirAll(orphanFinal, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanFinal, "stale-leftover.bin"), []byte("orphan"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(orphanCache, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanCache, "stale.tar.gz"), []byte("stale"), 0o640); err != nil {
		t.Fatal(err)
	}

	payload := []byte("clean-release-0.3.0-payload")
	fname := "cendoryx-0.3.0-linux-amd64.tar.gz"
	sum := sha256.Sum256(payload)
	m, err := release.SignManifest(release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       release.ProductCendoryx,
		Version:       "0.3.0",
		Channel:       release.ChannelStable,
		ReleasedAt:    h.now.Format(time.RFC3339),
		Artifacts: []release.ArtifactSpec{{
			OS: "linux", Arch: "amd64", Variant: "online", Kind: "tar.gz",
			Filename: fname, SizeBytes: int64(len(payload)), SHA256: hex.EncodeToString(sum[:]),
		}},
	}, "r1", relPriv)
	if err != nil {
		t.Fatal(err)
	}
	rawM, _ := json.Marshal(m)

	ct, body := buildA7UploadBody(t, rawM, map[string][]byte{fname: payload})
	req := httptest.NewRequest(http.MethodPost, "/v1/releases", body)
	req.Header.Set("Content-Type", ct)
	req.AddCookie(ownerCookie)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload over orphan finalDir = %d %s, want 201", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(orphanFinal, "stale-leftover.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale-leftover.bin removed on orphan recovery")
	}
	if _, err := os.Stat(orphanCache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale cache %s removed on orphan recovery, err=%v", orphanCache, err)
	}

	// Uploading the same version again now that DB row exists must return 409 duplicate.
	ct2, body2 := buildA7UploadBody(t, rawM, map[string][]byte{fname: payload})
	req2 := httptest.NewRequest(http.MethodPost, "/v1/releases", body2)
	req2.Header.Set("Content-Type", ct2)
	req2.AddCookie(ownerCookie)
	rec2 := httptest.NewRecorder()
	h.handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusConflict {
		t.Fatalf("duplicate upload = %d %s, want 409", rec2.Code, rec2.Body.String())
	}
}

func TestClientIPTrustedProxiesCIDRRightToLeft(t *testing.T) {
	h := newTestHarness(t)
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)

	// Invalid trusted_proxies entry must be rejected.
	badSet := h.do(http.MethodPut, "/v1/settings", map[string]any{
		"trusted_proxies": "not-an-ip",
	}, ownerCookie)
	if badSet.Code != http.StatusBadRequest {
		t.Fatalf("invalid trusted_proxies = %d %s, want 400", badSet.Code, badSet.Body.String())
	}

	// Update trusted_proxies live via PUT /v1/settings.
	okSet := h.do(http.MethodPut, "/v1/settings", map[string]any{
		"trusted_proxies": "10.0.0.0/8, 192.168.10.5",
	}, ownerCookie)
	if okSet.Code != http.StatusOK {
		t.Fatalf("put trusted_proxies = %d %s", okSet.Code, okSet.Body.String())
	}

	// Verify live handler reloads trusted proxies at startup too by building a new handler on the same store.
	freshHandler := NewHandler(Options{
		Store:        h.store,
		Authority:    h.authority,
		Box:          h.box,
		SessionTTL:   8 * time.Hour,
		LoginPolicy:  auth.DefaultLoginPolicy,
		LoginLimiter: ratelimit.New(50, 120),
		Now:          func() time.Time { return h.now },
	})

	// Test clientIP & isSecureCookie directly with CIDR prefixes.
	nets, err := ParseTrustedProxies("10.0.0.0/8, 192.168.10.5")
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{TrustedProxies: nets}

	// Untrusted peer cannot spoof X-Forwarded-For or X-Forwarded-Proto.
	untrustedReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	untrustedReq.RemoteAddr = "203.0.113.9:1234"
	untrustedReq.Header.Set("X-Forwarded-For", "198.51.100.1")
	untrustedReq.Header.Set("X-Forwarded-Proto", "https")
	if got := clientIP(untrustedReq, opts); got != "203.0.113.9" {
		t.Fatalf("untrusted clientIP = %q, want 203.0.113.9", got)
	}
	if isSecureCookie(untrustedReq, opts) {
		t.Fatal("untrusted peer X-Forwarded-Proto=https must not yield Secure cookie")
	}

	// Trusted peer walks X-Forwarded-For right-to-left until first non-trusted IP.
	trustedReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	trustedReq.RemoteAddr = "10.1.2.3:4567"
	trustedReq.Header.Add("X-Forwarded-For", "1.1.1.1, 198.51.100.2")
	trustedReq.Header.Add("X-Forwarded-For", "192.168.10.5, 10.2.3.4")
	trustedReq.Header.Set("X-Forwarded-Proto", "https")
	if got := clientIP(trustedReq, opts); got != "198.51.100.2" {
		t.Fatalf("trusted right-to-left clientIP = %q, want 198.51.100.2", got)
	}
	if !isSecureCookie(trustedReq, opts) {
		t.Fatal("trusted peer X-Forwarded-Proto=https should yield Secure cookie")
	}

	// Malformed entry in chain falls back to immediate peer, never junk.
	brokenReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	brokenReq.RemoteAddr = "10.1.2.3:4567"
	brokenReq.Header.Set("X-Forwarded-For", "198.51.100.2, bad-ip")
	if got := clientIP(brokenReq, opts); got != "10.1.2.3" {
		t.Fatalf("broken XFF clientIP = %q, want peer 10.1.2.3", got)
	}

	// Verify startup-loaded handler honors live trusted proxies during login cookie Secure flag.
	viewerCode1, _ := auth.TOTPCode(h.viewerTOTP, uint64(h.now.Unix()/30))
	loginPayload1, _ := json.Marshal(map[string]string{
		"email": h.viewerEmail, "password": h.viewerPass, "totp_code": viewerCode1,
	})
	loginUntrusted := httptest.NewRequest(http.MethodPost, "/v1/auth/login", bytes.NewReader(loginPayload1))
	loginUntrusted.Header.Set("Content-Type", "application/json")
	loginUntrusted.RemoteAddr = "203.0.113.9:9999"
	loginUntrusted.Header.Set("X-Forwarded-Proto", "https")
	recU := httptest.NewRecorder()
	freshHandler.ServeHTTP(recU, loginUntrusted)
	if recU.Code != http.StatusOK {
		t.Fatalf("login untrusted = %d %s", recU.Code, recU.Body.String())
	}
	if c := recU.Result().Cookies()[0]; c.Secure {
		t.Fatal("expected non-Secure cookie for untrusted peer spoofing X-Forwarded-Proto")
	}

	h.advance(30 * time.Second)
	viewerCode2, _ := auth.TOTPCode(h.viewerTOTP, uint64(h.now.Unix()/30))
	loginPayload2, _ := json.Marshal(map[string]string{
		"email": h.viewerEmail, "password": h.viewerPass, "totp_code": viewerCode2,
	})
	loginTrusted := httptest.NewRequest(http.MethodPost, "/v1/auth/login", bytes.NewReader(loginPayload2))
	loginTrusted.Header.Set("Content-Type", "application/json")
	loginTrusted.RemoteAddr = "10.1.2.3:9999"
	loginTrusted.Header.Set("X-Forwarded-Proto", "https")
	loginTrusted.Header.Set("X-Forwarded-For", "198.51.100.77")
	recT := httptest.NewRecorder()
	freshHandler.ServeHTTP(recT, loginTrusted)
	if recT.Code != http.StatusOK {
		t.Fatalf("login trusted = %d %s", recT.Code, recT.Body.String())
	}
	if c := recT.Result().Cookies()[0]; !c.Secure {
		t.Fatal("expected Secure cookie for trusted proxy sending X-Forwarded-Proto=https")
	}

	_ = netip.Prefix{}
}

func TestUploadRejectsUnexpectedArtifactAndDownloadVerifiesSignedManifest(t *testing.T) {
	h, dataDir, relPriv, _ := newA7ReleaseHarness(t)
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	viewerCookie := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)

	payload := []byte("real-artifact-bytes")
	fname := "cendoryx-0.4.0-linux-amd64.tar.gz"
	sum := sha256.Sum256(payload)
	m, err := release.SignManifest(release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       release.ProductCendoryx,
		Version:       "0.4.0",
		Channel:       release.ChannelStable,
		ReleasedAt:    h.now.Format(time.RFC3339),
		Artifacts: []release.ArtifactSpec{{
			OS: "linux", Arch: "amd64", Variant: "online", Kind: "tar.gz",
			Filename: fname, SizeBytes: int64(len(payload)), SHA256: hex.EncodeToString(sum[:]),
		}},
	}, "r1", relPriv)
	if err != nil {
		t.Fatal(err)
	}
	rawM, _ := json.Marshal(m)

	// 1. Uploading an extra unlisted artifact part must return 400 unexpected_artifact.
	ct, body := buildA7UploadBody(t, rawM, map[string][]byte{
		fname:       payload,
		"extra.bin": []byte("unlisted-extra-part"),
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/releases", body)
	req.Header.Set("Content-Type", ct)
	req.AddCookie(ownerCookie)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unexpected_artifact") {
		t.Fatalf("upload with extra artifact = %d %s, want 400 unexpected_artifact", rec.Code, rec.Body.String())
	}

	// 2. Clean upload succeeds.
	ct2, body2 := buildA7UploadBody(t, rawM, map[string][]byte{fname: payload})
	req2 := httptest.NewRequest(http.MethodPost, "/v1/releases", body2)
	req2.Header.Set("Content-Type", ct2)
	req2.AddCookie(ownerCookie)
	rec2 := httptest.NewRecorder()
	h.handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("clean upload = %d %s", rec2.Code, rec2.Body.String())
	}
	var upResp struct {
		Release ReleaseRecord `json:"release"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &upResp); err != nil {
		t.Fatal(err)
	}

	// 3. Tamper rel.Artifacts column in store (adding rogue.bin and altering SHA-256 of real file);
	// GET /artifacts/{filename} must trust ONLY the signed rel.Manifest m.Artifacts.
	rogueBytes := []byte("rogue-file-on-disk")
	rogueSum := sha256.Sum256(rogueBytes)
	if err := os.WriteFile(filepath.Join(defaultReleasesDir(dataDir), release.ProductCendoryx, "0.4.0", "rogue.bin"), rogueBytes, 0o640); err != nil {
		t.Fatal(err)
	}
	h.store.mu.Lock()
	r := h.store.releases[upResp.Release.ID]
	r.Artifacts = []release.ArtifactSpec{
		{OS: "linux", Arch: "amd64", Kind: "tar.gz", Filename: "rogue.bin", SizeBytes: int64(len(rogueBytes)), SHA256: hex.EncodeToString(rogueSum[:])},
	}
	h.store.releases[upResp.Release.ID] = r
	h.store.mu.Unlock()

	rogueRes := h.do(http.MethodGet, "/v1/releases/"+upResp.Release.ID+"/artifacts/rogue.bin", nil, viewerCookie)
	if rogueRes.Code != http.StatusNotFound {
		t.Fatalf("rogue artifact present only in rel.Artifacts = %d %s, want 404", rogueRes.Code, rogueRes.Body.String())
	}
	realRes := h.do(http.MethodGet, "/v1/releases/"+upResp.Release.ID+"/artifacts/"+fname, nil, viewerCookie)
	if realRes.Code != http.StatusOK {
		t.Fatalf("real artifact verified from signed manifest = %d %s, want 200", realRes.Code, realRes.Body.String())
	}
}

func TestInputLengthBounds(t *testing.T) {
	h, dataDir, relPriv, _ := newA7ReleaseHarness(t)
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	opCookie := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	ownerOp, _ := h.store.GetOperatorByEmail(context.Background(), h.ownerEmail)

	// Customer name > 200 and notes > 2000 on POST and PATCH.
	if rec := h.do(http.MethodPost, "/v1/customers", CustomerInput{
		Name: strings.Repeat("a", 201),
	}, opCookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST customer long name = %d, want 400", rec.Code)
	}
	if rec := h.do(http.MethodPost, "/v1/customers", CustomerInput{
		Name:  "Valid Corp",
		Notes: strings.Repeat("n", 2001),
	}, opCookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST customer long notes = %d, want 400", rec.Code)
	}
	okCust := h.do(http.MethodPost, "/v1/customers", CustomerInput{
		Name:  strings.Repeat("a", 200),
		Notes: strings.Repeat("n", 2000),
	}, opCookie)
	if okCust.Code != http.StatusCreated {
		t.Fatalf("POST customer at exact bounds = %d %s, want 201", okCust.Code, okCust.Body.String())
	}
	var cust Customer
	_ = json.Unmarshal(okCust.Body.Bytes(), &cust)

	if rec := h.do(http.MethodPatch, "/v1/customers/"+cust.ID, CustomerInput{
		Name: strings.Repeat("a", 201),
	}, opCookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH customer long name = %d, want 400", rec.Code)
	}
	if rec := h.do(http.MethodPatch, "/v1/customers/"+cust.ID, CustomerInput{
		Notes: strings.Repeat("n", 2001),
	}, opCookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH customer long notes = %d, want 400", rec.Code)
	}

	// Activation code label > 120.
	if rec := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": cust.ID,
		"label":       strings.Repeat("l", 121),
		"seats":       10,
		"edition":     "enterprise",
		"term":        "annual",
	}, opCookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST activation-code long label = %d, want 400", rec.Code)
	}

	// Operator display_name > 200 on POST and PATCH.
	if rec := h.do(http.MethodPost, "/v1/operators", map[string]any{
		"email":        "longname@vendor.example",
		"display_name": strings.Repeat("d", 201),
		"role":         RoleViewer,
		"password":     "valid-password-1234",
		"enable_2fa":   false,
	}, ownerCookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST operator long display_name = %d, want 400", rec.Code)
	}
	opRec, _ := h.store.GetOperatorByEmail(context.Background(), h.opEmail)
	longDN := strings.Repeat("d", 201)
	if rec := h.do(http.MethodPatch, "/v1/operators/"+opRec.ID, map[string]any{
		"display_name": longDN,
	}, ownerCookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH operator long display_name = %d, want 400", rec.Code)
	}

	// Yank reason > 500.
	rel, _, _ := seedA6ReleaseFixture(t, h.store, dataDir, ownerOp, relPriv, release.ProductCendoryx, "0.2.0", h.now)
	if rec := h.do(http.MethodPost, "/v1/releases/"+rel.ID+"/yank", map[string]string{
		"reason": strings.Repeat("y", 501),
	}, opCookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST yank long reason = %d, want 400", rec.Code)
	}

	// Rekey reason > 500.
	inst := seedA6Installation(t, h.store, h.authority, ownerOp, "22222222-2222-4222-8222-222222222222", h.now)
	h.advance(30 * time.Second)
	code, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst.ID+"/rekey", map[string]any{
		"password":        h.ownerPass,
		"totp_code":       code,
		"reason":          strings.Repeat("r", 501),
		"public_key":      inst.Public().PublicKey,
		"key_fingerprint": inst.Fingerprint,
	}, ownerCookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST rekey long reason = %d, want 400", rec.Code)
	}
}

func TestRuntimeCleanupExcludesAuditLogMemStore(t *testing.T) {
	st := NewMemStore()
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	op, err := st.CreateOperator(ctx, OperatorCreate{
		Email: "ret@vendor.example", DisplayName: "Ret", Role: RoleViewer,
		PasswordHash: "hash",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	// Expired > 24h session vs recent expired (1h) session vs active session.
	if err := st.CreateSession(ctx, op.ID, []byte("old-sess"), now.Add(-25*time.Hour), now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, op.ID, []byte("recent-exp"), now.Add(-1*time.Hour), now.Add(-10*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, op.ID, []byte("active-sess"), now.Add(2*time.Hour), now); err != nil {
		t.Fatal(err)
	}

	// Stale unlocked throttle (>7d) vs locked >7d vs recent failure (2d) vs active lock.
	_, _ = st.RecordLoginFailure(ctx, []byte("stale-unlocked"), now.Add(-8*24*time.Hour), time.Hour)
	_, _ = st.RecordLoginFailure(ctx, []byte("stale-locked"), now.Add(-9*24*time.Hour), time.Hour)
	_ = st.LockLogin(ctx, []byte("stale-locked"), now.Add(-8*24*time.Hour))
	_, _ = st.RecordLoginFailure(ctx, []byte("recent-fail"), now.Add(-2*24*time.Hour), time.Hour)
	_, _ = st.RecordLoginFailure(ctx, []byte("active-lock"), now.Add(-8*24*time.Hour), time.Hour)
	_ = st.LockLogin(ctx, []byte("active-lock"), now.Add(1*time.Hour))

	// Old audit entry (> 500 days old) MUST never be deleted by runtime cleanup.
	if err := st.RecordAudit(ctx, AuditEntry{
		OccurredAt: now.Add(-500 * 24 * time.Hour),
		ActorType:  "operator", ActorID: op.ID, ActorLabel: op.Email,
		Action: "old.event", TargetType: "operator", TargetID: op.ID,
	}); err != nil {
		t.Fatal(err)
	}

	sessDel, throtDel, err := st.CleanupRuntimeRetention(ctx, now)
	if err != nil {
		t.Fatalf("CleanupRuntimeRetention: %v", err)
	}
	if sessDel != 1 || throtDel != 2 {
		t.Fatalf("deleted = (%d sessions, %d throttles), want (1, 2)", sessDel, throtDel)
	}

	audits, err := st.ListAudit(ctx, 10)
	if err != nil || len(audits) != 1 || audits[0].Action != "old.event" {
		t.Fatalf("audit log was modified by runtime cleanup: %+v, err=%v", audits, err)
	}
}

func TestReleaseReadAndEntitlementFailClosedWhenKeyringEmpty(t *testing.T) {
	now := time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC)
	box := testBox(t)
	st := NewMemStore()
	dataDir := t.TempDir()
	authMgr, err := LoadOrInitAuthority(context.Background(), st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	relPriv, relPubEntry, err := release.GenerateSigningKeyPair("r1")
	if err != nil {
		t.Fatal(err)
	}
	relKR, err := license.ParseKeyRing(relPubEntry)
	if err != nil {
		t.Fatal(err)
	}

	updSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok", "version": "0.1.0", "product": release.ProductLicenseServer, "mode": "native", "busy": false,
			})
		case "/v1/apply":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "running",
				"run":    map[string]any{"id": "upd-1", "product": release.ProductLicenseServer, "to_version": "0.2.0", "status": "running", "started_at": now},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer updSrv.Close()

	buildHarness := func(kr license.KeyRing) *testHarness {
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
		if _, err := st.GetOperatorByEmail(context.Background(), h.ownerEmail); err != nil {
			h.ownerTOTP = h.seedOperator("Owner", h.ownerEmail, h.ownerPass, RoleOwner)
			h.opTOTP = h.seedOperator("Operator", h.opEmail, h.opPass, RoleOperator)
			h.viewerTOTP = h.seedOperator("Viewer", h.viewerEmail, h.viewerPass, RoleViewer)
		}
		h.handler = NewHandler(Options{
			Store:           st,
			Authority:       authMgr,
			Box:             box,
			DataDir:         dataDir,
			ReleaseKeys:     kr,
			SessionTTL:      8 * time.Hour,
			LoginPolicy:     auth.DefaultLoginPolicy,
			LoginLimiter:    ratelimit.New(50, 120),
			DownloadLimiter: ratelimit.New(50, 120),
			Now:             func() time.Time { return now },
			UpdaterURL:      updSrv.URL,
			UpdaterToken:    "test-updater-token-123",
		})
		return h
	}

	hEmpty := buildHarness(nil)
	ownerOp, err := st.GetOperatorByEmail(context.Background(), hEmpty.ownerEmail)
	if err != nil {
		t.Fatal(err)
	}
	ownerCookie := hEmpty.signIn(hEmpty.ownerEmail, hEmpty.ownerPass, hEmpty.ownerTOTP)
	viewerCookie := hEmpty.signIn(hEmpty.viewerEmail, hEmpty.viewerPass, hEmpty.viewerTOTP)

	recCdx, _, fnameCdx := seedA6ReleaseFixture(t, st, dataDir, ownerOp, relPriv, release.ProductCendoryx, "0.2.0", now)
	recLS, _, _ := seedA6ReleaseFixture(t, st, dataDir, ownerOp, relPriv, release.ProductLicenseServer, "0.2.0", now)
	inst := seedA6Installation(t, st, authMgr, ownerOp, "33333333-3333-4333-8333-333333333333", now)

	// Reference 503 error payload from POST /v1/releases when keyring is empty.
	uploadCT, uploadBody := buildA7UploadBody(t, recCdx.Manifest, map[string][]byte{fnameCdx: []byte("dummy")})
	uploadReq := httptest.NewRequest(http.MethodPost, "/v1/releases", uploadBody)
	uploadReq.Header.Set("Content-Type", uploadCT)
	uploadReq.AddCookie(ownerCookie)
	uploadRes := httptest.NewRecorder()
	hEmpty.handler.ServeHTTP(uploadRes, uploadReq)
	if uploadRes.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /v1/releases without keyring = %d %s, want 503", uploadRes.Code, uploadRes.Body.String())
	}
	var wantErr struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(uploadRes.Body.Bytes(), &wantErr); err != nil {
		t.Fatal(err)
	}
	if wantErr.Status != "release_key_unconfigured" || wantErr.Reason == "" {
		t.Fatalf("unexpected upload 503 payload: %+v", wantErr)
	}

	assert503MatchesUpload := func(name string, res *httptest.ResponseRecorder) {
		t.Helper()
		if res.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s without keyring = %d %s, want 503", name, res.Code, res.Body.String())
		}
		var got struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s invalid json: %v (%s)", name, err, res.Body.String())
		}
		if got.Status != wantErr.Status || got.Reason != wantErr.Reason {
			t.Fatalf("%s 503 payload = %+v, want %+v", name, got, wantErr)
		}
	}

	// 1. GET /v1/releases/{id}/bundle must fail closed with 503 release_key_unconfigured.
	bundleRes := hEmpty.do(http.MethodGet, "/v1/releases/"+recCdx.ID+"/bundle?target=linux-amd64", nil, viewerCookie)
	assert503MatchesUpload("GET /v1/releases/{id}/bundle", bundleRes)

	// 2. GET /v1/releases/{id}/artifacts/{filename} must fail closed with 503 release_key_unconfigured.
	artRes := hEmpty.do(http.MethodGet, "/v1/releases/"+recCdx.ID+"/artifacts/"+fnameCdx, nil, viewerCookie)
	assert503MatchesUpload("GET /v1/releases/{id}/artifacts/{filename}", artRes)

	// 3. Entitlement & download HTTP paths must fail closed when keyring is empty.
	dlBody, err := SignInstallationReleasesRequest(InstallationReleasesPayload{
		InstanceID:     inst.ID,
		KeyFingerprint: inst.Fingerprint,
		Product:        release.ProductCendoryx,
		CurrentVersion: "0.1.0",
		Timestamp:      now.Format(time.RFC3339),
	}, inst.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	instDLRes := hEmpty.do(http.MethodPost, "/v1/installations/releases/"+recCdx.ID+"/download", dlBody, nil)
	assert503MatchesUpload("POST /v1/installations/releases/{id}/download", instDLRes)

	applyRes := hEmpty.do(http.MethodPost, "/v1/self-updates/apply", map[string]string{"release_id": recLS.ID}, ownerCookie)
	assert503MatchesUpload("POST /v1/self-updates/apply", applyRes)

	// Direct checkReleaseRecordEntitlement and catalog endpoints must also deny eligibility.
	if _, ok, reason := checkReleaseRecordEntitlement(recCdx, "0.1.0", nil, "", nil, now); ok || reason != wantErr.Reason {
		t.Fatalf("checkReleaseRecordEntitlement with nil keyring = (%v, %q), want (false, %q)", ok, reason, wantErr.Reason)
	}
	instListRes := hEmpty.do(http.MethodPost, "/v1/installations/releases", dlBody, nil)
	if instListRes.Code != http.StatusOK {
		t.Fatalf("POST /v1/installations/releases = %d %s", instListRes.Code, instListRes.Body.String())
	}
	var instListResp InstallationReleasesResponse
	if err := json.Unmarshal(instListRes.Body.Bytes(), &instListResp); err != nil {
		t.Fatal(err)
	}
	if len(instListResp.Releases) != 1 || instListResp.Releases[0].Eligible || instListResp.Releases[0].IneligibleReason != wantErr.Reason {
		t.Fatalf("unexpected installation catalog without keyring: %+v", instListResp.Releases)
	}
	selfListRes := hEmpty.do(http.MethodGet, "/v1/self-updates", nil, ownerCookie)
	if selfListRes.Code != http.StatusOK {
		t.Fatalf("GET /v1/self-updates = %d %s", selfListRes.Code, selfListRes.Body.String())
	}
	var selfListResp struct {
		Releases []AvailableReleaseDTO `json:"releases"`
	}
	if err := json.Unmarshal(selfListRes.Body.Bytes(), &selfListResp); err != nil {
		t.Fatal(err)
	}
	if len(selfListResp.Releases) != 1 || selfListResp.Releases[0].Eligible || selfListResp.Releases[0].IneligibleReason != wantErr.Reason {
		t.Fatalf("unexpected self-updates catalog without keyring: %+v", selfListResp.Releases)
	}

	// 4. With configured keyring: valid signed manifests pass all 4 routes + checkReleaseRecordEntitlement.
	hWithKR := buildHarness(relKR)
	if okBundle := hWithKR.do(http.MethodGet, "/v1/releases/"+recCdx.ID+"/bundle?target=linux-amd64", nil, viewerCookie); okBundle.Code != http.StatusOK {
		t.Fatalf("GET /bundle with valid keyring = %d %s", okBundle.Code, okBundle.Body.String())
	}
	if okArt := hWithKR.do(http.MethodGet, "/v1/releases/"+recCdx.ID+"/artifacts/"+fnameCdx, nil, viewerCookie); okArt.Code != http.StatusOK {
		t.Fatalf("GET /artifacts with valid keyring = %d %s", okArt.Code, okArt.Body.String())
	}
	if okInstDL := hWithKR.do(http.MethodPost, "/v1/installations/releases/"+recCdx.ID+"/download", dlBody, nil); okInstDL.Code != http.StatusOK {
		t.Fatalf("POST /installations/releases/{id}/download with valid keyring = %d %s", okInstDL.Code, okInstDL.Body.String())
	}
	if okApply := hWithKR.do(http.MethodPost, "/v1/self-updates/apply", map[string]string{"release_id": recLS.ID}, ownerCookie); okApply.Code != http.StatusAccepted {
		t.Fatalf("POST /self-updates/apply with valid keyring = %d %s", okApply.Code, okApply.Body.String())
	}
	if _, ok, reason := checkReleaseRecordEntitlement(recCdx, "0.1.0", nil, "", relKR, now); !ok || reason != "" {
		t.Fatalf("checkReleaseRecordEntitlement with valid keyring = (%v, %q), want (true, \"\")", ok, reason)
	}

	// 5. With configured keyring: tampered/invalid signature is still rejected across all paths.
	tamperManifest := func(id string) {
		st.mu.Lock()
		defer st.mu.Unlock()
		var m release.Manifest
		if err := json.Unmarshal(st.releases[id].Manifest, &m); err != nil {
			t.Fatal(err)
		}
		m.Notes = "tampered-notes"
		raw, _ := json.Marshal(m)
		r := st.releases[id]
		r.Manifest = raw
		st.releases[id] = r
	}
	tamperManifest(recCdx.ID)
	tamperManifest(recLS.ID)

	if badBundle := hWithKR.do(http.MethodGet, "/v1/releases/"+recCdx.ID+"/bundle?target=linux-amd64", nil, viewerCookie); badBundle.Code != http.StatusInternalServerError || !strings.Contains(badBundle.Body.String(), "invalid_signature") {
		t.Fatalf("GET /bundle tampered sig = %d %s, want 500 invalid_signature", badBundle.Code, badBundle.Body.String())
	}
	if badArt := hWithKR.do(http.MethodGet, "/v1/releases/"+recCdx.ID+"/artifacts/"+fnameCdx, nil, viewerCookie); badArt.Code != http.StatusInternalServerError || !strings.Contains(badArt.Body.String(), "invalid_signature") {
		t.Fatalf("GET /artifacts tampered sig = %d %s, want 500 invalid_signature", badArt.Code, badArt.Body.String())
	}
	if badInstDL := hWithKR.do(http.MethodPost, "/v1/installations/releases/"+recCdx.ID+"/download", dlBody, nil); badInstDL.Code != http.StatusForbidden || !strings.Contains(badInstDL.Body.String(), "untrusted release signature") {
		t.Fatalf("POST /installations/releases/{id}/download tampered sig = %d %s, want 403 untrusted release signature", badInstDL.Code, badInstDL.Body.String())
	}
	if badApply := hWithKR.do(http.MethodPost, "/v1/self-updates/apply", map[string]string{"release_id": recLS.ID}, ownerCookie); badApply.Code != http.StatusForbidden || !strings.Contains(badApply.Body.String(), "untrusted release signature") {
		t.Fatalf("POST /self-updates/apply tampered sig = %d %s, want 403 untrusted release signature", badApply.Code, badApply.Body.String())
	}
	if _, ok, reason := checkReleaseRecordEntitlement(st.releases[recCdx.ID], "0.1.0", nil, "", relKR, now); ok || !strings.Contains(reason, "untrusted release signature") {
		t.Fatalf("checkReleaseRecordEntitlement tampered sig = (%v, %q), want untrusted release signature", ok, reason)
	}
}
