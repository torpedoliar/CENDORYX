package licenseserver

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/apkinfo"
	"github.com/cendoryx/cendoryx/server/internal/apkinfo/apkinfotest"
	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

func TestOptional2FASetupLoginAndAdminActivation(t *testing.T) {
	h, code := newUnsetHarness(t)

	// Download recovery pack so setup can complete.
	packRec := h.do(http.MethodPost, "/v1/setup/recovery-pack", map[string]string{
		"code":       code,
		"passphrase": "recovery-passphrase-2026",
	}, nil)
	if packRec.Code != http.StatusOK {
		t.Fatalf("recovery pack = %d %s", packRec.Code, packRec.Body.String())
	}

	// Setup WITHOUT totp_secret / totp_code is rejected for initial owner.
	no2FAComp := h.do(http.MethodPost, "/v1/setup/complete", map[string]any{
		"code":         code,
		"email":        "founder@vendor.example",
		"display_name": "Founder",
		"password":     "founder-password-1234",
	}, nil)
	if no2FAComp.Code != http.StatusBadRequest {
		t.Fatalf("setup complete without 2FA = %d %s, want 400", no2FAComp.Code, no2FAComp.Body.String())
	}

	// Setup WITH mandatory TOTP succeeds.
	ownerSec, _ := auth.NewTOTPSecret()
	ownerCode, _ := auth.TOTPCode(ownerSec, uint64(h.now.Unix()/30))
	comp := h.do(http.MethodPost, "/v1/setup/complete", map[string]any{
		"code":         code,
		"email":        "founder@vendor.example",
		"display_name": "Founder",
		"password":     "founder-password-1234",
		"totp_secret":  ownerSec,
		"totp_code":    ownerCode,
	}, nil)
	if comp.Code != http.StatusCreated || !strings.Contains(comp.Body.String(), `"totp_enabled":true`) {
		t.Fatalf("setup complete with 2FA = %d %s", comp.Code, comp.Body.String())
	}

	loginRec := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email":     "founder@vendor.example",
		"password":  "founder-password-1234",
		"totp_code": ownerCode,
	}, nil)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login with 2FA = %d %s", loginRec.Code, loginRec.Body.String())
	}
	var ownerCookie *http.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == SessionCookie {
			ownerCookie = c
		}
	}
	if ownerCookie == nil {
		t.Fatal("missing session cookie")
	}

	// Creating operator without 2FA is rejected; viewer without 2FA is allowed.
	opReject := h.do(http.MethodPost, "/v1/operators", map[string]any{
		"email":        "ops-no2fa@vendor.example",
		"display_name": "Ops User",
		"role":         RoleOperator,
		"password":     "operator-password-1234",
		"enable_2fa":   false,
	}, ownerCookie)
	if opReject.Code != http.StatusBadRequest || !strings.Contains(opReject.Body.String(), "totp_required") {
		t.Fatalf("create operator without 2FA = %d %s, want 400 totp_required", opReject.Code, opReject.Body.String())
	}

	viewerRec := h.do(http.MethodPost, "/v1/operators", map[string]any{
		"email":        "viewer-no2fa@vendor.example",
		"display_name": "Viewer User",
		"role":         RoleViewer,
		"password":     "viewer-password-1234",
		"enable_2fa":   false,
	}, ownerCookie)
	if viewerRec.Code != http.StatusCreated {
		t.Fatalf("create viewer without 2FA = %d %s", viewerRec.Code, viewerRec.Body.String())
	}
	var viewerResp struct {
		Operator Operator `json:"operator"`
	}
	if err := json.Unmarshal(viewerRec.Body.Bytes(), &viewerResp); err != nil {
		t.Fatal(err)
	}
	if viewerResp.Operator.TOTPEnabled {
		t.Fatal("new viewer unexpectedly had 2FA enabled by default")
	}

	// Viewer signs in with password only.
	viewerLogin1 := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email":    "viewer-no2fa@vendor.example",
		"password": "viewer-password-1234",
	}, nil)
	if viewerLogin1.Code != http.StatusOK {
		t.Fatalf("viewer login without 2FA = %d %s", viewerLogin1.Code, viewerLogin1.Body.String())
	}

	// Owner starts 2FA enrollment for that viewer.
	setup2FARec := h.do(http.MethodPost, "/v1/operators/"+viewerResp.Operator.ID+"/2fa/setup", map[string]any{}, ownerCookie)
	if setup2FARec.Code != http.StatusOK {
		t.Fatalf("2fa/setup = %d %s", setup2FARec.Code, setup2FARec.Body.String())
	}
	var totpSetup struct {
		Secret string `json:"totp_secret"`
		URI    string `json:"otpauth_uri"`
	}
	if err := json.Unmarshal(setup2FARec.Body.Bytes(), &totpSetup); err != nil || totpSetup.Secret == "" {
		t.Fatalf("invalid 2fa/setup resp: %v %s", err, setup2FARec.Body.String())
	}

	h.advance(30 * time.Second)
	ownerActorCode, _ := auth.TOTPCode(ownerSec, uint64(h.now.Unix()/30))
	// Wrong 6-digit code fails activation (the owner proves with their own password and TOTP).
	badEnable := h.do(http.MethodPost, "/v1/operators/"+viewerResp.Operator.ID+"/2fa/enable", map[string]string{
		"totp_secret":       totpSetup.Secret,
		"totp_code":         "000000",
		"password":          "founder-password-1234",
		"current_totp_code": ownerActorCode,
	}, ownerCookie)
	if badEnable.Code != http.StatusBadRequest {
		t.Fatalf("enable with wrong TOTP = %d, want 400", badEnable.Code)
	}

	// Valid TOTP code activates 2FA (advance step because ownerActorCode was consumed above).
	h.advance(30 * time.Second)
	ownerActorCode2, _ := auth.TOTPCode(ownerSec, uint64(h.now.Unix()/30))
	validCode, _ := auth.TOTPCode(totpSetup.Secret, uint64(h.now.Unix()/30))
	okEnable := h.do(http.MethodPost, "/v1/operators/"+viewerResp.Operator.ID+"/2fa/enable", map[string]string{
		"totp_secret":       totpSetup.Secret,
		"totp_code":         validCode,
		"password":          "founder-password-1234",
		"current_totp_code": ownerActorCode2,
	}, ownerCookie)
	if okEnable.Code != http.StatusOK || !strings.Contains(okEnable.Body.String(), `"totp_enabled":true`) {
		t.Fatalf("2fa/enable = %d %s", okEnable.Code, okEnable.Body.String())
	}

	// Now viewer CANNOT login without TOTP, and CAN login with valid TOTP.
	noCodeLogin := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email":    "viewer-no2fa@vendor.example",
		"password": "viewer-password-1234",
	}, nil)
	if noCodeLogin.Code != http.StatusUnauthorized {
		t.Fatalf("login without TOTP after enabling 2FA = %d, want 401", noCodeLogin.Code)
	}
	withCodeLogin := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email":     "viewer-no2fa@vendor.example",
		"password":  "viewer-password-1234",
		"totp_code": validCode,
	}, nil)
	if withCodeLogin.Code != http.StatusOK {
		t.Fatalf("login with TOTP = %d %s", withCodeLogin.Code, withCodeLogin.Body.String())
	}

	// Owner can disable 2FA for viewer with step-up; login returns to password-only.
	h.advance(30 * time.Second)
	ownerActorCode3, _ := auth.TOTPCode(ownerSec, uint64(h.now.Unix()/30))
	disableRec := h.do(http.MethodPost, "/v1/operators/"+viewerResp.Operator.ID+"/2fa/disable", map[string]string{
		"password":  "founder-password-1234",
		"totp_code": ownerActorCode3,
	}, ownerCookie)
	if disableRec.Code != http.StatusOK || !strings.Contains(disableRec.Body.String(), `"totp_enabled":false`) {
		t.Fatalf("2fa/disable = %d %s", disableRec.Code, disableRec.Body.String())
	}
	afterDisable := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email":    "viewer-no2fa@vendor.example",
		"password": "viewer-password-1234",
	}, nil)
	if afterDisable.Code != http.StatusOK {
		t.Fatalf("login after 2fa disable = %d %s", afterDisable.Code, afterDisable.Body.String())
	}
}

func TestReleaseUploadVerificationTokensAndMonotonicVersionCode(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	box := testBox(t)
	st := NewMemStore()
	ctx := context.Background()
	authMgr, err := LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	relPub, relPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	relKR, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(relPub))
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()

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
		DataDir:      dataDir,
		ReleaseKeys:  relKR,
		SessionTTL:   8 * time.Hour,
		LoginPolicy:  auth.DefaultLoginPolicy,
		LoginLimiter: ratelimit.New(50, 120),
		Now:          func() time.Time { return h.now },
	})

	owner := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	viewer := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)

	// 1. Only owner can manage release tokens.
	if rec := h.do(http.MethodPost, "/v1/release-tokens", map[string]string{"label": "ci"}, op); rec.Code != http.StatusForbidden {
		t.Fatalf("operator create release token = %d, want 403", rec.Code)
	}
	tokRec := h.do(http.MethodPost, "/v1/release-tokens", map[string]string{"label": "github-ci"}, owner)
	if tokRec.Code != http.StatusCreated {
		t.Fatalf("create release token = %d %s", tokRec.Code, tokRec.Body.String())
	}
	var tokResp struct {
		RawToken string       `json:"raw_token"`
		Token    ReleaseToken `json:"token"`
	}
	if err := json.Unmarshal(tokRec.Body.Bytes(), &tokResp); err != nil || !strings.HasPrefix(tokResp.RawToken, "cdxrel_") {
		t.Fatalf("bad release token response: %v %s", err, tokRec.Body.String())
	}

	buildBundle := func(product, version string, versionCode int64) (release.Manifest, map[string][]byte) {
		files := map[string][]byte{}
		var artifacts []release.ArtifactSpec
		var androidMeta *release.AndroidMeta

		tgzBytes := []byte("fake-tar-gz-for-" + product + "-" + version)
		tgzName := product + "-" + version + "-linux-amd64-online.tar.gz"
		files[tgzName] = tgzBytes
		tgzSum := sha256.Sum256(tgzBytes)
		artifacts = append(artifacts, release.ArtifactSpec{
			OS: "linux", Arch: "amd64", Variant: "online", Kind: "tar.gz",
			Filename: tgzName, SizeBytes: int64(len(tgzBytes)), SHA256: hex.EncodeToString(tgzSum[:]),
		})

		if product == release.ProductCendoryx {
			apkBytes := apkinfotest.APK(
				apkinfotest.Manifest("id.cendoryx.agent", uint32(versionCode), version),
				apkinfotest.SigningBlock(apkinfotest.Cert(), apkinfotest.SchemeV3),
			)
			apkInfo, err := apkinfo.Parse(bytes.NewReader(apkBytes), int64(len(apkBytes)))
			if err != nil {
				t.Fatal(err)
			}
			apkName := "cendoryx-agent-" + version + ".apk"
			files[apkName] = apkBytes
			apkSum := sha256.Sum256(apkBytes)
			artifacts = append(artifacts, release.ArtifactSpec{
				OS: "android", Arch: "universal", Variant: "release", Kind: "apk",
				Filename: apkName, SizeBytes: int64(len(apkBytes)), SHA256: hex.EncodeToString(apkSum[:]),
			})
			androidMeta = &release.AndroidMeta{
				Package:           apkInfo.Package,
				VersionCode:       apkInfo.VersionCode,
				VersionName:       apkInfo.VersionName,
				SignatureChecksum: apkInfo.SignatureChecksum(),
			}
		}

		m := release.Manifest{
			FormatVersion:  release.FormatVersion,
			Product:        product,
			Version:        version,
			Channel:        release.ChannelPilot,
			MinFromVersion: "0.1.0",
			ReleasedAt:     now.Format(time.RFC3339),
			Notes:          "Release " + version,
			Android:        androidMeta,
			Artifacts:      artifacts,
		}
		signed, err := release.SignManifest(m, "r1", relPriv)
		if err != nil {
			t.Fatal(err)
		}
		return signed, files
	}

	uploadMultipart := func(manifestJSON []byte, files map[string][]byte, bearer string, cookie *http.Cookie) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		mp, _ := mw.CreateFormFile("manifest", "manifest.json")
		_, _ = mp.Write(manifestJSON)
		for name, content := range files {
			ap, _ := mw.CreateFormFile("artifact", name)
			_, _ = io.Copy(ap, bytes.NewReader(content))
		}
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/v1/releases", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		h.handler.ServeHTTP(rec, req)
		return rec
	}

	// 2. Reject tampered manifest.
	m020, files020 := buildBundle(release.ProductCendoryx, "0.2.0", 5)
	tampered := m020
	tampered.Notes = "injected"
	tamperedJSON, _ := json.Marshal(tampered)
	if rec := uploadMultipart(tamperedJSON, files020, tokResp.RawToken, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("tampered manifest = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// 3. Reject artifact SHA-256 mismatch (corrupted upload bytes).
	m020JSON, _ := json.Marshal(m020)
	corruptFiles := map[string][]byte{}
	for k, v := range files020 {
		cp := append([]byte(nil), v...)
		if strings.HasSuffix(k, ".tar.gz") {
			cp[0] ^= 0xff
		}
		corruptFiles[k] = cp
	}
	if rec := uploadMultipart(m020JSON, corruptFiles, tokResp.RawToken, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("corrupt artifact = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// 4. Valid release v0.2.0 succeeds via Bearer release token!
	upOK := uploadMultipart(m020JSON, files020, tokResp.RawToken, nil)
	if upOK.Code != http.StatusCreated {
		t.Fatalf("upload valid v0.2.0 = %d %s", upOK.Code, upOK.Body.String())
	}
	var created struct {
		Release ReleaseRecord `json:"release"`
	}
	if err := json.Unmarshal(upOK.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !created.Release.Verified || created.Release.AndroidVersionCode != 5 || created.Release.SignerKeyID != "r1" {
		t.Fatalf("unexpected release record: %+v", created.Release)
	}
	// Stored files exist on disk under releases/<product>/<version>/
	for fname := range files020 {
		storedPath := filepath.Join(dataDir, "releases", release.ProductCendoryx, "0.2.0", fname)
		if _, err := os.Stat(storedPath); err != nil {
			t.Fatalf("expected stored file %s: %v", storedPath, err)
		}
	}

	// 5. Viewer can list and download manifest & artifact; bytes match.
	listRec := h.do(http.MethodGet, "/v1/releases", nil, viewer)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"0.2.0"`) {
		t.Fatalf("GET /v1/releases = %d %s", listRec.Code, listRec.Body.String())
	}
	dlRec := h.do(http.MethodGet, "/v1/releases/"+created.Release.ID+"/artifacts/cendoryx-agent-0.2.0.apk", nil, viewer)
	if dlRec.Code != http.StatusOK || !bytes.Equal(dlRec.Body.Bytes(), files020["cendoryx-agent-0.2.0.apk"]) {
		t.Fatalf("artifact download = %d len=%d", dlRec.Code, dlRec.Body.Len())
	}

	// 6. Monotonic Android versionCode: equal (5) or lower (4) MUST fail (409).
	mRegressEqual, filesEqual := buildBundle(release.ProductCendoryx, "0.2.1", 5)
	equalJSON, _ := json.Marshal(mRegressEqual)
	if rec := uploadMultipart(equalJSON, filesEqual, tokResp.RawToken, nil); rec.Code != http.StatusConflict {
		t.Fatalf("equal versionCode = %d %s, want 409", rec.Code, rec.Body.String())
	}
	mRegressLow, filesLow := buildBundle(release.ProductCendoryx, "0.2.1", 4)
	lowJSON, _ := json.Marshal(mRegressLow)
	if rec := uploadMultipart(lowJSON, filesLow, tokResp.RawToken, nil); rec.Code != http.StatusConflict {
		t.Fatalf("lower versionCode = %d %s, want 409", rec.Code, rec.Body.String())
	}

	// Higher versionCode (6) succeeds.
	m021, files021 := buildBundle(release.ProductCendoryx, "0.2.1", 6)
	m021JSON, _ := json.Marshal(m021)
	if rec := uploadMultipart(m021JSON, files021, tokResp.RawToken, nil); rec.Code != http.StatusCreated {
		t.Fatalf("upload v0.2.1 versionCode=6 = %d %s", rec.Code, rec.Body.String())
	}

	// 7. License Server product release upload via Owner session cookie also succeeds.
	mLS, filesLS := buildBundle(release.ProductLicenseServer, "0.2.0", 0)
	mLSJSON, _ := json.Marshal(mLS)
	if rec := uploadMultipart(mLSJSON, filesLS, "", owner); rec.Code != http.StatusCreated {
		t.Fatalf("upload license-server v0.2.0 = %d %s", rec.Code, rec.Body.String())
	}

	// 8. Revoking release token rejects subsequent upload.
	revRec := h.do(http.MethodPost, "/v1/release-tokens/"+tokResp.Token.ID+"/revoke", map[string]any{}, owner)
	if revRec.Code != http.StatusOK {
		t.Fatalf("revoke release token = %d %s", revRec.Code, revRec.Body.String())
	}
	m022, files022 := buildBundle(release.ProductCendoryx, "0.2.2", 7)
	m022JSON, _ := json.Marshal(m022)
	if rec := uploadMultipart(m022JSON, files022, tokResp.RawToken, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("upload with revoked token = %d, want 401", rec.Code)
	}
}

func TestReleasePromoteAndTargetedBundleDownload(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	st := NewMemStore()
	box := testBox(t)
	authMgr, err := LoadOrInitAuthority(context.Background(), st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	relPub, relPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	relKR, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(relPub))
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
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
		DataDir:      dataDir,
		ReleaseKeys:  relKR,
		SessionTTL:   8 * time.Hour,
		LoginPolicy:  auth.DefaultLoginPolicy,
		LoginLimiter: ratelimit.New(50, 120),
		Now:          func() time.Time { return h.now },
	})
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	viewer := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)

	// Build a multi-target release in pilot channel: linux-amd64, linux-arm64, windows-x64, docker-amd64, docker-arm64, and APK.
	relDir := filepath.Join(defaultReleasesDir(dataDir), release.ProductCendoryx, "1.0.0")
	if err := os.MkdirAll(relDir, 0o750); err != nil {
		t.Fatal(err)
	}
	mkSpec := func(osName, arch, kind, fname string, data []byte) release.ArtifactSpec {
		if err := os.WriteFile(filepath.Join(relDir, fname), data, 0o640); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		spec := release.ArtifactSpec{
			OS: osName, Arch: arch, Kind: kind, Filename: fname,
			SizeBytes: int64(len(data)), SHA256: hex.EncodeToString(sum[:]),
		}
		if kind == "docker-archive" {
			spec.Digest = "sha256:" + hex.EncodeToString(sum[:])
		}
		return spec
	}
	apkBytes := apkinfotest.APK(
		apkinfotest.Manifest("id.cendoryx.agent", 10, "1.0.0"),
		apkinfotest.SigningBlock(apkinfotest.Cert(), apkinfotest.SchemeV3),
	)
	apkInfo, err := apkinfo.Parse(bytes.NewReader(apkBytes), int64(len(apkBytes)))
	if err != nil {
		t.Fatal(err)
	}
	artifacts := []release.ArtifactSpec{
		mkSpec("linux", "amd64", "tar.gz", "cendoryx-1.0.0-linux-amd64.tar.gz", []byte("linux-amd64-bin")),
		mkSpec("linux", "arm64", "tar.gz", "cendoryx-1.0.0-linux-arm64.tar.gz", []byte("linux-arm64-bin")),
		mkSpec("windows", "amd64", "msi", "cendoryx-server-1.0.0-x64.msi", []byte("windows-msi")),
		mkSpec("linux", "amd64", "docker-archive", "cendoryx-1.0.0-docker-amd64.tar", []byte("docker-amd64-oci")),
		mkSpec("linux", "arm64", "docker-archive", "cendoryx-1.0.0-docker-arm64.tar", []byte("docker-arm64-oci")),
		mkSpec("android", "universal", "apk", "cendoryx-agent-1.0.0.apk", apkBytes),
	}
	m, err := release.SignManifest(release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       release.ProductCendoryx,
		Version:       "1.0.0",
		Channel:       release.ChannelPilot,
		ReleasedAt:    now.Format(time.RFC3339),
		Android: &release.AndroidMeta{
			Package:           apkInfo.Package,
			VersionCode:       apkInfo.VersionCode,
			VersionName:       apkInfo.VersionName,
			SignatureChecksum: apkInfo.SignatureChecksum(),
		},
		Artifacts: artifacts,
	}, "r1", relPriv)
	if err != nil {
		t.Fatal(err)
	}
	rawM, _ := json.Marshal(m)
	saved, err := st.CreateRelease(context.Background(), ReleaseRecord{
		Product: m.Product, Version: m.Version, Channel: m.Channel,
		ReleasedAt: now, SignerKeyID: "r1", Verified: true,
		Manifest: rawM, Artifacts: m.Artifacts, StorageRelDir: release.ProductCendoryx + "/1.0.0",
	}, "operator", "op", h.opEmail, now)
	if err != nil {
		t.Fatal(err)
	}

	// Promote changes EffectiveChannel to stable while keeping manifest Ed25519 signature valid.
	promRec := h.do(http.MethodPost, "/v1/releases/"+saved.ID+"/promote", map[string]string{"channel": "stable"}, op)
	if promRec.Code != http.StatusOK {
		t.Fatalf("promote = %d %s", promRec.Code, promRec.Body.String())
	}
	var promResp struct {
		Release ReleaseRecord `json:"release"`
	}
	if err := json.Unmarshal(promRec.Body.Bytes(), &promResp); err != nil {
		t.Fatal(err)
	}
	if promResp.Release.EffectiveChannel != "stable" || promResp.Release.PublishedChannel != "stable" || promResp.Release.Channel != "pilot" {
		t.Fatalf("unexpected channels after promote: %+v", promResp.Release)
	}
	var parsedM release.Manifest
	if err := json.Unmarshal(promResp.Release.Manifest, &parsedM); err != nil {
		t.Fatal(err)
	}
	if err := release.VerifyManifest(parsedM, relKR); err != nil {
		t.Fatalf("VerifyManifest failed after promote: %v", err)
	}

	// Invalid bundle target -> 400; missing target (for license-server without msi) -> 404.
	if badRec := h.do(http.MethodGet, "/v1/releases/"+saved.ID+"/bundle?target=freebsd", nil, viewer); badRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid target = %d, want 400", badRec.Code)
	}
	// The license-server record in this fixture stores only the linux-amd64 artifact.
	// Sign a matching manifest so target selection (now manifest-first) still proves 404.
	lsM, err := release.SignManifest(release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       release.ProductLicenseServer,
		Version:       "1.0.0",
		Channel:       release.ChannelPilot,
		ReleasedAt:    now.Format(time.RFC3339),
		Artifacts:     []release.ArtifactSpec{artifacts[0]},
	}, "r1", relPriv)
	if err != nil {
		t.Fatal(err)
	}
	lsRawM, _ := json.Marshal(lsM)
	lsSaved, err := st.CreateRelease(context.Background(), ReleaseRecord{
		Product: release.ProductLicenseServer, Version: "1.0.0", Channel: release.ChannelPilot,
		ReleasedAt: now, SignerKeyID: "r1", Verified: true,
		Manifest: lsRawM, Artifacts: []release.ArtifactSpec{artifacts[0]}, StorageRelDir: release.ProductCendoryx + "/1.0.0",
	}, "operator", "op", h.opEmail, now)
	if err != nil {
		t.Fatal(err)
	}
	if missRec := h.do(http.MethodGet, "/v1/releases/"+lsSaved.ID+"/bundle?target=windows-x64", nil, viewer); missRec.Code != http.StatusNotFound {
		t.Fatalf("missing target = %d, want 404", missRec.Code)
	}

	// GET /v1/releases/{id}/bundle?target=docker-amd64 returns only manifest.json + docker-amd64 tar + apk.
	dlRec := h.do(http.MethodGet, "/v1/releases/"+saved.ID+"/bundle?target=docker-amd64", nil, viewer)
	if dlRec.Code != http.StatusOK {
		t.Fatalf("bundle docker-amd64 = %d %s", dlRec.Code, dlRec.Body.String())
	}
	gz, err := gzip.NewReader(bytes.NewReader(dlRec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	entries := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		entries[hdr.Name] = true
	}
	if !entries["manifest.json"] || !entries["cendoryx-1.0.0-docker-amd64.tar"] || !entries["cendoryx-agent-1.0.0.apk"] {
		t.Fatalf("docker-amd64 bundle missing expected entries: %+v", entries)
	}
	for _, forbidden := range []string{
		"cendoryx-1.0.0-linux-amd64.tar.gz",
		"cendoryx-1.0.0-linux-arm64.tar.gz",
		"cendoryx-server-1.0.0-x64.msi",
		"cendoryx-1.0.0-docker-arm64.tar",
	} {
		if entries[forbidden] {
			t.Fatalf("docker-amd64 bundle unexpectedly included %s", forbidden)
		}
	}
}
