package httpapi

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeNetwork struct {
	url       string
	pins      []string
	proxies   []netip.Prefix
	https     bool
	dashboard string
}

func (f fakeNetwork) AgentPublicURL() string         { return f.url }
func (f fakeNetwork) AgentSPKIPins() []string        { return f.pins }
func (f fakeNetwork) TrustedProxies() []netip.Prefix { return f.proxies }
func (f fakeNetwork) DashboardHTTPS() bool           { return f.https }
func (f fakeNetwork) DashboardURL() string           { return f.dashboard }

// 300 devices behind one address (a site NAT, or every device through the stream proxy)
// enroll in one burst with the default limits; the per-token bucket only stops one token
// being hammered, and a fresh token is unaffected.
func TestThreeHundredEnrollmentsFromOneAddressPass(t *testing.T) {
	f := &fakeAgentEnroll{out: store.EnrolledDevice{DeviceID: "dev-1", Credential: "c", CredentialUntil: time.Now().Add(time.Hour)}}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now,
		EnrollLimiter: ratelimit.New(300, 300), EnrollCeiling: ratelimit.New(1200, 1200)})
	for i := 0; i < 300; i++ {
		if rr := enrollPost(h, "batch-token", `{"device_key":"TC22-`+strconv.Itoa(i)+`"}`); rr.Code != http.StatusCreated {
			t.Fatalf("enrollment %d = %d, want 201", i, rr.Code)
		}
	}
	if rr := enrollPost(h, "batch-token", `{"device_key":"TC22-extra"}`); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("301st on one token = %d, want 429", rr.Code)
	}
	if rr := enrollPost(h, "other-token", `{"device_key":"TC22-other"}`); rr.Code != http.StatusCreated {
		t.Fatalf("another token = %d, want 201", rr.Code)
	}
}

// The global ceiling stops a flood of different tokens.
func TestEnrollmentCeilingStopsManyTokens(t *testing.T) {
	f := &fakeAgentEnroll{err: store.ErrEnrollmentNotFound}
	h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now,
		EnrollLimiter: ratelimit.New(300, 300), EnrollCeiling: ratelimit.New(10, 10)})
	for i := 0; i < 10; i++ {
		if rr := enrollPost(h, "guess-"+strconv.Itoa(i), `{"device_key":"x"}`); rr.Code != http.StatusForbidden {
			t.Fatalf("guess %d = %d, want 403", i, rr.Code)
		}
	}
	if rr := enrollPost(h, "guess-11", `{"device_key":"x"}`); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("over the ceiling = %d, want 429", rr.Code)
	}
}

// The client behind trusted proxies is the first untrusted address from the right; a
// caller that is not a trusted proxy is itself the client whatever it claims.
func TestClientIPFromTrustedProxies(t *testing.T) {
	opts := Options{Network: fakeNetwork{proxies: []netip.Prefix{
		netip.MustParsePrefix("10.0.0.2/32"), netip.MustParsePrefix("192.168.10.0/24")}}}
	cases := []struct {
		name, peer, xff, want string
		tls                   bool
	}{
		{"through zoraxy", "10.0.0.2:5000", "203.0.113.7", "203.0.113.7", false},
		{"two trusted hops", "10.0.0.2:5000", "198.51.100.1, 203.0.113.7, 192.168.10.9", "203.0.113.7", false},
		{"spoofed left entries ignored", "10.0.0.2:5000", "1.2.3.4, 203.0.113.7", "203.0.113.7", false},
		{"direct caller cannot spoof", "203.0.113.50:5000", "1.2.3.4", "203.0.113.50", false},
		{"junk falls back to the peer", "10.0.0.2:5000", "not-an-ip", "10.0.0.2", false},
		{"no header is the proxy itself", "10.0.0.2:5000", "", "10.0.0.2", false},
		{"ipv4-mapped peer", "[::ffff:10.0.0.2]:5000", "203.0.113.7", "203.0.113.7", false},
		{"tls listener never reads the header", "10.0.0.2:5000", "203.0.113.7", "10.0.0.2", true},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = c.peer
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if c.tls {
			r.TLS = &tls.ConnectionState{}
		}
		if got := clientKey(r, opts); got != c.want {
			t.Errorf("%s: client = %s, want %s", c.name, got, c.want)
		}
	}
	// The list wins over the hop count.
	opts.TrustProxy, opts.TrustProxyHops = true, 2
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "203.0.113.50:5000"
	r.Header.Set("X-Forwarded-For", "1.2.3.4, 5.6.7.8")
	if got := clientKey(r, opts); got != "203.0.113.50" {
		t.Fatalf("hop count overrode the trusted list: %s", got)
	}
}

// New tokens carry the live agent URL and the managed pins; without live values the
// static configuration still applies.
func TestTokensUseTheLiveAgentURLAndPins(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "http://dash.local/v1/enrollment-tokens", nil)
	live := Options{AgentPublicURL: "https://static.example:8443", AgentSPKIPins: []string{"static"},
		Network: fakeNetwork{url: "https://mdm-agent.example.com:8443", pins: []string{"managed"}}}
	if got := serverAddress(r, live); got != "https://mdm-agent.example.com:8443" {
		t.Fatalf("server = %s", got)
	}
	if got := live.agentPins(); len(got) != 1 || got[0] != "managed" {
		t.Fatalf("pins = %v", got)
	}
	fallback := Options{AgentPublicURL: "https://static.example:8443", AgentSPKIPins: []string{"static"}, Network: fakeNetwork{}}
	if got := serverAddress(r, fallback); got != "https://static.example:8443" {
		t.Fatalf("fallback server = %s", got)
	}
	if got := fallback.agentPins(); len(got) != 1 || got[0] != "static" {
		t.Fatalf("fallback pins = %v", got)
	}
}

// An https dashboard URL makes the cookie Secure even on the plain-HTTP listener behind
// the proxy, whatever X-Forwarded-Proto says.
func TestHTTPSDashboardURLMakesTheCookieSecure(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "http://10.0.0.5:8080/v1/auth/login", nil)
	if secureCookie(r, Options{Network: fakeNetwork{}}) {
		t.Fatal("plain http without an https dashboard URL must not be Secure")
	}
	r.Header.Set("X-Forwarded-Proto", "http")
	if !secureCookie(r, Options{Network: fakeNetwork{https: true}}) {
		t.Fatal("https dashboard URL must force Secure")
	}
}

// The network status is for instance admins only.
func TestNetworkStatusIsForInstanceAdmins(t *testing.T) {
	for _, admin := range []bool{false, true} {
		h, c, _ := instanceSettingsServerWith(t, admin, func(o *Options) {
			o.Network = fakeNetwork{url: "https://mdm-agent.example.com:8443", pins: []string{"pin-a"}}
			o.NetworkStatus = func() NetworkStatus {
				return NetworkStatus{ManagedPKI: true, DashboardListen: "0.0.0.0:8080", AgentListen: "0.0.0.0:8443", LeafHosts: []string{"mdm-agent.example.com"}}
			}
		})
		rr := settingsDo(h, c, http.MethodGet, "/v1/instance/network", "", "")
		if !admin {
			if rr.Code != http.StatusForbidden {
				t.Fatalf("tenant owner = %d, want 403", rr.Code)
			}
			continue
		}
		if rr.Code != http.StatusOK {
			t.Fatalf("instance admin = %d", rr.Code)
		}
		var st NetworkStatus
		if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		if !st.ManagedPKI || st.AgentPublicURL != "https://mdm-agent.example.com:8443" || len(st.ServerSPKIPins) != 1 || st.ServerSPKIPins[0] != "pin-a" {
			t.Fatalf("status = %+v", st)
		}
	}
}

// The documented remedy must actually separate callers: with the bundled nginx (which
// appends the host proxy's address) the client is the second entry from the right, and an
// undeclared peer can never choose its own limiter identity (design task 18).
func TestClientKeySeparatesTrustedProxyClients(t *testing.T) {
	const proxyPeer = "172.18.0.5:41000"
	r1 := httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
	r1.RemoteAddr = proxyPeer
	r1.Header.Set("X-Forwarded-For", "198.51.100.1, 203.0.113.7")
	r2 := httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
	r2.RemoteAddr = proxyPeer
	r2.Header.Set("X-Forwarded-For", "198.51.100.2, 203.0.113.8")

	opts := Options{TrustProxy: true, TrustProxyHops: 1}
	if clientKey(r1, opts) == clientKey(r2, opts) {
		t.Fatal("two clients through the proxy share one limiter key")
	}

	// TrustProxy means the operator declares that EVERY peer reaching the API is a proxy,
	// so a hop count alone cannot distinguish an undeclared caller. The declaration that can
	// is the trusted-proxy list: there an undeclared peer keeps its own address.
	listed := Options{Network: fakeNetwork{proxies: []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}}}
	undeclared := httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
	undeclared.RemoteAddr = "203.0.113.99:5000"
	undeclared.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := clientKey(undeclared, listed); got != "203.0.113.99" {
		t.Fatalf("an undeclared peer chose its own identity: %s", got)
	}
	behind := httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
	behind.RemoteAddr = "172.18.0.5:5000"
	behind.Header.Set("X-Forwarded-For", "203.0.113.7")
	if got := clientKey(behind, listed); got != "203.0.113.7" {
		t.Fatalf("a declared proxy's client was not resolved: %s", got)
	}
}
