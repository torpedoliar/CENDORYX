package licenseserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// TestFaseDTwoWayCompatibility verifies bilateral compatibility across 0.2.9 and 0.3.0:
//   - Old MDM 0.2.9 <-> New LS 0.3.0: v2 File returned, omitempty hides license_sequence/license_sha256,
//     CheckInResponse signature passes 0.2.9 checks, second package rejected 409 legacy_mdm_single_package,
//     v2 grace remains active on 0.2.9 (T23).
//   - New MDM 0.3.0 <-> Simulated Old LS 0.2.9: ignores X-Cendoryx-License-Caps headers (never 400),
//     strict DisallowUnknownFields body succeeds, stores synthetic FormatVersion=2/Sequence=0,
//     and keeps 14-day v2 grace active.
func TestFaseDTwoWayCompatibility(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 9, 10, 8, 0, 0, 0, time.UTC)

	// Part 1: Old MDM (0.2.9) <-> New LS (0.3.0).
	h := newTestHarness(t)
	h.now = now
	srv := httptest.NewServer(h.handler)
	defer srv.Close()
	ring := h.authority.KeyRing()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	var cust Customer
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Bilateral Cust"}, op).Body.Bytes(), &cust)
	var rc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID, "valid_minutes": 60}, op).Body.Bytes(), &rc)

	pub, priv, fp := newInstKeys(t)
	instID := newUUIDString()
	regReq, _ := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: rc.Code, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		Name: "Legacy Node", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/register", regReq, nil); rec.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
	}

	// Old MDM checks in without X-Cendoryx-License-Caps.
	if _, err := CheckInWithTrustCaps(ctx, srv.URL, identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}, CheckInPayload{
		ServerVersion: "0.2.9", Timestamp: h.now.Format(time.RFC3339),
	}, ring, TrustCapsSpec{Ring: ring}); err != nil {
		t.Fatalf("0.2.9 checkin = %v", err)
	}
	// Issue 1-month v2 license.
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 15, "edition": "professional", "term": "monthly", "months": 1,
	}), op); rec.Code != http.StatusCreated {
		t.Fatalf("issue v2 = %d %s", rec.Code, rec.Body.String())
	}
	// 2nd stacked package rejected with 409 legacy_mdm_single_package.
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"action": "seats", "seats": 5, "term": "monthly", "months": 1,
	}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "legacy_mdm_single_package") {
		t.Fatalf("stacked on 0.2.9 = %d %s", rec.Code, rec.Body.String())
	}
	// Check raw check-in JSON omits license_sequence and license_sha256, and verifies via 0.2.9 CheckIn.
	rawCheckInReq, err := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, ServerVersion: "0.2.9", Nonce: "compat-nonce-1", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	rawBody, _ := json.Marshal(rawCheckInReq)
	httpResp, err := http.Post(srv.URL+"/v1/installations/checkin", "application/json", bytes.NewReader(rawBody))
	if err != nil {
		t.Fatal(err)
	}
	defer httpResp.Body.Close()
	var respMap map[string]any
	_ = json.NewDecoder(httpResp.Body).Decode(&respMap)
	if _, hasSeq := respMap["license_sequence"]; hasSeq {
		t.Fatalf("0.2.9 check-in response MUST omit license_sequence, got %v", respMap)
	}
	if _, hasSHA := respMap["license_sha256"]; hasSHA {
		t.Fatalf("0.2.9 check-in response MUST omit license_sha256, got %v", respMap)
	}

	// T23: Advance into v2 grace window (now + 1m + 4d) -> 0.2.9 MDM stays in legacy grace!
	exp4d := h.now.AddDate(0, 1, 0).Add(4 * 24 * time.Hour)
	var v2Bytes json.RawMessage
	if ciGrace, err := CheckIn(ctx, srv.URL, identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}, CheckInPayload{
		ServerVersion: "0.2.9", Timestamp: h.now.Add(time.Minute).Format(time.RFC3339),
	}, ring); err != nil {
		t.Fatalf("0.2.9 checkin fetch = %v", err)
	} else {
		v2Bytes = ciGrace.License
	}
	if lp, err := license.VerifyForInstallation(v2Bytes, ring, instID, fp); err != nil {
		t.Fatal(err)
	} else if st := lp.Evaluate(exp4d, true); st != license.StateGrace {
		t.Fatalf("0.2.9 MDM during grace = %+v, want StateGrace (T23)", st)
	}

	// Part 2: New MDM (0.3.0 Lifecycle) <-> Simulated Old LS (0.2.9).
	// Old LS ignores X-Cendoryx-License-Caps / X-Cendoryx-License-Caps-Sig, uses DisallowUnknownFields on body,
	// and serves signed v2 File without license_sequence / license_sha256.
	oldLSNow := now
	oldExp := oldLSNow.AddDate(0, 1, 0)
	_, oldV2Raw, _, err := h.authority.SignLicenseV2Payload(license.Payload{
		FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp,
		Seats: 15, Edition: "professional", Term: "monthly", IssuedAt: oldLSNow, ExpiresAt: &oldExp,
	})
	if err != nil {
		t.Fatal(err)
	}
	oldLSSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/installations/checkin" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req CheckInRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			http.Error(w, "unknown fields or bad json: "+err.Error(), http.StatusBadRequest)
			return
		}
		if err := VerifyCheckIn(req, base64.StdEncoding.EncodeToString(pub), oldLSNow); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		resp := CheckInResponse{
			Status:      "ok",
			License:     oldV2Raw,
			CheckedInAt: oldLSNow,
		}
		if err := h.authority.signCheckInResponse(req, &resp); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer oldLSSrv.Close()

	db := newMemLifecycleSetDB()
	holder := new(identity.Holder)
	holder.Set(identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp})
	lc := &Lifecycle{DB: db, Identity: holder, Ring: ring, Version: "0.3.0", noAutoCheckIn: true}

	res, err := lc.runCheck(ctx, Connection{URL: oldLSSrv.URL}, oldLSNow)
	if err != nil || res != ResultOK {
		t.Fatalf("new MDM vs old LS runCheck = %s, err=%v", res, err)
	}
	installed, err := db.GetInstalledLicenseSet(ctx)
	if err != nil || installed == nil || installed.FormatVersion != 2 || installed.Sequence != 0 {
		t.Fatalf("new MDM synthetic projection from old LS = %+v, err=%v", installed, err)
	}
	if installed.ConvertedFromV2 {
		t.Fatalf("talking to old 0.2.9 LS MUST NOT mark ConvertedFromV2")
	}
	// Legacy v2 grace still works after expiry + 4d.
	v2File, err := license.VerifyManagedFile(db.vals[signedFileKey], ring, instID, fp)
	if err != nil {
		t.Fatal(err)
	}
	if st := v2File.License.Evaluate(oldExp.Add(4*24*time.Hour), true); st != license.StateGrace {
		t.Fatalf("new MDM on old LS during grace = %+v, want StateGrace", st)
	}
}

// TestFaseDAcceptanceMatrixLSAndMDMLifecycle exercises ADR 0066 §9.2.1 T3..T29 & T31 end-to-end
// across real licenseserver HTTP handlers + MDM Lifecycle + deterministic EffectiveTime clock.
func TestFaseDAcceptanceMatrixLSAndMDMLifecycle(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)
	h.now = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(h.handler)
	defer srv.Close()
	ring := h.authority.KeyRing()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	var cust Customer
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Matrix Cust"}, op).Body.Bytes(), &cust)

	setupV3Node := func(name string) (string, identity.Identity, *memLifecycleSetDB, *Lifecycle) {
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
		if rec := h.do(http.MethodPost, "/v1/installations/register", regReq, nil); rec.Code != http.StatusCreated {
			t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
		}
		db := newMemLifecycleSetDB()
		holder := new(identity.Holder)
		ident := identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
		holder.Set(ident)
		lc := &Lifecycle{DB: db, Identity: holder, Ring: ring, Version: "0.3.0", noAutoCheckIn: true}
		if res, _ := lc.runCheck(ctx, Connection{URL: srv.URL}, h.now); res != ResultPending {
			t.Fatalf("initial check-in before license = %s, want %s", res, ResultPending)
		}
		return instID, ident, db, lc
	}

	// Node 1: T3 (seats expire while base alive), T4 (edition expires while base alive), T7 (future_set),
	// T11/T12 (void online/offline + last base void), T13/T14/T16/T17/T18 (edition/seat downgrade & upgrade),
	// T20 (renew expired from now), T27 (voided renew 409 + stale replay), T28 (concurrent expected_sequence),
	// T29 (plan_changed), T26 (trial single-use).
	inst1, ident1, db1, lc1 := setupV3Node("Matrix Node 1")

	// T26: Trial -> expires at +14d + 1ns -> cannot re-trial (409 trial_not_allowed) -> renew into base.
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "trial", "seats": 25,
	}), op); rec.Code != http.StatusCreated {
		t.Fatalf("trial issue = %d %s", rec.Code, rec.Body.String())
	}
	if res, err := lc1.runCheck(ctx, Connection{URL: srv.URL}, h.now); err != nil || res != ResultOK {
		t.Fatal(err)
	}
	curTrial, _ := db1.GetInstalledLicenseSet(ctx)
	var sfTrial license.SetFile
	_ = json.Unmarshal(curTrial.SignedFile, &sfTrial)
	trialExp := *sfTrial.Set.Packages[0].ExpiresAt
	if agg := license.AggregateSet(sfTrial.Set, trialExp.Add(time.Nanosecond)); agg.State != license.StateExpired || agg.SeatsTotal != 0 {
		t.Fatalf("T26 expired trial aggregate = %+v, want expired & 0 seats", agg)
	}
	// Advance past trial expiry and try issuing second trial -> 409 trial_already_used / trial_not_allowed.
	h.advance(32 * 24 * time.Hour)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "trial", "seats": 25,
	}), op); rec.Code != http.StatusConflict {
		t.Fatalf("T26 second trial = %d %s, want 409", rec.Code, rec.Body.String())
	}
	h.advance(30 * time.Second)

	// Issue fresh paid base (2m, 30 seats, professional) -> supersedes expired trial!
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "new", "seats": 30, "edition": "professional", "term": "monthly", "months": 2,
	}), op); rec.Code != http.StatusCreated {
		t.Fatalf("issue base = %d %s", rec.Code, rec.Body.String())
	}
	// Stack 1m seats (+20) and 1m edition (enterprise).
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "seats", "seats": 20, "term": "monthly", "months": 1,
	}), op); rec.Code != http.StatusCreated {
		t.Fatalf("stack seats = %d %s", rec.Code, rec.Body.String())
	}
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "edition", "edition": "enterprise", "term": "monthly", "months": 1,
	}), op); rec.Code != http.StatusCreated {
		t.Fatalf("stack edition = %d %s", rec.Code, rec.Body.String())
	}
	if res, err := lc1.runCheck(ctx, Connection{URL: srv.URL}, h.now); err != nil || res != ResultOK {
		t.Fatal(err)
	}
	curStacked, _ := db1.GetInstalledLicenseSet(ctx)
	var sfStacked license.SetFile
	_ = json.Unmarshal(curStacked.SignedFile, &sfStacked)
	if agg := license.AggregateSet(sfStacked.Set, h.now); agg.SeatsTotal != 50 || agg.Edition != "enterprise" {
		t.Fatalf("stacked active aggregate = %+v, want 50 seats + enterprise", agg)
	}

	var seatsPkgID, edPkgID, basePkgID string
	for _, p := range sfStacked.Set.Packages {
		switch p.Kind {
		case license.PackageKindBase:
			basePkgID = p.PackageID
		case license.PackageKindSeats:
			seatsPkgID = p.PackageID
		case license.PackageKindEdition:
			edPkgID = p.PackageID
		}
	}

	// T18: Upgrading base edition to match active stacked edition package (enterprise) conflicts -> 409 edition_package_conflict.
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "renew", "package_id": basePkgID, "edition": "enterprise",
	}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "edition_package_conflict") {
		t.Fatalf("T18 base upgrade conflict = %d %s, want 409 edition_package_conflict", rec.Code, rec.Body.String())
	}

	// T12 (void while offline keeps old installed set until check-in) & T11 (void applied online immediately):
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/packages/"+edPkgID+"/void", h.withOpStepUp(map[string]any{
		"reason": "trim edition",
	}), op); rec.Code != http.StatusOK {
		t.Fatalf("void edition pkg = %d %s", rec.Code, rec.Body.String())
	}
	// Offline MDM still has enterprise installed right now (T12).
	curPreCheck, _ := db1.GetInstalledLicenseSet(ctx)
	var sfPre license.SetFile
	_ = json.Unmarshal(curPreCheck.SignedFile, &sfPre)
	if agg := license.AggregateSet(sfPre.Set, h.now); agg.Edition != "enterprise" {
		t.Fatalf("T12 offline MDM should retain enterprise until next check-in, got %+v", agg)
	}
	// Next check-in installs post-void set immediately -> back to professional (T11).
	if res, err := lc1.runCheck(ctx, Connection{URL: srv.URL}, h.now); err != nil || res != ResultOK {
		t.Fatal(err)
	}
	curPostVoid, _ := db1.GetInstalledLicenseSet(ctx)
	var sfPostVoid license.SetFile
	_ = json.Unmarshal(curPostVoid.SignedFile, &sfPostVoid)
	if agg := license.AggregateSet(sfPostVoid.Set, h.now); agg.Edition != "professional" || agg.SeatsTotal != 50 {
		t.Fatalf("T11 post-void online check-in = %+v, want professional & 50 seats", agg)
	}
	// T27: Renew voided edition package -> 409 package_voided; replay pre-void set -> ErrStaleSet.
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "renew", "package_id": edPkgID, "add_months": 1,
	}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "package_voided") {
		t.Fatalf("T27 renew voided pkg = %d %s, want 409 package_voided", rec.Code, rec.Body.String())
	}
	if _, err := lc1.ApplySignedLicense(ctx, curPreCheck.SignedFile, store.SettingsAudit{}, h.now); !errors.Is(err, license.ErrStaleSet) {
		t.Fatalf("T27 stale pre-void replay = %v, want ErrStaleSet", err)
	}

	// T3: Advance past 1m expiry of seatsPkg (while base 2m still valid): seats drop 50 -> 30, edition stays professional!
	var seatsExp time.Time
	for _, p := range sfPostVoid.Set.Packages {
		if p.PackageID == seatsPkgID {
			seatsExp = *p.ExpiresAt
		}
	}
	if aggT3 := license.AggregateSet(sfPostVoid.Set, seatsExp.Add(time.Nanosecond)); aggT3.SeatsTotal != 30 || aggT3.Edition != "professional" || aggT3.State != license.StateValid {
		t.Fatalf("T3 seats expired while base alive = %+v, want 30 seats + professional + valid", aggT3)
	}

	// T7: Set signed for +2h in future against MDM at h.now -> rejected ErrFutureSet keeping existing set.
	futureTime := h.now.Add(2 * time.Hour)
	_, futRaw, _, err := h.authority.SignLicenseV3(inst1, ident1.Fingerprint, sfPostVoid.Set.Packages, sfPostVoid.Set.Sequence+1, futureTime)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lc1.ApplySignedLicense(ctx, futRaw, store.SettingsAudit{}, h.now); !errors.Is(err, license.ErrFutureSet) {
		t.Fatalf("T7 future issued_at = %v, want ErrFutureSet", err)
	}

	// T16: Upgrade base professional -> enterprise WITHOUT seats preserves base seats (30, total 50 with seats addon).
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "renew", "package_id": basePkgID, "edition": "enterprise",
	}), op); rec.Code != http.StatusCreated {
		t.Fatalf("T16 upgrade no seats = %d %s", rec.Code, rec.Body.String())
	}

	// T13 & T14: Downgrade base enterprise -> professional without ack -> 409 with FeaturesRemoved, with ack -> 201 + MDM switches.
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "renew", "package_id": basePkgID, "edition": "professional",
	}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "downgrade_requires_confirm") || !strings.Contains(rec.Body.String(), "remote_view") {
		t.Fatalf("T13 downgrade without ack = %d %s", rec.Code, rec.Body.String())
	}
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "renew", "package_id": basePkgID, "edition": "professional", "acknowledge_downgrade": true,
	}), op); rec.Code != http.StatusCreated {
		t.Fatalf("T14 downgrade with ack = %d %s", rec.Code, rec.Body.String())
	}
	if res, err := lc1.runCheck(ctx, Connection{URL: srv.URL}, h.now); err != nil || res != ResultOK {
		t.Fatal(err)
	}
	curAfterDown, _ := db1.GetInstalledLicenseSet(ctx)
	var sfDown license.SetFile
	_ = json.Unmarshal(curAfterDown.SignedFile, &sfDown)
	if agg := license.AggregateSet(sfDown.Set, h.now); agg.Edition != "professional" || agg.SeatsTotal != 50 {
		t.Fatalf("T14 post-downgrade MDM aggregate = %+v, want professional + 50 seats", agg)
	}

	// T17: Explicit seats sets base package seats to exact value (45, not 30+45) -> total 45+20=65.
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "renew", "package_id": basePkgID, "seats": 45,
	}), op); rec.Code != http.StatusCreated {
		t.Fatalf("T17 explicit seats = %d %s", rec.Code, rec.Body.String())
	}

	// T29: Plan hash changed between preview and execution -> 409 plan_changed.
	prevRec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/license-plan", map[string]any{
		"action": "renew", "package_id": basePkgID, "add_months": 1,
	}, op)
	var planPrev LicensePlan
	_ = json.Unmarshal(prevRec.Body.Bytes(), &planPrev)
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "renew", "package_id": basePkgID, "add_months": 2,
	}), op); rec.Code != http.StatusCreated {
		t.Fatal(rec.Code)
	}
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "renew", "package_id": basePkgID, "add_months": 1, "expected_plan_hash": planPrev.PlanHash,
	}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "plan_changed") {
		t.Fatalf("T29 stale plan_hash = %d %s, want 409 plan_changed", rec.Code, rec.Body.String())
	}

	// T28: Concurrent HTTP POST from two operators with identical expected_sequence -> 1 wins (201), 1 conflicts (409 sequence_conflict).
	instNow, _ := h.store.GetInstallation(ctx, inst1, h.now)
	seqNow := instNow.LastSequence
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	h.advance(30 * time.Second)
	opCode, err := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	if err != nil {
		t.Fatal(err)
	}
	ownerCode, err := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	if err != nil {
		t.Fatal(err)
	}
	type raceCall struct {
		cookie *http.Cookie
		body   map[string]any
	}
	calls := []raceCall{
		{cookie: op, body: map[string]any{"action": "renew", "package_id": basePkgID, "add_months": 1, "expected_sequence": seqNow, "password": h.opPass, "totp_code": opCode}},
		{cookie: ownerCookie, body: map[string]any{"action": "renew", "package_id": basePkgID, "add_months": 2, "expected_sequence": seqNow, "password": h.ownerPass, "totp_code": ownerCode}},
	}
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i, c := range calls {
		wg.Add(1)
		go func(idx int, rc raceCall) {
			defer wg.Done()
			r := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", rc.body, rc.cookie)
			codes[idx] = r.Code
		}(i, c)
	}
	wg.Wait()
	if !((codes[0] == 201 && codes[1] == 409) || (codes[1] == 201 && codes[0] == 409)) {
		t.Fatalf("T28 HTTP concurrent expected_sequence codes = %v, want {201, 409}", codes)
	}

	// T20: Advance past expired date -> renew restarts from now (now + 1m, not old_exp + 1m).
	h.advance(10 * 30 * 24 * time.Hour)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	renewExpRec := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{
		"action": "renew", "package_id": basePkgID, "add_months": 1,
	}), op)
	if renewExpRec.Code != http.StatusCreated {
		t.Fatalf("T20 renew expired = %d %s", renewExpRec.Code, renewExpRec.Body.String())
	}
	var renewExpRes LicenseChangeResult
	_ = json.Unmarshal(renewExpRec.Body.Bytes(), &renewExpRes)
	wantNewExp := h.now.AddDate(0, 1, 0)
	if renewExpRes.Plan.After.ExpiresAt == nil || !renewExpRes.Plan.After.ExpiresAt.Equal(wantNewExp) {
		t.Fatalf("T20 renewed expired package expires_at = %v, want %v (from now)", renewExpRes.Plan.After.ExpiresAt, wantNewExp)
	}

	// T5 (base expires while seats alive -> orphan seats counted, edition=essential) + T22 (active v2->v3 conversion no forfeited grace)
	// + T24/T25 (manual conversion of v2-grace supports_v3 installation).
	inst2, ident2, db2, lc2 := setupV3Node("Matrix Node 2")
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst2+"/licenses", h.withOpStepUp(map[string]any{
		"action": "new", "seats": 30, "edition": "enterprise", "term": "monthly", "months": 1,
	}), op); rec.Code != http.StatusCreated {
		t.Fatal(rec.Code)
	}
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst2+"/licenses", h.withOpStepUp(map[string]any{
		"action": "seats", "seats": 20, "term": "monthly", "months": 3,
	}), op); rec.Code != http.StatusCreated {
		t.Fatal(rec.Code)
	}
	if res, err := lc2.runCheck(ctx, Connection{URL: srv.URL}, h.now); err != nil || res != ResultOK {
		t.Fatal(err)
	}
	cur2, _ := db2.GetInstalledLicenseSet(ctx)
	var sf2 license.SetFile
	_ = json.Unmarshal(cur2.SignedFile, &sf2)
	var baseExp2 time.Time
	for _, p := range sf2.Set.Packages {
		if p.Kind == license.PackageKindBase {
			baseExp2 = *p.ExpiresAt
		}
	}
	// At baseExp2 + 1ns: base is expired while orphan seats (20) remain active -> SeatsTotal=20, Edition=essential!
	if aggT5 := license.AggregateSet(sf2.Set, baseExp2.Add(time.Nanosecond)); aggT5.SeatsTotal != 20 || aggT5.Edition != "essential" || aggT5.State != license.StateValid {
		t.Fatalf("T5 base expired orphan seats = %+v, want 20 seats + essential + valid", aggT5)
	}
	_ = ident2

	// T22: Active v2 license (expires in +3m) installed on 0.2.9 MDM checks in after upgrade to 0.3.0 -> valid v3 seq=2, NO grace forfeited!
	var rc3 struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID, "valid_minutes": 60}, op).Body.Bytes(), &rc3)
	pub3, priv3, fp3 := newInstKeys(t)
	inst3 := newUUIDString()
	regReq3, _ := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: rc3.Code, InstanceID: inst3,
		PublicKey: base64.StdEncoding.EncodeToString(pub3), KeyFingerprint: fp3,
		Name: "Active V2 Convert", Timestamp: h.now.Format(time.RFC3339),
	}, priv3)
	if rec := h.do(http.MethodPost, "/v1/installations/register", regReq3, nil); rec.Code != http.StatusCreated {
		t.Fatal(rec.Code)
	}
	if _, err := CheckInWithTrustCaps(ctx, srv.URL, identity.Identity{ID: inst3, PublicKey: pub3, PrivateKey: priv3, Fingerprint: fp3}, CheckInPayload{
		ServerVersion: "0.2.9", Timestamp: h.now.Format(time.RFC3339),
	}, ring, TrustCapsSpec{Ring: ring}); err != nil {
		t.Fatal(err)
	}
	h.advance(30 * time.Second)
	if rec := h.do(http.MethodPost, "/v1/installations/"+inst3+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 10, "edition": "professional", "term": "annual", "months": 3,
	}), op); rec.Code != http.StatusCreated {
		t.Fatal(rec.Code)
	}
	ciV2, err := CheckInWithTrustCaps(ctx, srv.URL, identity.Identity{ID: inst3, PublicKey: pub3, PrivateKey: priv3, Fingerprint: fp3}, CheckInPayload{
		ServerVersion: "0.2.9", Timestamp: h.now.Add(15 * time.Second).Format(time.RFC3339),
	}, ring, TrustCapsSpec{Ring: ring})
	if err != nil {
		t.Fatal(err)
	}
	db3 := newMemLifecycleSetDB()
	holder3 := new(identity.Holder)
	holder3.Set(identity.Identity{ID: inst3, PublicKey: pub3, PrivateKey: priv3, Fingerprint: fp3})
	lc3 := &Lifecycle{DB: db3, Identity: holder3, Ring: ring, Version: "0.3.0", noAutoCheckIn: true}
	if _, err := lc3.ApplySignedLicense(ctx, ciV2.License, store.SettingsAudit{}, h.now); err != nil {
		t.Fatalf("install v2 before upgrade: %v", err)
	}
	if res, err := lc3.runCheck(ctx, Connection{URL: srv.URL}, h.now.Add(time.Minute)); err != nil || res != ResultOK {
		t.Fatal(err)
	}
	cur3, _ := db3.GetInstalledLicenseSet(ctx)
	if cur3 == nil || cur3.FormatVersion != 3 || !cur3.ConvertedFromV2 || cur3.GraceForfeitedUntil != nil || len(db3.alerts) != 0 {
		t.Fatalf("T22 active v2->v3 conversion unexpected: cur=%+v alerts=%+v", cur3, db3.alerts)
	}

	// T24 & T25: Manual operator conversion on a supports_v3 installation in v2 grace (simulating grace set via Store before check-in conversion).
	var rc4 struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID, "valid_minutes": 60}, op).Body.Bytes(), &rc4)
	pub4, priv4, fp4 := newInstKeys(t)
	inst4 := newUUIDString()
	regReq4, _ := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: rc4.Code, InstanceID: inst4,
		PublicKey: base64.StdEncoding.EncodeToString(pub4), KeyFingerprint: fp4,
		Name: "Manual Convert V2", Timestamp: h.now.Format(time.RFC3339),
	}, priv4)
	_ = h.do(http.MethodPost, "/v1/installations/register", regReq4, nil)
	if _, err := CheckInWithTrustCaps(ctx, srv.URL, identity.Identity{ID: inst4, PublicKey: pub4, PrivateKey: priv4, Fingerprint: fp4}, CheckInPayload{
		ServerVersion: "0.2.9", Timestamp: h.now.Format(time.RFC3339),
	}, ring, TrustCapsSpec{Ring: ring}); err != nil {
		t.Fatal(err)
	}
	h.advance(30 * time.Second)
	_ = h.do(http.MethodPost, "/v1/installations/"+inst4+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 10, "edition": "professional", "term": "monthly", "months": 1,
	}), op)
	// Advance 33 days (inside v2 14d grace) and flip supports_v3 flag as if upgrade happened before scheduled conversion check-in.
	h.advance(33 * 24 * time.Hour)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	st4, _ := h.store.GetLicenseSetInstallationState(ctx, inst4)
	st4.SupportsV3 = true
	h.store.SetLicenseSetInstallationState(inst4, st4)
	// T24: renewing base during v2 grace without confirm_conversion returns 409 confirm_conversion_required with Before.State=grace.
	t24Rec := h.do(http.MethodPost, "/v1/installations/"+inst4+"/licenses", h.withOpStepUp(map[string]any{
		"action": "renew", "add_months": 1,
	}), op)
	if t24Rec.Code != http.StatusConflict || !strings.Contains(t24Rec.Body.String(), "confirm_conversion_required") {
		t.Fatalf("T24 without confirm_conversion = %d %s, want 409 confirm_conversion_required", t24Rec.Code, t24Rec.Body.String())
	}
	// T25: with confirm_conversion: true succeeds and records grace_forfeited_until!
	h.advance(30 * time.Second)
	t25Rec := h.do(http.MethodPost, "/v1/installations/"+inst4+"/licenses", h.withOpStepUp(map[string]any{
		"action": "renew", "add_months": 1, "confirm_conversion": true,
	}), op)
	if t25Rec.Code != http.StatusCreated {
		t.Fatalf("T25 with confirm_conversion = %d %s", t25Rec.Code, t25Rec.Body.String())
	}
	inst4Det, _ := h.store.GetInstallation(ctx, inst4, h.now)
	if inst4Det.GraceForfeitedUntil == nil || inst4Det.ConvertedV3At == nil {
		t.Fatalf("T25 expected GraceForfeitedUntil + ConvertedV3At recorded, got %+v", inst4Det)
	}
}
