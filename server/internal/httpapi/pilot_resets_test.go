package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type pilotResetStub struct {
	pilotReaderStub
	reviewedTenant string
}

func (*pilotResetStub) ListPilotResets(context.Context, string, time.Time, time.Time) ([]store.PilotResetIncident, error) {
	return []store.PilotResetIncident{}, nil
}
func (*pilotResetStub) SavePilotReset(context.Context, string, store.PilotResetIncident, store.AuditActor, time.Time) (store.PilotResetIncident, error) {
	return store.PilotResetIncident{}, store.ErrPilotResetInput
}
func (s *pilotResetStub) ReviewPilotResets(_ context.Context, tenant string, _, _ time.Time, _ store.AuditActor, _ time.Time) error {
	s.reviewedTenant = tenant
	return nil
}

func TestPilotResetReviewRole(t *testing.T) {
	for _, tc := range []struct {
		role   string
		status int
	}{{"owner", 204}, {"admin", 204}, {"viewer", 403}} {
		t.Run(tc.role, func(t *testing.T) {
			secret, err := auth.NewTOTPSecret()
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			const tenant = "00000000-0000-0000-0000-000000000011"
			fa := newFakeAuth(t, testPassword, secret, "owner")
			fa.admin.Role = tc.role
			fa.session = store.Session{AdminID: "admin-1", TenantID: tenant, Email: "owner@example.com", Role: tc.role, ExpiresAt: now.Add(time.Hour)}
			stub := &pilotResetStub{}
			h := New(Options{Auth: fa, Devices: stub, AllowedOrigins: []string{"http://localhost:5173"}, Now: func() time.Time { return now }})
			code, _ := auth.TOTPCode(secret, uint64(now.Unix()/30))
			login := loginReq(t, h, "owner@example.com", testPassword, code)
			if login.Code != 200 {
				t.Fatalf("login status = %d", login.Code)
			}
			req := httptest.NewRequest(http.MethodPut, "/v1/reports/pilot/resets/review?from=2026-11-20&to=2026-11-26", nil)
			req.AddCookie(login.Result().Cookies()[0])
			req.Header.Set("Origin", "http://localhost:5173")
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.status || (tc.status == 204 && stub.reviewedTenant != tenant) || (tc.status != 204 && stub.reviewedTenant != "") {
				t.Fatalf("status=%d tenant=%q body=%s", rr.Code, stub.reviewedTenant, rr.Body.String())
			}
		})
	}
}
