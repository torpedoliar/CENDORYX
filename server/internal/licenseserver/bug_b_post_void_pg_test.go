package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

type floorLifecycleDB struct {
	*memLifecycleDB
	ring license.KeyRing
	id   identity.Identity
}

func (f *floorLifecycleDB) GetLicenseReplacementFloor(context.Context) (*store.LicenseReplacementFloor, error) {
	raw := f.vals[signedFileKey]
	if len(raw) == 0 {
		return nil, nil
	}
	var lf license.File
	if json.Unmarshal(raw, &lf) == nil && !lf.License.IssuedAt.IsZero() {
		return &store.LicenseReplacementFloor{
			FormatVersion: lf.License.EffectiveFormatVersion(),
			IssuedAt:      lf.License.IssuedAt,
			Parseable:     true,
		}, nil
	}
	return &store.LicenseReplacementFloor{Parseable: false}, nil
}

func (f *floorLifecycleDB) GetInstanceLicense(context.Context) (*store.LicenseRecord, error) {
	raw := f.vals[signedFileKey]
	if len(raw) == 0 {
		return nil, nil
	}
	lf, err := license.VerifyManagedFile(raw, f.ring, f.id.ID, f.id.Fingerprint)
	if err != nil {
		return nil, err
	}
	return &store.LicenseRecord{
		InstanceID: lf.License.InstanceID,
		IssuedAt:   lf.License.IssuedAt,
		Edition:    lf.License.Edition,
		Seats:      lf.License.Seats,
		Term:       lf.License.Term,
	}, nil
}

func TestBugBPostVoidRecoveryAndReregisterPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	h := newTestHarnessWithStore(t, st)
	// Align harness clock with wall clock because Lifecycle.CheckNow / TriggerCheckIn use time.Now().
	baseNow := time.Now().UTC().Add(-2 * time.Minute)
	h.mu.Lock()
	h.now = baseNow
	h.mu.Unlock()

	srv := httptest.NewServer(h.handler)
	defer srv.Close()

	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	owner := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)

	// 1. Customer & registration code.
	var cust, otherCust Customer
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "PT. Santos Jaya Abadi"}, op).Body.Bytes(), &cust)
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "PT Lain"}, op).Body.Bytes(), &otherCust)

	newRegCode := func(custID string) string {
		rec := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": custID, "valid_minutes": 60}, op)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create reg code = %d %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.Code
	}
	code1 := newRegCode(cust.ID)

	// 2. Register MDM against PG License Server.
	pub, priv, fp := newInstKeys(t)
	instID := newUUIDString()
	ident := identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	holder := new(identity.Holder)
	holder.Set(ident)

	db := &floorLifecycleDB{memLifecycleDB: newMemLifecycleDB(), ring: h.authority.KeyRing(), id: ident}
	lc := &Lifecycle{DB: db, Identity: holder, Ring: h.authority.KeyRing(), Version: "0.2.9-test", noAutoCheckIn: true}
	trustFP := h.authority.AuthorityFingerprint()
	if err := lc.ApplyWithOptions(ctx, "register", srv.URL, code1, nil, store.SettingsAudit{}, baseNow, ApplyOptions{
		ExpectedAuthorityFingerprint: trustFP,
	}); err != nil {
		t.Fatalf("register MDM: %v", err)
	}

	// 3. Issue first license, check-in so it is installed ("terpasang").
	h.advance(30 * time.Second)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	var lic1 IssuedLicense
	recIss1 := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 50, "edition": "professional", "term": "annual", "months": 12,
	}), op)
	if recIss1.Code != http.StatusCreated {
		t.Fatalf("issue1 = %d %s", recIss1.Code, recIss1.Body.String())
	}
	_ = json.Unmarshal(recIss1.Body.Bytes(), &lic1)

	out, err := lc.CheckNow(ctx)
	if err != nil || out.Result != ResultOK {
		t.Fatalf("initial CheckNow = %+v err=%v", out, err)
	}
	if db.vals[signedFileKey] == nil {
		t.Fatal("expected first license to be stored locally")
	}

	// 4. Void first license -> MDM check-in learns revoked + reason.
	h.advance(30 * time.Second)
	totpVoid, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	const voidReason = "Salah edisi, ganti Enterprise"
	if rec := h.do(http.MethodPost, "/v1/licenses/"+lic1.ID+"/revoke", map[string]any{
		"reason": voidReason, "password": h.opPass, "totp_code": totpVoid,
	}, op); rec.Code != http.StatusOK {
		t.Fatalf("void = %d %s", rec.Code, rec.Body.String())
	}

	lc.lastManual = time.Time{}
	out, err = lc.CheckNow(ctx)
	if err != nil || out.Result != ResultRevoked {
		t.Fatalf("revoked CheckNow = %+v err=%v", out, err)
	}
	connRev, _ := lc.Status(ctx)
	if !connRev.Revoked || connRev.RevokedReason != voidReason {
		t.Fatalf("revoked connection = %+v", connRev)
	}
	// Revoked cadence must be 15 minutes (not 24h) and RequestCheckInIfStale must re-trigger.
	if got := CheckInInterval(connRev); got != 15*time.Minute {
		t.Fatalf("CheckInInterval(revoked) = %v, want 15m", got)
	}
	if !checkInDue(connRev, connRev.LastAttemptAt.Add(15*time.Minute)) {
		t.Fatal("revoked connection must be due for check-in after 15m")
	}

	// 5. Re-registration attempts while revoked:
	// (5a) Reusing the already-redeemed code returns ServerHTTPError{Code: 409, StatusCode: "code_used"}.
	err = lc.ApplyWithOptions(ctx, "register", srv.URL, code1, nil, store.SettingsAudit{}, time.Now().UTC(), ApplyOptions{
		ExpectedAuthorityFingerprint: trustFP,
	})
	var he *ServerHTTPError
	if !errors.As(err, &he) || he.Code != http.StatusConflict || he.StatusCode != "code_used" {
		t.Fatalf("reuse code err = %v, want 409 code_used", err)
	}

	// (5b) Different customer registration code returns customer_mismatch.
	otherCode := newRegCode(otherCust.ID)
	err = lc.ApplyWithOptions(ctx, "register", srv.URL, otherCode, nil, store.SettingsAudit{}, time.Now().UTC(), ApplyOptions{
		ExpectedAuthorityFingerprint: trustFP,
	})
	if !errors.As(err, &he) || he.Code != http.StatusConflict || he.StatusCode != "customer_mismatch" {
		t.Fatalf("other customer code err = %v, want 409 customer_mismatch", err)
	}

	// (5c) Valid new registration code for same customer & key succeeds, AND preserves Revoked
	// until a check-in actually pulls a new non-revoked license.
	code2 := newRegCode(cust.ID)
	if err := lc.ApplyWithOptions(ctx, "register", srv.URL, code2, nil, store.SettingsAudit{}, time.Now().UTC(), ApplyOptions{
		ExpectedAuthorityFingerprint: trustFP,
	}); err != nil {
		t.Fatalf("re-register with valid new code failed: %v", err)
	}
	connAfterReg, _ := lc.Status(ctx)
	if !connAfterReg.Revoked {
		t.Fatal("re-registering while still revoked on server must not clear Revoked before check-in")
	}

	// 6. Operator issues replacement license (issued_at > last check-in) -> CheckNow picks it up!
	h.mu.Lock()
	h.now = time.Now().UTC().Add(time.Minute)
	h.mu.Unlock()
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	var lic2 IssuedLicense
	recIss2 := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 100, "edition": "enterprise", "term": "perpetual", "maintenance_months": 12,
	}), op)
	if recIss2.Code != http.StatusCreated {
		t.Fatalf("issue2 = %d %s", recIss2.Code, recIss2.Body.String())
	}
	_ = json.Unmarshal(recIss2.Body.Bytes(), &lic2)

	// Verify RequestCheckInIfStale triggers check-in even when LastResult == ResultRevoked,
	// installs lic2, and reports installed_issued_at so server delivery_state becomes "terpasang".
	var sawAuto atomic.Bool
	staleConn := connAfterReg
	pastAttempt := time.Now().UTC().Add(-2 * time.Minute)
	staleConn.LastAttemptAt = &pastAttempt
	lcAuto := &Lifecycle{DB: db, Identity: holder, Ring: h.authority.KeyRing(), Version: "0.2.9-test"}
	lcAuto.RequestCheckInIfStale(staleConn)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := lcAuto.Status(ctx)
		instGot, ierr := st.GetInstallation(ctx, instID, h.now)
		if !cur.Revoked && cur.LastResult == ResultOK && ierr == nil && instGot.DeliveryState == "terpasang" {
			sawAuto.Store(true)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !sawAuto.Load() {
		instGot, _ := st.GetInstallation(ctx, instID, h.now)
		cur, _ := lcAuto.Status(ctx)
		t.Fatalf("auto-heal failed: conn=%+v delivery_state=%q", cur, instGot.DeliveryState)
	}
	installed, err := lc.Verify(db.vals[signedFileKey])
	if err != nil || installed.License.Edition != "enterprise" || installed.License.Seats != 100 {
		t.Fatalf("installed replacement license = (%+v, %v), want enterprise 100 seats", installed, err)
	}

	// 7. Key mismatch on re-register -> 409 key_mismatch, then owner Rekey (step-up) succeeds.
	code3 := newRegCode(cust.ID)
	pubNew, privNew, fpNew := newInstKeys(t)
	holderNew := new(identity.Holder)
	holderNew.Set(identity.Identity{ID: instID, PublicKey: pubNew, PrivateKey: privNew, Fingerprint: fpNew})
	lcNew := &Lifecycle{DB: newMemLifecycleDB(), Identity: holderNew, Ring: h.authority.KeyRing(), Version: "0.2.9-test", noAutoCheckIn: true}
	err = lcNew.ApplyWithOptions(ctx, "register", srv.URL, code3, nil, store.SettingsAudit{}, time.Now().UTC(), ApplyOptions{
		ExpectedAuthorityFingerprint: trustFP,
	})
	if !errors.As(err, &he) || he.Code != http.StatusConflict || he.StatusCode != "key_mismatch" {
		t.Fatalf("changed key register err = %v, want 409 key_mismatch", err)
	}

	// Owner rekey with password + TOTP unlocks registration with the new key.
	owner = h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	h.advance(30 * time.Second)
	totpRekey, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	rekeyRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/rekey", map[string]any{
		"customer_id":     cust.ID,
		"public_key":      base64.StdEncoding.EncodeToString(pubNew),
		"key_fingerprint": fpNew,
		"reason":          "Server dipindah ke host baru",
		"password":        h.ownerPass,
		"totp_code":       totpRekey,
	}, owner)
	if rekeyRec.Code != http.StatusOK {
		t.Fatalf("owner rekey = %d %s", rekeyRec.Code, rekeyRec.Body.String())
	}
	if err := lcNew.ApplyWithOptions(ctx, "register", srv.URL, code3, nil, store.SettingsAudit{}, time.Now().UTC(), ApplyOptions{
		ExpectedAuthorityFingerprint: trustFP,
	}); err != nil {
		t.Fatalf("register after owner rekey failed: %v", err)
	}
}
