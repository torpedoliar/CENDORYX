package httpapi

import (
	"net/http/httptest"
	"testing"
)

// The QR must name the device listener and carry its pins: the dashboard request that
// issues the token comes through the proxy (http, dashboard host), not the agent listener.
func TestServerAddressPrefersTheConfiguredDeviceListener(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/enrollment-tokens", nil)
	r.Host = "dashboard.example"
	if got := serverAddress(r, Options{}); got != "http://dashboard.example" {
		t.Fatalf("derived = %q", got)
	}
	if got := serverAddress(r, Options{AgentPublicURL: "https://mdm.example:8443"}); got != "https://mdm.example:8443" {
		t.Fatalf("configured = %q", got)
	}
}

func TestSecureCookieCanBeForced(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/auth/login", nil)
	r.Header.Set("X-Forwarded-Proto", "http") // a proxy chain that rewrote the scheme
	if secureCookie(r, Options{}) {
		t.Fatal("plain http marked Secure without the option")
	}
	if !secureCookie(r, Options{ForceSecureCookie: true}) {
		t.Fatal("ForceSecureCookie ignored")
	}
}
