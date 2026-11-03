package attestation

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"testing"
	"time"
)

// ---- tiny DER builder (test only; short/medium lengths are enough) ----

func tlv(tag byte, content []byte) []byte {
	out := []byte{tag}
	l := len(content)
	switch {
	case l < 0x80:
		out = append(out, byte(l))
	case l < 0x100:
		out = append(out, 0x81, byte(l))
	default:
		out = append(out, 0x82, byte(l>>8), byte(l))
	}
	return append(out, content...)
}

func intDER(v int) []byte {
	b, err := asn1.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func enumDER(v int) []byte {
	b, err := asn1.Marshal(asn1.Enumerated(v))
	if err != nil {
		panic(err)
	}
	return b
}
func octet(b []byte) []byte {
	return tlv(0x04, b)
}
func seq(parts ...[]byte) []byte {
	var body []byte
	for _, p := range parts {
		body = append(body, p...)
	}
	return tlv(0x30, body)
}
func explicit(tag byte, inner []byte) []byte { return tlv(0xA0|tag, inner) }

// keyDescription builds a synthetic Android KeyDescription carrying the challenge and a
// verifiedBootState, which is exactly the shape the parser must understand.
func buildKeyDescription(challenge []byte, bootState int, securityLevel int) []byte {
	return seq(
		intDER(300),                         // attestationVersion
		enumDER(securityLevel),              // attestationSecurityLevel
		intDER(4),                           // keymasterVersion
		enumDER(securityLevel),              // keymasterSecurityLevel
		octet(challenge),                    // attestationChallenge
		octet(nil),                          // uniqueId
		seq(),                               // softwareEnforced
		seq(explicit(4, intDER(bootState))), // teeEnforced with verifiedBootState
	)
}

// ---- fixture ----

type fixture struct {
	rootCert *x509.Certificate
	rootPool *x509.CertPool
	leafKey  *ecdsa.PrivateKey
}

func newFixture(t *testing.T, extValue []byte) (fixture, *x509.Certificate) {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Attestation Root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	rootCert, err := x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "Test Attested Key"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if extValue != nil {
		leafTmpl.ExtraExtensions = []pkix.Extension{{Id: ExtensionOID, Value: extValue}}
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, rootCert, &leafKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(rootCert)
	return fixture{rootCert: rootCert, rootPool: pool, leafKey: leafKey}, leaf
}

// ---- tests ----

func TestVerifyExtractsTheAttestationFacts(t *testing.T) {
	challenge := []byte("0123456789abcdef0123456789abcdef")
	f, leaf := newFixture(t, buildKeyDescription(challenge, BootStateVerified, SecurityLevelTEE))
	res, err := Verify([]*x509.Certificate{leaf}, f.rootPool, challenge, time.Now())
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if string(res.Challenge) != string(challenge) {
		t.Fatalf("challenge = %x", res.Challenge)
	}
	if res.VerifiedBootState == nil || *res.VerifiedBootState != BootStateVerified {
		t.Fatalf("verifiedBootState = %v", res.VerifiedBootState)
	}
	if res.KeySecurityLevel != "trusted_environment" {
		t.Fatalf("keySecurityLevel = %q", res.KeySecurityLevel)
	}
	if res.AttestationVersion != 300 {
		t.Fatalf("attestationVersion = %d", res.AttestationVersion)
	}
}

func TestVerifyRejectsAChallengeMismatch(t *testing.T) {
	f, leaf := newFixture(t, buildKeyDescription([]byte("nonce-A"), BootStateVerified, SecurityLevelTEE))
	if _, err := Verify([]*x509.Certificate{leaf}, f.rootPool, []byte("nonce-B"), time.Now()); err == nil {
		t.Fatal("a mismatched challenge must fail")
	}
}

func TestVerifyRejectsAnUntrustedChain(t *testing.T) {
	f, leaf := newFixture(t, buildKeyDescription([]byte("n"), BootStateVerified, SecurityLevelTEE))
	otherPool := x509.NewCertPool() // empty: nothing verifies
	if _, err := Verify([]*x509.Certificate{leaf}, otherPool, nil, time.Now()); err == nil {
		t.Fatal("an untrusted chain must fail")
	}
	_ = f
}

func TestVerifyRequiresTheExtension(t *testing.T) {
	f, leaf := newFixture(t, nil)
	if _, err := Verify([]*x509.Certificate{leaf}, f.rootPool, nil, time.Now()); err == nil {
		t.Fatal("a certificate without attestation must fail")
	}
}

func TestStrongBoxIsReported(t *testing.T) {
	challenge := []byte("c")
	f, leaf := newFixture(t, buildKeyDescription(challenge, BootStateVerified, SecurityLevelStrongBox))
	res, err := Verify([]*x509.Certificate{leaf}, f.rootPool, challenge, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if res.KeySecurityLevel != "strong_box" {
		t.Fatalf("level = %q", res.KeySecurityLevel)
	}
}

func TestEmptyChainIsRejected(t *testing.T) {
	if _, err := Verify(nil, x509.NewCertPool(), nil, time.Now()); err == nil {
		t.Fatal("empty chain must fail")
	}
}
