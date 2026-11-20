package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// requestTimeout bounds every call: a stuck server or a half-open factory Wi-Fi link must
// never hang the agent loop.
const requestTimeout = 45 * time.Second

// parsePins validates the provisioning pins: base64 (std or URL) SHA-256, at most three,
// the same rules as the Android agent (PinnedTrust.parsePins).
func parsePins(raw []string) ([][]byte, error) {
	out := [][]byte{}
	for _, text := range raw {
		if text == "" {
			continue
		}
		b, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			b, err = base64.URLEncoding.DecodeString(text)
		}
		if err != nil {
			return nil, errors.New("pin is not base64")
		}
		if len(b) != sha256.Size {
			return nil, errors.New("pin must be 32 bytes of SHA-256")
		}
		out = append(out, b)
		if len(out) > 3 {
			return nil, errors.New("at most 3 pins are accepted")
		}
	}
	return out, nil
}

// spkiPin is the pin of one certificate: base64 SHA-256 of its SubjectPublicKeyInfo.
func spkiPin(cert *x509.Certificate) []byte {
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return sum[:]
}

// verifyPinned is the pin-only trust decision (ADR 0042): the system store is not
// consulted. The presented chain must contain a certificate whose SPKI is pinned, the leaf
// must chain to it cryptographically, and the leaf must be valid for the host name.
func verifyPinned(chain []*x509.Certificate, pins [][]byte, host string, now time.Time) error {
	if len(chain) == 0 {
		return errors.New("server presented no certificate")
	}
	roots := x509.NewCertPool()
	inter := x509.NewCertPool()
	anchored := false
	for _, c := range chain {
		pinned := false
		for _, p := range pins {
			if bytes.Equal(spkiPin(c), p) {
				pinned = true
				break
			}
		}
		if pinned {
			roots.AddCert(c)
			anchored = true
		} else {
			inter.AddCert(c)
		}
	}
	if !anchored {
		return errors.New("server certificate chain matches no pinned key")
	}
	leaf := chain[0]
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, DNSName: host, CurrentTime: now,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		return fmt.Errorf("server certificate does not verify against the pinned key: %w", err)
	}
	return nil
}

// newClient builds the HTTP client for one agent state: TLS 1.2+, pin-only or system trust,
// the client certificate when the device has one, and a hard per-request timeout.
func newClient(s agentState) (*http.Client, error) {
	u, err := url.Parse(s.Server)
	if err != nil {
		return nil, err
	}
	pins, err := parsePins(s.Pins)
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()}
	if len(pins) > 0 {
		host := u.Hostname()
		// InsecureSkipVerify only disables the system-store check; VerifyConnection then
		// applies the stricter pin-only verification on every handshake.
		cfg.InsecureSkipVerify = true
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			return verifyPinned(cs.PeerCertificates, pins, host, time.Now())
		}
	}
	if s.CertPEM != "" && s.KeyPEM != "" {
		pair, err := tls.X509KeyPair([]byte(s.CertPEM), []byte(s.KeyPEM))
		if err != nil {
			return nil, fmt.Errorf("stored client certificate is unusable: %w", err)
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	return &http.Client{
		Timeout: requestTimeout,
		Transport: &http.Transport{
			TLSClientConfig: cfg, Proxy: http.ProxyFromEnvironment,
			TLSHandshakeTimeout: 15 * time.Second, ResponseHeaderTimeout: 30 * time.Second,
			IdleConnTimeout: 90 * time.Second, ForceAttemptHTTP2: true,
		},
		// Never follow a redirect with credentials attached to another place.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// newKeyAndCSR creates the device key (ECDSA P-256) and a PKCS#10 request for it. The key
// is software-held: Windows has no attestation path here yet, so the server records the
// level as "software", never higher.
func newKeyAndCSR(deviceKey string) (keyPEM string, csrB64 string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: deviceKey}, SignatureAlgorithm: x509.ECDSAWithSHA256,
	}, key)
	if err != nil {
		return "", "", err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})), base64.StdEncoding.EncodeToString(csr), nil
}

type httpResp struct {
	Code int
	Body []byte
}

func doJSON(ctx context.Context, c *http.Client, method, url, auth string, body any) (httpResp, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return httpResp{}, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return httpResp{}, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := c.Do(req)
	if err != nil {
		return httpResp{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return httpResp{Code: resp.StatusCode, Body: raw}, nil
}
