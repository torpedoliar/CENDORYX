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
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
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

func bootstrapFail(what string, err error) {
	switch {
	case errors.Is(err, store.ErrInvalidTenant):
		log.Fatalf("%s: no tenant with that id", what)
	case errors.Is(err, store.ErrBootstrapDuplicate):
		log.Fatalf("%s: one with that name already exists", what)
	default:
		log.Fatalf("%s: %v", what, err)
	}
}

// siteCreate: cendoryx-admin site create <tenant-uuid> <name> <time-zone>
func siteCreate(ctx context.Context, db *store.PG, args []string) {
	if len(args) != 3 {
		usage()
	}
	s, err := db.CreateSite(ctx, args[0], args[1], args[2], bootstrapActor())
	if err != nil {
		bootstrapFail("create site", err)
	}
	fmt.Printf("site created: %s  %s (%s, audited)\n", s.ID, s.Name, args[2])
}

// groupCreate: cendoryx-admin group create <tenant-uuid> <site-uuid> <name> <device-mode>
func groupCreate(ctx context.Context, db *store.PG, args []string) {
	if len(args) != 4 {
		usage()
	}
	g, p, err := db.CreateGroup(ctx, args[0], args[1], args[2], args[3], bootstrapActor())
	if err != nil {
		bootstrapFail("create group", err)
	}
	fmt.Printf("group created: %s  %s (%s, audited)\n", g.ID, g.Name, args[3])
	fmt.Printf("policy created: %s  %s (empty; edit and publish it in the dashboard)\n", p.ID, p.Name)
}

// adminCreate: CENDORYX_ADMIN_PASSWORD=... cendoryx-admin admin create <tenant-uuid> <email> <role> <display name>
func adminCreate(ctx context.Context, db *store.PG, args []string) {
	if len(args) < 4 {
		usage()
	}
	password := os.Getenv("CENDORYX_ADMIN_PASSWORD")
	if password == "" {
		log.Fatal("set CENDORYX_ADMIN_PASSWORD (at least 12 characters) for this command")
	}
	email := auth.NormalizeEmail(args[1])
	if !strings.Contains(email, "@") {
		log.Fatalf("%q is not an email address", args[1])
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		log.Fatalf("hash password: %v", err)
	}
	a, err := db.CreateAdmin(ctx, args[0], email, strings.Join(args[3:], " "), args[2], hash, bootstrapActor())
	if err != nil {
		bootstrapFail("create admin", err)
	}
	fmt.Printf("admin created: %s  %s (%s, two-factor off: enable it with enable-2fa or in the dashboard)\n", a.ID, a.Name, args[2])
}
