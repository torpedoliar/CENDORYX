// Package pki issues short-lived client certificates for enrolled devices (ADR 0032 §3).
// It holds the Device Issuing CA and signs EC P-256 CSRs. The CA itself comes from
// instance configuration (PEM); for tests the package can generate a throwaway CA.
package pki

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"time"
)

// CertValidity is the client certificate lifetime and rewind (ADR 0032 §3: 30 days, and
// notBefore stamped 5 minutes back to tolerate clock skew).
const (
	CertValidity = 30 * 24 * time.Hour
	NotBeforeLag = 5 * time.Minute
)

// Issuer signs client certificates under a single Device Issuing CA.
type Issuer struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

// IssuedCertificate is exactly what the store persists.
type IssuedCertificate struct {
	CertDER      []byte
	SerialHex    string
	NotBefore    time.Time
	NotAfter     time.Time
	PublicKeySHA []byte
}

// LoadIssuer parses a PEM certificate/key pair (full chain in certPEM is fine; only the
// first certificate is used as the issuer).
func LoadIssuer(certPEM, keyPEM []byte) (*Issuer, error) {
	certBlock, _ := pem.Decode(certPEM)
	if certBlock == nil {
		return nil, errors.New("pki: no certificate in PEM")
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, fmt.Errorf("pki: parse issuer certificate: %w", err)
	}
	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil {
		return nil, errors.New("pki: no private key in PEM")
	}
	key, err := x509.ParseECPrivateKey(keyBlock.Bytes)
	if err != nil {
		// Accept PKCS#8 too, as produced by some tooling.
		if alt, altErr := x509.ParsePKCS8PrivateKey(keyBlock.Bytes); altErr == nil {
			if ec, ok := alt.(*ecdsa.PrivateKey); ok {
				return &Issuer{cert: cert, key: ec}, nil
			}
		}
		return nil, fmt.Errorf("pki: parse issuer key: %w", err)
	}
	return &Issuer{cert: cert, key: key}, nil
}

// NewIssuerForTest generates a throwaway self-signed EC CA. Tests only.
func NewIssuerForTest() (*Issuer, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Cendoryx test Device Issuing CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &Issuer{cert: cert, key: key}, nil
}

// IssueClientCert signs a PKCS#10 CSR as a client certificate for one device. The CSR is
// validated (EC P-256, self-consistent) and the result carries the DER, serial, validity
// and the public key's SPKI SHA-256 so the store can record them without re-parsing.
func (i *Issuer) IssueClientCert(csrDER []byte, deviceID string, now time.Time) (IssuedCertificate, error) {
	if deviceID == "" {
		return IssuedCertificate{}, errors.New("pki: device id is required")
	}
	req, err := x509.ParseCertificateRequest(csrDER)
	if err != nil {
		return IssuedCertificate{}, fmt.Errorf("pki: parse CSR: %w", err)
	}
	// Proof of possession: the CSR must be signed by the key it asks a certificate for.
	// Parsing alone accepts any public key, so a caller could otherwise bind a device id to
	// a key it does not hold.
	if err := req.CheckSignature(); err != nil {
		return IssuedCertificate{}, fmt.Errorf("pki: CSR signature does not verify: %w", err)
	}
	pub, ok := req.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return IssuedCertificate{}, errors.New("pki: CSR public key must be EC P-256")
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return IssuedCertificate{}, err
	}
	notBefore := now.Add(-NotBeforeLag)
	notAfter := now.Add(CertValidity)
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: deviceID},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		URIs:                  []*url.URL{{Scheme: "urn", Opaque: "cendoryx:device:" + deviceID}},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, i.cert, req.PublicKey, i.key)
	if err != nil {
		return IssuedCertificate{}, fmt.Errorf("pki: sign certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return IssuedCertificate{}, err
	}
	pubSHA := DerPublicKeySHA256(req.PublicKey)
	return IssuedCertificate{
		CertDER:      der,
		SerialHex:    cert.SerialNumber.Text(16),
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		PublicKeySHA: pubSHA[:],
	}, nil
}

// DerPublicKeySHA256 is the SHA-256 of the PKIX DER SubjectPublicKeyInfo — the same
// fingerprint the agent-side pinning uses (ADR 0042).
func DerPublicKeySHA256(pub any) [32]byte {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return [32]byte{}
	}
	return sha256.Sum256(der)
}

// Fingerprint is the SHA-256 of a certificate DER, used as device_credential.secret_hash
// for kind='mtls-cert' (ADR 0043).
func Fingerprint(certDER []byte) [32]byte {
	return sha256.Sum256(certDER)
}

// TLSCertificate returns the CA pair for a TLS listener that needs to present it.
func (i *Issuer) TLSCertificate() tls.Certificate {
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: i.cert.Raw})
	keyDER, err := x509.MarshalECPrivateKey(i.key)
	if err != nil {
		return tls.Certificate{}
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	c, _ := tls.X509KeyPair(certPEM, keyPEM)
	return c
}
