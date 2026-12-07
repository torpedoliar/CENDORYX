package main

// The license subcommand of cendoryx-admin (ADR 0008, ADR 0059). In production the
// central License Server authority signs and customer installations only activate; dev/test
// key generation and local license signing live in server/cmd/license-dev.
//
//	cendoryx-admin license activate -file license.json

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func parseLicenseActivateArgs(args []string) (filePath, pubSpec string, err error) {
	fs := flag.NewFlagSet("license activate", flag.ContinueOnError)
	tenant := fs.String("tenant", "", "legacy tenant uuid (optional; license now covers the whole installation)")
	file := fs.String("file", "license.json", "license file from the authority")
	pub := fs.String("public", "", "authority public key/keyring spec or file path (dev builds without embedded keys only)")
	if err := fs.Parse(args); err != nil {
		return "", "", err
	}
	_ = *tenant
	return *file, *pub, nil
}

func resolveActivateKeyRing(pubSpec, envOverride string) (license.KeyRing, error) {
	if strings.TrimSpace(pubSpec) != "" {
		if license.HasEmbeddedAuthorityKeys() {
			return nil, errors.New("-public cannot be used on release binaries with embedded authority keys")
		}
		spec := pubSpec
		if pubBytes, err := os.ReadFile(pubSpec); err == nil {
			spec = strings.TrimSpace(string(pubBytes))
		}
		ring, err := license.ParseKeyRing(spec)
		if err != nil {
			return nil, fmt.Errorf("invalid authority public key(s): %w", err)
		}
		if ring.Len() == 0 {
			return nil, errors.New("no trusted authority keys found in -public")
		}
		return ring, nil
	}
	ring, err := license.ResolveKeyRing(envOverride)
	if err != nil {
		return nil, fmt.Errorf("invalid authority public key(s): %w", err)
	}
	if ring.Len() == 0 {
		return nil, errors.New("no trusted authority keys configured: pass -public, set CENDORYX_LICENSE_PUBLIC_KEY, or use a binary with embedded keys")
	}
	return ring, nil
}

// licenseActivate verifies the file against trusted authority keys (and for v2, this
// installation's instance_id and public key fingerprint) and stores it in instance_license.
func licenseActivate(ctx context.Context, db *store.PG, args []string) {
	filePath, pubSpec, err := parseLicenseActivateArgs(args)
	if err != nil {
		log.Fatal(err)
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		log.Fatalf("read license: %v", err)
	}

	ring, err := resolveActivateKeyRing(pubSpec, os.Getenv("CENDORYX_LICENSE_PUBLIC_KEY"))
	if err != nil {
		log.Fatal(err)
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
