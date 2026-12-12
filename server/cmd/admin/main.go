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
	if !validatePreDBCommand(os.Args) {
		usage()
	}
	if os.Args[1] == "encrypt-bootstrap" {
		encryptBootstrap(os.Args[2:])
		return
	}
	if os.Args[1] == "decrypt-bootstrap" {
		decryptBootstrap(os.Args[2:])
		return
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
	case "enable-2fa":
		enable2FA(ctx, db, arg(2))
	case "disable-2fa":
		disable2FA(ctx, db, arg(2))
	case "partner":
		if len(os.Args) < 3 {
			usage()
		}
		switch os.Args[2] {
		case "create":
			partnerCreate(ctx, db, os.Args[3:])
		case "tenants":
			partnerTenants(ctx, db, os.Args[3:])
		case "key":
			partnerKey(ctx, db, os.Args[3:])
		default:
			usage()
		}
	case "tenant":
		if len(os.Args) < 3 {
			usage()
		}
		switch os.Args[2] {
		case "create":
			tenantCreate(ctx, db, os.Args[3:])
		default:
			usage()
		}
	case "site", "group", "admin":
		if len(os.Args) < 3 || os.Args[2] != "create" {
			usage()
		}
		switch os.Args[1] {
		case "site":
			siteCreate(ctx, db, os.Args[3:])
		case "group":
			groupCreate(ctx, db, os.Args[3:])
		case "admin":
			adminCreate(ctx, db, os.Args[3:])
		}
	case "retention":
		if len(os.Args) < 3 {
			usage()
		}
		_ = os.Args[2]
		retentionCustody(ctx, db, os.Args[3:])
	case "license":
		if len(os.Args) < 3 {
			usage()
		}
		switch os.Args[2] {
		case "activate":
			licenseActivate(ctx, db, os.Args[3:])
		default:
			usage()
		}
	default:
		usage()
	}
}

func validatePreDBCommand(args []string) bool {
	if len(args) < 2 {
		return false
	}
	if args[1] == "license" && (len(args) < 3 || args[2] != "activate") {
		return false
	}
	return true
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
		"  cendoryx-admin enable-2fa <email>   (mint + print the secret, ADR 0051)",
		"  cendoryx-admin disable-2fa <email>  (turn the second factor off)",
		"  cendoryx-admin license activate -file license.json  (ADR 0008)",
		"  cendoryx-admin encrypt-bootstrap [--passphrase-file <path> | --passphrase-fd <n>] <in.conf> <out.conf.enc>",
		"  cendoryx-admin decrypt-bootstrap [--passphrase-file <path> | --passphrase-fd <n> | --passphrase <pass>] <in.enc> <out.conf>",
		"  cendoryx-admin retention [args...]  (per-category windows, ADR 0010)",
		"  cendoryx-admin partner create <name>|tenants <uuid>|key <uuid>  (bootstrap, ADR 0023)",
		"  cendoryx-admin tenant create <partner-uuid> <name>",
		"  cendoryx-admin site create <tenant-uuid> <name> <IANA time zone, e.g. Asia/Jakarta>",
		"  cendoryx-admin group create <tenant-uuid> <site-uuid> <name> <dedicated|shared_login|shared_anonymous>",
		"     (also creates the group's empty policy; edit and publish it in the dashboard)",
		"  CENDORYX_ADMIN_PASSWORD=... cendoryx-admin admin create <tenant-uuid> <email> <role> <display name>",
		"     (roles: owner, admin, operator_manager, helpdesk, viewer; 2FA starts off)",
		"",
		"Every command except 'list', 'unlock' and 'partner tenants' revokes the admin's live sessions.",
		"Bootstrap (partner/tenant) needs a role that may write partner/tenant (cendoryx_migrator in",
		"development); account recovery needs one that may write admin_user — both deliberate, ADR 0023.",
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

// cliActor is what the audit log records for a privileged CLI action: the tool, plus the OS
// user when the environment exposes one, so an operator's shell is traceable.
func cliActor() store.AuditActor {
	who := strings.TrimSpace(os.Getenv("USERNAME"))
	if who == "" {
		who = strings.TrimSpace(os.Getenv("USER"))
	}
	if who == "" {
		who = "unknown"
	}
	return store.AuditActor{Kind: "cli", Identifier: "cendoryx-admin:" + who}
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
	cleared, err := db.UnlockAdmin(ctx, admin.ID, cliActor())
	if err != nil {
		log.Fatalf("clear throttle: %v", err)
	}
	if !cleared {
		fmt.Printf("%s was not locked; nothing to clear, nothing to audit\n", admin.Email)
		return
	}
	fmt.Printf("unlocked %s: failure counter and lock cleared (audited)\n", admin.Email)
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
	revoked, err := db.SetAdminPassword(ctx, admin.ID, hash, cliActor())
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
	revoked, err := db.SetAdminTOTPSecret(ctx, admin.ID, secret, cliActor())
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

// enable2FA mints a fresh secret for an account that does not have one yet and prints it
// once (ADR 0051, offline recovery path — the same doctrine as reset-totp, ADR 0023).
func enable2FA(ctx context.Context, db *store.PG, raw string) {
	secret := strings.TrimSpace(os.Getenv("CENDORYX_ADMIN_TOTP_SECRET"))
	if secret == "" {
		var err error
		if secret, err = auth.NewTOTPSecret(); err != nil {
			log.Fatalf("generate secret: %v", err)
		}
	}
	admin := findAdmin(ctx, db, raw)
	if admin.TOTPSecret != "" {
		log.Fatalf("%s already has a second factor — use reset-totp to rotate it", admin.Email)
	}
	revoked, err := db.EnableAdminTOTP(ctx, admin.ID, secret, cliActor())
	if err != nil {
		log.Fatalf("enable 2fa: %v", err)
	}
	code, err := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	if err != nil {
		log.Fatalf("current code: %v", err)
	}
	fmt.Printf("two-factor enabled for %s; %d live session(s) revoked\n", admin.Email, revoked)
	fmt.Printf("new secret: %s\n", secret)
	fmt.Printf("current code: %s\n", code)
}

// disable2FA turns the second factor off (ADR 0051). Result must not be run through the
// IPv4-only CLI in production unless the operator explicitly means to weaken the account.
func disable2FA(ctx context.Context, db *store.PG, raw string) {
	admin := findAdmin(ctx, db, raw)
	if admin.TOTPSecret == "" {
		fmt.Printf("%s has no second factor; nothing to disable\n", admin.Email)
		return
	}
	revoked, err := db.DisableAdminTOTP(ctx, admin.ID, cliActor())
	if err != nil {
		log.Fatalf("disable 2fa: %v", err)
	}
	fmt.Printf("two-factor disabled for %s; %d live session(s) revoked — sign in now uses the password only\n", admin.Email, revoked)
}
