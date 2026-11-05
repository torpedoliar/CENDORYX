package license

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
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
