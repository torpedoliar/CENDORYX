// Package attestation verifies Android key attestation (ADR 0032 §1). The leaf certificate
// carries the KeyDescription extension; this package extracts the challenge, the security
// levels and verifiedBootState, and verifies the certificate chain against a configured
// root (the Google attestation roots in production, a generated root in tests).
//
// It deliberately does not decide policy: whether an unattested or software-attested device
// is acceptable belongs to the tenant policy (ADR 0032 §1: attestation is recorded, not
// required by default).
package attestation

import (
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"fmt"
	"time"
)

// ExtensionOID is the Android key attestation certificate extension.
var ExtensionOID = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 11129, 2, 1, 17}

// SecurityLevel values from the KeyDescription.
const (
	SecurityLevelSoftware  = 0
	SecurityLevelTEE       = 1
	SecurityLevelStrongBox = 2
)

// VerifiedBootState values.
const (
	BootStateVerified   = 0
	BootStateSelfSigned = 1
	BootStateUnverified = 2
	BootStateFailed     = 3
)

// Result is what the KeyDescription says, already verified against the chain.
type Result struct {
	AttestationVersion       int
	AttestationSecurityLevel int
	KeymasterVersion         int
	KeymasterSecurityLevel   int
	Challenge                []byte
	// VerifiedBootState is nil when the field is absent; else one of the BootState values.
	VerifiedBootState *int
	// DeviceLocked mirrors RootOfTrust.deviceLocked; nil when the root of trust is absent.
	DeviceLocked             *bool
	VerifiedBootHash         []byte
	AttestationApplicationID []byte
	// KeySecurityLevel is the platform key level as this package names it.
	KeySecurityLevel string
}

// keyDescription mirrors the ASN.1 of the Android KeyDescription (only the fields we use).
type keyDescription struct {
	AttestationVersion       int
	AttestationSecurityLevel asn1.Enumerated
	KeymasterVersion         int
	KeymasterSecurityLevel   asn1.Enumerated
	AttestationChallenge     []byte
	UniqueID                 []byte
	SoftwareEnforced         asn1.RawValue
	TEEEnforced              asn1.RawValue
}

// Verify parses and checks one attestation chain.
//
//   - chain[0] is the attested leaf (its public key must be the key being enrolled);
//   - every element is verified up to roots;
//   - the challenge must equal the server-issued nonce;
//   - the KeyDescription extension must be present.
func Verify(chain []*x509.Certificate, roots *x509.CertPool, challenge []byte, now time.Time) (Result, error) {
	if len(chain) == 0 {
		return Result{}, errors.New("attestation: empty certificate chain")
	}
	if roots == nil {
		return Result{}, errors.New("attestation: no trust roots configured")
	}
	leaf := chain[0]
	intermediates := x509.NewCertPool()
	for _, c := range chain[1:] {
		intermediates.AddCert(c)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:         roots,
		Intermediates: intermediates,
		CurrentTime:   now,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	}); err != nil {
		return Result{}, fmt.Errorf("attestation: chain does not verify: %w", err)
	}
	raw, ok := extensionValue(leaf, ExtensionOID)
	if !ok {
		return Result{}, errors.New("attestation: certificate has no key attestation extension")
	}
	res, err := parseKeyDescription(raw)
	if err != nil {
		return Result{}, err
	}
	if len(challenge) > 0 && !equalBytes(res.Challenge, challenge) {
		return Result{}, errors.New("attestation: challenge does not match the enrollment nonce")
	}
	return res, nil
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func extensionValue(cert *x509.Certificate, oid asn1.ObjectIdentifier) ([]byte, bool) {
	for _, ext := range cert.Extensions {
		if ext.Id.Equal(oid) {
			return ext.Value, true
		}
	}
	return nil, false
}

func parseKeyDescription(raw []byte) (Result, error) {
	var kd keyDescription
	if _, err := asn1.Unmarshal(raw, &kd); err != nil {
		return Result{}, fmt.Errorf("attestation: parse KeyDescription: %w", err)
	}
	res := Result{
		AttestationVersion:       kd.AttestationVersion,
		AttestationSecurityLevel: int(kd.AttestationSecurityLevel),
		KeymasterVersion:         kd.KeymasterVersion,
		KeymasterSecurityLevel:   int(kd.KeymasterSecurityLevel),
		Challenge:                kd.AttestationChallenge,
	}
	switch res.AttestationSecurityLevel {
	case SecurityLevelSoftware:
		res.KeySecurityLevel = "software"
	case SecurityLevelTEE:
		res.KeySecurityLevel = "trusted_environment"
	case SecurityLevelStrongBox:
		res.KeySecurityLevel = "strong_box"
	}
	if v, ok := rootOfTrustOf(kd.TEEEnforced.FullBytes); ok {
		res.applyRootOfTrust(v)
	} else if v, ok := rootOfTrustOf(kd.SoftwareEnforced.FullBytes); ok {
		res.applyRootOfTrust(v)
	}
	if id, ok := octetTag(kd.TEEEnforced.FullBytes, 709); ok {
		res.AttestationApplicationID = id
	} else if id, ok := octetTag(kd.SoftwareEnforced.FullBytes, 709); ok {
		res.AttestationApplicationID = id
	}
	return res, nil
}

// rootOfTrust is RootOfTrust from the AuthorizationList ([704] EXPLICIT SEQUENCE). The
// verified boot state lives here, not as a direct AuthorizationList field.
type rootOfTrust struct {
	VerifiedBootKey   []byte
	DeviceLocked      bool
	VerifiedBootState asn1.Enumerated
	VerifiedBootHash  []byte
}

func (res *Result) applyRootOfTrust(rot rootOfTrust) {
	state := int(rot.VerifiedBootState)
	locked := rot.DeviceLocked
	res.VerifiedBootState = &state
	res.DeviceLocked = &locked
	res.VerifiedBootHash = rot.VerifiedBootHash
}

func rootOfTrustOf(raw []byte) (rootOfTrust, bool) {
	inner, ok := explicitTag(raw, 704)
	if !ok {
		return rootOfTrust{}, false
	}
	var rot rootOfTrust
	if _, err := asn1.Unmarshal(inner, &rot); err != nil {
		return rootOfTrust{}, false
	}
	return rot, true
}

// explicitTag returns the content of the context-specific, explicit [tag] field.
func explicitTag(raw []byte, tag int) ([]byte, bool) {
	var seq asn1.RawValue
	if _, err := asn1.Unmarshal(raw, &seq); err != nil {
		return nil, false
	}
	body := seq.Bytes
	for len(body) > 0 {
		var field asn1.RawValue
		rest, err := asn1.Unmarshal(body, &field)
		if err != nil {
			return nil, false
		}
		body = rest
		if field.Class == asn1.ClassContextSpecific && field.Tag == tag {
			return field.Bytes, true
		}
	}
	return nil, false
}

// octetTag looks for a context-specific, explicit OCTET STRING tag.
func octetTag(raw []byte, tag int) ([]byte, bool) {
	var seq asn1.RawValue
	if _, err := asn1.Unmarshal(raw, &seq); err != nil {
		return nil, false
	}
	body := seq.Bytes
	for len(body) > 0 {
		var field asn1.RawValue
		rest, err := asn1.Unmarshal(body, &field)
		if err != nil {
			return nil, false
		}
		body = rest
		if field.Class != asn1.ClassContextSpecific || field.Tag != tag {
			continue
		}
		var v []byte
		if _, err := asn1.Unmarshal(field.Bytes, &v); err != nil {
			return nil, false
		}
		return v, true
	}
	return nil, false
}
