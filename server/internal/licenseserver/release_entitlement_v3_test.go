package licenseserver

import (
	"testing"
	"time"
)

// A package server is entitled by its packages, not by a leftover (or revoked) v2 record.
func TestReleaseEntitlementUsesPackages(t *testing.T) {
	now := time.Now().UTC()
	maint := now.AddDate(1, 0, 0)
	inst := Installation{ID: "i", LatestSetFormat: 3, LatestLicense: &IssuedLicense{RevokedAt: &now},
		Aggregate: &InstallationAggregateView{State: "valid", SeatsTotal: 6, Edition: "essential", MaintenanceUntil: &maint}}
	lp, reason := activeInstallationLicensePayload(inst)
	if reason != "" || lp == nil || lp.Seats != 6 || lp.Term != "perpetual" {
		t.Fatalf("package server = %+v, %q; want the package entitlement", lp, reason)
	}
	inst.Aggregate = &InstallationAggregateView{State: "expired"}
	if _, reason := activeInstallationLicensePayload(inst); reason == "" {
		t.Fatal("expired packages still entitled")
	}
	// An unreadable set must not fall back to the old record.
	broken := &LicenseSetRecord{FormatVersion: 3, SignedFile: []byte(`not json`)}
	inst.LatestLicense = &IssuedLicense{Term: "perpetual", Seats: 99, Edition: "enterprise"}
	inst.Aggregate = ComputeInstallationAggregate(inst, broken, now)
	if _, reason := activeInstallationLicensePayload(inst); inst.Aggregate != nil || reason == "" {
		t.Fatalf("unreadable set: aggregate %+v, reason %q; want refused", inst.Aggregate, reason)
	}
}
