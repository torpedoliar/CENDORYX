package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Partner tenant listing (row 7). This is the one surface that is NOT session-based: a
// partner authenticates with its bearer access key (minted by the CLI) and reads the tenants
// it provisions. The key is 256 bits, hashed at rest; the handler never logs it and answers
// every failure the same way so the endpoint gives nothing away about key existence.
func registerPartnerRoutes(mux *http.ServeMux, opts Options) {
	if opts.Partners == nil {
		return
	}
	mux.Handle("GET /v1/partner/tenants", rateLimitPartner(opts, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlePartnerTenants(w, r, opts)
	})))
}

type partnerTenantsResponse struct {
	Partner partnerDTO         `json:"partner"`
	Tenants []partnerTenantDTO `json:"tenants"`
}

type partnerDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type partnerTenantDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func handlePartnerTenants(w http.ResponseWriter, r *http.Request, opts Options) {
	key := bearerKey(r)
	if key == "" {
		writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthorized", Reason: "missing bearer key"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	partnerID, err := opts.Partners.PartnerForKey(ctx, store.PartnerKeyHash(key), opts.Now())
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthorized", Reason: "invalid or expired partner key"})
		return
	}
	view, err := opts.Partners.ListPartnerTenants(ctx, partnerID)
	if err != nil {
		if err == store.ErrPartnerNotFound {
			writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthorized", Reason: "invalid or expired partner key"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "could not list partner tenants"})
		return
	}
	out := partnerTenantsResponse{
		Partner: partnerDTO{ID: view.PartnerID, Name: view.PartnerName},
		Tenants: make([]partnerTenantDTO, 0, len(view.Tenants)),
	}
	for _, t := range view.Tenants {
		out.Tenants = append(out.Tenants, partnerTenantDTO{ID: t.ID, Name: t.Name})
	}
	writeJSON(w, http.StatusOK, out)
}

// bearerKey extracts a non-empty bearer token; anything malformed is treated as absent.
func bearerKey(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
}

// rateLimitPartner throttles key verification by client address when a limiter is wired.
// Guessing a 256-bit key is already infeasible; this is the same brake the enrollment
// endpoint uses, so a flood of rejects costs the attacker and not the partner.
func rateLimitPartner(opts Options, next http.Handler) http.Handler {
	if opts.PartnerLimiter == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ok, retry := opts.PartnerLimiter.Take(clientKey(r, opts)); !ok {
			writeTooManyRequests(w, retry)
			return
		}
		next.ServeHTTP(w, r)
	})
}
