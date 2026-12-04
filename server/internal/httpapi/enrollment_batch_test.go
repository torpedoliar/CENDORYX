package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func TestEnrollmentBatchProgressRequiresSessionAndCapability(t *testing.T) {
	path := "/v1/enrollment-tokens/00000000-0000-0000-0000-000000000001/progress"
	for _, role := range []string{"owner", "viewer"} {
		h, _, cookie := policyServer(t, &fakePolicies{}, &fakeEnrollment{}, role)
		if rr := do(h, nil, http.MethodGet, path, ""); rr.Code != 401 {
			t.Fatalf("anonymous: %d", rr.Code)
		}
		want := 403
		if role == "owner" {
			want = 501
		}
		if rr := do(h, cookie, http.MethodGet, path, ""); rr.Code != want {
			t.Fatalf("%s: %d want %d: %s", role, rr.Code, want, strings.TrimSpace(rr.Body.String()))
		}
	}
}

// fakeBatch is the optional progress reader the handler discovers by type assertion.
type fakeBatch struct {
	*fakeEnrollment
	progress store.EnrollmentBatchProgress
	err      error
	gotID    string
}

func (f *fakeBatch) EnrollmentBatchProgress(_ context.Context, _ string, id string, _ int, _ string) (store.EnrollmentBatchProgress, error) {
	f.gotID = id
	return f.progress, errOrNil(f.err)
}

func errOrNil(err error) error { return err }

func batchServer(t *testing.T, en *fakeBatch) (http.Handler, *http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: "owner", ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Policies: &fakePolicies{}, Enrollment: en, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login = %d", login.Code)
	}
	return h, login.Result().Cookies()[0]
}

// The progress response carries token metadata and active devices only: no raw token, no
// token hash, no Wi-Fi password, and no QR payload.
func TestEnrollmentBatchProgressReturnsMetadataWithoutSecrets(t *testing.T) {
	id := "00000000-0000-0000-0000-000000000001"
	serial := "SN-1"
	seen := time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)
	max := 50
	en := &fakeBatch{fakeEnrollment: &fakeEnrollment{}, progress: store.EnrollmentBatchProgress{
		Token:             store.EnrollmentToken{ID: id, GroupID: testGroupID, UsesCount: 3, MaxUses: &max, CreatedAt: seen, WifiSSID: "Gudang"},
		ActiveDeviceCount: 2,
		Devices:           []store.EnrollmentBatchDevice{{ID: "d-1", SerialNumber: &serial, LastSeenAt: &seen}},
		RecentRejections: []store.EnrollmentRejection{{
			ID: "r-1", Category: "license", ReasonCode: "seat_limit_reached", SerialHint: "****1234", OccurredAt: seen, LastSeenAt: seen, AttemptCount: 3,
		}},
	}}
	h, cookie := batchServer(t, en)
	rr := do(h, cookie, http.MethodGet, "/v1/enrollment-tokens/"+id+"/progress", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache-control=%q", got)
	}
	body := rr.Body.String()
	for _, want := range []string{`"active_device_count":2`, `"uses_count":3`, "SN-1", "Gudang", `"rejections"`, `"seat_limit_reached"`, `"****1234"`, `"attempt_count":3`} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q: %s", want, body)
		}
	}
	for _, leaked := range []string{"token_hash", "wifi_password", `"token":"`, "provisioning"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("body leaked %q: %s", leaked, body)
		}
	}
	if en.gotID != id {
		t.Fatalf("store got id %q", en.gotID)
	}
	// Not found and a malformed id both answer 404, never a tenant-existence oracle.
	en.err = store.ErrEnrollmentNotFound
	if rr := do(h, cookie, http.MethodGet, "/v1/enrollment-tokens/"+id+"/progress", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("not found: %d", rr.Code)
	}
	en.err = nil
	if rr := do(h, cookie, http.MethodGet, "/v1/enrollment-tokens/nope/progress", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("malformed id: %d", rr.Code)
	}
}

var _ = httptest.NewRecorder
