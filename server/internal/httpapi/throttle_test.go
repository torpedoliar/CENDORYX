package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
)

const testPassword = "correct horse battery staple"

// throttleHarness wires a server with a controllable clock and client address.
type throttleHarness struct {
	h     http.Handler
	auth  *fakeAuth
	now   time.Time
	code  string
	clock func() time.Time
}

func newThrottleHarness(t *testing.T, limiter *ratelimit.Limiter) *throttleHarness {
	t.Helper()
	h := &throttleHarness{now: time.Unix(1_790_000_000, 0)}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	h.auth = newFakeAuth(t, testPassword, secret, "owner")
	h.code, _ = auth.TOTPCode(secret, uint64(h.now.Unix()/30))
	h.clock = func() time.Time { return h.now }
	h.h = New(Options{Auth: h.auth, Devices: &fakeReader{}, TenantID: "unused", LoginLimiter: limiter, Now: h.clock})
	return h
}

// login posts one sign-in from a chosen client address.
func (h *throttleHarness) login(t *testing.T, client, email, password, code string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(loginRequest{Email: email, Password: password, TOTPCode: code})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(string(body)))
	req.RemoteAddr = client + ":54321"
	rr := httptest.NewRecorder()
	h.h.ServeHTTP(rr, req)
	return rr
}

func TestRepeatedFailuresLockTheAddress(t *testing.T) {
	h := newThrottleHarness(t, nil)
	for i := 1; i <= 4; i++ {
		rr := h.login(t, "10.0.0.1", "owner@example.com", "wrong", h.code)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d status = %d", i, rr.Code)
		}
		if strings.Contains(rr.Body.String(), "retry_after_seconds") {
			t.Fatalf("failure %d already advertises a lock: %s", i, rr.Body.String())
		}
	}
	// The fifth failure trips the default lock and says how long to wait.
	rr := h.login(t, "10.0.0.1", "owner@example.com", "wrong", h.code)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("fifth failure status = %d", rr.Code)
	}
	var body statusResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.RetryAfterSeconds != 60 {
		t.Fatalf("retry_after_seconds = %d, want 60", body.RetryAfterSeconds)
	}

	// A correct password must not get through while the address is locked, and the
	// credentials must not even be checked.
	lookups := h.auth.adminLookups
	rr = h.login(t, "10.0.0.1", "owner@example.com", testPassword, h.code)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("locked sign-in status = %d, want 429", rr.Code)
	}
	if h.auth.adminLookups != lookups {
		t.Fatal("a locked address must not be looked up")
	}
	if rr.Header().Get("Retry-After") == "" {
		t.Fatal("429 without Retry-After")
	}
	if len(h.auth.created) != 0 {
		t.Fatal("a locked attempt created a session")
	}
}

func TestLockGrowsWithEveryFurtherFailure(t *testing.T) {
	h := newThrottleHarness(t, nil)
	// Failures always come from a different client so the per-client budget never
	// masks what the address lock is doing.
	want := []int{0, 0, 0, 0, 60, 120, 240, 480, 900, 900}
	for i, seconds := range want {
		h.now = h.now.Add(time.Duration(i) * time.Second) // stay inside the window
		client := "10.0.1." + strconv.Itoa(i+1)
		rr := h.login(t, client, "owner@example.com", "wrong", h.code)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d status = %d body=%s", i+1, rr.Code, rr.Body.String())
		}
		var body statusResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.RetryAfterSeconds != seconds {
			t.Fatalf("failure %d retry_after_seconds = %d, want %d", i+1, body.RetryAfterSeconds, seconds)
		}
		// Clear the lock that this failure just installed, keeping the counter, so
		// the next failure is evaluated instead of being refused up front.
		key := string(auth.EmailKey("owner@example.com"))
		state := h.auth.throttles[key]
		state.LockedUntil = nil
		h.auth.throttles[key] = state
	}
}

func TestUnknownAddressIsThrottledExactlyLikeAKnownOne(t *testing.T) {
	known := newThrottleHarness(t, nil)
	unknown := newThrottleHarness(t, nil)
	for i := 1; i <= 6; i++ {
		a := known.login(t, "10.0.2.1", "owner@example.com", "wrong", known.code)
		b := unknown.login(t, "10.0.2.2", "nobody@example.com", "wrong", unknown.code)
		if a.Code != b.Code || a.Body.String() != b.Body.String() {
			t.Fatalf("attempt %d differs: known=%d %s unknown=%d %s", i, a.Code, a.Body.String(), b.Code, b.Body.String())
		}
	}
	if unknown.auth.failures("nobody@example.com") == 0 {
		t.Fatal("an unknown address must accumulate failures too")
	}
	if got := unknown.login(t, "10.0.2.2", "nobody@example.com", "wrong", unknown.code).Code; got != http.StatusTooManyRequests {
		t.Fatalf("unknown address status = %d, want 429", got)
	}
}

func TestSuccessResetsTheAddressCounter(t *testing.T) {
	h := newThrottleHarness(t, nil)
	for i := 0; i < 4; i++ {
		h.login(t, "10.0.3.1", "owner@example.com", "wrong", h.code)
	}
	if h.auth.failures("owner@example.com") != 4 {
		t.Fatalf("failures = %d, want 4", h.auth.failures("owner@example.com"))
	}
	if rr := h.login(t, "10.0.3.1", "owner@example.com", testPassword, h.code); rr.Code != http.StatusOK {
		t.Fatalf("correct sign-in status = %d body=%s", rr.Code, rr.Body.String())
	}
	if h.auth.resets != 1 || h.auth.failures("owner@example.com") != 0 {
		t.Fatalf("resets=%d failures=%d", h.auth.resets, h.auth.failures("owner@example.com"))
	}
	// The streak starts again from zero: four failures are tolerated once more.
	for i := 0; i < 4; i++ {
		if rr := h.login(t, "10.0.3.1", "owner@example.com", "wrong", h.code); rr.Code != http.StatusUnauthorized {
			t.Fatalf("post-reset failure %d status = %d", i+1, rr.Code)
		}
	}
}

func TestLockExpiresAndSignInWorksAgain(t *testing.T) {
	h := newThrottleHarness(t, nil)
	for i := 0; i < 5; i++ {
		h.login(t, "10.0.4.1", "owner@example.com", "wrong", h.code)
	}
	if rr := h.login(t, "10.0.4.1", "owner@example.com", testPassword, h.code); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status before expiry = %d", rr.Code)
	}
	h.now = h.now.Add(61 * time.Second)
	code, _ := auth.TOTPCode(h.auth.admin.TOTPSecret, uint64(h.now.Unix()/30))
	if rr := h.login(t, "10.0.4.1", "owner@example.com", testPassword, code); rr.Code != http.StatusOK {
		t.Fatalf("status after expiry = %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestStaleFailuresDoNotAccumulateIntoALock(t *testing.T) {
	h := newThrottleHarness(t, nil)
	for i := 0; i < 4; i++ {
		h.login(t, "10.0.5.1", "owner@example.com", "wrong", h.code)
	}
	// An hour and more later the streak is stale, so the next failure starts at 1.
	h.now = h.now.Add(2 * time.Hour)
	rr := h.login(t, "10.0.5.1", "owner@example.com", "wrong", h.code)
	var body statusResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.RetryAfterSeconds != 0 {
		t.Fatalf("stale streak locked the address: %d", body.RetryAfterSeconds)
	}
	if got := h.auth.failures("owner@example.com"); got != 1 {
		t.Fatalf("failures after window = %d, want 1", got)
	}
}

func TestClientBudgetStopsAFailureFlood(t *testing.T) {
	h := newThrottleHarness(t, ratelimit.New(3, 1))
	for i := 1; i <= 3; i++ {
		if rr := h.login(t, "10.0.6.1", "a"+strconv.Itoa(i)+"@example.com", "wrong", h.code); rr.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d", i, rr.Code)
		}
	}
	rr := h.login(t, "10.0.6.1", "a4@example.com", "wrong", h.code)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("fourth attempt status = %d, want 429", rr.Code)
	}
	if rr.Header().Get("Retry-After") == "" {
		t.Fatal("client limit answered without Retry-After")
	}
	// Another client keeps its own budget: one flood must not lock the office out.
	if rr := h.login(t, "10.0.6.2", "a5@example.com", "wrong", h.code); rr.Code != http.StatusUnauthorized {
		t.Fatalf("other client status = %d", rr.Code)
	}
}

func TestSuccessRestoresTheClientBudget(t *testing.T) {
	h := newThrottleHarness(t, ratelimit.New(3, 1))
	for i := 0; i < 2; i++ {
		h.login(t, "10.0.7.1", "owner@example.com", "wrong", h.code)
	}
	if rr := h.login(t, "10.0.7.1", "owner@example.com", testPassword, h.code); rr.Code != http.StatusOK {
		t.Fatalf("sign-in after two typos = %d", rr.Code)
	}
	// The budget was cleared, so two more failures are tolerated instead of one.
	for i := 0; i < 2; i++ {
		if rr := h.login(t, "10.0.7.1", "owner@example.com", "wrong", h.code); rr.Code != http.StatusUnauthorized {
			t.Fatalf("post-success failure %d status = %d", i+1, rr.Code)
		}
	}
}

func TestForwardedForIsIgnoredUnlessTheProxyIsDeclared(t *testing.T) {
	t.Run("untrusted", func(t *testing.T) {
		h := newThrottleHarness(t, ratelimit.New(2, 1))
		h.login(t, "10.0.8.1", "a@example.com", "wrong", h.code)
		h.login(t, "10.0.8.1", "b@example.com", "wrong", h.code)
		body, _ := json.Marshal(loginRequest{Email: "c@example.com", Password: "wrong", TOTPCode: h.code})
		req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(string(body)))
		req.RemoteAddr = "10.0.8.1:54321"
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		rr := httptest.NewRecorder()
		h.h.ServeHTTP(rr, req)
		if rr.Code != http.StatusTooManyRequests {
			t.Fatalf("a spoofed forwarded address reset the budget: %d", rr.Code)
		}
	})
	t.Run("trusted", func(t *testing.T) {
		h := newThrottleHarness(t, ratelimit.New(1, 1))
		// Two proxies: the host proxy appended the client, the inner one appended 10.0.8.1.
		h.h = New(Options{Auth: h.auth, Devices: &fakeReader{}, TrustProxy: true, TrustProxyHops: 2, LoginLimiter: ratelimit.New(1, 1), Now: h.clock})
		for _, forwarded := range []string{"203.0.113.9", "203.0.113.10"} {
			body, _ := json.Marshal(loginRequest{Email: "x@example.com", Password: "wrong", TOTPCode: h.code})
			req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(string(body)))
			req.RemoteAddr = "10.0.8.1:54321"
			req.Header.Set("X-Forwarded-For", forwarded+", 10.0.8.1")
			rr := httptest.NewRecorder()
			h.h.ServeHTTP(rr, req)
			if rr.Code != http.StatusUnauthorized {
				t.Fatalf("%s status = %d, want 401", forwarded, rr.Code)
			}
		}
	})
}

func TestThrottleLookupFailureFailsClosed(t *testing.T) {
	h := newThrottleHarness(t, nil)
	h.auth.throttleErr = errors.New("database is down")
	rr := h.login(t, "10.0.9.1", "owner@example.com", testPassword, h.code)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 when throttling cannot be read", rr.Code)
	}
	if h.auth.adminLookups != 0 {
		t.Fatal("credentials were checked without a working throttle")
	}
}

func TestFailureRecordingErrorStillRefusesTheAttempt(t *testing.T) {
	h := newThrottleHarness(t, nil)
	h.auth.recordErr = errors.New("write failed")
	if rr := h.login(t, "10.0.10.1", "owner@example.com", "wrong", h.code); rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 even when the counter cannot be written", rr.Code)
	}
	if rr := h.login(t, "10.0.10.1", "owner@example.com", testPassword, h.code); rr.Code != http.StatusOK {
		t.Fatalf("valid sign-in status = %d", rr.Code)
	}
}

func TestMalformedBodySpendsClientBudget(t *testing.T) {
	h := newThrottleHarness(t, ratelimit.New(2, 1))
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader("{"))
		req.RemoteAddr = "10.0.11.1:54321"
		rr := httptest.NewRecorder()
		h.h.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("malformed body %d status = %d", i+1, rr.Code)
		}
	}
	req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader("{"))
	req.RemoteAddr = "10.0.11.1:54321"
	rr := httptest.NewRecorder()
	h.h.ServeHTTP(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 after repeated malformed bodies", rr.Code)
	}
}

// The lock path is covered above; this pins the success path: one session row, one
// expiry inside the configured window.
func TestSuccessfulSignInCreatesOneSession(t *testing.T) {
	h := newThrottleHarness(t, nil)
	if rr := h.login(t, "10.0.12.1", "owner@example.com", testPassword, h.code); rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if len(h.auth.created) != 1 {
		t.Fatalf("sessions created = %d, want 1", len(h.auth.created))
	}
	if !h.auth.createdExpires.After(h.now) || h.auth.createdExpires.After(h.now.Add(9*time.Hour)) {
		t.Fatalf("session expiry = %v", h.auth.createdExpires)
	}
}
func TestInvalidLoginPolicyFallsBackToDefaults(t *testing.T) {
	// A partial policy is a programming error; New must not leave sign-in unlimited.
	h := newThrottleHarness(t, nil)
	h.h = New(Options{Auth: h.auth, Devices: &fakeReader{}, Now: h.clock, LoginPolicy: auth.LoginPolicy{MaxAttempts: 3}})
	for i := 1; i <= 4; i++ {
		h.login(t, "10.0.13.1", "owner@example.com", "wrong", h.code)
	}
	if h.auth.failures("owner@example.com") != 4 {
		t.Fatalf("failures = %d, want 4", h.auth.failures("owner@example.com"))
	}
	if state := h.auth.throttles[string(auth.EmailKey("owner@example.com"))]; state.LockedUntil != nil {
		t.Fatalf("a partial policy locked after 4 failures: %+v", state)
	}
	rr := h.login(t, "10.0.13.1", "owner@example.com", "wrong", h.code)
	var body statusResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.RetryAfterSeconds != 60 {
		t.Fatalf("defaults not applied: retry_after_seconds = %d, want 60", body.RetryAfterSeconds)
	}
}

func TestLockWriteFailureLeavesTheAddressUnlocked(t *testing.T) {
	// Documented behaviour: the attempt is still refused, but a lock that could not
	// be stored simply does not exist yet. Losing it must not turn into a 500.
	h := newThrottleHarness(t, nil)
	h.auth.lockErr = errors.New("lock write failed")
	for i := 1; i <= 5; i++ {
		rr := h.login(t, "10.0.14.1", "owner@example.com", "wrong", h.code)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i, rr.Code)
		}
		if strings.Contains(rr.Body.String(), "retry_after_seconds") {
			t.Fatalf("attempt %d claims a lock that was not stored: %s", i, rr.Body.String())
		}
	}
	rr := h.login(t, "10.0.14.1", "owner@example.com", "wrong", h.code)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 while no lock is stored", rr.Code)
	}
}

func TestClientIPOverrideDrivesTheBudget(t *testing.T) {
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	h := New(Options{
		Auth: fa, Devices: &fakeReader{}, LoginLimiter: ratelimit.New(1, 1),
		ClientIP: func(r *http.Request) string { return r.Header.Get("X-Test-Client") },
	})
	attempt := func(client string) int {
		body, _ := json.Marshal(loginRequest{Email: "a@example.com", Password: "wrong", TOTPCode: "000000"})
		req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(string(body)))
		req.Header.Set("X-Test-Client", client)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr.Code
	}
	if code := attempt("alpha"); code != http.StatusUnauthorized {
		t.Fatalf("first status = %d", code)
	}
	if code := attempt("alpha"); code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429 for the same client", code)
	}
	if code := attempt("beta"); code != http.StatusUnauthorized {
		t.Fatalf("other client status = %d, want its own budget", code)
	}
}

// A fault on our side must not spend the caller's budget, or an outage would leave every
// client throttled once the service recovers.
func TestServerFaultRefundsTheClientBudget(t *testing.T) {
	h := newThrottleHarness(t, ratelimit.New(2, 1))
	h.auth.throttleErr = errors.New("database is down")
	for i := 1; i <= 2; i++ {
		if rr := h.login(t, "10.0.15.1", "owner@example.com", "wrong", h.code); rr.Code != http.StatusInternalServerError {
			t.Fatalf("attempt %d status = %d, want 500", i, rr.Code)
		}
	}
	h.auth.throttleErr = nil
	// Both charges were refunded, so the next attempt still reaches the credentials.
	if rr := h.login(t, "10.0.15.1", "owner@example.com", "wrong", h.code); rr.Code != http.StatusUnauthorized {
		t.Fatalf("after recovery status = %d, want 401 (budget was drained by 500s)", rr.Code)
	}
}

// A client error is not refunded: malformed bodies and wrong passwords must cost.
func TestClientErrorsStayCharged(t *testing.T) {
	h := newThrottleHarness(t, ratelimit.New(2, 1))
	if rr := h.login(t, "10.0.16.1", "owner@example.com", "wrong", h.code); rr.Code != http.StatusUnauthorized {
		t.Fatalf("first status = %d", rr.Code)
	}
	if rr := h.login(t, "10.0.16.1", "nobody@example.com", "wrong", h.code); rr.Code != http.StatusUnauthorized {
		t.Fatalf("second status = %d", rr.Code)
	}
	if rr := h.login(t, "10.0.16.1", "third@example.com", "wrong", h.code); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("third status = %d, want 429 once the burst is spent", rr.Code)
	}
}
