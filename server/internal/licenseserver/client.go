package licenseserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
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
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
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
		return fmt.Errorf("license server returned HTTP %d", resp.StatusCode)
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
		lp, err := license.VerifyForInstallation(out.License, ring, id.ID, id.Fingerprint)
		if err != nil {
			return CheckInResponse{}, err
		}
		if lp.FormatVersion != 2 || out.Revoked {
			return CheckInResponse{}, errors.New("invalid license in check-in confirmation")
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/installations/releases/"+url.PathEscape(releaseID)+"/download", bytes.NewReader(data))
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
			Reason  string `json:"reason"`
			Message string `json:"message"`
		}
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
		_ = json.Unmarshal(rawErr, &apiErr)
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
