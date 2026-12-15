package licenseserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
)

func newTrustedKeyInfo(t *testing.T, keyID string) (AuthorityKeyInfo, license.KeyRing) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(pub)
	return AuthorityKeyInfo{
		KeyID:     keyID,
		PublicKey: b64,
		Active:    true,
		State:     KeyStateActive,
	}, license.KeyRing{keyID: pub}
}

// TestTrustAuthorityInfoContract pins the exact proof checks Register and explicit activation
// rely on, so removing any one of them fails here.
func TestTrustAuthorityInfoContract(t *testing.T) {
	keyInfo, ring := newTrustedKeyInfo(t, "k1")
	info := AuthorityTrustInfo{ActiveKeyID: "k1", Keys: []AuthorityKeyInfo{keyInfo}}
	info.AuthorityFingerprint = AuthorityFingerprintFromKeys(info.Keys)
	confirmed := info.AuthorityFingerprint

	if err := TrustAuthorityInfo(info, confirmed, ring); err != nil {
		t.Fatalf("happy path = %v", err)
	}
	// Uppercase confirmed value is normalized, never rejected for formatting alone.
	if err := TrustAuthorityInfo(info, strings.ToUpper(confirmed), ring); err != nil {
		t.Fatalf("uppercase fingerprint = %v", err)
	}

	if err := TrustAuthorityInfo(info, strings.Repeat("0", 64), ring); !errors.Is(err, ErrAuthorityFingerprintMismatch) {
		t.Fatalf("wrong confirmed fp = %v, want ErrAuthorityFingerprintMismatch", err)
	}
	if err := TrustAuthorityInfo(info, "not-hex", ring); !errors.Is(err, ErrAuthorityFingerprintMismatch) {
		t.Fatalf("malformed confirmed fp = %v, want ErrAuthorityFingerprintMismatch", err)
	}
	if err := TrustAuthorityInfo(info, confirmed, license.KeyRing{}); !errors.Is(err, ErrUntrustedAuthority) {
		t.Fatalf("empty ring = %v, want ErrUntrustedAuthority", err)
	}

	// The server's own claim must match, even when the keys it lists are the trusted ones:
	// an admin confirmed the value the console displayed, so a lying claim is a mismatch.
	lying := info
	lying.AuthorityFingerprint = strings.Repeat("0", 64)
	if err := TrustAuthorityInfo(lying, confirmed, ring); !errors.Is(err, ErrAuthorityFingerprintMismatch) {
		t.Fatalf("lying claim = %v, want ErrAuthorityFingerprintMismatch", err)
	}

	// A key id we trust but different key bytes is untrusted authority, not a fingerprint match.
	_, otherRing := newTrustedKeyInfo(t, "k1") // same key id, different material
	foreign := AuthorityTrustInfo{
		ActiveKeyID:          "k1",
		Keys:                 []AuthorityKeyInfo{keyInfo},
		AuthorityFingerprint: confirmed,
	}
	if err := TrustAuthorityInfo(foreign, confirmed, otherRing); !errors.Is(err, ErrUntrustedAuthority) {
		t.Fatalf("key-id reuse = %v, want ErrUntrustedAuthority", err)
	}

	// Revoked keys never count as a trusted active key. The fingerprint is recomputed over
	// the revoked-only key list, so a revoked key is not even part of the claim.
	revokedKeys := []AuthorityKeyInfo{{KeyID: "k1", PublicKey: keyInfo.PublicKey, State: KeyStateRevoked}}
	revoked := AuthorityTrustInfo{
		ActiveKeyID:          "k1",
		Keys:                 revokedKeys,
		AuthorityFingerprint: AuthorityFingerprintFromKeys(revokedKeys),
	}
	if err := TrustAuthorityInfo(revoked, revoked.AuthorityFingerprint, ring); !errors.Is(err, ErrUntrustedAuthority) {
		t.Fatalf("revoked active key = %v, want ErrUntrustedAuthority", err)
	}

	// No advertised active key in the list is untrusted too.
	missing := info
	missing.ActiveKeyID = "k9"
	if err := TrustAuthorityInfo(missing, confirmed, ring); !errors.Is(err, ErrUntrustedAuthority) {
		t.Fatalf("unknown active id = %v, want ErrUntrustedAuthority", err)
	}
}

// TestRegisterRefusesLocallyBeforeNetwork proves bad inputs never reach the wire.
func TestRegisterRefusesLocallyBeforeNetwork(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := identity.Identity{ID: newUUIDString(), PublicKey: pub, PrivateKey: priv, Fingerprint: identity.Fingerprint(pub)}
	_, ring := newTrustedKeyInfo(t, "k1")
	now := time.Now().UTC()

	if _, err := Register(context.Background(), srv.URL, "CDX-REG-AAAAA-AAAAA", "", id, "test", now, ring); !errors.Is(err, ErrAuthorityFingerprintMismatch) {
		t.Fatalf("missing fingerprint = %v, want ErrAuthorityFingerprintMismatch", err)
	}
	if _, err := Register(context.Background(), srv.URL, "CDX-REG-AAAAA-AAAAA", strings.Repeat("z", 64), id, "test", now, ring); !errors.Is(err, ErrAuthorityFingerprintMismatch) {
		t.Fatalf("non-hex fingerprint = %v, want ErrAuthorityFingerprintMismatch", err)
	}
	if _, err := Register(context.Background(), srv.URL, "CDX-REG-AAAAA-AAAAA", strings.Repeat("a", 64), id, "test", now, nil); !errors.Is(err, ErrUntrustedAuthority) {
		t.Fatalf("empty ring = %v, want ErrUntrustedAuthority", err)
	}
	if _, err := Register(context.Background(), srv.URL, "", strings.Repeat("a", 64), id, "test", now, ring); err == nil {
		t.Fatal("empty code must be refused")
	}
	if _, err := Register(context.Background(), "http://central.example.com", "CDX-REG-AAAAA-AAAAA", strings.Repeat("a", 64), id, "test", now, ring); err == nil {
		t.Fatal("plain http must be refused")
	}
	if hits != 0 {
		t.Fatalf("refused registrations still reached the network (%d hits)", hits)
	}
}

// TestFetchAuthorityInfoRejectsRedirect keeps the informational read behind the same
// no-redirect client the installation endpoints use.
func TestFetchAuthorityInfoRejectsRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"authority_fingerprint": strings.Repeat("a", 64)})
	}))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	defer redirector.Close()

	if _, err := FetchAuthorityInfo(context.Background(), redirector.URL); err == nil {
		t.Fatal("authority info followed a redirect")
	}
}

// TestRegisterResponseVerifyRequiresKnownKey pins that an unknown authority key id is refused
// by the response verifier itself, independent of the HTTP layer.
func TestRegisterResponseVerifyRequiresKnownKey(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	req, err := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: "CDX-REG-AAAAA-AAAAA",
		InstanceID:       newUUIDString(),
		PublicKey:        base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint:   identity.Fingerprint(pub),
		Timestamp:        time.Now().UTC().Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	resp := RegistrationResponse{Status: "registered", KeyID: "unknown"}
	if err := resp.Verify(req, license.KeyRing{"k1": pub}); !errors.Is(err, license.ErrUnknownKeyID) {
		t.Fatalf("unknown key = %v, want ErrUnknownKeyID", err)
	}
	if _, err := hex.DecodeString(strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
}
