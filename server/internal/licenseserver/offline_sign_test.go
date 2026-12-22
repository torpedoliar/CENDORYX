package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// POST /v1/offline/sign must change the installation through one plan/transaction:
// a failing plan leaves the package and set untouched, and the operator's step-up and
// downgrade acknowledgement are required (ADR 0066 §5 & §5.1 rule 8).

type offlineSignEnv struct {
	t     *testing.T
	h     *testHarness
	st    Store
	req   OfflineLicenseRequest
	op    *http.Cookie
	inst  string
	cust  string
	seats int
}

func newOfflineSignEnv(t *testing.T, st Store) *offlineSignEnv {
	h := newTestHarnessWithStore(t, st)
	ctx := context.Background()
	e := &offlineSignEnv{t: t, h: h, st: st, op: h.signIn(h.opEmail, h.opPass, h.opTOTP)}
	e.cust = e.newCustomer("Offline Co")
	pub, priv, fp := newInstKeys(t)
	id := identity.Identity{ID: newUUIDString(), PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	regCode := "CDX-REG-OFFL-" + strings.ToUpper(id.ID[:8]) + "-1"
	if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{CustomerID: e.cust, CodeHash: sha256HexString(regCode), ExpiresAt: h.now.Add(time.Hour)}, h.now); err != nil {
		t.Fatal(err)
	}
	req, err := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: regCode, InstanceID: id.ID, PublicKey: base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint: fp, Name: "offline", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if rec := h.do(http.MethodPost, "/v1/installations/register", req, nil); rec.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
	}
	off, err := ExportOfflineRequest(id, "0.3.0", h.now)
	if err != nil {
		t.Fatal(err)
	}
	e.req, e.inst = off, id.ID
	return e
}

func (e *offlineSignEnv) newCustomer(name string) string {
	e.t.Helper()
	rec := e.h.do(http.MethodPost, "/v1/customers", map[string]string{"name": name}, e.op)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("create customer = %d %s", rec.Code, rec.Body.String())
	}
	var c Customer
	if err := json.Unmarshal(rec.Body.Bytes(), &c); err != nil {
		e.t.Fatal(err)
	}
	return c.ID
}

func (e *offlineSignEnv) sign(body map[string]any, stepUp bool) *httptest.ResponseRecorder {
	e.t.Helper()
	b := map[string]any{"customer_id": e.cust, "request": e.req}
	for k, v := range body {
		b[k] = v
	}
	if stepUp {
		b = e.h.withOpStepUp(b)
	}
	return e.h.do(http.MethodPost, "/v1/offline/sign", b, e.op)
}

// markV3 makes the installation a v3-capable MDM (as a check-in with license
// capability headers would) so the offline sign takes the set path.
func (e *offlineSignEnv) markV3() {
	e.t.Helper()
	if _, err := e.st.RecordCheckInWithCaps(context.Background(), CheckInPayload{
		InstanceID: e.inst, KeyFingerprint: e.req.KeyFingerprint, ServerVersion: "0.3.0",
	}, "10.0.0.1", nil, &VerifiedLicenseCaps{LicenseFormats: []int{3}, SupportsV3: true}, e.h.now, nil, nil); err != nil {
		e.t.Fatalf("check-in: %v", err)
	}
}

// state summarizes what the installation holds: the set sequence and the active
// package kinds, editions and seats, so any partial write shows up as a difference.
func (e *offlineSignEnv) state() string {
	e.t.Helper()
	ctx := context.Background()
	latest, err := e.st.LatestLicenseSet(ctx, e.inst)
	if err != nil {
		e.t.Fatal(err)
	}
	pkgs, err := e.st.ListLicensePackages(ctx, e.inst)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]any{}
	if latest != nil {
		out["set"] = latest.Sequence
	}
	var active, ended []string
	for _, p := range pkgs {
		desc := p.Kind + ":" + p.Edition
		if p.EndedAt == nil {
			active = append(active, desc)
		} else {
			ended = append(ended, desc)
		}
	}
	slices.Sort(active)
	slices.Sort(ended)
	out["active"], out["ended"] = active, ended
	raw, _ := json.Marshal(out)
	return string(raw)
}

func runOfflineSignSuite(t *testing.T, st Store) {
	e := newOfflineSignEnv(t, st)
	e.markV3()

	// Step-up is required: without it nothing is issued.
	if rec := e.sign(map[string]any{"seats": 20, "edition": "professional", "term": "annual", "months": 12}, false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("offline sign without step-up = %d %s, want 401", rec.Code, rec.Body.String())
	}
	if rec := e.sign(map[string]any{"seats": 20, "edition": "professional", "term": "annual", "months": 12}, true); rec.Code != http.StatusCreated {
		t.Fatalf("offline sign with step-up = %d %s, want 201", rec.Code, rec.Body.String())
	}
	before := e.state()

	// A rejected change (seats 0) must leave the stored package and set exactly as they were.
	if rec := e.sign(map[string]any{"seats": 0, "edition": "professional", "term": "annual", "months": 12}, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("offline sign seats=0 = %d %s, want 400", rec.Code, rec.Body.String())
	}
	if after := e.state(); after != before {
		t.Fatalf("rejected offline sign changed state: %s -> %s", before, after)
	}

	// A downgrade without acknowledge_downgrade is refused with the plan preview and
	// changes nothing.
	rec := e.sign(map[string]any{"seats": 5, "edition": "essential", "term": "annual", "months": 12}, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("downgrade without ack = %d %s, want 409", rec.Code, rec.Body.String())
	}
	var conflict struct {
		Error string      `json:"error"`
		Plan  LicensePlan `json:"plan"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &conflict)
	if conflict.Error != "downgrade_requires_confirm" || !slices.Contains(conflict.Plan.Requires, "acknowledge_downgrade") {
		t.Fatalf("downgrade conflict = %q requires %v, want downgrade_requires_confirm/acknowledge_downgrade", conflict.Error, conflict.Plan.Requires)
	}
	if after := e.state(); after != before {
		t.Fatalf("refused downgrade changed state: %s -> %s", before, after)
	}

	// With the acknowledgement the downgrade is applied.
	if rec := e.sign(map[string]any{"seats": 5, "edition": "essential", "term": "annual", "months": 12, "acknowledge_downgrade": true}, true); rec.Code != http.StatusCreated {
		t.Fatalf("downgrade with ack = %d %s, want 201", rec.Code, rec.Body.String())
	}
	if after := e.state(); after == before {
		t.Fatalf("acknowledged downgrade did not change the set (%s)", after)
	}

	// A stale expected_plan_hash is refused with plan_changed and changes nothing.
	before = e.state()
	rec = e.sign(map[string]any{"seats": 20, "edition": "professional", "term": "annual", "months": 12, "expected_plan_hash": "0000000000000000"}, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("offline sign with stale plan hash = %d %s, want 409", rec.Code, rec.Body.String())
	}
	if after := e.state(); after != before {
		t.Fatalf("stale plan hash changed state: %s -> %s", before, after)
	}

	// A term-family change replaces the base in one plan and succeeds.
	if rec := e.sign(map[string]any{"seats": 20, "edition": "professional", "term": "perpetual", "maintenance_months": 12}, true); rec.Code != http.StatusCreated {
		t.Fatalf("offline sign term change = %d %s", rec.Code, rec.Body.String())
	}

	// A term change that also lowers seats and edition is a downgrade: it needs the
	// acknowledgement and changes nothing without it.
	before = e.state()
	rec = e.sign(map[string]any{"seats": 5, "edition": "essential", "term": "annual", "months": 12}, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("term change downgrade without ack = %d %s, want 409", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &conflict)
	if conflict.Error != "downgrade_requires_confirm" || !slices.Contains(conflict.Plan.Requires, "acknowledge_downgrade") {
		t.Fatalf("term change conflict = %q requires %v, want downgrade_requires_confirm/acknowledge_downgrade", conflict.Error, conflict.Plan.Requires)
	}
	if after := e.state(); after != before {
		t.Fatalf("refused term-change downgrade changed state: %s -> %s", before, after)
	}
}

func TestOfflineSignAtomicMem(t *testing.T) {
	runOfflineSignSuite(t, NewMemStore())
}

func TestOfflineSignAtomicPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	runOfflineSignSuite(t, NewPGStore(pool))
}

// The v2 offline branch validates its input before step-up, so a 400 does not consume
// the operator's TOTP step; the step-up is still required before signing.
func TestOfflineSignV2ValidationBeforeStepUpMem(t *testing.T) {
	h := newTestHarness(t)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	cust := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "V2 Co"}, op)
	var c Customer
	_ = json.Unmarshal(cust.Body.Bytes(), &c)
	pub, priv, fp := newInstKeys(t)
	off, err := ExportOfflineRequest(identity.Identity{ID: newUUIDString(), PublicKey: pub, PrivateKey: priv, Fingerprint: fp}, "0.2.0", h.now)
	if err != nil {
		t.Fatal(err)
	}
	// Both requests carry the SAME TOTP step: if the invalid one consumed it, the
	// valid one is a replay and fails 401.
	h.advance(30 * time.Second)
	h.mu.Lock()
	step := uint64(h.now.Unix() / 30)
	h.mu.Unlock()
	code, err := auth.TOTPCode(h.opTOTP, step)
	if err != nil {
		t.Fatal(err)
	}
	invalid := map[string]any{"customer_id": c.ID, "seats": 10, "edition": "enterprise", "term": "annual", "months": 121, "request": off, "password": h.opPass, "totp_code": code}
	if rec := h.do(http.MethodPost, "/v1/offline/sign", invalid, op); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid v2 offline sign = %d %s, want 400", rec.Code, rec.Body.String())
	}
	valid := map[string]any{"customer_id": c.ID, "seats": 10, "edition": "enterprise", "term": "annual", "months": 12, "request": off, "password": h.opPass, "totp_code": code}
	if rec := h.do(http.MethodPost, "/v1/offline/sign", valid, op); rec.Code != http.StatusCreated {
		t.Fatalf("valid v2 offline sign with the same TOTP step after a 400 = %d %s, want 201", rec.Code, rec.Body.String())
	}
	// Without step-up nothing is signed.
	if rec := h.do(http.MethodPost, "/v1/offline/sign", valid, op); rec.Code != http.StatusUnauthorized {
		t.Fatalf("v2 offline sign without step-up = %d %s, want 401", rec.Code, rec.Body.String())
	}
}
