package httpapi

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/pki"
	"github.com/cendoryx/cendoryx/server/internal/remote"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// ADR 0067: a device under release reaches the policy, heartbeat, signal and command poll
// only. Every other device route answers 409: a 401, 403, 404 or 410 would make the agent
// give up before it lifted its restrictions.
func TestReleasingDeviceIsRefusedOutsideTheAllowlist(t *testing.T) {
	issuer, err := pki.NewIssuerForTest()
	if err != nil {
		t.Fatal(err)
	}
	var pg *store.PG // never reached: the refusal comes before any store call
	h := New(Options{Enrollment: &fakeDevice{releasing: true}, Agent: &fakeAgent{}, Devices: pg, Apps: pg, Policies: pg,
		APKDir: t.TempDir(), DeviceIssuer: issuer, Remote: pg, RemoteHub: remote.NewHub(nil), Now: time.Now})
	for _, ep := range []struct{ method, path string }{
		{http.MethodPost, "/v1/agent/commands/c-1/ack"},
		{http.MethodPost, "/v1/agent/events"},
		{http.MethodPost, "/v1/agent/inventory"},
		{http.MethodPost, "/v1/agent/credentials/renew/begin"},
		{http.MethodPost, "/v1/agent/credentials/renew"},
		{http.MethodGet, "/v1/agent/apps/a-1/apk"},
		{http.MethodGet, "/v1/agent/files/" + strings.Repeat("a", 64)},
		{http.MethodPost, "/v1/agent/managed-config/schemas"},
		{http.MethodGet, "/v1/agent/remote-sessions/s-1/ws"},
	} {
		if rr := agentDo(h, ep.method, ep.path, `{}`, "cred"); rr.Code != http.StatusConflict {
			t.Errorf("%s %s = %d %s, want 409", ep.method, ep.path, rr.Code, rr.Body.String())
		}
	}
}

func TestReleasingDeviceGetsNothingToRead(t *testing.T) {
	policy := &fakeAgentPolicy{policy: store.PublishedPolicy{Version: 9, Rules: []byte(`{"camera":{"disabled":true}}`)}}
	agent := &fakeAgent{commands: []store.AgentCommand{{ID: "c-1", Type: "lock"}}}
	h := New(Options{Enrollment: &fakeDevice{releasing: true}, Agent: agent, AgentPolicy: policy, Now: time.Now})
	rr := agentDo(h, http.MethodGet, "/v1/agent/policy", "", "cred")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"version":2147483647`) || !strings.Contains(rr.Body.String(), `"rules":{}`) || policy.calls != 0 {
		t.Fatalf("policy = %d %s (store reads %d), want the empty policy unread", rr.Code, rr.Body.String(), policy.calls)
	}
	rr = agentDo(h, http.MethodGet, "/v1/agent/commands", "", "cred")
	if rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != `{"commands":[]}` {
		t.Fatalf("commands = %d %s, want none", rr.Code, rr.Body.String())
	}
}

// Only the current report of a releasing device, with the empty policy fully applied,
// confirms the release.
func TestHeartbeatConfirmsAReleaseOnlyWhenTheEmptyPolicyIsApplied(t *testing.T) {
	const marker = `"applied_policy_version":2147483647`
	for _, c := range []struct {
		name      string
		releasing bool
		body      string
		want      bool
	}{
		{"applied", true, `{` + marker + `,"policy_apply_state":"applied"}`, true},
		{"partial", true, `{` + marker + `,"policy_apply_state":"partial"}`, false},
		{"late report of v9", true, `{"applied_policy_version":9,"policy_apply_state":"applied"}`, false},
		{"version 0", true, `{"applied_policy_version":0,"policy_apply_state":"applied"}`, false},
		{"seen only", true, `{"policy_version_seen":2147483647}`, false},
		{"no state", true, `{` + marker + `}`, false},
		{"not releasing", false, `{` + marker + `,"policy_apply_state":"applied"}`, false},
	} {
		agent := &fakeAgent{}
		h := New(Options{Enrollment: &fakeDevice{releasing: c.releasing}, Agent: agent, Now: time.Now})
		if rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", c.body, "cred"); rr.Code != http.StatusOK {
			t.Fatalf("%s: status %d %s", c.name, rr.Code, rr.Body.String())
		}
		if agent.hb.ReleaseConfirmed != c.want {
			t.Errorf("%s: ReleaseConfirmed = %v, want %v", c.name, agent.hb.ReleaseConfirmed, c.want)
		}
	}
}
