package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeSummaryReader struct {
	fakeReader
	summary store.CredentialExpiry
}

func (f *fakeSummaryReader) CredentialExpirySummary(context.Context, string) (store.CredentialExpiry, error) {
	return f.summary, nil
}

// The certificate-health card: expiries come from the server's own files, counts from the
// tenant's live credentials.
func TestCertificatesEndpoint(t *testing.T) {
	tlsExp := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	caExp := time.Date(2028, 6, 7, 8, 9, 10, 0, time.UTC)
	reader := &fakeSummaryReader{summary: store.CredentialExpiry{Live: 7, ExpiringSoon: 2, Expired: 0}}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: "owner", ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{
		Auth: fa, Devices: reader, TenantID: "00000000-0000-0000-0000-000000000011",
		ServerTLSNotAfter: &tlsExp, DeviceCANotAfter: &caExp, Now: time.Now,
	})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login = %d", login.Code)
	}
	rr := do(h, login.Result().Cookies()[0], http.MethodGet, "/v1/certificates", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var out certificatesResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.ServerTLSNotAfter == nil || *out.ServerTLSNotAfter != "2027-01-02T03:04:05Z" {
		t.Fatalf("tls=%v", out.ServerTLSNotAfter)
	}
	if out.DeviceCANotAfter == nil || *out.DeviceCANotAfter != "2028-06-07T08:09:10Z" {
		t.Fatalf("ca=%v", out.DeviceCANotAfter)
	}
	if out.LiveCredentials == nil || *out.LiveCredentials != 7 || out.ExpiringSoon == nil || *out.ExpiringSoon != 2 || out.ExpiringSoonDays != 7 {
		t.Fatalf("counts=%+v", out)
	}
}
