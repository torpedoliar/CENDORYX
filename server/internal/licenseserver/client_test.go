package licenseserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
)

func TestClientActivationUsesInstallationIdentity(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	var cust Customer
	r := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "PT Activation"}, op)
	if err := json.Unmarshal(r.Body.Bytes(), &cust); r.Code != http.StatusCreated || err != nil {
		t.Fatalf("create customer: %d, %v", r.Code, err)
	}
	var code struct{ Code string }
	r = h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": cust.ID, "seats": 12, "edition": "professional", "term": "monthly", "duration_months": 1, "valid_hours": 24,
	}, op)
	if err := json.Unmarshal(r.Body.Bytes(), &code); r.Code != http.StatusCreated || err != nil || code.Code == "" {
		t.Fatalf("create code: %d, %v", r.Code, err)
	}
	pub, priv, fp := newInstKeys(t)
	id := identity.Identity{ID: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	srv := httptest.NewServer(h.handler)
	defer srv.Close()
	file, err := Activate(context.Background(), srv.URL, code.Code, id, "0.2.0", h.now, h.authority.KeyRing())
	if err != nil || file.License.Seats != 12 || file.License.InstanceID != id.ID || file.License.InstanceKeyFingerprint != fp {
		t.Fatalf("activate: %+v (%v)", file, err)
	}
	if _, err := Activate(context.Background(), srv.URL, code.Code, id, "0.2.0", h.now, h.authority.KeyRing()); err == nil {
		t.Fatal("activation code was accepted twice")
	}
}

func TestClientCheckInRejectsAlteredAndReplayedResponses(t *testing.T) {
	h := newTestHarness(t)
	pub, priv, fp := newInstKeys(t)
	id := identity.Identity{ID: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	var previous CheckInResponse
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CheckInRequest
		if r.URL.Path != "/v1/installations/checkin" || json.NewDecoder(r.Body).Decode(&req) != nil || VerifyCheckIn(req, id.Public().PublicKey, h.now) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		resp := CheckInResponse{Status: "ok", Revoked: true, CheckedInAt: h.now}
		if err := h.authority.signCheckInResponse(req, &resp); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		mu.Lock()
		calls++
		switch calls {
		case 1:
			previous = resp
		case 2:
			resp.Revoked = false
		case 3:
			resp = previous
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()
	for _, variant := range []string{"valid", "altered", "replayed"} {
		out, err := CheckIn(context.Background(), srv.URL, id, CheckInPayload{Timestamp: h.now.Format(time.RFC3339)}, h.authority.KeyRing())
		if variant == "valid" && (err != nil || !out.Revoked) {
			t.Fatalf("signed revocation rejected: %+v (%v)", out, err)
		}
		if variant != "valid" && (err == nil || out.Revoked) {
			t.Fatalf("%s response not ignored: %+v (%v)", variant, out, err)
		}
	}
}
