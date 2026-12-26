package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// fakeAgentPolicy stands in for the RLS-scoped read, so the endpoint's shape (empty policy, the
// device's own tenant/group, 401) can be checked without a database.
type fakeAgentPolicy struct {
	policy    store.PublishedPolicy
	err       error
	gotTenant string
	gotGroup  string
	calls     int
}

func (f *fakeAgentPolicy) PublishedPolicyForGroup(_ context.Context, tenantID, groupID string) (store.PublishedPolicy, error) {
	f.calls++
	f.gotTenant, f.gotGroup = tenantID, groupID
	return f.policy, f.err
}

func TestAgentPolicyRequiresADeviceCredential(t *testing.T) {
	p := &fakeAgentPolicy{}
	h := New(Options{Enrollment: &fakeDevice{}, AgentPolicy: p, Now: time.Now})
	if rr := agentDo(h, http.MethodGet, "/v1/agent/policy", "", ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("without a credential = %d, want 401", rr.Code)
	}
	h2 := New(Options{Enrollment: &fakeDevice{err: store.ErrDeviceUnauthenticated}, AgentPolicy: p, Now: time.Now})
	if rr := agentDo(h2, http.MethodGet, "/v1/agent/policy", "", "stale"); rr.Code != http.StatusUnauthorized {
		t.Fatalf("with a revoked credential = %d, want 401", rr.Code)
	}
	if p.calls != 0 {
		t.Fatalf("the store was asked %d times without an authenticated device", p.calls)
	}
}

// ADR 0067: a group with no published policy (e.g. a device moved into an empty group)
// answers an empty rule set, so the agent lifts what it had applied. Never 204 again.
func TestAgentPolicyAnswersAnEmptyPolicyWhenNothingIsPublished(t *testing.T) {
	now := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	p := &fakeAgentPolicy{err: store.ErrNoPublishedPolicy}
	h := New(Options{Enrollment: &fakeDevice{}, AgentPolicy: p, Now: func() time.Time { return now }})
	rr := agentDo(h, http.MethodGet, "/v1/agent/policy", "", "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	want := `{"policy_id":"00000000-0000-0000-0000-000000000000","version":2147483647,"published_at":"2026-12-26T08:00:00Z","rules":{}}`
	if got := strings.TrimSpace(rr.Body.String()); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestAgentPolicyReturnsItsOwnGroupsPublishedVersion(t *testing.T) {
	published := time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC)
	p := &fakeAgentPolicy{policy: store.PublishedPolicy{
		PolicyID: "00000000-0000-0000-0000-000000000401", Version: 3,
		PublishedAt: published, Rules: []byte(`{"camera":{"disabled":false}}`),
	}}
	h := New(Options{Enrollment: &fakeDevice{}, AgentPolicy: p, Now: time.Now})
	// The caller names another tenant and another group: neither may reach the store.
	rr := agentDo(h, http.MethodGet, "/v1/agent/policy?tenant_id=00000000-0000-0000-0000-000000000012&group_id=00000000-0000-0000-0000-0000000009ff", "", "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rr.Code, rr.Body.String())
	}
	var body struct {
		PolicyID    string         `json:"policy_id"`
		Version     int            `json:"version"`
		PublishedAt string         `json:"published_at"`
		Rules       map[string]any `json:"rules"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.PolicyID != p.policy.PolicyID || body.Version != 3 || body.PublishedAt != "2026-11-02T09:30:00Z" {
		t.Fatalf("body = %+v", body)
	}
	if got, ok := body.Rules["camera"].(map[string]any); !ok || got["disabled"] != false {
		t.Fatalf("rules = %v, want the policy object verbatim", body.Rules)
	}
	if p.gotTenant != "00000000-0000-0000-0000-000000000011" || p.gotGroup != "grp-1" {
		t.Fatalf("store was asked for tenant %q group %q, want the device's own", p.gotTenant, p.gotGroup)
	}
}

func TestAgentPolicyReportsStorageFailure(t *testing.T) {
	p := &fakeAgentPolicy{err: errors.New("database is down")}
	h := New(Options{Enrollment: &fakeDevice{}, AgentPolicy: p, Now: time.Now})
	rr := agentDo(h, http.MethodGet, "/v1/agent/policy", "", "cred")
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "database is down") {
		t.Fatalf("the storage error leaked to the agent: %s", rr.Body.String())
	}
}

func TestAgentPolicyIncludesHydratedAndRevokedKioskPrerequisites(t *testing.T) {
	published := time.Date(2026, 12, 3, 2, 0, 0, 0, time.UTC)
	minSDK := 26
	p := &fakeAgentPolicy{policy: store.PublishedPolicy{
		PolicyID:    "00000000-0000-0000-0000-000000000401",
		Version:     5,
		PublishedAt: published,
		Rules:       []byte(`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}],"prerequisites":[{"for_type":"package","package":"com.sli.qc","release_id":"00000000-0000-0000-0000-0000000000b1"}]}}`),
		KioskPrerequisites: []store.KioskPrerequisiteHydrated{
			{
				ReleaseID:         "00000000-0000-0000-0000-0000000000b1",
				ForType:           "package",
				Package:           "com.sli.qc",
				VersionCode:       42,
				SHA256:            strings.Repeat("a", 64),
				SizeBytes:         1024,
				SigningCertSHA256: strings.Repeat("b", 64),
				MinSDK:            &minSDK,
				URL:               "/v1/agent/apps/00000000-0000-0000-0000-0000000000b1/apk",
				Approved:          true,
			},
			{
				ReleaseID: "00000000-0000-0000-0000-0000000000b2",
				ForType:   "category",
				Category:  "notes",
				Package:   "com.sli.notes",
				Approved:  false,
			},
		},
	}}
	h := New(Options{Enrollment: &fakeDevice{}, AgentPolicy: p, Now: time.Now})
	rr := agentDo(h, http.MethodGet, "/v1/agent/policy", "", "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	var body struct {
		KioskPrerequisites []store.KioskPrerequisiteHydrated `json:"kiosk_prerequisites"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.KioskPrerequisites) != 2 {
		t.Fatalf("kiosk_prerequisites len = %d, want 2", len(body.KioskPrerequisites))
	}
	if !body.KioskPrerequisites[0].Approved || body.KioskPrerequisites[0].URL != "/v1/agent/apps/00000000-0000-0000-0000-0000000000b1/apk" {
		t.Fatalf("prereq[0] = %+v", body.KioskPrerequisites[0])
	}
	if body.KioskPrerequisites[1].Approved || body.KioskPrerequisites[1].URL != "" {
		t.Fatalf("revoked prereq[1] must have approved=false and empty url: %+v", body.KioskPrerequisites[1])
	}
}
