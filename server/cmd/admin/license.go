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
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func parseLicenseActivateArgs(args []string) (filePath, pubSpec string, replaceManaged bool, err error) {
	fs := flag.NewFlagSet("license activate", flag.ContinueOnError)
	tenant := fs.String("tenant", "", "legacy tenant uuid (optional; license now covers the whole installation)")
	file := fs.String("file", "license.json", "license file from the authority")
	pub := fs.String("public", "", "authority public key/keyring spec or file path (dev builds without embedded keys only)")
	replace := fs.Bool("replace-managed", false, "replace existing managed license configuration (instance_settings['license.signed_file'])")
	if err := fs.Parse(args); err != nil {
		return "", "", false, err
	}
	_ = *tenant
	return *file, *pub, *replace, nil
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

type licenseActivateDB interface {
	QueryPublicIdentity(ctx context.Context) (identity.Public, error)
	ListInstanceSettings(ctx context.Context) (map[string][]byte, error)
	GetInstalledLicenseSet(ctx context.Context) (*store.InstalledLicenseSet, error)
	GetLicenseReplacementFloor(ctx context.Context) (*store.LicenseReplacementFloor, error)
	PutInstanceSettings(ctx context.Context, values map[string][]byte, updatedBy string, audit store.SettingsAudit, onlyIfAbsent bool, now time.Time) (int, error)
	ActivateInstanceLicense(ctx context.Context, lp license.Payload, payload []byte, signature string, now time.Time) (store.LicenseRecord, error)
}

type pgLicenseActivateDB struct {
	db *store.PG
}

func (p pgLicenseActivateDB) QueryPublicIdentity(ctx context.Context) (identity.Public, error) {
	return identity.ReadPublic(ctx, p.db)
}

func (p pgLicenseActivateDB) ListInstanceSettings(ctx context.Context) (map[string][]byte, error) {
	return p.db.ListInstanceSettings(ctx)
}

func (p pgLicenseActivateDB) GetInstalledLicenseSet(ctx context.Context) (*store.InstalledLicenseSet, error) {
	return p.db.GetInstalledLicenseSet(ctx)
}

func (p pgLicenseActivateDB) GetLicenseReplacementFloor(ctx context.Context) (*store.LicenseReplacementFloor, error) {
	return p.db.GetLicenseReplacementFloor(ctx)
}

func (p pgLicenseActivateDB) PutInstanceSettings(ctx context.Context, values map[string][]byte, updatedBy string, audit store.SettingsAudit, onlyIfAbsent bool, now time.Time) (int, error) {
	return p.db.PutInstanceSettings(ctx, values, updatedBy, audit, onlyIfAbsent, now)
}

func (p pgLicenseActivateDB) ActivateInstanceLicense(ctx context.Context, lp license.Payload, payload []byte, signature string, now time.Time) (store.LicenseRecord, error) {
	return p.db.ActivateInstanceLicense(ctx, lp, payload, signature, now)
}

func activateLicenseWithDB(ctx context.Context, db licenseActivateDB, data []byte, ring license.KeyRing, replaceManaged bool, now time.Time) (store.LicenseRecord, string, error) {
	instPub, err := db.QueryPublicIdentity(ctx)
	if err != nil {
		return store.LicenseRecord{}, "", fmt.Errorf("read installation identity: %w", err)
	}
	lp, err := license.VerifyForInstallation(data, ring, instPub.InstanceID, instPub.KeyFingerprint)
	if err != nil {
		return store.LicenseRecord{}, "", fmt.Errorf("license does not verify: %w", err)
	}
	if lp.EffectiveFormatVersion() < 2 {
		return store.LicenseRecord{}, "", license.ErrLegacyV1NotAccepted
	}
	var f license.File
	if err := json.Unmarshal(data, &f); err != nil {
		return store.LicenseRecord{}, "", fmt.Errorf("decode license file: %w", err)
	}

	settings, err := db.ListInstanceSettings(ctx)
	if err != nil {
		return store.LicenseRecord{}, "", fmt.Errorf("read instance settings: %w", err)
	}
	// This command only takes v2 files. Over a v3 set it would leave the server with a license it
	// refuses to honour, and -replace-managed would also drop the License Server connection.
	curSet, err := db.GetInstalledLicenseSet(ctx)
	if err != nil {
		return store.LicenseRecord{}, "", fmt.Errorf("read installed license set: %w", err)
	}
	if curSet != nil && curSet.FormatVersion >= license.SetFormatVersion {
		return store.LicenseRecord{}, "", fmt.Errorf("%w: nothing was changed. Get a new license file from the License Server and import it in the dashboard (Settings > License)", license.ErrDowngradeV2)
	}
	_, hasManaged := settings["license.signed_file"]
	var conn licenseserver.Connection
	if rawConn, ok := settings["license.connection"]; ok && len(rawConn) > 0 {
		if err := json.Unmarshal(rawConn, &conn); err != nil {
			return store.LicenseRecord{}, "", fmt.Errorf("decode license.connection: %w", err)
		}
	}
	if hasManaged && !replaceManaged {
		return store.LicenseRecord{}, "", errors.New("managed license configuration (instance_settings['license.signed_file']) takes precedence over instance_license, so CLI activation into instance_license alone would not take effect; use the dashboard/API (POST /v1/instance/license) or re-run with -replace-managed")
	}

	if (hasManaged && replaceManaged) || (!hasManaged && conn.Revoked) {
		floor, err := db.GetLicenseReplacementFloor(ctx)
		if err != nil {
			return store.LicenseRecord{}, "", fmt.Errorf("read license replacement floor: %w", err)
		}
		if err := licenseserver.CheckReplacementFloor(lp, floor, conn, true); err != nil {
			return store.LicenseRecord{}, "", err
		}
	}

	canonical, err := json.Marshal(lp)
	if err != nil {
		return store.LicenseRecord{}, "", fmt.Errorf("marshal canonical license: %w", err)
	}
	var hwmBytes []byte
	if nowUTC := now.UTC(); !nowUTC.IsZero() {
		var storedHWM time.Time
		if rawHWM, ok := settings[store.SettingLicenseHighWaterAt]; ok && len(rawHWM) > 0 {
			var s string
			if json.Unmarshal(rawHWM, &s) == nil {
				if parsed, pErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(s)); pErr == nil {
					storedHWM = parsed.UTC()
				}
			}
		}
		if nowUTC.After(storedHWM) {
			hwmBytes, _ = json.Marshal(nowUTC.Format(time.RFC3339))
		}
	}

	source := "instance_license"
	if hasManaged && replaceManaged {
		fileBytes, err := json.Marshal(license.File{License: lp, Signature: f.Signature})
		if err != nil {
			return store.LicenseRecord{}, "", fmt.Errorf("marshal managed license file: %w", err)
		}
		connBytes, err := json.Marshal(licenseserver.Connection{})
		if err != nil {
			return store.LicenseRecord{}, "", fmt.Errorf("marshal license connection: %w", err)
		}
		kv := map[string][]byte{
			store.SettingLicenseSignedFile: fileBytes,
			store.SettingLicenseConnection: connBytes,
		}
		if len(hwmBytes) > 0 {
			kv[store.SettingLicenseHighWaterAt] = hwmBytes
		}
		if _, err := db.PutInstanceSettings(ctx, kv, "cli:license-activate", store.SettingsAudit{}, false, now); err != nil {
			return store.LicenseRecord{}, "", fmt.Errorf("replace managed license: %w", err)
		}
		source = "managed"
	} else if !hasManaged && conn.Revoked {
		connBytes, err := json.Marshal(licenseserver.Connection{})
		if err != nil {
			return store.LicenseRecord{}, "", fmt.Errorf("marshal license connection: %w", err)
		}
		kv := map[string][]byte{store.SettingLicenseConnection: connBytes}
		if len(hwmBytes) > 0 {
			kv[store.SettingLicenseHighWaterAt] = hwmBytes
		}
		if _, err := db.PutInstanceSettings(ctx, kv, "cli:license-activate", store.SettingsAudit{}, false, now); err != nil {
			return store.LicenseRecord{}, "", fmt.Errorf("clear revoked license connection: %w", err)
		}
	} else if len(hwmBytes) > 0 {
		if _, err := db.PutInstanceSettings(ctx, map[string][]byte{store.SettingLicenseHighWaterAt: hwmBytes}, "cli:license-activate", store.SettingsAudit{}, false, now); err != nil {
			return store.LicenseRecord{}, "", fmt.Errorf("update license high-water mark: %w", err)
		}
	}

	rec, err := db.ActivateInstanceLicense(ctx, lp, canonical, f.Signature, now)
	if err != nil {
		return store.LicenseRecord{}, "", fmt.Errorf("activate: %w", err)
	}
	return rec, source, nil
}

// licenseActivate verifies the file against trusted authority keys (and for v2, this
// installation's instance_id and public key fingerprint) and stores it in instance_license
// (and instance_settings when -replace-managed is set).
func licenseActivate(ctx context.Context, db *store.PG, args []string) {
	filePath, pubSpec, replaceManaged, err := parseLicenseActivateArgs(args)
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

	rec, source, err := activateLicenseWithDB(ctx, pgLicenseActivateDB{db: db}, data, ring, replaceManaged, time.Now().UTC())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("license activated (v%d): %d seats, %s edition, %s term, instance=%s authoritative_source=%s\n", rec.FormatVersion, rec.Seats, rec.Edition, rec.Term, rec.InstanceID, source)
}
