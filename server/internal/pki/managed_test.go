package pki

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

func testBox(t *testing.T) *secretbox.Box {
	t.Helper()
	k, err := secretbox.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	b, err := secretbox.New(k)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A fresh data dir gets both CAs; a second open loads the same ones (same pins), and no
// private key is ever written in the clear.
func TestManagedCreatesOnceAndReloadsTheSameCAs(t *testing.T) {
	dir := t.TempDir()
	box := testBox(t)
	m1, created, err := OpenManaged(dir, box, time.Now)
	if err != nil || !created {
		t.Fatalf("open: created=%v err=%v", created, err)
	}
	m2, created, err := OpenManaged(dir, box, time.Now)
	if err != nil || created {
		t.Fatalf("reopen: created=%v err=%v", created, err)
	}
	if strings.Join(m1.Pins(), ",") != strings.Join(m2.Pins(), ",") || len(m1.Pins()) != 1 {
		t.Fatalf("pins differ after reload: %v vs %v", m1.Pins(), m2.Pins())
	}
	if m1.DeviceIssuer().cert.SerialNumber.Cmp(m2.DeviceIssuer().cert.SerialNumber) != 0 {
		t.Fatal("device CA changed after reload")
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "pki"))
	if len(entries) != 4 {
		t.Fatalf("want 4 files in pki/, got %d", len(entries))
	}
	for _, e := range entries {
		raw, _ := os.ReadFile(filepath.Join(dir, "pki", e.Name()))
		if strings.Contains(string(raw), "PRIVATE KEY") {
			t.Fatalf("%s holds a plaintext private key", e.Name())
		}
	}
}

// A different master key cannot open the CA keys: a clear error, never a fresh CA that
// would silently strand every enrolled device.
func TestManagedRefusesAnotherMasterKey(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := OpenManaged(dir, testBox(t), time.Now); err != nil {
		t.Fatal(err)
	}
	_, _, err := OpenManaged(dir, testBox(t), time.Now)
	if !errors.Is(err, secretbox.ErrWrongKey) {
		t.Fatalf("want ErrWrongKey, got %v", err)
	}
}

// The pin the token carries is the SHA-256 of the Agent Server CA's SPKI, and the served
// chain contains that CA, so a pinned agent accepts it.
func TestManagedPinMatchesTheServedChain(t *testing.T) {
	m, _, err := OpenManaged(t.TempDir(), testBox(t), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetHosts([]string{"mdm-agent.example.com"}); err != nil {
		t.Fatal(err)
	}
	c, err := m.GetCertificate(&tls.ClientHelloInfo{ServerName: "mdm-agent.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Certificate) != 2 {
		t.Fatalf("chain length %d, want leaf + CA", len(c.Certificate))
	}
	ca, _ := x509.ParseCertificate(c.Certificate[1])
	sum := sha256.Sum256(ca.RawSubjectPublicKeyInfo)
	if got := base64.StdEncoding.EncodeToString(sum[:]); got != m.Pins()[0] {
		t.Fatalf("pin %s does not match served CA %s", m.Pins()[0], got)
	}
	leaf, _ := x509.ParseCertificate(c.Certificate[0])
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "mdm-agent.example.com", KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		t.Fatalf("leaf does not verify for the agent host: %v", err)
	}
	if err := leaf.VerifyHostname("127.0.0.1"); err != nil {
		t.Fatalf("loopback is always on the leaf (adb reverse, local proxy): %v", err)
	}
}

// Changing the agent hostname issues a new leaf at once; the running listener serves it on
// the next handshake, without a restart.
func TestManagedNewHostnameServesANewLeafWithoutRestart(t *testing.T) {
	m, _, err := OpenManaged(t.TempDir(), testBox(t), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetHosts([]string{"old.example.com"}); err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{GetCertificate: m.GetCertificate, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.(*tls.Conn).Handshake()
			_ = c.Close()
		}
	}()
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(m.ServerCAPEM())
	dial := func(name string) error {
		c, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", ln.Addr().String(), &tls.Config{RootCAs: pool, ServerName: name})
		if err == nil {
			_ = c.Close()
		}
		return err
	}
	if err := dial("old.example.com"); err != nil {
		t.Fatalf("old host: %v", err)
	}
	if err := dial("new.example.com"); err == nil {
		t.Fatal("new host verified before the change")
	}
	changed, err := m.SetHosts([]string{"new.example.com"})
	if err != nil || !changed {
		t.Fatalf("set hosts: changed=%v err=%v", changed, err)
	}
	if err := dial("new.example.com"); err != nil {
		t.Fatalf("new host after the change: %v", err)
	}
	if changed, _ := m.SetHosts([]string{"new.example.com"}); changed {
		t.Fatal("the same hosts must not reissue the leaf")
	}
}

// A leaf close to expiry is renewed on the next handshake.
func TestManagedRenewsALeafNearExpiry(t *testing.T) {
	now := time.Now()
	clock := func() time.Time { return now }
	m, _, err := OpenManaged(t.TempDir(), testBox(t), clock)
	if err != nil {
		t.Fatal(err)
	}
	first := m.LeafNotAfter()
	now = now.Add(LeafValidity - LeafRenewBefore + time.Hour)
	if _, err := m.GetCertificate(&tls.ClientHelloInfo{}); err != nil {
		t.Fatal(err)
	}
	if !m.LeafNotAfter().After(first) {
		t.Fatalf("leaf not renewed: %v then %v", first, m.LeafNotAfter())
	}
}

func TestManagedRejectsBadHosts(t *testing.T) {
	m, _, err := OpenManaged(t.TempDir(), testBox(t), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"bad host", "https://x.example", "x.example/path"} {
		if _, err := m.SetHosts([]string{h}); err == nil {
			t.Fatalf("%q accepted", h)
		}
	}
}
