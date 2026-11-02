package store

import (
	"context"
	"os"
	"testing"
	"time"
)

// The audit read path runs as the least-privilege role: the SELECT grant must exist, and
// RLS must keep one tenant out of the other's trail even though the caller passes the id.
func TestListAuditEventsIsTenantScoped(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const tenantB = "00000000-0000-0000-0000-000000000012"
	const marker = "probe.audit.read"
	cleanup := func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM audit_event WHERE action = $1", marker)
	}
	cleanup()
	defer cleanup()
	seed := func(tenant, actor string, ago time.Duration) {
		_, err := pMig.pool.Exec(ctx, `INSERT INTO audit_event (id, tenant_id, device_id, actor_type, actor_identifier, action, details, occurred_at)
			VALUES (gen_random_uuid(), $1, NULL, 'admin', $2, $3, '{"probe":"yes"}'::jsonb, now() - $4::interval)`, tenant, actor, marker, ago.String())
		if err != nil {
			t.Fatalf("seed audit: %v", err)
		}
	}
	seed(tenantA, "older@example.com", 2*time.Minute)
	seed(tenantA, "newer@example.com", time.Minute)
	seed(tenantB, "other@example.com", 0)

	// The dev database may hold other rows for this tenant (a browser run, another test), so
	// assert isolation and ordering rather than a total count.
	page, err := pApp.ListAuditEvents(ctx, tenantA, 50, "")
	if err != nil {
		t.Fatalf("list tenant A: %v (a missing SELECT grant fails here)", err)
	}
	var olderAt, newerAt int = -1, -1
	for i, e := range page.Events {
		if e.TenantID != tenantA {
			t.Fatalf("tenant A listing leaked tenant %s", e.TenantID)
		}
		switch e.ActorIdentifier {
		case "older@example.com":
			olderAt = i
		case "newer@example.com":
			newerAt = i
		}
	}
	if olderAt < 0 || newerAt < 0 {
		t.Fatalf("probe rows missing: older=%d newer=%d", olderAt, newerAt)
	}
	if newerAt > olderAt {
		t.Fatalf("not newest first: newer at %d, older at %d", newerAt, olderAt)
	}
	if page.Events[newerAt].Details["probe"] != "yes" {
		t.Fatalf("details did not decode: %+v", page.Events[newerAt].Details)
	}

	first, err := pApp.ListAuditEvents(ctx, tenantA, 1, "")
	if err != nil || len(first.Events) != 1 || first.NextToken == "" {
		t.Fatalf("first page: %d rows, token %q, err %v", len(first.Events), first.NextToken, err)
	}
	second, err := pApp.ListAuditEvents(ctx, tenantA, 1, first.NextToken)
	if err != nil || len(second.Events) != 1 {
		t.Fatalf("second page: %d rows, err %v", len(second.Events), err)
	}
	if second.Events[0].ID == first.Events[0].ID {
		t.Fatal("pagination returned the same row twice")
	}

	other, err := pApp.ListAuditEvents(ctx, tenantB, 20, "")
	if err != nil {
		t.Fatalf("list tenant B: %v", err)
	}
	for _, e := range other.Events {
		if e.TenantID != tenantB {
			t.Fatalf("tenant B listing leaked tenant %s", e.TenantID)
		}
	}
}
