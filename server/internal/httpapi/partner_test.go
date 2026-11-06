package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakePartners struct {
	key     string
	view    store.PartnerTenantView
	err     error // when set, PartnerForKey returns it (with any key)
	gotHash []byte
}

func (f *fakePartners) PartnerForKey(_ context.Context, hash []byte, _ time.Time) (string, error) {
	f.gotHash = hash
	if f.err != nil {
		return "", f.err
	}
	if f.key != "" && string(hash) == string(store.PartnerKeyHash(f.key)) {
		return f.view.PartnerID, nil
	}
	return "", store.ErrPartnerKeyUnknown
}

func (f *fakePartners) ListPartnerTenants(_ context.Context, partnerID string) (store.PartnerTenantView, error) {
	return f.view, nil
}

func partnerServer(f *fakePartners) http.Handler {
	return New(Options{Partners: f, Now: time.Now})
}

func TestPartnerTenantsAuthAndShape(t *testing.T) {
	fs := &fakePartners{
		key: "test-partner-key",
		view: store.PartnerTenantView{PartnerID: "p-1", PartnerName: "Acme", Tenants: []store.Tenant{
			{ID: "t-1", Name: "Acme Plant"},
		}},
	}
	h := partnerServer(fs)

	// Missing bearer.
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/partner/tenants", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("missing key = %d, want 401", rr.Code)
	}

	// Wrong key.
	rr = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/v1/partner/tenants", nil)
	req.Header.Set("Authorization", "Bearer not-the-key")
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("wrong key = %d, want 401", rr.Code)
	}

	// Valid key.
	rr = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/v1/partner/tenants", nil)
	req.Header.Set("Authorization", "Bearer test-partner-key")
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("valid key = %d body=%s", rr.Code, rr.Body.String())
	}
	var body partnerTenantsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Partner.ID != "p-1" || body.Partner.Name != "Acme" || len(body.Tenants) != 1 || body.Tenants[0].Name != "Acme Plant" {
		t.Errorf("body = %+v", body)
	}
}
