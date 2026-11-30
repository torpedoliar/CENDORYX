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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

func TestInstallationReleasesSignedEntitlementAndDownload(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	maintUntil := now.Add(30 * 24 * time.Hour)

	st := NewMemStore()
	mk, _ := secretbox.NewKey()
	box, _ := secretbox.New(mk)
	dataDir := t.TempDir()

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

	// Setup dummy updater server for self-update route test.
	updSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ls-upd-token-12345" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok", "version": "0.1.0", "product": "cendoryx-license-server", "mode": "native", "busy": false,
			})
			return
		}
		if r.URL.Path == "/v1/apply" {
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "running",
				"run": updater.RunRecord{
					ID: "upd-ls-1", Product: release.ProductLicenseServer, FromVersion: "0.1.0", ToVersion: "0.2.0",
					Trigger: "manual", Status: "running", StartedAt: now,
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer updSrv.Close()

	h := NewHandler(Options{
		Store:        st,
		Authority:    authMgr,
		Box:          box,
		DataDir:      dataDir,
		ReleaseKeys:  relKR,
		SessionTTL:   8 * time.Hour,
		LoginPolicy:  auth.DefaultLoginPolicy,
		LoginLimiter: ratelimit.New(50, 120),
		Now:          func() time.Time { return now },
		UpdaterURL:   updSrv.URL,
		UpdaterToken: "ls-upd-token-12345",
	})

	// Bootstrap owner & register customer/installation.
	totpSec, _ := auth.NewTOTPSecret()
	sealedTOTP, _ := box.Seal([]byte(totpSec), operatorTOTPLabel("owner@vendor.example"))
	hash, _ := auth.HashPassword("owner-password-1234")
	ownerOp, err := st.CreateOperator(context.Background(), OperatorCreate{
		Email: "owner@vendor.example", DisplayName: "Owner", Role: RoleOwner,
		PasswordHash: hash, TOTPSecretSealed: sealedTOTP,
	}, now)
	if err != nil {
		t.Fatal(err)
	}

	cust, err := st.CreateCustomer(context.Background(), CustomerInput{Name: "Acme Corp"}, ownerOp.ID, ownerOp.Email, now)
	if err != nil {
		t.Fatal(err)
	}
	codeHash := sha256HexString("CDX-AAAAA-BBBBB-CCCCC")
	_, err = st.CreateActivationCode(context.Background(), ActivationCodeCreate{
		CustomerID: cust.ID, CodeHash: codeHash, CodePrefix: "CDX-AAAAA", Label: "prod",
		Seats: 50, Edition: "professional", Term: "perpetual", DurationMonths: 1,
		ExpiresAt: now.Add(24 * time.Hour), CreatedBy: ownerOp.ID, ActorLabel: ownerOp.Email,
	}, now)
	if err != nil {
		t.Fatal(err)
	}

	instPub, instPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	instID := identity.Identity{
		ID:          "00000000-0000-0000-0000-000000000066",
		PublicKey:   instPub,
		PrivateKey:  instPriv,
		Fingerprint: identity.Fingerprint(instPub),
	}
	actReq, err := SignActivationRequest(ActivationPayload{
		ActivationCode: "CDX-AAAAA-BBBBB-CCCCC",
		InstanceID:     instID.ID,
		PublicKey:      instID.Public().PublicKey,
		KeyFingerprint: instID.Fingerprint,
		Platform:       "linux",
		ServerVersion:  "0.1.0",
		Timestamp:      now.Format(time.RFC3339),
	}, instID.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	_, issuedLic, err := st.RedeemActivationCode(context.Background(), codeHash, actReq.ActivationPayload, "127.0.0.1", now, func(c ActivationCode) (IssuedLicense, error) {
		lf, raw, keyID, err := authMgr.SignLicenseV2(instID.ID, instID.Fingerprint, c.Seats, c.Edition, c.Term, 1, 1, now)
		if err != nil {
			return IssuedLicense{}, err
		}
		return IssuedLicense{
			InstallationID: instID.ID, KeyID: keyID, FormatVersion: 2,
			Seats: lf.License.Seats, Edition: lf.License.Edition, Term: lf.License.Term,
			IssuedAt: lf.License.IssuedAt, ExpiresAt: lf.License.ExpiresAt,
			MaintenanceUntil: &maintUntil, SignedFile: raw, IssuedBy: ownerOp.ID,
		}, nil
	})
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}
	_ = issuedLic

	// Store two cendoryx releases: 0.2.0 (before maintenance_until) and 0.3.0 (past maintenance_until), plus one cendoryx-license-server 0.2.0 release.
	seedRelease := func(product, version string, relAt time.Time) ReleaseRecord {
		payload := []byte("binary-payload-for-" + product + "-" + version)
		fname := product + "-" + version + "-amd64.bin"
		sum := sha256.Sum256(payload)
		m := release.Manifest{
			FormatVersion: release.FormatVersion,
			Product:       product,
			Version:       version,
			Channel:       release.ChannelStable,
			ReleasedAt:    relAt.UTC().Format(time.RFC3339),
			Notes:         "notes " + version,
			Artifacts: []release.ArtifactSpec{{
				OS: "linux", Arch: "amd64", Variant: "binary", Kind: "binary",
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
		_ = os.WriteFile(filepath.Join(relDir, "manifest.json"), rawM, 0o640)
		saved, err := st.CreateRelease(context.Background(), ReleaseRecord{
			Product: product, Version: version, Channel: m.Channel, ReleaseNotes: m.Notes,
			ReleasedAt: relAt, SignerKeyID: "r1", Verified: true,
			Manifest: rawM, Artifacts: m.Artifacts, StorageRelDir: product + "/" + version,
		}, "operator", ownerOp.ID, ownerOp.Email, now)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}

	relOK := seedRelease(release.ProductCendoryx, "0.2.0", maintUntil.Add(-2*time.Hour))
	relPast := seedRelease(release.ProductCendoryx, "0.3.0", maintUntil.Add(24*time.Hour))
	relLS := seedRelease(release.ProductLicenseServer, "0.2.0", now)

	// Start httptest server to exercise client.go FetchAvailableReleases & DownloadReleaseBundle.
	srv := httptest.NewServer(h)
	defer srv.Close()

	avail, err := FetchAvailableReleases(context.Background(), srv.URL, instID, release.ProductCendoryx, "0.1.0", now)
	if err != nil {
		t.Fatalf("FetchAvailableReleases: %v", err)
	}
	if len(avail.Releases) != 2 {
		t.Fatalf("got %d releases, want 2", len(avail.Releases))
	}
	// Sorted newest first: 0.3.0 (ineligible) then 0.2.0 (eligible).
	if avail.Releases[0].Version != "0.3.0" || avail.Releases[0].Eligible {
		t.Fatalf("0.3.0 should be ineligible past maintenance_until: %+v", avail.Releases[0])
	}
	if avail.Releases[1].Version != "0.2.0" || !avail.Releases[1].Eligible {
		t.Fatalf("0.2.0 should be eligible: %+v", avail.Releases[1])
	}

	// Downloading 0.3.0 must fail 403 entitlement_denied.
	dstDenied := filepath.Join(t.TempDir(), "denied.tar.gz")
	if err := DownloadReleaseBundle(context.Background(), srv.URL, instID, relPast.ID, "0.1.0", dstDenied, now); err == nil {
		t.Fatal("expected download of 0.3.0 past maintenance_until to be rejected")
	}

	// Downloading 0.2.0 produces a verified .tar.gz bundle containing manifest.json + binary.
	dstOK := filepath.Join(t.TempDir(), "ok.tar.gz")
	if err := DownloadReleaseBundle(context.Background(), srv.URL, instID, relOK.ID, "0.1.0", dstOK, now); err != nil {
		t.Fatalf("DownloadReleaseBundle(0.2.0): %v", err)
	}
	f, err := os.Open(dstOK)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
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
	if !entries["manifest.json"] || !entries["cendoryx-0.2.0-amd64.bin"] {
		t.Fatalf("bundle entries missing expected files: %+v", entries)
	}

	// Exercise License Server self-update routes as authenticated owner.
	cookie := loginOperatorForTest(t, h, ownerOp.Email, "owner-password-1234", totpSec, now)
	getRec := doHTTPTest(h, http.MethodGet, "/v1/self-updates", nil, cookie)
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), `"version":"0.2.0"`) {
		t.Fatalf("GET /v1/self-updates = %d %s", getRec.Code, getRec.Body.String())
	}

	applyRec := doHTTPTest(h, http.MethodPost, "/v1/self-updates/apply", map[string]string{"release_id": relLS.ID}, cookie)
	if applyRec.Code != http.StatusAccepted {
		t.Fatalf("POST /v1/self-updates/apply = %d %s", applyRec.Code, applyRec.Body.String())
	}
	_ = buildinfo.Current()
}

func TestYankPinAndStageReleaseSkipsDockerArchive(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	maintUntil := now.Add(90 * 24 * time.Hour)

	st := NewMemStore()
	mk, _ := secretbox.NewKey()
	box, _ := secretbox.New(mk)
	dataDir := t.TempDir()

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
	h := NewHandler(Options{
		Store:        st,
		Authority:    authMgr,
		Box:          box,
		DataDir:      dataDir,
		ReleaseKeys:  relKR,
		SessionTTL:   8 * time.Hour,
		LoginPolicy:  auth.DefaultLoginPolicy,
		LoginLimiter: ratelimit.New(50, 120),
		Now:          func() time.Time { return now },
	})

	totpSec, _ := auth.NewTOTPSecret()
	sealedTOTP, _ := box.Seal([]byte(totpSec), operatorTOTPLabel("owner@vendor.example"))
	hash, _ := auth.HashPassword("owner-password-1234")
	ownerOp, err := st.CreateOperator(context.Background(), OperatorCreate{
		Email: "owner@vendor.example", DisplayName: "Owner", Role: RoleOwner,
		PasswordHash: hash, TOTPSecretSealed: sealedTOTP,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginOperatorForTest(t, h, ownerOp.Email, "owner-password-1234", totpSec, now)

	cust, err := st.CreateCustomer(context.Background(), CustomerInput{Name: "Fleet Corp"}, ownerOp.ID, ownerOp.Email, now)
	if err != nil {
		t.Fatal(err)
	}
	codeHash := sha256HexString("CDX-PIN00-YANK0-00001")
	_, err = st.CreateActivationCode(context.Background(), ActivationCodeCreate{
		CustomerID: cust.ID, CodeHash: codeHash, CodePrefix: "CDX-PIN00", Label: "prod",
		Seats: 25, Edition: "enterprise", Term: "perpetual", DurationMonths: 12,
		ExpiresAt: now.Add(24 * time.Hour), CreatedBy: ownerOp.ID, ActorLabel: ownerOp.Email,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	instPub, instPriv, _ := ed25519.GenerateKey(rand.Reader)
	instID := identity.Identity{
		ID:          "00000000-0000-0000-0000-000000000077",
		PublicKey:   instPub,
		PrivateKey:  instPriv,
		Fingerprint: identity.Fingerprint(instPub),
	}
	_, _, err = st.RedeemActivationCode(context.Background(), codeHash, ActivationPayload{
		ActivationCode: "CDX-PIN00-YANK0-00001",
		InstanceID:     instID.ID,
		PublicKey:      instID.Public().PublicKey,
		KeyFingerprint: instID.Fingerprint,
		Platform:       "linux",
		ServerVersion:  "0.1.0",
		Timestamp:      now.Format(time.RFC3339),
	}, "127.0.0.1", now, func(c ActivationCode) (IssuedLicense, error) {
		lf, raw, keyID, err := authMgr.SignLicenseV2(instID.ID, instID.Fingerprint, c.Seats, c.Edition, c.Term, 1, 3, now)
		if err != nil {
			return IssuedLicense{}, err
		}
		return IssuedLicense{
			InstallationID: instID.ID, KeyID: keyID, FormatVersion: 2,
			Seats: lf.License.Seats, Edition: lf.License.Edition, Term: lf.License.Term,
			IssuedAt: lf.License.IssuedAt, ExpiresAt: lf.License.ExpiresAt,
			MaintenanceUntil: &maintUntil, SignedFile: raw, IssuedBy: ownerOp.ID,
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	seedWithDocker := func(version string) ReleaseRecord {
		relDir := filepath.Join(defaultReleasesDir(dataDir), release.ProductCendoryx, version)
		if err := os.MkdirAll(relDir, 0o750); err != nil {
			t.Fatal(err)
		}
		binName := "cendoryx-" + version + "-amd64.bin"
		binPayload := []byte("linux-payload-" + version)
		binSum := sha256.Sum256(binPayload)
		ociName := "cendoryx-" + version + "-docker-amd64.tar"
		ociPayload := []byte("docker-oci-archive-" + version)
		ociSum := sha256.Sum256(ociPayload)
		_ = os.WriteFile(filepath.Join(relDir, binName), binPayload, 0o640)
		_ = os.WriteFile(filepath.Join(relDir, ociName), ociPayload, 0o640)

		m, err := release.SignManifest(release.Manifest{
			FormatVersion: release.FormatVersion,
			Product:       release.ProductCendoryx,
			Version:       version,
			Channel:       release.ChannelStable,
			ReleasedAt:    now.Format(time.RFC3339),
			Artifacts: []release.ArtifactSpec{
				{OS: "linux", Arch: "amd64", Kind: "binary", Filename: binName, SizeBytes: int64(len(binPayload)), SHA256: hex.EncodeToString(binSum[:])},
				{OS: "linux", Arch: "amd64", Kind: "docker-archive", Filename: ociName, Digest: "sha256:" + hex.EncodeToString(ociSum[:]), SizeBytes: int64(len(ociPayload)), SHA256: hex.EncodeToString(ociSum[:])},
			},
		}, "r1", relPriv)
		if err != nil {
			t.Fatal(err)
		}
		rawM, _ := json.Marshal(m)
		saved, err := st.CreateRelease(context.Background(), ReleaseRecord{
			Product: release.ProductCendoryx, Version: version, Channel: m.Channel,
			ReleasedAt: now, SignerKeyID: "r1", Verified: true,
			Manifest: rawM, Artifacts: m.Artifacts, StorageRelDir: release.ProductCendoryx + "/" + version,
		}, "operator", ownerOp.ID, ownerOp.Email, now)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}

	rel020 := seedWithDocker("0.2.0")
	rel030 := seedWithDocker("0.3.0")

	srv := httptest.NewServer(h)
	defer srv.Close()

	// 1. stageReleaseTarGz (and online download) skips docker-archive artifacts.
	dst020 := filepath.Join(t.TempDir(), "020.tar.gz")
	if err := DownloadReleaseBundle(context.Background(), srv.URL, instID, rel020.ID, "0.1.0", dst020, now); err != nil {
		t.Fatalf("download 0.2.0: %v", err)
	}
	f020, err := os.Open(dst020)
	if err != nil {
		t.Fatal(err)
	}
	defer f020.Close()
	gz020, err := gzip.NewReader(f020)
	if err != nil {
		t.Fatal(err)
	}
	defer gz020.Close()
	tr020 := tar.NewReader(gz020)
	seen020 := map[string]bool{}
	for {
		hdr, err := tr020.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		seen020[hdr.Name] = true
	}
	if !seen020["manifest.json"] || !seen020["cendoryx-0.2.0-amd64.bin"] || seen020["cendoryx-0.2.0-docker-amd64.tar"] {
		t.Fatalf("stageReleaseTarGz unexpected entries: %+v", seen020)
	}

	// 2. Yank rel030 -> removed from POST /v1/installations/releases and download returns 403 release_yanked.
	yankRec := doHTTPTest(h, http.MethodPost, "/v1/releases/"+rel030.ID+"/yank", map[string]string{"reason": "critical regression"}, cookie)
	if yankRec.Code != http.StatusOK {
		t.Fatalf("yank = %d %s", yankRec.Code, yankRec.Body.String())
	}
	avail, err := FetchAvailableReleases(context.Background(), srv.URL, instID, release.ProductCendoryx, "0.1.0", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(avail.Releases) != 1 || avail.Releases[0].Version != "0.2.0" {
		t.Fatalf("yanked release still visible in catalog: %+v", avail.Releases)
	}
	signedDLReq, _ := SignInstallationReleasesRequest(InstallationReleasesPayload{
		InstanceID: instID.ID, KeyFingerprint: instID.Fingerprint, Product: release.ProductCendoryx,
		CurrentVersion: "0.1.0", Timestamp: now.Format(time.RFC3339),
	}, instPriv)
	dlYanked := doHTTPTest(h, http.MethodPost, "/v1/installations/releases/"+rel030.ID+"/download", signedDLReq, nil)
	if dlYanked.Code != http.StatusForbidden || !strings.Contains(dlYanked.Body.String(), `"release_yanked"`) {
		t.Fatalf("download yanked = %d %s, want 403 release_yanked", dlYanked.Code, dlYanked.Body.String())
	}

	// Unyank restores visibility.
	unyankRec := doHTTPTest(h, http.MethodPost, "/v1/releases/"+rel030.ID+"/unyank", map[string]any{}, cookie)
	if unyankRec.Code != http.StatusOK {
		t.Fatalf("unyank = %d %s", unyankRec.Code, unyankRec.Body.String())
	}

	// 3. Pin installation to 0.2.0: invalid semver rejected 400; 0.3.0 becomes Eligible=false ("pinned to v0.2.0") & download 403 pinned; 0.2.0 stays allowed.
	badPin := doHTTPTest(h, http.MethodPut, "/v1/installations/"+instID.ID+"/pin", map[string]string{"version": "not-semver"}, cookie)
	if badPin.Code != http.StatusBadRequest {
		t.Fatalf("invalid pin = %d, want 400", badPin.Code)
	}
	okPin := doHTTPTest(h, http.MethodPut, "/v1/installations/"+instID.ID+"/pin", map[string]string{"version": "0.2.0"}, cookie)
	if okPin.Code != http.StatusOK {
		t.Fatalf("pin = %d %s", okPin.Code, okPin.Body.String())
	}
	availPinned, err := FetchAvailableReleases(context.Background(), srv.URL, instID, release.ProductCendoryx, "0.1.0", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(availPinned.Releases) != 2 {
		t.Fatalf("got %d releases, want 2", len(availPinned.Releases))
	}
	if availPinned.Releases[0].Version != "0.3.0" || availPinned.Releases[0].Eligible || availPinned.Releases[0].IneligibleReason != "pinned to v0.2.0" {
		t.Fatalf("0.3.0 should be blocked by pin: %+v", availPinned.Releases[0])
	}
	if availPinned.Releases[1].Version != "0.2.0" || !availPinned.Releases[1].Eligible {
		t.Fatalf("0.2.0 should remain eligible <= pin: %+v", availPinned.Releases[1])
	}
	dlPinned := doHTTPTest(h, http.MethodPost, "/v1/installations/releases/"+rel030.ID+"/download", signedDLReq, nil)
	if dlPinned.Code != http.StatusForbidden || !strings.Contains(dlPinned.Body.String(), `"pinned"`) {
		t.Fatalf("download above pin = %d %s, want 403 pinned", dlPinned.Code, dlPinned.Body.String())
	}

	// Unpin restores access to 0.3.0.
	unpin := doHTTPTest(h, http.MethodPut, "/v1/installations/"+instID.ID+"/pin", map[string]string{"version": ""}, cookie)
	if unpin.Code != http.StatusOK {
		t.Fatalf("unpin = %d %s", unpin.Code, unpin.Body.String())
	}
	availUnpinned, err := FetchAvailableReleases(context.Background(), srv.URL, instID, release.ProductCendoryx, "0.1.0", now)
	if err != nil {
		t.Fatal(err)
	}
	if !availUnpinned.Releases[0].Eligible {
		t.Fatalf("0.3.0 should be eligible after unpin: %+v", availUnpinned.Releases[0])
	}
	dlUnpinned := doHTTPTest(h, http.MethodPost, "/v1/installations/releases/"+rel030.ID+"/download", signedDLReq, nil)
	if dlUnpinned.Code != http.StatusOK {
		t.Fatalf("download 0.3.0 after unpin = %d %s", dlUnpinned.Code, dlUnpinned.Body.String())
	}
}

func loginOperatorForTest(t *testing.T, h http.Handler, email, password, totpSecret string, at time.Time) *http.Cookie {
	t.Helper()
	code, err := auth.TOTPCode(totpSecret, uint64(at.Unix()/30))
	if err != nil {
		t.Fatal(err)
	}
	rec := doHTTPTest(h, http.MethodPost, "/v1/auth/login", map[string]string{
		"email": email, "password": password, "totp_code": code,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", rec.Code, rec.Body.String())
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == SessionCookie {
			return c
		}
	}
	t.Fatal("missing session cookie")
	return nil
}

func doHTTPTest(h http.Handler, method, path string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
