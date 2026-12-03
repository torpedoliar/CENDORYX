package httpapi

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// LiveNetwork is the network part of the instance settings (pilot plan Task 3), read per
// request so a change in the dashboard applies without a restart.
type LiveNetwork interface {
	// AgentPublicURL is the device listener URL for new tokens ("" = not configured).
	AgentPublicURL() string
	// AgentSPKIPins are the pins new tokens carry (the managed Agent Server CA).
	AgentSPKIPins() []string
	// TrustedProxies are the peers whose X-Forwarded-For is believed.
	TrustedProxies() []netip.Prefix
	// DashboardHTTPS reports an https dashboard URL: the session cookie is Secure.
	DashboardHTTPS() bool
	// DashboardURL is the public dashboard base URL ("" = not configured).
	DashboardURL() string
}

// NetworkStatus is what the dashboard shows about listeners and certificates; the reverse
// proxy guide is filled from it.
type NetworkStatus struct {
	ManagedPKI       bool       `json:"managed_pki"`
	StaticTLS        bool       `json:"static_tls,omitempty"`
	DashboardListen  string     `json:"dashboard_listen"`
	AgentListen      string     `json:"agent_listen,omitempty"`
	AgentPublicURL   string     `json:"agent_public_url,omitempty"`
	ServerSPKIPins   []string   `json:"server_spki_pins"`
	ServerCANotAfter *time.Time `json:"server_ca_not_after,omitempty"`
	LeafNotAfter     *time.Time `json:"leaf_not_after,omitempty"`
	LeafHosts        []string   `json:"leaf_hosts"`
	DeviceCANotAfter *time.Time `json:"device_ca_not_after,omitempty"`
	ServerCAPEM      string     `json:"server_ca_pem,omitempty"`
	ServerCAPEMError string     `json:"-"`
}

func (o Options) agentPublicURL() string {
	if o.Network != nil {
		if u := o.Network.AgentPublicURL(); u != "" {
			return u
		}
	}
	return o.AgentPublicURL
}

func (o Options) agentPins() []string {
	if o.Network != nil {
		if p := o.Network.AgentSPKIPins(); len(p) > 0 {
			return p
		}
	}
	return o.AgentSPKIPins
}

func (o Options) trustedProxies() []netip.Prefix {
	if o.Network == nil {
		return nil
	}
	return o.Network.TrustedProxies()
}

// proxiedClient resolves the client behind trusted proxies: walking X-Forwarded-For from
// the right, every entry that is itself a trusted proxy is skipped and the first one that
// is not is the client. Entries left of it are client-controlled and never read. A peer
// that is not a trusted proxy is the client itself, whatever headers it sends.
func proxiedClient(r *http.Request, nets []netip.Prefix) string {
	peer := canonicalHost(r.RemoteAddr)
	addr, err := netip.ParseAddr(peer)
	if err != nil || !inPrefixes(addr.Unmap(), nets) {
		return peer
	}
	var entries []string
	for _, h := range r.Header.Values("X-Forwarded-For") {
		entries = append(entries, strings.Split(h, ",")...)
	}
	for i := len(entries) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(entries[i]))
		if err != nil {
			return peer // junk from a broken chain: the peer, never the junk
		}
		a = a.Unmap()
		if !inPrefixes(a, nets) {
			return net.IP(a.AsSlice()).String()
		}
	}
	return peer
}

// forwardedScheme reports whether the request reached a TLS terminator, and trusts the
// forwarded-protocol header only when the immediate peer is a declared trusted proxy. A
// client that reaches the API directly cannot talk its way into a Secure cookie, and a
// client that reaches it through a proxy the operator declared gets the proxy's answer.
func (o Options) isTrustedProxyPeer(r *http.Request) bool {
	if r == nil {
		return false
	}
	nets := o.trustedProxies()
	if len(nets) == 0 {
		// No proxy list is declared: a native install has no proxy in the path, and the
		// compose deployment resolves this through ForceSecureCookie instead.
		return false
	}
	peer := canonicalHost(r.RemoteAddr)
	addr, err := netip.ParseAddr(peer)
	return err == nil && inPrefixes(addr.Unmap(), nets)
}

func (o Options) forwardedScheme(r *http.Request) bool {
	if r != nil && r.TLS != nil {
		return true
	}
	if r == nil || !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return false
	}
	return o.isTrustedProxyPeer(r)
}

func inPrefixes(a netip.Addr, nets []netip.Prefix) bool {
	for _, p := range nets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func registerNetworkRoutes(mux *http.ServeMux, opts Options) {
	if opts.Auth == nil || opts.NetworkStatus == nil {
		return
	}
	mux.Handle("GET /v1/instance/network", requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, _ store.Session) {
		st := opts.NetworkStatus()
		if st.AgentPublicURL == "" {
			st.AgentPublicURL = opts.agentPublicURL()
		}
		if len(st.ServerSPKIPins) == 0 {
			st.ServerSPKIPins = opts.agentPins()
		}
		if st.ServerSPKIPins == nil {
			st.ServerSPKIPins = []string{}
		}
		if st.LeafHosts == nil {
			st.LeafHosts = []string{}
		}
		writeJSON(w, http.StatusOK, st)
	}))
}
