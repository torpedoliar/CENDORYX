package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

// fakeBackend is an in-memory Central store for the HTTP surface tests.
type fakeBackend struct {
	byHash map[string]instance
	byID   map[string]instance
}

func newFake() *fakeBackend {
	return &fakeBackend{byHash: map[string]instance{}, byID: map[string]instance{}}
}

func (f *fakeBackend) register(_ context.Context, name, platform, region, keyHash string, now time.Time) (instance, error) {
	inst := instance{ID: "00000000-0000-0000-0000-00000000000" + string(rune('1'+len(f.byID))), Name: name, Platform: platform, Region: region, CreatedAt: now}
	f.byHash[keyHash] = inst
	f.byID[inst.ID] = inst
	return inst, nil
}

func (f *fakeBackend) authenticate(_ context.Context, keyHash string) (instance, error) {
	inst, ok := f.byHash[keyHash]
	if !ok {
		return instance{}, errNoInstance
	}
	return inst, nil
}

func (f *fakeBackend) instanceByID(_ context.Context, id string) (instance, error) {
	inst, ok := f.byID[id]
	if !ok {
		return instance{}, errNoInstance
	}
	return inst, nil
}

func (f *fakeBackend) reportTelemetry(context.Context, string, int, int, string, string, time.Time) error {
	return nil
}

func (f *fakeBackend) listInstances(context.Context) ([]instance, error) {
	out := []instance{}
	for _, i := range f.byID {
		out = append(out, i)
	}
	return out, nil
}

const testOperator = "operator-token-for-tests-0123456789abcdef"

func do(t *testing.T, h http.Handler, method, path, auth, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func setup(t *testing.T) (http.Handler, ed25519.PublicKey, string, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	h := newMux(newFake(), priv, testOperator)
	rec := do(t, h, "POST", "/v1/central/register", "Bearer "+testOperator,
		`{"Name":"<script>alert(1)</script>","Platform":"onprem","Region":"id-jkt"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("operator register = %d %s", rec.Code, rec.Body)
	}
	var reg struct {
		InstanceID      string `json:"instance_id"`
		RegistrationKey string `json:"registration_key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reg); err != nil {
		t.Fatal(err)
	}
	return h, pub, reg.InstanceID, reg.RegistrationKey
}

func TestRegisterRequiresOperator(t *testing.T) {
	h, _, _, key := setup(t)
	body := `{"Name":"x","Platform":"onprem"}`
	for _, auth := range []string{"", "Bearer wrong", "Bearer " + key} {
		if rec := do(t, h, "POST", "/v1/central/register", auth, body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("register with %q = %d, want 401", auth, rec.Code)
		}
	}
}

func TestInstanceKeyCannotIssueLicense(t *testing.T) {
	h, _, id, key := setup(t)
	body := `{"instance_id":"` + id + `","seats":100000,"edition":"enterprise","term":"annual","months":36}`
	if rec := do(t, h, "POST", "/v1/central/licenses", "Bearer "+key, body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("instance-key issuance = %d, want 401", rec.Code)
	}
	if rec := do(t, h, "POST", "/v1/central/licenses", "", body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous issuance = %d, want 401", rec.Code)
	}
}

func TestOperatorIssuesVerifiableLicense(t *testing.T) {
	h, pub, id, _ := setup(t)
	rec := do(t, h, "POST", "/v1/central/licenses", "Bearer "+testOperator,
		`{"instance_id":"`+id+`","seats":25,"edition":"professional","term":"annual","months":12}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("operator issuance = %d %s", rec.Code, rec.Body)
	}
	got, err := license.ParseAndVerify(rec.Body.Bytes(), pub)
	if err != nil {
		t.Fatalf("issued license does not verify: %v", err)
	}
	if got.InstanceID != id || got.Seats != 25 {
		t.Fatalf("payload = %+v", got)
	}
	if rec := do(t, h, "POST", "/v1/central/licenses", "Bearer "+testOperator,
		`{"instance_id":"00000000-0000-0000-0000-0000000000ff","seats":1,"edition":"professional","term":"annual"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown instance = %d, want 404", rec.Code)
	}
}

func TestTelemetryUsesRegistrationKey(t *testing.T) {
	h, _, _, key := setup(t)
	if rec := do(t, h, "POST", "/v1/central/telemetry", "Bearer "+key, `{"seats_used":1,"device_count":1}`); rec.Code != http.StatusOK {
		t.Fatalf("telemetry = %d", rec.Code)
	}
	if rec := do(t, h, "POST", "/v1/central/telemetry", "Bearer nope", `{}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad key telemetry = %d", rec.Code)
	}
}

func TestMonitoringViewIsGuardedAndEscaped(t *testing.T) {
	h, _, _, _ := setup(t)
	if rec := do(t, h, "GET", "/", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous monitor = %d, want 401", rec.Code)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.SetBasicAuth("owner", testOperator)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("operator monitor = %d", rec.Code)
	}
	page := rec.Body.String()
	if strings.Contains(page, "<script>alert(1)</script>") {
		t.Fatal("instance name rendered unescaped")
	}
	if !strings.Contains(page, "&lt;script&gt;") {
		t.Fatalf("escaped name missing from page: %s", page)
	}
}
