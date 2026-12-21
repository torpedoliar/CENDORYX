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
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func TestDeliveryStateMemStore(t *testing.T) {
	st := NewMemStore()
	runStoreParityDeliveryState(t, st, newTestHarnessWithStore(t, st))
}

// runStoreParityDeliveryState walks one installation through belum_terbit-less lifecycle:
// issued -> installed -> newer issued -> installed -> revoked, driven by signed check-ins.
func runStoreParityDeliveryState(t *testing.T, st Store, h *testHarness) {
	t.Helper()
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	var cust Customer
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Delivery Cust"}, op).Body.Bytes(), &cust)
	var codeOut struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": cust.ID, "seats": 10, "edition": "enterprise", "term": "annual", "duration_months": 12, "valid_hours": 24,
	}, op).Body.Bytes(), &codeOut)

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
	var act struct {
		IssuedLicense IssuedLicense `json:"issued_license"`
	}
	_ = json.Unmarshal(actRec.Body.Bytes(), &act)

	state := func() Installation {
		inst, err := st.GetInstallation(ctx, instID, h.now)
		if err != nil {
			t.Fatal(err)
		}
		return inst
	}
	checkIn := func(installed string, wantCode int) {
		t.Helper()
		ci, _ := SignCheckIn(CheckInPayload{
			InstanceID: instID, KeyFingerprint: fp, InstalledIssuedAt: installed, Timestamp: h.now.Format(time.RFC3339),
		}, priv)
		if rec := h.do(http.MethodPost, "/v1/installations/checkin", ci, nil); rec.Code != wantCode {
			t.Fatalf("checkin(%q) = %d %s, want %d", installed, rec.Code, rec.Body.String(), wantCode)
		}
	}

	if got := state().DeliveryState; got != "terbit_belum_diambil" {
		t.Fatalf("after issue = %q, want terbit_belum_diambil", got)
	}
	checkIn("", http.StatusOK) // legacy MDM: field omitted, nothing is confirmed
	if got := state().DeliveryState; got != "terbit_belum_diambil" {
		t.Fatalf("legacy check-in = %q, want terbit_belum_diambil", got)
	}
	checkIn("not-a-time", http.StatusBadRequest)

	first := act.IssuedLicense.IssuedAt.UTC().Format(time.RFC3339)
	checkIn(first, http.StatusOK)
	inst := state()
	if inst.DeliveryState != "terpasang" || inst.InstalledIssuedAt == nil || inst.LastCheckInAt == nil {
		t.Fatalf("after install report: state=%q installed=%v last=%v", inst.DeliveryState, inst.InstalledIssuedAt, inst.LastCheckInAt)
	}

	h.advance(time.Hour)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)
	issRec := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 20, "edition": "enterprise", "term": "annual", "months": 12,
	}), op)
	if issRec.Code != http.StatusCreated {
		t.Fatalf("issue second = %d %s", issRec.Code, issRec.Body.String())
	}
	var second IssuedLicense
	_ = json.Unmarshal(issRec.Body.Bytes(), &second)
	if got := state().DeliveryState; got != "terbit_belum_diambil" {
		t.Fatalf("newer license issued = %q, want terbit_belum_diambil", got)
	}
	checkIn(first, http.StatusOK) // still reporting the old one
	if got := state().DeliveryState; got != "terbit_belum_diambil" {
		t.Fatalf("old install reported = %q, want terbit_belum_diambil", got)
	}
	checkIn(second.IssuedAt.UTC().Format(time.RFC3339), http.StatusOK)
	if got := state().DeliveryState; got != "terpasang" {
		t.Fatalf("new install reported = %q, want terpasang", got)
	}
	h.advance(30 * time.Second)
	totpRev, _ := auth.TOTPCode(h.opTOTP, uint64(h.now.Unix()/30))
	if rec := h.do(http.MethodPost, "/v1/licenses/"+second.ID+"/revoke", map[string]any{"reason": "test", "password": h.opPass, "totp_code": totpRev}, op); rec.Code != http.StatusOK {
		t.Fatalf("revoke = %d %s", rec.Code, rec.Body.String())
	}
	if got := state().DeliveryState; got != "dicabut" {
		t.Fatalf("after revoke = %q, want dicabut", got)
	}
}

func TestDeliveryStateBelumTerbit(t *testing.T) {
	if got := deliveryState(Installation{}); got != "belum_terbit" {
		t.Fatalf("got %q", got)
	}
}

func TestCheckInDue(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { t := now.Add(-d); return &t }
	for _, c := range []struct {
		name string
		s    Connection
		want bool
	}{
		{"offline", Connection{}, false},
		{"never checked in", Connection{URL: "u"}, true},
		{"ok 1h ago", Connection{URL: "u", LastResult: ResultOK, LastCheckIn: ago(time.Hour)}, false},
		{"ok 25h ago", Connection{URL: "u", LastResult: ResultOK, LastCheckIn: ago(25 * time.Hour)}, true},
		{"pending 5m", Connection{URL: "u", LastResult: ResultPending, LastAttemptAt: ago(5 * time.Minute), LastCheckIn: ago(5 * time.Minute)}, false},
		{"pending 15m", Connection{URL: "u", LastResult: ResultPending, LastAttemptAt: ago(15 * time.Minute)}, true},
		{"revoked 5m", Connection{URL: "u", LastResult: ResultRevoked, Revoked: true, LastAttemptAt: ago(5 * time.Minute), LastCheckIn: ago(5 * time.Minute)}, false},
		{"revoked 15m", Connection{URL: "u", LastResult: ResultRevoked, Revoked: true, LastAttemptAt: ago(15 * time.Minute), LastCheckIn: ago(15 * time.Minute)}, true},
		{"unreachable 30m", Connection{URL: "u", LastResult: ResultUnreachable, LastAttemptAt: ago(30 * time.Minute)}, false},
		{"unreachable 61m", Connection{URL: "u", LastResult: ResultUnreachable, LastAttemptAt: ago(61 * time.Minute)}, true},
		{"legacy state (no result), fresh", Connection{URL: "u", LastCheckIn: ago(time.Hour)}, false},
	} {
		if got := checkInDue(c.s, now); got != c.want {
			t.Errorf("%s: due=%v want %v", c.name, got, c.want)
		}
	}
}

func TestClassifyCheckErr(t *testing.T) {
	for err, want := range map[error]string{
		ErrLicensePending:                           ResultPending,
		&ServerHTTPError{Code: 503}:                 ResultUnreachable,
		&ServerHTTPError{Code: 429}:                 ResultUnreachable,
		&ServerHTTPError{Code: 401}:                 ResultRejected,
		context.DeadlineExceeded:                    ResultUnreachable,
		errors.New("invalid check-in confirmation"): ResultRejected,
	} {
		if got := classifyCheckErr(err); got != want {
			t.Errorf("%v: got %s want %s", err, got, want)
		}
	}
}

// phase1Server answers check-ins according to mode: "pending" (no license), "down" (503) or
// "revoked". It counts requests and keeps the last one.
func phase1Server(t *testing.T, h *testHarness, mode *atomic.Value, reqs *atomic.Int32, last *atomic.Value) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		var req CheckInRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		last.Store(req)
		resp := CheckInResponse{Status: "ok", CheckedInAt: time.Now().UTC()}
		switch mode.Load().(string) {
		case "down":
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case "revoked":
			resp.Revoked = true
		}
		_ = h.authority.signCheckInResponse(req, &resp)
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCheckNowOutcomes(t *testing.T) {
	h := newTestHarness(t)
	pub, priv, fp := newInstKeys(t)
	holder := new(identity.Holder)
	holder.Set(identity.Identity{ID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", PublicKey: pub, PrivateKey: priv, Fingerprint: fp})
	var mode atomic.Value
	var reqs atomic.Int32
	var last atomic.Value
	mode.Store("pending")
	srv := phase1Server(t, h, &mode, &reqs, &last)

	issued := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	db := &fakeLifecycleDB{settings: map[string][]byte{}, instRec: &store.LicenseRecord{IssuedAt: issued}}
	lc := &Lifecycle{DB: db, Identity: holder, Ring: h.authority.KeyRing(), Version: "test", noAutoCheckIn: true}
	ctx := context.Background()

	if _, err := lc.CheckNow(ctx); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("offline CheckNow err = %v, want ErrNotConnected", err)
	}
	raw, _ := json.Marshal(Connection{URL: srv.URL})
	db.settings[statusKey] = raw
	lc.lastManual = time.Time{}

	out, err := lc.CheckNow(ctx)
	if err != nil || out.Result != ResultPending || out.Message == "" || out.At.IsZero() {
		t.Fatalf("pending: out=%+v err=%v", out, err)
	}
	s, _ := lc.Status(ctx)
	if s.LastResult != ResultPending || s.Unreachable || s.LastCheckIn == nil || s.LastAttemptAt == nil {
		t.Fatalf("pending must not be unreachable: %+v", s)
	}
	if got := last.Load().(CheckInRequest).InstalledIssuedAt; got != issued.Format(time.RFC3339) {
		t.Fatalf("installed_issued_at sent = %q", got)
	}
	// Pending is retried every 15 minutes, not hourly/daily.
	if checkInDue(s, time.Now().Add(14*time.Minute)) || !checkInDue(s, time.Now().Add(16*time.Minute)) {
		t.Fatal("pending retry cadence is not 15 minutes")
	}

	if _, err := lc.CheckNow(ctx); !errors.Is(err, ErrCheckInThrottled) {
		t.Fatalf("second immediate CheckNow err = %v, want throttled", err)
	}

	lc.lastManual = time.Time{}
	mode.Store("down")
	out, err = lc.CheckNow(ctx)
	if err != nil || out.Result != ResultUnreachable {
		t.Fatalf("down: out=%+v err=%v", out, err)
	}
	if s, _ = lc.Status(ctx); !s.Unreachable || s.LastResult != ResultUnreachable {
		t.Fatalf("down must be unreachable: %+v", s)
	}

	lc.lastManual = time.Time{}
	mode.Store("revoked")
	if out, err = lc.CheckNow(ctx); err != nil || out.Result != ResultRevoked {
		t.Fatalf("revoked: out=%+v err=%v", out, err)
	}
	if s, _ = lc.Status(ctx); s.Unreachable || !s.Revoked {
		t.Fatalf("revoked state: %+v", s)
	}
}

func TestRequestCheckInDebounce(t *testing.T) {
	h := newTestHarness(t)
	pub, priv, fp := newInstKeys(t)
	holder := new(identity.Holder)
	holder.Set(identity.Identity{ID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", PublicKey: pub, PrivateKey: priv, Fingerprint: fp})
	var mode atomic.Value
	var reqs atomic.Int32
	var last atomic.Value
	mode.Store("pending")
	srv := phase1Server(t, h, &mode, &reqs, &last)
	db := &fakeLifecycleDB{settings: map[string][]byte{}}
	raw, _ := json.Marshal(Connection{URL: srv.URL})
	db.settings[statusKey] = raw
	lc := &Lifecycle{DB: db, Identity: holder, Ring: h.authority.KeyRing(), Version: "test"}

	for i := 0; i < 5; i++ {
		lc.RequestCheckIn()
	}
	deadline := time.Now().Add(5 * time.Second)
	for reqs.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if n := reqs.Load(); n != 1 {
		t.Fatalf("5 rapid requests produced %d check-ins, want 1", n)
	}
}
