package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/config"
	"github.com/cendoryx/cendoryx/server/internal/settings"
)

func testCertAndKeyPEM(t *testing.T, cn string) (certPEM, combinedPEM string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(101),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	kPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	return cPEM, kPEM + "\n" + cPEM
}

func TestNetworkStatusStaticTLSExtractsPublicCertsOnly(t *testing.T) {
	dir := t.TempDir()
	_, combined := testCertAndKeyPEM(t, "Cendoryx Static TLS CA")
	extraCA, _ := testCertAndKeyPEM(t, "Cendoryx Extra APK CA")

	tlsPath := filepath.Join(dir, "server-combined.pem")
	if err := os.WriteFile(tlsPath, []byte(combined), 0o600); err != nil {
		t.Fatal(err)
	}
	apkCAPath := filepath.Join(dir, "apk-ca.pem")
	if err := os.WriteFile(apkCAPath, []byte(extraCA), 0o600); err != nil {
		t.Fatal(err)
	}

	svc := settings.New(nil, nil, settings.Defaults())
	cfg := config.Config{
		ListenAddr:     "0.0.0.0:19443",
		TLSCertFile:    tlsPath,
		AgentAPKCAFile: apkCAPath,
		AgentSPKIPins:  []string{"9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70="},
	}

	st := networkStatus(cfg, svc, nil)()
	if st.ManagedPKI {
		t.Fatal("expected ManagedPKI=false for static TLS")
	}
	if !st.StaticTLS {
		t.Fatal("expected StaticTLS=true")
	}
	if st.ServerCAPEMError != "" {
		t.Fatalf("unexpected ServerCAPEMError: %s", st.ServerCAPEMError)
	}
	if strings.Contains(st.ServerCAPEM, "PRIVATE KEY") {
		t.Fatal("ServerCAPEM must NEVER contain private keys")
	}
	if strings.Count(st.ServerCAPEM, "BEGIN CERTIFICATE") != 2 {
		t.Fatalf("expected 2 deduplicated public certs, got:\n%s", st.ServerCAPEM)
	}

	// Missing static TLS cert file sets ServerCAPEMError and leaves ServerCAPEM empty.
	badCfg := config.Config{
		ListenAddr:  "0.0.0.0:19443",
		TLSCertFile: filepath.Join(dir, "missing.pem"),
	}
	badSt := networkStatus(badCfg, svc, nil)()
	if !badSt.StaticTLS || badSt.ServerCAPEM != "" || badSt.ServerCAPEMError == "" {
		t.Fatalf("expected missing cert diagnostics, got static=%v pem=%q err=%q", badSt.StaticTLS, badSt.ServerCAPEM, badSt.ServerCAPEMError)
	}
}
