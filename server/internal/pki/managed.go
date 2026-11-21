package pki

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

// Managed PKI (pilot plan Task 3, ADR 0057): the installation creates its own Agent Server
// CA and Device Issuing CA in the data dir on first start, with the private keys sealed
// under the master key. The agent listener's leaf is issued in memory for the configured
// hostnames and renewed before it expires, so nobody ever handles a certificate file and
// the pins in every QR stay valid for the life of the CA.
const (
	CAValidity      = 20 * 365 * 24 * time.Hour
	LeafValidity    = 90 * 24 * time.Hour
	LeafRenewBefore = 30 * 24 * time.Hour
)

const (
	serverCAName = "agent-server-ca"
	deviceCAName = "device-ca"
)

// Managed holds the two CAs and the current listener leaf.
type Managed struct {
	serverCA  *x509.Certificate
	serverKey *ecdsa.PrivateKey
	device    *Issuer
	now       func() time.Time

	mu    sync.RWMutex
	hosts []string
	leaf  *tls.Certificate
	until time.Time
}

// OpenManaged loads the CAs from dir/pki, creating them when the directory holds none.
// created reports a first start. A key that does not open under box is an error, never a
// reason to mint new CAs: that would silently strand every enrolled device.
func OpenManaged(dir string, box *secretbox.Box, now func() time.Time) (m *Managed, created bool, err error) {
	if box == nil {
		return nil, false, errors.New("pki: the managed CAs need a master key")
	}
	if now == nil {
		now = time.Now
	}
	pkiDir := filepath.Join(dir, "pki")
	if err := os.MkdirAll(pkiDir, 0o700); err != nil {
		return nil, false, fmt.Errorf("pki: create %s: %w", pkiDir, err)
	}
	m = &Managed{now: now}
	sCert, sKey, c1, err := loadOrCreateCA(pkiDir, serverCAName, "Cendoryx Agent Server CA", box, now())
	if err != nil {
		return nil, false, err
	}
	dCert, dKey, c2, err := loadOrCreateCA(pkiDir, deviceCAName, "Cendoryx Device Issuing CA", box, now())
	if err != nil {
		return nil, false, err
	}
	m.serverCA, m.serverKey = sCert, sKey
	m.device = &Issuer{cert: dCert, key: dKey}
	if err := m.issueLeaf(nil); err != nil {
		return nil, false, err
	}
	return m, c1 || c2, nil
}

func loadOrCreateCA(dir, name, cn string, box *secretbox.Box, now time.Time) (*x509.Certificate, *ecdsa.PrivateKey, bool, error) {
	certPath := filepath.Join(dir, name+".pem")
	keyPath := filepath.Join(dir, name+".key.sealed")
	label := "pki/" + name
	certPEM, certErr := os.ReadFile(certPath)
	sealed, keyErr := os.ReadFile(keyPath)
	switch {
	case certErr == nil && keyErr == nil:
		block, _ := pem.Decode(certPEM)
		if block == nil {
			return nil, nil, false, fmt.Errorf("pki: %s is not a PEM certificate", certPath)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, nil, false, fmt.Errorf("pki: %s: %w", certPath, err)
		}
		der, err := box.Open(strings.TrimSpace(string(sealed)), label)
		if err != nil {
			return nil, nil, false, fmt.Errorf("pki: %s: %w (wrong bootstrap file?)", keyPath, err)
		}
		key, err := x509.ParseECPrivateKey(der)
		if err != nil {
			return nil, nil, false, fmt.Errorf("pki: %s: %w", keyPath, err)
		}
		if !key.PublicKey.Equal(cert.PublicKey) {
			return nil, nil, false, fmt.Errorf("pki: %s does not belong to %s", keyPath, certPath)
		}
		return cert, key, false, nil
	case os.IsNotExist(certErr) && os.IsNotExist(keyErr):
	default:
		// One file without the other is a damaged data dir; regenerating would replace a CA
		// devices already pin.
		return nil, nil, false, fmt.Errorf("pki: %s is incomplete (certificate and sealed key must both exist)", name)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, false, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          randomSerial(),
		Subject:               pkix.Name{CommonName: cn, Organization: []string{"Cendoryx"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(CAValidity),
		IsCA:                  true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, false, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, false, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, false, err
	}
	s, err := box.Seal(keyDER, label)
	if err != nil {
		return nil, nil, false, err
	}
	// Key first: a crash between the writes leaves "key without certificate", which the
	// next start reports instead of minting a CA over it.
	if err := writeFileAtomic(keyPath, []byte(s+"\n")); err != nil {
		return nil, nil, false, err
	}
	if err := writeFileAtomic(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})); err != nil {
		return nil, nil, false, err
	}
	return cert, key, true, nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func randomSerial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return big.NewInt(time.Now().UnixNano())
	}
	return n.Add(n, big.NewInt(1))
}

var hostnameRE = regexp.MustCompile(`^(?i)[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// ValidHost reports whether h is a DNS name or IP address usable as a certificate SAN.
func ValidHost(h string) bool {
	if net.ParseIP(h) != nil {
		return true
	}
	return len(h) <= 253 && hostnameRE.MatchString(h)
}

// alwaysOnLeaf are names every leaf carries: the local TCP proxy, adb reverse and the
// health probe on the server itself reach the listener by loopback.
var alwaysOnLeaf = []string{"localhost", "127.0.0.1", "::1"}

// SetHosts sets the names the agent listener answers for and issues a new leaf when they
// changed. The running listener serves the new leaf on its next handshake.
func (m *Managed) SetHosts(hosts []string) (changed bool, err error) {
	var clean []string
	for _, h := range hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		if !ValidHost(h) {
			return false, fmt.Errorf("pki: %q is not a hostname or IP address", h)
		}
		clean = append(clean, h)
	}
	clean = normaliseHosts(clean)
	m.mu.RLock()
	same := slices.Equal(clean, m.hosts)
	m.mu.RUnlock()
	if same {
		return false, nil
	}
	return true, m.issueLeaf(clean)
}

func normaliseHosts(hosts []string) []string {
	out := append([]string{}, hosts...)
	for _, h := range alwaysOnLeaf {
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (m *Managed) issueLeaf(hosts []string) error {
	if hosts == nil {
		m.mu.RLock()
		hosts = m.hosts
		m.mu.RUnlock()
		if hosts == nil {
			hosts = normaliseHosts(nil)
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	now := m.now()
	tmpl := &x509.Certificate{
		SerialNumber:          randomSerial(),
		Subject:               pkix.Name{CommonName: leafCommonName(hosts), Organization: []string{"Cendoryx"}},
		NotBefore:             now.Add(-NotBeforeLag),
		NotAfter:              now.Add(LeafValidity),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, m.serverCA, &key.PublicKey, m.serverKey)
	if err != nil {
		return fmt.Errorf("pki: issue listener certificate: %w", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return err
	}
	c := &tls.Certificate{Certificate: [][]byte{der, m.serverCA.Raw}, PrivateKey: key, Leaf: leaf}
	m.mu.Lock()
	m.hosts, m.leaf, m.until = hosts, c, leaf.NotAfter
	m.mu.Unlock()
	return nil
}

func leafCommonName(hosts []string) string {
	for _, h := range hosts {
		if !slices.Contains(alwaysOnLeaf, h) {
			return h
		}
	}
	return "localhost"
}

// GetCertificate is the listener's tls.Config hook. It renews the leaf when it is within
// LeafRenewBefore of expiry, so a server that runs for years never serves an expired one.
func (m *Managed) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	m.mu.RLock()
	c, until := m.leaf, m.until
	m.mu.RUnlock()
	if m.now().Add(LeafRenewBefore).After(until) {
		if err := m.issueLeaf(nil); err != nil {
			if c != nil {
				return c, nil // keep serving the old leaf; the next handshake retries
			}
			return nil, err
		}
		m.mu.RLock()
		c = m.leaf
		m.mu.RUnlock()
	}
	return c, nil
}

// Pins are the SPKI pins enrollment tokens carry: base64 SHA-256 of the Agent Server CA's
// SubjectPublicKeyInfo (ADR 0042). Pinning the CA survives every leaf renewal.
func (m *Managed) Pins() []string {
	sum := sha256.Sum256(m.serverCA.RawSubjectPublicKeyInfo)
	return []string{base64.StdEncoding.EncodeToString(sum[:])}
}

// DeviceIssuer signs device client certificates.
func (m *Managed) DeviceIssuer() *Issuer { return m.device }

// DeviceCAPool verifies device client certificates on the listener.
func (m *Managed) DeviceCAPool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(m.device.cert)
	return p
}

// ServerCAPEM is the Agent Server CA certificate (public), for download and diagnostics.
func (m *Managed) ServerCAPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: m.serverCA.Raw})
}

// ServerCANotAfter, DeviceCANotAfter and LeafNotAfter feed the certificate health card.
func (m *Managed) ServerCANotAfter() time.Time { return m.serverCA.NotAfter }
func (m *Managed) DeviceCANotAfter() time.Time { return m.device.cert.NotAfter }
func (m *Managed) LeafNotAfter() time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.until
}

// LeafHosts are the names on the current leaf.
func (m *Managed) LeafHosts() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]string{}, m.hosts...)
}
