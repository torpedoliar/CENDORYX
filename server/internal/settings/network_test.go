package settings

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// The network settings (Task 3) round-trip and derive what the listener, the tokens and
// the client-IP logic need.
func TestNetworkSettingsDeriveTheAgentURLLeafHostsAndProxies(t *testing.T) {
	be := &memBackend{rows: map[string][]byte{}}
	svc := New(be, newBox(t), Defaults())
	_, err := svc.Apply(context.Background(), Patch{
		DashboardURL: str("https://mdm.example.com"), DashboardInternalURL: str("http://10.0.0.5:8080"),
		AgentHost: str("mdm-agent.example.com"), AgentExtraHosts: str("cendoryx.lan, 10.0.0.5"),
		TrustedProxies: str("10.0.0.2, 192.168.10.0/24"), EnrollPerTokenPerMinute: num(50),
	}, "admin:test", store.SettingsAudit{})
	if err != nil {
		t.Fatal(err)
	}
	c := svc.Current()
	if got := c.AgentPublicURL(); got != "https://mdm-agent.example.com:8443" {
		t.Fatalf("agent url = %q", got)
	}
	hosts := c.AgentLeafHosts()
	for _, want := range []string{"mdm-agent.example.com", "cendoryx.lan", "10.0.0.5", "mdm.example.com"} {
		if !slices.Contains(hosts, want) {
			t.Fatalf("leaf hosts %v miss %s", hosts, want)
		}
	}
	want := []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32"), netip.MustParsePrefix("192.168.10.0/24")}
	if got := c.TrustedProxyPrefixes(); !slices.Equal(got, want) {
		t.Fatalf("proxies = %v", got)
	}
	if !c.DashboardHTTPS() {
		t.Fatal("https dashboard must make the cookie Secure")
	}
	if pub := svc.Public(); pub.AgentHost != "mdm-agent.example.com" || pub.EnrollPerTokenPerMinute != 50 || pub.EnrollGlobalPerMinute != 1200 {
		t.Fatalf("public = %+v", pub)
	}
	// An explicit port wins.
	if _, err := svc.Apply(context.Background(), Patch{AgentHost: str("proxy.example.com:9443")}, "admin:test", store.SettingsAudit{}); err != nil {
		t.Fatal(err)
	}
	if got := svc.Current().AgentPublicURL(); got != "https://proxy.example.com:9443" {
		t.Fatalf("agent url = %q", got)
	}
}

func TestNetworkSettingsRejectBadValues(t *testing.T) {
	be := &memBackend{rows: map[string][]byte{}}
	svc := New(be, newBox(t), Defaults())
	for name, p := range map[string]Patch{
		"url with path":     {DashboardURL: str("https://mdm.example.com/app")},
		"url ftp":           {DashboardURL: str("ftp://mdm.example.com")},
		"agent bad port":    {AgentHost: str("mdm.example.com:99999")},
		"agent with scheme": {AgentHost: str("https://mdm.example.com")},
		"proxy junk":        {TrustedProxies: str("10.0.0.1, not-an-ip")},
		"extra host junk":   {AgentExtraHosts: str("bad host!")},
		"global < token":    {EnrollPerTokenPerMinute: num(5000), EnrollGlobalPerMinute: num(100)},
	} {
		var ve *ValidationError
		if _, err := svc.Apply(context.Background(), p, "admin:test", store.SettingsAudit{}); !errors.As(err, &ve) {
			t.Errorf("%s: err = %v, want ValidationError", name, err)
		}
	}
	if be.writes != 0 {
		t.Fatalf("an invalid patch wrote %d times", be.writes)
	}
}

// A base snapshot built before the enrollment limits existed still loads and validates.
func TestBaseWithoutNewKeysGetsDefaults(t *testing.T) {
	svc := New(&memBackend{rows: map[string][]byte{}}, nil, Snapshot{SessionHours: 8})
	if err := svc.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c := svc.Current(); c.EnrollPerTokenPerMinute != 300 || c.LoginMaxAttempts != 5 {
		t.Fatalf("defaults not filled: %+v", c)
	}
}
