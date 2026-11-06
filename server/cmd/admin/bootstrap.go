package main

// The bootstrap subcommands (open-questions B9): create the first Partner/Tenant of an
// installation. They run with a privileged database role — the same trust level as the
// admin recovery path (ADR 0023) — and are deliberately absent from the HTTP surface.
//
//	cendoryx-admin partner create <name>
//	cendoryx-admin partner key <partner-uuid>
//	cendoryx-admin tenant create <partner-uuid> <name>
//	cendoryx-admin partner tenants <partner-uuid>

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

func bootstrapActor() store.AuditActor {
	user := os.Getenv("USERNAME")
	if user == "" {
		user = os.Getenv("USER")
	}
	if user == "" {
		user = "unknown"
	}
	return store.AuditActor{Kind: "cli", Identifier: "os:" + user}
}

func partnerCreate(ctx context.Context, db *store.PG, args []string) {
	fs := flag.NewFlagSet("partner create", flag.ExitOnError)
	_ = fs.Parse(args)
	rest := fs.Args()
	if len(rest) != 1 {
		usage()
	}
	p, err := db.CreatePartner(ctx, rest[0], nowUTC())
	if err != nil {
		log.Fatalf("create partner: %v", err)
	}
	key, err := db.MintPartnerKey(ctx, p.ID, nowUTC())
	if err != nil {
		log.Fatalf("mint partner key: %v", err)
	}
	fmt.Printf("partner created: %s  %s\n", p.ID, p.Name)
	fmt.Printf("partner access key (shown once): %s\n", key)
}

// partnerKey mints a fresh access key for an existing partner (rotation) and prints it once.
func partnerKey(ctx context.Context, db *store.PG, args []string) {
	fs := flag.NewFlagSet("partner key", flag.ExitOnError)
	_ = fs.Parse(args)
	rest := fs.Args()
	if len(rest) != 1 {
		usage()
	}
	key, err := db.MintPartnerKey(ctx, rest[0], nowUTC())
	if err != nil {
		log.Fatalf("mint partner key: %v", err)
	}
	fmt.Printf("partner access key (shown once): %s\n", key)
}

func tenantCreate(ctx context.Context, db *store.PG, args []string) {
	fs := flag.NewFlagSet("tenant create", flag.ExitOnError)
	_ = fs.Parse(args)
	rest := fs.Args()
	if len(rest) != 2 {
		usage()
	}
	t, err := db.CreateTenant(ctx, rest[0], rest[1], bootstrapActor(), nowUTC())
	if err != nil {
		log.Fatalf("create tenant: %v", err)
	}
	fmt.Printf("tenant created: %s  %s (audited into the new tenant)\n", t.ID, t.Name)
}

func partnerTenants(ctx context.Context, db *store.PG, args []string) {
	fs := flag.NewFlagSet("partner tenants", flag.ExitOnError)
	_ = fs.Parse(args)
	rest := fs.Args()
	if len(rest) != 1 {
		usage()
	}
	tenants, err := db.ListTenants(ctx, rest[0])
	if err != nil {
		log.Fatalf("list tenants: %v", err)
	}
	if len(tenants) == 0 {
		fmt.Println("(no tenants)")
		return
	}
	for _, t := range tenants {
		fmt.Printf("%s  %s  %s\n", t.ID, t.Name, t.CreatedAt.Format("2006-01-02"))
	}
}

func nowUTC() time.Time { return time.Now().UTC() }
