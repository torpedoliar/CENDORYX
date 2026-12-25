package licenseserver

import (
	"context"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// "All licenses" lists a package (v3) server by its packages; its older records are history.
func runGlobalListV3Suite(t *testing.T, st revokeSetStore, now time.Time) {
	ctx := context.Background()
	authMgr, err := LoadOrInitAuthority(ctx, st, testBox(t), now)
	if err != nil {
		t.Fatal(err)
	}
	v3, old := revokeFixture(t, st, now, "GLV3")
	inst, err := st.GetInstallation(ctx, v3, now)
	if err != nil {
		t.Fatal(err)
	}
	v2 := seedInstallation(t, st, now, "GLV2")
	v2inst, err := st.GetInstallation(ctx, v2, now)
	if err != nil {
		t.Fatal(err)
	}
	exp := now.AddDate(1, 0, 0)
	if _, err := st.IssueLicense(ctx, IssuedLicense{
		InstallationID: v2, KeyID: "k1", FormatVersion: 2, Seats: 3, Edition: "essential",
		Term: "annual", IssuedAt: now, ExpiresAt: &exp, SignedFile: []byte(`{}`),
	}, v2inst.KeyFingerprint, "", "ops", now); err != nil {
		t.Fatal(err)
	}

	list := func(f GlobalLicenseFilter) GlobalLicensesPage {
		t.Helper()
		page, err := st.ListLicenses(ctx, f, now.Add(time.Minute))
		if err != nil {
			t.Fatalf("ListLicenses %+v: %v", f, err)
		}
		return page
	}
	all := list(GlobalLicenseFilter{})
	if all.Total != 3 || all.Summary.Total != 3 || all.Summary.Aktif != 2 || all.Summary.Digantikan != 1 || all.Summary.Pending != 2 {
		t.Fatalf("all = total %d summary %+v; want package + v2 license active, old record replaced", all.Total, all.Summary)
	}
	pkgs, err := st.ListLicensePackages(ctx, v3)
	if err != nil || len(pkgs) != 1 {
		t.Fatalf("packages = %v, %v", pkgs, err)
	}
	found := list(GlobalLicenseFilter{Query: licenseCode(pkgs[0].ID)})
	if found.Total != 1 || found.Licenses[0].InstallationID != v3 || found.Licenses[0].Status != "aktif" ||
		found.Licenses[0].FormatVersion != 3 || found.Licenses[0].Seats != 10 || found.Licenses[0].ActionKind != "baru" || found.Licenses[0].KeyID != "k1" {
		t.Fatalf("package row = %+v", found.Licenses)
	}
	if got := list(GlobalLicenseFilter{Status: "digantikan"}); got.Total != 1 || got.Licenses[0].ID != old.ID {
		t.Fatalf("replaced = %+v", got.Licenses)
	}
	seen := map[string]bool{}
	for offset := range 3 {
		page := list(GlobalLicenseFilter{Limit: 1, Offset: offset})
		if page.Total != 3 || len(page.Licenses) != 1 {
			t.Fatalf("page %d = total %d, %d rows", offset, page.Total, len(page.Licenses))
		}
		seen[page.Licenses[0].ID] = true
	}
	if len(seen) != 3 {
		t.Fatalf("pages repeat rows: %v", seen)
	}

	checkInAsMDM(t, st, v3, inst.KeyFingerprint, 1, now)
	if got := list(GlobalLicenseFilter{Status: "terpasang"}); got.Total != 1 || got.Licenses[0].ID != pkgs[0].ID {
		t.Fatalf("installed = %+v", got.Licenses)
	}
	if _, err := st.VoidInstallationPackage(ctx, v3, pkgs[0].ID, "cancel", VoidPackageExecRequest{ConfirmConversion: true}, authMgr.SignLicenseV3, "", "ops", now); err != nil {
		t.Fatalf("void: %v", err)
	}
	if got := list(GlobalLicenseFilter{Status: "dicabut"}); got.Total != 1 || got.Licenses[0].ID != pkgs[0].ID || got.Licenses[0].RevokedAt == nil {
		t.Fatalf("voided = %+v", got.Licenses)
	}
}

func TestGlobalLicensesIncludePackagesMem(t *testing.T) {
	runGlobalListV3Suite(t, NewMemStore(), time.Now().UTC().Truncate(time.Second))
}

func TestGlobalLicensesIncludePackagesPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	runGlobalListV3Suite(t, NewPGStore(pool), time.Now().UTC().Truncate(time.Second))
}
