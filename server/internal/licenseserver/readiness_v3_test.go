package licenseserver

import (
	"context"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// A package (v3) server counts toward key readiness even without a usable license record,
// so a replacement key is not declared ready while it does not trust it.
func runReadinessV3Suite(t *testing.T, st revokeSetStore, now time.Time) {
	ctx := context.Background()
	authMgr, err := LoadOrInitAuthority(ctx, st, testBox(t), now)
	if err != nil {
		t.Fatal(err)
	}
	_, lic := revokeFixture(t, st, now, "READYV3")
	if _, err := st.RevokeLicense(ctx, lic.ID, "leftover", "", "ops", now); err != nil {
		t.Fatal(err)
	}
	r, err := evaluateAuthorityKeyReadiness(ctx, st, AuthorityKeyInfo{KeyID: authMgr.NextKeyID()}, time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.ReadyToActivate || r.Counts.TotalEvaluated != 1 || len(r.Blockers) != 1 || r.Blockers[0].LicenseState != "valid" {
		t.Fatalf("readiness = %+v blockers %+v; want the package server counted", r.Counts, r.Blockers)
	}
}

func TestReadinessCountsPackageServerMem(t *testing.T) {
	runReadinessV3Suite(t, NewMemStore(), time.Now().UTC().Truncate(time.Second))
}

func TestReadinessCountsPackageServerPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	runReadinessV3Suite(t, NewPGStore(pool), time.Now().UTC().Truncate(time.Second))
}
