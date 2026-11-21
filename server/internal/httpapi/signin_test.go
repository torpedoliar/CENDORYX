package httpapi

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
)

func clientRequest(xff, remote string) *http.Request {
	r := httptest.NewRequest("POST", "/v1/auth/login", nil)
	r.RemoteAddr = remote
	if xff != "" {
		r.Header.Set("X-Forwarded-For", xff)
	}
	return r
}

// A forwarded header is attacker-controlled wherever the proxy appends instead of
// replacing. Only a parsed IP may become a limiter key.
func TestClientKeyOnlyTrustsParseableForwardedAddresses(t *testing.T) {
	trusted := Options{TrustProxy: true}
	for _, tc := range []struct{ name, xff, remote, want string }{
		{"forwarded ipv4", "203.0.113.9", "10.0.0.1:5000", "203.0.113.9"},
		// One trusted proxy appends the real peer last; the client-written prefix is ignored.
		{"spoofed prefix is ignored", " 6.6.6.6 , 203.0.113.9", "10.0.0.1:5000", "203.0.113.9"},
		{"junk falls back to the peer", "not-an-ip", "10.0.0.1:5000", "10.0.0.1"},
		{"empty last entry falls back", "203.0.113.9, ", "10.0.0.1:5000", "10.0.0.1"},
		{"missing header falls back", "", "10.0.0.1:5000", "10.0.0.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := clientKey(clientRequest(tc.xff, tc.remote), trusted); got != tc.want {
				t.Fatalf("clientKey(%q) = %q, want %q", tc.xff, got, tc.want)
			}
		})
	}

	short := clientKey(clientRequest("2001:db8::1", "10.0.0.1:1"), trusted)
	long := clientKey(clientRequest("2001:0db8:0000:0000:0000:0000:0000:0001", "10.0.0.1:1"), trusted)
	if short != long {
		t.Fatalf("two spellings of one address produced two keys: %q and %q", short, long)
	}

	// A header block may be up to 1 MiB; it must never become the map key.
	big := clientKey(clientRequest(strings.Repeat("A", 4096), "10.0.0.1:1"), trusted)
	if big != "10.0.0.1" {
		t.Fatalf("oversized junk became the key: %d bytes", len(big))
	}

	// Two proxies (host TLS proxy + bundled nginx): the client is second from the right, and
	// a client rotating its own prefix still lands on one key.
	two := Options{TrustProxy: true, TrustProxyHops: 2}
	a := clientKey(clientRequest("1.1.1.1, 203.0.113.9, 172.18.0.1", "172.18.0.5:1"), two)
	b := clientKey(clientRequest("9.9.9.9, 203.0.113.9, 172.18.0.1", "172.18.0.5:1"), two)
	if a != "203.0.113.9" || a != b {
		t.Fatalf("two-hop client = %q / %q, want 203.0.113.9 for both", a, b)
	}
	// The device listener terminates TLS itself: no proxy, so the header is never trusted.
	tlsReq := clientRequest("203.0.113.9", "10.0.0.1:1")
	tlsReq.TLS = &tls.ConnectionState{}
	if got := clientKey(tlsReq, trusted); got != "10.0.0.1" {
		t.Fatalf("forwarded header trusted on a TLS listener: %q", got)
	}

	if got := clientKey(clientRequest("203.0.113.9", "10.0.0.1:1"), Options{}); got != "10.0.0.1" {
		t.Fatalf("forwarded header was trusted without TrustProxy: %q", got)
	}
	override := Options{ClientIP: func(*http.Request) string { return "custom" }}
	if got := clientKey(clientRequest("203.0.113.9", "10.0.0.1:1"), override); got != "custom" {
		t.Fatalf("ClientIP override ignored: %q", got)
	}

	peerShort := clientKey(clientRequest("", "[2001:db8::1]:6666"), Options{})
	peerLong := clientKey(clientRequest("", "[2001:0db8:0:0:0:0:0:1]:7777"), Options{})
	if peerShort != peerLong {
		t.Fatalf("peer address spellings differ: %q and %q", peerShort, peerLong)
	}
}

// The same client, spelled two ways, must share one budget end to end.
func TestIPv6SpellingsShareOneClientBudget(t *testing.T) {
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	h := New(Options{Auth: fa, Devices: &fakeReader{}, LoginLimiter: ratelimit.New(1, 1), TrustProxy: true})
	send := func(forwarded string) int {
		body, _ := json.Marshal(loginRequest{Email: "a@example.com", Password: "wrong", TOTPCode: "000000"})
		req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(string(body)))
		req.RemoteAddr = "10.0.0.9:1234"
		req.Header.Set("X-Forwarded-For", forwarded)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr.Code
	}
	if code := send("2001:db8::1"); code != http.StatusUnauthorized {
		t.Fatalf("first attempt = %d", code)
	}
	if code := send("2001:0db8:0000:0000:0000:0000:0000:0001"); code != http.StatusTooManyRequests {
		t.Fatalf("second spelling got its own budget: %d", code)
	}
	// Unparseable values fall back to the peer (here: the proxy), so they all share one
	// bucket instead of buying a fresh one per invented value.
	if code := send("junk-one"); code != http.StatusUnauthorized {
		t.Fatalf("first junk header = %d, want the peer budget to answer", code)
	}
	if code := send("junk-two"); code != http.StatusTooManyRequests {
		t.Fatalf("a second junk value bought a new budget: %d", code)
	}
}
