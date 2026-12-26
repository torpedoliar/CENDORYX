package licenseserver

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func intPtr(v int) *int       { return &v }
func int64Ptr(v int64) *int64 { return &v }
func testTimePtr(t time.Time) *time.Time {
	u := t.UTC()
	return &u
}

func validHex64(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])
}

func mustPlanErrCode(t *testing.T, err error, wantHTTP int, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected PlanError (%d %s), got nil", wantHTTP, wantCode)
	}
	var pe *PlanError
	if !errors.As(err, &pe) {
		t.Fatalf("expected *PlanError, got %T: %v", err, err)
	}
	if pe.HTTPCode != wantHTTP || pe.Code != wantCode {
		t.Fatalf("got PlanError (%d %s: %s), want (%d %s)", pe.HTTPCode, pe.Code, pe.Message, wantHTTP, wantCode)
	}
}

func TestPlanChangeRules(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	instID := newUUIDString()

	t.Run("legacy_mdm_rejects_stacked_kinds", func(t *testing.T) {
		for _, action := range []string{"seats", "edition"} {
			_, err := PlanChange(PlanInput{
				Now:            now,
				InstallationID: instID,
				SupportsV3:     false,
				HasAnyHistory:  true,
				ActivePackages: []LicensePackageRecord{{
					ID: newUUIDString(), InstallationID: instID, Kind: license.PackageKindBase,
					Seats: 50, Edition: "essential", Term: "annual", IssuedAt: now.Add(-24 * time.Hour),
					ExpiresAt: testTimePtr(now.AddDate(0, 12, 0)),
				}},
			}, PlanRequest{Action: action, Seats: intPtr(25), Edition: "enterprise", Term: "annual", Months: intPtr(12)})
			mustPlanErrCode(t, err, http.StatusConflict, "legacy_mdm_single_package")
		}
	})

	t.Run("v2_grace_requires_confirm_conversion_and_records_forfeit", func(t *testing.T) {
		issued := now.AddDate(0, -12, 0)
		exp := now.Add(-2 * 24 * time.Hour) // within 14d legacy v2 grace
		baseID := license.LegacyPackageIDForV2(instID, issued)
		in := PlanInput{
			Now:            now,
			InstallationID: instID,
			SupportsV3:     true,
			LastSequence:   1,
			HasAnyHistory:  true,
			LegacyV2: &IssuedLicense{
				ID: newUUIDString(), InstallationID: instID, FormatVersion: 2,
				Seats: 50, Edition: "essential", Term: "annual", IssuedAt: issued,
				ExpiresAt: &exp, Kind: "paid",
			},
			ActivePackages: []LicensePackageRecord{{
				ID: baseID, InstallationID: instID, Kind: license.PackageKindBase,
				Seats: 50, Edition: "essential", Term: "annual", IssuedAt: issued,
				ExpiresAt: &exp,
			}},
		}
		plan, err := PlanChange(in, PlanRequest{Action: "renew", PackageID: baseID, Seats: intPtr(60)})
		if err != nil {
			t.Fatalf("PlanChange: %v", err)
		}
		if !plan.GraceForfeited.Applies || plan.GraceForfeited.Until == nil {
			t.Fatalf("expected grace forfeiture, got %+v", plan.GraceForfeited)
		}
		if !slices.Contains(plan.Requires, "confirm_conversion") {
			t.Fatalf("expected confirm_conversion in requires, got %+v", plan.Requires)
		}
		if plan.Before.Grace != true || plan.After.Grace != false || plan.After.State != "expired" {
			t.Fatalf("expected grace->expired transition, got before=%+v after=%+v", plan.Before, plan.After)
		}
		mustPlanErrCode(t, checkPlanPreconditions(plan, "", false, false), http.StatusConflict, "confirm_conversion_required")
		if err := checkPlanPreconditions(plan, "", false, true); err != nil {
			t.Fatalf("expected precondition pass with confirm_conversion=true, got %v", err)
		}
	})

	t.Run("void_lists_what_gets_locked", func(t *testing.T) {
		baseID, seatsID := newUUIDString(), newUUIDString()
		pkg := func(id, kind string, seats int) LicensePackageRecord {
			return LicensePackageRecord{
				ID: id, InstallationID: instID, Kind: kind, Seats: seats, Edition: "professional", Term: "annual",
				IssuedAt: now.Add(-24 * time.Hour), ExpiresAt: testTimePtr(now.AddDate(0, 12, 0)),
			}
		}
		records := []LicensePackageRecord{pkg(baseID, license.PackageKindBase, 5), pkg(seatsID, license.PackageKindSeats, 9)}
		set := license.Set{FormatVersion: license.SetFormatVersion, Sequence: 2}
		for _, r := range records {
			set.Packages = append(set.Packages, license.Package{
				PackageID: r.ID, Kind: r.Kind, Seats: r.Seats, Edition: r.Edition, Term: r.Term,
				IssuedAt: r.IssuedAt, ExpiresAt: r.ExpiresAt,
			})
		}
		raw, err := json.Marshal(license.SetFile{Set: set})
		if err != nil {
			t.Fatal(err)
		}
		plan, err := PlanChange(PlanInput{
			Now: now, InstallationID: instID, SupportsV3: true, LastSequence: 2, HasAnyHistory: true,
			CurrentSet: &LicenseSetRecord{FormatVersion: 3, Sequence: 2, SignedFile: raw}, ActivePackages: records,
		}, PlanRequest{Action: "void", PackageID: baseID})
		if err != nil {
			t.Fatalf("void plan: %v", err)
		}
		if plan.After.Edition != "essential" || plan.After.SeatsTotal != 9 {
			t.Fatalf("after = %+v", plan.After)
		}
		want := []string{"kiosk_multi", "app_catalog", "web_filter", "shift_mode", "oem_config", "location", "file_push", "export", "windows_agent"}
		if !slices.Equal(plan.Downgrade.RemovedFeatures, want) {
			t.Fatalf("removed features = %v, want %v", plan.Downgrade.RemovedFeatures, want)
		}
		if len(plan.Requires) != 0 {
			t.Fatalf("a cancel needs no extra acknowledgement, got %v", plan.Requires)
		}
	})

	t.Run("stacked_validation_and_trial_guards", func(t *testing.T) {
		_, err := PlanChange(PlanInput{Now: now, InstallationID: instID, SupportsV3: true}, PlanRequest{
			Action: "seats", Seats: intPtr(10), Term: "annual", Months: intPtr(12),
		})
		mustPlanErrCode(t, err, http.StatusConflict, "base_required")

		baseID := newUUIDString()
		baseIn := PlanInput{
			Now:            now,
			InstallationID: instID,
			SupportsV3:     true,
			LastSequence:   1,
			HasAnyHistory:  true,
			ActivePackages: []LicensePackageRecord{{
				ID: baseID, InstallationID: instID, Kind: license.PackageKindBase,
				Seats: 50, Edition: "professional", Term: "annual", IssuedAt: now.Add(-time.Hour),
				ExpiresAt: testTimePtr(now.AddDate(0, 12, 0)),
			}},
		}
		_, err = PlanChange(baseIn, PlanRequest{Action: "edition", Edition: "professional", Term: "annual", Months: intPtr(12)})
		mustPlanErrCode(t, err, http.StatusBadRequest, "edition_not_above_base")

		withEd := baseIn
		edID := newUUIDString()
		withEd.ActivePackages = append(append([]LicensePackageRecord(nil), baseIn.ActivePackages...), LicensePackageRecord{
			ID: edID, InstallationID: instID, Kind: license.PackageKindEdition,
			Seats: 1, Edition: "enterprise", Term: "annual", IssuedAt: now.Add(-time.Minute),
			ExpiresAt: testTimePtr(now.AddDate(0, 12, 0)),
		})
		_, err = PlanChange(withEd, PlanRequest{Action: "edition", Edition: "enterprise", Term: "annual", Months: intPtr(12)})
		mustPlanErrCode(t, err, http.StatusConflict, "edition_package_exists")

		trialUsedAt := now.Add(-10 * 24 * time.Hour)
		_, err = PlanChange(PlanInput{Now: now, InstallationID: instID, SupportsV3: true, TrialUsedAt: &trialUsedAt}, PlanRequest{Action: "trial"})
		mustPlanErrCode(t, err, http.StatusConflict, "trial_not_allowed")

		_, err = PlanChange(PlanInput{Now: now, InstallationID: instID, SupportsV3: true, HasAnyHistory: true}, PlanRequest{Action: "trial"})
		mustPlanErrCode(t, err, http.StatusConflict, "trial_not_allowed")
	})

	t.Run("renew_5_1_rules_and_downgrade", func(t *testing.T) {
		baseID := newUUIDString()
		seatsID := newUUIDString()
		edID := newUUIDString()
		perpMaint := now.AddDate(0, 12, 0)
		activeSet := license.Set{
			FormatVersion:          license.SetFormatVersion,
			SetID:                  instID,
			InstanceKeyFingerprint: validHex64("fp"),
			KeyID:                  "k1",
			Sequence:               3,
			IssuedAt:               now.Add(-12 * time.Hour),
			Packages: []license.Package{
				{
					PackageID: baseID, Kind: license.PackageKindBase,
					Seats: 50, Edition: "essential", Term: "perpetual", IssuedAt: now.Add(-48 * time.Hour),
					MaintenanceUntil: &perpMaint,
				},
				{
					PackageID: seatsID, Kind: license.PackageKindSeats,
					Seats: 40, Edition: "essential", Term: "annual", IssuedAt: now.Add(-24 * time.Hour),
					ExpiresAt: testTimePtr(now.AddDate(0, 6, 0)),
				},
				{
					PackageID: edID, Kind: license.PackageKindEdition,
					Seats: 1, Edition: "professional", Term: "annual", IssuedAt: now.Add(-12 * time.Hour),
					ExpiresAt: testTimePtr(now.AddDate(0, 6, 0)),
				},
			},
		}
		rawSet, _ := json.Marshal(license.SetFile{Set: activeSet, Signature: "dummy"})
		in := PlanInput{
			Now:            now,
			InstallationID: instID,
			SupportsV3:     true,
			LastSequence:   3,
			HasAnyHistory:  true,
			DevicesUsed:    70,
			CurrentSet: &LicenseSetRecord{
				ID: newUUIDString(), InstallationID: instID, Sequence: 3, KeyID: "k1",
				FormatVersion: license.SetFormatVersion, IssuedAt: activeSet.IssuedAt, SignedFile: rawSet,
				SHA256: license.SetHash(activeSet), Reason: "upgrade", CreatedAt: activeSet.IssuedAt,
			},
			ActivePackages: []LicensePackageRecord{
				{
					ID: baseID, InstallationID: instID, Kind: license.PackageKindBase,
					Seats: 50, Edition: "essential", Term: "perpetual", IssuedAt: now.Add(-48 * time.Hour),
					MaintenanceUntil: &perpMaint,
				},
				{
					ID: seatsID, InstallationID: instID, Kind: license.PackageKindSeats,
					Seats: 40, Edition: "essential", Term: "annual", IssuedAt: now.Add(-24 * time.Hour),
					ExpiresAt: testTimePtr(now.AddDate(0, 6, 0)),
				},
				{
					ID: edID, InstallationID: instID, Kind: license.PackageKindEdition,
					Seats: 1, Edition: "professional", Term: "annual", IssuedAt: now.Add(-12 * time.Hour),
					ExpiresAt: testTimePtr(now.AddDate(0, 6, 0)),
				},
			},
		}

		_, err := PlanChange(in, PlanRequest{Action: "renew", PackageID: baseID, Seats: intPtr(60), ExpectedSequence: int64Ptr(2)})
		mustPlanErrCode(t, err, http.StatusConflict, "sequence_conflict")

		_, err = PlanChange(in, PlanRequest{Action: "renew", PackageID: baseID, Edition: "professional"})
		mustPlanErrCode(t, err, http.StatusConflict, "edition_package_conflict")

		_, err = PlanChange(in, PlanRequest{Action: "renew", PackageID: edID, Edition: "essential"})
		mustPlanErrCode(t, err, http.StatusBadRequest, "edition_not_above_base")

		_, err = PlanChange(in, PlanRequest{Action: "renew", PackageID: edID, Seats: intPtr(5)})
		mustPlanErrCode(t, err, http.StatusBadRequest, "seats_not_editable")

		_, err = PlanChange(in, PlanRequest{Action: "renew", PackageID: seatsID, Edition: "enterprise"})
		mustPlanErrCode(t, err, http.StatusBadRequest, "edition_not_editable")

		_, err = PlanChange(in, PlanRequest{Action: "renew", PackageID: baseID, Term: "annual", AddMonths: intPtr(12)})
		mustPlanErrCode(t, err, http.StatusBadRequest, "term_change_not_allowed")

		_, err = PlanChange(in, PlanRequest{Action: "renew", PackageID: baseID, AddMonths: intPtr(6)})
		mustPlanErrCode(t, err, http.StatusBadRequest, "invalid_request")

		plan, err := PlanChange(in, PlanRequest{Action: "renew", PackageID: seatsID, Seats: intPtr(10)})
		if err != nil {
			t.Fatalf("downgrade plan failed: %v", err)
		}
		if !plan.Downgrade.Seats || !plan.Downgrade.BecomesReadOnlyWithoutAction {
			t.Fatalf("expected seats downgrade & read-only flag, got %+v", plan.Downgrade)
		}
		if !slices.Contains(plan.Requires, "acknowledge_downgrade") {
			t.Fatalf("expected acknowledge_downgrade, got %+v", plan.Requires)
		}
		mustPlanErrCode(t, checkPlanPreconditions(plan, "", false, false), http.StatusConflict, "downgrade_requires_confirm")
	})

	t.Run("trial_renew_to_paid_and_void", func(t *testing.T) {
		trialID := newUUIDString()
		in := PlanInput{
			Now:            now,
			InstallationID: instID,
			SupportsV3:     true,
			LastSequence:   1,
			HasAnyHistory:  true,
			TrialUsedAt:    testTimePtr(now.Add(-24 * time.Hour)),
			ActivePackages: []LicensePackageRecord{{
				ID: trialID, InstallationID: instID, Kind: license.PackageKindTrial,
				Seats: 15, Edition: "enterprise", Term: "monthly", IssuedAt: now.Add(-24 * time.Hour),
				ExpiresAt: testTimePtr(now.Add(10 * 24 * time.Hour)),
			}},
		}
		_, err := PlanChange(in, PlanRequest{Action: "renew", PackageID: trialID, Edition: "professional", Term: "perpetual", AddMonths: intPtr(3), MaintenanceMonths: intPtr(12)})
		mustPlanErrCode(t, err, http.StatusBadRequest, "invalid_request")

		plan, err := PlanChange(in, PlanRequest{Action: "renew", PackageID: trialID, Seats: intPtr(100), Edition: "professional", Term: "perpetual", MaintenanceMonths: intPtr(12)})
		if err != nil {
			t.Fatalf("trial->perpetual plan: %v", err)
		}
		if plan.After.SeatsTotal != 100 || plan.After.Edition != "professional" {
			t.Fatalf("unexpected trial->perpetual after: %+v", plan.After)
		}
		if len(plan.PackagesAfter) != 1 || plan.PackagesAfter[0].Kind != license.PackageKindBase {
			t.Fatalf("expected base package after trial renew, got %+v", plan.PackagesAfter)
		}

		voidPlan, err := PlanChange(in, PlanRequest{Action: "void", PackageID: trialID})
		if err != nil {
			t.Fatalf("void plan: %v", err)
		}
		if voidPlan.After.State != "revoked" || len(voidPlan.PackagesAfter) != 0 {
			t.Fatalf("expected revoked state with 0 packages, got state=%s pkgs=%d", voidPlan.After.State, len(voidPlan.PackagesAfter))
		}
	})
}

func TestStorePlannerAndCheckInCapsParity(t *testing.T) {
	run := func(t *testing.T, st Store) {
		ctx := context.Background()
		now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
		auth, err := LoadOrInitAuthority(ctx, st, testBox(t), now)
		if err != nil {
			t.Fatal(err)
		}

		opActorID := ""
		cust, err := st.CreateCustomer(ctx, CustomerInput{Name: "Planner Parity Corp"}, opActorID, "op@example.com", now)
		if err != nil {
			t.Fatal(err)
		}

		pub1, priv1, fp1 := newInstKeys(t)
		pub1B64 := base64.StdEncoding.EncodeToString(pub1)
		instID := newUUIDString()
		regCode := "CDX-REG-PARITY-0001"
		if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{
			CustomerID: cust.ID, CodeHash: sha256HexString(regCode), ExpiresAt: now.Add(time.Hour),
		}, now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(regCode), RegistrationPayload{
			InstanceID: instID, PublicKey: pub1B64, KeyFingerprint: fp1, Name: "Parity MDM",
		}, "10.0.0.10", now); err != nil {
			t.Fatal(err)
		}

		// Issue initial v2 base license (via ExecuteLicenseChange while legacy).
		res1, err := st.ExecuteLicenseChange(ctx, instID, LicenseChangeExecRequest{
			PlanRequest: PlanRequest{Action: "new", Seats: intPtr(50), Edition: "essential", Term: "annual", Months: intPtr(12)},
		}, auth.SignLicenseV3, auth.SignLicenseV2Payload, opActorID, "op@example.com", now)
		if err != nil {
			t.Fatalf("issue legacy v2 base: %v", err)
		}
		if !res1.Legacy || res1.IssuedLicense == nil || res1.Sequence != 1 {
			t.Fatalf("expected legacy v2 seq 1, got legacy=%v seq=%d lic=%v", res1.Legacy, res1.Sequence, res1.IssuedLicense)
		}

		// Advance past expiration into v2 grace window (14d), then perform v3-capable check-in -> direct v2->v3 conversion + grace_forfeited_until preserved.
		checkInAt := now.AddDate(0, 12, 0).Add(2 * 24 * time.Hour)
		tsStr := checkInAt.UTC().Format(time.RFC3339)
		capsHeader, capsSig, err := SignLicenseCapsHeaders(LicenseCapsPayload{
			InstanceID:        instID,
			Nonce:             "nonce-conv-1",
			Timestamp:         tsStr,
			LicenseFormats:    []int{2, 3},
			InstalledSequence: 0,
		}, priv1)
		if err != nil {
			t.Fatal(err)
		}
		verifiedCaps, err := VerifyLicenseCapsHeaders(capsHeader, capsSig, pub1B64, instID, "nonce-conv-1", tsStr)
		if err != nil {
			t.Fatal(err)
		}
		ciRes, err := st.RecordCheckInWithCaps(ctx, CheckInPayload{
			InstanceID: instID, KeyFingerprint: fp1, Nonce: "nonce-conv-1", Timestamp: tsStr, ServerVersion: "0.3.0", DeviceCount: 5,
		}, "10.0.0.10", nil, verifiedCaps, checkInAt, auth.SignLicenseV3, auth.SignLicenseV2Payload)
		if err != nil {
			t.Fatalf("RecordCheckInWithCaps direct v2->v3: %v", err)
		}
		if ciRes.LicenseSequence == nil || *ciRes.LicenseSequence != 2 || len(ciRes.License) == 0 || ciRes.Installation.LatestSetFormat != 3 {
			t.Fatalf("expected v3 set seq 2 after direct conversion, got seq=%v fmt=%d", ciRes.LicenseSequence, ciRes.Installation.LatestSetFormat)
		}
		if ciRes.Installation.GraceForfeitedUntil == nil {
			t.Fatalf("expected grace_forfeited_until set on v2->v3 conversion")
		}
		sfConv, err := license.VerifySetForInstallation(ciRes.License, auth.KeyRing(), instID, fp1, checkInAt)
		if err != nil {
			t.Fatalf("converted v3 set failed verification: %v", err)
		}
		if sfConv.Sequence != 2 || len(sfConv.Packages) != 1 || sfConv.Packages[0].Kind != license.PackageKindBase {
			t.Fatalf("unexpected converted v3 set: %+v", sfConv)
		}

		// Because base was expired on conversion (no grace in v3), adding seats requires renewing base first.
		planAt := checkInAt.Add(time.Minute)
		_, err = st.PlanLicenseChange(ctx, instID, PlanRequest{
			Action: "seats", Seats: intPtr(50), Term: "annual", Months: intPtr(12),
		}, planAt)
		mustPlanErrCode(t, err, http.StatusConflict, "base_required")

		// Renew base +12 months (seq 3).
		if _, err := st.ExecuteLicenseChange(ctx, instID, LicenseChangeExecRequest{
			PlanRequest: PlanRequest{Action: "renew", PackageID: sfConv.Packages[0].PackageID, AddMonths: intPtr(12)},
		}, auth.SignLicenseV3, auth.SignLicenseV2Payload, opActorID, "op@example.com", planAt); err != nil {
			t.Fatalf("renew base after conversion: %v", err)
		}

		// Plan vs Execute parity: add seats +50 and check plan_changed conflict when hash stale.
		planSeatsAt := planAt.Add(time.Minute)
		planned, err := st.PlanLicenseChange(ctx, instID, PlanRequest{
			Action: "seats", Seats: intPtr(50), Term: "annual", Months: intPtr(12),
		}, planSeatsAt)
		if err != nil {
			t.Fatalf("PlanLicenseChange seats: %v", err)
		}
		_, err = st.ExecuteLicenseChange(ctx, instID, LicenseChangeExecRequest{
			PlanRequest: PlanRequest{Action: "seats", Seats: intPtr(50), Term: "annual", Months: intPtr(12), ExpectedPlanHash: "0000deadbeef"},
		}, auth.SignLicenseV3, auth.SignLicenseV2Payload, opActorID, "op@example.com", planSeatsAt)
		mustPlanErrCode(t, err, http.StatusConflict, "plan_changed")

		execSeats, err := st.ExecuteLicenseChange(ctx, instID, LicenseChangeExecRequest{
			PlanRequest: PlanRequest{Action: "seats", Seats: intPtr(50), Term: "annual", Months: intPtr(12), ExpectedPlanHash: planned.PlanHash},
		}, auth.SignLicenseV3, auth.SignLicenseV2Payload, opActorID, "op@example.com", planSeatsAt)
		if err != nil {
			t.Fatalf("ExecuteLicenseChange seats: %v", err)
		}
		if execSeats.Plan.PlanHash != planned.PlanHash || execSeats.Sequence != 4 || len(execSeats.Packages) != 2 {
			t.Fatalf("plan/exec mismatch: seq=%d pkgs=%d", execSeats.Sequence, len(execSeats.Packages))
		}
		if execSeats.Plan.After.SeatsTotal != 100 {
			t.Fatalf("expected seats_total=100, got %d", execSeats.Plan.After.SeatsTotal)
		}

		// Rekey installation -> re-signs active v3 packages at sequence 5 with new key fingerprint.
		pub2, _, fp2 := newInstKeys(t)
		rekeyAt := planSeatsAt.Add(time.Minute)
		rekeyInst, rekeySet, err := st.RekeyInstallationWithSet(ctx, instID, cust.ID, base64.StdEncoding.EncodeToString(pub2), fp2, "ganti server", opActorID, "op@example.com", rekeyAt, auth.SignLicenseV3)
		if err != nil {
			t.Fatalf("RekeyInstallationWithSet: %v", err)
		}
		if rekeyInst.LastSequence != 5 || rekeySet == nil || rekeySet.Sequence != 5 {
			t.Fatalf("expected last_sequence=5 after rekey, got %d set=%v", rekeyInst.LastSequence, rekeySet)
		}
		latestSet, err := st.LatestLicenseSet(ctx, instID)
		if err != nil || latestSet == nil {
			t.Fatalf("LatestLicenseSet: %v", err)
		}
		sfRekey, err := license.VerifySetForInstallation(latestSet.SignedFile, auth.KeyRing(), instID, fp2, rekeyAt)
		if err != nil {
			t.Fatalf("rekeyed v3 set verification failed: %v", err)
		}
		if sfRekey.Sequence != 5 || len(sfRekey.Packages) != 2 {
			t.Fatalf("unexpected rekeyed set: seq=%d pkgs=%d", sfRekey.Sequence, len(sfRekey.Packages))
		}

		// Void the seats add-on package -> sequence 6 leaves only base package.
		var seatsPkgID string
		for _, p := range sfRekey.Packages {
			if p.Kind == license.PackageKindSeats {
				seatsPkgID = p.PackageID
			}
		}
		voidRes, err := st.VoidInstallationPackage(ctx, instID, seatsPkgID, "batal tambah seat", VoidPackageExecRequest{
			ExpectedSequence: int64Ptr(5),
		}, auth.SignLicenseV3, opActorID, "op@example.com", rekeyAt.Add(time.Minute))
		if err != nil {
			t.Fatalf("VoidInstallationPackage: %v", err)
		}
		if voidRes.Sequence != 6 || len(voidRes.Packages) != 1 {
			t.Fatalf("expected seq 6 and 1 remaining package, got seq=%d pkgs=%d", voidRes.Sequence, len(voidRes.Packages))
		}

		// Legacy MDM (no license caps header) checks in on v3 with only base -> rolls back to v2 payload!
		legacyAt := rekeyAt.Add(2 * time.Minute)
		legacyRes, err := st.RecordCheckInWithCaps(ctx, CheckInPayload{
			InstanceID: instID, KeyFingerprint: fp2, Nonce: "nonce-legacy-rb", Timestamp: legacyAt.Format(time.RFC3339), ServerVersion: "0.2.9",
		}, "10.0.0.10", nil, nil, legacyAt, auth.SignLicenseV3, auth.SignLicenseV2Payload)
		if err != nil {
			t.Fatalf("legacy rollback check-in: %v", err)
		}
		if legacyRes.LicenseSequence != nil || len(legacyRes.License) == 0 {
			t.Fatalf("expected v2 payload fallback when only base active, got seq=%v len=%d", legacyRes.LicenseSequence, len(legacyRes.License))
		}
		var lf license.File
		if err := json.Unmarshal(legacyRes.License, &lf); err != nil || lf.License.FormatVersion != 2 {
			t.Fatalf("expected v2 license file JSON, got err=%v ver=%d", err, lf.License.FormatVersion)
		}

		// Re-convert to v3 with capable check-in, then add seats -> multi-package v3!
		reCapAt := legacyAt.Add(time.Minute)
		_, err = st.RecordCheckInWithCaps(ctx, CheckInPayload{
			InstanceID: instID, KeyFingerprint: fp2, Nonce: "nonce-recap", Timestamp: reCapAt.Format(time.RFC3339), ServerVersion: "0.3.0",
		}, "10.0.0.10", nil, &VerifiedLicenseCaps{
			LicenseFormats: []int{2, 3},
			SupportsV3:     true,
		}, reCapAt, auth.SignLicenseV3, auth.SignLicenseV2Payload)
		if err != nil {
			t.Fatal(err)
		}
		_, err = st.ExecuteLicenseChange(ctx, instID, LicenseChangeExecRequest{
			PlanRequest: PlanRequest{Action: "seats", Seats: intPtr(30), Term: "annual", Months: intPtr(12)},
		}, auth.SignLicenseV3, auth.SignLicenseV2Payload, opActorID, "op@example.com", reCapAt.Add(time.Minute))
		if err != nil {
			t.Fatalf("re-add seats: %v", err)
		}

		// Multi-package v3 + legacy check-in -> LegacyMDMOnV3=true and License omitted.
		multiLegacyAt := reCapAt.Add(2 * time.Minute)
		multiLegacyRes, err := st.RecordCheckInWithCaps(ctx, CheckInPayload{
			InstanceID: instID, KeyFingerprint: fp2, Nonce: "nonce-multi-leg", Timestamp: multiLegacyAt.Format(time.RFC3339), ServerVersion: "0.2.9",
		}, "10.0.0.10", nil, nil, multiLegacyAt, auth.SignLicenseV3, auth.SignLicenseV2Payload)
		if err != nil {
			t.Fatal(err)
		}
		if !multiLegacyRes.Installation.LegacyMDMOnV3 || len(multiLegacyRes.License) != 0 {
			t.Fatalf("expected LegacyMDMOnV3=true and empty license, got flag=%v len=%d", multiLegacyRes.Installation.LegacyMDMOnV3, len(multiLegacyRes.License))
		}

		// set_conflict & mdm_ahead audits
		instNow, err := st.GetInstallation(ctx, instID, multiLegacyAt)
		if err != nil {
			t.Fatal(err)
		}
		conflictAt := multiLegacyAt.Add(time.Minute)
		setConflictRes, err := st.RecordCheckInWithCaps(ctx, CheckInPayload{
			InstanceID: instID, KeyFingerprint: fp2, Nonce: "nonce-conflict", Timestamp: conflictAt.Format(time.RFC3339), ServerVersion: "0.3.0",
		}, "10.0.0.10", nil, &VerifiedLicenseCaps{
			InstalledSequence: instNow.LastSequence,
			InstalledSHA256:   validHex64("mismatch-set"),
			LicenseFormats:    []int{2, 3},
			SupportsV3:        true,
		}, conflictAt, auth.SignLicenseV3, auth.SignLicenseV2Payload)
		if err != nil {
			t.Fatal(err)
		}
		if !setConflictRes.Installation.SetConflict {
			t.Fatalf("expected SetConflict=true")
		}

		aheadAt := conflictAt.Add(time.Minute)
		aheadRes, err := st.RecordCheckInWithCaps(ctx, CheckInPayload{
			InstanceID: instID, KeyFingerprint: fp2, Nonce: "nonce-ahead", Timestamp: aheadAt.Format(time.RFC3339), ServerVersion: "0.3.0",
		}, "10.0.0.10", nil, &VerifiedLicenseCaps{
			InstalledSequence: instNow.LastSequence + 5,
			InstalledSHA256:   validHex64("ahead-set"),
			LicenseFormats:    []int{2, 3},
			SupportsV3:        true,
		}, aheadAt, auth.SignLicenseV3, auth.SignLicenseV2Payload)
		if err != nil {
			t.Fatal(err)
		}
		if !aheadRes.Installation.MDMAhead {
			t.Fatalf("expected MDMAhead=true when installed_sequence > server")
		}

		audits, err := st.ListAudit(ctx, 100)
		if err != nil {
			t.Fatal(err)
		}
		actions := make(map[string]bool)
		for _, a := range audits {
			if ids.Normalize(a.TargetID) == ids.Normalize(instID) {
				actions[a.Action] = true
			}
		}
		for _, want := range []string{"license.convert_v3", "license.package_issue", "license.package_void", "installation.rekey", "license.set_conflict", "license.mdm_ahead"} {
			if !actions[want] {
				t.Fatalf("missing expected audit action %q in %v", want, actions)
			}
		}
	}

	t.Run("MemStore", func(t *testing.T) {
		run(t, NewMemStore())
	})
	t.Run("PGStore", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		run(t, NewPGStore(pool))
	})
}
