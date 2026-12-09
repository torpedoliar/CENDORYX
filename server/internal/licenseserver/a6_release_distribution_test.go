package licenseserver

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

func seedA6ReleaseFixture(t *testing.T, st Store, dataDir string, owner Operator, relPriv ed25519.PrivateKey, product, version string, now time.Time) (ReleaseRecord, []byte, string) {
	t.Helper()
	payload := []byte("synthetic-binary-payload-" + product + "-" + version + "-" + strings.Repeat("A", 4096))
	fname := product + "-" + version + "-amd64.tar.gz"
	sum := sha256.Sum256(payload)
	m := release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       product,
		Version:       version,
		Channel:       release.ChannelStable,
		ReleasedAt:    now.UTC().Format(time.RFC3339),
		Notes:         "release " + version,
		Artifacts: []release.ArtifactSpec{{
			OS: "linux", Arch: "amd64", Variant: "online", Kind: "tar.gz",
			Filename: fname, SizeBytes: int64(len(payload)), SHA256: hex.EncodeToString(sum[:]),
		}},
	}
	signed, err := release.SignManifest(m, "r1", relPriv)
	if err != nil {
		t.Fatal(err)
	}
	rawM, _ := json.Marshal(signed)
	relDir := filepath.Join(defaultReleasesDir(dataDir), product, version)
	if err := os.MkdirAll(relDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(relDir, fname), payload, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(relDir, "manifest.json"), rawM, 0o640); err != nil {
		t.Fatal(err)
	}
	saved, err := st.CreateRelease(context.Background(), ReleaseRecord{
		Product: product, Version: version, Channel: m.Channel, ReleaseNotes: m.Notes,
		ReleasedAt: now, SignerKeyID: "r1", Verified: true,
		Manifest: rawM, Artifacts: m.Artifacts, StorageRelDir: product + "/" + version,
	}, "operator", owner.ID, owner.Email, now)
	if err != nil {
		t.Fatal(err)
	}
	return saved, payload, fname
}

func seedA6Installation(t *testing.T, st Store, authMgr *Authority, owner Operator, instIDStr string, now time.Time) identity.Identity {
	t.Helper()
	cust, err := st.CreateCustomer(context.Background(), CustomerInput{Name: "A6 Corp"}, owner.ID, owner.Email, now)
	if err != nil {
		t.Fatal(err)
	}
	rawCode := "CDX-A6000-00001-" + strings.ToUpper(instIDStr[len(instIDStr)-5:])
	codeHash := sha256HexString(rawCode)
	_, err = st.CreateActivationCode(context.Background(), ActivationCodeCreate{
		CustomerID: cust.ID, CodeHash: codeHash, CodePrefix: "CDX-A6000", Label: "a6",
		Seats: 50, Edition: "enterprise", Term: "perpetual", DurationMonths: 12,
		ExpiresAt: now.Add(24 * time.Hour), CreatedBy: owner.ID, ActorLabel: owner.Email,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := identity.Identity{
		ID:          instIDStr,
		PublicKey:   pub,
		PrivateKey:  priv,
		Fingerprint: identity.Fingerprint(pub),
	}
	req, err := SignActivationRequest(ActivationPayload{
		ActivationCode: rawCode,
		InstanceID:     id.ID,
		PublicKey:      id.Public().PublicKey,
		KeyFingerprint: id.Fingerprint,
		Platform:       "linux",
		ServerVersion:  "0.1.0",
		Timestamp:      now.Format(time.RFC3339),
	}, id.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	maintUntil := now.Add(365 * 24 * time.Hour)
	_, _, err = st.RedeemActivationCode(context.Background(), codeHash, req.ActivationPayload, "127.0.0.1", now, func(c ActivationCode) (IssuedLicense, error) {
		lf, raw, keyID, err := authMgr.SignLicenseV2(id.ID, id.Fingerprint, c.Seats, c.Edition, c.Term, 12, 12, now)
		if err != nil {
			return IssuedLicense{}, err
		}
		return IssuedLicense{
			InstallationID: id.ID, KeyID: keyID, FormatVersion: 2,
			Seats: lf.License.Seats, Edition: lf.License.Edition, Term: lf.License.Term,
			IssuedAt: lf.License.IssuedAt, ExpiresAt: lf.License.ExpiresAt,
			MaintenanceUntil: &maintUntil, SignedFile: raw, IssuedBy: owner.ID,
		}, nil
	})
	if err != nil {
		t.Fatalf("RedeemActivationCode: %v", err)
	}
	return id
}

func TestSlowLargeReleaseUploadAndDownloadExtendDeadlines(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	h.now = now
	box := h.box
	authMgr := h.authority
	relPub, relPriv, _ := ed25519.GenerateKey(rand.Reader)
	relKR, _ := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(relPub))
	dataDir := t.TempDir()

	updSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/apply" {
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "running",
				"run": updater.RunRecord{
					ID: "upd-slow-1", Product: release.ProductLicenseServer, FromVersion: "0.1.0", ToVersion: "0.9.0",
					Trigger: "upload", Status: "running", StartedAt: now,
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer updSrv.Close()

	h.handler = NewHandler(Options{
		Store:           st,
		Authority:       authMgr,
		Box:             box,
		DataDir:         dataDir,
		ReleaseKeys:     relKR,
		SessionTTL:      8 * time.Hour,
		LoginPolicy:     auth.DefaultLoginPolicy,
		LoginLimiter:    ratelimit.New(100, 300),
		DownloadLimiter: ratelimit.New(100, 300),
		Now:             func() time.Time { return now },
		UpdaterURL:      updSrv.URL,
		UpdaterToken:    "tok-a6-slow",
	})
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	ownerOp, err := st.GetOperatorByEmail(context.Background(), h.ownerEmail)
	if err != nil {
		t.Fatal(err)
	}
	instID := seedA6Installation(t, st, authMgr, ownerOp, "00000000-0000-0000-0000-00000000a601", now)

	// Configure very tight server ReadTimeout/WriteTimeout so unextended routes time out,
	// proving ResponseController deadline extension keeps slow transfer routes alive.
	srv := httptest.NewUnstartedServer(h.handler)
	srv.Config.ReadTimeout = 150 * time.Millisecond
	srv.Config.WriteTimeout = 150 * time.Millisecond
	srv.Config.ReadHeaderTimeout = 100 * time.Millisecond
	srv.Start()
	defer srv.Close()

	// 0. Normal API route still enforces short ReadTimeout (150ms) when body stalls.
	stallPR, stallPW := io.Pipe()
	go func() {
		_, _ = stallPW.Write([]byte(`{"email":`))
		time.Sleep(350 * time.Millisecond)
		_ = stallPW.Close()
	}()
	stallReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/auth/login", stallPR)
	stallReq.Header.Set("Content-Type", "application/json")
	stallResp, stallErr := http.DefaultClient.Do(stallReq)
	if stallErr == nil {
		b, _ := io.ReadAll(stallResp.Body)
		_ = stallResp.Body.Close()
		if stallResp.StatusCode == http.StatusOK {
			t.Fatalf("normal route unexpectedly succeeded past ReadTimeout: %d %s", stallResp.StatusCode, string(b))
		}
	}

	// 1. Slow upload to POST /v1/releases (pauses 250ms > 150ms ReadTimeout/WriteTimeout).
	payload := []byte("slow-upload-artifact-bytes-" + strings.Repeat("Z", 1024))
	fname := "cendoryx-0.5.0-linux-amd64.tar.gz"
	sum := sha256.Sum256(payload)
	m := release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       release.ProductCendoryx,
		Version:       "0.5.0",
		Channel:       release.ChannelStable,
		ReleasedAt:    now.Format(time.RFC3339),
		Artifacts: []release.ArtifactSpec{{
			OS: "linux", Arch: "amd64", Variant: "online", Kind: "tar.gz",
			Filename: fname, SizeBytes: int64(len(payload)), SHA256: hex.EncodeToString(sum[:]),
		}},
	}
	signed, _ := release.SignManifest(m, "r1", relPriv)
	rawM, _ := json.Marshal(signed)

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		mp, _ := mw.CreateFormFile("manifest", "manifest.json")
		_, _ = mp.Write(rawM)
		ap, _ := mw.CreateFormFile("artifact", fname)
		_, _ = ap.Write(payload[:512])
		time.Sleep(250 * time.Millisecond)
		_, _ = ap.Write(payload[512:])
		_ = mw.Close()
		_ = pw.Close()
	}()
	upReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/releases", pr)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.AddCookie(ownerCookie)
	upResp, err := http.DefaultClient.Do(upReq)
	if err != nil {
		t.Fatalf("slow release upload failed: %v", err)
	}
	upBody, _ := io.ReadAll(upResp.Body)
	_ = upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("slow release upload = %d %s, want 201", upResp.StatusCode, string(upBody))
	}
	var upOut struct {
		Release ReleaseRecord `json:"release"`
	}
	if err := json.Unmarshal(upBody, &upOut); err != nil {
		t.Fatal(err)
	}

	// 2. Slow download of /v1/releases/{id}/bundle, /artifacts/{filename}, and /v1/installations/releases/{id}/download.
	readSlowly := func(resp *http.Response, label string) []byte {
		t.Helper()
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s status = %d %s", label, resp.StatusCode, string(b))
		}
		head := make([]byte, 16)
		if _, err := io.ReadFull(resp.Body, head); err != nil {
			t.Fatalf("%s read head: %v", label, err)
		}
		time.Sleep(250 * time.Millisecond)
		rest, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("%s read rest after >WriteTimeout sleep: %v", label, err)
		}
		return append(head, rest...)
	}

	bundleReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/releases/"+upOut.Release.ID+"/bundle?target=linux-amd64", nil)
	bundleReq.AddCookie(ownerCookie)
	bundleResp, err := http.DefaultClient.Do(bundleReq)
	if err != nil {
		t.Fatalf("GET bundle: %v", err)
	}
	bundleBytes := readSlowly(bundleResp, "GET /v1/releases/{id}/bundle")
	if gz, gerr := gzip.NewReader(bytes.NewReader(bundleBytes)); gerr != nil {
		t.Fatalf("invalid gzip from slow bundle download: %v", gerr)
	} else {
		_ = gz.Close()
	}

	artReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/releases/"+upOut.Release.ID+"/artifacts/"+fname, nil)
	artReq.AddCookie(ownerCookie)
	artResp, err := http.DefaultClient.Do(artReq)
	if err != nil {
		t.Fatalf("GET artifact: %v", err)
	}
	artBytes := readSlowly(artResp, "GET /v1/releases/{id}/artifacts/{filename}")
	if !bytes.Equal(artBytes, payload) {
		t.Fatalf("slow artifact bytes mismatch")
	}

	dlSigned, err := SignInstallationReleasesRequest(InstallationReleasesPayload{
		InstanceID:     instID.ID,
		KeyFingerprint: instID.Fingerprint,
		Product:        release.ProductCendoryx,
		CurrentVersion: "0.1.0",
		Timestamp:      now.Format(time.RFC3339),
	}, instID.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	dlJSON, _ := json.Marshal(dlSigned)
	instDLResp, err := http.Post(srv.URL+"/v1/installations/releases/"+upOut.Release.ID+"/download", "application/json", bytes.NewReader(dlJSON))
	if err != nil {
		t.Fatalf("POST installation download: %v", err)
	}
	instDLBytes := readSlowly(instDLResp, "POST /v1/installations/releases/{id}/download")
	if gz, gerr := gzip.NewReader(bytes.NewReader(instDLBytes)); gerr != nil {
		t.Fatalf("invalid gzip from slow installation download: %v", gerr)
	} else {
		_ = gz.Close()
	}

	// 3. Slow upload to POST /v1/self-updates/upload succeeds.
	suPR, suPW := io.Pipe()
	suMW := multipart.NewWriter(suPW)
	go func() {
		fw, _ := suMW.CreateFormFile("bundle", "ls-0.9.0.tar.gz")
		_, _ = fw.Write([]byte("fake-bundle-head-"))
		time.Sleep(250 * time.Millisecond)
		_, _ = fw.Write([]byte("tail"))
		_ = suMW.Close()
		_ = suPW.Close()
	}()
	suReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/self-updates/upload", suPR)
	suReq.Header.Set("Content-Type", suMW.FormDataContentType())
	suReq.AddCookie(ownerCookie)
	suResp, err := http.DefaultClient.Do(suReq)
	if err != nil {
		t.Fatalf("slow self-update upload failed: %v", err)
	}
	_ = suResp.Body.Close()
	if suResp.StatusCode != http.StatusAccepted {
		t.Fatalf("slow self-update upload = %d, want 202", suResp.StatusCode)
	}

	// 4. Structured 413 payload_too_large and 400 incomplete_upload errors.
	bigManifest := bytes.Repeat([]byte("a"), int(maxManifestUploadBytes)+10)
	var bigBuf bytes.Buffer
	bigMW := multipart.NewWriter(&bigBuf)
	mp, _ := bigMW.CreateFormFile("manifest", "manifest.json")
	_, _ = mp.Write(bigManifest)
	_ = bigMW.Close()
	bigReq := httptest.NewRequest(http.MethodPost, "/v1/releases", &bigBuf)
	bigReq.Header.Set("Content-Type", bigMW.FormDataContentType())
	bigReq.AddCookie(ownerCookie)
	bigRec := httptest.NewRecorder()
	h.handler.ServeHTTP(bigRec, bigReq)
	if bigRec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(bigRec.Body.String(), `"payload_too_large"`) {
		t.Fatalf("oversize manifest = %d %s, want 413 payload_too_large", bigRec.Code, bigRec.Body.String())
	}

	// Verify writeUploadReadError maps *http.MaxBytesError -> 413 payload_too_large.
	maxRec := httptest.NewRecorder()
	limited := http.MaxBytesReader(maxRec, io.NopCloser(strings.NewReader("0123456789")), 4)
	_, maxReadErr := io.ReadAll(limited)
	writeUploadReadError(maxRec, maxReadErr, "fallback")
	if maxRec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(maxRec.Body.String(), `"payload_too_large"`) {
		t.Fatalf("MaxBytesError mapping = %d %s, want 413 payload_too_large", maxRec.Code, maxRec.Body.String())
	}

	// Truncated multipart body (no closing boundary -> io.ErrUnexpectedEOF).
	truncBody := "--cdxbound\r\nContent-Disposition: form-data; name=\"artifact\"; filename=\"a.bin\"\r\n\r\npartial-bytes"
	truncReq := httptest.NewRequest(http.MethodPost, "/v1/releases", strings.NewReader(truncBody))
	truncReq.Header.Set("Content-Type", "multipart/form-data; boundary=cdxbound")
	truncReq.AddCookie(ownerCookie)
	truncRec := httptest.NewRecorder()
	h.handler.ServeHTTP(truncRec, truncReq)
	if truncRec.Code != http.StatusBadRequest || !strings.Contains(truncRec.Body.String(), `"incomplete_upload"`) {
		t.Fatalf("truncated upload = %d %s, want 400 incomplete_upload", truncRec.Code, truncRec.Body.String())
	}
}

func TestInstallationClientHonorsProxyEnv(t *testing.T) {
	tr, ok := installationClient.Transport.(*http.Transport)
	if !ok || tr.Proxy == nil {
		t.Fatalf("installationClient.Transport must configure Proxy: http.ProxyFromEnvironment")
	}
	if reflect.ValueOf(tr.Proxy).Pointer() != reflect.ValueOf(http.ProxyFromEnvironment).Pointer() {
		t.Fatalf("installationClient.Transport.Proxy is not http.ProxyFromEnvironment")
	}
	if tr.TLSClientConfig != nil && tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatalf("installationClient.Transport must never disable TLS verification")
	}
	req, err := http.NewRequest(http.MethodGet, "https://license.example.test/v1/installations/releases", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Proxy(req); err != nil {
		t.Fatalf("tr.Proxy(req): %v", err)
	}
}

func TestDownloadBundleRejectsOversize(t *testing.T) {
	if defaultMaxReleaseBundleBytes != 1024<<20 || maxReleaseBundleBytes != 1024<<20 {
		t.Fatalf("defaultMaxReleaseBundleBytes = %d, maxReleaseBundleBytes = %d, want 1 GiB", defaultMaxReleaseBundleBytes, maxReleaseBundleBytes)
	}
	orig := maxReleaseBundleBytes
	maxReleaseBundleBytes = 1024
	t.Cleanup(func() { maxReleaseBundleBytes = orig })

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	id := identity.Identity{
		ID:          "00000000-0000-0000-0000-00000000a602",
		PublicKey:   pub,
		PrivateKey:  priv,
		Fingerprint: identity.Fingerprint(pub),
	}

	var serveSize atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := serveSize.Load()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(bytes.Repeat([]byte("B"), int(n)))
	}))
	defer srv.Close()

	now := time.Now().UTC()
	dst := filepath.Join(t.TempDir(), "bundle.tar.gz")

	// Exact limit (1024 bytes) succeeds.
	serveSize.Store(1024)
	if err := DownloadReleaseBundle(context.Background(), srv.URL, id, "rel-1", "0.1.0", dst, now); err != nil {
		t.Fatalf("exact limit download failed: %v", err)
	}
	if st, err := os.Stat(dst); err != nil || st.Size() != 1024 {
		t.Fatalf("expected 1024-byte downloaded file, got st=%v err=%v", st, err)
	}

	// Over limit (1025 bytes) fails and removes partial file.
	serveSize.Store(1025)
	err := DownloadReleaseBundle(context.Background(), srv.URL, id, "rel-1", "0.1.0", dst, now)
	if err == nil || !strings.Contains(err.Error(), "release bundle exceeds 1 GiB limit") {
		t.Fatalf("oversize download err = %v, want 'release bundle exceeds 1 GiB limit'", err)
	}
	if _, serr := os.Stat(dst); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("partial file %s must be removed on oversize, stat err = %v", dst, serr)
	}
}

func TestInstallationCannotListOrDownloadLicenseServerProduct(t *testing.T) {
	now := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	h.now = now
	box := h.box
	authMgr := h.authority
	relPub, relPriv, _ := ed25519.GenerateKey(rand.Reader)
	relKR, _ := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(relPub))
	dataDir := t.TempDir()

	h.handler = NewHandler(Options{
		Store:           st,
		Authority:       authMgr,
		Box:             box,
		DataDir:         dataDir,
		ReleaseKeys:     relKR,
		SessionTTL:      8 * time.Hour,
		LoginPolicy:     auth.DefaultLoginPolicy,
		LoginLimiter:    ratelimit.New(100, 300),
		DownloadLimiter: ratelimit.New(100, 300),
		Now:             func() time.Time { return now },
	})
	ownerOp, _ := st.GetOperatorByEmail(context.Background(), h.ownerEmail)
	instID := seedA6Installation(t, st, authMgr, ownerOp, "00000000-0000-0000-0000-00000000a603", now)

	relCdx, _, _ := seedA6ReleaseFixture(t, st, dataDir, ownerOp, relPriv, release.ProductCendoryx, "0.2.0", now)
	relLS, _, _ := seedA6ReleaseFixture(t, st, dataDir, ownerOp, relPriv, release.ProductLicenseServer, "0.2.0", now)

	srv := httptest.NewServer(h.handler)
	defer srv.Close()

	// Listing ProductLicenseServer is rejected 403 product_forbidden.
	listLSReq, _ := SignInstallationReleasesRequest(InstallationReleasesPayload{
		InstanceID: instID.ID, KeyFingerprint: instID.Fingerprint,
		Product: release.ProductLicenseServer, CurrentVersion: "0.1.0", Timestamp: now.Format(time.RFC3339),
	}, instID.PrivateKey)
	listLSBody, _ := json.Marshal(listLSReq)
	listLSResp, err := http.Post(srv.URL+"/v1/installations/releases", "application/json", bytes.NewReader(listLSBody))
	if err != nil {
		t.Fatal(err)
	}
	listLSRaw, _ := io.ReadAll(listLSResp.Body)
	_ = listLSResp.Body.Close()
	if listLSResp.StatusCode != http.StatusForbidden || !strings.Contains(string(listLSRaw), `"product_forbidden"`) {
		t.Fatalf("POST /v1/installations/releases (license-server) = %d %s, want 403 product_forbidden", listLSResp.StatusCode, string(listLSRaw))
	}

	// Listing ProductCendoryx returns only cendoryx releases.
	avail, err := FetchAvailableReleases(context.Background(), srv.URL, instID, release.ProductCendoryx, "0.1.0", now)
	if err != nil {
		t.Fatalf("FetchAvailableReleases: %v", err)
	}
	if len(avail.Releases) != 1 || avail.Releases[0].ID != relCdx.ID || avail.Releases[0].Product != release.ProductCendoryx {
		t.Fatalf("unexpected releases returned to installation: %+v", avail.Releases)
	}

	// Downloading a license-server release ID (even with req.Product == cendoryx) returns 403 product_forbidden.
	err = DownloadReleaseBundle(context.Background(), srv.URL, instID, relLS.ID, "0.1.0", filepath.Join(t.TempDir(), "ls.tar.gz"), now)
	if err == nil || !strings.Contains(err.Error(), "not available for installations") {
		t.Fatalf("download license-server release err = %v, want forbidden", err)
	}

	// Direct HTTP check confirms 403 product_forbidden for both relLS and req.Product=cendoryx-license-server.
	dlCdxPayload, _ := SignInstallationReleasesRequest(InstallationReleasesPayload{
		InstanceID: instID.ID, KeyFingerprint: instID.Fingerprint,
		Product: release.ProductCendoryx, CurrentVersion: "0.1.0", Timestamp: now.Format(time.RFC3339),
	}, instID.PrivateKey)
	dlCdxJSON, _ := json.Marshal(dlCdxPayload)
	respLS, err := http.Post(srv.URL+"/v1/installations/releases/"+url.PathEscape(relLS.ID)+"/download", "application/json", bytes.NewReader(dlCdxJSON))
	if err != nil {
		t.Fatal(err)
	}
	rawRespLS, _ := io.ReadAll(respLS.Body)
	_ = respLS.Body.Close()
	if respLS.StatusCode != http.StatusForbidden || !strings.Contains(string(rawRespLS), `"product_forbidden"`) {
		t.Fatalf("download relLS = %d %s, want 403 product_forbidden", respLS.StatusCode, string(rawRespLS))
	}
}

func TestBundleCacheReuseConcurrencyLimitAndRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	h.now = now
	box := h.box
	authMgr := h.authority
	relPub, relPriv, _ := ed25519.GenerateKey(rand.Reader)
	relKR, _ := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(relPub))
	dataDir := t.TempDir()

	h.handler = NewHandler(Options{
		Store:           st,
		Authority:       authMgr,
		Box:             box,
		DataDir:         dataDir,
		ReleaseKeys:     relKR,
		SessionTTL:      8 * time.Hour,
		LoginPolicy:     auth.DefaultLoginPolicy,
		LoginLimiter:    ratelimit.New(100, 300),
		DownloadLimiter: ratelimit.New(2, 1), // tight limit for rate-limit verification
		Now:             func() time.Time { return now },
	})
	viewerCookie := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)
	ownerOp, _ := st.GetOperatorByEmail(context.Background(), h.ownerEmail)
	instID := seedA6Installation(t, st, authMgr, ownerOp, "00000000-0000-0000-0000-00000000a604", now)
	rel, _, fname := seedA6ReleaseFixture(t, st, dataDir, ownerOp, relPriv, release.ProductCendoryx, "0.2.0", now)

	// 1. Verify bundle cache file path and cache reuse on GET /v1/releases/{id}/bundle.
	bundleRec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "/v1/releases/"+rel.ID+"/bundle?target=linux-amd64", nil)
	req1.RemoteAddr = "10.0.0.1:1234"
	req1.AddCookie(viewerCookie)
	h.handler.ServeHTTP(bundleRec1, req1)
	if bundleRec1.Code != http.StatusOK {
		t.Fatalf("first bundle GET = %d %s", bundleRec1.Code, bundleRec1.Body.String())
	}
	sum := sha256.Sum256(rel.Manifest)
	expectedCachePath := filepath.Join(defaultReleasesDir(dataDir), ".bundle-cache", release.ProductCendoryx, "0.2.0", "linux-amd64-"+hex.EncodeToString(sum[:])+".tar.gz")
	stInfo, err := os.Stat(expectedCachePath)
	if err != nil || stInfo.Size() == 0 {
		t.Fatalf("expected verified cache file at %s: err=%v", expectedCachePath, err)
	}
	// Remove source artifact; second request must succeed solely from verified cache!
	srcArtifact := filepath.Join(defaultReleasesDir(dataDir), release.ProductCendoryx, "0.2.0", fname)
	srcBackup, _ := os.ReadFile(srcArtifact)
	if err := os.Remove(srcArtifact); err != nil {
		t.Fatal(err)
	}
	bundleRec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/v1/releases/"+rel.ID+"/bundle?target=linux-amd64", nil)
	req2.RemoteAddr = "10.0.0.1:1235"
	req2.AddCookie(viewerCookie)
	h.handler.ServeHTTP(bundleRec2, req2)
	if bundleRec2.Code != http.StatusOK || !bytes.Equal(bundleRec1.Body.Bytes(), bundleRec2.Body.Bytes()) {
		t.Fatalf("cached bundle GET = %d, bytes equal=%v", bundleRec2.Code, bytes.Equal(bundleRec1.Body.Bytes(), bundleRec2.Body.Bytes()))
	}
	// 3rd request from same IP hits rate limiter -> 429 too_many_requests with Retry-After.
	bundleRec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodGet, "/v1/releases/"+rel.ID+"/bundle?target=linux-amd64", nil)
	req3.RemoteAddr = "10.0.0.1:1236"
	req3.AddCookie(viewerCookie)
	h.handler.ServeHTTP(bundleRec3, req3)
	if bundleRec3.Code != http.StatusTooManyRequests || bundleRec3.Header().Get("Retry-After") == "" {
		t.Fatalf("rate-limited bundle GET = %d %s Retry-After=%q, want 429", bundleRec3.Code, bundleRec3.Body.String(), bundleRec3.Header().Get("Retry-After"))
	}

	// Restore source artifact for artifact download rate-limit check (fresh IP 10.0.0.2).
	if err := os.WriteFile(srcArtifact, srcBackup, 0o640); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		artRec := httptest.NewRecorder()
		artReq := httptest.NewRequest(http.MethodGet, "/v1/releases/"+rel.ID+"/artifacts/"+fname, nil)
		artReq.RemoteAddr = "10.0.0.2:1234"
		artReq.AddCookie(viewerCookie)
		h.handler.ServeHTTP(artRec, artReq)
		want := http.StatusOK
		if i == 2 {
			want = http.StatusTooManyRequests
		}
		if artRec.Code != want {
			t.Fatalf("artifact request #%d = %d, want %d", i+1, artRec.Code, want)
		}
	}

	// Installation download rate limit: 2 allowed on IP3+Inst, 3rd on new IP4+same Inst hits per-instance limit 429.
	signedDL, _ := SignInstallationReleasesRequest(InstallationReleasesPayload{
		InstanceID: instID.ID, KeyFingerprint: instID.Fingerprint,
		Product: release.ProductCendoryx, CurrentVersion: "0.1.0", Timestamp: now.Format(time.RFC3339),
	}, instID.PrivateKey)
	signedDLJSON, _ := json.Marshal(signedDL)
	for i, ip := range []string{"10.0.0.3:1000", "10.0.0.3:1001", "10.0.0.4:1002"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/installations/releases/"+rel.ID+"/download", bytes.NewReader(signedDLJSON))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = ip
		h.handler.ServeHTTP(rec, req)
		want := http.StatusOK
		if i == 2 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("installation download #%d (ip=%s) = %d %s, want %d", i+1, ip, rec.Code, rec.Body.String(), want)
		}
	}

	// 2. Unit test bundleBuilder singleflight + global semaphore (max 2) + ctx.Done().
	bb := newBundleBuilder(2)
	var active atomic.Int32
	var maxActive atomic.Int32
	var totalCalls atomic.Int32
	gate := make(chan struct{})
	started := make(chan struct{}, 10)
	bb.buildFn = func(ctx context.Context, _ string, _ release.Manifest, _ []byte, w io.Writer) error {
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		totalCalls.Add(1)
		started <- struct{}{}
		select {
		case <-gate:
		case <-ctx.Done():
			active.Add(-1)
			return ctx.Err()
		}
		_, err := w.Write([]byte("cached-tarball-data"))
		active.Add(-1)
		return err
	}

	var parsedM release.Manifest
	_ = json.Unmarshal(rel.Manifest, &parsedM)
	storageRoot := t.TempDir()

	// 2a. Singleflight: 5 concurrent callers for SAME (rel.ID, "linux-amd64") -> buildFn runs once.
	var sfWG sync.WaitGroup
	sfErrs := make([]error, 5)
	for i := 0; i < 5; i++ {
		sfWG.Add(1)
		go func(idx int) {
			defer sfWG.Done()
			f, err := bb.ensureCached(context.Background(), storageRoot, rel, parsedM, "linux-amd64")
			if err == nil {
				_ = f.Close()
			}
			sfErrs[idx] = err
		}(i)
	}
	<-started
	time.Sleep(25 * time.Millisecond)
	close(gate)
	sfWG.Wait()
	for i, err := range sfErrs {
		if err != nil {
			t.Fatalf("singleflight caller %d err = %v", i, err)
		}
	}
	if got := totalCalls.Load(); got != 1 {
		t.Fatalf("singleflight build count = %d, want 1", got)
	}

	// 2b. Semaphore cap (2) across different targets + ctx.Done() while waiting on semaphore.
	active.Store(0)
	maxActive.Store(0)
	totalCalls.Store(0)
	gate2 := make(chan struct{})
	started2 := make(chan struct{}, 10)
	bb.buildFn = func(ctx context.Context, _ string, _ release.Manifest, _ []byte, w io.Writer) error {
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		totalCalls.Add(1)
		started2 <- struct{}{}
		select {
		case <-gate2:
		case <-ctx.Done():
			active.Add(-1)
			return ctx.Err()
		}
		_, err := w.Write([]byte("cached-tarball-data"))
		active.Add(-1)
		return err
	}

	targets := []string{"linux-amd64", "linux-arm64", "windows-x64", "docker-amd64"}
	storageRoot2 := t.TempDir()
	var semWG sync.WaitGroup
	for _, tgt := range targets {
		semWG.Add(1)
		go func(target string) {
			defer semWG.Done()
			f, err := bb.ensureCached(context.Background(), storageRoot2, rel, parsedM, target)
			if err != nil {
				t.Errorf("ensureCached(%s): %v", target, err)
				return
			}
			_ = f.Close()
		}(tgt)
	}
	<-started2
	<-started2
	time.Sleep(30 * time.Millisecond)
	if cur := active.Load(); cur != 2 {
		t.Fatalf("active concurrent builds = %d, want 2", cur)
	}
	// Cancel a 5th caller waiting on semaphore -> returns context.Canceled immediately.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := bb.ensureCached(cctx, storageRoot2, rel, parsedM, "docker-arm64"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled caller err = %v, want context.Canceled", err)
	}
	close(gate2)
	semWG.Wait()
	if got := maxActive.Load(); got != 2 {
		t.Fatalf("max concurrent builds = %d, want 2", got)
	}
}

func runStoreParitySelfUpdateReconciliation(t *testing.T, st Store, h *testHarness) {
	t.Helper()
	now := h.now
	box := h.box
	authMgr := h.authority
	dataDir := t.TempDir()
	relPub, relPriv, _ := ed25519.GenerateKey(rand.Reader)
	relKR, _ := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(relPub))

	var mu sync.Mutex
	var history []updater.RunRecord
	applyCount := 0

	updSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-reconcile" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/v1/health":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok", "version": "0.1.0", "product": release.ProductLicenseServer, "mode": "native", "busy": false,
			})
		case "/v1/history":
			_ = json.NewEncoder(w).Encode(map[string]any{"runs": history})
		case "/v1/apply":
			applyCount++
			var rec updater.RunRecord
			if applyCount == 1 {
				rec = updater.RunRecord{
					ID: "upd-apply-1", Product: release.ProductLicenseServer,
					FromVersion: "0.1.0", ToVersion: "0.2.0",
					Trigger: "manual", Status: "running", StartedAt: now,
				}
			} else {
				rec = updater.RunRecord{
					ID: "upd-upload-1", Product: release.ProductLicenseServer,
					FromVersion: "0.1.0", ToVersion: "0.3.0",
					Trigger: "upload", Status: "running", StartedAt: now.Add(time.Minute),
				}
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "running", "run": rec})
		default:
			http.NotFound(w, r)
		}
	}))
	defer updSrv.Close()

	makeOpts := func() Options {
		return Options{
			Store:           st,
			Authority:       authMgr,
			Box:             box,
			DataDir:         dataDir,
			ReleaseKeys:     relKR,
			SessionTTL:      8 * time.Hour,
			LoginPolicy:     auth.DefaultLoginPolicy,
			LoginLimiter:    ratelimit.New(100, 300),
			DownloadLimiter: ratelimit.New(100, 300),
			Now:             func() time.Time { return now },
			UpdaterURL:      updSrv.URL,
			UpdaterToken:    "tok-reconcile",
		}
	}

	h.handler = NewHandler(makeOpts())
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	ownerOp, _ := st.GetOperatorByEmail(context.Background(), h.ownerEmail)
	relLS, _, _ := seedA6ReleaseFixture(t, st, dataDir, ownerOp, relPriv, release.ProductLicenseServer, "0.2.0", now)

	// 1. Trigger manual self-update via /v1/self-updates/apply -> saves updater_run_id.
	applyRec := h.do(http.MethodPost, "/v1/self-updates/apply", map[string]string{"release_id": relLS.ID}, ownerCookie)
	if applyRec.Code != http.StatusAccepted {
		t.Fatalf("apply self-update = %d %s", applyRec.Code, applyRec.Body.String())
	}

	// 2. Trigger upload self-update via /v1/self-updates/upload -> saves updater_run_id + to_version.
	var upBuf bytes.Buffer
	upMW := multipart.NewWriter(&upBuf)
	fw, _ := upMW.CreateFormFile("bundle", "ls-0.3.0.tar.gz")
	_, _ = fw.Write([]byte("bundle-0.3.0"))
	_ = upMW.Close()
	upReq := httptest.NewRequest(http.MethodPost, "/v1/self-updates/upload", &upBuf)
	upReq.Header.Set("Content-Type", upMW.FormDataContentType())
	upReq.AddCookie(ownerCookie)
	upRec := httptest.NewRecorder()
	h.handler.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusAccepted {
		t.Fatalf("upload self-update = %d %s", upRec.Code, upRec.Body.String())
	}

	// Verify both DB rows stored updater_run_id and to_version while running.
	beforeRuns, err := st.ListUpdateRuns(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	byTrigger := map[string]UpdateRun{}
	for _, r := range beforeRuns {
		byTrigger[r.Trigger] = r
	}
	if byTrigger["manual"].UpdaterRunID != "upd-apply-1" || byTrigger["manual"].ToVersion != "0.2.0" {
		t.Fatalf("manual run correlation not saved: %+v", byTrigger["manual"])
	}
	if byTrigger["upload"].UpdaterRunID != "upd-upload-1" || byTrigger["upload"].ToVersion != "0.3.0" {
		t.Fatalf("upload run correlation not saved: %+v", byTrigger["upload"])
	}

	// Seed a fallback row without updater_run_id (matched by product|toVersion|trigger)
	// and a row matched by id fallback.
	idFallbackUUID := "00000000-0000-0000-0000-00000000a699"
	if _, err := st.InsertUpdateRun(context.Background(), UpdateRun{
		ID: idFallbackUUID, Product: release.ProductLicenseServer, FromVersion: "0.1.0", ToVersion: "0.2.5",
		Trigger: "manual", Status: "running", TriggeredBy: "ops", StartedAt: now.Add(2 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	schedRun, err := st.InsertUpdateRun(context.Background(), UpdateRun{
		Product: release.ProductLicenseServer, FromVersion: "0.1.0", ToVersion: "0.4.0",
		Trigger: "scheduled", Status: "running", TriggeredBy: "scheduler", StartedAt: now.Add(3 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 3. Simulate restart: fresh handler with same store, updater /v1/history now reports terminal states.
	fin1 := now.Add(20 * time.Second)
	fin2 := now.Add(90 * time.Second)
	fin3 := now.Add(140 * time.Second)
	fin4 := now.Add(200 * time.Second)
	mu.Lock()
	history = []updater.RunRecord{
		{
			ID: "upd-apply-1", Product: release.ProductLicenseServer, FromVersion: "0.1.0", ToVersion: "0.2.0",
			Trigger: "manual", Status: "succeeded", BackupFile: "/var/backups/ls-0.1.0.tar.gz",
			StartedAt: now, FinishedAt: &fin1,
		},
		{
			ID: "upd-upload-1", Product: release.ProductLicenseServer, FromVersion: "0.1.0", ToVersion: "0.3.0",
			Trigger: "upload", Status: "rolled_back", BackupFile: "/var/backups/ls-0.1.0-up.tar.gz",
			ErrorMessage: "health check failed", StartedAt: now.Add(time.Minute), FinishedAt: &fin2,
		},
		{
			ID: idFallbackUUID, Product: release.ProductLicenseServer, FromVersion: "0.1.0", ToVersion: "0.2.5",
			Trigger: "manual", Status: "failed", ErrorMessage: "disk full",
			StartedAt: now.Add(2 * time.Minute), FinishedAt: &fin3,
		},
		{
			ID: "upd-sched-disk-99", Product: release.ProductLicenseServer, FromVersion: "0.1.0", ToVersion: "0.4.0",
			Trigger: "scheduled", Status: "rolled_back", ErrorMessage: "migration failed",
			StartedAt: now.Add(3*time.Minute + 5*time.Second), FinishedAt: &fin4,
		},
	}
	mu.Unlock()

	h.handler = NewHandler(makeOpts())

	// First test GET /v1/self-updates reconciles and returns synchronized history.
	getRec := h.do(http.MethodGet, "/v1/self-updates", nil, ownerCookie)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/self-updates = %d %s", getRec.Code, getRec.Body.String())
	}

	afterRuns, err := st.ListUpdateRuns(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]UpdateRun{}
	for _, r := range afterRuns {
		byID[r.ID] = r
	}
	rManual := byID[byTrigger["manual"].ID]
	if rManual.Status != "succeeded" || rManual.BackupPath != "/var/backups/ls-0.1.0.tar.gz" || rManual.FinishedAt == nil {
		t.Fatalf("manual run not reconciled: %+v", rManual)
	}
	rUpload := byID[byTrigger["upload"].ID]
	if rUpload.Status != "rolled_back" || rUpload.RollbackReason != "health check failed" || rUpload.ToVersion != "0.3.0" || rUpload.FinishedAt == nil {
		t.Fatalf("upload run not reconciled: %+v", rUpload)
	}
	rIDFallback := byID[idFallbackUUID]
	if rIDFallback.Status != "failed" || rIDFallback.ErrorMessage != "disk full" || rIDFallback.FinishedAt == nil {
		t.Fatalf("id-fallback run not reconciled: %+v", rIDFallback)
	}
	rSched := byID[schedRun.ID]
	if rSched.Status != "rolled_back" || rSched.UpdaterRunID != "upd-sched-disk-99" || rSched.RollbackReason != "migration failed" || rSched.FinishedAt == nil {
		t.Fatalf("scheduled fallback run not reconciled: %+v", rSched)
	}

	// 4. Also verify reconcileSelfUpdateRuns helper directly (startup/periodic path).
	directRun, err := st.InsertUpdateRun(context.Background(), UpdateRun{
		Product: release.ProductLicenseServer, FromVersion: "0.2.0", ToVersion: "0.5.0",
		Trigger: "manual", Status: "running", UpdaterRunID: "upd-direct-1", StartedAt: now.Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	fin5 := now.Add(6 * time.Minute)
	mu.Lock()
	history = append(history, updater.RunRecord{
		ID: "upd-direct-1", Product: release.ProductLicenseServer, FromVersion: "0.2.0", ToVersion: "0.5.0",
		Trigger: "manual", Status: "succeeded", BackupFile: "/var/backups/ls-0.2.0.tar.gz",
		StartedAt: now.Add(5 * time.Minute), FinishedAt: &fin5,
	})
	mu.Unlock()
	reconcileSelfUpdateRuns(context.Background(), makeOpts(), updater.NewClient(updSrv.URL, "tok-reconcile"), nil)

	afterDirect, _ := st.ListUpdateRuns(context.Background(), 30)
	var gotDirect UpdateRun
	for _, r := range afterDirect {
		if r.ID == directRun.ID {
			gotDirect = r
		}
	}
	if gotDirect.Status != "succeeded" || gotDirect.BackupPath != "/var/backups/ls-0.2.0.tar.gz" || gotDirect.FinishedAt == nil {
		t.Fatalf("startup/periodic reconcileSelfUpdateRuns did not persist terminal state: %+v", gotDirect)
	}
}

func TestMemStoreSelfUpdateReconcilesTerminalStatusAcrossRestart(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	runStoreParitySelfUpdateReconciliation(t, st, h)
}
