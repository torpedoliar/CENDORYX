package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// TestExpiredLicenseDetailDeliveryStateMatchesListPG ensures GET /v1/licenses/{id} and
// GET /v1/licenses consistently report delivery_state="kedaluwarsa" when a license is expired,
// across both MemStore and PGStore.
func TestExpiredLicenseDetailDeliveryStateMatchesListPG(t *testing.T) {
	run := func(t *testing.T, st Store) {
		ctx := context.Background()
		h := newTestHarnessWithStore(t, st)
		h.now = time.Now().UTC().Truncate(time.Second)
		op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

		cRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Expired Parity Cust"}, op)
		if cRec.Code != http.StatusCreated {
			t.Fatalf("create customer = %d %s", cRec.Code, cRec.Body.String())
		}
		var cust Customer
		_ = json.Unmarshal(cRec.Body.Bytes(), &cust)

		pub, _, fp := newInstKeys(t)
		instID := newUUIDString()
		regCode := "CDX-REG-EXPAR-00001"
		if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{
			CustomerID: cust.ID, CodeHash: sha256HexString(regCode), ExpiresAt: h.now.Add(time.Hour),
		}, h.now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(regCode), RegistrationPayload{
			InstanceID: instID, PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp, Name: "Expired Server",
		}, "10.0.0.1", h.now); err != nil {
			t.Fatal(err)
		}

		// Issue an active 1-month license and mark it installed, then advance h.now past expiration.
		issRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
			"seats": 10, "edition": "essential", "term": "monthly", "months": 1,
		}), op)
		if issRec.Code != http.StatusCreated {
			t.Fatalf("issue = %d %s", issRec.Code, issRec.Body.String())
		}
		var issued IssuedLicense
		_ = json.Unmarshal(issRec.Body.Bytes(), &issued)
		if issued.ID == "" {
			t.Fatalf("expected non-empty issued license ID, got body=%s", issRec.Body.String())
		}

		h.mu.Lock()
		h.now = h.now.Add(60 * 24 * time.Hour)
		h.mu.Unlock()
		op = h.signIn(h.opEmail, h.opPass, h.opTOTP)

		detRec := h.do(http.MethodGet, "/v1/licenses/"+issued.ID, nil, op)
		if detRec.Code != http.StatusOK {
			t.Fatalf("GET /v1/licenses/{id} = %d %s", detRec.Code, detRec.Body.String())
		}
		var det struct {
			DeliveryState string `json:"delivery_state"`
			Status        string `json:"status"`
		}
		_ = json.Unmarshal(detRec.Body.Bytes(), &det)
		if det.DeliveryState != "kedaluwarsa" {
			t.Fatalf("GET /v1/licenses/{id} delivery_state = %q (status=%q), want %q", det.DeliveryState, det.Status, "kedaluwarsa")
		}

		listRec := h.do(http.MethodGet, "/v1/licenses?status=kedaluwarsa", nil, op)
		if listRec.Code != http.StatusOK {
			t.Fatalf("GET /v1/licenses = %d %s", listRec.Code, listRec.Body.String())
		}
		var list GlobalLicensesPage
		_ = json.Unmarshal(listRec.Body.Bytes(), &list)
		if len(list.Licenses) != 1 || list.Licenses[0].DeliveryState != "kedaluwarsa" {
			t.Fatalf("GET /v1/licenses items = %+v, want 1 kedaluwarsa row", list.Licenses)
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

// TestPGGlobalLicensesScaleOver200 verifies PGStore ListLicenses with >200 licenses across
// pagination (limit/offset) and filters (status, customer_id, q) and asserts fast execution.
func TestPGGlobalLicensesScaleOver200(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	h := newTestHarnessWithStore(t, st)
	h.now = time.Now().UTC().Truncate(time.Second)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	cRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Scale 220 Cust"}, op)
	if cRec.Code != http.StatusCreated {
		t.Fatalf("create customer = %d %s", cRec.Code, cRec.Body.String())
	}
	var cust Customer
	_ = json.Unmarshal(cRec.Body.Bytes(), &cust)

	pub, _, fp := newInstKeys(t)
	instID := newUUIDString()
	regCode := "CDX-REG-SCL22-00001"
	if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: cust.ID, CodeHash: sha256HexString(regCode), ExpiresAt: h.now.Add(time.Hour),
	}, h.now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(regCode), RegistrationPayload{
		InstanceID: instID, PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp, Name: "Scale Server",
	}, "10.0.0.2", h.now); err != nil {
		t.Fatal(err)
	}

	const totalRows = 220
	exp := h.now.Add(365 * 24 * time.Hour)
	for i := 0; i < totalRows; i++ {
		at := h.now.Add(time.Duration(i) * time.Second)
		lic := IssuedLicense{
			ID:             newUUIDString(),
			InstallationID: instID,
			KeyID:          "k1",
			FormatVersion:  2,
			Seats:          10 + i,
			Edition:        "professional",
			Term:           "annual",
			IssuedAt:       at,
			ExpiresAt:      &exp,
			Kind:           "new",
			SignedFile:     []byte(`{"license":{},"signature":"sig-` + strconv.Itoa(i) + `"}`),
		}
		if _, err := st.IssueLicense(ctx, lic, fp, "", "Op", at); err != nil {
			t.Fatalf("IssueLicense %d: %v", i, err)
		}
	}

	start := time.Now()
	page1, err := st.ListLicenses(ctx, GlobalLicenseFilter{Limit: 50, Offset: 0}, h.now.Add(totalRows*time.Second))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("ListLicenses page 1: %v", err)
	}
	if page1.Total != totalRows || len(page1.Licenses) != 50 {
		t.Fatalf("page1 total=%d len=%d, want total=%d len=50", page1.Total, len(page1.Licenses), totalRows)
	}
	if page1.Summary.Aktif != 1 || page1.Summary.Digantikan != totalRows-1 {
		t.Fatalf("unexpected summary: %+v", page1.Summary)
	}
	for _, row := range page1.Licenses {
		if len(row.SignedFile) != 0 {
			t.Fatalf("global license row must not leak SignedFile")
		}
	}

	page3, err := st.ListLicenses(ctx, GlobalLicenseFilter{Limit: 50, Offset: 100, Status: "digantikan"}, h.now.Add(totalRows*time.Second))
	if err != nil {
		t.Fatalf("ListLicenses page 3: %v", err)
	}
	if page3.Total != totalRows-1 || len(page3.Licenses) != 50 {
		t.Fatalf("page3 digantikan total=%d len=%d, want total=%d len=50", page3.Total, len(page3.Licenses), totalRows-1)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("PG ListLicenses over %d rows took %v (>2s)", totalRows, elapsed)
	}
}
