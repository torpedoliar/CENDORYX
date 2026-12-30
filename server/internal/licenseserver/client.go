package licenseserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

// ServerURL accepts HTTPS origins and loopback HTTP for local development.
func ServerURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return "", errors.New("license server URL must be an HTTPS origin")
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (strings.EqualFold(u.Hostname(), "localhost") || ip.IsLoopback())) {
		return "", errors.New("license server URL must use HTTPS (except loopback)")
	}
	return u.Scheme + "://" + u.Host, nil
}

var installationClient = &http.Client{
	Timeout:       15 * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		Proxy:             http.ProxyFromEnvironment,
		DialContext:       (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		ForceAttemptHTTP2: true,
		IdleConnTimeout:   90 * time.Second,
	},
}

const defaultMaxReleaseBundleBytes int64 = 1024 << 20 // 1 GiB

var maxReleaseBundleBytes = defaultMaxReleaseBundleBytes

func installationPost(ctx context.Context, server, path string, in, out any, want int) error {
	return installationPostWithHeaders(ctx, server, path, in, out, want, nil)
}

// ServerHTTPError is an unexpected HTTP status from the License Server.
type ServerHTTPError struct {
	Code       int
	StatusCode string
	Reason     string
}

func (e *ServerHTTPError) Error() string {
	if e.StatusCode != "" {
		return fmt.Sprintf("license server returned HTTP %d (%s)", e.Code, e.StatusCode)
	}
	return fmt.Sprintf("license server returned HTTP %d", e.Code)
}

func installationPostWithHeaders(ctx context.Context, server, path string, in, out any, want int, headers map[string]string) error {
	base, err := ServerURL(server)
	if err != nil {
		return err
	}
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := installationClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		he := &ServerHTTPError{Code: resp.StatusCode}
		if raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<10)); rerr == nil && len(raw) > 0 {
			var body struct {
				Status string `json:"status"`
				Reason string `json:"reason"`
			}
			if json.Unmarshal(raw, &body) == nil {
				he.StatusCode = strings.TrimSpace(body.Status)
				he.Reason = strings.TrimSpace(body.Reason)
			}
		}
		return he
	}
	const max = 128 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil || len(raw) > max {
		return errors.New("could not read license server response")
	}
	return json.Unmarshal(raw, out)
}

// Activate redeems one code and returns an installation-bound license from a trusted key.
func Activate(ctx context.Context, server, code string, id identity.Identity, version string, now time.Time, ring license.KeyRing) (license.File, error) {
	if len(id.PrivateKey) != ed25519.PrivateKeySize || ring.Len() == 0 || strings.TrimSpace(code) == "" || len(code) > 256 {
		return license.File{}, errors.New("activation requires a signing key, trusted authority and valid activation code")
	}
	req, err := SignActivationRequest(ActivationPayload{
		ActivationCode: strings.TrimSpace(code), InstanceID: id.ID, PublicKey: id.Public().PublicKey,
		KeyFingerprint: id.Fingerprint, Platform: runtime.GOOS, ServerVersion: version, Timestamp: now.UTC().Format(time.RFC3339),
	}, id.PrivateKey)
	if err != nil {
		return license.File{}, err
	}
	var out struct {
		License json.RawMessage `json:"license"`
	}
	if err := installationPost(ctx, server, "/v1/installations/activate", req, &out, http.StatusCreated); err != nil {
		return license.File{}, err
	}
	f, err := VerifiedFile(out.License, id, ring)
	if err == nil && f.License.FormatVersion != 2 {
		return license.File{}, errors.New("online activation must return a v2 license")
	}
	return f, err
}

// FetchAuthorityInfo reads the authority's public trust fingerprint. It is informational:
// callers must compare the fingerprint through a trusted channel and verify the active key
// against their own embedded ring before trusting anything the server says.
func FetchAuthorityInfo(ctx context.Context, server string) (AuthorityTrustInfo, error) {
	base, err := ServerURL(server)
	if err != nil {
		return AuthorityTrustInfo{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/authority/info", nil)
	if err != nil {
		return AuthorityTrustInfo{}, err
	}
	resp, err := installationClient.Do(req)
	if err != nil {
		return AuthorityTrustInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return AuthorityTrustInfo{}, fmt.Errorf("license server returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10+1))
	if err != nil || len(raw) > 64<<10 {
		return AuthorityTrustInfo{}, errors.New("could not read authority info")
	}
	var info AuthorityTrustInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return AuthorityTrustInfo{}, err
	}
	return info, nil
}

// ErrAuthorityFingerprintMismatch rejects a server whose public fingerprint was not the one
// an admin confirmed out of band.
var ErrAuthorityFingerprintMismatch = errors.New("authority fingerprint does not match the confirmed fingerprint")

// ErrUntrustedAuthority rejects an authority that the built-in keyring does not already trust.
var ErrUntrustedAuthority = errors.New("authority is not trusted by the built-in roots; use an official package that embeds this authority's public key")

// TrustAuthorityInfoRing verifies that the authority's active public key is already present in ring.
func TrustAuthorityInfoRing(info AuthorityTrustInfo, ring license.KeyRing) error {
	if ring.Len() == 0 {
		return ErrUntrustedAuthority
	}
	active, ok := ring.Lookup(info.ActiveKeyID)
	if !ok || !keyInfoMatchesRing(info.Keys, info.ActiveKeyID, active) {
		return ErrUntrustedAuthority
	}
	return nil
}

// TrustAuthorityInfo validates an untrusted /v1/authority/info read against the admin-confirmed
// fingerprint and the built-in ring, without sending a code. Activation uses it so an explicit
// fingerprint choice can never be ignored by the server.
func TrustAuthorityInfo(info AuthorityTrustInfo, expectedFP string, ring license.KeyRing) error {
	wantFP := strings.ToLower(strings.TrimSpace(expectedFP))
	if len(wantFP) != 64 || !isLowerHex(wantFP) {
		return ErrAuthorityFingerprintMismatch
	}
	if ring.Len() == 0 {
		return ErrUntrustedAuthority
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(strings.TrimSpace(info.AuthorityFingerprint))), []byte(wantFP)) != 1 {
		return ErrAuthorityFingerprintMismatch
	}
	if got := AuthorityFingerprintFromKeys(info.Keys); subtle.ConstantTimeCompare([]byte(got), []byte(wantFP)) != 1 {
		return ErrAuthorityFingerprintMismatch
	}
	return TrustAuthorityInfoRing(info, ring)
}

// Register links this installation to a central console using a one-time registration code.
// Trust is proven, never acquired: the admin-confirmed fingerprint must match the server's
// own claim, the active signing key must already be in ring, and the signed response must
// verify against that same ring. The ring is never extended from server data or TLS.
func Register(ctx context.Context, server, code, expectedAuthorityFP string, id identity.Identity, version string, now time.Time, ring license.KeyRing) (RegistrationResponse, error) {
	if len(id.PrivateKey) != ed25519.PrivateKeySize {
		return RegistrationResponse{}, errors.New("registration requires an installation signing key")
	}
	code = normalizeRegistrationCode(code)
	if code == "" || len(code) > 64 {
		return RegistrationResponse{}, errors.New("registration requires a valid one-time code")
	}
	wantFP := strings.ToLower(strings.TrimSpace(expectedAuthorityFP))
	if len(wantFP) != 64 || !isLowerHex(wantFP) {
		return RegistrationResponse{}, ErrAuthorityFingerprintMismatch
	}
	if ring.Len() == 0 {
		return RegistrationResponse{}, ErrUntrustedAuthority
	}
	base, err := ServerURL(server)
	if err != nil {
		return RegistrationResponse{}, err
	}
	info, err := FetchAuthorityInfo(ctx, base)
	if err != nil {
		return RegistrationResponse{}, err
	}
	if err := TrustAuthorityInfo(info, wantFP, ring); err != nil {
		return RegistrationResponse{}, err
	}
	req, err := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: code,
		InstanceID:       id.ID,
		PublicKey:        id.Public().PublicKey,
		KeyFingerprint:   id.Fingerprint,
		Platform:         runtime.GOOS,
		ServerVersion:    version,
		Timestamp:        now.UTC().Format(time.RFC3339),
	}, id.PrivateKey)
	if err != nil {
		return RegistrationResponse{}, err
	}
	var resp RegistrationResponse
	if err := installationPost(ctx, base, "/v1/installations/register", req, &resp, http.StatusCreated); err != nil {
		return RegistrationResponse{}, err
	}
	if err := resp.Verify(req, ring); err != nil {
		return RegistrationResponse{}, err
	}
	if resp.Status != "registered" || resp.KeyID != info.ActiveKeyID || resp.Installation.ID != id.ID {
		return RegistrationResponse{}, errors.New("invalid registration confirmation")
	}
	if !strings.EqualFold(resp.Installation.KeyFingerprint, id.Fingerprint) {
		return RegistrationResponse{}, errors.New("registration confirmation is bound to a different installation key")
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(resp.AuthorityFingerprint)), []byte(wantFP)) != 1 {
		return RegistrationResponse{}, ErrAuthorityFingerprintMismatch
	}
	return resp, nil
}

// keyInfoMatchesRing verifies that the key advertised for keyID carries exactly the material
// already in the trusted ring.
func keyInfoMatchesRing(keys []AuthorityKeyInfo, keyID string, trusted ed25519.PublicKey) bool {
	for _, k := range keys {
		if k.KeyID != keyID {
			continue
		}
		if k.State == KeyStateRevoked {
			return false
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(k.PublicKey))
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return false
		}
		return subtle.ConstantTimeCompare(raw, trusted) == 1
	}
	return false
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// PollTasks fetches this installation's active task queue. The signed response is verified
// against ring before any task is trusted; it never triggers execution by itself.
func PollTasks(ctx context.Context, server string, id identity.Identity, now time.Time, ring license.KeyRing) (TaskPollResponse, error) {
	if len(id.PrivateKey) != ed25519.PrivateKeySize {
		return TaskPollResponse{}, errors.New("installation signing key unavailable")
	}
	if ring.Len() == 0 {
		return TaskPollResponse{}, errors.New("task polling requires a trusted authority ring")
	}
	req, err := SignTaskPoll(TaskPollPayload{
		InstanceID: id.ID, KeyFingerprint: id.Fingerprint, Timestamp: now.UTC().Format(time.RFC3339),
	}, id.PrivateKey)
	if err != nil {
		return TaskPollResponse{}, err
	}
	var out TaskPollResponse
	if err := installationPost(ctx, server, "/v1/installations/tasks/poll", req, &out, http.StatusOK); err != nil {
		return TaskPollResponse{}, err
	}
	if err := out.Verify(req, ring); err != nil {
		return TaskPollResponse{}, err
	}
	return out, nil
}

// ReportTask sends one task status change and verifies the signed acknowledgement. Any
// license in the reply is returned raw for the caller to verify with its own keyring.
func ReportTask(ctx context.Context, server string, id identity.Identity, report TaskReportPayload, now time.Time, ring license.KeyRing) (TaskReportResponse, error) {
	if len(id.PrivateKey) != ed25519.PrivateKeySize {
		return TaskReportResponse{}, errors.New("installation signing key unavailable")
	}
	if ring.Len() == 0 {
		return TaskReportResponse{}, errors.New("task reporting requires a trusted authority ring")
	}
	if !ids.IsUUID(ids.Normalize(report.TaskID)) {
		return TaskReportResponse{}, errors.New("task_id must be a canonical UUID")
	}
	report.InstanceID = id.ID
	report.KeyFingerprint = id.Fingerprint
	if strings.TrimSpace(report.Timestamp) == "" {
		report.Timestamp = now.UTC().Format(time.RFC3339)
	}
	req, err := SignTaskReport(report, id.PrivateKey)
	if err != nil {
		return TaskReportResponse{}, err
	}
	var out TaskReportResponse
	if err := installationPost(ctx, server, "/v1/installations/tasks/"+url.PathEscape(ids.Normalize(report.TaskID))+"/report", req, &out, http.StatusOK); err != nil {
		return TaskReportResponse{}, err
	}
	if err := out.Verify(req, ring); err != nil {
		return TaskReportResponse{}, err
	}
	return out, nil
}

// VerifiedFile validates the authority signature and v2 installation binding.
func VerifiedFile(raw []byte, id identity.Identity, ring license.KeyRing) (license.File, error) {
	lp, err := license.VerifyForInstallation(raw, ring, id.ID, id.Fingerprint)
	if err != nil {
		return license.File{}, err
	}
	var f license.File
	if err := json.Unmarshal(raw, &f); err != nil {
		return license.File{}, err
	}
	f.License = lp
	return f, nil
}

// ExportOfflineRequest creates the signed file submitted to the license authority.
func ExportOfflineRequest(id identity.Identity, version string, now time.Time) (OfflineLicenseRequest, error) {
	if len(id.PrivateKey) != ed25519.PrivateKeySize {
		return OfflineLicenseRequest{}, errors.New("installation signing key unavailable")
	}
	return SignOfflineRequest(OfflineRequestPayload{
		InstanceID: id.ID, PublicKey: id.Public().PublicKey, KeyFingerprint: id.Fingerprint,
		Platform: runtime.GOOS, ServerVersion: version, Timestamp: now.UTC().Format(time.RFC3339),
	}, id.PrivateKey)
}

// CheckIn returns only an authority-authenticated reply for this unique request.
func CheckIn(ctx context.Context, server string, id identity.Identity, facts CheckInPayload, ring license.KeyRing) (CheckInResponse, error) {
	return CheckInWithTrustCaps(ctx, server, id, facts, ring, TrustCapsSpec{Ring: ring})
}

// CheckInWithTrustCaps sends a signed check-in along with authenticated trust-capability headers.
func CheckInWithTrustCaps(ctx context.Context, server string, id identity.Identity, facts CheckInPayload, ring license.KeyRing, spec TrustCapsSpec) (CheckInResponse, error) {
	return CheckInWithCaps(ctx, server, id, facts, ring, spec, nil)
}

// CheckInWithCaps sends a signed check-in along with trust-capability headers and optional
// v3 license-capability headers (ADR 0066 §3.6).
func CheckInWithCaps(ctx context.Context, server string, id identity.Identity, facts CheckInPayload, ring license.KeyRing, spec TrustCapsSpec, licSpec *LicenseCapsSpec) (CheckInResponse, error) {
	if len(id.PrivateKey) != ed25519.PrivateKeySize {
		return CheckInResponse{}, errors.New("installation signing key unavailable")
	}
	if spec.Ring == nil && ring != nil {
		spec.Ring = ring
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return CheckInResponse{}, err
	}
	facts.InstanceID, facts.KeyFingerprint, facts.Nonce = id.ID, id.Fingerprint, hex.EncodeToString(nonce[:])
	req, err := SignCheckIn(facts, id.PrivateKey)
	if err != nil {
		return CheckInResponse{}, err
	}
	capsPayload := BuildTrustCapsPayload(id.ID, facts.Nonce, facts.Timestamp, spec)
	capsHdr, sigHdr, err := SignTrustCapsHeaders(capsPayload, id.PrivateKey)
	if err != nil {
		return CheckInResponse{}, err
	}
	headers := map[string]string{
		HeaderTrustCaps:    capsHdr,
		HeaderTrustCapsSig: sigHdr,
	}
	if licSpec != nil {
		licCapsHdr, licSigHdr, err := SignLicenseCapsHeaders(LicenseCapsPayload{
			InstanceID:        id.ID,
			Nonce:             facts.Nonce,
			Timestamp:         facts.Timestamp,
			LicenseFormats:    licSpec.Formats,
			InstalledSequence: licSpec.InstalledSequence,
			InstalledSHA256:   licSpec.InstalledSHA256,
		}, id.PrivateKey)
		if err != nil {
			return CheckInResponse{}, err
		}
		headers[HeaderLicenseCaps] = licCapsHdr
		headers[HeaderLicenseCapsSig] = licSigHdr
	}
	var out CheckInResponse
	if err := installationPostWithHeaders(ctx, server, "/v1/installations/checkin", req, &out, http.StatusOK, headers); err != nil {
		return CheckInResponse{}, err
	}
	if err := out.Verify(req, ring); err != nil {
		return CheckInResponse{}, err
	}
	if out.Status != "ok" || out.CheckedInAt.IsZero() {
		return CheckInResponse{}, errors.New("invalid check-in confirmation")
	}
	if len(out.License) > 0 {
		fmtVer, _, _, err := license.VerifyAnySet(out.License, ring, id.ID, id.Fingerprint, time.Time{})
		if err != nil {
			return CheckInResponse{}, err
		}
		if out.Revoked || (fmtVer != 2 && fmtVer != license.SetFormatVersion) {
			return CheckInResponse{}, errors.New("invalid license in check-in confirmation")
		}
		if fmtVer == license.SetFormatVersion && (out.LicenseSequence == nil || *out.LicenseSequence < 1) {
			return CheckInResponse{}, errors.New("v3 license set missing license_sequence in check-in confirmation")
		}
	}
	return out, nil
}

// FetchAvailableReleases queries the configured License Server with a signed installation request.
func FetchAvailableReleases(ctx context.Context, server string, id identity.Identity, product, currentVersion string, now time.Time) (InstallationReleasesResponse, error) {
	var spec TrustCapsSpec
	if license.HasEmbeddedAuthorityKeys() {
		if ring, err := license.EmbeddedKeyRing(); err == nil {
			spec = TrustCapsSpec{Ring: ring, Source: "embedded"}
		}
	}
	return FetchAvailableReleasesWithTrustCaps(ctx, server, id, product, currentVersion, now, spec)
}

// FetchAvailableReleasesWithTrustCaps queries available releases while reporting signed MDM trust capabilities.
func FetchAvailableReleasesWithTrustCaps(ctx context.Context, server string, id identity.Identity, product, currentVersion string, now time.Time, spec TrustCapsSpec) (InstallationReleasesResponse, error) {
	if len(id.PrivateKey) != ed25519.PrivateKeySize {
		return InstallationReleasesResponse{}, errors.New("installation signing key unavailable")
	}
	if product == "" {
		product = release.ProductCendoryx
	}
	ts := now.UTC().Format(time.RFC3339)
	req, err := SignInstallationReleasesRequest(InstallationReleasesPayload{
		InstanceID:     id.ID,
		KeyFingerprint: id.Fingerprint,
		Product:        product,
		CurrentVersion: currentVersion,
		Timestamp:      ts,
	}, id.PrivateKey)
	if err != nil {
		return InstallationReleasesResponse{}, err
	}
	var headers map[string]string
	if spec.Source != "" || spec.Ring.Len() > 0 {
		capsPayload := BuildTrustCapsPayload(id.ID, "", ts, spec)
		capsHdr, sigHdr, err := SignTrustCapsHeaders(capsPayload, id.PrivateKey)
		if err != nil {
			return InstallationReleasesResponse{}, err
		}
		headers = map[string]string{
			HeaderTrustCaps:    capsHdr,
			HeaderTrustCapsSig: sigHdr,
		}
	}
	var out InstallationReleasesResponse
	if err := installationPostWithHeaders(ctx, server, "/v1/installations/releases", req, &out, http.StatusOK, headers); err != nil {
		return InstallationReleasesResponse{}, err
	}
	return out, nil
}

// SendUpdateReport sends one update report, signed as this installation. It is sent only when the
// License Server answers ok with the same report id: an older server or a proxy page does not.
func SendUpdateReport(ctx context.Context, server string, id identity.Identity, p UpdateReportPayload, now time.Time) error {
	if len(id.PrivateKey) != ed25519.PrivateKeySize {
		return errors.New("installation signing key unavailable")
	}
	p.Schema, p.InstanceID, p.KeyFingerprint = updateReportSchema, id.ID, id.Fingerprint
	p.Timestamp = now.UTC().Format(time.RFC3339)
	req, err := SignUpdateReport(p, id.PrivateKey)
	if err != nil {
		return err
	}
	var out struct {
		Status   string `json:"status"`
		ReportID string `json:"report_id"`
	}
	if err := installationPost(ctx, server, "/v1/installations/update-reports", req, &out, http.StatusOK); err != nil {
		return err
	}
	if out.Status != "ok" || out.ReportID != p.ReportID {
		return errors.New("license server did not confirm the update report")
	}
	return nil
}

// ErrReleaseYanked means the vendor withdrew the release that was asked for.
var ErrReleaseYanked = errors.New("release has been yanked")

var installationBundleTargets = []string{"linux-amd64", "linux-arm64", "windows-x64"}

// bundleTarget names the platform package a host installs, "" when there is none.
func bundleTarget(goos, goarch string) string {
	name := goos + "-" + goarch
	if name == "windows-amd64" {
		name = "windows-x64"
	}
	if slices.Contains(installationBundleTargets, name) {
		return name
	}
	return ""
}

// DownloadReleaseBundle downloads a release bundle (.tar.gz) signed and entitled for this installation.
func DownloadReleaseBundle(ctx context.Context, server string, id identity.Identity, releaseID, currentVersion, dstPath string, now time.Time) error {
	if len(id.PrivateKey) != ed25519.PrivateKeySize {
		return errors.New("installation signing key unavailable")
	}
	base, err := ServerURL(server)
	if err != nil {
		return err
	}
	signed, err := SignInstallationReleasesRequest(InstallationReleasesPayload{
		InstanceID:     id.ID,
		KeyFingerprint: id.Fingerprint,
		Product:        release.ProductCendoryx,
		CurrentVersion: currentVersion,
		Timestamp:      now.UTC().Format(time.RFC3339),
	}, id.PrivateKey)
	if err != nil {
		return err
	}
	data, err := json.Marshal(signed)
	if err != nil {
		return err
	}
	dlClient := &http.Client{
		Timeout:       10 * time.Minute,
		CheckRedirect: installationClient.CheckRedirect,
		Transport:     installationClient.Transport,
	}
	endpoint := base + "/v1/installations/releases/" + url.PathEscape(releaseID) + "/download"
	// A License Server before 0.6.0 ignores the query and sends every platform.
	if target := bundleTarget(runtime.GOOS, runtime.GOARCH); target != "" {
		endpoint += "?target=" + target
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := dlClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var apiErr struct {
			Status  string `json:"status"`
			Reason  string `json:"reason"`
			Message string `json:"message"`
		}
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
		_ = json.Unmarshal(rawErr, &apiErr)
		if apiErr.Status == "release_yanked" {
			return ErrReleaseYanked
		}
		msg := strings.TrimSpace(apiErr.Message)
		if msg == "" {
			msg = strings.TrimSpace(apiErr.Reason)
		}
		if msg == "" {
			msg = fmt.Sprintf("license server returned HTTP %d", resp.StatusCode)
		}
		return errors.New(msg)
	}
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	limit := maxReleaseBundleBytes
	if limit <= 0 {
		limit = defaultMaxReleaseBundleBytes
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		_ = f.Close()
		_ = os.Remove(dstPath)
		return err
	}
	if n > limit {
		_ = f.Close()
		_ = os.Remove(dstPath)
		return errors.New("release bundle exceeds 1 GiB limit")
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(dstPath)
		return err
	}
	return nil
}
