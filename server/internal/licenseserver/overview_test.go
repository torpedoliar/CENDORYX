package licenseserver

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestBuildOverviewAggregates(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	ahead := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	h := time.Hour
	day := 24 * h

	customers := []Customer{{ID: "c1", Name: "A", Active: true}, {ID: "c2", Name: "B", Active: true}, {ID: "c3", Name: "C"}}
	insts := []Installation{
		// active, expires in 5 days (danger), installed, checked in recently
		{ID: "i1", Name: "one", CustomerID: "c1", CustomerName: "A", LastCheckinAt: ago(h), DeliveryState: "terpasang", ExpiringSoon: true,
			LatestLicense: &IssuedLicense{Seats: 10, ExpiresAt: ahead(5 * day)}},
		// issued but not picked up, silent for 10 days
		{ID: "i2", CustomerID: "c1", CustomerName: "A", LastCheckinAt: ago(10 * day), DeliveryState: "terbit_belum_diambil",
			LatestLicense: &IssuedLicense{Seats: 5, ExpiresAt: ahead(200 * day), IssuedAt: ago(day).UTC()}},
		// revoked: not an active license
		{ID: "i3", CustomerID: "c2", CustomerName: "B", DeliveryState: "dicabut",
			LatestLicense: &IssuedLicense{Seats: 99, RevokedAt: ago(day)}},
		// never licensed, never connected
		{ID: "i4", CustomerID: "c2", CustomerName: "B", DeliveryState: "belum_terbit"},
		// inside 14-day grace window -> still active and needs attention
		{ID: "i5", CustomerID: "c2", CustomerName: "B", DeliveryState: "terpasang", ExpiringSoon: true,
			LatestLicense: &IssuedLicense{Seats: 8, Term: "annual", ExpiresAt: ago(3 * day)}},
		// past 14-day grace window -> expired, not active
		{ID: "i6", CustomerID: "c2", CustomerName: "B", DeliveryState: "terpasang", ExpiringSoon: true,
			LatestLicense: &IssuedLicense{Seats: 12, Term: "annual", ExpiresAt: ago(20 * day)}},
	}
	reg := []RegistrationCode{
		{CodePrefix: "CDX-REG-aaaa", CustomerID: "c1", ExpiresAt: now.Add(-day)},                       // expired, unused -> attention
		{CodePrefix: "CDX-REG-bbbb", CustomerID: "c1", ExpiresAt: now.Add(-day), UsedAt: ago(2 * day)}, // used
		{CodePrefix: "CDX-REG-cccc", CustomerID: "c1", ExpiresAt: now.Add(-30 * day)},                  // too old
		{CodePrefix: "CDX-REG-dddd", CustomerID: "c1", ExpiresAt: now.Add(day)},                        // still valid
	}
	o := buildOverview(now, customers, insts, reg, nil, make([]AuditEntry, 12))

	if o.Customers.Total != 3 || o.Customers.Active != 2 || o.Customers.Inactive != 1 {
		t.Fatalf("customers = %+v", o.Customers)
	}
	if o.Installations.Total != 6 || o.Installations.CheckedIn24h != 1 {
		t.Fatalf("installations = %+v", o.Installations)
	}
	if o.Licenses.Active != 3 || o.Licenses.Seats != 23 || o.Licenses.Expiring30d != 2 || o.Licenses.PendingPickup != 1 {
		t.Fatalf("licenses = %+v", o.Licenses)
	}
	want := map[string]int{"belum_terbit": 1, "terbit_belum_diambil": 1, "terpasang": 3, "dicabut": 1}
	for k, v := range want {
		if o.Delivery[k] != v {
			t.Fatalf("delivery[%s] = %d, want %d", k, o.Delivery[k], v)
		}
	}
	kinds := []string{}
	for _, a := range o.Attention {
		kinds = append(kinds, a.Kind)
	}
	if o.AttentionTotal != 5 || len(kinds) != 5 || kinds[0] != "expiring" || o.Attention[0].Severity != "danger" || o.Attention[0].Days != 5 {
		t.Fatalf("attention = %+v", o.Attention)
	}
	if kinds[1] != "expiring" || o.Attention[1].Severity != "danger" || kinds[2] != "pending_pickup" || kinds[3] != "silent" || kinds[4] != "registration_expired" {
		t.Fatalf("attention order = %v", kinds)
	}
	if len(o.Activity) != overviewActivityMax {
		t.Fatalf("activity len = %d", len(o.Activity))
	}
}

func TestBuildOverviewEmptyHasStableShape(t *testing.T) {
	o := buildOverview(time.Now(), nil, nil, nil, nil, nil)
	raw, _ := json.Marshal(o)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if m["attention"] == nil || m["activity"] == nil || len(m["delivery"].(map[string]any)) != 4 {
		t.Fatalf("empty overview must serialize [] and all delivery keys: %s", raw)
	}
}

func TestOverviewEndpointRBAC(t *testing.T) {
	h := newTestHarness(t)
	if rec := h.do(http.MethodGet, "/v1/overview", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", rec.Code)
	}
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	if rec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Ov Cust"}, op); rec.Code != http.StatusCreated {
		t.Fatalf("customer = %d %s", rec.Code, rec.Body.String())
	}
	vw := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)
	rec := h.do(http.MethodGet, "/v1/overview", nil, vw)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer = %d %s", rec.Code, rec.Body.String())
	}
	var o Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &o); err != nil || o.Customers.Active != 1 || len(o.Activity) == 0 {
		t.Fatalf("overview = %+v err=%v", o, err)
	}
}
