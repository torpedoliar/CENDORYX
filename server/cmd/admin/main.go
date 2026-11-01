// Command admin is the offline recovery path for a Cendoryx administrator.
//
// Fase 0 has no email delivery, so there is no self-service reset: whoever can run a
// process against the database (the on-prem operator, or the platform engineer) is the
// recovery channel. That is deliberate — an HTTP reset without a second channel would be
// a backdoor. See ADR 0023.
//
//	cendoryx-admin list
//	cendoryx-admin unlock <email>
//	CENDORYX_ADMIN_PASSWORD=... cendoryx-admin set-password <email>
//	cendoryx-admin reset-totp <email>
//
// It needs CENDORYX_DATABASE_URL pointing at a role that may write admin_user
// (cendoryx_migrator in development). The runtime role cannot, by design.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	url := os.Getenv("CENDORYX_DATABASE_URL")
	if url == "" {
		log.Fatal("CENDORYX_DATABASE_URL is required (use a role that may write admin_user)")
	}
	db, err := store.Open(ctx, url)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer db.Close()

	switch os.Args[1] {
	case "list":
		list(ctx, db)
	case "unlock":
		unlock(ctx, db, arg(2))
	case "set-password":
		setPassword(ctx, db, arg(2))
	case "reset-totp":
		resetTOTP(ctx, db, arg(2))
	default:
		usage()
	}
}

func arg(n int) string {
	if len(os.Args) <= n {
		usage()
	}
	return os.Args[n]
}

func usage() {
	fmt.Fprintln(os.Stderr, strings.Join([]string{
		"usage:",
		"  cendoryx-admin list",
		"  cendoryx-admin unlock <email>",
		"  CENDORYX_ADMIN_PASSWORD=... cendoryx-admin set-password <email>",
		"  cendoryx-admin reset-totp <email>",
		"",
		"Every command except 'list' and 'unlock' revokes the admin's live sessions.",
	}, "\n"))
	os.Exit(2)
}

func list(ctx context.Context, db *store.PG) {
	admins, err := db.ListAdmins(ctx)
	if err != nil {
		log.Fatalf("list admins: %v", err)
	}
	now := time.Now()
	for _, a := range admins {
		state := "active"
		if !a.Active {
			state = "disabled"
		}
		lock := "-"
		if a.LockedUntil != nil && now.Before(*a.LockedUntil) {
			lock = "locked until " + a.LockedUntil.UTC().Format(time.RFC3339)
		}
		fmt.Printf("%-32s %-16s %-8s %-32s %s\n", a.Email, a.Role, state, lock, a.DisplayName)
	}
}

// findAdmin resolves a typed address the same way sign-in does, so a typo fails loudly
// instead of quietly matching nothing.
func findAdmin(ctx context.Context, db *store.PG, raw string) store.Admin {
	email := auth.NormalizeEmail(raw)
	admin, err := db.FindAdminByEmail(ctx, email)
	if errors.Is(err, store.ErrAdminNotFound) {
		log.Fatalf("no admin with the address %q (addresses are lowercase ASCII)", email)
	}
	if err != nil {
		log.Fatalf("look up admin: %v", err)
	}
	return admin
}

func unlock(ctx context.Context, db *store.PG, raw string) {
	admin := findAdmin(ctx, db, raw)
	if err := db.ClearLoginFailures(ctx, auth.EmailKey(admin.Email)); err != nil {
		log.Fatalf("clear throttle: %v", err)
	}
	fmt.Printf("unlocked %s: failure counter and lock cleared\n", admin.Email)
}

func setPassword(ctx context.Context, db *store.PG, raw string) {
	password := os.Getenv("CENDORYX_ADMIN_PASSWORD")
	if password == "" {
		log.Fatal("set CENDORYX_ADMIN_PASSWORD (at least 12 characters) for this command")
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		log.Fatalf("hash password: %v", err)
	}
	admin := findAdmin(ctx, db, raw)
	revoked, err := db.SetAdminPassword(ctx, admin.ID, hash)
	if err != nil {
		log.Fatalf("set password: %v", err)
	}
	fmt.Printf("password updated for %s; %d live session(s) revoked\n", admin.Email, revoked)
}

func resetTOTP(ctx context.Context, db *store.PG, raw string) {
	secret := strings.TrimSpace(os.Getenv("CENDORYX_ADMIN_TOTP_SECRET"))
	if secret == "" {
		var err error
		if secret, err = auth.NewTOTPSecret(); err != nil {
			log.Fatalf("generate secret: %v", err)
		}
	}
	admin := findAdmin(ctx, db, raw)
	revoked, err := db.SetAdminTOTPSecret(ctx, admin.ID, secret)
	if err != nil {
		log.Fatalf("set TOTP secret: %v", err)
	}
	code, err := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	if err != nil {
		log.Fatalf("current code: %v", err)
	}
	fmt.Printf("TOTP secret replaced for %s; %d live session(s) revoked\n", admin.Email, revoked)
	fmt.Printf("new secret: %s\n", secret)
	fmt.Printf("current code: %s (enrol it before the next step)\n", code)
}
