package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// fakeExpiry serves the summary without a database; the sweeper methods exist only to
// satisfy the interface and must never be reached over HTTP.
type fakeExpiry struct {
	summary   store.CommandSummary
	err       error
	gotTenant string
	calls     int
}

func (f *fakeExpiry) CommandSummary(_ context.Context, tenantID string) (store.CommandSummary, error) {
	f.calls++
	f.gotTenant = tenantID
	return f.summary, f.err
}

func (f *fakeExpiry) ExpireCommands(context.Context, string, time.Time, int) (int, error) {
	return 0, errors.New("the sweeper does not go through HTTP")
}

func (f *fakeExpiry) ExpiryTenants(context.Context) ([]string, error) {
	return nil, errors.New("the sweeper does not go through HTTP")
}

// summaryServer builds an API with one signed-in session. It skips the password+TOTP flow
// because the route only reads the session row.
func summaryServer(t *testing.T, role string, st *fakeExpiry) (http.Handler, *http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, role)
	const token = "summary-session-token"
	fa.session = store.Session{
		AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour),
	}
	fa.created[string(auth.HashToken(token))] = true
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Expiry: st, Now: time.Now})
	return h, &http.Cookie{Name: SessionCookie, Value: token}
}

func summaryDo(h http.Handler, cookie *http.Cookie, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestCommandSummaryCountsPerStatus(t *testing.T) {
	st := &fakeExpiry{summary: store.CommandSummary{Queued: 2, Sent: 1, Succeeded: 5, Failed: 1, Expired: 3, Total: 12}}
	h, cookie := summaryServer(t, "viewer", st)
	// A tenant in the query string must be ignored: the session decides.
	rr := summaryDo(h, cookie, "/v1/commands/summary?tenant_id=00000000-0000-0000-0000-000000000012")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rr.Code, rr.Body.String())
	}
	var body commandSummaryDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := commandSummaryDTO{Queued: 2, Sent: 1, Succeeded: 5, Failed: 1, Expired: 3, Total: 12}
	if body != want {
		t.Fatalf("summary = %+v, want %+v (every status present, zero included)", body, want)
	}
	if st.gotTenant != "00000000-0000-0000-0000-000000000011" {
		t.Fatalf("tenant = %q, want the session's tenant, not the query parameter", st.gotTenant)
	}
}

func TestCommandSummaryRequiresASession(t *testing.T) {
	st := &fakeExpiry{}
	h, _ := summaryServer(t, "owner", st)
	if rr := summaryDo(h, nil, "/v1/commands/summary"); rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rr.Code)
	}
	if st.calls != 0 {
		t.Fatalf("the store was asked %d times without a session", st.calls)
	}
}

func TestCommandSummaryReportsStorageFailure(t *testing.T) {
	st := &fakeExpiry{err: errors.New("database is down")}
	h, cookie := summaryServer(t, "owner", st)
	rr := summaryDo(h, cookie, "/v1/commands/summary")
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "database is down") {
		t.Fatalf("the storage error leaked: %s", rr.Body.String())
	}
}
