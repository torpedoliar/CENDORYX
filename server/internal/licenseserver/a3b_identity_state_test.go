package licenseserver

import (
	"context"
	"crypto/ed25519"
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
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

func newTestHarnessWithStore(t *testing.T, st Store) *testHarness {
	t.Helper()
	now := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	box := testBox(t)
	ctx := context.Background()
	authMgr, err := LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	h := &testHarness{
		t:           t,
		store:       nil,
		box:         box,
		authority:   authMgr,
		now:         now,
		ownerEmail:  "owner-a3b@vendor.example",
		ownerPass:   "owner-secret-password-1",
		opEmail:     "ops-a3b@vendor.example",
		opPass:      "operator-secret-password-1",
		viewerEmail: "viewer-a3b@vendor.example",
		viewerPass:  "viewer-secret-password-1",
	}
	seedOp := func(name, email, pass, role string) string {
		hash, err := auth.HashPassword(pass)
		if err != nil {
			t.Fatal(err)
		}
		secret, err := auth.NewTOTPSecret()
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := box.Seal([]byte(secret), "operator_totp:"+email)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateOperator(ctx, OperatorCreate{
			Email: email, DisplayName: name, Role: role, PasswordHash: hash, TOTPSecretSealed: sealed,
		}, now); err != nil {
			t.Fatal(err)
		}
		return secret
	}
	h.ownerTOTP = seedOp("Owner", h.ownerEmail, h.ownerPass, RoleOwner)
	h.opTOTP = seedOp("Operator", h.opEmail, h.opPass, RoleOperator)
	h.viewerTOTP = seedOp("Viewer", h.viewerEmail, h.viewerPass, RoleViewer)
	h.handler = NewHandler(Options{
		Store:        st,
		Authority:    authMgr,
		Box:          box,
		SessionTTL:   8 * time.Hour,
		LoginPolicy:  auth.DefaultLoginPolicy,
		LoginLimiter: ratelimit.New(100, 300),
		Now: func() time.Time {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.now
		},
	})
	return h
}

func runStoreParityRedeemRejectsWrongCustomerAndKeyMismatch(t *testing.T, st Store, h *testHarness) {
	t.Helper()
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	createCust := func(name string) Customer {
		rec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": name}, op)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create customer %s = %d %s", name, rec.Code, rec.Body.String())
		}
		var c Customer
		_ = json.Unmarshal(rec.Body.Bytes(), &c)
		return c
	}
	createCode := func(custID string) string {
		rec := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
			"customer_id": custID, "seats": 25, "edition": "professional", "term": "annual", "duration_months": 12, "valid_hours": 24,
		}, op)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create code = %d %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.Code
	}

	custA := createCust("Customer A")
	custB := createCust("Customer B")
	codeA1 := createCode(custA.ID)
	codeA2 := createCode(custA.ID)
	codeA3 := createCode(custA.ID)
	codeB := createCode(custB.ID)

	instID := newUUIDString()
	pubA, privA, fpA := newInstKeys(t)
	actA, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: codeA1, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pubA), KeyFingerprint: fpA,
		Name: "Site A", Platform: "linux", Timestamp: h.now.Format(time.RFC3339),
	}, privA)
	if rec := h.do(http.MethodPost, "/v1/installations/activate", actA, nil); rec.Code != http.StatusCreated {
		t.Fatalf("initial activate = %d %s", rec.Code, rec.Body.String())
	}

	// Wrong customer code must be rejected with 409 customer_mismatch and leave codeB unused.
	actWrongCust, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: codeB, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pubA), KeyFingerprint: fpA,
		Timestamp: h.now.Format(time.RFC3339),
	}, privA)
	recWrongCust := h.do(http.MethodPost, "/v1/installations/activate", actWrongCust, nil)
	if recWrongCust.Code != http.StatusConflict || !strings.Contains(recWrongCust.Body.String(), "customer_mismatch") {
		t.Fatalf("wrong customer activate = %d %s, want 409 customer_mismatch", recWrongCust.Code, recWrongCust.Body.String())
	}

	// Same customer but different key must be rejected with 409 key_mismatch and leave codeA2 unused.
	pubOther, privOther, fpOther := newInstKeys(t)
	actWrongKey, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: codeA2, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pubOther), KeyFingerprint: fpOther,
		Timestamp: h.now.Format(time.RFC3339),
	}, privOther)
	recWrongKey := h.do(http.MethodPost, "/v1/installations/activate", actWrongKey, nil)
	if recWrongKey.Code != http.StatusConflict || !strings.Contains(recWrongKey.Body.String(), "key_mismatch") {
		t.Fatalf("wrong key activate = %d %s, want 409 key_mismatch", recWrongKey.Code, recWrongKey.Body.String())
	}

	// Verify installation remains bound to custA + fpA and rejected codes remain unconsumed.
	inst, err := st.GetInstallation(ctx, instID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if inst.CustomerID != custA.ID || !strings.EqualFold(inst.KeyFingerprint, fpA) || inst.DuplicateWarning {
		t.Fatalf("installation mutated after rejected activations: %+v", inst)
	}
	codes, err := st.ListActivationCodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, ac := range codes {
		if (ac.CodePrefix == codeB[:9] || ac.CodePrefix == codeA2[:9]) && ac.UsedAt != nil {
			t.Fatalf("rejected activation code was consumed: %+v", ac)
		}
	}

	// N-1 compatibility: re-activating with same customer AND same key succeeds.
	actSame, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: codeA3, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pubA), KeyFingerprint: fpA,
		Name: "Site A Renewed", Timestamp: h.now.Format(time.RFC3339),
	}, privA)
	if rec := h.do(http.MethodPost, "/v1/installations/activate", actSame, nil); rec.Code != http.StatusCreated {
		t.Fatalf("same customer+key reactivate = %d %s, want 201", rec.Code, rec.Body.String())
	}
}

func runStoreParityConcurrentRedeem(t *testing.T, st Store, h *testHarness) {
	t.Helper()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	custRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Concurrent Cust"}, op)
	var cust Customer
	_ = json.Unmarshal(custRec.Body.Bytes(), &cust)
	codeRec := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": cust.ID, "seats": 10, "edition": "essential", "term": "monthly", "duration_months": 1, "valid_hours": 24,
	}, op)
	var codeOut struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(codeRec.Body.Bytes(), &codeOut)

	instID := newUUIDString()
	pub, priv, fp := newInstKeys(t)
	actReq, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: codeOut.Code, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)

	var wg sync.WaitGroup
	results := make(chan int, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := h.do(http.MethodPost, "/v1/installations/activate", actReq, nil)
			results <- rec.Code
		}()
	}
	wg.Wait()
	close(results)

	createdCount, conflictCount := 0, 0
	for code := range results {
		switch code {
		case http.StatusCreated:
			createdCount++
		case http.StatusConflict:
			conflictCount++
		default:
			t.Fatalf("unexpected concurrent status %d", code)
		}
	}
	if createdCount != 1 || conflictCount != 1 {
		t.Fatalf("concurrent redeem counts = created:%d conflict:%d, want 1/1", createdCount, conflictCount)
	}

	// Concurrent redeem of two different customer codes targeting the SAME new instance_id:
	// at most one succeeds and the winner's customer+key remains immutable.
	cust2Rec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Concurrent Cust 2"}, op)
	var cust2 Customer
	_ = json.Unmarshal(cust2Rec.Body.Bytes(), &cust2)
	makeCode := func(cid string) string {
		r := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
			"customer_id": cid, "seats": 10, "edition": "essential", "term": "monthly", "duration_months": 1, "valid_hours": 24,
		}, op)
		var out struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(r.Body.Bytes(), &out)
		return out.Code
	}
	c1 := makeCode(cust.ID)
	c2 := makeCode(cust2.ID)
	sharedInst := newUUIDString()
	p1, k1, f1 := newInstKeys(t)
	p2, k2, f2 := newInstKeys(t)
	req1, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: c1, InstanceID: sharedInst, PublicKey: base64.StdEncoding.EncodeToString(p1), KeyFingerprint: f1, Timestamp: h.now.Format(time.RFC3339),
	}, k1)
	req2, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: c2, InstanceID: sharedInst, PublicKey: base64.StdEncoding.EncodeToString(p2), KeyFingerprint: f2, Timestamp: h.now.Format(time.RFC3339),
	}, k2)
	var wg2 sync.WaitGroup
	res2 := make(chan int, 2)
	for _, r := range []ActivationRequest{req1, req2} {
		wg2.Add(1)
		go func(ar ActivationRequest) {
			defer wg2.Done()
			res2 <- h.do(http.MethodPost, "/v1/installations/activate", ar, nil).Code
		}(r)
	}
	wg2.Wait()
	close(res2)
	ok2, conf2 := 0, 0
	for code := range res2 {
		if code == http.StatusCreated {
			ok2++
		} else if code == http.StatusConflict {
			conf2++
		} else {
			t.Fatalf("unexpected concurrent same-instance status %d", code)
		}
	}
	if ok2 != 1 || conf2 != 1 {
		t.Fatalf("concurrent same-instance counts = ok:%d conflict:%d, want 1/1", ok2, conf2)
	}
}

func runStoreParityUnauthenticatedCheckInAndCoalesce(t *testing.T, st Store, h *testHarness) {
	t.Helper()
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	custRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "AuthFirst Cust"}, op)
	var cust Customer
	_ = json.Unmarshal(custRec.Body.Bytes(), &cust)
	codeRec := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": cust.ID, "seats": 10, "edition": "professional", "term": "monthly", "duration_months": 1, "valid_hours": 24,
	}, op)
	var codeOut struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(codeRec.Body.Bytes(), &codeOut)

	instID := newUUIDString()
	pub, priv, fp := newInstKeys(t)
	actReq, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: codeOut.Code, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/activate", actReq, nil); rec.Code != http.StatusCreated {
		t.Fatalf("activate = %d %s", rec.Code, rec.Body.String())
	}

	audBefore, err := st.ListAudit(ctx, 200)
	if err != nil {
		t.Fatal(err)
	}

	// Wrong fingerprint check-in -> 401, no mutation, no audit.
	_, roguePriv, rogueFP := newInstKeys(t)
	badFP, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: rogueFP, DeviceCount: 99, Timestamp: h.now.Format(time.RFC3339),
	}, roguePriv)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", badFP, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong fp checkin = %d, want 401", rec.Code)
	}

	// Matching fingerprint with invalid signature -> 401, no mutation, no audit.
	badSig, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, DeviceCount: 99, Timestamp: h.now.Format(time.RFC3339),
	}, roguePriv)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", badSig, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad sig checkin = %d, want 401", rec.Code)
	}

	instAfter, err := st.GetInstallation(ctx, instID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if instAfter.DuplicateWarning || instAfter.DeviceCount != 0 || instAfter.LastCheckinAt != nil {
		t.Fatalf("unauthenticated check-in mutated installation: %+v", instAfter)
	}
	audAfter, err := st.ListAudit(ctx, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(audAfter) != len(audBefore) {
		t.Fatalf("audit rows grew from %d to %d on unauthenticated check-in", len(audBefore), len(audAfter))
	}

	// Rapid IP change coalescing: 1st rapid IP flip audits once; 2nd within 1h coalesces; >= 1h audits again.
	countDupAudits := func() int {
		entries, err := st.ListAudit(ctx, 200)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range entries {
			if e.Action == "installation.duplicate_identity" && e.TargetID == instID {
				n++
			}
		}
		return n
	}
	if _, err := st.RecordCheckIn(ctx, CheckInPayload{InstanceID: instID, KeyFingerprint: fp}, "203.0.113.10", h.now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordCheckIn(ctx, CheckInPayload{InstanceID: instID, KeyFingerprint: fp}, "203.0.113.20", h.now.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := countDupAudits(); got != 1 {
		t.Fatalf("dup audits after 1st rapid IP flip = %d, want 1", got)
	}
	if _, err := st.RecordCheckIn(ctx, CheckInPayload{InstanceID: instID, KeyFingerprint: fp}, "203.0.113.30", h.now.Add(20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := countDupAudits(); got != 1 {
		t.Fatalf("dup audits within 1h coalesce window = %d, want 1", got)
	}
	h.advance(65 * time.Minute)
	if _, err := st.RecordCheckIn(ctx, CheckInPayload{InstanceID: instID, KeyFingerprint: fp}, "203.0.113.30", h.now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordCheckIn(ctx, CheckInPayload{InstanceID: instID, KeyFingerprint: fp}, "203.0.113.40", h.now.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := countDupAudits(); got != 2 {
		t.Fatalf("dup audits after >=1h window = %d, want 2", got)
	}
}

func runStoreParityAuthoritativeLicenseState(t *testing.T, st Store, h *testHarness) {
	t.Helper()
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	custRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "State Cust"}, op)
	var cust Customer
	_ = json.Unmarshal(custRec.Body.Bytes(), &cust)
	codeRec := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": cust.ID, "seats": 10, "edition": "enterprise", "term": "monthly", "duration_months": 1, "valid_hours": 24,
	}, op)
	var codeOut struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(codeRec.Body.Bytes(), &codeOut)

	instID := newUUIDString()
	pub, priv, fp := newInstKeys(t)
	actReq, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: codeOut.Code, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	actRec := h.do(http.MethodPost, "/v1/installations/activate", actReq, nil)
	if actRec.Code != http.StatusCreated {
		t.Fatalf("activate = %d %s", actRec.Code, actRec.Body.String())
	}
	var actResp struct {
		IssuedLicense IssuedLicense `json:"issued_license"`
	}
	_ = json.Unmarshal(actRec.Body.Bytes(), &actResp)
	firstLicID := actResp.IssuedLicense.ID

	// Check-in claiming "licensed" while license is valid -> authoritative "valid".
	ci1, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, LicenseState: "licensed", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", ci1, nil); rec.Code != http.StatusOK {
		t.Fatalf("checkin1 = %d %s", rec.Code, rec.Body.String())
	}
	inst, _ := st.GetInstallation(ctx, instID, h.now)
	if inst.LicenseState != "valid" {
		t.Fatalf("license_state = %q, want valid", inst.LicenseState)
	}

	// Advance into 14-day grace period (monthly = 1 month = 30 days in Nov -> Dec 23 + 2d).
	h.advance(32 * 24 * time.Hour)
	ciGrace, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, LicenseState: "valid", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", ciGrace, nil); rec.Code != http.StatusOK {
		t.Fatalf("checkin grace = %d %s", rec.Code, rec.Body.String())
	}
	inst, _ = st.GetInstallation(ctx, instID, h.now)
	if inst.LicenseState != "grace" {
		t.Fatalf("license_state during grace = %q, want grace", inst.LicenseState)
	}

	// Advance beyond 14-day grace -> expired.
	h.advance(15 * 24 * time.Hour)
	ciExp, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, LicenseState: "valid", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", ciExp, nil); rec.Code != http.StatusOK {
		t.Fatalf("checkin expired = %d %s", rec.Code, rec.Body.String())
	}
	inst, _ = st.GetInstallation(ctx, instID, h.now)
	if inst.LicenseState != "expired" {
		t.Fatalf("license_state after grace = %q, want expired", inst.LicenseState)
	}

	// Issue a newer valid license; revoking the older superseded license must NOT mark installation revoked.
	// Re-authenticate operator since simulated time advanced beyond the 8h session TTL.
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	issRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 20, "edition": "enterprise", "term": "annual", "months": 12,
	}), op)
	if issRec.Code != http.StatusCreated {
		t.Fatalf("issue second license = %d %s", issRec.Code, issRec.Body.String())
	}
	var secondLic IssuedLicense
	_ = json.Unmarshal(issRec.Body.Bytes(), &secondLic)

	h.advance(30 * time.Second)
	totpOld, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	if rec := h.do(http.MethodPost, "/v1/licenses/"+firstLicID+"/revoke", map[string]any{"reason": "cleanup old", "password": h.opPass, "totp_code": totpOld}, op); rec.Code != http.StatusOK {
		t.Fatalf("revoke old license = %d %s", rec.Code, rec.Body.String())
	}
	inst, _ = st.GetInstallation(ctx, instID, h.now)
	if inst.LicenseState != "valid" {
		t.Fatalf("revoking older license clobbered state = %q, want valid", inst.LicenseState)
	}

	// Revoke latest license; check-in claiming "licensed" still keeps "revoked" and returns revoked=true.
	h.advance(30 * time.Second)
	totpLatest, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	if rec := h.do(http.MethodPost, "/v1/licenses/"+secondLic.ID+"/revoke", map[string]any{"reason": "nonpayment", "password": h.opPass, "totp_code": totpLatest}, op); rec.Code != http.StatusOK {
		t.Fatalf("revoke latest license = %d %s", rec.Code, rec.Body.String())
	}
	ciRev, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, LicenseState: "licensed", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	revRespRec := h.do(http.MethodPost, "/v1/installations/checkin", ciRev, nil)
	if revRespRec.Code != http.StatusOK {
		t.Fatalf("checkin after revoke = %d %s", revRespRec.Code, revRespRec.Body.String())
	}
	var ciResp CheckInResponse
	_ = json.Unmarshal(revRespRec.Body.Bytes(), &ciResp)
	if !ciResp.Revoked {
		t.Fatalf("expected CheckInResponse.Revoked=true, got %+v", ciResp)
	}
	inst, _ = st.GetInstallation(ctx, instID, h.now)
	if inst.LicenseState != "revoked" {
		t.Fatalf("license_state after revoke+checkin = %q, want revoked", inst.LicenseState)
	}
}

func runStoreParityInactiveCustomerAndRekey(t *testing.T, st Store, h *testHarness) {
	t.Helper()
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	owner := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)

	c1Rec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Active Co"}, op)
	var c1 Customer
	_ = json.Unmarshal(c1Rec.Body.Bytes(), &c1)
	c2Rec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Target Co"}, op)
	var c2 Customer
	_ = json.Unmarshal(c2Rec.Body.Bytes(), &c2)

	// Create activation code while active, then sign an offline license for verification test.
	codeRec := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": c1.ID, "seats": 15, "edition": "professional", "term": "annual", "duration_months": 12, "valid_hours": 24,
	}, op)
	var codeOut struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(codeRec.Body.Bytes(), &codeOut)

	instID := newUUIDString()
	pub1, priv1, fp1 := newInstKeys(t)
	offReq1, _ := ExportOfflineRequest(identity.Identity{ID: instID, PublicKey: pub1, PrivateKey: priv1, Fingerprint: fp1}, "0.2.0", h.now)
	offSign1 := h.do(http.MethodPost, "/v1/offline/sign", h.withOpStepUp(map[string]any{
		"customer_id": c1.ID, "seats": 20, "edition": "enterprise", "term": "annual", "months": 12, "request": offReq1,
	}), op)
	if offSign1.Code != http.StatusCreated {
		t.Fatalf("initial offline sign = %d %s", offSign1.Code, offSign1.Body.String())
	}
	var offResp struct {
		License json.RawMessage `json:"license"`
	}
	_ = json.Unmarshal(offSign1.Body.Bytes(), &offResp)

	// Deactivate c1.
	inactive := false
	if rec := h.do(http.MethodPatch, "/v1/customers/"+c1.ID, CustomerInput{Active: &inactive}, op); rec.Code != http.StatusOK {
		t.Fatalf("deactivate customer = %d %s", rec.Code, rec.Body.String())
	}

	// Inactive customer rejected across all issuance/activation paths.
	if rec := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": c1.ID, "seats": 10, "edition": "essential", "term": "monthly", "duration_months": 1, "valid_hours": 24,
	}, op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "customer_inactive") {
		t.Fatalf("create code inactive = %d %s, want 409 customer_inactive", rec.Code, rec.Body.String())
	}
	actInactive, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: codeOut.Code, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pub1), KeyFingerprint: fp1,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv1)
	if rec := h.do(http.MethodPost, "/v1/installations/activate", actInactive, nil); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "customer_inactive") {
		t.Fatalf("activate inactive = %d %s, want 403 customer_inactive", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 30, "edition": "enterprise", "term": "monthly", "months": 1,
	}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "customer_inactive") {
		t.Fatalf("manual issue inactive = %d %s, want 409 customer_inactive", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodPost, "/v1/offline/sign", h.withOpStepUp(map[string]any{
		"customer_id": c1.ID, "seats": 20, "edition": "enterprise", "term": "annual", "months": 12, "request": offReq1,
	}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "customer_inactive") {
		t.Fatalf("offline sign inactive = %d %s, want 409 customer_inactive", rec.Code, rec.Body.String())
	}
	// Existing offline license remains verifiable until expiry even after customer deactivation.
	if _, err := license.VerifyForInstallation(offResp.License, h.authority.KeyRing(), instID, fp1); err != nil {
		t.Fatalf("previously issued offline license failed verify: %v", err)
	}

	// Rekey flow: operator rejected (403); owner without TOTP/password rejected (401); owner with step-up succeeds.
	pub2, priv2, fp2 := newInstKeys(t)
	offReq2, _ := ExportOfflineRequest(identity.Identity{ID: instID, PublicKey: pub2, PrivateKey: priv2, Fingerprint: fp2}, "0.3.0", h.now)

	// Offline sign to different key/customer is ALWAYS rejected with 409 rekey_required (even with confirm_rekey).
	if rec := h.do(http.MethodPost, "/v1/offline/sign", h.withOpStepUp(map[string]any{
		"customer_id": c2.ID, "seats": 25, "edition": "enterprise", "term": "annual", "months": 12, "request": offReq2,
	}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "rekey_required") {
		t.Fatalf("offline sign without rekey = %d %s, want 409 rekey_required", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodPost, "/v1/offline/sign", h.withOpStepUp(map[string]any{
		"customer_id": c2.ID, "seats": 25, "edition": "enterprise", "term": "annual", "months": 12,
		"confirm_rekey": true, "rekey_reason": "Attempted offline bypass", "request": offReq2,
	}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "rekey_required") {
		t.Fatalf("offline sign with confirm_rekey = %d %s, want 409 rekey_required", rec.Code, rec.Body.String())
	}
	// Verify installation remains bound to c1 + fp1 and no rekey audit was emitted.
	instPreRekey, err := st.GetInstallation(ctx, instID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if instPreRekey.CustomerID != c1.ID || !strings.EqualFold(instPreRekey.KeyFingerprint, fp1) {
		t.Fatalf("offline sign mutated binding on 409: %+v", instPreRekey)
	}

	// Operator role cannot call /rekey.
	totpOp, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/rekey", map[string]any{
		"password": h.opPass, "totp_code": totpOp, "reason": "op attempt", "customer_id": c2.ID, "offline_request": offReq2,
	}, op); rec.Code != http.StatusForbidden {
		t.Fatalf("operator rekey = %d, want 403", rec.Code)
	}

	// Owner with wrong TOTP -> 401 and audit installation.rekey_denied.
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/rekey", map[string]any{
		"password": h.ownerPass, "totp_code": "000000", "reason": "bad totp", "customer_id": c2.ID, "offline_request": offReq2,
	}, owner); rec.Code != http.StatusUnauthorized {
		t.Fatalf("rekey bad totp = %d, want 401", rec.Code)
	}

	// Owner rekey into inactive c1 -> 409 customer_inactive.
	h.advance(30 * time.Second)
	totpOwner1, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/rekey", map[string]any{
		"password": h.ownerPass, "totp_code": totpOwner1, "reason": "inactive cust", "customer_id": c1.ID, "offline_request": offReq2,
	}, owner); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "customer_inactive") {
		t.Fatalf("rekey to inactive customer = %d %s, want 409 customer_inactive", rec.Code, rec.Body.String())
	}

	// Valid owner rekey with step-up into active c2 succeeds and updates identity.
	h.advance(30 * time.Second)
	totpOwner2, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	rekeyRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/rekey", map[string]any{
		"password": h.ownerPass, "totp_code": totpOwner2, "reason": "Motherboard replacement #441",
		"customer_id": c2.ID, "offline_request": offReq2,
	}, owner)
	if rekeyRec.Code != http.StatusOK {
		t.Fatalf("valid rekey = %d %s", rekeyRec.Code, rekeyRec.Body.String())
	}

	// Check-in with old key now fails (401), check-in with new key succeeds (200) and does NOT return old fp1 SignedFile.
	ciOld, _ := SignCheckIn(CheckInPayload{InstanceID: instID, KeyFingerprint: fp1, Timestamp: h.now.Format(time.RFC3339)}, priv1)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", ciOld, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old key checkin after rekey = %d, want 401", rec.Code)
	}
	ciNew, _ := SignCheckIn(CheckInPayload{InstanceID: instID, KeyFingerprint: fp2, Timestamp: h.now.Format(time.RFC3339)}, priv2)
	ciNewRec := h.do(http.MethodPost, "/v1/installations/checkin", ciNew, nil)
	if ciNewRec.Code != http.StatusOK {
		t.Fatalf("new key checkin after rekey = %d %s, want 200", ciNewRec.Code, ciNewRec.Body.String())
	}
	var ciNewResp CheckInResponse
	if err := json.Unmarshal(ciNewRec.Body.Bytes(), &ciNewResp); err != nil {
		t.Fatal(err)
	}
	if len(ciNewResp.License) != 0 || !ciNewResp.Revoked {
		t.Fatalf("expected post-rekey checkin before new license to omit old license and mark revoked=true, got %+v", ciNewResp)
	}

	// Flag duplicate_warning on instID, then perform same-binding offline sign (even with confirm_rekey=true):
	// it must succeed, keep binding unchanged, NEVER clear duplicate_warning, and emit NO installation.rekey audit.
	if err := st.FlagDuplicateIdentity(ctx, instID, "suspected clone", "198.51.100.9", h.now); err != nil {
		t.Fatal(err)
	}
	audBeforeSameOffline, err := st.ListAudit(ctx, 200)
	if err != nil {
		t.Fatal(err)
	}
	sameBindOffline := h.do(http.MethodPost, "/v1/offline/sign", h.withOpStepUp(map[string]any{
		"customer_id": c2.ID, "seats": 40, "edition": "enterprise", "term": "annual", "months": 12,
		"confirm_rekey": true, "rekey_reason": "should not rekey or clear warning", "request": offReq2,
	}), op)
	if sameBindOffline.Code != http.StatusCreated {
		t.Fatalf("same-binding offline sign = %d %s, want 201", sameBindOffline.Code, sameBindOffline.Body.String())
	}
	instAfterSameOffline, err := st.GetInstallation(ctx, instID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if !instAfterSameOffline.DuplicateWarning || instAfterSameOffline.DuplicateWarningReason != "suspected clone" || instAfterSameOffline.DuplicateWarningAt == nil {
		t.Fatalf("same-binding offline sign cleared duplicate_warning: %+v", instAfterSameOffline)
	}
	audAfterSameOffline, err := st.ListAudit(ctx, 200)
	if err != nil {
		t.Fatal(err)
	}
	rekeyCountBefore := 0
	for _, e := range audBeforeSameOffline {
		if e.Action == "installation.rekey" && e.TargetID == instID {
			rekeyCountBefore++
		}
	}
	rekeyCountAfter := 0
	for _, e := range audAfterSameOffline {
		if e.Action == "installation.rekey" && e.TargetID == instID {
			rekeyCountAfter++
		}
	}
	if rekeyCountBefore != 1 || rekeyCountAfter != 1 {
		t.Fatalf("expected exactly 1 installation.rekey audit before/after same-binding offline sign, got %d -> %d", rekeyCountBefore, rekeyCountAfter)
	}

	// Offline sign with confirm_rekey to a 3rd key still rejected (409 rekey_required).
	pub3, priv3, fp3 := newInstKeys(t)
	offReq3, _ := ExportOfflineRequest(identity.Identity{ID: instID, PublicKey: pub3, PrivateKey: priv3, Fingerprint: fp3}, "0.3.1", h.now)
	if rec := h.do(http.MethodPost, "/v1/offline/sign", h.withOpStepUp(map[string]any{
		"customer_id": c2.ID, "seats": 40, "edition": "enterprise", "term": "annual", "months": 12,
		"confirm_rekey": true, "rekey_reason": "Second hardware swap", "request": offReq3,
	}), op); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "rekey_required") {
		t.Fatalf("offline sign with confirm_rekey to new key = %d %s, want 409 rekey_required", rec.Code, rec.Body.String())
	}

	// Owner rekey via raw public_key + key_fingerprint (without offline_request) also succeeds.
	h.advance(30 * time.Second)
	totpOwner3, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	pub4, priv4, fp4 := newInstKeys(t)
	rawRekey := h.do(http.MethodPost, "/v1/installations/"+instID+"/rekey", map[string]any{
		"password": h.ownerPass, "totp_code": totpOwner3, "reason": "Manual key rotation",
		"public_key": base64.StdEncoding.EncodeToString(pub4), "key_fingerprint": fp4,
	}, owner)
	if rawRekey.Code != http.StatusOK {
		t.Fatalf("manual public_key rekey = %d %s", rawRekey.Code, rawRekey.Body.String())
	}

	// Re-activate unconsumed codeOut after reactivating c1 fails with customer_mismatch since inst moved to c2,
	// confirming immutable binding after rekey.
	activeTrue := true
	_, _ = st.UpdateCustomer(ctx, c1.ID, CustomerInput{Active: &activeTrue}, h.ownerEmail, h.ownerEmail, h.now)
	actAfterMove, _ := SignActivationRequest(ActivationPayload{
		ActivationCode: codeOut.Code, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pub4), KeyFingerprint: fp4,
		Timestamp: h.now.Format(time.RFC3339),
	}, priv4)
	if rec := h.do(http.MethodPost, "/v1/installations/activate", actAfterMove, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "customer_mismatch") {
		t.Fatalf("activate c1 code on inst moved to c2 = %d %s, want 409 customer_mismatch", rec.Code, rec.Body.String())
	}
}

func runStoreParityRekeyStepUpOrderAndSecretFreeAudit(t *testing.T, st Store, h *testHarness) {
	t.Helper()
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	owner := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)

	custRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "StepUp Audit Cust"}, op)
	if custRec.Code != http.StatusCreated {
		t.Fatalf("create customer = %d %s", custRec.Code, custRec.Body.String())
	}
	var cust Customer
	_ = json.Unmarshal(custRec.Body.Bytes(), &cust)

	instID := newUUIDString()
	pub1, priv1, fp1 := newInstKeys(t)
	offReq1, _ := ExportOfflineRequest(identity.Identity{ID: instID, PublicKey: pub1, PrivateKey: priv1, Fingerprint: fp1}, "0.2.0", h.now)
	if rec := h.do(http.MethodPost, "/v1/offline/sign", h.withOpStepUp(map[string]any{
		"customer_id": cust.ID, "seats": 10, "edition": "enterprise", "term": "annual", "months": 12, "request": offReq1,
	}), op); rec.Code != http.StatusCreated {
		t.Fatalf("initial offline sign = %d %s", rec.Code, rec.Body.String())
	}

	// Bad password with malformed public_key, malformed fingerprint, invalid customer_id, and empty reason
	// must fail step-up FIRST (401, not 400) and emit secret-free installation.rekey_denied.
	badAttempt := "wrong-test-input-value-1"
	badCode := "999888"
	badPub := "not-valid-base64-input"
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/rekey", map[string]any{
		"password":        badAttempt,
		"totp_code":       badCode,
		"reason":          "",
		"customer_id":     "not-a-uuid",
		"public_key":      badPub,
		"key_fingerprint": "short",
	}, owner); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad password with malformed payload = %d %s, want 401", rec.Code, rec.Body.String())
	}

	// Valid password + bad TOTP with malformed offline_request must fail step-up FIRST (401, not 400)
	// and emit secret-free installation.rekey_denied.
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/rekey", map[string]any{
		"password":  h.ownerPass,
		"totp_code": badCode,
		"reason":    "",
		"offline_request": map[string]any{
			"instance_id":     "00000000-0000-0000-0000-000000000000",
			"public_key":      badPub,
			"key_fingerprint": "bad",
			"timestamp":       "invalid",
			"signature":       "invalid",
		},
	}, owner); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad totp with malformed offline_request = %d %s, want 401", rec.Code, rec.Body.String())
	}

	audEntries, err := st.ListAudit(ctx, 200)
	if err != nil {
		t.Fatal(err)
	}
	var deniedReasons []string
	for _, e := range audEntries {
		if e.Action != "installation.rekey_denied" || e.TargetID != instID {
			continue
		}
		rawDetails := string(e.Details)
		for _, forbidden := range []string{h.ownerPass, badAttempt, badCode, badPub} {
			if strings.Contains(rawDetails, forbidden) {
				t.Fatalf("installation.rekey_denied leaked secret %q in details: %s", forbidden, rawDetails)
			}
		}
		var details struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(e.Details, &details)
		deniedReasons = append(deniedReasons, details.Reason)
	}
	if len(deniedReasons) != 2 {
		t.Fatalf("expected 2 installation.rekey_denied entries, got %d (%v)", len(deniedReasons), deniedReasons)
	}

	// Owner without TOTP enrolled must receive 403 totp_required before payload validation.
	noTotpEmail := "owner-no-totp@vendor.example"
	noTotpInput := "unenrolled-test-input-" + "1234"
	noTotpHash, _ := auth.HashPassword(noTotpInput)
	if _, err := st.CreateOperator(ctx, OperatorCreate{
		Email: noTotpEmail, DisplayName: "Owner No2FA", Role: RoleOwner, PasswordHash: noTotpHash, TOTPSecretSealed: "",
	}, h.now); err != nil {
		t.Fatal(err)
	}
	noTotpSessVal := "unenrolled-session-" + newUUIDString()
	if err := st.CreateSession(ctx, func() string {
		opRec, _ := st.GetOperatorByEmail(ctx, noTotpEmail)
		return opRec.ID
	}(), auth.HashToken(noTotpSessVal), h.now.Add(time.Hour), h.now); err != nil {
		t.Fatal(err)
	}
	noTotpCookie := &http.Cookie{Name: SessionCookie, Value: noTotpSessVal}
	// Note: requireRole gates unenrolled non-viewer accounts with 403 totp_enrollment_required before the handler,
	// and even if an unenrolled owner reached the handler, actor.TOTPSecretSealed == "" returns 403.
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/rekey", map[string]any{
		"password": noTotpInput, "totp_code": "123456", "public_key": "bad",
	}, noTotpCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("unenrolled owner rekey = %d %s, want 403", rec.Code, rec.Body.String())
	}
}

func runStoreParityIssueLicenseTransactionalKeyBinding(t *testing.T, st Store, h *testHarness) {
	t.Helper()
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	custRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "IssueBinding Cust"}, op)
	var cust Customer
	_ = json.Unmarshal(custRec.Body.Bytes(), &cust)

	instID := newUUIDString()
	pub1, priv1, fp1 := newInstKeys(t)
	offReq1, _ := ExportOfflineRequest(identity.Identity{ID: instID, PublicKey: pub1, PrivateKey: priv1, Fingerprint: fp1}, "0.2.0", h.now)
	if rec := h.do(http.MethodPost, "/v1/offline/sign", h.withOpStepUp(map[string]any{
		"customer_id": cust.ID, "seats": 10, "edition": "essential", "term": "monthly", "months": 1, "request": offReq1,
	}), op); rec.Code != http.StatusCreated {
		t.Fatalf("offline sign = %d %s", rec.Code, rec.Body.String())
	}

	// Rekey installation to fp2 (passing valid UUID actorID for PGStore).
	ownerActor, err := st.GetOperatorByEmail(ctx, h.ownerEmail)
	if err != nil {
		t.Fatal(err)
	}
	opActor, err := st.GetOperatorByEmail(ctx, h.opEmail)
	if err != nil {
		t.Fatal(err)
	}
	pub2, _, fp2 := newInstKeys(t)
	if _, err := st.RekeyInstallation(ctx, instID, "", base64.StdEncoding.EncodeToString(pub2), fp2, "concurrent rekey", ownerActor.ID, h.ownerEmail, h.now); err != nil {
		t.Fatal(err)
	}

	// Attempt IssueLicense with stale expectedKeyFingerprint (fp1) -> ErrInstallationKeyMismatch.
	lfStale, rawStale, keyIDStale, err := h.authority.SignLicenseV2(instID, fp1, 20, "enterprise", "annual", 12, 0, h.now)
	if err != nil {
		t.Fatal(err)
	}
	staleLic := IssuedLicense{
		InstallationID: instID, KeyID: keyIDStale, FormatVersion: 2,
		Seats: lfStale.License.Seats, Edition: lfStale.License.Edition, Term: lfStale.License.Term,
		IssuedAt: lfStale.License.IssuedAt, ExpiresAt: lfStale.License.ExpiresAt,
		SignedFile: rawStale,
	}
	if _, err := st.IssueLicense(ctx, staleLic, fp1, opActor.ID, h.opEmail, h.now); !errors.Is(err, ErrInstallationKeyMismatch) {
		t.Fatalf("IssueLicense with stale fp1 = %v, want ErrInstallationKeyMismatch", err)
	}
	if _, err := st.IssueLicense(ctx, staleLic, "", opActor.ID, h.opEmail, h.now); !errors.Is(err, ErrInstallationKeyMismatch) {
		t.Fatalf("IssueLicense with empty expectedKeyFingerprint = %v, want ErrInstallationKeyMismatch", err)
	}

	// IssueLicense with current locked fp2 succeeds.
	lfNew, rawNew, keyIDNew, err := h.authority.SignLicenseV2(instID, fp2, 20, "enterprise", "annual", 12, 0, h.now)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := st.IssueLicense(ctx, IssuedLicense{
		InstallationID: instID, KeyID: keyIDNew, FormatVersion: 2,
		Seats: lfNew.License.Seats, Edition: lfNew.License.Edition, Term: lfNew.License.Term,
		IssuedAt: lfNew.License.IssuedAt, ExpiresAt: lfNew.License.ExpiresAt,
		SignedFile: rawNew,
	}, fp2, opActor.ID, h.opEmail, h.now)
	if err != nil {
		t.Fatalf("IssueLicense with matching fp2 failed: %v", err)
	}
	inst, err := st.GetInstallation(ctx, instID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if inst.LatestLicense == nil || inst.LatestLicense.ID != issued.ID || inst.LicenseState != "valid" {
		t.Fatalf("unexpected installation state after IssueLicense: %+v", inst)
	}
}

func runStoreParityPostRekeyIssuanceAndCheckInFlow(t *testing.T, st Store, h *testHarness) {
	t.Helper()
	ctx := context.Background()
	// Start an HTTP server so we exercise client.CheckIn / client.Activate end-to-end (VerifyForInstallation).
	srv := httptest.NewServer(h.handler)
	defer srv.Close()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	owner := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)

	custRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "PostRekey Flow Cust"}, op)
	var cust Customer
	_ = json.Unmarshal(custRec.Body.Bytes(), &cust)

	createCode := func() string {
		rec := h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
			"customer_id": cust.ID, "seats": 30, "edition": "enterprise", "term": "annual", "duration_months": 12, "valid_hours": 24,
		}, op)
		var out struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.Code
	}

	instID := newUUIDString()
	pub1, priv1, fp1 := newInstKeys(t)
	id1 := identity.Identity{ID: instID, PublicKey: pub1, PrivateKey: priv1, Fingerprint: fp1}
	ring := h.authority.KeyRing()

	// 1. Activate installation with key 1.
	code1 := createCode()
	lf1, err := Activate(ctx, srv.URL, code1, id1, "0.2.0", h.now, ring)
	if err != nil {
		t.Fatalf("initial Activate failed: %v", err)
	}
	if lf1.License.InstanceKeyFingerprint != fp1 {
		t.Fatalf("initial license fingerprint = %s, want %s", lf1.License.InstanceKeyFingerprint, fp1)
	}
	ci1, err := CheckIn(ctx, srv.URL, id1, CheckInPayload{Timestamp: h.now.Format(time.RFC3339)}, ring)
	if err != nil || ci1.Revoked || len(ci1.License) == 0 {
		t.Fatalf("initial CheckIn failed: out=%+v err=%v", ci1, err)
	}

	// 2. Owner rekeys installation to key 2 (advance 30s so step-up uses next TOTP step after signIn).
	h.advance(30 * time.Second)
	pub2, priv2, fp2 := newInstKeys(t)
	id2 := identity.Identity{ID: instID, PublicKey: pub2, PrivateKey: priv2, Fingerprint: fp2}
	totp2, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	rekeyRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/rekey", map[string]any{
		"password": h.ownerPass, "totp_code": totp2, "reason": "Host migration",
		"public_key": base64.StdEncoding.EncodeToString(pub2), "key_fingerprint": fp2,
	}, owner)
	if rekeyRec.Code != http.StatusOK {
		t.Fatalf("rekey to fp2 = %d %s", rekeyRec.Code, rekeyRec.Body.String())
	}

	// 3. Before issuing a new license, CheckIn with key 2 must succeed without returning old fp1 SignedFile.
	ciPreIssue, err := CheckIn(ctx, srv.URL, id2, CheckInPayload{Timestamp: h.now.Format(time.RFC3339)}, ring)
	if err != nil {
		t.Fatalf("post-rekey CheckIn before new license failed: %v", err)
	}
	if !ciPreIssue.Revoked || len(ciPreIssue.License) != 0 {
		t.Fatalf("expected post-rekey pre-issue CheckIn to report revoked=true and empty license, got %+v", ciPreIssue)
	}

	// 4. Issue a new license via POST /v1/installations/{id}/licenses; CheckIn with key 2 now returns valid fp2 license.
	issRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 50, "edition": "enterprise", "term": "annual", "months": 12,
	}), op)
	if issRec.Code != http.StatusCreated {
		t.Fatalf("post-rekey manual license issue = %d %s", issRec.Code, issRec.Body.String())
	}
	ciPostIssue, err := CheckIn(ctx, srv.URL, id2, CheckInPayload{Timestamp: h.now.Format(time.RFC3339)}, ring)
	if err != nil {
		t.Fatalf("post-rekey CheckIn after issuing new license failed: %v", err)
	}
	if ciPostIssue.Revoked || len(ciPostIssue.License) == 0 {
		t.Fatalf("expected valid license on post-rekey CheckIn, got %+v", ciPostIssue)
	}
	lp2, err := license.VerifyForInstallation(ciPostIssue.License, ring, instID, fp2)
	if err != nil || lp2.Seats != 50 {
		t.Fatalf("post-rekey issued license failed VerifyForInstallation: lp=%+v err=%v", lp2, err)
	}

	// 5. Rekey again to key 3, then activate online with a new activation code for key 3.
	h.advance(30 * time.Second)
	pub3, priv3, fp3 := newInstKeys(t)
	id3 := identity.Identity{ID: instID, PublicKey: pub3, PrivateKey: priv3, Fingerprint: fp3}
	totp3, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/rekey", map[string]any{
		"password": h.ownerPass, "totp_code": totp3, "reason": "Second key rotation",
		"public_key": base64.StdEncoding.EncodeToString(pub3), "key_fingerprint": fp3,
	}, owner); rec.Code != http.StatusOK {
		t.Fatalf("rekey to fp3 = %d %s", rec.Code, rec.Body.String())
	}
	code2 := createCode()
	lf3, err := Activate(ctx, srv.URL, code2, id3, "0.2.1", h.now, ring)
	if err != nil {
		t.Fatalf("post-rekey Activate failed: %v", err)
	}
	if lf3.License.InstanceKeyFingerprint != fp3 {
		t.Fatalf("post-rekey activated license fp = %s, want %s", lf3.License.InstanceKeyFingerprint, fp3)
	}
	ci3, err := CheckIn(ctx, srv.URL, id3, CheckInPayload{Timestamp: h.now.Format(time.RFC3339)}, ring)
	if err != nil || ci3.Revoked || len(ci3.License) == 0 {
		t.Fatalf("post-rekey Activate CheckIn failed: out=%+v err=%v", ci3, err)
	}
}

func TestRedeemActivationCodeRejectsWrongCustomerAndKeyMismatch(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	runStoreParityRedeemRejectsWrongCustomerAndKeyMismatch(t, st, h)
}

func TestConcurrentRedeemSameCodeAndInstance(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	runStoreParityConcurrentRedeem(t, st, h)
}

func TestUnauthenticatedCheckInDoesNotMutateOrAudit(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	runStoreParityUnauthenticatedCheckInAndCoalesce(t, st, h)
}

func TestAuthoritativeLicenseStateAfterRevokeAndCheckIn(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	runStoreParityAuthoritativeLicenseState(t, st, h)
}

func TestInactiveCustomerPolicy(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	runStoreParityInactiveCustomerAndRekey(t, st, h)
}

func TestExplicitRekeyFlow(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	runStoreParityInactiveCustomerAndRekey(t, st, h)
}

func TestRekeyStepUpOrderAndSecretFreeAudit(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	runStoreParityRekeyStepUpOrderAndSecretFreeAudit(t, st, h)
}

func TestIssueLicenseTransactionalKeyBinding(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	runStoreParityIssueLicenseTransactionalKeyBinding(t, st, h)
}

func TestPostRekeyIssuanceAndCheckInFlow(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	runStoreParityPostRekeyIssuanceAndCheckInFlow(t, st, h)
}

func TestManualIssuanceTermCapAndOfflineRequestExpiry(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	// Direct SignLicenseV2 term cap validation.
	instID := newUUIDString()
	pub, priv, fp := newInstKeys(t)
	if _, _, _, err := h.authority.SignLicenseV2(instID, fp, 10, "enterprise", "annual", 121, 0, h.now); err == nil {
		t.Fatal("expected months > 120 to fail")
	}
	if _, _, _, err := h.authority.SignLicenseV2(instID, fp, 10, "enterprise", "monthly", -1, 0, h.now); err == nil {
		t.Fatal("expected negative months to fail")
	}
	if _, _, _, err := h.authority.SignLicenseV2(instID, fp, 10, "enterprise", "perpetual", 0, 121, h.now); err == nil {
		t.Fatal("expected maintenance_months > 120 to fail")
	}
	if _, _, _, err := h.authority.SignLicenseV2(instID, fp, 10, "enterprise", "perpetual", 0, -1, h.now); err == nil {
		t.Fatal("expected negative maintenance_months to fail")
	}
	if lf, _, _, err := h.authority.SignLicenseV2(instID, fp, 10, "enterprise", "perpetual", 0, 0, h.now); err != nil || lf.License.MaintenanceUntil == nil {
		t.Fatalf("perpetual default maintenance failed: %v", err)
	}

	// OfflineRequestMaxAge & bounds validation.
	staleReq, _ := ExportOfflineRequest(identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}, "0.2.0", h.now.Add(-OfflineRequestMaxAge-time.Minute))
	if _, err := VerifyOfflineRequest(staleReq, h.now); err == nil {
		t.Fatal("expected expired offline request (>30d) to fail")
	}
	futureReq, _ := ExportOfflineRequest(identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}, "0.2.0", h.now.Add(CheckInSkew+time.Minute))
	if _, err := VerifyOfflineRequest(futureReq, h.now); err == nil {
		t.Fatal("expected future-skewed offline request to fail")
	}
	oversizedReq, _ := SignOfflineRequest(OfflineRequestPayload{
		InstanceID: instID, PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		Name: strings.Repeat("x", 201), Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if _, err := VerifyOfflineRequest(oversizedReq, h.now); err == nil {
		t.Fatal("expected oversized offline request name to fail")
	}

	// HTTP endpoints reject >120 months, expired offline request, and oversized check-in fields.
	custRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Bounds Cust"}, op)
	var cust Customer
	_ = json.Unmarshal(custRec.Body.Bytes(), &cust)
	validOff, _ := ExportOfflineRequest(identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}, "0.2.0", h.now)

	if rec := h.do(http.MethodPost, "/v1/offline/sign", map[string]any{
		"customer_id": cust.ID, "seats": 10, "edition": "enterprise", "term": "annual", "months": 12, "request": staleReq,
	}, op); rec.Code != http.StatusBadRequest {
		t.Fatalf("stale offline sign = %d, want 400", rec.Code)
	}
	if rec := h.do(http.MethodPost, "/v1/offline/sign", h.withOpStepUp(map[string]any{
		"customer_id": cust.ID, "seats": 10, "edition": "enterprise", "term": "annual", "months": 121, "request": validOff,
	}), op); rec.Code != http.StatusBadRequest {
		t.Fatalf("offline sign months=121 = %d, want 400", rec.Code)
	}
	if rec := h.do(http.MethodPost, "/v1/offline/sign", h.withOpStepUp(map[string]any{
		"customer_id": cust.ID, "seats": 10, "edition": "enterprise", "term": "annual", "months": 12, "request": validOff,
	}), op); rec.Code != http.StatusCreated {
		t.Fatalf("valid offline sign = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 10, "edition": "enterprise", "term": "perpetual", "maintenance_months": 121,
	}), op); rec.Code != http.StatusBadRequest {
		t.Fatalf("manual issue maintenance_months=121 = %d, want 400", rec.Code)
	}
	longVerCheckIn, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, ServerVersion: strings.Repeat("v", 65), Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", longVerCheckIn, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized server_version check-in = %d, want 400", rec.Code)
	}
}

// Keep unused imports referenced cleanly if needed.
var (
	_ ed25519.PublicKey
	_ = errors.Is
	_ = httptest.NewRequest
	_ = (*secretbox.Box)(nil)
)

func TestEmbeddedUIRekeyAndOfflineConfirmControls(t *testing.T) {
	h := newTestHarness(t)
	htmlRec := h.do(http.MethodGet, "/", nil, nil)
	if htmlRec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", htmlRec.Code)
	}
	html := htmlRec.Body.String()
	for _, marker := range []string{
		`id="rekey-panel"`,
		`id="rekey-form"`,
		`id="rekey-reason"`,
		`id="rekey-password"`,
		`id="rekey-totp"`,
	} {
		if !strings.Contains(html, marker) {
			t.Fatalf("embedded UI HTML missing %s", marker)
		}
	}
	for _, removed := range []string{
		`id="offline-rekey-box"`,
		`id="offline-confirm-rekey"`,
		`id="offline-rekey-reason"`,
	} {
		if strings.Contains(html, removed) {
			t.Fatalf("embedded UI HTML still contains removed bypass control %s", removed)
		}
	}

	jsRec := h.do(http.MethodGet, "/assets/app.js", nil, nil)
	if jsRec.Code != http.StatusOK {
		t.Fatalf("GET /assets/app.js = %d", jsRec.Code)
	}
	js := jsRec.Body.String()
	for _, marker := range []string{
		`'/rekey'`,
		`rekey_required`,
		`state.operator.role === 'owner'`,
	} {
		if !strings.Contains(js, marker) {
			t.Fatalf("embedded UI app.js missing %s", marker)
		}
	}
	if strings.Contains(js, `confirm_rekey`) {
		t.Fatal("embedded UI app.js still contains confirm_rekey bypass")
	}
}
