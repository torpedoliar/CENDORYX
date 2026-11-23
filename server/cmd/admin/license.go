package main

// The license subcommands of cendoryx-admin (ADR 0008, ADR 0059). In production the
// central License Server authority signs and the distribution server only activates; the
// issue/keygen commands here exist so an offline or single-box deployment can complete the
// flow directly. Private keys stay offline (keys/, gitignored) and never enter the DB.
//
//	cendoryx-admin license keygen  -out keys/license [-id k1]
//	cendoryx-admin license issue   -private keys/license.ed25519 -key-id k1 -instance <uuid> -fingerprint <sha256-hex> -seats 100 -edition professional -term annual -months 12 -out license.json
//	cendoryx-admin license activate -file license.json [-public keys/license.pub | "k1:<base64>"]

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func licenseKeygen(args []string) {
	fs := flag.NewFlagSet("license keygen", flag.ExitOnError)
	out := fs.String("out", "keys/license", "base path for <out>.ed25519 (private) and <out>.pub (public)")
	keyID := fs.String("id", "k1", "key_id label printed in keyring snippet")
	_ = fs.Parse(args)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatalf("generate key: %v", err)
	}
	if err := os.WriteFile(*out+".ed25519", []byte(base64.StdEncoding.EncodeToString(priv)), 0o600); err != nil {
		log.Fatalf("write private key: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	if err := os.WriteFile(*out+".pub", []byte(pubB64), 0o644); err != nil {
		log.Fatalf("write public key: %v", err)
	}
	fmt.Printf("private key: %s.ed25519 (keep offline, back it up)\npublic key:  %s.pub\nCENDORYX_LICENSE_PUBLIC_KEY=%s:%s\n", *out, *out, *keyID, pubB64)
}

func licenseIssue(args []string) {
	fs := flag.NewFlagSet("license issue", flag.ExitOnError)
	privPath := fs.String("private", "keys/license.ed25519", "base64 ed25519 private key of the license authority")
	format := fs.Int("format", 2, "license format version (2 = bound to installation identity, 1 = legacy)")
	keyID := fs.String("key-id", "k1", "authority key_id for format 2")
	tenant := fs.String("tenant", "", "legacy tenant uuid (optional; ignored by v2)")
	instance := fs.String("instance", "", "target installation instance_id UUID (required for format 2)")
	fingerprint := fs.String("fingerprint", "", "target installation SHA-256 Ed25519 public key fingerprint (64 hex chars, required for format 2)")
	seats := fs.Int("seats", 10, "device seat count")
	edition := fs.String("edition", "professional", "essential | professional | enterprise")
	term := fs.String("term", "annual", "monthly | annual | perpetual")
	months := fs.Int("months", 12, "validity for monthly/annual")
	maintenanceMonths := fs.Int("maintenance-months", 12, "maintenance window for perpetual")
	out := fs.String("out", "license.json", "output license file")
	_ = fs.Parse(args)
	_ = *tenant

	if *format != 1 && *format != 2 {
		log.Fatalf("-format must be 1 or 2")
	}
	if !license.Editions[*edition] || !license.Terms[*term] {
		log.Fatalf("unknown edition or term")
	}
	if *seats < 1 {
		log.Fatalf("-seats must be >= 1")
	}
	raw, err := os.ReadFile(*privPath)
	if err != nil {
		log.Fatalf("read private key: %v", err)
	}
	priv, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		log.Fatalf("private key is not base64 ed25519")
	}
	now := time.Now().UTC()
	instanceID := ids.Normalize(*instance)
	lp := license.Payload{
		Seats: *seats, Edition: *edition, Term: *term, IssuedAt: now,
	}
	if *format == 2 {
		if !ids.IsUUID(instanceID) {
			log.Fatalf("-instance must be a canonical UUID for v2 licenses")
		}
		fp := strings.ToLower(strings.TrimSpace(*fingerprint))
		if len(fp) != 64 {
			log.Fatalf("-fingerprint must be a 64-hex SHA-256 fingerprint for v2 licenses")
		}
		if strings.TrimSpace(*keyID) == "" {
			log.Fatalf("-key-id is required for v2 licenses")
		}
		lp.FormatVersion = 2
		lp.InstanceID = instanceID
		lp.InstanceKeyFingerprint = fp
		lp.KeyID = strings.TrimSpace(*keyID)
	} else {
		if instanceID == "" {
			instanceID = newUUID()
		}
		if !ids.IsUUID(instanceID) {
			log.Fatalf("-instance must be a canonical UUID")
		}
		lp.InstanceID = instanceID
	}
	if *term == "perpetual" {
		m := now.AddDate(0, *maintenanceMonths, 0)
		lp.MaintenanceUntil = &m
	} else {
		e := now.AddDate(0, *months, 0)
		lp.ExpiresAt = &e
	}
	canonical, err := json.Marshal(lp)
	if err != nil {
		log.Fatalf("encode payload: %v", err)
	}
	sig := ed25519.Sign(ed25519.PrivateKey(priv), canonical)
	file, err := json.MarshalIndent(license.File{License: lp, Signature: base64.StdEncoding.EncodeToString(sig)}, "", "  ")
	if err != nil {
		log.Fatalf("encode file: %v", err)
	}
	if err := os.WriteFile(*out, file, 0o644); err != nil {
		log.Fatalf("write license: %v", err)
	}
	fmt.Printf("license v%d written to %s (instance %s, key_id=%s, %d seats, %s/%s)\n", *format, *out, instanceID, lp.KeyID, lp.Seats, lp.Edition, lp.Term)
}

// licenseActivate verifies the file against trusted authority keys (and for v2, this
// installation's instance_id and public key fingerprint) and stores it in instance_license.
func licenseActivate(ctx context.Context, db *store.PG, args []string) {
	fs := flag.NewFlagSet("license activate", flag.ExitOnError)
	tenant := fs.String("tenant", "", "legacy tenant uuid (optional; license now covers the whole installation)")
	file := fs.String("file", "license.json", "license file from the authority")
	pubSpec := fs.String("public", "", "authority public key/keyring spec or file path (optional when embedded or CENDORYX_LICENSE_PUBLIC_KEY set)")
	_ = fs.Parse(args)
	_ = *tenant

	data, err := os.ReadFile(*file)
	if err != nil {
		log.Fatalf("read license: %v", err)
	}

	var ring license.KeyRing
	if *pubSpec != "" {
		spec := *pubSpec
		if pubBytes, err := os.ReadFile(*pubSpec); err == nil {
			spec = strings.TrimSpace(string(pubBytes))
		}
		ring, err = license.ParseKeyRing(spec)
	} else {
		ring, err = license.ResolveKeyRing(os.Getenv("CENDORYX_LICENSE_PUBLIC_KEY"))
	}
	if err != nil {
		log.Fatalf("invalid authority public key(s): %v", err)
	}
	if ring.Len() == 0 {
		log.Fatalf("no trusted authority keys configured: pass -public, set CENDORYX_LICENSE_PUBLIC_KEY, or use a binary with embedded keys")
	}

	instPub, err := identity.ReadPublic(ctx, db)
	if err != nil {
		log.Fatalf("read installation identity: %v", err)
	}
	lp, err := license.VerifyForInstallation(data, ring, instPub.InstanceID, instPub.KeyFingerprint)
	if err != nil {
		log.Fatalf("license does not verify: %v", err)
	}
	var f license.File
	_ = json.Unmarshal(data, &f)
	canonical, _ := json.Marshal(lp)
	rec, err := db.ActivateInstanceLicense(ctx, lp, canonical, f.Signature, time.Now().UTC())
	if err != nil {
		log.Fatalf("activate: %v", err)
	}
	fmt.Printf("license activated (v%d): %d seats, %s edition, %s term, instance=%s\n", rec.FormatVersion, rec.Seats, rec.Edition, rec.Term, rec.InstanceID)
}

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		log.Fatalf("entropy: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
