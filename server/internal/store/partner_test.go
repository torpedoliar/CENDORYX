package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// Partner keys + tenant listing (row 7). The runtime role resolves a key by hash and lists
// only that partner's tenants under the app.partner_id GUC — never another partner's rows.
func TestPartnerAccessKeyAndTenantListing(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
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

	now := time.Now().UTC()
	suffix := now.UnixNano()
	actor := AuditActor{Kind: "cli", Identifier: "partner-test", ID: "cli"}

	p1, err := pMig.CreatePartner(ctx, fmt.Sprintf("Partner A %d", suffix), now)
	if err != nil {
		t.Fatalf("create partner A: %v", err)
	}
	p2, err := pMig.CreatePartner(ctx, fmt.Sprintf("Partner B %d", suffix), now)
	if err != nil {
		t.Fatalf("create partner B: %v", err)
	}
	cleanup := func() {
		bg := context.Background()
		for _, pid := range []string{p1.ID, p2.ID} {
			_, _ = pMig.pool.Exec(bg, `DELETE FROM tenant WHERE partner_id = $1::uuid`, pid)
			_, _ = pMig.pool.Exec(bg, `DELETE FROM partner_key WHERE partner_id = $1::uuid`, pid)
			_, _ = pMig.pool.Exec(bg, `DELETE FROM partner WHERE id = $1::uuid`, pid)
		}
	}
	defer cleanup()

	// Two tenants under A, one under B.
	if _, err := pMig.CreateTenant(ctx, p1.ID, "A-One", actor, now); err != nil {
		t.Fatalf("create tenant A-One: %v", err)
	}
	if _, err := pMig.CreateTenant(ctx, p1.ID, "A-Two", actor, now); err != nil {
		t.Fatalf("create tenant A-Two: %v", err)
	}
	bTenant, err := pMig.CreateTenant(ctx, p2.ID, "B-One", actor, now)
	if err != nil {
		t.Fatalf("create tenant B-One: %v", err)
	}

	key, err := pMig.MintPartnerKey(ctx, p1.ID, now)
	if err != nil {
		t.Fatalf("mint key: %v", err)
	}
	if len(key) != 64 {
		t.Fatalf("key length = %d, want 64 hex chars", len(key))
	}

	t.Run("the runtime resolves a live key to its partner", func(t *testing.T) {
		got, err := pApp.PartnerForKey(ctx, PartnerKeyHash(key), now)
		if err != nil {
			t.Fatalf("resolve key: %v", err)
		}
		if got != p1.ID {
			t.Fatalf("resolved %q, want %q", got, p1.ID)
		}
	})

	t.Run("a wrong or malformed key is uniformly unknown", func(t *testing.T) {
		if _, err := pApp.PartnerForKey(ctx, PartnerKeyHash("wrong"), now); err != ErrPartnerKeyUnknown {
			t.Errorf("wrong key error = %v, want ErrPartnerKeyUnknown", err)
		}
		if _, err := pApp.PartnerForKey(ctx, []byte("short"), now); err != ErrPartnerKeyUnknown {
			t.Errorf("malformed hash error = %v, want ErrPartnerKeyUnknown", err)
		}
	})

	t.Run("a partner sees exactly its own tenants", func(t *testing.T) {
		view, err := pApp.ListPartnerTenants(ctx, p1.ID)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if view.PartnerID != p1.ID || view.PartnerName != p1.Name {
			t.Fatalf("partner = %q/%q, want %q/%q", view.PartnerID, view.PartnerName, p1.ID, p1.Name)
		}
		if len(view.Tenants) != 2 {
			t.Fatalf("tenant count = %d, want 2: %+v", len(view.Tenants), view.Tenants)
		}
		for _, tn := range view.Tenants {
			if tn.ID == bTenant.ID {
				t.Fatalf("partner A sees tenant B's row %q", tn.ID)
			}
		}
	})

	t.Run("a revoked key is dead", func(t *testing.T) {
		revokedKey, err := pMig.MintPartnerKey(ctx, p2.ID, now)
		if err != nil {
			t.Fatalf("mint second key: %v", err)
		}
		if _, err := pMig.pool.Exec(ctx, `UPDATE partner_key SET revoked_at = $2 WHERE key_hash = $1`,
			PartnerKeyHash(revokedKey), now); err != nil {
			t.Fatalf("revoke key: %v", err)
		}
		if _, err := pApp.PartnerForKey(ctx, PartnerKeyHash(revokedKey), now.Add(time.Minute)); err != ErrPartnerKeyUnknown {
			t.Errorf("revoked key error = %v, want ErrPartnerKeyUnknown", err)
		}
	})
}
