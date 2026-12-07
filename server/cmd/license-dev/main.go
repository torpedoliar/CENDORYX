// Command license-dev is an internal development/test tool for generating synthetic
// Ed25519 authority keypairs and signing local dev/test license files. It must never be
// built into or shipped with customer release packages.
//
//	go run ./cmd/license-dev keygen -out keys/license [-id k1]
//	go run ./cmd/license-dev issue  -private keys/license.ed25519 -key-id k1 -instance <uuid> -fingerprint <sha256-hex> -seats 100 -edition professional -term annual -months 12 -out license.json
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	if len(args) < 1 {
		return errors.New("usage: license-dev <keygen|issue> [flags]")
	}
	switch args[0] {
	case "keygen":
		return runKeygen(args[1:])
	case "issue":
		return runIssue(args[1:])
	default:
		return fmt.Errorf("unknown subcommand %q (expected keygen or issue)", args[0])
	}
}

func runKeygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	out := fs.String("out", "keys/license", "base path for <out>.ed25519 (private) and <out>.pub (public)")
	keyID := fs.String("id", "k1", "key_id label printed in keyring snippet")
	if err := fs.Parse(args); err != nil {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("generate key: %w", err)
	}
	if err := os.WriteFile(*out+".ed25519", []byte(base64.StdEncoding.EncodeToString(priv)), 0o600); err != nil {
		return fmt.Errorf("write private key: %w", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	if err := os.WriteFile(*out+".pub", []byte(pubB64), 0o644); err != nil {
		return fmt.Errorf("write public key: %w", err)
	}
	fmt.Printf("private key: %s.ed25519 (keep offline, dev/test only)\npublic key:  %s.pub\nCENDORYX_LICENSE_PUBLIC_KEY=%s:%s\n", *out, *out, *keyID, pubB64)
	return nil
}

func runIssue(args []string) error {
	fs := flag.NewFlagSet("issue", flag.ContinueOnError)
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
	if err := fs.Parse(args); err != nil {
		return err
	}
	_ = *tenant

	if *format != 1 && *format != 2 {
		return errors.New("-format must be 1 or 2")
	}
	if !license.Editions[*edition] || !license.Terms[*term] {
		return errors.New("unknown edition or term")
	}
	if *seats < 1 {
		return errors.New("-seats must be >= 1")
	}
	raw, err := os.ReadFile(*privPath)
	if err != nil {
		return fmt.Errorf("read private key: %w", err)
	}
	priv, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		return errors.New("private key is not base64 ed25519")
	}
	now := time.Now().UTC()
	instanceID := ids.Normalize(*instance)
	lp := license.Payload{
		Seats: *seats, Edition: *edition, Term: *term, IssuedAt: now,
	}
	if *format == 2 {
		if !ids.IsUUID(instanceID) {
			return errors.New("-instance must be a canonical UUID for v2 licenses")
		}
		fp := strings.ToLower(strings.TrimSpace(*fingerprint))
		if len(fp) != 64 {
			return errors.New("-fingerprint must be a 64-hex SHA-256 fingerprint for v2 licenses")
		}
		if strings.TrimSpace(*keyID) == "" {
			return errors.New("-key-id is required for v2 licenses")
		}
		lp.FormatVersion = 2
		lp.InstanceID = instanceID
		lp.InstanceKeyFingerprint = fp
		lp.KeyID = strings.TrimSpace(*keyID)
	} else {
		if instanceID == "" {
			var err error
			if instanceID, err = newUUID(); err != nil {
				return err
			}
		}
		if !ids.IsUUID(instanceID) {
			return errors.New("-instance must be a canonical UUID")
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
		return fmt.Errorf("encode payload: %w", err)
	}
	sig := ed25519.Sign(ed25519.PrivateKey(priv), canonical)
	file, err := json.MarshalIndent(license.File{License: lp, Signature: base64.StdEncoding.EncodeToString(sig)}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode file: %w", err)
	}
	if err := os.WriteFile(*out, file, 0o644); err != nil {
		return fmt.Errorf("write license: %w", err)
	}
	fmt.Printf("license v%d written to %s (instance %s, key_id=%s, %d seats, %s/%s)\n", *format, *out, instanceID, lp.KeyID, lp.Seats, lp.Edition, lp.Term)
	return nil
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("entropy: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
