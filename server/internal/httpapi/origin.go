package httpapi

import (
	"net/http"
	"net/url"
	"strings"
)

// requireWriteOrigin is the CSRF guard for state-changing routes (ADR 0024).
//
// The session cookie is SameSite=Strict, which already stops a request from another
// registrable domain carrying it. This guard closes the remaining hole: a same-site but
// different-origin page (for example a sibling subdomain) that sends a non-preflighted
// request the browser still attaches the cookie to.
//
// Rule: a present Origin must be the request's own origin, or one the operator listed in
// CENDORYX_ALLOWED_ORIGINS. A missing Origin means a non-browser client (curl), which
// carries no ambient authority and is simply passed through; the session check behind
// this middleware then decides.
func requireWriteOrigin(next http.Handler, opts Options) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && !sameOrigin(origin, r.Host, r.TLS != nil) && !containsOrigin(opts.AllowedOrigins, origin) {
			writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "cross-origin state change is not allowed"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameOrigin reports whether origin is the request's own origin, tolerating the default
// port spelling (the browser omits :80/:443). The scheme is compared only when this process
// terminated TLS itself (requestTLS): then an http:// origin is a different origin and is
// refused. Behind a TLS-terminating proxy the hop to us is plain HTTP and the original
// scheme is not reliably known, so only host and port are compared there.
func sameOrigin(origin, requestHost string, requestTLS bool) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if requestTLS && u.Scheme != "https" {
		return false
	}
	oh := strings.ToLower(u.Host)
	rh := strings.ToLower(requestHost)
	if oh == rh {
		return true
	}
	if u.Port() == "" {
		return oh == strings.TrimSuffix(rh, ":80") || oh == strings.TrimSuffix(rh, ":443")
	}
	return false
}

func containsOrigin(list []string, origin string) bool {
	for _, o := range list {
		if o == origin {
			return true
		}
	}
	return false
}
