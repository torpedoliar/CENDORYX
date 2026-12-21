package licenseserver

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
)

// bareInstallation seeds a registered installation that never held a license.
func bareInstallation(t *testing.T, st *MemStore, h *testHarness, op *http.Cookie) string {
	t.Helper()
	var cust Customer
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Hist Cust"}, op).Body.Bytes(), &cust)
	pub, _, fp := newInstKeys(t)
	id := newUUIDString()
	st.mu.Lock()
	st.installations[id] = Installation{ID: id, CustomerID: cust.ID, CustomerName: cust.Name, Name: "MDM Hist",
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp, CreatedAt: h.now, UpdatedAt: h.now}
	st.mu.Unlock()
	return id
}

func TestLicenseHistoryAndTrial(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	inst := bareInstallation(t, st, h, op)
	issue := func(body map[string]any) *struct {
		Code int
		Body string
		Lic  IssuedLicense
	} {
		rec := h.do(http.MethodPost, "/v1/installations/"+inst+"/licenses", h.withOpStepUp(body), op)
		out := &struct {
			Code int
			Body string
			Lic  IssuedLicense
		}{Code: rec.Code, Body: rec.Body.String()}
		_ = json.Unmarshal(rec.Body.Bytes(), &out.Lic)
		return out
	}

	// Empty history for an unlicensed installation.
	var hist struct {
		Licenses []LicenseView `json:"licenses"`
	}
	rec := h.do(http.MethodGet, "/v1/installations/"+inst+"/licenses", nil, op)
	if rec.Code != 200 {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &hist)
	if len(hist.Licenses) != 0 {
		t.Fatalf("want empty history, got %d", len(hist.Licenses))
	}

	// Trial: the term is forced to 1 month regardless of what the caller sends.
	tr := issue(map[string]any{"kind": "trial", "seats": 3, "edition": "professional", "term": "perpetual", "months": 99})
	if tr.Code != http.StatusCreated {
		t.Fatalf("trial = %d %s", tr.Code, tr.Body)
	}
	if tr.Lic.Kind != "trial" || tr.Lic.Term != "monthly" || tr.Lic.ExpiresAt == nil || tr.Lic.ExpiresAt.After(h.now.AddDate(0, 1, 1)) {
		t.Fatalf("trial license = %+v", tr.Lic)
	}
	// A second trial and a trial on a licensed installation are both refused.
	if r := issue(map[string]any{"kind": "trial", "seats": 3, "edition": "professional"}); r.Code != http.StatusConflict || !strings.Contains(r.Body, "trial_not_allowed") {
		t.Fatalf("second trial = %d %s", r.Code, r.Body)
	}

	h.advance(time.Hour)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	reg := issue(map[string]any{"seats": 10, "edition": "enterprise", "term": "annual", "months": 12})
	if reg.Code != http.StatusCreated || reg.Lic.Kind != "" {
		t.Fatalf("regular = %d %s", reg.Code, reg.Body)
	}
	if r := issue(map[string]any{"kind": "bogus", "seats": 1, "edition": "essential", "term": "monthly"}); r.Code != http.StatusBadRequest {
		t.Fatalf("bogus kind = %d", r.Code)
	}

	// Trial after the trial was superseded stays refused (once per installation, even if it was replaced).
	if r := issue(map[string]any{"kind": "trial", "seats": 1, "edition": "essential"}); r.Code != http.StatusConflict {
		t.Fatalf("trial after regular = %d", r.Code)
	}
	// Renewing a trial into a regular annual license clears kind and supersedes the trial.
	inst2 := bareInstallation(t, st, h, op)
	tr2 := h.do(http.MethodPost, "/v1/installations/"+inst2+"/licenses", h.withOpStepUp(map[string]any{"kind": "trial", "seats": 5, "edition": "essential"}), op)
	if tr2.Code != http.StatusCreated {
		t.Fatalf("trial2 = %d %s", tr2.Code, tr2.Body.String())
	}
	h.advance(time.Hour)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	ren2 := h.do(http.MethodPost, "/v1/installations/"+inst2+"/licenses", h.withOpStepUp(map[string]any{"seats": 10, "edition": "professional", "term": "annual", "months": 12}), op)
	if ren2.Code != http.StatusCreated {
		t.Fatalf("renew trial2 = %d %s", ren2.Code, ren2.Body.String())
	}
	var ren2Lic IssuedLicense
	_ = json.Unmarshal(ren2.Body.Bytes(), &ren2Lic)
	if ren2Lic.Kind != "" || ren2Lic.Term != "annual" {
		t.Fatalf("renewed trial must become regular annual license, got kind=%q term=%q", ren2Lic.Kind, ren2Lic.Term)
	}
	if r := h.do(http.MethodPost, "/v1/installations/"+inst2+"/licenses", h.withOpStepUp(map[string]any{"kind": "trial", "seats": 5, "edition": "essential"}), op); r.Code != http.StatusConflict {
		t.Fatalf("second trial after renewal = %d, want 409", r.Code)
	}

	rec = h.do(http.MethodGet, "/v1/installations/"+inst+"/licenses", nil, op)
	_ = json.Unmarshal(rec.Body.Bytes(), &hist)
	if len(hist.Licenses) != 2 || hist.Licenses[0].ID != reg.Lic.ID || hist.Licenses[0].Status != "aktif" ||
		hist.Licenses[1].ID != tr.Lic.ID || hist.Licenses[1].Status != "digantikan" || hist.Licenses[1].Kind != "trial" {
		t.Fatalf("history = %+v", hist.Licenses)
	}
	if strings.Contains(rec.Body.String(), "signature") {
		t.Fatal("list must not carry the signed file")
	}

	// Revoke -> Dicabut; detail carries the file and the revoke event; download returns the raw file.
	h.advance(30 * time.Second)
	totpRev, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	if r := h.do(http.MethodPost, "/v1/licenses/"+reg.Lic.ID+"/revoke", map[string]any{"reason": "uji", "password": h.opPass, "totp_code": totpRev}, op); r.Code != 200 {
		t.Fatalf("revoke = %d %s", r.Code, r.Body.String())
	}
	var det struct {
		License      LicenseView    `json:"license"`
		Delivery     string         `json:"delivery_state"`
		History      []LicenseEvent `json:"history"`
		Installation map[string]any `json:"installation"`
	}
	rec = h.do(http.MethodGet, "/v1/licenses/"+reg.Lic.ID, nil, op)
	if rec.Code != 200 {
		t.Fatalf("detail = %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &det)
	if det.License.Status != "dicabut" || det.Delivery != "dicabut" || len(det.History) != 2 || det.History[1].Kind != "revoked" || len(det.License.SignedFile) == 0 {
		t.Fatalf("detail = %+v", det)
	}
	rec = h.do(http.MethodGet, "/v1/licenses/"+reg.Lic.ID+"/file", nil, op)
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") || !strings.Contains(rec.Body.String(), "signature") {
		t.Fatalf("file = %d %v", rec.Code, rec.Header())
	}
	if r := h.do(http.MethodGet, "/v1/licenses/"+newUUIDString(), nil, op); r.Code != http.StatusNotFound {
		t.Fatalf("unknown = %d", r.Code)
	}
	if r := h.do(http.MethodGet, "/v1/licenses/not-a-uuid", nil, op); r.Code != http.StatusBadRequest {
		t.Fatalf("bad id = %d", r.Code)
	}

	// RBAC: anonymous and viewer are refused.
	if r := h.do(http.MethodGet, "/v1/licenses/"+tr.Lic.ID, nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("anon = %d", r.Code)
	}
	viewer := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)
	for _, p := range []string{"/v1/licenses/" + tr.Lic.ID, "/v1/licenses/" + tr.Lic.ID + "/file", "/v1/installations/" + inst + "/licenses"} {
		if r := h.do(http.MethodGet, p, nil, viewer); r.Code != http.StatusForbidden {
			t.Fatalf("viewer %s = %d", p, r.Code)
		}
	}
}

func TestLicenseStatus(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	past := now.Add(-60 * 24 * time.Hour)
	rev := now
	for _, c := range []struct {
		l      IssuedLicense
		latest bool
		want   string
	}{
		{IssuedLicense{Term: "annual", ExpiresAt: &now}, true, "aktif"},
		{IssuedLicense{Term: "annual", ExpiresAt: &now}, false, "digantikan"},
		{IssuedLicense{Term: "annual", ExpiresAt: &past}, true, "kedaluwarsa"},
		{IssuedLicense{Term: "annual", ExpiresAt: &past}, false, "digantikan"},
		{IssuedLicense{Term: "perpetual"}, true, "aktif"},
		{IssuedLicense{Term: "annual", ExpiresAt: &now, RevokedAt: &rev}, false, "dicabut"},
	} {
		if got := licenseStatus(c.l, c.latest, now); got != c.want {
			t.Errorf("%+v latest=%v = %q want %q", c.l, c.latest, got, c.want)
		}
	}
}
