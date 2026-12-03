package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/apkinfo/apkinfotest"
	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeAppStore struct {
	releases         []store.APKRelease
	createErr        error
	created          store.APKRelease
	getErr           error
	approvalErr      error
	approvalBackfill *store.APKReleaseMetadata
	approvalCalls    int
}

func (f *fakeAppStore) ListAPKReleases(_ context.Context, _ string, _ int, _ string) (store.APKReleasePage, error) {
	return store.APKReleasePage{Releases: f.releases}, nil
}

func (f *fakeAppStore) CreateAPKRelease(_ context.Context, release store.APKRelease, _ store.AuditActor, _ time.Time) (store.APKRelease, error) {
	if f.createErr != nil {
		return store.APKRelease{}, f.createErr
	}
	release.ID = "00000000-0000-0000-0000-0000000000a1"
	f.created = release
	return release, nil
}

func (f *fakeAppStore) GetAPKRelease(_ context.Context, _, id string) (store.APKRelease, error) {
	if f.getErr != nil {
		return store.APKRelease{}, f.getErr
	}
	for _, r := range f.releases {
		if r.ID == id {
			return r, nil
		}
	}
	return store.APKRelease{}, store.ErrReleaseNotFound
}

// GetLatestReleaseForChannel resolves the newest release of one package on one channel;
// the fake mirrors that contract so the dispatch tests exercise the real decision.
func (f *fakeAppStore) GetLatestReleaseForChannel(_ context.Context, _, pkg, channel string) (store.APKRelease, error) {
	var best *store.APKRelease
	for i := range f.releases {
		r := &f.releases[i]
		if r.Package == pkg && r.Channel == channel && (best == nil || r.VersionCode > best.VersionCode) {
			best = r
		}
	}
	if best == nil {
		return store.APKRelease{}, store.ErrReleaseNotFound
	}
	return *best, nil
}

func (f *fakeAppStore) UpdateAPKReleaseKioskApproval(_ context.Context, _, releaseID string, approved bool, backfill *store.APKReleaseMetadata, actor store.AuditActor, now time.Time) (store.APKRelease, error) {
	f.approvalCalls++
	f.approvalBackfill = backfill
	if f.approvalErr != nil {
		return store.APKRelease{}, f.approvalErr
	}
	for i := range f.releases {
		if f.releases[i].ID == releaseID {
			if approved && backfill != nil {
				f.releases[i].MinSDK = backfill.MinSDK
				f.releases[i].TargetSDK = backfill.TargetSDK
				f.releases[i].SupportedABIs = backfill.SupportedABIs
				cert := backfill.SigningCertSHA256
				scheme := backfill.SignatureScheme
				launch := backfill.HasLauncherActivity
				f.releases[i].SigningCertSHA256 = &cert
				f.releases[i].SignatureScheme = &scheme
				f.releases[i].HasLauncherActivity = &launch
			}
			f.releases[i].ApprovedForKiosk = approved
			if approved {
				t := now.UTC()
				f.releases[i].ApprovedAt = &t
				if actor.ID != "" {
					id := actor.ID
					f.releases[i].ApprovedByAdminID = &id
				}
			} else {
				f.releases[i].ApprovedAt = nil
				f.releases[i].ApprovedByAdminID = nil
			}
			return f.releases[i], nil
		}
	}
	return store.APKRelease{}, store.ErrReleaseNotFound
}

func appsServer(t *testing.T, role string, store_ *fakeAppStore, dir string) (http.Handler, *http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Enrollment: &fakeDevice{}, Devices: &fakeReader{}, Apps: store_, APKDir: dir,
		AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login=%d", login.Code)
	}
	return h, login.Result().Cookies()[0]
}

func multipartBody(t *testing.T, fields map[string]string, apk []byte) (string, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if apk != nil {
		part, err := w.CreateFormFile("apk", "app.apk")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(apk); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return w.FormDataContentType(), &buf
}

func uploadApk(t *testing.T, h http.Handler, cookie *http.Cookie, fields map[string]string, apk []byte) *httptest.ResponseRecorder {
	t.Helper()
	ctype, body := multipartBody(t, fields, apk)
	req := httptest.NewRequest("POST", "/v1/apps", body)
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("Origin", "http://localhost:5173")
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestUploadApkStoresBytesAndMetadata(t *testing.T) {
	dir := t.TempDir()
	fs := &fakeAppStore{}
	h, cookie := appsServer(t, "admin", fs, dir)
	apk, _ := apkinfotest.Signed("com.example.app", 42, "1.2.3")
	rr := uploadApk(t, h, cookie, map[string]string{
		"package": "com.example.app", "version_name": "1.2.3", "version_code": "42",
	}, apk)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	sum := sha256.Sum256(apk)
	if fs.created.SHA256 != hex.EncodeToString(sum[:]) || fs.created.SizeBytes != int64(len(apk)) {
		t.Fatalf("created = %+v", fs.created)
	}
	if fs.created.Package != "com.example.app" || fs.created.VersionCode != 42 || fs.created.VersionName != "1.2.3" {
		t.Fatalf("metadata = %+v", fs.created)
	}
	// Control characters never travel from a client into a display field.
	if got := sanitizeDisplay("1.23"); strings.ContainsRune(got, '') {
		t.Fatalf("sanitizeDisplay kept a control character: %q", got)
	}
	path := filepath.Join(dir, "00000000-0000-0000-0000-000000000011", fs.created.StoredName)
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, apk) {
		t.Fatalf("stored bytes: %v len=%d", err, len(data))
	}
	var out appReleaseDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || out.Package != "com.example.app" || out.SHA256 == "" {
		t.Fatalf("body = %s", rr.Body.String())
	}
}

func TestUploadApkValidationAndRoleGate(t *testing.T) {
	dir := t.TempDir()
	fs := &fakeAppStore{}
	good, _ := apkinfotest.Signed("com.example.app", 1, "1")
	for _, tc := range []struct {
		role   string
		fields map[string]string
		apk    []byte
		want   int
	}{
		{"viewer", map[string]string{"package": "com.example.app", "version_code": "1"}, good, http.StatusForbidden},
		{"helpdesk", map[string]string{"package": "com.example.app", "version_code": "1"}, good, http.StatusCreated},
		{"owner", map[string]string{"package": "not a package", "version_code": "1"}, good, http.StatusBadRequest},
		{"owner", map[string]string{"package": "com.example.app"}, good, http.StatusBadRequest},
		{"owner", map[string]string{"package": "com.example.app", "version_code": "0"}, good, http.StatusBadRequest},
		{"owner", map[string]string{"package": "com.example.app", "version_code": "1"}, nil, http.StatusBadRequest},
	} {
		t.Run(tc.role, func(t *testing.T) {
			h, cookie := appsServer(t, tc.role, fs, dir)
			if rr := uploadApk(t, h, cookie, tc.fields, tc.apk); rr.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", rr.Code, tc.want, rr.Body.String())
			}
		})
	}
	// A duplicate build surfaces as 409 and the bytes are removed with it: the rename
	// happened before the insert, so the cleanup must delete the final file too.
	dupDir := t.TempDir()
	h, cookie := appsServer(t, "owner", &fakeAppStore{createErr: store.ErrReleaseExists}, dupDir)
	rr := uploadApk(t, h, cookie, map[string]string{"package": "com.example.app", "version_code": "1"}, good)
	if rr.Code != http.StatusConflict {
		t.Fatalf("duplicate status=%d body=%s", rr.Code, rr.Body.String())
	}
	entries, _ := os.ReadDir(filepath.Join(dupDir, "00000000-0000-0000-0000-000000000011"))
	if len(entries) != 0 {
		t.Fatalf("duplicate left %d file(s) behind", len(entries))
	}
	// An unknown form field is refused rather than silently ignored.
	h2, cookie2 := appsServer(t, "owner", &fakeAppStore{}, t.TempDir())
	rr = uploadApk(t, h2, cookie2, map[string]string{"package": "com.example.app", "version_code": "1", "note": "x"}, good)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestAgentDownloadsApkWithHashHeader(t *testing.T) {
	dir := t.TempDir()
	tenantDir := filepath.Join(dir, "00000000-0000-0000-0000-000000000011")
	if err := os.MkdirAll(tenantDir, 0o700); err != nil {
		t.Fatal(err)
	}
	apk := []byte("apk-content-for-agent")
	if err := os.WriteFile(filepath.Join(tenantDir, "stored.apk"), apk, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(apk)
	fs := &fakeAppStore{releases: []store.APKRelease{{
		ID: "00000000-0000-0000-0000-0000000000b1", TenantID: "00000000-0000-0000-0000-000000000011",
		Package: "com.example.app", VersionCode: 7, SHA256: hex.EncodeToString(sum[:]), SizeBytes: int64(len(apk)),
		StoredName: "stored.apk",
	}}}
	h, _ := appsServer(t, "owner", fs, dir)
	// requireDevice authenticates the fake device with the bearer token "raw-token".
	req := httptest.NewRequest("GET", "/v1/agent/apps/00000000-0000-0000-0000-0000000000b1/apk", nil)
	req.Header.Set("Authorization", "Bearer raw-token")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if !bytes.Equal(rr.Body.Bytes(), apk) {
		t.Fatalf("streamed bytes differ")
	}
	if got := rr.Header().Get("X-Cendoryx-Sha256"); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash header = %q", got)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/vnd.android.package-archive" {
		t.Fatalf("content type = %q", got)
	}
	// Without a device credential the route refuses.
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/agent/apps/00000000-0000-0000-0000-0000000000b1/apk", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated download status=%d", rr.Code)
	}
	// An unknown release is a 404, not a 500.
	fs2 := &fakeAppStore{getErr: store.ErrReleaseNotFound}
	h2, _ := appsServer(t, "owner", fs2, dir)
	req = httptest.NewRequest("GET", "/v1/agent/apps/00000000-0000-0000-0000-0000000000b1/apk", nil)
	req.Header.Set("Authorization", "Bearer raw-token")
	rr = httptest.NewRecorder()
	h2.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown release status=%d", rr.Code)
	}

	// Authenticated admin (including viewer with devices.read) can list channel and download APK.
	hViewer, viewerCookie := appsServer(t, "viewer", fs, dir)
	listReq := httptest.NewRequest("GET", "/v1/apps", nil)
	listReq.AddCookie(viewerCookie)
	listRR := httptest.NewRecorder()
	hViewer.ServeHTTP(listRR, listReq)
	if listRR.Code != http.StatusOK || !strings.Contains(listRR.Body.String(), `"channel":"`) {
		t.Fatalf("admin list apps missing channel: status=%d body=%s", listRR.Code, listRR.Body.String())
	}
	dlReq := httptest.NewRequest("GET", "/v1/apps/00000000-0000-0000-0000-0000000000b1/apk", nil)
	dlReq.AddCookie(viewerCookie)
	dlRR := httptest.NewRecorder()
	hViewer.ServeHTTP(dlRR, dlReq)
	if dlRR.Code != http.StatusOK || dlRR.Header().Get("X-Cendoryx-Sha256") != hex.EncodeToString(sum[:]) {
		t.Fatalf("admin download apk failed: status=%d headers=%v", dlRR.Code, dlRR.Header())
	}
}

func TestDispatchInstallAppResolvesRelease(t *testing.T) {
	fs := &fakeAppStore{releases: []store.APKRelease{{
		ID: "00000000-0000-0000-0000-0000000000b1", TenantID: "00000000-0000-0000-0000-000000000011",
		Package: "com.example.app", VersionCode: 7, SHA256: strings.Repeat("a", 64), SizeBytes: 1234,
	}}}
	fc := &fakeCommands{cmd: queuedCommand(), created: true}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: "owner", ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Commands: fc, Apps: fs,
		AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	cookie := login.Result().Cookies()[0]
	req := httptest.NewRequest("POST", dispatchPath(cmdTestDevice),
		strings.NewReader(`{"type":"install_app","release_id":"00000000-0000-0000-0000-0000000000b1"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(IdempotencyKeyHeader, "install-1")
	req.Header.Set("Origin", "http://localhost:5173")
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if fc.gotInput.Release == nil || fc.gotInput.Release.Package != "com.example.app" || fc.gotInput.Release.VersionCode != 7 {
		t.Fatalf("release not resolved into the input: %+v", fc.gotInput)
	}
	payload, err := store.ValidateCommand(store.CommandInstallApp, fc.gotInput)
	if err != nil || payload["url"] != "/v1/agent/apps/00000000-0000-0000-0000-0000000000b1/apk" || payload["sha256"] != strings.Repeat("a", 64) {
		t.Fatalf("payload = %+v err=%v", payload, err)
	}
	// An unknown release is a 404 before any dispatch.
	fs.getErr = store.ErrReleaseNotFound
	req = httptest.NewRequest("POST", dispatchPath(cmdTestDevice),
		strings.NewReader(`{"type":"install_app","release_id":"00000000-0000-0000-0000-0000000000b2"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(IdempotencyKeyHeader, "install-2")
	req.Header.Set("Origin", "http://localhost:5173")
	req.AddCookie(cookie)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown release dispatch status=%d", rr.Code)
	}
}

// The catalog's identity must come from the uploaded bytes. Before this test the handler
// recorded whatever package/version the form claimed, so a device-manage operator could
// publish a small file under the reserved agent package and wedge the self-update lane.
func TestCatalogUploadValidatesAPKIdentity(t *testing.T) {
	dir := t.TempDir()
	fs := &fakeAppStore{}
	h, cookie := appsServer(t, "owner", fs, dir)

	apk, _ := apkinfotest.Signed("com.example.claimed", 7, "1.7.0")
	cases := []struct {
		name   string
		fields map[string]string
		want   int
	}{
		{"matching metadata", map[string]string{"package": "com.example.claimed", "version_code": "7", "version_name": "1.7.0"}, http.StatusCreated},
		{"package mismatch", map[string]string{"package": "com.example.other", "version_code": "7"}, http.StatusBadRequest},
		{"version mismatch", map[string]string{"package": "com.example.claimed", "version_code": "8"}, http.StatusBadRequest},
		{"reserved agent package", map[string]string{"package": "id.cendoryx.agent", "version_code": "7"}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := uploadApk(t, h, cookie, tc.fields, apk)
			if rr.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %s)", rr.Code, tc.want, rr.Body.String())
			}
		})
	}

	// Bytes that are not an APK are refused even when the metadata parses.
	if rr := uploadApk(t, h, cookie, map[string]string{"package": "com.example.claimed", "version_code": "7"}, []byte("not-an-apk")); rr.Code != http.StatusBadRequest {
		t.Fatalf("unreadable upload status = %d, want 400", rr.Code)
	}

	// A mismatch must not have written a row or left bytes behind.
	if len(fs.created.StoredName) == 0 {
		t.Fatal("the positive case did not reach the store")
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "00000000-0000-0000-0000-000000000011"))
	if len(entries) != 1 {
		t.Fatalf("catalog dir holds %d files, want only the accepted one", len(entries))
	}
}

func TestKioskApprovalRBACBackfillAndValidation(t *testing.T) {
	dir := t.TempDir()
	tenantDir := filepath.Join(dir, "00000000-0000-0000-0000-000000000011")
	if err := os.MkdirAll(tenantDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Launchable legacy APK (metadata columns initially NULL in DB).
	goodAPK, _ := apkinfotest.SignedLaunchable("com.sli.qc", 10, "1.0.0", 26, 34, "arm64-v8a")
	goodSum := sha256.Sum256(goodAPK)
	if err := os.WriteFile(filepath.Join(tenantDir, "good.apk"), goodAPK, 0o600); err != nil {
		t.Fatal(err)
	}

	// Non-launchable APK (no launcher activity).
	noLaunchAPK, _ := apkinfotest.Signed("com.sli.service", 5, "1.0")
	noLaunchSum := sha256.Sum256(noLaunchAPK)
	if err := os.WriteFile(filepath.Join(tenantDir, "nolaunch.apk"), noLaunchAPK, 0o600); err != nil {
		t.Fatal(err)
	}

	const goodID = "00000000-0000-0000-0000-0000000000b1"
	const noLaunchID = "00000000-0000-0000-0000-0000000000b2"
	const agentID = "00000000-0000-0000-0000-0000000000b3"
	fs := &fakeAppStore{releases: []store.APKRelease{
		{
			ID: goodID, TenantID: "00000000-0000-0000-0000-000000000011",
			Package: "com.sli.qc", VersionName: "1.0.0", VersionCode: 10,
			SHA256: hex.EncodeToString(goodSum[:]), SizeBytes: int64(len(goodAPK)),
			StoredName: "good.apk", Channel: "stable",
		},
		{
			ID: noLaunchID, TenantID: "00000000-0000-0000-0000-000000000011",
			Package: "com.sli.service", VersionName: "1.0", VersionCode: 5,
			SHA256: hex.EncodeToString(noLaunchSum[:]), SizeBytes: int64(len(noLaunchAPK)),
			StoredName: "nolaunch.apk", Channel: "stable",
		},
		{
			ID: agentID, TenantID: "00000000-0000-0000-0000-000000000011",
			Package: "id.cendoryx.agent", VersionName: "1.0", VersionCode: 1,
			SHA256: strings.Repeat("a", 64), SizeBytes: 100,
			StoredName: "agent.apk", Channel: "stable",
		},
	}}

	postApproval := func(h http.Handler, c *http.Cookie, id, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/apps/"+id+"/kiosk-approval", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:5173")
		req.AddCookie(c)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	// Helpdesk can upload APKs but MUST receive 403 on kiosk approval.
	hHelp, cHelp := appsServer(t, "helpdesk", fs, dir)
	if rr := postApproval(hHelp, cHelp, goodID, `{"approved":true}`); rr.Code != http.StatusForbidden {
		t.Fatalf("helpdesk approve status = %d, want 403", rr.Code)
	}

	hAdmin, cAdmin := appsServer(t, "admin", fs, dir)
	// Non-launchable APK is rejected.
	if rr := postApproval(hAdmin, cAdmin, noLaunchID, `{"approved":true}`); rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("non-launchable approve status = %d, want 422 (%s)", rr.Code, rr.Body.String())
	}
	// Protected agent package is rejected.
	if rr := postApproval(hAdmin, cAdmin, agentID, `{"approved":true}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("agent pkg approve status = %d, want 400 (%s)", rr.Code, rr.Body.String())
	}
	// Valid launchable legacy release succeeds and backfills metadata.
	rr := postApproval(hAdmin, cAdmin, goodID, `{"approved":true}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("admin approve status = %d, body=%s", rr.Code, rr.Body.String())
	}
	if fs.approvalBackfill == nil || fs.approvalBackfill.MinSDK == nil || *fs.approvalBackfill.MinSDK != 26 || !fs.approvalBackfill.HasLauncherActivity {
		t.Fatalf("expected legacy metadata backfill, got %+v", fs.approvalBackfill)
	}
	var dto appReleaseDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &dto); err != nil {
		t.Fatalf("decode approval dto: %v", err)
	}
	if !dto.ApprovedForKiosk || dto.MinSDK == nil || *dto.MinSDK != 26 || len(dto.SupportedABIs) != 1 || dto.SupportedABIs[0] != "arm64-v8a" {
		t.Fatalf("approval dto = %+v", dto)
	}

	// Revoke works and sets approved_for_kiosk = false.
	rev := postApproval(hAdmin, cAdmin, goodID, `{"approved":false}`)
	if rev.Code != http.StatusOK {
		t.Fatalf("admin revoke status = %d, body=%s", rev.Code, rev.Body.String())
	}
	var revDTO appReleaseDTO
	_ = json.Unmarshal(rev.Body.Bytes(), &revDTO)
	if revDTO.ApprovedForKiosk || revDTO.ApprovedAt != nil {
		t.Fatalf("revoke dto = %+v", revDTO)
	}
}
