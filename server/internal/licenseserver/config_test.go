package licenseserver

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigTrustedProxies(t *testing.T) {
	conf := filepath.Join(t.TempDir(), "ls.conf")
	if err := os.WriteFile(conf, []byte("# empty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CENDORYX_CENTRAL_CONFIG", "")
	t.Setenv("CENDORYX_CENTRAL_DATABASE_URL", "postgres://cendoryx_license:pw@127.0.0.1:5432/cendoryx_central?sslmode=disable")
	t.Setenv("CENDORYX_CENTRAL_MASTER_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	t.Setenv("CENDORYX_CENTRAL_TRUSTED_PROXIES", "172.29.0.0/24, 127.0.0.1")

	cfg, _, err := LoadConfig(conf)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(cfg.TrustedProxies) != 2 {
		t.Fatalf("TrustedProxies len = %d, want 2", len(cfg.TrustedProxies))
	}

	t.Setenv("CENDORYX_CENTRAL_TRUSTED_PROXIES", "bad-cidr")
	if _, _, err := LoadConfig(conf); err == nil {
		t.Fatal("expected invalid CENDORYX_CENTRAL_TRUSTED_PROXIES error")
	}
}
