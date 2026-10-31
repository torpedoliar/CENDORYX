package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeReader struct {
	gotTenant string
	gotFilter store.Filter
	gotSize   int
	gotToken  string
	page      store.PageResult
	err       error
}

func (f *fakeReader) ListDevices(ctx context.Context, tenantID string, filter store.Filter, pageSize int, token string) (store.PageResult, error) {
	f.gotTenant, f.gotFilter, f.gotSize, f.gotToken = tenantID, filter, pageSize, token
	return f.page, f.err
}

func TestHealthAndReadinessWithoutStore(t *testing.T) {
	h := New(Options{})
	for _, tc := range []struct {
		method, path string
		code         int
		body         string
	}{
		{"GET", "/healthz", 200, `"status":"ok"`},
		{"GET", "/readyz", 503, `"not_ready"`},
		{"POST", "/healthz", 404, ""},
		{"GET", "/v1/devices", 404, ""},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, httptest.NewRequest(tc.method, tc.path, nil))
			if rr.Code != tc.code {
				t.Fatalf("status = %d, want %d", rr.Code, tc.code)
			}
			if tc.body != "" && !strings.Contains(rr.Body.String(), tc.body) {
				t.Errorf("body = %s, want substring %s", rr.Body.String(), tc.body)
			}
		})
	}
}

func TestListDevicesPassesConfiguredTenantAndFilters(t *testing.T) {
	seen := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	serial := "TC5200123"
	f := &fakeReader{page: store.PageResult{
		Devices: []store.Device{{
			ID: "00000000-0000-0000-0000-0000000000aa", TenantID: "tenant-1",
			SiteID: "site-1", GroupID: "group-1", Name: "TC5200123", Platform: "android",
			ConnectionState: "online", ComplianceState: "unspecified", AttentionReasons: []string{},
			LastSeenAt: &seen, SerialNumber: &serial,
		}},
		NextToken: "o:25",
	}}
	h := New(Options{Devices: f, TenantID: "tenant-from-config"})

	req := httptest.NewRequest("GET", "/v1/devices?page_size=5&site_id=site-1&group_id=group-1&page_token=x", nil)
	// A tenant supplied by the caller must be ignored: only server config may scope reads.
	req.Header.Set("X-Cendoryx-Tenant", "attacker-tenant")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != 200 {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if f.gotTenant != "tenant-from-config" {
		t.Errorf("tenant used = %q, want server-configured tenant", f.gotTenant)
	}
	if f.gotFilter.SiteID != "site-1" || f.gotFilter.GroupID != "group-1" {
		t.Errorf("filter = %+v", f.gotFilter)
	}
	if f.gotSize != 5 || f.gotToken != "x" {
		t.Errorf("page = %d token=%q", f.gotSize, f.gotToken)
	}
	if rr.Header().Get(DemoModeHeader) != DemoModeValue {
		t.Errorf("missing demo mode header")
	}
	var body listDevicesResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Devices) != 1 || body.Devices[0].Name != "TC5200123" || body.NextPageToken != "o:25" {
		t.Errorf("body = %+v", body)
	}
	if body.Devices[0].LastSeenAt == nil || *body.Devices[0].LastSeenAt != "2026-10-31T12:00:00Z" {
		t.Errorf("last_seen_at = %v", body.Devices[0].LastSeenAt)
	}
	if body.Devices[0].AttentionReasons == nil {
		t.Errorf("attention_reasons must be an empty array, not null")
	}
}

func TestListDevicesValidationAndErrors(t *testing.T) {
	t.Run("invalid page size", func(t *testing.T) {
		h := New(Options{Devices: &fakeReader{}, TenantID: "t"})
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices?page_size=0", nil))
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rr.Code)
		}
	})
	t.Run("page size is clamped", func(t *testing.T) {
		f := &fakeReader{}
		h := New(Options{Devices: f, TenantID: "t"})
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices?page_size=5000", nil))
		if rr.Code != 200 || f.gotSize != maxPageSize {
			t.Fatalf("status=%d size=%d", rr.Code, f.gotSize)
		}
	})
	t.Run("bad token", func(t *testing.T) {
		h := New(Options{Devices: &fakeReader{err: store.ErrInvalidToken}, TenantID: "t"})
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices?page_token=zzz", nil))
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rr.Code)
		}
	})
	t.Run("storage failure is not leaked", func(t *testing.T) {
		h := New(Options{Devices: &fakeReader{err: errors.New("pq: password authentication failed")}, TenantID: "t"})
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices", nil))
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rr.Code)
		}
		if strings.Contains(rr.Body.String(), "password") {
			t.Errorf("storage detail leaked: %s", rr.Body.String())
		}
	})
}

func TestReadyReflectsStorePresence(t *testing.T) {
	h := New(Options{Devices: &fakeReader{}, TenantID: "t"})
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/readyz", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "authentication is not implemented") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}
