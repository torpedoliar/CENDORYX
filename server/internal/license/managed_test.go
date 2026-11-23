package license

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestManagedLicenseVerifiesBeforeUse(t *testing.T) {
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	expires := now.Add(time.Hour)
	id, fp := "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", strings.Repeat("a", 64)
	p := Payload{FormatVersion: 2, InstanceID: id, InstanceKeyFingerprint: fp, KeyID: "k1", Seats: 50, Edition: "enterprise", Term: "monthly", IssuedAt: now, ExpiresAt: &expires}
	b, _ := json.Marshal(p)
	f := File{License: p, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(private, b))}
	ring := KeyRing{"k1": pub}
	raw, _ := json.Marshal(f)
	if got, err := VerifyManagedFile(raw, ring, id, fp); err != nil || got.License.Seats != 50 {
		t.Fatalf("valid license: %+v (%v)", got, err)
	}
	f.License.Seats = 500
	raw, _ = json.Marshal(f)
	if _, err := VerifyManagedFile(raw, ring, id, fp); err == nil {
		t.Fatal("changed entitlement accepted")
	}
}
