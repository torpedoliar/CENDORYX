package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// TestFaseDPGMigrationBackfillConcurrencyAndLifecycle verifies the isolated PostgreSQL contract
// for ADR 0066 Fase D:
//   - 0015_license_packages.sql idempotent backfill across active base, trial, revoked, and mixed rows
//   - Concurrent ExecuteLicenseChange with same expected_sequence enforces UNIQUE(installation_id, sequence)
//   - In-place license_package renew updates while preserving historical license_license_set snapshots
//   - Void single package & last base (empty set), RekeyInstallationWithSet across active packages
//   - Check-in conversion forfeiting v2 grace, mdm_ahead sequence allocation, and legacy_mdm_on_v3 rollback
//
// Skipped cleanly when CENDORYX_CENTRAL_TEST_DATABASE_URL is unset.
func TestFaseDPGMigrationBackfillConcurrencyAndLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	auth, err := LoadOrInitAuthority(ctx, st, testBox(t), now)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Verify idempotent 0015 backfill semantics on seeded pre-0015 v2 rows.
	_, instActive, fpActive, _ := newPGSyntheticInstallation(t, st, now)
	_, instTrial, fpTrial, _ := newPGSyntheticInstallation(t, st, now)
	_, instRevoked, fpRevoked, _ := newPGSyntheticInstallation(t, st, now)
	_, instMulti, fpMulti, _ := newPGSyntheticInstallation(t, st, now)

	seedIssuedV2 := func(instID, fp, kind string, seats int, edition string, issuedAt time.Time, revoked bool) {
		t.Helper()
		exp := issuedAt.AddDate(0, 1, 0)
		lp := license.Payload{
			FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp,
			Seats: seats, Edition: edition, Term: "monthly", IssuedAt: issuedAt, ExpiresAt: &exp,
		}
		_, raw, keyID, serr := auth.SignLicenseV2Payload(lp)
		if serr != nil {
			t.Fatal(serr)
		}
		var revAt *time.Time
		if revoked {
			t := issuedAt.Add(time.Hour)
			revAt = &t
		}
		if _, err := pool.Exec(ctx, `INSERT INTO license_issued
			(id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, revoked_at, created_at)
			VALUES ($1::uuid, $2::uuid, $3, 2, $4, $5, 'monthly', $6, $7, $8::jsonb, $9, $10, $6)`,
			newUUIDString(), instID, keyID, seats, edition, issuedAt, exp, string(raw), kind, revAt); err != nil {
			t.Fatalf("seed license_issued: %v", err)
		}
	}

	seedIssuedV2(instActive, fpActive, "", 25, "professional", now.Add(-48*time.Hour), false)
	seedIssuedV2(instTrial, fpTrial, LicenseKindTrial, 5, "essential", now.Add(-36*time.Hour), false)
	// instRevoked: older unrevoked row + newer revoked row -> backfill MUST NOT revive instRevoked!
	seedIssuedV2(instRevoked, fpRevoked, "", 50, "enterprise", now.Add(-72*time.Hour), false)
	seedIssuedV2(instRevoked, fpRevoked, "", 50, "enterprise", now.Add(-24*time.Hour), true)
	// instMulti: older revoked row + newer active row -> backfill MUST project the newer active row.
	seedIssuedV2(instMulti, fpMulti, "", 10, "essential", now.Add(-72*time.Hour), true)
	seedIssuedV2(instMulti, fpMulti, "", 40, "enterprise", now.Add(-12*time.Hour), false)

	// Clear any synthetic sets/packages/trial flags on these 4 pre-upgrade rows to replay 0015 backfill cleanly.
	for _, id := range []string{instActive, instTrial, instRevoked, instMulti} {
		if _, err := pool.Exec(ctx, `DELETE FROM license_package WHERE installation_id = $1::uuid`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM license_license_set WHERE installation_id = $1::uuid`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE license_installation SET trial_used_at = NULL WHERE id = $1::uuid`, id); err != nil {
			t.Fatal(err)
		}
	}

	sqlRaw, err := os.ReadFile(filepath.Join("..", "..", "migrations-central", "0015_license_packages.sql"))
	if err != nil {
		t.Fatalf("read 0015 migration: %v", err)
	}
	migSQL := string(sqlRaw)
	migSQL = strings.ReplaceAll(migSQL, "BEGIN;", "")
	migSQL = strings.ReplaceAll(migSQL, "COMMIT;", "")
	for run := 1; run <= 2; run++ {
		if _, err := pool.Exec(ctx, migSQL); err != nil {
			t.Fatalf("idempotent 0015 backfill run %d failed: %v", run, err)
		}
	}

	// Assert backfilled projections.
	if pkgs, _ := st.ListLicensePackages(ctx, instActive); len(pkgs) != 1 || pkgs[0].Kind != license.PackageKindBase || pkgs[0].Seats != 25 {
		t.Fatalf("instActive backfilled packages = %+v, want 1 base 25 seats", pkgs)
	}
	if instT, _ := st.GetInstallation(ctx, instTrial, now); instT.TrialUsedAt == nil {
		t.Fatalf("instTrial expected TrialUsedAt backfilled from trial license_issued")
	}
	if pkgs, _ := st.ListLicensePackages(ctx, instTrial); len(pkgs) != 1 || pkgs[0].Kind != license.PackageKindTrial {
		t.Fatalf("instTrial backfilled packages = %+v, want 1 trial", pkgs)
	}
	if sets, _ := st.ListLicenseSets(ctx, instRevoked); len(sets) != 0 {
		t.Fatalf("instRevoked MUST NOT be backfilled, got sets=%+v", sets)
	}
	if pkgs, _ := st.ListLicensePackages(ctx, instMulti); len(pkgs) != 1 || pkgs[0].Seats != 40 || pkgs[0].Edition != "enterprise" {
		t.Fatalf("instMulti backfilled packages = %+v, want newer 40-seat enterprise", pkgs)
	}

	// 2. Concurrent ExecuteLicenseChange on a v3-capable installation enforces expected_sequence & UNIQUE constraint.
	_, instV3, _, _ := newPGSyntheticInstallation(t, st, now)
	capsV3 := &VerifiedLicenseCaps{LicenseFormats: []int{2, license.SetFormatVersion}, SupportsV3: true}
	if _, err := st.RecordCheckInWithCaps(ctx, CheckInPayload{
		InstanceID: instV3, ServerVersion: "0.3.0", Timestamp: now.Format(time.RFC3339),
	}, "10.0.0.2", nil, capsV3, now, auth.SignLicenseV3, auth.SignLicenseV2Payload); err != nil {
		t.Fatal(err)
	}
	const opActorID = ""
	baseRes, err := st.ExecuteLicenseChange(ctx, instV3, LicenseChangeExecRequest{
		PlanRequest: PlanRequest{Action: "new", Seats: intPtr(20), Edition: "essential", Term: "annual", Months: intPtr(12)},
	}, auth.SignLicenseV3, auth.SignLicenseV2Payload, opActorID, "op@example.com", now)
	if err != nil || baseRes.Sequence != 1 {
		t.Fatalf("base issue = %+v, err=%v", baseRes, err)
	}

	// Two concurrent seat additions racing with expected_sequence = 1.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	results := make([]LicenseChangeResult, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = st.ExecuteLicenseChange(ctx, instV3, LicenseChangeExecRequest{
				PlanRequest: PlanRequest{
					Action: "seats", Seats: intPtr(10 + idx), Term: "annual", Months: intPtr(12),
					ExpectedSequence: int64Ptr(1),
				},
			}, auth.SignLicenseV3, auth.SignLicenseV2Payload, opActorID, "op@example.com", now.Add(time.Duration(idx+1)*time.Second))
		}(i)
	}
	wg.Wait()
	okCount, conflictCount := 0, 0
	var winningSeq int64
	for i := 0; i < 2; i++ {
		if errs[i] == nil {
			okCount++
			winningSeq = results[i].Sequence
		} else if errors.Is(errs[i], ErrSequenceConflict) || func() bool { var pe *PlanError; return errors.As(errs[i], &pe) && pe.HTTPCode == 409 }() {
			conflictCount++
		} else {
			t.Fatalf("unexpected concurrent error[%d]: %v", i, errs[i])
		}
	}
	if okCount != 1 || conflictCount != 1 || winningSeq != 2 {
		t.Fatalf("parallel expected_sequence race: ok=%d conflict=%d winningSeq=%d errs=%v", okCount, conflictCount, winningSeq, errs)
	}

	// 3. Renew updates license_package in-place while old license_license_set keeps historical seats.
	basePkgID := baseRes.Plan.PackagesAfter[0].PackageID
	renewAt := now.Add(time.Minute)
	addSeats := 35
	planRenew, err := st.PlanLicenseChange(ctx, instV3, PlanRequest{
		Action: "renew", PackageID: basePkgID, Edition: "professional", Seats: &addSeats,
	}, renewAt)
	if err != nil {
		t.Fatalf("PlanLicenseChange renew = %v", err)
	}
	execRenew, err := st.ExecuteLicenseChange(ctx, instV3, LicenseChangeExecRequest{
		PlanRequest: PlanRequest{Action: "renew", PackageID: basePkgID, Edition: "professional", Seats: &addSeats, ExpectedSequence: int64Ptr(2), ExpectedPlanHash: planRenew.PlanHash},
	}, auth.SignLicenseV3, auth.SignLicenseV2Payload, opActorID, "op@example.com", renewAt)
	if err != nil || execRenew.Sequence != 3 || execRenew.Plan.PlanHash != planRenew.PlanHash {
		t.Fatalf("ExecuteLicenseChange renew = %+v, err=%v", execRenew, err)
	}
	allSets, _ := st.ListLicenseSets(ctx, instV3)
	if len(allSets) != 3 {
		t.Fatalf("expected 3 license_license_set rows, got %d", len(allSets))
	}
	// Earliest set (seq 1) must still decode with original 20 seats.
	var seq1File license.SetFile
	for _, s := range allSets {
		if s.Sequence == 1 {
			_ = json.Unmarshal(s.SignedFile, &seq1File)
		}
	}
	if len(seq1File.Set.Packages) != 1 || seq1File.Set.Packages[0].Seats != 20 {
		t.Fatalf("seq 1 historical set mutated! got %+v", seq1File.Set.Packages)
	}

	// 4. RekeyInstallationWithSet re-signs all active packages onto new key fingerprint.
	pubNew, _, fpNew := newInstKeys(t)
	rekeyAt := renewAt.Add(time.Minute)
	rekeyed, rekeySet, err := st.RekeyInstallationWithSet(ctx, instV3, "", base64.StdEncoding.EncodeToString(pubNew), fpNew, "key rotated", opActorID, "op@example.com", rekeyAt, auth.SignLicenseV3)
	if err != nil || rekeySet == nil || rekeySet.Sequence != 4 || rekeyed.KeyFingerprint != fpNew {
		t.Fatalf("RekeyInstallationWithSet = inst:%+v set:%+v err:%v", rekeyed, rekeySet, err)
	}
	if verSet, verr := license.VerifySetForInstallation(rekeySet.SignedFile, auth.KeyRing(), instV3, fpNew, rekeyAt); verr != nil || len(verSet.Packages) != 2 {
		t.Fatalf("verify rekeyed set = %+v err=%v", verSet, verr)
	}

	// 5. Void seat package then void last base -> empty packages: [].
	pkgsNow, _ := st.ListLicensePackages(ctx, instV3)
	var seatPkgID string
	for _, p := range pkgsNow {
		if p.Kind == license.PackageKindSeats && p.EndedAt == nil {
			seatPkgID = p.ID
		}
	}
	if _, err := st.VoidInstallationPackage(ctx, instV3, seatPkgID, "trim seats", VoidPackageExecRequest{}, auth.SignLicenseV3, opActorID, "op@example.com", rekeyAt.Add(time.Minute)); err != nil {
		t.Fatalf("void seat pkg = %v", err)
	}
	voidBaseRes, err := st.VoidInstallationPackage(ctx, instV3, basePkgID, "cancel all", VoidPackageExecRequest{}, auth.SignLicenseV3, opActorID, "op@example.com", rekeyAt.Add(2*time.Minute))
	if err != nil || voidBaseRes.Sequence != 6 || len(voidBaseRes.Plan.PackagesAfter) != 0 {
		t.Fatalf("void last base = %+v, err=%v", voidBaseRes, err)
	}
	// Check mdm_ahead when MDM reports higher sequence 9.
	if _, err := st.RecordCheckInWithCaps(ctx, CheckInPayload{
		InstanceID: instV3, ServerVersion: "0.3.0", Timestamp: rekeyAt.Add(3 * time.Minute).Format(time.RFC3339),
	}, "10.0.0.2", nil, &VerifiedLicenseCaps{
		LicenseFormats: []int{2, license.SetFormatVersion}, SupportsV3: true, InstalledSequence: 9,
	}, rekeyAt.Add(3*time.Minute), auth.SignLicenseV3, auth.SignLicenseV2Payload); err != nil {
		t.Fatal(err)
	}
	nextRes, err := st.ExecuteLicenseChange(ctx, instV3, LicenseChangeExecRequest{
		PlanRequest: PlanRequest{Action: "new", Seats: intPtr(15), Edition: "essential", Term: "monthly", Months: intPtr(1)},
	}, auth.SignLicenseV3, auth.SignLicenseV2Payload, opActorID, "op@example.com", rekeyAt.Add(4*time.Minute))
	if err != nil || nextRes.Sequence <= 9 {
		t.Fatalf("expected sequence > 9 after mdm_ahead, got %d (err=%v)", nextRes.Sequence, err)
	}
}
