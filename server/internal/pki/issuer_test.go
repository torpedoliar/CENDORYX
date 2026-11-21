package pki

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"strings"
	"testing"
	"time"
)

func ecCSR(t *testing.T, deviceID string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: deviceID},
	}, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func TestIssueClientCert(t *testing.T) {
	issuer, err := NewIssuerForTest()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	der := ecCSR(t, "00000000-0000-0000-0000-00000000abcd")
	out, err := issuer.IssueClientCert(der, "00000000-0000-0000-0000-00000000abcd", now)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	cert, err := x509.ParseCertificate(out.CertDER)
	if err != nil {
		t.Fatal(err)
	}
	if cert.Subject.CommonName != "00000000-0000-0000-0000-00000000abcd" {
		t.Fatalf("CN = %q", cert.Subject.CommonName)
	}
	if len(cert.URIs) != 1 || cert.URIs[0].String() != "urn:cendoryx:device:00000000-0000-0000-0000-00000000abcd" {
		t.Fatalf("SAN = %v", cert.URIs)
	}
	if !cert.NotBefore.Equal(out.NotBefore) || !cert.NotAfter.Equal(out.NotAfter) {
		t.Fatalf("validity mismatch")
	}
	if cert.NotBefore.After(now) || cert.NotAfter.Before(now) {
		t.Fatalf("validity window wrong: %v .. %v", cert.NotBefore, cert.NotAfter)
	}
	if !cert.NotAfter.After(now.Add(20 * 24 * time.Hour)) {
		t.Fatalf("validity shorter than 20 days: %v", cert.NotAfter)
	}
	if cert.SerialNumber.Text(16) != out.SerialHex || out.SerialHex == "" {
		t.Fatalf("serial hex mismatch: %q vs %q", cert.SerialNumber.Text(16), out.SerialHex)
	}
	if got := DerPublicKeySHA256(cert.PublicKey); out.PublicKeySHA == nil || string(got[:]) != string(out.PublicKeySHA) {
		t.Fatalf("public key SHA mismatch")
	}
	if len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		t.Fatalf("EKU = %v", cert.ExtKeyUsage)
	}
	// The issued leaf verifies against the issuer and is not a CA.
	if err := cert.CheckSignatureFrom(issuer.cert); err != nil {
		t.Fatalf("leaf not signed by issuer: %v", err)
	}
	if cert.IsCA {
		t.Fatal("client cert must not be a CA")
	}
}

func TestIssueClientCertRejectsNonP256(t *testing.T) {
	issuer, err := NewIssuerForTest()
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "device"},
	}, rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := issuer.IssueClientCert(der, "device", time.Now()); err == nil || !strings.Contains(err.Error(), "P-256") {
		t.Fatalf("err = %v, want P-256 rejection", err)
	}
}

// A CSR whose signature does not verify (here: the last signature byte flipped) proves no
// possession of the key and must not be certified.
func TestIssueClientCertRejectsABadCSRSignature(t *testing.T) {
	issuer, err := NewIssuerForTest()
	if err != nil {
		t.Fatal(err)
	}
	der := ecCSR(t, "device")
	if _, err := x509.ParseCertificateRequest(der); err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte(nil), der...)
	tampered[len(tampered)-1] ^= 0x01
	if _, err := x509.ParseCertificateRequest(tampered); err != nil {
		t.Fatalf("the tampered CSR must still parse, so only the signature check can catch it: %v", err)
	}
	if _, err := issuer.IssueClientCert(tampered, "device", time.Now()); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("err = %v, want a signature rejection", err)
	}
}

func TestIssueClientCertRejectsEmptyDevice(t *testing.T) {
	issuer, err := NewIssuerForTest()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := issuer.IssueClientCert(ecCSR(t, "x"), "", time.Now()); err == nil {
		t.Fatal("empty device id accepted")
	}
}

func TestFingerprintIsDeterministic(t *testing.T) {
	der := []byte("a-certificate")
	a, b := Fingerprint(der), Fingerprint(der)
	if a != b {
		t.Fatal("fingerprint is not deterministic")
	}
}
