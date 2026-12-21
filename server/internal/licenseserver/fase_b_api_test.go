package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func TestFaseBAPIRoleAndStepUpAndPlanLifecycle(t *testing.T) {
	run := func(t *testing.T, st Store) {
		ctx := context.Background()
		h := newTestHarnessWithStore(t, st)
		srv := httptest.NewServer(h.handler)
		defer srv.Close()
		ring := h.authority.KeyRing()

		owner := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
		op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
		viewer := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)

		// Seed customer + registered installation.
		cRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Fase B Cust"}, op)
		if cRec.Code != http.StatusCreated {
			t.Fatalf("create customer = %d %s", cRec.Code, cRec.Body.String())
		}
		var cust Customer
		_ = json.Unmarshal(cRec.Body.Bytes(), &cust)

		var rc struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID, "valid_minutes": 60}, op).Body.Bytes(), &rc)

		pub1, priv1, fp1 := newInstKeys(t)
		instID := newUUIDString()
		ident1 := identity.Identity{ID: instID, PublicKey: pub1, PrivateKey: priv1, Fingerprint: fp1}
		regReq, _ := SignRegistrationRequest(RegistrationPayload{
			RegistrationCode: rc.Code, InstanceID: instID,
			PublicKey: base64.StdEncoding.EncodeToString(pub1), KeyFingerprint: fp1,
			Name: "MDM v3 Node", Timestamp: h.now.Format(time.RFC3339),
		}, priv1)
		if rec := h.do(http.MethodPost, "/v1/installations/register", regReq, nil); rec.Code != http.StatusCreated {
			t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
		}

		// Capable 0.3.0 check-in negotiates supports_v3=true.
		ci0, err := CheckInWithCaps(ctx, srv.URL, ident1, CheckInPayload{
			ServerVersion: "0.3.0", Timestamp: h.now.Format(time.RFC3339),
		}, ring, TrustCapsSpec{Ring: ring}, &LicenseCapsSpec{Formats: []int{2, license.SetFormatVersion}})
		if err != nil {
			t.Fatalf("capable check-in = %v", err)
		}
		if len(ci0.License) != 0 {
			t.Fatalf("unlicensed check-in should not contain license, got %s", string(ci0.License))
		}

		// RBAC & Origin checks for Phase B routes.
		for _, ep := range []struct{ method, path string }{
			{http.MethodPost, "/v1/installations/" + instID + "/license-plan"},
			{http.MethodPost, "/v1/installations/" + instID + "/licenses"},
			{http.MethodPost, "/v1/installations/" + instID + "/packages/" + newUUIDString() + "/void"},
			{http.MethodGet, "/v1/installations/" + instID + "/license-sets"},
			{http.MethodGet, "/v1/installations/" + instID + "/license-sets/latest"},
		} {
			if rec := h.do(ep.method, ep.path, nil, viewer); rec.Code != http.StatusForbidden {
				t.Fatalf("viewer %s %s = %d, want 403", ep.method, ep.path, rec.Code)
			}
			if ep.method == http.MethodPost {
				if rec := h.do(ep.method, ep.path, map[string]any{}, op, "Origin", "https://evil.example"); rec.Code != http.StatusForbidden {
					t.Fatalf("cross-origin %s = %d, want 403", ep.path, rec.Code)
				}
			}
		}
		if rec := h.do(http.MethodGet, "/v1/installations/"+instID+"/packages", nil, viewer); rec.Code != http.StatusOK {
			t.Fatalf("viewer GET packages = %d %s", rec.Code, rec.Body.String())
		}

		// Step-up check on POST /licenses: wrong password -> 401.
		if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", map[string]any{
			"action": "new", "seats": 25, "edition": "essential", "term": "annual", "months": 12,
			"password": "wrong-password", "totp_code": "000000",
		}, op); rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong step-up password = %d, want 401", rec.Code)
		}

		// 1. Preview & issue base package (25 seats, essential, annual).
		planRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/license-plan", map[string]any{
			"action": "new", "seats": 25, "edition": "essential", "term": "annual", "months": 12,
		}, op)
		if planRec.Code != http.StatusOK {
			t.Fatalf("license-plan base = %d %s", planRec.Code, planRec.Body.String())
		}
		var plan1 LicensePlan
		_ = json.Unmarshal(planRec.Body.Bytes(), &plan1)
		if plan1.FormatAfter != 3 || plan1.SequenceAfter != 1 || plan1.After.SeatsTotal != 25 || plan1.PlanHash == "" {
			t.Fatalf("unexpected plan1 = %+v", plan1)
		}

		execRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
			"action": "new", "seats": 25, "edition": "essential", "term": "annual", "months": 12,
			"expected_sequence": plan1.SequenceBefore, "expected_plan_hash": plan1.PlanHash,
		}), op)
		if execRec.Code != http.StatusCreated {
			t.Fatalf("exec base = %d %s", execRec.Code, execRec.Body.String())
		}
		var res1 LicenseChangeResult
		_ = json.Unmarshal(execRec.Body.Bytes(), &res1)
		if res1.Legacy || res1.Sequence != 1 || res1.Set == nil || len(res1.Packages) != 1 {
			t.Fatalf("unexpected res1 = %+v", res1)
		}
		basePkgID := res1.Packages[0].PackageID

		// Stale expected_sequence -> 409 sequence_conflict; stale plan hash -> 409 plan_changed.
		if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
			"action": "seats", "seats": 10, "term": "annual", "months": 12, "expected_sequence": int64(0),
		}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "sequence_conflict") {
			t.Fatalf("stale seq = %d %s, want 409 sequence_conflict", rec.Code, rec.Body.String())
		}
		if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
			"action": "seats", "seats": 10, "term": "annual", "months": 12, "expected_plan_hash": strings.Repeat("0", 64),
		}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "plan_changed") {
			t.Fatalf("stale hash = %d %s, want 409 plan_changed", rec.Code, rec.Body.String())
		}

		// 2. Add stacked seats (+30) & edition (enterprise).
		if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
			"action": "seats", "seats": 30, "term": "annual", "months": 12, "expected_sequence": int64(1),
		}), op); rec.Code != http.StatusCreated {
			t.Fatalf("add seats = %d %s", rec.Code, rec.Body.String())
		}
		edRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
			"action": "edition", "edition": "enterprise", "term": "annual", "months": 12, "expected_sequence": int64(2),
		}), op)
		if edRec.Code != http.StatusCreated {
			t.Fatalf("add edition = %d %s", edRec.Code, edRec.Body.String())
		}
		var edRes LicenseChangeResult
		_ = json.Unmarshal(edRec.Body.Bytes(), &edRes)
		if edRes.Plan.After.SeatsTotal != 55 || edRes.Plan.After.Edition != "enterprise" || edRes.Sequence != 3 {
			t.Fatalf("stacked after = %+v", edRes.Plan.After)
		}

		// Viewer GET /packages exposes aggregated status & packages WITHOUT signature bytes.
		pkgRec := h.do(http.MethodGet, "/v1/installations/"+instID+"/packages", nil, viewer)
		if pkgRec.Code != http.StatusOK || strings.Contains(pkgRec.Body.String(), "signature") {
			t.Fatalf("GET /packages = %d %s", pkgRec.Code, pkgRec.Body.String())
		}
		var pkgView InstallationPackagesView
		_ = json.Unmarshal(pkgRec.Body.Bytes(), &pkgView)
		if pkgView.Aggregate == nil || pkgView.Aggregate.SeatsTotal != 55 || pkgView.Aggregate.Edition != "enterprise" || len(pkgView.Packages) != 3 {
			t.Fatalf("packages view = %+v", pkgView)
		}

		// Operator GET /license-sets & /latest.
		setsRec := h.do(http.MethodGet, "/v1/installations/"+instID+"/license-sets", nil, op)
		if setsRec.Code != http.StatusOK {
			t.Fatalf("GET /license-sets = %d %s", setsRec.Code, setsRec.Body.String())
		}
		var setsWrap struct {
			Sets []LicenseSetRecord `json:"sets"`
		}
		_ = json.Unmarshal(setsRec.Body.Bytes(), &setsWrap)
		if len(setsWrap.Sets) != 3 || setsWrap.Sets[0].Sequence != 3 {
			t.Fatalf("sets = %+v", setsWrap.Sets)
		}
		latestSetRec := h.do(http.MethodGet, "/v1/installations/"+instID+"/license-sets/latest", nil, op)
		if latestSetRec.Code != http.StatusOK {
			t.Fatalf("GET /license-sets/latest = %d %s", latestSetRec.Code, latestSetRec.Body.String())
		}

		// Capable client check-in receives sequence 3 and VerifyAnySet succeeds.
		ci3, err := CheckInWithCaps(ctx, srv.URL, ident1, CheckInPayload{
			ServerVersion: "0.3.0", Timestamp: h.now.Format(time.RFC3339),
		}, ring, TrustCapsSpec{Ring: ring}, &LicenseCapsSpec{Formats: []int{2, license.SetFormatVersion}})
		if err != nil || ci3.LicenseSequence == nil || *ci3.LicenseSequence != 3 {
			t.Fatalf("ci3 = %+v err=%v", ci3, err)
		}
		v3Set, err := license.VerifySetForInstallation(ci3.License, ring, instID, fp1, h.now)
		if err != nil || len(v3Set.Packages) != 3 {
			t.Fatalf("VerifySetForInstallation = %+v err=%v", v3Set, err)
		}

		// 3. Downgrade confirmation required on renew seats 25 -> 10.
		if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
			"action": "renew", "package_id": basePkgID, "seats": 10, "expected_sequence": int64(3),
		}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "downgrade_requires_confirm") {
			t.Fatalf("downgrade without ack = %d %s, want 409 downgrade_requires_confirm", rec.Code, rec.Body.String())
		}
		if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
			"action": "renew", "package_id": basePkgID, "seats": 10, "acknowledge_downgrade": true, "expected_sequence": int64(3),
		}), op); rec.Code != http.StatusCreated {
			t.Fatalf("downgrade with ack = %d %s", rec.Code, rec.Body.String())
		}

		// 4. Rekey re-signs all 3 active packages at sequence 5 for new fingerprint.
		h.advance(30 * time.Second)
		pub2, priv2, fp2 := newInstKeys(t)
		ident2 := identity.Identity{ID: instID, PublicKey: pub2, PrivateKey: priv2, Fingerprint: fp2}
		ownerTOTP, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
		rekRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/rekey", map[string]any{
			"password": h.ownerPass, "totp_code": ownerTOTP, "reason": "Host replacement",
			"public_key": base64.StdEncoding.EncodeToString(pub2), "key_fingerprint": fp2,
		}, owner)
		if rekRec.Code != http.StatusOK {
			t.Fatalf("rekey = %d %s", rekRec.Code, rekRec.Body.String())
		}
		ciRekey, err := CheckInWithCaps(ctx, srv.URL, ident2, CheckInPayload{
			ServerVersion: "0.3.0", Timestamp: h.now.Format(time.RFC3339),
		}, ring, TrustCapsSpec{Ring: ring}, &LicenseCapsSpec{Formats: []int{2, license.SetFormatVersion}})
		if err != nil || ciRekey.LicenseSequence == nil || *ciRekey.LicenseSequence != 5 {
			t.Fatalf("ciRekey = %+v err=%v", ciRekey, err)
		}
		v3Rekey, err := license.VerifySetForInstallation(ciRekey.License, ring, instID, fp2, h.now)
		if err != nil || len(v3Rekey.Packages) != 3 {
			t.Fatalf("VerifySetForInstallation after rekey = %+v err=%v", v3Rekey, err)
		}
		if agg := license.AggregateSet(v3Rekey, h.now); agg.SeatsTotal != 40 || agg.Edition != "enterprise" {
			t.Fatalf("rekey aggregate = %+v, want 40 enterprise", agg)
		}

		// 5. Void step-up check + voiding all packages down to empty set (sequence 8).
		if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/packages/"+basePkgID+"/void", map[string]any{
			"reason": "test bad creds", "password": "bad", "totp_code": "000000",
		}, op); rec.Code != http.StatusUnauthorized {
			t.Fatalf("void bad creds = %d, want 401", rec.Code)
		}

		// Reload active packages after sequence 5 and void each one.
		var curPkgIDs []string
		for _, p := range res1.Packages {
			curPkgIDs = append(curPkgIDs, p.PackageID)
		}
		// Fetch full list so we have all 3 IDs.
		_ = json.Unmarshal(h.do(http.MethodGet, "/v1/installations/"+instID+"/packages", nil, viewer).Body.Bytes(), &pkgView)
		curPkgIDs = curPkgIDs[:0]
		for _, p := range pkgView.Packages {
			if p.EndedAt == nil {
				curPkgIDs = append(curPkgIDs, p.PackageID)
			}
		}
		for i, pid := range curPkgIDs {
			vRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/packages/"+pid+"/void", h.withOpStepUp(map[string]any{
				"reason": "cleanup void",
			}), op)
			if vRec.Code != http.StatusOK {
				t.Fatalf("void #%d (%s) = %d %s", i, pid, vRec.Code, vRec.Body.String())
			}
			var vRes LicenseChangeResult
			_ = json.Unmarshal(vRec.Body.Bytes(), &vRes)
			if i == len(curPkgIDs)-1 && (vRes.Plan.After.State != "revoked" || len(vRes.Packages) != 0) {
				t.Fatalf("last package void after = %+v pkgs=%d", vRes.Plan.After, len(vRes.Packages))
			}
		}
		ciVoid, err := CheckInWithCaps(ctx, srv.URL, ident2, CheckInPayload{
			ServerVersion: "0.3.0", Timestamp: h.now.Format(time.RFC3339),
		}, ring, TrustCapsSpec{Ring: ring}, &LicenseCapsSpec{Formats: []int{2, license.SetFormatVersion}})
		if err != nil || ciVoid.LicenseSequence == nil || *ciVoid.LicenseSequence != 8 {
			t.Fatalf("ciVoid = %+v err=%v", ciVoid, err)
		}
		if sVoid, err := license.VerifySetForInstallation(ciVoid.License, ring, instID, fp2, h.now); err != nil || len(sVoid.Packages) != 0 {
			t.Fatalf("empty voided set verify = %+v err=%v", sVoid, err)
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

func TestFaseBCompatOldAndNewMDM(t *testing.T) {
	run := func(t *testing.T, st Store) {
		ctx := context.Background()
		h := newTestHarnessWithStore(t, st)
		srv := httptest.NewServer(h.handler)
		defer srv.Close()
		ring := h.authority.KeyRing()

		op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
		var cust Customer
		_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Compat Cust"}, op).Body.Bytes(), &cust)

		mkReg := func(name string) (string, identity.Identity) {
			var rc struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID, "valid_minutes": 60}, op).Body.Bytes(), &rc)
			pub, priv, fp := newInstKeys(t)
			instID := newUUIDString()
			regReq, _ := SignRegistrationRequest(RegistrationPayload{
				RegistrationCode: rc.Code, InstanceID: instID,
				PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
				Name: name, Timestamp: h.now.Format(time.RFC3339),
			}, priv)
			if r := h.do(http.MethodPost, "/v1/installations/register", regReq, nil); r.Code != http.StatusCreated {
				t.Fatalf("register = %d %s", r.Code, r.Body.String())
			}
			return instID, identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
		}

		// Case A: Old MDM (0.2.9) -> legacy v2 flow, single package enforcement, later upgrades to 0.3.0 during grace.
		instA, identA := mkReg("Legacy 0.2.9")
		ciOld, err := CheckIn(ctx, srv.URL, identA, CheckInPayload{
			ServerVersion: "0.2.9", Timestamp: h.now.Format(time.RFC3339),
		}, ring)
		if err != nil {
			t.Fatalf("old checkin = %v", err)
		}
		_ = ciOld

		// Issue 1-month v2 license.
		issRec := h.do(http.MethodPost, "/v1/installations/"+instA+"/licenses", h.withOpStepUp(map[string]any{
			"seats": 20, "edition": "professional", "term": "monthly", "months": 1,
		}), op)
		if issRec.Code != http.StatusCreated {
			t.Fatalf("legacy issue = %d %s", issRec.Code, issRec.Body.String())
		}
		var legResp LicenseChangeResult
		_ = json.Unmarshal(issRec.Body.Bytes(), &legResp)
		if !legResp.Legacy {
			t.Fatalf("expected legacy=true, got %+v", legResp)
		}
		// Stacked seats rejected on supports_v3=false with 409 legacy_mdm_single_package.
		if rec := h.do(http.MethodPost, "/v1/installations/"+instA+"/licenses", h.withOpStepUp(map[string]any{
			"action": "seats", "seats": 10, "term": "monthly", "months": 1,
		}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "legacy_mdm_single_package") {
			t.Fatalf("stacked on legacy MDM = %d %s, want 409 legacy_mdm_single_package", rec.Code, rec.Body.String())
		}

		// Old MDM checks in and verifies v2 File.
		ciOld2, err := CheckIn(ctx, srv.URL, identA, CheckInPayload{
			ServerVersion: "0.2.9", Timestamp: h.now.Format(time.RFC3339),
		}, ring)
		if err != nil {
			t.Fatalf("old checkin 2 = %v", err)
		}
		if lp, verr := license.VerifyForInstallation(ciOld2.License, ring, instA, identA.Fingerprint); verr != nil || lp.Seats != 20 {
			t.Fatalf("v2 verify = %+v err=%v", lp, verr)
		}

		// Advance 35 days (past 1-month expiry, inside 14-day v2 grace window).
		h.advance(35 * 24 * time.Hour)
		op = h.signIn(h.opEmail, h.opPass, h.opTOTP)

		// MDM upgrades to 0.3.0 and checks in with v3 capabilities -> immediate direct conversion forfeiting grace.
		ciUpgrade, err := CheckInWithCaps(ctx, srv.URL, identA, CheckInPayload{
			ServerVersion: "0.3.0", Timestamp: h.now.Format(time.RFC3339),
		}, ring, TrustCapsSpec{Ring: ring}, &LicenseCapsSpec{Formats: []int{2, license.SetFormatVersion}})
		if err != nil {
			t.Fatalf("upgrade checkin = %v", err)
		}
		if ciUpgrade.LicenseSequence == nil || *ciUpgrade.LicenseSequence != 2 {
			t.Fatalf("expected converted sequence=2 (after legacy seq=1), got %v", ciUpgrade.LicenseSequence)
		}
		v3Conv, err := license.VerifySetForInstallation(ciUpgrade.License, ring, instA, identA.Fingerprint, h.now)
		if err != nil {
			t.Fatalf("verify converted set = %v", err)
		}
		if agg := license.AggregateSet(v3Conv, h.now); agg.State != license.StateExpired {
			t.Fatalf("v3 converted state during former v2 grace = %v, want expired", agg.State)
		}
		instDetA, err := st.GetInstallation(ctx, instA, h.now)
		if err != nil || instDetA.GraceForfeitedUntil == nil {
			t.Fatalf("expected GraceForfeitedUntil recorded, inst=%+v err=%v", instDetA, err)
		}

		// Case B: Rollback to 0.2.9 when v3 has only 1 base package -> fallback v2 issued + LegacyMDMOnV3=true.
		instB, identB := mkReg("Rollback Node")
		if _, err := CheckInWithCaps(ctx, srv.URL, identB, CheckInPayload{
			ServerVersion: "0.3.0", Timestamp: h.now.Format(time.RFC3339),
		}, ring, TrustCapsSpec{Ring: ring}, &LicenseCapsSpec{Formats: []int{2, license.SetFormatVersion}}); err != nil {
			t.Fatal(err)
		}
		if rec := h.do(http.MethodPost, "/v1/installations/"+instB+"/licenses", h.withOpStepUp(map[string]any{
			"action": "new", "seats": 15, "edition": "professional", "term": "annual", "months": 12,
		}), op); rec.Code != http.StatusCreated {
			t.Fatalf("issue instB = %d %s", rec.Code, rec.Body.String())
		}
		// Rollback binary (no caps headers) with only 1 base package checks in -> clean rollback to v2!
		ciRollback, err := CheckIn(ctx, srv.URL, identB, CheckInPayload{
			ServerVersion: "0.2.9", Timestamp: h.now.Format(time.RFC3339),
		}, ring)
		if err != nil {
			t.Fatalf("rollback checkin = %v", err)
		}
		if lp, verr := license.VerifyForInstallation(ciRollback.License, ring, instB, identB.Fingerprint); verr != nil || lp.Seats != 15 {
			t.Fatalf("rollback v2 fallback verify = %+v err=%v", lp, verr)
		}
		instDetB, _ := st.GetInstallation(ctx, instB, h.now)
		if instDetB.SupportsV3 || instDetB.LegacyMDMOnV3 {
			t.Fatalf("expected clean rollback supports_v3=false legacy_mdm_on_v3=false, got supports_v3=%v legacy=%v", instDetB.SupportsV3, instDetB.LegacyMDMOnV3)
		}

		// Case C: Rollback to 0.2.9 when >1 stacked v3 packages exist -> blocked with legacy_mdm_on_v3=true!
		instC, identC := mkReg("Stacked Rollback Blocked")
		if _, err := CheckInWithCaps(ctx, srv.URL, identC, CheckInPayload{
			ServerVersion: "0.3.0", Timestamp: h.now.Format(time.RFC3339),
		}, ring, TrustCapsSpec{Ring: ring}, &LicenseCapsSpec{Formats: []int{2, license.SetFormatVersion}}); err != nil {
			t.Fatal(err)
		}
		if rec := h.do(http.MethodPost, "/v1/installations/"+instC+"/licenses", h.withOpStepUp(map[string]any{
			"action": "new", "seats": 15, "edition": "essential", "term": "annual", "months": 12,
		}), op); rec.Code != http.StatusCreated {
			t.Fatalf("issue instC base = %d %s", rec.Code, rec.Body.String())
		}
		if rec := h.do(http.MethodPost, "/v1/installations/"+instC+"/licenses", h.withOpStepUp(map[string]any{
			"action": "seats", "seats": 10, "term": "annual", "months": 12,
		}), op); rec.Code != http.StatusCreated {
			t.Fatalf("issue instC seats = %d %s", rec.Code, rec.Body.String())
		}
		ciBlocked, err := CheckIn(ctx, srv.URL, identC, CheckInPayload{
			ServerVersion: "0.2.9", Timestamp: h.now.Format(time.RFC3339),
		}, ring)
		if err != nil {
			t.Fatalf("blocked rollback checkin = %v", err)
		}
		if len(ciBlocked.License) != 0 {
			t.Fatalf("expected no v2 downgrade payload when >1 active package exists, got %s", string(ciBlocked.License))
		}
		instDetC, _ := st.GetInstallation(ctx, instC, h.now)
		if !instDetC.LegacyMDMOnV3 {
			t.Fatalf("expected LegacyMDMOnV3=true when >1 v3 package blocks rollback")
		}

		// Tampered license-caps signature returns 401 invalid_signature.
		tamperPayload, err := SignCheckIn(CheckInPayload{
			InstanceID: instB, KeyFingerprint: identB.Fingerprint, Timestamp: h.now.Format(time.RFC3339),
		}, identB.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		hdrCaps, hdrSig, err := SignLicenseCapsHeaders(LicenseCapsPayload{
			InstanceID:     identB.ID,
			Nonce:          tamperPayload.Nonce,
			Timestamp:      tamperPayload.Timestamp,
			LicenseFormats: []int{2, license.SetFormatVersion},
		}, identB.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		_ = hdrSig
		tamperRec := h.do(http.MethodPost, "/v1/installations/checkin", tamperPayload, nil,
			HeaderLicenseCaps, hdrCaps, HeaderLicenseCapsSig, base64.StdEncoding.EncodeToString(make([]byte, 64)))
		if tamperRec.Code != http.StatusUnauthorized {
			t.Fatalf("tampered license caps sig = %d, want 401", tamperRec.Code)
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
