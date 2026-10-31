package store

import (
	"context"
	"os"
	"testing"
	"time"
)

// Integration test: requires CENDORYX_TEST_DATABASE_URL pointing at a migrated database
// seeded with cmd/seed. Skipped otherwise so unit tests stay hermetic.
func TestListDevicesIsolatesTenants(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer p.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const tenantB = "00000000-0000-0000-0000-000000000012"
	page, err := p.ListDevices(ctx, tenantA, Filter{}, 2, "")
	if err != nil {
		t.Fatalf("list A: %v", err)
	}
	if len(page.Devices) != 2 || page.NextToken == "" {
		t.Fatalf("page A = %d devices, next=%q", len(page.Devices), page.NextToken)
	}
	for _, d := range page.Devices {
		if d.TenantID != tenantA {
			t.Fatalf("tenant leak: got %s", d.TenantID)
		}
		if d.ConnectionState == "" {
			t.Fatalf("connection state not derived")
		}
	}

	next, err := p.ListDevices(ctx, tenantA, Filter{}, 2, page.NextToken)
	if err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if len(next.Devices) == 0 || next.Devices[0].ID == page.Devices[0].ID {
		t.Fatalf("pagination did not advance")
	}

	other, err := p.ListDevices(ctx, tenantB, Filter{}, 10, "")
	if err != nil {
		t.Fatalf("list B: %v", err)
	}
	if len(other.Devices) != 0 {
		t.Fatalf("tenant B saw %d devices from tenant A", len(other.Devices))
	}

	if _, err := p.ListDevices(ctx, tenantA, Filter{}, 10, "not-a-token"); err != ErrInvalidToken {
		t.Fatalf("bad token err = %v", err)
	}
	if _, err := p.ListDevices(ctx, "short", Filter{}, 10, ""); err != ErrInvalidTenant {
		t.Fatalf("tenant validation err = %v", err)
	}
	// A malformed filter must be ignored, not turned into a SQL cast error.
	if _, err := p.ListDevices(ctx, tenantA, Filter{SiteID: "not-a-uuid"}, 10, ""); err != nil {
		t.Fatalf("malformed filter should be ignored, got %v", err)
	}
}
