package main

// The license subcommands of cendoryx-admin (ADR 0008, roadmap Fase 3). In production the
// CENTRAL authority signs and the distribution server only activates; the issue/keygen
// commands here exist so a single-box on-prem deployment (and tonight's development) can
// complete the flow without the central server. Private keys stay on disk under keys/
// (gitignored) and never enter the database.
//
//	cendoryx-admin license keygen  -out keys/license
//	cendoryx-admin license issue   -private keys/license.ed25519 -tenant <uuid> -seats 100 -edition professional -term annual -months 12 -out license.json
//	cendoryx-admin license activate -tenant <uuid> -file license.json [-public keys/license.pub]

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

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func licenseKeygen(args []string) {
	fs := flag.NewFlagSet("license keygen", flag.ExitOnError)
	out := fs.String("out", "keys/license", "base path for <out>.ed25519 (private) and <out>.pub (public)")
	_ = fs.Parse(args)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatalf("generate key: %v", err)
	}
	if err := os.WriteFile(*out+".ed25519", []byte(base64.StdEncoding.EncodeToString(priv)), 0o600); err != nil {
		log.Fatalf("write private key: %v", err)
	}
	if err := os.WriteFile(*out+".pub", []byte(base64.StdEncoding.EncodeToString(pub)), 0o644); err != nil {
		log.Fatalf("write public key: %v", err)
	}
	fmt.Printf("private key: %s.ed25519 (keep offline, back it up)\npublic key:  %s.pub\nCENDORYX_LICENSE_PUBLIC_KEY=%s\n", *out, *out, base64.StdEncoding.EncodeToString(pub))
}

func licenseIssue(args []string) {
	fs := flag.NewFlagSet("license issue", flag.ExitOnError)
	privPath := fs.String("private", "keys/license.ed25519", "base64 ed25519 private key of the license authority")
	tenant := fs.String("tenant", "", "tenant uuid the license is for")
	instance := fs.String("instance", "", "instance uuid (default: minted fresh)")
	seats := fs.Int("seats", 10, "device seat count")
	edition := fs.String("edition", "professional", "essential | professional | enterprise")
	term := fs.String("term", "annual", "monthly | annual | perpetual")
	months := fs.Int("months", 12, "validity for monthly/annual")
	maintenanceMonths := fs.Int("maintenance-months", 12, "maintenance window for perpetual")
	out := fs.String("out", "license.json", "output license file")
	_ = fs.Parse(args)
	if *tenant == "" || len(*tenant) != 36 {
		log.Fatalf("-tenant must be a uuid")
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
	instanceID := *instance
	if instanceID == "" {
		instanceID = newUUID()
	}
	lp := license.Payload{
		InstanceID: instanceID, Seats: *seats, Edition: *edition, Term: *term, IssuedAt: now,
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
	fmt.Printf("license written to %s (instance %s, %d seats, %s/%s)\n", *out, instanceID, lp.Seats, lp.Edition, lp.Term)
}

// licenseActivate verifies the file against the authority public key and stores it. This
// is the ONLY write path into the license table, and it never accepts an unverified file.
func licenseActivate(ctx context.Context, db *store.PG, args []string) {
	fs := flag.NewFlagSet("license activate", flag.ExitOnError)
	tenant := fs.String("tenant", "", "tenant uuid")
	file := fs.String("file", "license.json", "license file from the authority")
	pubPath := fs.String("public", "", "authority public key (base64 file); default CENDORYX_LICENSE_PUBLIC_KEY")
	_ = fs.Parse(args)
	if *tenant == "" || len(*tenant) != 36 {
		log.Fatalf("-tenant must be a uuid")
	}
	data, err := os.ReadFile(*file)
	if err != nil {
		log.Fatalf("read license: %v", err)
	}
	pubB64 := *pubPath
	if pubB64 == "" {
		pubB64 = os.Getenv("CENDORYX_LICENSE_PUBLIC_KEY")
	}
	if pubB64 == "" {
		log.Fatalf("no public key: pass -public or set CENDORYX_LICENSE_PUBLIC_KEY")
	}
	if pubBytes, err := os.ReadFile(pubB64); err == nil {
		pubB64 = strings.TrimSpace(string(pubBytes))
	}
	pubRaw, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		log.Fatalf("public key is not base64 ed25519")
	}
	lp, err := license.ParseAndVerify(data, ed25519.PublicKey(pubRaw))
	if err != nil {
		log.Fatalf("license does not verify: %v", err)
	}
	var f license.File
	_ = json.Unmarshal(data, &f)
	canonical, _ := json.Marshal(lp)
	if _, err := db.ActivateLicense(ctx, *tenant, lp, canonical, f.Signature, time.Now().UTC()); err != nil {
		log.Fatalf("activate: %v", err)
	}
	fmt.Printf("license activated: %d seats, %s edition, %s term\n", lp.Seats, lp.Edition, lp.Term)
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
