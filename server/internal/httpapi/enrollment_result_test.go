package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeResults struct {
	*fakeDevice
	res           store.EnrollmentResult
	token, serial string
}

func (f *fakeResults) EnrollmentResult(_ context.Context, token, serial string, _ time.Time) (store.EnrollmentResult, error) {
	f.token, f.serial = token, serial
	return f.res, nil
}

func TestEnrollmentResultEndpoint(t *testing.T) {
	for _, c := range []struct {
		res  store.EnrollmentResult
		want string
	}{
		{store.EnrollmentResult{Accepted: true}, `{"result":"accepted"}`},
		{store.EnrollmentResult{Refused: "device"}, `{"result":"refused","category":"device"}`},
		{store.EnrollmentResult{}, `{"result":"pending"}`},
		{store.EnrollmentResult{Possible: "license"}, `{"result":"pending","possible":"license"}`},
	} {
		f := &fakeResults{fakeDevice: &fakeDevice{}, res: c.res}
		h := New(Options{Enrollment: f, Now: time.Now})
		rr := agentDo(h, http.MethodPost, "/v1/agent/enroll/result", `{"serial_number":"SN1"}`, "tok")
		if rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != c.want {
			t.Errorf("result = %d %s, want %s", rr.Code, rr.Body.String(), c.want)
		}
		if f.token != "tok" || f.serial != "SN1" {
			t.Errorf("store asked with %q %q", f.token, f.serial)
		}
		if rr := agentDo(h, http.MethodPost, "/v1/agent/enroll/result", `{}`, "tok"); rr.Code != http.StatusBadRequest {
			t.Errorf("without a serial = %d, want 400", rr.Code)
		}
	}
}
