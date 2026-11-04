package attestation

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func statusTestCert(t *testing.T, serialHex string) *x509.Certificate {
	t.Helper()
	raw := make([]byte, len(serialHex)/2)
	for i := 0; i < len(raw); i++ {
		hi := hexNibble(serialHex[i*2])
		lo := hexNibble(serialHex[i*2+1])
		raw[i] = hi<<4 | lo
	}
	tmpl := &x509.Certificate{
		SerialNumber: new(big.Int).SetBytes(raw),
		Subject:      pkix.Name{CommonName: "attested key"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func hexNibble(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10
	}
	return 0
}

func TestRevocationListFailsOnRevokedAndSuspended(t *testing.T) {
	list, err := LoadRevocationStatus([]byte(`{"entries":{
		"2c8cdddfd5e03bfc":{"status":"REVOKED","reason":"KEY_COMPROMISE"},
		"c8966fcb2fbb0d7a":{"status":"SUSPENDED","reason":"SOFTWARE_FLAW"},
		"deadbeef":{"status":"VALID"}
	}}`))
	if err != nil {
		t.Fatal(err)
	}
	revoked := statusTestCert(t, "2C8CDDDFD5E03BFC") // case-insensitive on purpose
	if err := list.Check([]*x509.Certificate{revoked}); err == nil || !strings.Contains(err.Error(), "REVOKED") {
		t.Fatalf("revoked serial must fail: %v", err)
	}
	suspended := statusTestCert(t, "c8966fcb2fbb0d7a")
	if err := list.Check([]*x509.Certificate{suspended}); err == nil {
		t.Fatal("suspended serial must fail")
	}
	clean := statusTestCert(t, "0123456789abcdef")
	if err := list.Check([]*x509.Certificate{clean}); err != nil {
		t.Fatalf("unknown serial must pass: %v", err)
	}
	// The live Google file keys entries by DECIMAL serial; both forms must match.
	decCert := statusTestCert(t, "ff")
	decList, err := LoadRevocationStatus([]byte(`{"entries":{"255":{"status":"REVOKED"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := decList.Check([]*x509.Certificate{decCert}); err == nil {
		t.Fatal("a decimal-keyed revoked serial must fail")
	}
	// A nil list checks nothing (feature off).
	var none *RevocationList
	if err := none.Check([]*x509.Certificate{revoked}); err != nil {
		t.Fatalf("nil list must pass: %v", err)
	}
}

func TestRevocationListAcceptsAnEmptyFile(t *testing.T) {
	list, err := LoadRevocationStatus([]byte(`{"entries":{}}`))
	if err != nil {
		t.Fatalf("empty list: %v", err)
	}
	if err := list.Check([]*x509.Certificate{statusTestCert(t, "ff")}); err != nil {
		t.Fatalf("empty list must pass: %v", err)
	}
	if _, err := LoadRevocationStatus([]byte(`not json`)); err == nil {
		t.Fatal("garbage must not parse")
	}
}

func TestStatusCacheReportsUnavailableUntilAListLoads(t *testing.T) {
	revoked := statusTestCert(t, "2c8cdddfd5e03bfc")
	cache := NewStatusCache(nil)
	if err := cache.Check([]*x509.Certificate{revoked}); !errors.Is(err, ErrStatusUnavailable) {
		t.Fatalf("empty cache must report unavailable: %v", err)
	}
	list, err := LoadRevocationStatus([]byte(`{"entries":{"2c8cdddfd5e03bfc":{"status":"REVOKED"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	cache.Replace(list)
	if err := cache.Check([]*x509.Certificate{revoked}); err == nil {
		t.Fatal("a revoked serial must fail once the list is in force")
	}
	var nilCache *StatusCache
	if err := nilCache.Check([]*x509.Certificate{revoked}); err != nil {
		t.Fatalf("nil cache must pass: %v", err)
	}
}

func TestStatusRefresherLoadsAndKeepsTheLastGoodList(t *testing.T) {
	revoked := statusTestCert(t, "2c8cdddfd5e03bfc")
	var fail atomic.Bool
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"entries":{"2c8cdddfd5e03bfc":{"status":"REVOKED"}}}`))
	}))
	defer srv.Close()

	cache := NewStatusCache(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go StartStatusRefresher(ctx, srv.URL, 20*time.Millisecond, cache)
	deadline := time.Now().Add(3 * time.Second)
	for cache.Current() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := cache.Check([]*x509.Certificate{revoked}); err == nil {
		t.Fatal("the refreshed list must be in force")
	}
	// A failing refresh keeps the previous list: a network blip must not disable checks.
	fail.Store(true)
	time.Sleep(80 * time.Millisecond)
	if cache.Current() == nil {
		t.Fatal("a failed refresh must keep the last good list")
	}
	if hits.Load() < 2 {
		t.Fatalf("expected repeated refreshes, got %d", hits.Load())
	}
}
