package httpapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

// fakeDevice is an EnrollmentStore whose credential always resolves, so the agent handlers
// can be exercised without a database.
type fakeDevice struct {
	err         error
	nonceErr    error
	deviceNonce string
	releasing   bool
	issuedCert  *store.DeviceCertificate
}

var errNonceUsed = errors.New("device nonce already used")

func (f *fakeDevice) AuthenticateDevice(context.Context, string, time.Time) (store.EnrolledDevice, error) {
	if f.err != nil {
		return store.EnrolledDevice{}, f.err
	}
	return store.EnrolledDevice{Releasing: f.releasing, DeviceID: "dev-1", TenantID: "00000000-0000-0000-0000-000000000011", GroupID: "grp-1", DeviceMode: "shared_login"}, nil
}
func (f *fakeDevice) AuthenticateDeviceByCert(context.Context, []byte, time.Time) (store.EnrolledDevice, error) {
	if f.err != nil {
		return store.EnrolledDevice{}, f.err
	}
	return store.EnrolledDevice{Releasing: f.releasing, DeviceID: "dev-1", TenantID: "00000000-0000-0000-0000-000000000011", GroupID: "grp-1", DeviceMode: "shared_login"}, nil
}
func (f *fakeDevice) BeginDeviceNonce(context.Context, string, string, time.Time) (string, time.Time, error) {
	return f.deviceNonce, time.Now().Add(10 * time.Minute), nil
}
func (f *fakeDevice) ConsumeDeviceNonce(context.Context, string, string, string, time.Time) error {
	return f.nonceErr
}
func (f *fakeDevice) IssueDeviceCertificate(_ context.Context, _, _ string, cert store.DeviceCertificate, _ time.Time) error {
	f.issuedCert = &cert
	return f.err
}
func (f *fakeDevice) BeginEnrollmentNonce(context.Context, string, time.Time) (string, time.Time, error) {
	return "nonce-1", time.Now().Add(10 * time.Minute), f.err
}
func (f *fakeDevice) ConsumeEnrollmentNonce(context.Context, string, string, time.Time) error {
	return f.err
}

func (f *fakeDevice) EnrollDevice(context.Context, string, store.EnrollmentRequest, time.Time) (store.EnrolledDevice, error) {
	return store.EnrolledDevice{}, errors.New("not used")
}
func (f *fakeDevice) IssueEnrollmentToken(context.Context, string, store.IssueEnrollment, time.Time, store.AuditActor) (store.EnrollmentToken, error) {
	return store.EnrollmentToken{}, errors.New("not used")
}
func (f *fakeDevice) IssueEnrollmentTokens(context.Context, string, []store.IssueEnrollment, time.Time, store.AuditActor) ([]store.EnrollmentToken, error) {
	return nil, errors.New("not used")
}
func (f *fakeDevice) ListEnrollmentTokens(context.Context, string, int, string) (store.EnrollmentPage, error) {
	return store.EnrollmentPage{}, errors.New("not used")
}
func (f *fakeDevice) RevokeEnrollmentToken(context.Context, string, string, time.Time, store.AuditActor) (store.EnrollmentToken, error) {
	return store.EnrollmentToken{}, errors.New("not used")
}
func (f *fakeDevice) RedeemEnrollmentToken(context.Context, string, time.Time) (store.Redemption, error) {
	return store.Redemption{}, errors.New("not used")
}

type fakeAgent struct {
	hb       store.Heartbeat
	commands []store.AgentCommand
	claimN   int
	ackErr   error
	gotID    string
	gotDev   string
	apps     []store.AppInfo
}

func (f *fakeAgent) RecordHeartbeat(_ context.Context, _, deviceID string, hb store.Heartbeat, _ time.Time) error {
	f.hb, f.gotDev = hb, deviceID
	return nil
}
func (f *fakeAgent) ClaimCommands(_ context.Context, _, _ string, limit int, _ time.Time) ([]store.AgentCommand, error) {
	f.claimN = limit
	return f.commands, nil
}
func (f *fakeAgent) AcknowledgeCommand(_ context.Context, _, deviceID, id, result, _ string, _ time.Time) (store.AgentCommand, error) {
	f.gotID = id
	if f.ackErr != nil {
		return store.AgentCommand{}, f.ackErr
	}
	return store.AgentCommand{ID: id, DeviceID: deviceID, Type: "message", Status: result, CreatedAt: time.Now(), ExpiresAt: time.Now()}, nil
}
func (f *fakeAgent) SignalReasons(_ context.Context, _, _ string, cur store.Cursor) ([]string, store.Cursor, error) {
	return []string{}, store.Cursor{SignalSeq: 7, PolicyVersion: 1, GroupID: "grp"}, nil
}
func (f *fakeAgent) UploadEvents(_ context.Context, _, _ string, events []store.AgentEvent, _ time.Time) ([]store.EventResult, int64, error) {
	out := make([]store.EventResult, 0, len(events))
	for _, e := range events {
		out = append(out, store.EventResult{ClientEventID: e.ClientEventID, Disposition: store.EventAccepted})
	}
	return out, 0, nil
}
func (f *fakeAgent) ReplaceApps(_ context.Context, _, _ string, apps []store.AppInfo, _ time.Time) (int, error) {
	f.apps = apps
	return len(apps), nil
}
func (f *fakeAgent) ListApps(_ context.Context, _, _ string) ([]store.AppInfo, error) {
	return f.apps, nil
}

func agentDo(h http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestAgentEndpointsRequireADeviceCredential(t *testing.T) {
	for _, ep := range []struct{ method, path string }{
		{http.MethodPost, "/v1/agent/heartbeat"},
		{http.MethodGet, "/v1/agent/commands"},
		{http.MethodPost, "/v1/agent/commands/c-1/ack"},
		{http.MethodPost, "/v1/agent/signal"},
		{http.MethodPost, "/v1/agent/events"},
		{http.MethodPost, "/v1/agent/inventory"},
	} {
		h := New(Options{Enrollment: &fakeDevice{}, Agent: &fakeAgent{}, Now: time.Now})
		if rr := agentDo(h, ep.method, ep.path, `{}`, ""); rr.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without a credential = %d, want 401", ep.method, ep.path, rr.Code)
		}
		h2 := New(Options{Enrollment: &fakeDevice{err: store.ErrDeviceUnauthenticated}, Agent: &fakeAgent{}, Now: time.Now})
		if rr := agentDo(h2, ep.method, ep.path, `{}`, "stale"); rr.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s with a bad credential = %d, want 401", ep.method, ep.path, rr.Code)
		}
	}
}

func TestHeartbeatStoresWhatWasReported(t *testing.T) {
	ag := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat",
		`{"battery_percent":73,"storage_free_bytes":1024,"agent_version":"0.2.0"}`, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rr.Code, rr.Body.String())
	}
	if ag.gotDev != "dev-1" || ag.hb.BatteryPercent == nil || *ag.hb.BatteryPercent != 73 || ag.hb.AgentVersion != "0.2.0" {
		t.Fatalf("heartbeat did not reach the store: %+v (device %q)", ag.hb, ag.gotDev)
	}
	for _, bad := range []string{`{"battery_percent":101}`, `{"battery_percent":-1}`, `{"storage_free_bytes":-5}`} {
		if rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", bad, "cred"); rr.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400", bad, rr.Code)
		}
	}
}

func TestHeartbeatWithoutABodyStillRecordsPresence(t *testing.T) {
	ag := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	if rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", "", "cred"); rr.Code != http.StatusOK {
		t.Fatalf("empty heartbeat = %d, want 200", rr.Code)
	}
	if ag.hb.BatteryPercent != nil || ag.hb.AgentVersion != "" {
		t.Fatalf("an empty heartbeat invented facts: %+v", ag.hb)
	}
	if len(ag.hb.AgentCapabilities) != 0 {
		t.Fatalf("empty heartbeat must report empty capabilities, got %+v", ag.hb.AgentCapabilities)
	}
}

func TestHeartbeatValidatesAndDeduplicatesCapabilities(t *testing.T) {
	ag := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat",
		`{"agent_capabilities":["kiosk_categories_v1","kiosk_categories_v1","other_cap_2"]}`, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("valid capabilities = %d %s", rr.Code, rr.Body.String())
	}
	if len(ag.hb.AgentCapabilities) != 2 || ag.hb.AgentCapabilities[0] != "kiosk_categories_v1" || ag.hb.AgentCapabilities[1] != "other_cap_2" {
		t.Fatalf("deduped capabilities = %+v", ag.hb.AgentCapabilities)
	}

	// Absent or empty overwrites to empty slice (fail-closed, never nil/preserved).
	if rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{"battery_percent":80}`, "cred"); rr.Code != http.StatusOK {
		t.Fatalf("absent capabilities = %d", rr.Code)
	}
	if ag.hb.AgentCapabilities == nil || len(ag.hb.AgentCapabilities) != 0 {
		t.Fatalf("absent capabilities = %#v, want non-nil empty slice", ag.hb.AgentCapabilities)
	}

	// Invalid format or > 32 entries must fail 400.
	for _, bad := range []string{
		`{"agent_capabilities":["BadCap"]}`,
		`{"agent_capabilities":["1bad"]}`,
		`{"agent_capabilities":[""]}`,
		`{"agent_capabilities":["` + strings.Repeat("a", 65) + `"]}`,
		`{"agent_capabilities":[` + strings.TrimSuffix(strings.Repeat(`"cap_x",`, 33), ",") + `]}`,
	} {
		if rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", bad, "cred"); rr.Code != http.StatusBadRequest {
			t.Fatalf("bad capabilities %s = %d, want 400", bad, rr.Code)
		}
	}
}

// The heartbeat answer names the device's custody mode so the agent only offers named
// Check In on shared_login groups (ADR 0009).
func TestHeartbeatCarriesDeviceMode(t *testing.T) {
	h := New(Options{Enrollment: &fakeDevice{}, Agent: &fakeAgent{}, Now: time.Now})
	rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", "", "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"device_mode":"shared_login"`) {
		t.Fatalf("heartbeat response must carry device_mode: %s", rr.Body.String())
	}
}

func TestClaimCommandsClampsTheLimit(t *testing.T) {
	ag := &fakeAgent{commands: []store.AgentCommand{{ID: "c-1", Type: "message", Payload: map[string]any{"text": "hi"}, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}}}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	rr := agentDo(h, http.MethodGet, "/v1/agent/commands?limit=500", "", "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rr.Code, rr.Body.String())
	}
	if ag.claimN != 50 {
		t.Fatalf("limit reached the store as %d, want the 50 clamp", ag.claimN)
	}
	if !strings.Contains(rr.Body.String(), `"id":"c-1"`) || !strings.Contains(rr.Body.String(), `"text":"hi"`) {
		t.Fatalf("unexpected body: %s", rr.Body.String())
	}
	if rr := agentDo(h, http.MethodGet, "/v1/agent/commands?limit=0", "", "cred"); rr.Code != http.StatusBadRequest {
		t.Fatalf("limit=0 = %d, want 400", rr.Code)
	}
}

func TestAckCommandMapsOutcomes(t *testing.T) {
	ag := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	rr := agentDo(h, http.MethodPost, "/v1/agent/commands/c-1/ack", `{"result":"succeeded"}`, "cred")
	if rr.Code != http.StatusOK || ag.gotID != "c-1" {
		t.Fatalf("status = %d id = %q, want 200 and c-1", rr.Code, ag.gotID)
	}
	var dto struct {
		ID       string `json:"id"`
		DeviceID string `json:"device_id"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &dto); err != nil {
		t.Fatalf("decode ack body: %v (%s)", err, rr.Body.String())
	}
	if dto.ID != "c-1" || dto.DeviceID != "dev-1" || dto.Status != "succeeded" {
		t.Fatalf("ack dto = %+v, want id=c-1 device_id=dev-1 status=succeeded", dto)
	}
	ag.ackErr = store.ErrCommandResult
	if rr := agentDo(h, http.MethodPost, "/v1/agent/commands/c-1/ack", `{"result":"maybe"}`, "cred"); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad result = %d, want 400", rr.Code)
	}
	ag.ackErr = store.ErrCommandNotFound
	if rr := agentDo(h, http.MethodPost, "/v1/agent/commands/c-1/ack", `{"result":"succeeded"}`, "cred"); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown command = %d, want 404", rr.Code)
	}
	ag.ackErr = store.ErrCommandConflict
	if rr := agentDo(h, http.MethodPost, "/v1/agent/commands/c-1/ack", `{"result":"succeeded"}`, "cred"); rr.Code != http.StatusConflict {
		t.Fatalf("conflicting command = %d, want 409", rr.Code)
	}
}

func TestAckCommandIdempotencyAndConflicts(t *testing.T) {
	baseNow := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	now := baseNow
	states := map[string]ackState{
		"w-ok":           {deviceID: "dev-1", status: "sent", expiresAt: baseNow.Add(time.Minute)},
		"w-sent-expired": {deviceID: "dev-1", status: "sent", expiresAt: baseNow},
		"w-expired":      {deviceID: "dev-1", status: "expired", expiresAt: baseNow.Add(-time.Minute)},
		"w-cancelled":    {deviceID: "dev-1", status: "cancelled", expiresAt: baseNow.Add(time.Minute)},
		"w-failed":       {deviceID: "dev-1", status: "failed", expiresAt: baseNow.Add(time.Minute)},
		"w-other":        {deviceID: "dev-2", status: "succeeded", expiresAt: baseNow.Add(time.Minute)},
	}
	ag := &statefulAckAgent{states: states}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: func() time.Time { return now }})

	// Initial succeeded ACK commits and returns 200 with id, device_id, status.
	rr1 := agentDo(h, http.MethodPost, "/v1/agent/commands/w-ok/ack", `{"result":"succeeded"}`, "cred")
	if rr1.Code != http.StatusOK {
		t.Fatalf("initial ack = %d, want 200", rr1.Code)
	}
	// Replay of succeeded (including after expires_at) returns 200 with proof.
	now = baseNow.Add(2 * time.Minute)
	rr2 := agentDo(h, http.MethodPost, "/v1/agent/commands/w-ok/ack", `{"result":"succeeded"}`, "cred")
	if rr2.Code != http.StatusOK {
		t.Fatalf("idempotent replay = %d, want 200", rr2.Code)
	}
	var dto struct {
		ID       string `json:"id"`
		DeviceID string `json:"device_id"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal(rr2.Body.Bytes(), &dto); err != nil {
		t.Fatalf("decode replay: %v", err)
	}
	if dto.ID != "w-ok" || dto.DeviceID != "dev-1" || dto.Status != "succeeded" {
		t.Fatalf("replay dto = %+v", dto)
	}
	// Conflicting outcome on succeeded command returns 409.
	if rr := agentDo(h, http.MethodPost, "/v1/agent/commands/w-ok/ack", `{"result":"failed"}`, "cred"); rr.Code != http.StatusConflict {
		t.Fatalf("mismatched result = %d, want 409", rr.Code)
	}
	// Sent-but-expired (before sweeper), expired, cancelled, and failed commands return 409.
	for _, id := range []string{"w-sent-expired", "w-expired", "w-cancelled", "w-failed"} {
		if rr := agentDo(h, http.MethodPost, "/v1/agent/commands/"+id+"/ack", `{"result":"succeeded"}`, "cred"); rr.Code != http.StatusConflict {
			t.Fatalf("%s = %d, want 409", id, rr.Code)
		}
	}
	if states["w-sent-expired"].status != "sent" {
		t.Fatalf("w-sent-expired status = %q, want sent", states["w-sent-expired"].status)
	}
	// Unknown or other device command returns 404.
	for _, id := range []string{"w-other", "w-missing"} {
		if rr := agentDo(h, http.MethodPost, "/v1/agent/commands/"+id+"/ack", `{"result":"succeeded"}`, "cred"); rr.Code != http.StatusNotFound {
			t.Fatalf("%s = %d, want 404", id, rr.Code)
		}
	}
}

type ackState struct {
	deviceID  string
	status    string
	expiresAt time.Time
}

type statefulAckAgent struct {
	fakeAgent
	states map[string]ackState
}

func (s *statefulAckAgent) AcknowledgeCommand(_ context.Context, _, deviceID, id, result, _ string, now time.Time) (store.AgentCommand, error) {
	st, ok := s.states[id]
	if !ok || st.deviceID != deviceID {
		return store.AgentCommand{}, store.ErrCommandNotFound
	}
	if st.status == "sent" && st.expiresAt.After(now) {
		st.status = result
		s.states[id] = st
		return store.AgentCommand{ID: id, DeviceID: deviceID, Type: "wipe", Status: result, CreatedAt: now, ExpiresAt: st.expiresAt}, nil
	}
	if st.status == "succeeded" && result == "succeeded" {
		return store.AgentCommand{ID: id, DeviceID: deviceID, Type: "wipe", Status: st.status, CreatedAt: now, ExpiresAt: st.expiresAt}, nil
	}
	return store.AgentCommand{}, store.ErrCommandConflict
}

func TestHeartbeatReportsPolicyVersionSeen(t *testing.T) {
	ag := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{"policy_version_seen":12}`, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if ag.hb.PolicyVersionSeen == nil || *ag.hb.PolicyVersionSeen != 12 {
		t.Fatalf("policy version not passed: %+v", ag.hb)
	}
	rr = agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{"policy_version_seen":-1}`, "cred")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("negative policy version=%d, want 400", rr.Code)
	}
}

// The enforcement report (ADR 0041) reaches the store shaped and bounded: a valid report
// becomes the jsonb detail, an invalid one is refused before the store is touched.
func TestHeartbeatEnforcementReport(t *testing.T) {
	ag := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{
		"policy_version_seen":3,
		"applied_policy_version":3,
		"policy_apply_state":"applied",
		"policy_rule_status":[
			{"rule":"camera","state":"applied"},
			{"rule":"kiosk","state":"applied"},
			{"rule":"password","state":"applied"},
			{"rule":"install","state":"applied"}
		]}`, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if ag.hb.AppliedPolicyVersion == nil || *ag.hb.AppliedPolicyVersion != 3 {
		t.Fatalf("applied version not passed: %+v", ag.hb)
	}
	if ag.hb.PolicyApplyState == nil || *ag.hb.PolicyApplyState != "applied" {
		t.Fatalf("apply state not passed: %+v", ag.hb)
	}
	if ag.hb.PolicyApplyDetail == nil || !strings.Contains(*ag.hb.PolicyApplyDetail, `"rule":"kiosk"`) {
		t.Fatalf("apply detail = %v, want the rule objects", ag.hb.PolicyApplyDetail)
	}

	// A long agent reason is truncated rather than stored verbatim, and unknown rule
	// names are kept (forward compatibility) but bounded.
	rr = agentDo(h, http.MethodPost, "/v1/agent/heartbeat",
		`{"policy_rule_status":[{"rule":"future_rule","state":"failed","reason":"`+strings.Repeat("x", 500)+`"}]}`, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("forward-compat report = %d, want 200", rr.Code)
	}
	if strings.Contains(*ag.hb.PolicyApplyDetail, strings.Repeat("x", 201)) {
		t.Fatal("the reason was not truncated to 200 characters")
	}

	// A full report (32 failing rules, each with a long reason) is far over 4 KiB and must
	// still be accepted: a 400 here makes the device look offline.
	var full strings.Builder
	full.WriteString(`{"battery_percent":50,"policy_rule_status":[`)
	for i := 0; i < 32; i++ {
		if i > 0 {
			full.WriteString(",")
		}
		fmt.Fprintf(&full, `{"rule":"rule_%02d","state":"failed","reason":"%s"}`, i, strings.Repeat("y", 400))
	}
	full.WriteString(`]}`)
	if full.Len() < 12<<10 {
		t.Fatalf("test body is only %d bytes; it must exceed the old 4 KiB limit by far", full.Len())
	}
	if rr = agentDo(h, http.MethodPost, "/v1/agent/heartbeat", full.String(), "cred"); rr.Code != http.StatusOK {
		t.Fatalf("full 32-rule report = %d %s, want 200", rr.Code, rr.Body.String())
	}

	for name, body := range map[string]string{
		"negative applied":   `{"applied_policy_version":-2}`,
		"bad state":          `{"policy_apply_state":"compliant"}`,
		"rule without name":  `{"policy_rule_status":[{"state":"applied"}]}`,
		"rule name too long": `{"policy_rule_status":[{"rule":"` + strings.Repeat("r", 65) + `","state":"applied"}]}`,
		"bad rule state":     `{"policy_rule_status":[{"rule":"camera","state":"maybe"}]}`,
		"too many rules":     `{"policy_rule_status":[` + strings.TrimSuffix(strings.Repeat(`{"rule":"camera","state":"applied"},`, 33), ",") + `]}`,
	} {
		if rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", body, "cred"); rr.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", name, rr.Code)
		}
	}
	if ag.hb.AppliedPolicyVersion != nil && *ag.hb.AppliedPolicyVersion == 0 {
		t.Fatal("a refused report must not reach the store")
	}
}

// requireDevice prefers a peer certificate over a bearer header (ADR 0043): a request
// with a client cert and no Authorization header must still authenticate by fingerprint.
func TestRequireDeviceUsesClientCertWhenPresent(t *testing.T) {
	ag := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/heartbeat", strings.NewReader(`{}`))
	req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Raw: []byte("a-fake-cert-DER")}}}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s, want 200 via the client-cert path", rr.Code, rr.Body.String())
	}
}

func TestDeviceCertDER(t *testing.T) {
	if got := deviceCertDER(&http.Request{}); got != nil {
		t.Fatalf("no TLS should yield nil cert, got %v", got)
	}
	cert := &x509.Certificate{Raw: []byte("der")}
	req := &http.Request{TLS: &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}}
	if got := deviceCertDER(req); len(got) != 3 {
		t.Fatalf("cert DER = %v", got)
	}
}

// With the bearer path retired, a device endpoint must refuse a bearer token and accept
// only a verified client certificate (ADR 0032 §5).
func TestRequireDeviceRetiresTheBearerPath(t *testing.T) {
	h := New(Options{Enrollment: &fakeDevice{}, Agent: &fakeAgent{}, RequireAgentCert: true, Now: time.Now})
	rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{}`, "a-live-bearer")
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("bearer with RequireAgentCert = %d, want 401", rr.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/heartbeat", strings.NewReader(`{}`))
	req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Raw: []byte("cert")}}}
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, req)
	if rr2.Code != http.StatusOK {
		t.Fatalf("client cert with RequireAgentCert = %d, want 200", rr2.Code)
	}
}

// T8 (ADR 0015): the heartbeat reports the device's numeric agent version code; when the
// stable agent lane on the catalog is newer, the response carries the trusted update
// payload. An equal-or-newer device (or no catalog) must NOT be flagged.
func TestHeartbeatFlagsAgentUpdateOnlyWhenStale(t *testing.T) {
	apps := &fakeAppStore{releases: []store.APKRelease{{
		ID: "00000000-0000-0000-0000-0000000000a1", Package: "id.cendoryx.agent",
		VersionCode: 3, SHA256: strings.Repeat("b", 64), SizeBytes: 2048, Channel: "stable",
	}}}
	base := func() Options {
		return Options{Enrollment: &fakeDevice{}, Agent: &fakeAgent{}, Apps: apps, AgentPackage: "id.cendoryx.agent", Now: time.Now}
	}

	h := New(base())
	rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{"agent_version_code":2}`, "cred")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"agent_update_required":true`) {
		t.Fatalf("stale device not flagged: %d %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"version_code":3`) {
		t.Fatalf("update payload missing the target version: %s", rr.Body.String())
	}

	// A device already on version 3 is not flagged.
	rr = agentDo(New(base()), http.MethodPost, "/v1/agent/heartbeat", `{"agent_version_code":3}`, "cred")
	if strings.Contains(rr.Body.String(), "agent_update_required") {
		t.Fatalf("current device flagged: %s", rr.Body.String())
	}

	// No catalog (or no agent package configured): never flagged.
	rr = agentDo(New(Options{Enrollment: &fakeDevice{}, Agent: &fakeAgent{}, Now: time.Now}), http.MethodPost, "/v1/agent/heartbeat", `{"agent_version_code":2}`, "cred")
	if strings.Contains(rr.Body.String(), "agent_update_required") {
		t.Fatalf("flagged without a catalog: %s", rr.Body.String())
	}
}

// Regression test for Bug #2 at the HTTP layer against real PostgreSQL:
// POST /v1/agent/commands/{id}/ack with result="succeeded" and a non-empty reason must return
// HTTP 200 (not HTTP 500 SQLSTATE 23514) with failure_reason kept NULL, while preserving
// fail-closed rejection (HTTP 409) for expired commands.
func TestAckCommandWithPostgresStoreReasonOnSuccess(t *testing.T) {
	appURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if appURL == "" || migURL == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL must both be set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pApp, err := store.Open(ctx, appURL)
	if err != nil {
		t.Fatalf("open app store: %v", err)
	}
	defer pApp.Close()

	migPool, err := pgxpool.New(ctx, migURL)
	if err != nil {
		t.Fatalf("open migrator pool: %v", err)
	}
	defer migPool.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	var siteID, groupID string
	if err := migPool.QueryRow(ctx, "SELECT id::text, site_id::text FROM device_group WHERE tenant_id = $1 LIMIT 1", tenantA).Scan(&groupID, &siteID); err != nil {
		t.Fatalf("find group: %v", err)
	}
	suffix := time.Now().UnixNano()
	serial := fmt.Sprintf("HTTP-ACK-%d", suffix)
	var deviceID string
	if err := migPool.QueryRow(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, serial_number, platform, model, manufacturer, os_version, agent_version)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, 'android', 'TC22', 'Zebra', '13', '0.1.0') RETURNING id::text`,
		tenantA, siteID, groupID, serial).Scan(&deviceID); err != nil {
		t.Fatalf("insert device: %v", err)
	}
	defer func() {
		_, _ = migPool.Exec(context.Background(), "DELETE FROM audit_event WHERE device_id = $1", deviceID)
		_, _ = migPool.Exec(context.Background(), "DELETE FROM command WHERE device_id = $1", deviceID)
		_, _ = migPool.Exec(context.Background(), "DELETE FROM device WHERE id = $1", deviceID)
	}()

	now := time.Now().UTC().Truncate(time.Second)
	actor := store.AuditActor{Kind: "admin", Identifier: "http-ack-test@example.com"}
	cmdOK, _, err := pApp.DispatchCommand(ctx, tenantA, deviceID, store.CommandMessage, store.CommandInput{Text: "ok"}, fmt.Sprintf("http-ack-ok-%d", suffix), actor, now)
	if err != nil {
		t.Fatalf("dispatch ok: %v", err)
	}
	cmdExp, _, err := pApp.DispatchCommand(ctx, tenantA, deviceID, store.CommandMessage, store.CommandInput{Text: "exp"}, fmt.Sprintf("http-ack-exp-%d", suffix), actor, now)
	if err != nil {
		t.Fatalf("dispatch exp: %v", err)
	}
	if _, err := pApp.ClaimCommands(ctx, tenantA, deviceID, 10, now); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if _, err := migPool.Exec(ctx, "UPDATE command SET created_at = $2, expires_at = $3 WHERE id = $1",
		cmdExp.ID, now.Add(-10*time.Minute), now.Add(-time.Second)); err != nil {
		t.Fatalf("expire cmdExp: %v", err)
	}

	devAuth := &fixedDeviceAuth{dev: store.EnrolledDevice{TenantID: tenantA, DeviceID: deviceID, GroupID: groupID}}
	h := New(Options{Enrollment: devAuth, Agent: pApp, Now: func() time.Time { return now }})

	rr := agentDo(h, http.MethodPost, "/v1/agent/commands/"+cmdOK.ID+"/ack", `{"result":"succeeded","reason":"done cleanly"}`, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("ack succeeded with reason = %d %s, want 200", rr.Code, rr.Body.String())
	}
	var dbStatus string
	var dbReason *string
	if err := migPool.QueryRow(ctx, "SELECT status, failure_reason FROM command WHERE id = $1", cmdOK.ID).Scan(&dbStatus, &dbReason); err != nil {
		t.Fatalf("query command: %v", err)
	}
	if dbStatus != "succeeded" || dbReason != nil {
		t.Fatalf("command row = (status=%q, failure_reason=%v), want (succeeded, nil)", dbStatus, dbReason)
	}

	// Past-expiry sent command with succeeded + reason must still return 409 Conflict.
	rrExp := agentDo(h, http.MethodPost, "/v1/agent/commands/"+cmdExp.ID+"/ack", `{"result":"succeeded","reason":"too late"}`, "cred")
	if rrExp.Code != http.StatusConflict {
		t.Fatalf("expired ack with reason = %d %s, want 409", rrExp.Code, rrExp.Body.String())
	}
}

type fixedDeviceAuth struct {
	fakeDevice
	dev store.EnrolledDevice
}

func (f *fixedDeviceAuth) AuthenticateDevice(context.Context, string, time.Time) (store.EnrolledDevice, error) {
	return f.dev, nil
}

func TestHeartbeatAcceptsWaitingRuleStateAndDeviceSDKABIs(t *testing.T) {
	ag := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{
		"sdk_int": 33,
		"supported_abis": ["arm64-v8a", "armeabi-v7a", "arm64-v8a"],
		"agent_capabilities": ["kiosk_categories_v1", "kiosk_prereq_install_v1"],
		"policy_version_seen": 4,
		"policy_apply_state": "pending",
		"policy_rule_status": [{"rule": "kiosk", "state": "waiting", "reason": "waiting_prereq: com.sli.qc (attempt 1/3)"}]
	}`, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if ag.hb.SDKInt == nil || *ag.hb.SDKInt != 33 {
		t.Fatalf("sdk_int = %v, want 33", ag.hb.SDKInt)
	}
	if len(ag.hb.SupportedABIs) != 2 || ag.hb.SupportedABIs[0] != "arm64-v8a" || ag.hb.SupportedABIs[1] != "armeabi-v7a" {
		t.Fatalf("supported_abis = %v", ag.hb.SupportedABIs)
	}
	if ag.hb.PolicyApplyDetail == nil || !strings.Contains(*ag.hb.PolicyApplyDetail, `"state":"waiting"`) {
		t.Fatalf("apply detail = %v, want waiting state", ag.hb.PolicyApplyDetail)
	}

	for name, body := range map[string]string{
		"sdk too low":     `{"sdk_int":20}`,
		"sdk too high":    `{"sdk_int":100}`,
		"bad abi":         `{"supported_abis":["arm64/v8a"]}`,
		"too many abis":   `{"supported_abis":[` + strings.TrimSuffix(strings.Repeat(`"arm64-v8a",`, 17), ",") + `]}`,
		"neg kiosk pause": `{"kiosk_pause_remaining_ms":-1}`,
	} {
		if rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", body, "cred"); rr.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", name, rr.Code)
		}
	}

	rrPause := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{"kiosk_pause_remaining_ms":900000}`, "cred")
	if rrPause.Code != http.StatusOK || ag.hb.KioskPauseRemainingMs == nil || *ag.hb.KioskPauseRemainingMs != 900000 {
		t.Fatalf("kiosk_pause_remaining_ms = %v (status=%d)", ag.hb.KioskPauseRemainingMs, rrPause.Code)
	}
}

// ADR 0067: the empty policy's wire version is stored as 0, "no policy".
func TestHeartbeatStoresTheEmptyPolicyMarkerAsZero(t *testing.T) {
	a := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: a, Now: time.Now})
	rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{"policy_version_seen":2147483647,"applied_policy_version":2147483647,"policy_apply_state":"applied"}`, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	for name, v := range map[string]*uint64{"seen": a.hb.PolicyVersionSeen, "applied": a.hb.AppliedPolicyVersion} {
		if v == nil || *v != 0 {
			t.Fatalf("%s policy version stored as %v, want 0", name, v)
		}
	}
}
