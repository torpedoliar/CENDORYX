package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/remote"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeRemoteStore struct {
	mu       sync.Mutex
	sessions map[string]store.RemoteSession
	starts   int
	stops    int
	stopBy   store.AuditActor // who the audit row of the last finished session names
}

func newFakeRemoteStore() *fakeRemoteStore {
	return &fakeRemoteStore{sessions: make(map[string]store.RemoteSession)}
}

func (f *fakeRemoteStore) CreateRemoteSession(_ context.Context, tenantID, deviceID string, maxIdle int, actor store.AuditActor, now time.Time) (store.RemoteSession, store.Command, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sid := fmt.Sprintf("11111111-1111-4111-8111-%012d", f.starts+1)
	f.starts++
	sess := store.RemoteSession{
		ID: sid, TenantID: tenantID, DeviceID: deviceID, CommandID: "cmd-1",
		StartedByEmail: actor.Identifier, Status: store.RemoteStatusPending, CreatedAt: now,
	}
	f.sessions[sid] = sess
	cmd := store.Command{
		ID: "cmd-1", TenantID: tenantID, DeviceID: deviceID, Type: store.CommandRemoteSession,
		Payload: map[string]any{"session_id": sid, "max_idle_seconds": maxIdle},
	}
	return sess, cmd, nil
}

func (f *fakeRemoteStore) GetRemoteSession(_ context.Context, tenantID, sid string) (store.RemoteSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[sid]
	if !ok || s.TenantID != tenantID {
		return store.RemoteSession{}, store.ErrRemoteSessionNotFound
	}
	return s, nil
}

func (f *fakeRemoteStore) MarkRemoteSessionActive(_ context.Context, tenantID, sid, codec string, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[sid]
	if !ok || s.TenantID != tenantID {
		return store.ErrRemoteSessionNotFound
	}
	s.Status = store.RemoteStatusActive
	s.Codec = codec
	s.ConnectedAt = &now
	f.sessions[sid] = s
	return nil
}

func (f *fakeRemoteStore) FinishRemoteSession(_ context.Context, tenantID, sid, reason string, actor store.AuditActor, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[sid]
	if !ok || s.TenantID != tenantID || s.Status == store.RemoteStatusEnded {
		return false, nil
	}
	s.Status = store.RemoteStatusEnded
	s.EndReason = reason
	s.EndedAt = &now
	f.sessions[sid] = s
	f.stops++
	f.stopBy = actor
	return true, nil
}

func enterpriseLicense(edition string) (ed25519.PublicKey, store.LicenseRecord) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	exp := time.Now().Add(24 * time.Hour).UTC()
	lp := license.Payload{
		InstanceID: "0f0e0d0c-1111-4222-8333-444455556666", Seats: 50,
		Edition: edition, Term: "annual", IssuedAt: time.Now().UTC(), ExpiresAt: &exp,
	}
	raw, _ := json.Marshal(lp)
	return pub, store.LicenseRecord{TenantID: "00000000-0000-0000-0000-000000000011", Payload: raw, Seats: 50, Edition: edition, Term: "annual"}
}

func TestRemoteSessionRBACEditionOriginAndRelay(t *testing.T) {
	const tenant = "00000000-0000-0000-0000-000000000011"
	const device = "00000000-0000-0000-0000-000000000100"

	pub, proRec := enterpriseLicense("professional")
	_, entRec := enterpriseLicense("enterprise")

	buildSrv := func(role string, lic store.LicenseRecord) (http.Handler, []*http.Cookie, *fakeRemoteStore) {
		rs := newFakeRemoteStore()
		secret, _ := auth.NewTOTPSecret()
		fa := newFakeAuth(t, testPassword, secret, role)
		fa.admin.Email = role + "@example.com"
		fa.admin.Role = role
		fa.session = store.Session{AdminID: "adm-1", TenantID: tenant, Email: role + "@example.com", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
		fd := &fakeDevice{}
		h := New(Options{
			Auth: fa, Devices: &fakeReader{}, Enrollment: fd, Remote: rs,
			License: &fakeLicenseStore{rec: &lic}, LicenseKey: pub,
			AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now,
		})
		code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
		cookies := loginReq(t, h, role+"@example.com", testPassword, code).Result().Cookies()
		return h, cookies, rs
	}

	// 1. Viewer role refused (403)
	hViewer, cViewer, _ := buildSrv("viewer", entRec)
	rr := doCmd(hViewer, cViewer, cmdReq{method: "POST", path: "/v1/devices/" + device + "/remote-sessions", origin: "http://localhost:5173", body: `{}`})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("viewer start = %d, want 403", rr.Code)
	}

	// 2. Professional edition refused for helpdesk (403)
	hPro, cPro, _ := buildSrv("helpdesk", proRec)
	rr = doCmd(hPro, cPro, cmdReq{method: "POST", path: "/v1/devices/" + device + "/remote-sessions", origin: "http://localhost:5173", body: `{}`})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("professional start = %d, want 403", rr.Code)
	}

	// 3. Helpdesk + Enterprise starts session (201), relays agent frame to viewer WS, and rejects second viewer (409) & bad origin (403).
	rs := newFakeRemoteStore()
	secret, _ := auth.NewTOTPSecret()
	fa := newFakeAuth(t, testPassword, secret, "helpdesk")
	fa.admin.Email = "helpdesk@example.com"
	fa.admin.Role = "helpdesk"
	fa.session = store.Session{AdminID: "adm-1", TenantID: tenant, Email: "helpdesk@example.com", Role: "helpdesk", ExpiresAt: time.Now().Add(time.Hour)}
	// fakeDevice returns DeviceID = "dev-1"; align with device ID check via real UUID in custom Enroll wrapper:
	h := New(Options{
		Auth: fa, Devices: &fakeReader{}, Enrollment: &fixedDeviceEnroll{deviceID: device, tenantID: tenant},
		Remote: rs, License: &fakeLicenseStore{rec: &entRec}, LicenseKey: pub,
		AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now,
	})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	cookies := loginReq(t, h, "helpdesk@example.com", testPassword, code).Result().Cookies()

	rr = doCmd(h, cookies, cmdReq{method: "POST", path: "/v1/devices/" + device + "/remote-sessions", origin: "http://localhost:5173", body: `{}`})
	if rr.Code != http.StatusCreated {
		t.Fatalf("enterprise helpdesk start = %d body=%s", rr.Code, rr.Body.String())
	}
	var startResp startRemoteSessionResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &startResp)

	srv := httptest.NewServer(h)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	cookieHeader := cookies[0].Name + "=" + cookies[0].Value

	// Bad Origin on viewer WS -> 403
	statusBadOrigin, _, err := rawWSHandshake(addr, startResp.WSPath, map[string]string{
		"Cookie": cookieHeader,
		"Origin": "https://evil.example",
	})
	if err != nil || statusBadOrigin != http.StatusForbidden {
		t.Fatalf("bad origin status = %d err=%v, want 403", statusBadOrigin, err)
	}

	// Viewer 1 connects
	vStatus, vConn, err := rawWSHandshake(addr, startResp.WSPath, map[string]string{
		"Cookie": cookieHeader,
		"Origin": "http://localhost:5173",
	})
	if err != nil || vStatus != http.StatusSwitchingProtocols {
		t.Fatalf("viewer 1 handshake = %d err=%v", vStatus, err)
	}
	defer vConn.Close()

	// Viewer 2 rejected with 409
	time.Sleep(25 * time.Millisecond)
	v2Status, v2Conn, _ := rawWSHandshake(addr, startResp.WSPath, map[string]string{
		"Cookie": cookieHeader,
		"Origin": "http://localhost:5173",
	})
	if v2Conn != nil {
		v2Conn.Close()
	}
	if v2Status != http.StatusConflict {
		t.Fatalf("second viewer status = %d, want 409", v2Status)
	}

	// Agent connects via bearer (non-RequireAgentCert test path) and sends one JPEG frame
	aStatus, aConn, err := rawWSHandshake(addr, "/v1/agent/remote-sessions/"+startResp.SessionID+"/ws", map[string]string{
		"Authorization": "Bearer test-secret",
	})
	if err != nil || aStatus != http.StatusSwitchingProtocols {
		t.Fatalf("agent handshake = %d err=%v", aStatus, err)
	}
	defer aConn.Close()

	frameBytes, _ := remote.EncodeFrame(remote.Frame{Kind: remote.FrameKindJPEG, Seq: 1, TsMs: 12345, Payload: []byte("jpg-bytes")})
	if err := writeMaskedBinary(aConn, frameBytes); err != nil {
		t.Fatalf("agent write frame: %v", err)
	}

	gotPayload, err := readBinaryFrame(vConn)
	if err != nil {
		t.Fatalf("viewer read frame: %v", err)
	}
	gotFrame, err := remote.DecodeFrame(gotPayload)
	if err != nil || gotFrame.Kind != remote.FrameKindJPEG || string(gotFrame.Payload) != "jpg-bytes" {
		t.Fatalf("relayed frame = %+v err=%v", gotFrame, err)
	}

	// Authorized viewer sends FrameKindInput tap -> relayed through WS to agent.
	inBytes, err := remote.EncodeInputFrame(2, 12346, remote.InputPayload{Op: "tap", X: &[]float64{0.5}[0], Y: &[]float64{0.25}[0]})
	if err != nil {
		t.Fatalf("EncodeInputFrame: %v", err)
	}
	if err := writeMaskedBinary(vConn, inBytes); err != nil {
		t.Fatalf("viewer write input: %v", err)
	}
	agentGot, err := readBinaryFrame(aConn)
	if err != nil {
		t.Fatalf("agent read input: %v", err)
	}
	agentFrame, err := remote.DecodeFrame(agentGot)
	if err != nil || agentFrame.Kind != remote.FrameKindInput {
		t.Fatalf("agent input frame = %+v err=%v", agentFrame, err)
	}

	// Stop closes cleanly and audits once
	rrStop := doCmd(h, cookies, cmdReq{method: "POST", path: startResp.StopPath, origin: "http://localhost:5173", body: `{}`})
	if rrStop.Code != http.StatusOK {
		t.Fatalf("stop status = %d body=%s", rrStop.Code, rrStop.Body.String())
	}
	if rs.stops != 1 {
		t.Fatalf("stops recorded = %d, want 1", rs.stops)
	}
	// #23: the audit names the admin who pressed Stop, not the relay.
	if rs.stopBy.Kind != "admin" || rs.stopBy.Identifier != "helpdesk@example.com" {
		t.Fatalf("stop audited as %+v", rs.stopBy)
	}

	// The dashboard closes its socket before POST /stop arrives: still the admin.
	rr = doCmd(h, cookies, cmdReq{method: "POST", path: "/v1/devices/" + device + "/remote-sessions", origin: "http://localhost:5173", body: `{}`})
	if rr.Code != http.StatusCreated {
		t.Fatalf("second start = %d body=%s", rr.Code, rr.Body.String())
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &startResp)
	status, conn, err := rawWSHandshake(addr, startResp.WSPath, map[string]string{"Cookie": cookieHeader, "Origin": "http://localhost:5173"})
	if err != nil || status != http.StatusSwitchingProtocols {
		t.Fatalf("viewer handshake = %d err=%v", status, err)
	}
	time.Sleep(25 * time.Millisecond)
	_ = conn.Close()
	var by store.AuditActor
	var reason string
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		rs.mu.Lock()
		by, reason = rs.stopBy, rs.sessions[startResp.SessionID].EndReason
		rs.mu.Unlock()
		if reason != "" {
			break
		}
	}
	if reason != "viewer_closed" || by.Kind != "admin" || by.Identifier != "helpdesk@example.com" {
		t.Fatalf("viewer close audited as %+v reason %q", by, reason)
	}
	_ = hPro
}

func TestControlAvailableHeartbeatAndDeviceDTO(t *testing.T) {
	fa := &fakeAgent{}
	fr := &fakeReader{page: store.PageResult{Devices: []store.Device{{ID: "dev-1", ControlAvailable: true}}}}
	h := New(Options{
		Devices:    fr,
		TenantID:   "t1",
		Enrollment: &fakeDevice{},
		Agent:      fa,
		Now:        time.Now,
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/agent/heartbeat", strings.NewReader(`{"agent_version":"1.0","control_available":true}`))
	req.Header.Set("Authorization", "Bearer tok")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("heartbeat status = %d body=%s", rr.Code, rr.Body.String())
	}
	if fa.hb.ControlAvailable == nil || !*fa.hb.ControlAvailable {
		t.Fatalf("hb.ControlAvailable = %v, want true", fa.hb.ControlAvailable)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/v1/devices", nil)
	listRR := httptest.NewRecorder()
	h.ServeHTTP(listRR, listReq)
	if listRR.Code != http.StatusOK {
		t.Fatalf("list devices status = %d", listRR.Code)
	}
	if !strings.Contains(listRR.Body.String(), `"control_available":true`) {
		t.Fatalf("list response missing control_available:true -> %s", listRR.Body.String())
	}
}

type fixedDeviceEnroll struct {
	fakeDevice
	deviceID string
	tenantID string
}

func (f *fixedDeviceEnroll) AuthenticateDevice(context.Context, string, time.Time) (store.EnrolledDevice, error) {
	return store.EnrolledDevice{DeviceID: f.deviceID, TenantID: f.tenantID, GroupID: "grp-1", DeviceMode: "shared_login"}, nil
}

func rawWSHandshake(addr, path string, extraHeaders map[string]string) (int, net.Conn, error) {
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return 0, nil, err
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	key := base64.StdEncoding.EncodeToString(nonce)
	var sb strings.Builder
	fmt.Fprintf(&sb, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n", path, addr, key)
	for k, v := range extraHeaders {
		fmt.Fprintf(&sb, "%s: %s\r\n", k, v)
	}
	sb.WriteString("\r\n")
	if _, err := io.WriteString(c, sb.String()); err != nil {
		c.Close()
		return 0, nil, err
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		c.Close()
		return 0, nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		c.Close()
		return resp.StatusCode, nil, nil
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	want := base64.StdEncoding.EncodeToString(sum[:])
	if resp.Header.Get("Sec-WebSocket-Accept") != want {
		c.Close()
		return 0, nil, fmt.Errorf("bad accept header")
	}
	return resp.StatusCode, &bufferedConn{Conn: c, r: br}, nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

func writeMaskedBinary(c net.Conn, data []byte) error {
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	var hdr bytes.Buffer
	hdr.WriteByte(0x80 | remote.OpBinary)
	if len(data) < 126 {
		hdr.WriteByte(0x80 | byte(len(data)))
	} else {
		hdr.WriteByte(0x80 | 126)
		_ = binary.Write(&hdr, binary.BigEndian, uint16(len(data)))
	}
	hdr.Write(mask[:])
	masked := make([]byte, len(data))
	for i := range data {
		masked[i] = data[i] ^ mask[i%4]
	}
	hdr.Write(masked)
	_, err := c.Write(hdr.Bytes())
	return err
}

func readBinaryFrame(c net.Conn) ([]byte, error) {
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	var h [2]byte
	if _, err := io.ReadFull(c, h[:]); err != nil {
		return nil, err
	}
	n := int(h[1] & 0x7F)
	if n == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(c, ext[:]); err != nil {
			return nil, err
		}
		n = int(binary.BigEndian.Uint16(ext[:]))
	}
	buf := make([]byte, n)
	_, err := io.ReadFull(c, buf)
	return buf, err
}
