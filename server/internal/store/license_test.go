package store

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

// Seat enforcement (ADR 0008): a tenant with an activated license fills its seats and then
// refuses enrollment; without a license nothing is refused. Activation runs as the
// privileged role (the CLI's path); the runtime role cannot write entitlement at all.
func TestLicenseSeatLimit(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	const group = "00000000-0000-0000-0000-000000000031"
	now := time.Now().UTC()
	suffix := now.UnixNano()
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, `DELETE FROM instance_license`)
		_, _ = pMig.pool.Exec(bg, `DELETE FROM license WHERE tenant_id = $1::uuid`, tenant)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE serial_number LIKE $1", "LIC-%")
		_, _ = pMig.pool.Exec(bg, `DELETE FROM enrollment_token WHERE tenant_id = $1::uuid AND created_at > now() - interval '1 hour'`, tenant)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE action = 'license.test'")
	}
	cleanup()
	defer cleanup()

	issue := func(n int) (raw string, id string) {
		raw = fmt.Sprintf("lic-%d-%d", suffix, n)
		hash := HashEnrollmentToken(raw)
		if err := pMig.pool.QueryRow(ctx, `INSERT INTO enrollment_token (id, tenant_id, group_id, token_hash, created_at, expires_at, max_uses, uses_count, server_address)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, 1, 0, 'https://mdm.example') RETURNING id::text`,
			tenant, group, hash, now, now.Add(time.Hour)).Scan(&id); err != nil {
			t.Fatalf("issue token: %v", err)
		}
		return raw, id
	}
	tokens := map[int]string{}
	enrollWith := func(raw string, n int) error {
		_, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{
			DeviceKey:    fmt.Sprintf("lic:%d:%d", suffix, n),
			Platform:     "android",
			SerialNumber: fmt.Sprintf("LIC-%d-%d", suffix, n),
		}, now)
		return err
	}
	enroll := func(n int) error {
		raw, _ := issue(n)
		tokens[n] = raw
		return enrollWith(raw, n)
	}

	// Unlicensed: enrollment is not refused (dev / awaiting activation).
	if err := enroll(1); err != nil {
		t.Fatalf("unlicensed enroll refused: %v", err)
	}

	// Activate a 1-seat license as the privileged role.
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	lp := license.Payload{
		InstanceID: fmt.Sprintf("11111111-2222-4333-8444-55555555%04x", suffix%0xffff),
		Seats:      1, Edition: "professional", Term: "annual", IssuedAt: now,
		ExpiresAt: func() *time.Time { e := now.AddDate(1, 0, 0); return &e }(),
	}
	canonical, _ := json.Marshal(lp)
	sig := ed25519.Sign(priv, canonical)
	if _, err := pMig.ActivateLicense(ctx, tenant, lp, canonical, base64.StdEncoding.EncodeToString(sig), now); err != nil {
		t.Fatalf("activate: %v", err)
	}

	// The seat is taken by the device from step 1: the next enrollment is refused.
	if err := enroll(2); !errors.Is(err, ErrSeatLimitReached) {
		t.Fatalf("enroll over seat limit = %v, want ErrSeatLimitReached", err)
	}
	// The device that already holds the only seat may still retry/rotate its own
	// enrollment: re-enrolling takes no new seat, so a full tenant cannot strand it.
	if err := enrollWith(tokens[1], 1); err != nil {
		t.Fatalf("re-enroll of a seated device at full seats = %v, want success", err)
	}

	// The runtime role can read the license but can never write it.
	if rec, err := pApp.GetLicense(ctx, tenant); err != nil || rec == nil || rec.Seats != 1 {
		t.Fatalf("app role cannot read the license: %v %+v", err, rec)
	}
	if _, err := pApp.ActivateLicense(ctx, tenant, lp, canonical, base64.StdEncoding.EncodeToString(sig), now); err == nil {
		t.Fatal("the runtime role activated a license — it must not be able to")
	}
}

func TestInstallationLicenseSeatLimitAcrossTenants(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const groupA = "00000000-0000-0000-0000-000000000031"
	const tenantB = "00000000-0000-0000-0000-000000000012"
	siteB := fmt.Sprintf("22222222-3333-4444-8555-%012x", time.Now().UnixNano()%0xffffffffffff)
	groupB := fmt.Sprintf("33333333-4444-4555-8666-%012x", time.Now().UnixNano()%0xffffffffffff)
	now := time.Now().UTC()
	tag := fmt.Sprintf("INSTLIC-%d", now.UnixNano())

	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, `DELETE FROM instance_license`)
		_, _ = pMig.pool.Exec(bg, `DELETE FROM device WHERE serial_number LIKE $1`, tag+"%")
		_, _ = pMig.pool.Exec(bg, `DELETE FROM enrollment_token WHERE tenant_id IN ($1::uuid, $2::uuid) AND created_at > now() - interval '1 hour'`, tenantA, tenantB)
		_, _ = pMig.pool.Exec(bg, `DELETE FROM device_group WHERE id = $1::uuid`, groupB)
		_, _ = pMig.pool.Exec(bg, `DELETE FROM site WHERE id = $1::uuid`, siteB)
	}
	cleanup()
	defer cleanup()

	if _, err := pMig.pool.Exec(ctx, `INSERT INTO site (id, tenant_id, name, time_zone) VALUES ($1::uuid, $2::uuid, 'Inst Lic Site B', 'Asia/Jakarta')`, siteB, tenantB); err != nil {
		t.Fatalf("insert siteB: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES ($1::uuid, $2::uuid, $3::uuid, 'Inst Lic Group B', 'dedicated')`, groupB, tenantB, siteB); err != nil {
		t.Fatalf("insert groupB: %v", err)
	}

	baseCount, err := pApp.CountInstallationDevices(ctx)
	if err != nil {
		t.Fatalf("CountInstallationDevices: %v", err)
	}

	// Activate v2 installation license allowing exactly 1 more device installation-wide.
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	lp := license.Payload{
		FormatVersion:          2,
		InstanceID:             "44444444-5555-4666-8777-888888888888",
		InstanceKeyFingerprint: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		KeyID:                  "k1",
		Seats:                  baseCount + 1,
		Edition:                "enterprise",
		Term:                   "annual",
		IssuedAt:               now,
		ExpiresAt:              func() *time.Time { e := now.AddDate(1, 0, 0); return &e }(),
	}
	canonical, _ := json.Marshal(lp)
	sig := ed25519.Sign(priv, canonical)
	rec, err := pMig.ActivateInstanceLicense(ctx, lp, canonical, base64.StdEncoding.EncodeToString(sig), now)
	if err != nil {
		t.Fatalf("ActivateInstanceLicense: %v", err)
	}
	if rec.FormatVersion != 2 || rec.KeyID != "k1" || rec.InstanceKeyFingerprint != lp.InstanceKeyFingerprint {
		t.Fatalf("unexpected v2 record: %+v", rec)
	}

	// Runtime role can read LicenseState (showing installation-wide used) but cannot activate.
	if _, err := pApp.ActivateInstanceLicense(ctx, lp, canonical, base64.StdEncoding.EncodeToString(sig), now); err == nil {
		t.Fatal("runtime role modified instance_license")
	}

	enrollFor := func(tenantID, groupID, idx string) error {
		raw := fmt.Sprintf("insttok-%s-%s", tag, idx)
		hash := HashEnrollmentToken(raw)
		if _, err := pMig.pool.Exec(ctx, `INSERT INTO enrollment_token (id, tenant_id, group_id, token_hash, created_at, expires_at, max_uses, uses_count, server_address)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, 1, 0, 'https://mdm.example')`,
			tenantID, groupID, hash, now, now.Add(time.Hour)); err != nil {
			t.Fatalf("insert token %s: %v", idx, err)
		}
		_, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{
			DeviceKey:    fmt.Sprintf("instkey:%s:%s", tag, idx),
			Platform:     "android",
			SerialNumber: fmt.Sprintf("%s-%s", tag, idx),
		}, now)
		return err
	}

	// First new device in Tenant A takes the last available seat.
	if err := enrollFor(tenantA, groupA, "a1"); err != nil {
		t.Fatalf("first enroll in tenant A failed: %v", err)
	}
	// Second new device in Tenant B must see installation-wide seat count and fail!
	if err := enrollFor(tenantB, groupB, "b1"); !errors.Is(err, ErrSeatLimitReached) {
		t.Fatalf("tenant B enroll err = %v, want ErrSeatLimitReached", err)
	}

	st, err := pApp.LicenseState(ctx, tenantB)
	if err != nil || st.Record == nil || st.DevicesUsed != baseCount+1 {
		t.Fatalf("LicenseState mismatch: st=%+v err=%v", st, err)
	}
}

func TestManagedLicenseInvalidErrorMatching(t *testing.T) {
	sentinels := []error{
		license.ErrUnknownKeyID,
		license.ErrBadSignature,
		license.ErrInstanceMismatch,
		license.ErrFingerprintMismatch,
		license.ErrMalformed,
	}
	for _, s := range sentinels {
		wrapped := &ManagedLicenseInvalidError{Err: fmt.Errorf("detail: %w", s)}
		if !errors.Is(wrapped, ErrManagedLicenseInvalid) {
			t.Fatalf("errors.Is(%v, ErrManagedLicenseInvalid) = false", wrapped)
		}
		if !errors.Is(wrapped, s) {
			t.Fatalf("errors.Is(%v, %v) = false", wrapped, s)
		}
	}
	nilInner := &ManagedLicenseInvalidError{}
	if !errors.Is(nilInner, ErrManagedLicenseInvalid) || nilInner.Error() == "" {
		t.Fatalf("unexpected nil-inner ManagedLicenseInvalidError behavior: %q", nilInner.Error())
	}
}

func TestManagedLicenseFailClosedAndReplacementFloor(t *testing.T) {
	dbURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if dbURL == "" || migURL == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pApp, err := Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migURL)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, `DELETE FROM instance_settings WHERE key IN ('license.signed_file', 'license.connection')`)
		_, _ = pMig.pool.Exec(bg, `DELETE FROM instance_license`)
		_, _ = pMig.pool.Exec(bg, `DELETE FROM license WHERE tenant_id = $1::uuid`, tenant)
	}
	cleanup()
	defer cleanup()

	// Empty store -> replacement floor is nil.
	floor, err := pApp.GetLicenseReplacementFloor(ctx)
	if err != nil || floor != nil {
		t.Fatalf("empty GetLicenseReplacementFloor = (%+v, %v), want (nil, nil)", floor, err)
	}

	// Put a valid instance_license fallback row (so we prove invalid managed license never falls through to it).
	now := time.Now().UTC().Truncate(time.Second)
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	v1LP := license.Payload{
		InstanceID: "11111111-2222-4333-8444-555555556666",
		Seats:      15, Edition: "professional", Term: "annual", IssuedAt: now.Add(-time.Hour),
		ExpiresAt: func() *time.Time { e := now.AddDate(1, 0, 0); return &e }(),
	}
	v1Canon, _ := json.Marshal(v1LP)
	v1Sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, v1Canon))
	if _, err := pMig.ActivateInstanceLicense(ctx, v1LP, v1Canon, v1Sig, now); err != nil {
		t.Fatalf("ActivateInstanceLicense: %v", err)
	}

	// Without license.signed_file, floor reads instance_license.
	floor, err = pApp.GetLicenseReplacementFloor(ctx)
	if err != nil || floor == nil || !floor.Parseable || floor.FormatVersion != 1 || !floor.IssuedAt.Equal(v1LP.IssuedAt) {
		t.Fatalf("instance_license floor = %+v, err=%v", floor, err)
	}

	// Store a v2 license.signed_file that fails verification against pApp's verifier.
	v2LP := license.Payload{
		FormatVersion:          2,
		InstanceID:             "11111111-2222-4333-8444-555555556666",
		InstanceKeyFingerprint: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		KeyID:                  "untrusted-k",
		Seats:                  99, Edition: "enterprise", Term: "annual", IssuedAt: now,
		ExpiresAt: func() *time.Time { e := now.AddDate(1, 0, 0); return &e }(),
	}
	v2Raw, _ := json.Marshal(license.File{License: v2LP, Signature: v1Sig})
	if _, err := pMig.PutInstanceSettings(ctx, map[string][]byte{"license.signed_file": v2Raw}, "test", SettingsAudit{}, false, now); err != nil {
		t.Fatalf("PutInstanceSettings: %v", err)
	}

	pApp.SetManagedLicenseVerifier(func([]byte) (license.File, error) {
		return license.File{}, fmt.Errorf("%w: untrusted-k", license.ErrUnknownKeyID)
	})

	if rec, err := pApp.GetInstanceLicense(ctx); rec != nil || !errors.Is(err, ErrManagedLicenseInvalid) || !errors.Is(err, license.ErrUnknownKeyID) {
		t.Fatalf("GetInstanceLicense = (%+v, %v), want nil + ErrManagedLicenseInvalid(ErrUnknownKeyID)", rec, err)
	}
	if rec, err := pApp.GetLicense(ctx, tenant); rec != nil || !errors.Is(err, ErrManagedLicenseInvalid) {
		t.Fatalf("GetLicense = (%+v, %v), want nil + ErrManagedLicenseInvalid", rec, err)
	}
	if st, err := pApp.LicenseState(ctx, tenant); st.Record != nil || !errors.Is(err, ErrManagedLicenseInvalid) {
		t.Fatalf("LicenseState = (%+v, %v), want empty + ErrManagedLicenseInvalid", st, err)
	}

	// Floor reads unverified license.signed_file directly (even when verifier rejects OR verifier is nil on pMig).
	for name, st := range map[string]*PG{"app-with-failing-verifier": pApp, "admin-no-verifier": pMig} {
		floor, err = st.GetLicenseReplacementFloor(ctx)
		if err != nil || floor == nil || !floor.Parseable || floor.FormatVersion != 2 || !floor.IssuedAt.Equal(v2LP.IssuedAt) {
			t.Fatalf("%s floor = %+v, err=%v", name, floor, err)
		}
	}

	// Corrupt JSON in license.signed_file falls back to instance_license if present...
	if _, err := pMig.PutInstanceSettings(ctx, map[string][]byte{"license.signed_file": []byte(`"not-a-license-object"`)}, "test", SettingsAudit{}, false, now); err != nil {
		t.Fatalf("PutInstanceSettings corrupt: %v", err)
	}
	floor, err = pApp.GetLicenseReplacementFloor(ctx)
	if err != nil || floor == nil || !floor.Parseable || floor.FormatVersion != 1 {
		t.Fatalf("corrupt signed_file with instance_license fallback floor = %+v, err=%v", floor, err)
	}

	// ...and returns Parseable=false when instance_license is also absent.
	if _, err := pMig.pool.Exec(ctx, `DELETE FROM instance_license`); err != nil {
		t.Fatal(err)
	}
	floor, err = pApp.GetLicenseReplacementFloor(ctx)
	if err != nil || floor == nil || floor.Parseable {
		t.Fatalf("corrupt signed_file without instance_license = %+v, err=%v (want Parseable=false)", floor, err)
	}
}
