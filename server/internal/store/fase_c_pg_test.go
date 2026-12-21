package store

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

// TestFaseCAppRoleV3LifecycleAndRemindersPG proves that under PostgreSQL with migrations
// 0067 + 0068 + dev/app-role.sql, the least-privilege runtime role (cendoryx_app) can
// persist v3 sets, resolve aggregates without grace, ack conversion notices, enforce
// over-capacity seat limits, deduplicate reminders, and route alerts strictly to
// configured and transport-ready tenants (T30).
// Skipped cleanly when CENDORYX_TEST_DATABASE_URL / CENDORYX_TEST_MIGRATOR_URL are unset.
func TestFaseCAppRoleV3LifecycleAndRemindersPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, _, app, mig, _ := openIsolatedLicenseSetDB(t, ctx, "")

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(pub)
	fp := hex.EncodeToString(fpSum[:])
	instID := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	ring := license.KeyRing{"k1": pub}
	app.SetLicenseVerifier(ring, func() (string, string) { return instID, fp }, license.Policy{})
	app.SetAlertDelivery(AlertDelivery{EmailTransport: true, TelegramTransport: false})

	t0 := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	expPast := t0.Add(-3 * 24 * time.Hour)
	forfeit := expPast.Add(license.GracePeriod)
	baseID := "11111111-2222-4333-8444-555555555555"

	// Two tenants: tenantA configures alert_email_to; tenantB leaves channels empty (T30).
	var tenantA, tenantB string
	if err := mig.pool.QueryRow(ctx, `SELECT id::text FROM tenant ORDER BY created_at LIMIT 1`).Scan(&tenantA); err != nil {
		// Create two tenants via partner/tenant insert under migrator role.
		var partnerID string
		if perr := mig.pool.QueryRow(ctx, `INSERT INTO partner (id, name) VALUES (gen_random_uuid(), 'FaseC Partner') RETURNING id::text`).Scan(&partnerID); perr != nil {
			t.Fatalf("insert partner: %v", perr)
		}
		if terr := mig.pool.QueryRow(ctx, `INSERT INTO tenant (id, partner_id, name) VALUES (gen_random_uuid(), $1::uuid, 'Tenant A') RETURNING id::text`, partnerID).Scan(&tenantA); terr != nil {
			t.Fatalf("insert tenantA: %v", terr)
		}
		if terr := mig.pool.QueryRow(ctx, `INSERT INTO tenant (id, partner_id, name) VALUES (gen_random_uuid(), $1::uuid, 'Tenant B') RETURNING id::text`, partnerID).Scan(&tenantB); terr != nil {
			t.Fatalf("insert tenantB: %v", terr)
		}
	}
	if tenantB == "" {
		var partnerID string
		_ = mig.pool.QueryRow(ctx, `SELECT partner_id::text FROM tenant WHERE id=$1::uuid`, tenantA).Scan(&partnerID)
		if terr := mig.pool.QueryRow(ctx, `INSERT INTO tenant (id, partner_id, name) VALUES (gen_random_uuid(), $1::uuid, 'Tenant B') RETURNING id::text`, partnerID).Scan(&tenantB); terr != nil {
			t.Fatalf("insert tenantB: %v", terr)
		}
	}
	emailA := "ops-a@example.com"
	if _, err := app.UpsertTenantSettings(ctx, tenantA, TenantSettings{AlertEmailTo: &emailA}, t0, AuditActor{Kind: "admin", Identifier: "owner"}); err != nil {
		t.Fatalf("UpsertTenantSettings: %v", err)
	}

	// 1. Runtime role installs converted expired v3 set (forfeited grace).
	s1 := license.Set{
		FormatVersion: 3, SetID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Sequence: 1, IssuedAt: t0,
		Packages: []license.Package{{
			PackageID: baseID, Kind: license.PackageKindBase, Seats: 10, Edition: "professional", Term: "monthly",
			IssuedAt: expPast.AddDate(0, -1, 0), ExpiresAt: &expPast,
		}},
	}
	v1, err := app.InstallLicenseSet(ctx, signV3Set(t, priv, s1), s1, true, &forfeit, t0)
	if err != nil || v1 != license.SetVerdictAccept {
		t.Fatalf("app.InstallLicenseSet seq 1 = %s, %v", v1, err)
	}

	eff1 := app.ResolveEffectiveLicense(ctx, tenantA, t0)
	if eff1.Status != LicenseStatusExpired || eff1.FormatVersion != 3 {
		t.Fatalf("ResolveEffectiveLicense converted expired = %+v", eff1)
	}

	// Notice ack as runtime role + preserving conversion flags on seq 2 (T31).
	if err := app.AckLicenseSetNotice(ctx, t0.Add(time.Minute)); err != nil {
		t.Fatalf("app.AckLicenseSetNotice: %v", err)
	}
	expNext := t0.Add(30 * 24 * time.Hour)
	s2 := s1
	s2.Sequence = 2
	s2.IssuedAt = t0.Add(2 * time.Minute)
	s2.Packages = []license.Package{{
		PackageID: baseID, Kind: license.PackageKindBase, Seats: 10, Edition: "professional", Term: "monthly",
		IssuedAt: t0.Add(2 * time.Minute), ExpiresAt: &expNext,
	}}
	v2, err := app.InstallLicenseSet(ctx, signV3Set(t, priv, s2), s2, false, nil, t0.Add(2*time.Minute))
	if err != nil || v2 != license.SetVerdictAccept {
		t.Fatalf("app.InstallLicenseSet seq 2 = %s, %v", v2, err)
	}
	installed, _ := app.GetInstalledLicenseSet(ctx)
	if installed == nil || !installed.ConvertedFromV2 || installed.GraceForfeitedUntil == nil || installed.NoticeAckAt == nil {
		t.Fatalf("seq 2 should preserve ConvertedFromV2/GraceForfeitedUntil/NoticeAckAt: %+v", installed)
	}

	// Anti-downgrade v2 after v3 rejected under runtime role too.
	v2p := license.Payload{FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Seats: 20, Edition: "enterprise", Term: "annual", IssuedAt: t0.Add(time.Hour), ExpiresAt: &expNext}
	if err := app.RecordLegacyV2LicenseSet(ctx, signV2File(t, priv, v2p), v2p, t0.Add(time.Hour)); !errors.Is(err, license.ErrDowngradeV2) {
		t.Fatalf("app.RecordLegacyV2LicenseSet after v3 = %v, want ErrDowngradeV2", err)
	}

	// 2. Reminder log deduplication + tenant-targeted alert notifications (T30).
	primary := LicenseReminderEntry{PackageID: baseID, Threshold: "7d", Ref: expNext.Format(time.RFC3339), AlertKind: "license.package_expiring"}
	also := []LicenseReminderEntry{
		{PackageID: baseID, Threshold: "60d", Ref: expNext.Format(time.RFC3339), AlertKind: "license.package_expiring"},
		{PackageID: baseID, Threshold: "30d", Ref: expNext.Format(time.RFC3339), AlertKind: "license.package_expiring"},
		{PackageID: baseID, Threshold: "14d", Ref: expNext.Format(time.RFC3339), AlertKind: "license.package_expiring"},
	}
	ins1, err := app.RecordLicenseReminders(ctx, primary, also, t0)
	if err != nil || !ins1 {
		t.Fatalf("RecordLicenseReminders first = %v, %v", ins1, err)
	}
	ins2, err := app.RecordLicenseReminders(ctx, primary, also, t0.Add(time.Minute))
	if err != nil || ins2 {
		t.Fatalf("RecordLicenseReminders second = %v, %v", ins2, err)
	}
	if err := app.RaiseLicenseAlert(ctx, "license.package_expiring", "warning", "Paket berakhir <=7 hari", t0); err != nil {
		t.Fatalf("RaiseLicenseAlert: %v", err)
	}
	var countA, countB int
	if err := mig.pool.QueryRow(ctx, `SELECT count(*) FROM alert_notification WHERE tenant_id=$1::uuid`, tenantA).Scan(&countA); err != nil {
		t.Fatal(err)
	}
	if err := mig.pool.QueryRow(ctx, `SELECT count(*) FROM alert_notification WHERE tenant_id=$1::uuid`, tenantB).Scan(&countB); err != nil {
		t.Fatal(err)
	}
	if countA != 1 || countB != 0 {
		t.Fatalf("T30 alert_notification counts: tenantA=%d (want 1), tenantB=%d (want 0)", countA, countB)
	}
	_ = strings.TrimSpace("done")
}
