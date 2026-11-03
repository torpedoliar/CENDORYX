package httpapi

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/pki"
)

// The renewal-nonce handshake (ADR 0032 §2/§3): the agent asks for a device nonce, bakes it
// into the renewed key, and the server verifies the chain before rotating the credential.
func TestAgentRenewalAttestation(t *testing.T) {
	issuer, err := pki.NewIssuerForTest()
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "dev-1"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	csrB64 := base64.StdEncoding.EncodeToString(csrDER)

	f := &fakeDevice{deviceNonce: "nonce-1"}
	// Without roots the begin answers honestly: no attestation required, no nonce.
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, Agent: &fakeAgent{}, DeviceIssuer: issuer, Now: time.Now})
	rr := agentDo(h, http.MethodPost, "/v1/agent/credentials/renew/begin", "{}", "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("begin without roots: %d %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"attestation_required":false`) {
		t.Fatalf("begin without roots must say so: %s", rr.Body.String())
	}

	// With roots the begin issues a single-use nonce. The fixture's root is the configured
	// pool and its leaf chain is the good chain; the fake's BeginDeviceNonce must return
	// the challenge the chain carries ("nonce-1").
	roots, goodChain := attestationFixture(t, key, []byte("nonce-1"))
	h2 := New(Options{Devices: &fakeReader{}, Enrollment: f, Agent: &fakeAgent{}, DeviceIssuer: issuer, AttestationRoots: roots, Now: time.Now})
	rr = agentDo(h2, http.MethodPost, "/v1/agent/credentials/renew/begin", "{}", "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("begin: %d %s", rr.Code, rr.Body.String())
	}
	var begin struct {
		RenewalNonce        string `json:"renewal_nonce"`
		AttestationRequired bool   `json:"attestation_required"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &begin); err != nil {
		t.Fatal(err)
	}
	if !begin.AttestationRequired || begin.RenewalNonce == "" {
		t.Fatalf("begin=%+v", begin)
	}

	// A chain rooted in a different CA is refused, and the old certificate stays untouched
	// (the refusal happens before IssueDeviceCertificate).
	_, badChain := attestationFixture(t, key, []byte("nonce-1"))
	rr = agentDo(h2, http.MethodPost, "/v1/agent/credentials/renew",
		`{"csr_der":"`+csrB64+`","renewal_nonce":"`+begin.RenewalNonce+`","attestation_chain":`+jsonString(badChain)+`}`, "cred")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("mismatched chain: %d %s", rr.Code, rr.Body.String())
	}
	if f.issuedCert != nil {
		t.Fatal("a refused attestation must not rotate the credential")
	}

	// The right chain (same root as the configured pool, challenge = the issued nonce)
	// carries the verified level into the new credential.
	rr = agentDo(h2, http.MethodPost, "/v1/agent/credentials/renew",
		`{"csr_der":"`+csrB64+`","renewal_nonce":"`+begin.RenewalNonce+`","attestation_chain":`+jsonString(goodChain)+`}`, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("renew: %d %s", rr.Code, rr.Body.String())
	}
	if f.issuedCert == nil || f.issuedCert.KeySecurityLevel != "trusted_environment" || f.issuedCert.Attestation == "" {
		t.Fatalf("attestation not recorded: %+v", f.issuedCert)
	}

	// A consumed nonce (single use) is refused on the next renewal.
	f.nonceErr = errNonceUsed
	rr = agentDo(h2, http.MethodPost, "/v1/agent/credentials/renew",
		`{"csr_der":"`+csrB64+`","renewal_nonce":"`+begin.RenewalNonce+`","attestation_chain":`+jsonString(goodChain)+`}`, "cred")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("replayed nonce: %d %s", rr.Code, rr.Body.String())
	}
}
