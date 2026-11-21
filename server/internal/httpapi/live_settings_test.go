package httpapi

import (
	"net/http"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
)

type fakeLive struct {
	ttl    time.Duration
	policy auth.LoginPolicy
}

func (f *fakeLive) SessionTTL() time.Duration     { return f.ttl }
func (f *fakeLive) LoginPolicy() auth.LoginPolicy { return f.policy }

// The session length set in the dashboard applies to the next sign-in without rebuilding
// the handler (pilot plan Task 1); an unusable live value falls back to the static one.
func TestLiveSessionLengthAppliesWithoutARestart(t *testing.T) {
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	live := &fakeLive{ttl: 2 * time.Hour, policy: auth.DefaultLoginPolicy}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Now: time.Now, SessionTTL: 8 * time.Hour, Live: live})
	maxAge := func() int {
		t.Helper()
		code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
		rr := loginReq(t, h, "owner@example.com", testPassword, code)
		if rr.Code != http.StatusOK {
			t.Fatalf("login = %d %s", rr.Code, rr.Body.String())
		}
		for _, c := range rr.Result().Cookies() {
			if c.Name == SessionCookie {
				return c.MaxAge
			}
		}
		t.Fatal("no session cookie")
		return 0
	}
	if got := maxAge(); got != 7200 {
		t.Fatalf("session max-age = %d, want 7200 from the live setting", got)
	}
	live.ttl = 3 * time.Hour
	if got := maxAge(); got != 10800 {
		t.Fatalf("after the change max-age = %d, want 10800", got)
	}
	live.ttl = 0
	if got := maxAge(); got != 8*3600 {
		t.Fatalf("an unusable live value gave %d, want the static 28800", got)
	}
}
