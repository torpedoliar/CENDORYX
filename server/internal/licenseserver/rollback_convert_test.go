package licenseserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// A legacy MDM that checked in while the v3 base was still active gets a v2
// rollback license whose expires_at can already be in the past; when it comes back
// v3-capable the conversion must reuse the projection row's issued_at, not the
// rollback's "now", or the signer rejects issued_at > expires_at with a 500.

func checkInWithCaps(t *testing.T, st Store, e *offlineSignEnv, installed int64, caps bool) CheckInStoreResult {
	t.Helper()
	var licCaps *VerifiedLicenseCaps
	if caps {
		licCaps = &VerifiedLicenseCaps{LicenseFormats: []int{3}, SupportsV3: true, InstalledSequence: installed}
	}
	res, err := st.RecordCheckInWithCaps(context.Background(), CheckInPayload{
		InstanceID: e.inst, KeyFingerprint: e.req.KeyFingerprint, ServerVersion: "0.3.0",
	}, "10.0.0.1", nil, licCaps, e.h.now, e.h.authority.SignLicenseV3, e.h.authority.SignLicenseV2Payload)
	if err != nil {
		t.Fatalf("check-in: %v", err)
	}
	return res
}

func runRollbackExpirySuite(t *testing.T, st Store) {
	e := newOfflineSignEnv(t, st)
	e.markV3()
	// One active base package that already expired before the rollback: the set is
	// issued valid for two months, then the clock jumps well past it.
	if rec := e.sign(map[string]any{"seats": 10, "edition": "professional", "term": "monthly", "months": 2}, true); rec.Code != 201 {
		t.Fatalf("offline sign = %d %s", rec.Code, rec.Body.String())
	}
	e.h.advance(70 * 24 * time.Hour)
	// The MDM installs set 1 and then checks in without v3 caps: one active base, so
	// the License Server rolls it back to a v2 artifact.
	checkInWithCaps(t, st, e, 1, true)
	rollback := checkInWithCaps(t, st, e, 1, false)
	if len(rollback.License) == 0 {
		t.Fatal("expected a rolled-back v2 license")
	}
	var f license.File
	if err := json.Unmarshal(rollback.License, &f); err != nil {
		t.Fatal(err)
	}
	if f.License.ExpiresAt == nil || !f.License.ExpiresAt.Before(f.License.IssuedAt) {
		t.Fatalf("expected the rollback artifact to carry the original past expires_at, got issued %v expires %v", f.License.IssuedAt, f.License.ExpiresAt)
	}
	pkgs, err := st.ListLicensePackages(context.Background(), e.inst)
	if err != nil {
		t.Fatal(err)
	}
	var originalIssuedAt time.Time
	for _, p := range pkgs {
		if p.EndedAt == nil && p.Kind == license.PackageKindBase {
			originalIssuedAt = p.IssuedAt
		}
	}
	if originalIssuedAt.IsZero() {
		t.Fatal("no active base package")
	}
	if originalIssuedAt.Equal(f.License.IssuedAt) {
		t.Fatalf("rollback artifact issued_at equals the package's: %v", originalIssuedAt)
	}

	// The MDM upgrades to 0.3.0 and checks in v3-capable: conversion must succeed
	// (expired, not 500) and keep the original issued_at.
	conv := checkInWithCaps(t, st, e, 1, true)
	if len(conv.License) == 0 {
		t.Fatal("expected a v3 conversion set")
	}
	var sf license.SetFile
	if err := json.Unmarshal(conv.License, &sf); err != nil {
		t.Fatal(err)
	}
	if len(sf.Set.Packages) != 1 || !sf.Set.Packages[0].IssuedAt.Equal(originalIssuedAt) {
		t.Fatalf("converted package issued_at = %v, want the projection row's %v", sf.Set.Packages[0].IssuedAt, originalIssuedAt)
	}
	inst, err := st.GetInstallation(context.Background(), e.inst, e.h.now)
	if err != nil {
		t.Fatal(err)
	}
	if inst.LicenseState != "expired" {
		t.Fatalf("license state after conversion = %q, want expired", inst.LicenseState)
	}
}

// A single trial package is never rolled back to v2.
func runTrialNoRollbackSuite(t *testing.T, st Store) {
	e := newOfflineSignEnv(t, st)
	e.markV3()
	if rec := e.h.do(http.MethodPost, "/v1/installations/"+e.inst+"/licenses", e.h.withOpStepUp(map[string]any{"action": "trial", "seats": 10}), e.op); rec.Code != 201 {
		t.Fatalf("trial issue = %d %s", rec.Code, rec.Body.String())
	}
	countSets := func() int {
		sets, err := st.ListLicenseSets(context.Background(), e.inst)
		if err != nil {
			t.Fatal(err)
		}
		return len(sets)
	}
	n := countSets()
	res := checkInWithCaps(t, st, e, 1, false)
	if len(res.License) != 0 {
		t.Fatal("a lone trial package must not be rolled back to v2")
	}
	if countSets() != n {
		t.Fatal("check-in without caps added a set for the trial installation")
	}
}

func TestRollbackThenConvertExpiredMem(t *testing.T) {
	runRollbackExpirySuite(t, NewMemStore())
}

func TestRollbackThenConvertExpiredPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	runRollbackExpirySuite(t, NewPGStore(pool))
}

func TestTrialPackageNotRolledBackMem(t *testing.T) {
	runTrialNoRollbackSuite(t, NewMemStore())
}

func TestTrialPackageNotRolledBackPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	runTrialNoRollbackSuite(t, NewPGStore(pool))
}
