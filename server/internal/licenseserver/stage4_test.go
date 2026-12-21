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
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func TestStage4RevokeAndGlobalLicensesMemStore(t *testing.T) {
	st := NewMemStore()
	runStage4Suite(t, st, newTestHarnessWithStore(t, st))
}

func TestStage4RevokeAndGlobalLicensesPGStore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	runStage4Suite(t, st, newTestHarnessWithStore(t, st))
}

func runStage4Suite(t *testing.T, st Store, h *testHarness) {
	t.Helper()
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	viewer := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)

	mkCust := func(name string) Customer {
		rec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": name}, op)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create customer %s = %d %s", name, rec.Code, rec.Body.String())
		}
		var c Customer
		_ = json.Unmarshal(rec.Body.Bytes(), &c)
		return c
	}
	c1 := mkCust("PT Nusantara Retail")
	c2 := mkCust("CV Bintang Logistik")

	mkInst := func(custID, name string) (string, identity.Identity) {
		pub, priv, fp := newInstKeys(t)
		id := newUUIDString()
		codeRec := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{
			"customer_id": custID, "label": name, "valid_minutes": 60,
		}, op)
		if codeRec.Code != http.StatusCreated {
			t.Fatalf("reg code = %d %s", codeRec.Code, codeRec.Body.String())
		}
		var rc struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(codeRec.Body.Bytes(), &rc)
		regReq, _ := SignRegistrationRequest(RegistrationPayload{
			RegistrationCode: rc.Code, InstanceID: id,
			PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
			Name: name, Timestamp: h.now.Format(time.RFC3339),
		}, priv)
		if rec := h.do(http.MethodPost, "/v1/installations/register", regReq, nil); rec.Code != http.StatusCreated {
			t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
		}
		return id, identity.Identity{ID: id, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	}

	inst1ID, inst1Ident := mkInst(c1.ID, "NRS-Pusat")
	inst2ID, _ := mkInst(c2.ID, "BL-Gudang")

	issue := func(instID string, body map[string]any) IssuedLicense {
		rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(body), op)
		if rec.Code != http.StatusCreated {
			t.Fatalf("issue = %d %s", rec.Code, rec.Body.String())
		}
		var l IssuedLicense
		_ = json.Unmarshal(rec.Body.Bytes(), &l)
		return l
	}

	// 1. Issue first (trial) then second (regular) on inst1; third on inst2.
	licTrial := issue(inst1ID, map[string]any{"kind": "trial", "seats": 10, "edition": "professional"})
	h.advance(time.Hour)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	licActive := issue(inst1ID, map[string]any{"seats": 75, "edition": "professional", "term": "annual", "months": 12})
	licPending := issue(inst2ID, map[string]any{"seats": 25, "edition": "essential", "term": "perpetual", "maintenance_months": 12})
	_ = licPending

	// Check-in inst1 reporting licActive installed so delivery_state becomes "terpasang".
	ci, _ := SignCheckIn(CheckInPayload{
		InstanceID: inst1ID, KeyFingerprint: inst1Ident.Fingerprint,
		ServerVersion: "0.2.8", InstalledIssuedAt: licActive.IssuedAt.UTC().Format(time.RFC3339),
		Timestamp: h.now.Format(time.RFC3339),
	}, inst1Ident.PrivateKey)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", ci, nil); rec.Code != http.StatusOK {
		t.Fatalf("checkin inst1 = %d %s", rec.Code, rec.Body.String())
	}

	// 2. Step-up enforcement on POST /v1/licenses/{id}/revoke:
	// Without step-up -> 401, license intact.
	noStepUp := h.do(http.MethodPost, "/v1/licenses/"+licActive.ID+"/revoke", map[string]any{
		"reason": "harus ditolak",
	}, op)
	if noStepUp.Code != http.StatusUnauthorized {
		t.Fatalf("revoke without step-up = %d %s, want 401", noStepUp.Code, noStepUp.Body.String())
	}
	// Wrong password -> 401.
	h.advance(30 * time.Second)
	totpBadPass, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	badPass := h.do(http.MethodPost, "/v1/licenses/"+licActive.ID+"/revoke", map[string]any{
		"reason": "harus ditolak", "password": "wrong-password", "totp_code": totpBadPass,
	}, op)
	if badPass.Code != http.StatusUnauthorized {
		t.Fatalf("revoke bad pass = %d %s, want 401", badPass.Code, badPass.Body.String())
	}
	// Wrong TOTP -> 401.
	badTOTP := h.do(http.MethodPost, "/v1/licenses/"+licActive.ID+"/revoke", map[string]any{
		"reason": "harus ditolak", "password": h.opPass, "totp_code": "000000",
	}, op)
	if badTOTP.Code != http.StatusUnauthorized {
		t.Fatalf("revoke bad totp = %d %s, want 401", badTOTP.Code, badTOTP.Body.String())
	}
	// Viewer cannot revoke -> 403.
	if r := h.do(http.MethodPost, "/v1/licenses/"+licActive.ID+"/revoke", map[string]any{"reason": "x"}, viewer); r.Code != http.StatusForbidden {
		t.Fatalf("viewer revoke = %d, want 403", r.Code)
	}
	// Empty reason with valid step-up -> 400.
	h.advance(30 * time.Second)
	totpEmptyReason, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	emptyReason := h.do(http.MethodPost, "/v1/licenses/"+licActive.ID+"/revoke", map[string]any{
		"reason": "   ", "password": h.opPass, "totp_code": totpEmptyReason,
	}, op)
	if emptyReason.Code != http.StatusBadRequest {
		t.Fatalf("revoke empty reason = %d %s, want 400", emptyReason.Code, emptyReason.Body.String())
	}

	// 3. Revoke ANY license (non-latest superseded trial license) with valid step-up -> 200 OK, inst1 stays valid!
	h.advance(30 * time.Second)
	totpTrial, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	revTrial := h.do(http.MethodPost, "/v1/licenses/"+licTrial.ID+"/revoke", map[string]any{
		"reason": "Void uji coba lama", "password": h.opPass, "totp_code": totpTrial,
	}, op)
	if revTrial.Code != http.StatusOK {
		t.Fatalf("revoke older trial = %d %s", revTrial.Code, revTrial.Body.String())
	}
	inst1AfterOld, _ := st.GetInstallation(ctx, inst1ID, h.now)
	if inst1AfterOld.LicenseState != "valid" {
		t.Fatalf("inst1 state after revoking older trial = %q, want valid", inst1AfterOld.LicenseState)
	}

	// 4. Revoke active latest license on inst1 with valid step-up -> 200 OK, audit records reason, double revoke -> 409 already_revoked.
	h.advance(30 * time.Second)
	totpAct, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	const reasonText = "Salah edisi — seharusnya Enterprise"
	revAct := h.do(http.MethodPost, "/v1/licenses/"+licActive.ID+"/revoke", map[string]any{
		"reason": reasonText, "password": h.opPass, "totp_code": totpAct,
	}, op)
	if revAct.Code != http.StatusOK {
		t.Fatalf("revoke active = %d %s", revAct.Code, revAct.Body.String())
	}
	h.advance(30 * time.Second)
	totpDup, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	dupRev := h.do(http.MethodPost, "/v1/licenses/"+licActive.ID+"/revoke", map[string]any{
		"reason": "ulang", "password": h.opPass, "totp_code": totpDup,
	}, op)
	if dupRev.Code != http.StatusConflict || !strings.Contains(dupRev.Body.String(), "already_revoked") {
		t.Fatalf("double revoke = %d %s, want 409 already_revoked", dupRev.Code, dupRev.Body.String())
	}

	// Audit log records license.revoke with reason AND license.revoke_denied attempts.
	audRec := h.do(http.MethodGet, "/v1/audit?limit=50", nil, op)
	if !strings.Contains(audRec.Body.String(), reasonText) || !strings.Contains(audRec.Body.String(), "license.revoke_denied") {
		t.Fatalf("audit missing reason or denied entries: %s", audRec.Body.String())
	}

	// 5. Global GET /v1/licenses: RBAC, filters, search, pagination, no signed_file.
	if r := h.do(http.MethodGet, "/v1/licenses", nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("anon GET /v1/licenses = %d, want 401", r.Code)
	}
	if r := h.do(http.MethodGet, "/v1/licenses", nil, viewer); r.Code != http.StatusForbidden {
		t.Fatalf("viewer GET /v1/licenses = %d, want 403", r.Code)
	}
	// Viewer installation endpoints must never leak latest_license.signed_file / signature.
	for _, path := range []string{
		"/v1/installations",
		"/v1/customers/" + c2.ID + "/installations",
		"/v1/installations/" + inst2ID,
		"/v1/installations/" + inst2ID + "/activity?customer_id=" + c2.ID,
	} {
		rec := h.do(http.MethodGet, path, nil, viewer)
		if rec.Code != http.StatusOK {
			t.Fatalf("viewer GET %s = %d %s", path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "signed_file") || strings.Contains(rec.Body.String(), "signature") {
			t.Fatalf("viewer GET %s leaked signed_file/signature: %s", path, rec.Body.String())
		}
	}

	allRec := h.do(http.MethodGet, "/v1/licenses", nil, op)
	if allRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/licenses = %d %s", allRec.Code, allRec.Body.String())
	}
	if strings.Contains(allRec.Body.String(), "signature") {
		t.Fatal("GET /v1/licenses must not include signed_file/signature")
	}
	var page GlobalLicensesPage
	_ = json.Unmarshal(allRec.Body.Bytes(), &page)
	if page.Total != 3 || len(page.Licenses) != 3 || page.Summary.Total != 3 || page.Summary.Dicabut != 2 || page.Summary.Pending != 1 {
		t.Fatalf("unexpected global licenses page: total=%d len=%d summary=%+v", page.Total, len(page.Licenses), page.Summary)
	}

	// Filter by status=dicabut, customer_id, q=LIC-..., pagination limit=1&offset=1.
	revFilter := h.do(http.MethodGet, "/v1/licenses?status=dicabut&customer_id="+c1.ID, nil, op)
	var revPage GlobalLicensesPage
	_ = json.Unmarshal(revFilter.Body.Bytes(), &revPage)
	if revPage.Total != 2 || len(revPage.Licenses) != 2 {
		t.Fatalf("filtered revoked for c1 = total:%d len:%d", revPage.Total, len(revPage.Licenses))
	}

	pendingFilter := h.do(http.MethodGet, "/v1/licenses?status=terbit_belum_diambil", nil, op)
	var pendingPage GlobalLicensesPage
	_ = json.Unmarshal(pendingFilter.Body.Bytes(), &pendingPage)
	if pendingPage.Total != 1 || pendingPage.Licenses[0].CustomerName != c2.Name {
		t.Fatalf("pending filter = %+v", pendingPage)
	}

	searchByCode := h.do(http.MethodGet, "/v1/licenses?q="+licenseCode(licActive.ID), nil, op)
	var codePage GlobalLicensesPage
	_ = json.Unmarshal(searchByCode.Body.Bytes(), &codePage)
	if codePage.Total != 1 || codePage.Licenses[0].ID != licActive.ID {
		t.Fatalf("search by LIC code = %+v", codePage)
	}

	paged := h.do(http.MethodGet, "/v1/licenses?limit=1&offset=1", nil, op)
	var pagedOut GlobalLicensesPage
	_ = json.Unmarshal(paged.Body.Bytes(), &pagedOut)
	if pagedOut.Total != 3 || len(pagedOut.Licenses) != 1 || pagedOut.Limit != 1 || pagedOut.Offset != 1 {
		t.Fatalf("pagination = %+v", pagedOut)
	}
}

func TestStage4CheckInRevokedMetadataAndLifecycle(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	var cust Customer
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Revoke Meta Cust"}, op).Body.Bytes(), &cust)
	var rc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID, "valid_minutes": 60}, op).Body.Bytes(), &rc)

	pub, priv, fp := newInstKeys(t)
	instID := newUUIDString()
	ident := identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	regReq, _ := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: rc.Code, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		Name: "MDM Revoke Meta", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if r := h.do(http.MethodPost, "/v1/installations/register", regReq, nil); r.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", r.Code, r.Body.String())
	}

	var lic IssuedLicense
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 50, "edition": "professional", "term": "annual", "months": 12,
	}), op).Body.Bytes(), &lic)

	h.advance(30 * time.Second)
	totp1, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	const reason = "Salah edisi, lisensi pengganti sedang disiapkan."
	if r := h.do(http.MethodPost, "/v1/licenses/"+lic.ID+"/revoke", map[string]any{
		"reason": reason, "password": h.opPass, "totp_code": totp1,
	}, op); r.Code != http.StatusOK {
		t.Fatalf("revoke = %d %s", r.Code, r.Body.String())
	}

	// Check-in returns signed revoked_at + revoked_reason; tampering either breaks verification.
	ciReq, _ := SignCheckIn(CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	ciRec := h.do(http.MethodPost, "/v1/installations/checkin", ciReq, nil)
	if ciRec.Code != http.StatusOK {
		t.Fatalf("checkin = %d %s", ciRec.Code, ciRec.Body.String())
	}
	var ciResp CheckInResponse
	_ = json.Unmarshal(ciRec.Body.Bytes(), &ciResp)
	if !ciResp.Revoked || ciResp.RevokedAt == nil || ciResp.RevokedReason != reason {
		t.Fatalf("unexpected revoked checkin resp: %+v", ciResp)
	}
	if err := ciResp.Verify(ciReq, h.authority.KeyRing()); err != nil {
		t.Fatalf("verify signed revoked checkin: %v", err)
	}
	tampered := ciResp
	tampered.RevokedReason = "tampered"
	if err := tampered.Verify(ciReq, h.authority.KeyRing()); err == nil {
		t.Fatal("tampered revoked_reason must fail signature verification")
	}

	// MDM Lifecycle stores revoked_at and revoked_reason from signed check-in against real server.
	srv := httptest.NewServer(h.handler)
	defer srv.Close()
	// Sync harness clock with real wall clock for Lifecycle.CheckNow (which uses time.Now()).
	h.mu.Lock()
	h.now = time.Now().UTC()
	h.mu.Unlock()

	holder := new(identity.Holder)
	holder.Set(ident)
	db := newMemLifecycleDB()
	connRaw, _ := json.Marshal(Connection{URL: srv.URL})
	db.vals[statusKey] = connRaw
	lc := &Lifecycle{DB: db, Identity: holder, Ring: h.authority.KeyRing(), Version: "0.2.8-test", noAutoCheckIn: true}

	out, err := lc.CheckNow(context.Background())
	if err != nil || out.Result != ResultRevoked {
		t.Fatalf("CheckNow = %+v err=%v", out, err)
	}
	saved, err := lc.Status(context.Background())
	if err != nil || !saved.Revoked || saved.RevokedAt == nil || saved.RevokedReason != reason {
		t.Fatalf("saved lifecycle connection = %+v err=%v", saved, err)
	}
}

type memLifecycleDB struct {
	vals map[string][]byte
}

func newMemLifecycleDB() *memLifecycleDB { return &memLifecycleDB{vals: map[string][]byte{}} }
func (m *memLifecycleDB) ListInstanceSettings(context.Context) (map[string][]byte, error) {
	out := map[string][]byte{}
	for k, v := range m.vals {
		out[k] = append([]byte(nil), v...)
	}
	return out, nil
}
func (m *memLifecycleDB) PutInstanceSettings(_ context.Context, values map[string][]byte, _ string, _ store.SettingsAudit, _ bool, _ time.Time) (int, error) {
	for k, v := range values {
		m.vals[k] = append([]byte(nil), v...)
	}
	return len(values), nil
}
func (m *memLifecycleDB) GetLicenseReplacementFloor(context.Context) (*store.LicenseReplacementFloor, error) {
	return nil, nil
}
func (m *memLifecycleDB) GetInstanceLicense(context.Context) (*store.LicenseRecord, error) {
	return nil, nil
}
func (m *memLifecycleDB) InstallationTelemetry(context.Context) (int, string, error) {
	return 12, "revoked", nil
}
func (m *memLifecycleDB) RaiseLicenseOfflineAlert(context.Context, time.Time) error { return nil }
