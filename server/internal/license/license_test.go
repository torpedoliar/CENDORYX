package license

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func sign(t *testing.T, priv ed25519.PrivateKey, p Payload) []byte {
	t.Helper()
	canonical, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, canonical)
	out, err := json.Marshal(File{License: p, Signature: base64.StdEncoding.EncodeToString(sig)})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestParseAndVerifyAcceptsASignedLicense(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	expires := time.Now().UTC().AddDate(1, 0, 0)
	data := sign(t, priv, Payload{
		InstanceID: "0f0e0d0c-1111-4222-8333-444455556666", Seats: 100, Edition: "professional",
		Term: "annual", IssuedAt: time.Now().UTC(), ExpiresAt: &expires,
	})
	got, err := ParseAndVerify(data, pub)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if got.Seats != 100 || got.Edition != "professional" {
		t.Fatalf("payload = %+v", got)
	}
}

func TestParseAndVerifyRejectsTampering(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	expires := time.Now().UTC().AddDate(1, 0, 0)
	data := sign(t, priv, Payload{
		InstanceID: "0f0e0d0c-1111-4222-8333-444455556666", Seats: 10, Edition: "essential",
		Term: "annual", IssuedAt: time.Now().UTC(), ExpiresAt: &expires,
	})
	// The classic attack: edit the seats, keep the signature.
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	f.License.Seats = 100000
	tampered, _ := json.Marshal(f)
	if _, err := ParseAndVerify(tampered, pub); err == nil {
		t.Fatal("a tampered payload verified")
	}
	// A different key's signature is worthless.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := ParseAndVerify(sign(t, other, f.License), pub); err == nil {
		t.Fatal("a foreign signature verified")
	}
}

func TestParseAndVerifyValidatesVocabulary(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now().UTC()
	cases := []Payload{
		{InstanceID: "0f0e0d0c-1111-4222-8333-444455556666", Seats: 0, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: ptrTime(now)},
		{InstanceID: "0f0e0d0c-1111-4222-8333-444455556666", Seats: 5, Edition: "ultimate", Term: "annual", IssuedAt: now, ExpiresAt: ptrTime(now)},
		{InstanceID: "0f0e0d0c-1111-4222-8333-444455556666", Seats: 5, Edition: "essential", Term: "forever", IssuedAt: now, ExpiresAt: ptrTime(now)},
		{InstanceID: "0f0e0d0c-1111-4222-8333-444455556666", Seats: 5, Edition: "essential", Term: "perpetual", IssuedAt: now},
		{InstanceID: "short", Seats: 5, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: ptrTime(now)},
	}
	for i, p := range cases {
		if _, err := ParseAndVerify(sign(t, priv, p), pub); err == nil {
			t.Fatalf("case %d verified but must not: %+v", i, p)
		}
	}
}

func TestEvaluateStates(t *testing.T) {
	now := time.Now().UTC()
	valid := Payload{Term: "annual", ExpiresAt: ptrTime(now.Add(24 * time.Hour))}
	grace := Payload{Term: "annual", ExpiresAt: ptrTime(now.Add(-24 * time.Hour))}
	expired := Payload{Term: "annual", ExpiresAt: ptrTime(now.Add(-GracePeriod - time.Hour))}
	perpetual := Payload{Term: "perpetual", MaintenanceUntil: ptrTime(now.AddDate(1, 0, 0))}
	if valid.Evaluate(now, true) != StateValid || perpetual.Evaluate(now, true) != StateValid {
		t.Fatal("valid licenses evaluated wrong")
	}
	if grace.Evaluate(now, true) != StateGrace {
		t.Fatal("grace window not honoured")
	}
	if expired.Evaluate(now, true) != StateExpired {
		t.Fatal("expired licence not expired")
	}
	if valid.Evaluate(now, false) != StateNone {
		t.Fatal("without a configured key licensing must be off (StateNone)")
	}
	var none *Payload
	if none.Evaluate(now, true) != StateExpired {
		t.Fatal("a configured server with no license is expired-equivalent")
	}
}

func TestHasFeatureFollowsEditions(t *testing.T) {
	if !HasFeature("essential", "kiosk") {
		t.Fatal("unlisted features are in every edition")
	}
	if HasFeature("essential", "app_catalog") || HasFeature("essential", "shift_mode") {
		t.Fatal("essential must not carry professional features")
	}
	if !HasFeature("professional", "app_catalog") || !HasFeature("enterprise", "shift_mode") {
		t.Fatal("professional/enterprise matrix broken")
	}
	if !HasFeature("enterprise", "remote_view") || HasFeature("professional", "remote_view") {
		t.Fatal("remote view is enterprise-only")
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

func TestKeyRingAndResolution(t *testing.T) {
	pub1, _, _ := ed25519.GenerateKey(rand.Reader)
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)
	b1 := base64.StdEncoding.EncodeToString(pub1)
	b2 := base64.StdEncoding.EncodeToString(pub2)

	ring, err := ParseKeyRing("k1:" + b1 + ", k2:" + b2)
	if err != nil {
		t.Fatalf("parse multi keyring: %v", err)
	}
	if ring.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", ring.Len())
	}
	if got, ok := ring.Lookup("k2"); !ok || !got.Equal(pub2) {
		t.Fatalf("Lookup(k2) mismatch")
	}

	rawRing, err := ParseKeyRing(b1)
	if err != nil {
		t.Fatalf("parse bare base64: %v", err)
	}
	if got, ok := rawRing.Lookup("default"); !ok || !got.Equal(pub1) {
		t.Fatal("bare key should map to default")
	}

	for _, bad := range []string{"bad:not-b64", "k1:" + b1 + ",k1:" + b2, "k1:" + b1 + "," + b2, "bad id:" + b1} {
		if _, err := ParseKeyRing(bad); err == nil {
			t.Errorf("ParseKeyRing(%q) succeeded, want error", bad)
		}
	}

	origEmbedded := EmbeddedAuthorityKeys
	t.Cleanup(func() { EmbeddedAuthorityKeys = origEmbedded })

	EmbeddedAuthorityKeys = "emb1:" + b1
	resolvedEmb, err := ResolveKeyRing("")
	if err != nil || !resolvedEmb["emb1"].Equal(pub1) {
		t.Fatalf("ResolveKeyRing embedded failed: %v %+v", err, resolvedEmb)
	}

	EmbeddedAuthorityKeys = ""
	resolvedDev, err := ResolveKeyRing("dev2:" + b2)
	if err != nil || resolvedDev.Len() != 1 || !resolvedDev["dev2"].Equal(pub2) {
		t.Fatalf("ResolveKeyRing dev override failed: %v %+v", err, resolvedDev)
	}
	devRes, err := ResolveKeyRingWithStatus("dev2:" + b2)
	if err != nil || devRes.Source != "override" || devRes.OverrideIgnored {
		t.Fatalf("ResolveKeyRingWithStatus dev = %+v err=%v", devRes, err)
	}
	noneRes, err := ResolveKeyRingWithStatus("")
	if err != nil || noneRes.Source != "none" || noneRes.OverrideIgnored || noneRes.Ring.Len() != 0 {
		t.Fatalf("ResolveKeyRingWithStatus none = %+v err=%v", noneRes, err)
	}
}

func TestResolveKeyRingIgnoresOverrideWhenEmbedded(t *testing.T) {
	pubEmb, _, _ := ed25519.GenerateKey(rand.Reader)
	pubDev, privDev, _ := ed25519.GenerateKey(rand.Reader)
	bEmb := base64.StdEncoding.EncodeToString(pubEmb)
	bDev := base64.StdEncoding.EncodeToString(pubDev)

	origEmbedded := EmbeddedAuthorityKeys
	origLogger := slog.Default()
	t.Cleanup(func() {
		EmbeddedAuthorityKeys = origEmbedded
		slog.SetDefault(origLogger)
	})

	var logBuf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))

	EmbeddedAuthorityKeys = "emb1:" + bEmb
	res, err := ResolveKeyRingWithStatus("dev1:" + bDev)
	if err != nil {
		t.Fatalf("ResolveKeyRingWithStatus unexpected error: %v", err)
	}
	if !res.OverrideIgnored || res.Source != "embedded" {
		t.Fatalf("got diagnostic Source=%q OverrideIgnored=%v, want embedded/true", res.Source, res.OverrideIgnored)
	}
	if res.Ring.Len() != 1 || !res.Ring["emb1"].Equal(pubEmb) {
		t.Fatalf("expected only embedded key emb1, got %+v", res.Ring)
	}
	if _, ok := res.Ring.Lookup("dev1"); ok {
		t.Fatal("override key dev1 must not enter keyring when embedded keys exist")
	}
	logOut := logBuf.String()
	if !strings.Contains(logOut, "ignoring CENDORYX_LICENSE_PUBLIC_KEY override") {
		t.Fatalf("expected non-secret warning in log, got %q", logOut)
	}
	if strings.Contains(logOut, bDev) || strings.Contains(logOut, bEmb) {
		t.Fatalf("warning log must not contain raw key material: %q", logOut)
	}

	// Even a malformed override must not crash when embedded keys are present.
	resMalformed, err := ResolveKeyRingWithStatus("not-a-valid-key")
	if err != nil || !resMalformed.OverrideIgnored || !resMalformed.Ring["emb1"].Equal(pubEmb) {
		t.Fatalf("malformed override should be ignored when embedded keys exist: res=%+v err=%v", resMalformed, err)
	}

	// A license signed by the ignored dev key must be rejected against the resolved ring.
	expires := time.Now().UTC().AddDate(1, 0, 0)
	const instID = "11111111-2222-4333-8444-555555556666"
	fp := strings.Repeat("a", 64)
	devLic := sign(t, privDev, Payload{
		FormatVersion:          2,
		InstanceID:             instID,
		InstanceKeyFingerprint: fp,
		KeyID:                  "dev1",
		Seats:                  10,
		Edition:                "professional",
		Term:                   "annual",
		IssuedAt:               time.Now().UTC(),
		ExpiresAt:              &expires,
	})
	if _, err := VerifyForInstallation(devLic, res.Ring, instID, fp); !errors.Is(err, ErrUnknownKeyID) {
		t.Fatalf("dev-signed license error = %v, want ErrUnknownKeyID", err)
	}

	// Invalid embedded key configuration returns an error and never falls back to devOverride.
	EmbeddedAuthorityKeys = "emb1:not-base64"
	if _, err := ResolveKeyRing("dev1:" + bDev); err == nil {
		t.Fatal("invalid EmbeddedAuthorityKeys must fail instead of falling back to devOverride")
	}
}

func TestVerifyForInstallationV2AndV1Transition(t *testing.T) {
	pub1, priv1, _ := ed25519.GenerateKey(rand.Reader)
	pub2, priv2, _ := ed25519.GenerateKey(rand.Reader)
	ring := KeyRing{"k1": pub1, "k2": pub2}

	const instID = "11111111-2222-4333-8444-555555556666"
	const otherInst = "99999999-2222-4333-8444-555555556666"
	fp := strings.Repeat("a", 64)
	otherFP := strings.Repeat("b", 64)
	expires := time.Now().UTC().AddDate(1, 0, 0)

	v2 := Payload{
		FormatVersion:          2,
		InstanceID:             instID,
		InstanceKeyFingerprint: fp,
		KeyID:                  "k2",
		Seats:                  150,
		Edition:                "enterprise",
		Term:                   "annual",
		IssuedAt:               time.Now().UTC(),
		ExpiresAt:              &expires,
	}

	// Valid v2 signed with rotated key k2 passes.
	got, err := VerifyForInstallation(sign(t, priv2, v2), ring, instID, fp)
	if err != nil {
		t.Fatalf("valid v2 failed: %v", err)
	}
	if got.FormatVersion != 2 || got.KeyID != "k2" || got.Seats != 150 {
		t.Fatalf("unexpected v2 payload: %+v", got)
	}

	// Wrong instance_id rejected.
	if _, err := VerifyForInstallation(sign(t, priv2, v2), ring, otherInst, fp); !errors.Is(err, ErrInstanceMismatch) {
		t.Fatalf("wrong instance err = %v, want ErrInstanceMismatch", err)
	}
	// Wrong fingerprint rejected.
	if _, err := VerifyForInstallation(sign(t, priv2, v2), ring, instID, otherFP); !errors.Is(err, ErrFingerprintMismatch) {
		t.Fatalf("wrong fingerprint err = %v, want ErrFingerprintMismatch", err)
	}
	// Unknown key_id rejected.
	unknownKeyPayload := v2
	unknownKeyPayload.KeyID = "k99"
	if _, err := VerifyForInstallation(sign(t, priv2, unknownKeyPayload), ring, instID, fp); !errors.Is(err, ErrUnknownKeyID) {
		t.Fatalf("unknown key_id err = %v, want ErrUnknownKeyID", err)
	}
	// Mismatched signature (claim k1, signed by priv2) rejected.
	wrongSigPayload := v2
	wrongSigPayload.KeyID = "k1"
	if _, err := VerifyForInstallation(sign(t, priv2, wrongSigPayload), ring, instID, fp); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("mismatched key sig err = %v, want ErrBadSignature", err)
	}

	// Legacy v1 license without format_version/key_id/fingerprint remains accepted during transition.
	v1 := Payload{
		InstanceID: otherInst,
		Seats:      25,
		Edition:    "professional",
		Term:       "annual",
		IssuedAt:   time.Now().UTC(),
		ExpiresAt:  &expires,
	}
	rawV1 := sign(t, priv1, v1)
	if strings.Contains(string(rawV1), "format_version") || strings.Contains(string(rawV1), "key_id") {
		t.Fatalf("v1 serialization must omit v2 fields for backwards sig compatibility: %s", rawV1)
	}
	gotV1, err := VerifyForInstallation(rawV1, ring, instID, fp)
	if err != nil {
		t.Fatalf("v1 transition verify failed: %v", err)
	}
	if gotV1.Seats != 25 || gotV1.Edition != "professional" {
		t.Fatalf("unexpected v1 payload: %+v", gotV1)
	}
}

func TestEffectiveFormatVersionAndEffectiveTime(t *testing.T) {
	if got := (Payload{}).EffectiveFormatVersion(); got != 1 {
		t.Fatalf("FormatVersion 0 EffectiveFormatVersion = %d, want 1", got)
	}
	if got := (Payload{FormatVersion: 1}).EffectiveFormatVersion(); got != 1 {
		t.Fatalf("FormatVersion 1 EffectiveFormatVersion = %d, want 1", got)
	}
	if got := (Payload{FormatVersion: 2}).EffectiveFormatVersion(); got != 2 {
		t.Fatalf("FormatVersion 2 EffectiveFormatVersion = %d, want 2", got)
	}

	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(24 * time.Hour)
	t2 := t0.Add(48 * time.Hour)
	t3 := t0.Add(72 * time.Hour)

	if got := EffectiveTime(t2, t1, t0, &t0); !got.Equal(t2) {
		t.Fatalf("EffectiveTime wall latest = %v, want %v", got, t2)
	}
	if got := EffectiveTime(t0, t2, t1, nil); !got.Equal(t2) {
		t.Fatalf("EffectiveTime HWM latest = %v, want %v", got, t2)
	}
	if got := EffectiveTime(t0, t1, t3, &t2); !got.Equal(t3) {
		t.Fatalf("EffectiveTime issuedAt latest = %v, want %v", got, t3)
	}
	if got := EffectiveTime(t0, t1, t2, &t3); !got.Equal(t3) {
		t.Fatalf("EffectiveTime lastCheckIn latest = %v, want %v", got, t3)
	}
}
