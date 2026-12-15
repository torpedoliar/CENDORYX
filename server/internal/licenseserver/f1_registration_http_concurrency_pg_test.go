package licenseserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// newPGHTTPSuite wires the real HTTP handler over an isolated PostgreSQL store. The
// registration limiter is widened so the test measures the claim contract, not throttling.
func newPGHTTPSuite(t *testing.T) (*testHarness, *PGStore) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	h := newTestHarnessWithStore(t, st)
	h.handler = NewHandler(Options{
		Store:               st,
		Authority:           h.authority,
		Box:                 h.box,
		SessionTTL:          8 * time.Hour,
		LoginPolicy:         auth.DefaultLoginPolicy,
		LoginLimiter:        ratelimit.New(100, 300),
		RegistrationLimiter: ratelimit.New(1000, 6000),
		Now: func() time.Time {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.now
		},
	})
	return h, st
}

// createRegistrationCodeHTTP issues a code through the operator API and returns its ID + raw code.
func createRegistrationCodeHTTP(t *testing.T, h *testHarness, op *http.Cookie, customerID string) (string, string) {
	t.Helper()
	rec := h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": customerID}, op)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create registration code = %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Code             string           `json:"code"`
		RegistrationCode RegistrationCode `json:"registration_code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode code create: %v", err)
	}
	return out.RegistrationCode.ID, out.Code
}

type httpResult struct {
	code int
	body []byte
	err  error
}

// serveJSON performs one request without t.Fatal so it is safe from goroutines.
func serveJSON(h *testHarness, method, path string, body any, cookie *http.Cookie) httpResult {
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return httpResult{err: err}
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return httpResult{code: rec.Code, body: rec.Body.Bytes()}
}

// TestRegistrationHTTPConcurrentSameCodeClaimsOnce proves through the real HTTP surface on
// PostgreSQL that N simultaneous legitimate registrations of one one-time code yield exactly
// one accepted claim; every other request is rejected atomically with 409 code_used, never a
// 500 or a second installation row.
func TestRegistrationHTTPConcurrentSameCodeClaimsOnce(t *testing.T) {
	h, st := newPGHTTPSuite(t)
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	recCust := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Concurrent Same Code"}, op)
	var cust Customer
	_ = json.Unmarshal(recCust.Body.Bytes(), &cust)
	codeID, rawCode := createRegistrationCodeHTTP(t, h, op, cust.ID)

	type attempt struct {
		request RegistrationRequest
	}
	attempts := make([]attempt, 8)
	for i := range attempts {
		pub, priv, fp := newInstKeys(t)
		payload := RegistrationPayload{
			RegistrationCode: rawCode,
			InstanceID:       newUUIDString(),
			PublicKey:        base64.StdEncoding.EncodeToString(pub),
			KeyFingerprint:   fp,
			Timestamp:        h.now.Format(time.RFC3339),
		}
		attempts[i] = attempt{request: registerInstallation(t, payload, priv)}
	}

	results := make([]httpResult, len(attempts))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = serveJSON(h, http.MethodPost, "/v1/installations/register", attempts[i].request, nil)
		}(i)
	}
	close(start)
	wg.Wait()

	accepted, rejected := 0, 0
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("attempt %d request error: %v", i, res.err)
		}
		switch res.code {
		case http.StatusCreated:
			accepted++
			resp := decodeRegistrationResponse(t, res.body)
			if err := resp.Verify(attempts[i].request, h.authority.KeyRing()); err != nil {
				t.Fatalf("winner signature does not verify: %v", err)
			}
			if resp.Installation.ID != attempts[i].request.InstanceID {
				t.Fatalf("winner installation = %s, want %s", resp.Installation.ID, attempts[i].request.InstanceID)
			}
		case http.StatusConflict:
			if !strings.Contains(string(res.body), "code_used") {
				t.Fatalf("rejected attempt %d = %d %s, want 409 code_used", i, res.code, res.body)
			}
			rejected++
		default:
			t.Fatalf("attempt %d = %d %s, want 201 or 409 code_used", i, res.code, res.body)
		}
	}
	if accepted != 1 || rejected != len(attempts)-1 {
		t.Fatalf("accepted=%d rejected=%d, want exactly one claim", accepted, rejected)
	}

	insts, err := st.ListInstallations(ctx, h.now)
	if err != nil {
		t.Fatalf("ListInstallations: %v", err)
	}
	if len(insts) != 1 {
		t.Fatalf("installations = %d, want exactly 1", len(insts))
	}
	codes, err := st.ListRegistrationCodes(ctx)
	if err != nil {
		t.Fatalf("ListRegistrationCodes: %v", err)
	}
	for _, rc := range codes {
		if rc.ID != codeID {
			continue
		}
		if rc.UsedAt == nil || rc.UsedByInstallationID != insts[0].ID {
			t.Fatalf("code usage = %+v, want used by winner %s", rc, insts[0].ID)
		}
		if rc.CodePrefix != registrationCodePrefix(rc.ID) || strings.Contains(rc.CodePrefix, rawCode[8:]) {
			t.Fatalf("code metadata prefix %q derives from secret characters", rc.CodePrefix)
		}
	}
}

// TestRegistrationHTTPConcurrentFirstWriteCustomerRace covers the first-write race across
// customers through HTTP: concurrent valid registrations of one instance ID (no row exists to
// lock) must all succeed for exactly one customer and return 409 customer_mismatch for the
// other; losing codes stay unused and no raw duplicate error escapes as 500.
func TestRegistrationHTTPConcurrentFirstWriteCustomerRace(t *testing.T) {
	h, st := newPGHTTPSuite(t)
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	createCustomer := func(name string) Customer {
		rec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": name}, op)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create customer %s = %d %s", name, rec.Code, rec.Body.String())
		}
		var c Customer
		_ = json.Unmarshal(rec.Body.Bytes(), &c)
		return c
	}
	custA := createCustomer("HTTP Race A")
	custB := createCustomer("HTTP Race B")

	pub, priv, fp := newInstKeys(t)
	instID := newUUIDString()

	const perCustomer = 4
	type claim struct {
		customerID string
		codeID     string
		request    RegistrationRequest
	}
	claims := make([]claim, 0, perCustomer*2)
	for i := 0; i < perCustomer; i++ {
		for _, cust := range []Customer{custA, custB} {
			codeID, raw := createRegistrationCodeHTTP(t, h, op, cust.ID)
			payload := RegistrationPayload{
				RegistrationCode: raw, InstanceID: instID,
				PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
				Name: "Race MDM", Platform: "linux", ServerVersion: "0.2.7",
				Timestamp: h.now.Format(time.RFC3339),
			}
			claims = append(claims, claim{
				customerID: cust.ID,
				codeID:     codeID,
				request:    registerInstallation(t, payload, priv),
			})
		}
	}

	results := make([]httpResult, len(claims))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range claims {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = serveJSON(h, http.MethodPost, "/v1/installations/register", claims[i].request, nil)
		}(i)
	}
	close(start)
	wg.Wait()

	successes := map[string]int{}
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("claim %d request error: %v", i, res.err)
		}
		switch res.code {
		case http.StatusCreated:
			successes[claims[i].customerID]++
		case http.StatusConflict:
			if !strings.Contains(string(res.body), "customer_mismatch") {
				t.Fatalf("claim %d = %d %s, want 409 customer_mismatch", i, res.code, res.body)
			}
		default:
			t.Fatalf("claim %d = %d %s, want 201 or 409 customer_mismatch", i, res.code, res.body)
		}
	}
	if len(successes) != 1 {
		t.Fatalf("successful customers = %v, want exactly one", successes)
	}
	var winnerID string
	for id, count := range successes {
		if count != perCustomer {
			t.Fatalf("winner %s accepted %d claims, want %d", id, count, perCustomer)
		}
		winnerID = id
	}

	insts, err := st.ListInstallations(ctx, h.now)
	if err != nil || len(insts) != 1 {
		t.Fatalf("ListInstallations = %d, err = %v, want 1", len(insts), err)
	}
	if insts[0].ID != instID || insts[0].CustomerID != winnerID {
		t.Fatalf("installation = %+v, want %s owned by %s", insts[0], instID, winnerID)
	}
	if insts[0].LastRegistrationStatus != "succeeded" || insts[0].LastRegistrationAt == nil {
		t.Fatalf("registration metadata missing: %+v", insts[0])
	}
	usage := map[string]bool{}
	codes, err := st.ListRegistrationCodes(ctx)
	if err != nil {
		t.Fatalf("ListRegistrationCodes: %v", err)
	}
	for _, rc := range codes {
		usage[rc.ID] = rc.UsedAt != nil
	}
	for _, c := range claims {
		if used := usage[c.codeID]; used != (c.customerID == winnerID) {
			t.Fatalf("code %s used = %v for customer %s (winner %s)", c.codeID, used, c.customerID, winnerID)
		}
	}
}

// TestRegistrationHTTPConcurrentFirstWriteKeyRace completes the first-write contract: two key
// pairs of one customer race for one new identity; one pair wins with 201, the other gets 409
// key_mismatch and its codes stay unused, and the stored fingerprint is the winner's.
func TestRegistrationHTTPConcurrentFirstWriteKeyRace(t *testing.T) {
	h, st := newPGHTTPSuite(t)
	ctx := context.Background()
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	recCust := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "HTTP Key Race"}, op)
	var cust Customer
	_ = json.Unmarshal(recCust.Body.Bytes(), &cust)

	pub1, priv1, fp1 := newInstKeys(t)
	pub2, priv2, fp2 := newInstKeys(t)
	instID := newUUIDString()

	const perKey = 3
	type claim struct {
		parity  int
		codeID  string
		request RegistrationRequest
	}
	claims := make([]claim, 0, perKey*2)
	for i := 0; i < perKey; i++ {
		for parity := 0; parity < 2; parity++ {
			codeID, raw := createRegistrationCodeHTTP(t, h, op, cust.ID)
			pubB64, priv, fp := base64.StdEncoding.EncodeToString(pub1), priv1, fp1
			if parity == 1 {
				pubB64, priv, fp = base64.StdEncoding.EncodeToString(pub2), priv2, fp2
			}
			payload := RegistrationPayload{
				RegistrationCode: raw, InstanceID: instID,
				PublicKey: pubB64, KeyFingerprint: fp,
				Timestamp: h.now.Format(time.RFC3339),
			}
			claims = append(claims, claim{parity: parity, codeID: codeID, request: registerInstallation(t, payload, priv)})
		}
	}

	results := make([]httpResult, len(claims))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range claims {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = serveJSON(h, http.MethodPost, "/v1/installations/register", claims[i].request, nil)
		}(i)
	}
	close(start)
	wg.Wait()

	winner := -1
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("claim %d request error: %v", i, res.err)
		}
		switch res.code {
		case http.StatusCreated:
			if winner >= 0 && winner != claims[i].parity {
				t.Fatalf("both key pairs accepted claims %d and %d", winner, claims[i].parity)
			}
			winner = claims[i].parity
		case http.StatusConflict:
			if !strings.Contains(string(res.body), "key_mismatch") {
				t.Fatalf("claim %d = %d %s, want 409 key_mismatch", i, res.code, res.body)
			}
		default:
			t.Fatalf("claim %d = %d %s, want 201 or 409 key_mismatch", i, res.code, res.body)
		}
	}
	if winner < 0 {
		t.Fatal("no key pair succeeded")
	}

	insts, err := st.ListInstallations(ctx, h.now)
	if err != nil || len(insts) != 1 {
		t.Fatalf("ListInstallations = %d, err = %v, want 1", len(insts), err)
	}
	wantFP := fp1
	if winner == 1 {
		wantFP = fp2
	}
	if insts[0].KeyFingerprint != wantFP {
		t.Fatalf("stored fingerprint = %s, want winner %s", insts[0].KeyFingerprint, wantFP)
	}

	accepted := 0
	usage := map[string]bool{}
	codes, err := st.ListRegistrationCodes(ctx)
	if err != nil {
		t.Fatalf("ListRegistrationCodes: %v", err)
	}
	for _, rc := range codes {
		usage[rc.ID] = rc.UsedAt != nil
	}
	for _, c := range claims {
		if c.parity == winner {
			accepted++
			if !usage[c.codeID] {
				t.Fatalf("winning code %s not marked used", c.codeID)
			}
			continue
		}
		if usage[c.codeID] {
			t.Fatalf("losing key's code %s was consumed", c.codeID)
		}
	}
	if accepted != perKey {
		t.Fatalf("winner accepted %d claims, want %d", accepted, perKey)
	}
}
