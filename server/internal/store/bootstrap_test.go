package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// The bootstrap path (open-questions B9): partner → tenant creation from the CLI, with the
// birth audit row living inside the new tenant's own trail. This is the privileged role's
// job; the runtime role never sees these calls.
func TestBootstrapPartnerAndTenant(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	suffix := time.Now().UnixNano()
	partnerName := fmt.Sprintf("Bootstrap Partner %d", suffix)
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("bootstrap-test-%d", suffix)}
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM partner WHERE name = $1", partnerName)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
	}
	cleanup()
	defer cleanup()

	partner, err := pMig.CreatePartner(ctx, partnerName, time.Now().UTC())
	if err != nil {
		t.Fatalf("create partner: %v", err)
	}
	if partner.ID == "" || partner.Name != partnerName {
		t.Fatalf("partner = %+v", partner)
	}

	tenant, err := pMig.CreateTenant(ctx, partner.ID, "Sinar Logam Cikarang", actor, time.Now().UTC())
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}

	// The birth audit row lives in the new tenant's trail, named to the actor that ran it.
	var action, identifier string
	if err := pMig.pool.QueryRow(ctx, `SELECT action, actor_identifier FROM audit_event WHERE tenant_id = $1::uuid AND action = 'tenant.create'`,
		tenant.ID).Scan(&action, &identifier); err != nil {
		t.Fatalf("birth audit row missing: %v", err)
	}
	if action != "tenant.create" || identifier != actor.Identifier {
		t.Fatalf("audit = %s/%s, want tenant.create/%s", action, identifier, actor.Identifier)
	}

	tenants, err := pMig.ListTenants(ctx, partner.ID)
	if err != nil {
		t.Fatalf("list tenants: %v", err)
	}
	if len(tenants) != 1 || tenants[0].ID != tenant.ID {
		t.Fatalf("tenants = %+v, want exactly the new one", tenants)
	}

	// A tenant under a partner that does not exist is refused, not silently orphaned.
	if _, err := pMig.CreateTenant(ctx, "00000000-0000-0000-0000-00000000dead", "Orphan", actor, time.Now().UTC()); err != ErrPartnerNotFound {
		t.Fatalf("orphan tenant err = %v, want ErrPartnerNotFound", err)
	}
}
