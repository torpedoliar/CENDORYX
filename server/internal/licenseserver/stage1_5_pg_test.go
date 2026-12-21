package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// TestStage1To5QueriesPGStore exercises every Stage 1-5 query path against real PostgreSQL
// and verifies MemStore vs PGStore parity for global license listing, filters, pagination,
// per-installation history, detail/file download, overview, delivery_state, trial, and void.
func TestStage1To5QueriesPGStore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	pgStore := NewPGStore(pool)
	runStage1To5Suite(t, pgStore, newTestHarnessWithStore(t, pgStore))

	// Run identical scenario against MemStore to guarantee parity across all queries.
	memStore := NewMemStore()
	runStage1To5Suite(t, memStore, newTestHarnessWithStore(t, memStore))
}

func runStage1To5Suite(t *testing.T, st Store, h *testHarness) {
	t.Helper()
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	mkCust := func(name string) Customer {
		rec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": name}, op)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create customer %s = %d %s", name, rec.Code, rec.Body.String())
		}
		var c Customer
		_ = json.Unmarshal(rec.Body.Bytes(), &c)
		return c
	}
	c1 := mkCust("PT Santos Jaya Abadi")
	c2 := mkCust("PT 100% Wildcard_Test")

	mkInst := func(custID, name string) (string, identity.Identity) {
		pub, priv, fp := newInstKeys(t)
		id := newUUIDString()
		rcRec := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{
			"customer_id": custID, "label": name, "valid_minutes": 60,
		}, op)
		if rcRec.Code != http.StatusCreated {
			t.Fatalf("reg code = %d %s", rcRec.Code, rcRec.Body.String())
		}
		var rc struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rcRec.Body.Bytes(), &rc)
		regReq, _ := SignRegistrationRequest(RegistrationPayload{
			RegistrationCode: rc.Code, InstanceID: id,
			PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
			Name: name, Platform: "linux", ServerVersion: "0.2.9", Timestamp: h.now.Format(time.RFC3339),
		}, priv)
		if rec := h.do(http.MethodPost, "/v1/installations/register", regReq, nil); rec.Code != http.StatusCreated {
			t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
		}
		return id, identity.Identity{ID: id, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	}

	inst1, ident1 := mkInst(c1.ID, "MDM-Surabaya")
	inst2, ident2 := mkInst(c2.ID, "MDM-Cabang")
	inst3, _ := mkInst(c2.ID, "MDM-BelumTerbit")

	issue := func(instID string, body map[string]any) IssuedLicense {
		rec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(body), op)
		if rec.Code != http.StatusCreated {
			t.Fatalf("issue on %s = %d %s", instID, rec.Code, rec.Body.String())
		}
		var l IssuedLicense
		_ = json.Unmarshal(rec.Body.Bytes(), &l)
		return l
	}

	// 1. Trial on inst1 + enforcement (only once per installation, forced 1-month monthly).
	licTrial := issue(inst1, map[string]any{"kind": "trial", "seats": 10, "edition": "essential", "term": "perpetual", "months": 99})
	if licTrial.Kind != LicenseKindTrial || licTrial.Term != "monthly" {
		t.Fatalf("trial license = %+v", licTrial)
	}
	if dup := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{"kind": "trial", "seats": 10, "edition": "essential"}), op); dup.Code != http.StatusConflict || !strings.Contains(dup.Body.String(), "trial_not_allowed") {
		t.Fatalf("second trial = %d %s, want 409 trial_not_allowed", dup.Code, dup.Body.String())
	}

	// Sequence of action_kinds on inst1: trial -> ubah_edisi -> tambah_seat -> perpanjang.
	h.advance(time.Hour)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	licEd := issue(inst1, map[string]any{"seats": 10, "edition": "professional", "term": "monthly", "months": 1})
	h.advance(time.Hour)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	licSeat := issue(inst1, map[string]any{"seats": 50, "edition": "professional", "term": "monthly", "months": 1})
	h.advance(time.Hour)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	licPerp := issue(inst1, map[string]any{"seats": 50, "edition": "professional", "term": "perpetual", "maintenance_months": 12})

	// Trial after regular license stays refused.
	if r := h.do(http.MethodPost, "/v1/installations/"+inst1+"/licenses", h.withOpStepUp(map[string]any{"kind": "trial", "seats": 5, "edition": "essential"}), op); r.Code != http.StatusConflict {
		t.Fatalf("trial after regular = %d, want 409", r.Code)
	}

	// inst2 gets a regular 1-month license ("baru") and reports it installed -> "terpasang", expiring in <=30d.
	licBaru := issue(inst2, map[string]any{"seats": 25, "edition": "enterprise", "term": "monthly", "months": 1})
	ci2, _ := SignCheckIn(CheckInPayload{
		InstanceID: inst2, KeyFingerprint: ident2.Fingerprint,
		ServerVersion: "0.2.9", InstalledIssuedAt: licBaru.IssuedAt.UTC().Format(time.RFC3339),
		Timestamp: h.now.Format(time.RFC3339),
	}, ident2.PrivateKey)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", ci2, nil); rec.Code != http.StatusOK {
		t.Fatalf("checkin inst2 = %d %s", rec.Code, rec.Body.String())
	}

	// Check-in inst1 with old timestamp so licPerp remains "terbit_belum_diambil".
	ci1, _ := SignCheckIn(CheckInPayload{
		InstanceID: inst1, KeyFingerprint: ident1.Fingerprint,
		ServerVersion: "0.2.9", InstalledIssuedAt: licSeat.IssuedAt.UTC().Format(time.RFC3339),
		Timestamp: h.now.Format(time.RFC3339),
	}, ident1.PrivateKey)
	if rec := h.do(http.MethodPost, "/v1/installations/checkin", ci1, nil); rec.Code != http.StatusOK {
		t.Fatalf("checkin inst1 = %d %s", rec.Code, rec.Body.String())
	}

	// Revoke licTrial (non-latest) with reason & verify returned Kind + IssuedBy match MemStore.
	h.advance(30 * time.Second)
	totpRev, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	revTrialRec := h.do(http.MethodPost, "/v1/licenses/"+licTrial.ID+"/revoke", map[string]any{
		"reason": "Trial lama di-void", "password": h.opPass, "totp_code": totpRev,
	}, op)
	if revTrialRec.Code != http.StatusOK {
		t.Fatalf("revoke trial = %d %s", revTrialRec.Code, revTrialRec.Body.String())
	}
	var revTrialOut IssuedLicense
	_ = json.Unmarshal(revTrialRec.Body.Bytes(), &revTrialOut)
	if revTrialOut.Kind != LicenseKindTrial || revTrialOut.RevokedReason != "Trial lama di-void" || revTrialOut.IssuedBy == "" {
		t.Fatalf("revoked trial fields = %+v (want Kind=trial, IssuedBy non-empty)", revTrialOut)
	}

	// 2. Per-installation history: newest-first, no signed_file, correct statuses.
	histRec := h.do(http.MethodGet, "/v1/installations/"+inst1+"/licenses", nil, op)
	if histRec.Code != http.StatusOK {
		t.Fatalf("history = %d %s", histRec.Code, histRec.Body.String())
	}
	if strings.Contains(histRec.Body.String(), "signature") {
		t.Fatal("history must redact signed_file")
	}
	var hist struct {
		Licenses []LicenseView `json:"licenses"`
	}
	_ = json.Unmarshal(histRec.Body.Bytes(), &hist)
	if len(hist.Licenses) != 4 || hist.Licenses[0].ID != licPerp.ID || hist.Licenses[0].Status != "aktif" ||
		hist.Licenses[1].Status != "digantikan" || hist.Licenses[3].Status != "dicabut" || hist.Licenses[3].Kind != LicenseKindTrial {
		t.Fatalf("unexpected installation history: %+v", hist.Licenses)
	}

	// 3. License detail + file download + delivery_state.
	detRec := h.do(http.MethodGet, "/v1/licenses/"+licPerp.ID, nil, op)
	if detRec.Code != http.StatusOK {
		t.Fatalf("detail = %d %s", detRec.Code, detRec.Body.String())
	}
	var det struct {
		License      LicenseView    `json:"license"`
		Delivery     string         `json:"delivery_state"`
		History      []LicenseEvent `json:"history"`
		Installation map[string]any `json:"installation"`
	}
	_ = json.Unmarshal(detRec.Body.Bytes(), &det)
	if det.Delivery != "terbit_belum_diambil" || len(det.License.SignedFile) == 0 || len(det.History) != 1 {
		t.Fatalf("unexpected detail for licPerp: %+v", det)
	}
	fileRec := h.do(http.MethodGet, "/v1/licenses/"+licPerp.ID+"/file", nil, op)
	if fileRec.Code != http.StatusOK || !strings.Contains(fileRec.Body.String(), "signature") {
		t.Fatalf("file download = %d", fileRec.Code)
	}

	// 4. Global GET /v1/licenses: all filters, ILIKE escaping, action_kinds, pagination.
	getGlobal := func(qs string) GlobalLicensesPage {
		rec := h.do(http.MethodGet, "/v1/licenses"+qs, nil, op)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /v1/licenses%s = %d %s", qs, rec.Code, rec.Body.String())
		}
		var page GlobalLicensesPage
		_ = json.Unmarshal(rec.Body.Bytes(), &page)
		return page
	}

	all := getGlobal("?limit=50")
	if all.Total != 5 || all.Summary.Total != 5 || all.Summary.Aktif != 2 || all.Summary.Terpasang != 1 || all.Summary.Pending != 1 || all.Summary.Dicabut != 1 || all.Summary.Digantikan != 2 {
		t.Fatalf("global summary mismatch: total=%d summary=%+v", all.Total, all.Summary)
	}
	byAction := map[string]string{}
	for _, item := range all.Licenses {
		byAction[item.ID] = item.ActionKind
	}
	if byAction[licTrial.ID] != "trial" || byAction[licEd.ID] != "ubah_edisi" || byAction[licSeat.ID] != "tambah_seat" || byAction[licPerp.ID] != "perpanjang" || byAction[licBaru.ID] != "baru" {
		t.Fatalf("action_kinds = %+v", byAction)
	}

	if p := getGlobal("?delivery_state=terpasang"); p.Total != 1 || p.Licenses[0].ID != licBaru.ID {
		t.Fatalf("delivery_state=terpasang: %+v", p)
	}
	if p := getGlobal("?delivery_state=terbit_belum_diambil"); p.Total != 1 || p.Licenses[0].ID != licPerp.ID {
		t.Fatalf("delivery_state=terbit_belum_diambil: %+v", p)
	}
	if p := getGlobal("?status=digantikan"); p.Total != 2 {
		t.Fatalf("status=digantikan total=%d, want 2", p.Total)
	}
	if p := getGlobal("?customer_id=" + c2.ID); p.Total != 1 || p.Summary.Total != 5 {
		t.Fatalf("customer_id filter: total=%d summaryTotal=%d", p.Total, p.Summary.Total)
	}
	if p := getGlobal("?expiring=perpetual"); p.Total != 1 || p.Licenses[0].ID != licPerp.ID {
		t.Fatalf("expiring=perpetual: %+v", p)
	}
	if p := getGlobal("?expiring=30d"); p.Total != 1 || p.Licenses[0].ID != licBaru.ID {
		t.Fatalf("expiring=30d: %+v", p)
	}
	// ILIKE escaping: searching "100%" must match c2 ("PT 100% Wildcard_Test"), not every row.
	if p := getGlobal("?q=100%25"); p.Total != 1 || p.Licenses[0].CustomerID != c2.ID {
		t.Fatalf("q=100%% escaped ILIKE: %+v", p)
	}
	if p := getGlobal("?q=Trial+lama+di-void"); p.Total != 1 || p.Licenses[0].ID != licTrial.ID {
		t.Fatalf("q=revoked_reason: %+v", p)
	}
	if p := getGlobal("?limit=2&offset=2"); p.Total != 5 || len(p.Licenses) != 2 || p.Limit != 2 || p.Offset != 2 {
		t.Fatalf("pagination: %+v", p)
	}

	// Advance past expiry + grace window so licBaru becomes "kedaluwarsa" and test expiring=expired.
	h.advance(50 * 24 * time.Hour)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	if p := getGlobal("?expiring=expired"); p.Total != 1 || p.Licenses[0].ID != licBaru.ID || p.Licenses[0].Status != "kedaluwarsa" {
		t.Fatalf("expiring=expired: %+v", p)
	}

	// 5. GET /v1/overview exercises ListCustomers, ListInstallations, ListRegistrationCodes, ListAudit.
	ovRec := h.do(http.MethodGet, "/v1/overview", nil, op)
	if ovRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/overview = %d %s", ovRec.Code, ovRec.Body.String())
	}
	var ov Overview
	_ = json.Unmarshal(ovRec.Body.Bytes(), &ov)
	if ov.Customers.Active != 2 || ov.Installations.Total != 3 || ov.Delivery["belum_terbit"] != 1 || ov.Delivery["terbit_belum_diambil"] != 1 {
		t.Fatalf("unexpected overview: %+v (inst3=%s)", ov, inst3)
	}

	// Ensure delivery_state transitions to "dicabut" when active latest license is revoked.
	h.advance(30 * time.Second)
	totpRev2, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	if r := h.do(http.MethodPost, "/v1/licenses/"+licPerp.ID+"/revoke", map[string]any{
		"reason": "Cabut permanen", "password": h.opPass, "totp_code": totpRev2,
	}, op); r.Code != http.StatusOK {
		t.Fatalf("revoke licPerp = %d %s", r.Code, r.Body.String())
	}
	if p := getGlobal("?status=dicabut"); p.Total != 2 {
		t.Fatalf("after revoke status=dicabut total=%d, want 2", p.Total)
	}
	// Avoid unused helper error if any direct store call needed.
	if _, err := st.GetLicense(ctx, licPerp.ID); err != nil {
		t.Fatalf("GetLicense: %v", err)
	}
}
