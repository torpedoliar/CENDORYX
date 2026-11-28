package main

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePlatform records actions instead of performing them: the suite must never lock,
// message or reboot the machine it runs on.
type fakePlatform struct {
	mu       sync.Mutex
	messages []string
	locks    int
	reboots  int
	fail     error
}

func (f *fakePlatform) ShowMessage(_, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.messages = append(f.messages, text)
	return nil
}
func (f *fakePlatform) Lock() error {
	if f.fail != nil {
		return f.fail
	}
	f.locks++
	return nil
}
func (f *fakePlatform) Reboot(time.Duration, string) error {
	if f.fail != nil {
		return f.fail
	}
	f.reboots++
	return nil
}
func (f *fakePlatform) OSVersion() string                   { return "Windows 10.0.19045" }
func (f *fakePlatform) SystemDriveFreeBytes() (int64, bool) { return 42 << 30, true }

func TestExecuteReportsWhatReallyHappened(t *testing.T) {
	p := &fakePlatform{}
	if r, _ := execute(p, "message", map[string]any{"text": "Return the scanner"}); r != "succeeded" || len(p.messages) != 1 {
		t.Fatalf("message = %q shown=%v", r, p.messages)
	}
	if r, reason := execute(p, "message", map[string]any{"text": "  "}); r != "failed" || reason == "" {
		t.Fatalf("empty message = %q/%q, want failed", r, reason)
	}
	if r, _ := execute(p, "lock", nil); r != "succeeded" || p.locks != 1 {
		t.Fatalf("lock = %q locks=%d", r, p.locks)
	}
	if r, _ := execute(p, "reboot", nil); r != "succeeded" || p.reboots != 1 {
		t.Fatalf("reboot = %q reboots=%d", r, p.reboots)
	}
	if r, reason := execute(p, "wipe", nil); r != "failed" || !strings.Contains(reason, "unsupported") {
		t.Fatalf("unsupported = %q/%q", r, reason)
	}
	// No interactive user: the message is NOT acked as shown.
	p.fail = errors.New("no user is signed in at the console")
	if r, reason := execute(p, "message", map[string]any{"text": "hi"}); r != "failed" || !strings.Contains(reason, "no user") {
		t.Fatalf("message without a session = %q/%q, want failed with the reason", r, reason)
	}
}

func TestValidateServerRefusesCleartextAndTOFU(t *testing.T) {
	if _, err := validateServer("http://mdm.example", nil, false, false); err == nil {
		t.Fatal("plain http accepted without -allow-insecure-http")
	}
	if _, err := validateServer("https://mdm.example:8443", nil, false, false); err == nil {
		t.Fatal("https without pins or -system-trust accepted (trust on first use)")
	}
	if got, err := validateServer("https://mdm.example:8443/", []string{"x"}, false, false); err != nil || got != "https://mdm.example:8443" {
		t.Fatalf("pinned https = %q, %v", got, err)
	}
	if _, err := validateServer("http://lab:18778", nil, false, true); err != nil {
		t.Fatalf("explicit lab http refused: %v", err)
	}
}

func TestParsePins(t *testing.T) {
	good := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if p, err := parsePins([]string{good}); err != nil || len(p) != 1 {
		t.Fatalf("good pin = %v, %v", p, err)
	}
	if _, err := parsePins([]string{"not base64!"}); err == nil {
		t.Fatal("malformed pin accepted")
	}
	if _, err := parsePins([]string{base64.StdEncoding.EncodeToString(make([]byte, 20))}); err == nil {
		t.Fatal("short pin accepted")
	}
}

// pinOf returns the pin of the test server's certificate (its own SPKI).
func pinOf(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	cert := srv.Certificate()
	return base64.StdEncoding.EncodeToString(spkiPin(cert))
}

func TestPinnedTransport(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "{}") }))
	defer srv.Close()
	// httptest's certificate is issued for 127.0.0.1 / example.com; the URL uses the IP.
	good := agentState{Server: srv.URL, Pins: []string{pinOf(t, srv)}}
	c, err := newClient(good)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := doJSON(context.Background(), c, http.MethodGet, srv.URL, "", nil); err != nil || resp.Code != 200 {
		t.Fatalf("pinned request = %+v, %v", resp, err)
	}
	wrong := agentState{Server: srv.URL, Pins: []string{base64.StdEncoding.EncodeToString(make([]byte, 32))}}
	c, _ = newClient(wrong)
	if _, err := doJSON(context.Background(), c, http.MethodGet, srv.URL, "", nil); err == nil || !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("wrong pin = %v, want a pin failure", err)
	}
	// System trust does not know httptest's CA: refused too.
	c, _ = newClient(agentState{Server: srv.URL, SystemTrust: true})
	if _, err := doJSON(context.Background(), c, http.MethodGet, srv.URL, "", nil); err == nil {
		t.Fatal("untrusted server accepted with system trust")
	}
}

func TestVerifyPinnedChecksHostName(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	pin, _ := parsePins([]string{pinOf(t, srv)})
	chain := []*x509.Certificate{srv.Certificate()}
	if err := verifyPinned(chain, pin, "127.0.0.1", time.Now()); err != nil {
		t.Fatalf("right host = %v", err)
	}
	if err := verifyPinned(chain, pin, "evil.example", time.Now()); err == nil {
		t.Fatal("pinned key accepted for a different host name")
	}
}

// fakeServer is the slice of the agent API the Windows agent uses.
type fakeServer struct {
	mu     sync.Mutex
	acks   map[string]string
	beats  int
	issued bool
}

func (f *fakeServer) handler(t *testing.T, withCA bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/agent/enroll", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "bearer tok-1" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["platform"] != "windows" || req["csr_der"] == "" || req["key_security_level"] != "software" {
			t.Errorf("enroll body = %v", req)
		}
		w.WriteHeader(http.StatusCreated)
		out := map[string]any{"device_id": "dev-1", "tenant_id": "ten-1", "group_id": "grp-1"}
		if withCA {
			f.issued = true
			out["certificate"] = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("placeholder")}))
			out["certificate_expires_at"] = time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
		} else {
			out["credential"] = "bearer-secret"
			out["credential_expires_at"] = time.Now().Add(90 * 24 * time.Hour).UTC().Format(time.RFC3339)
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("POST /v1/agent/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "bearer bearer-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var hb map[string]any
		_ = json.NewDecoder(r.Body).Decode(&hb)
		if hb["agent_version"] != agentVersion || hb["storage_free_bytes"] == nil {
			t.Errorf("heartbeat = %v", hb)
		}
		f.mu.Lock()
		f.beats++
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})
	mux.HandleFunc("GET /v1/agent/commands", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"commands":[{"id":"c1","type":"message","payload":{"text":"hello"}},{"id":"c2","type":"wipe","payload":{}}]}`)
	})
	mux.HandleFunc("POST /v1/agent/commands/{id}/ack", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.acks[r.PathValue("id")] = body["result"]
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})
	return mux
}

func TestEnrollThenPassOverPinnedTLS(t *testing.T) {
	fs := &fakeServer{acks: map[string]string{}}
	srv := httptest.NewTLSServer(fs.handler(t, false))
	defer srv.Close()
	p := &fakePlatform{}
	s := agentState{Server: srv.URL, Pins: []string{pinOf(t, srv)}, DeviceKey: "win:abc"}
	s, err := enroll(context.Background(), p, s, "tok-1", "HOST-1", "Windows amd64")
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	if s.DeviceID != "dev-1" || s.Bearer != "bearer-secret" || s.CertPEM != "" {
		t.Fatalf("state after bearer enrollment = %+v", s)
	}
	path := filepath.Join(t.TempDir(), "state.json")
	if err := saveState(path, s); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadState(path)
	if err != nil || loaded.DeviceID != "dev-1" {
		t.Fatalf("reload = %+v, %v", loaded, err)
	}
	if _, _, err := onePass(context.Background(), p, loaded, time.Now()); err != nil {
		t.Fatalf("pass: %v", err)
	}
	if fs.beats != 1 || fs.acks["c1"] != "succeeded" || fs.acks["c2"] != "failed" {
		t.Fatalf("beats=%d acks=%v", fs.beats, fs.acks)
	}
	if len(p.messages) != 1 || p.messages[0] != "hello" {
		t.Fatalf("messages shown = %v", p.messages)
	}
}

func TestEnrollPrefersCertificate(t *testing.T) {
	fs := &fakeServer{acks: map[string]string{}}
	srv := httptest.NewTLSServer(fs.handler(t, true))
	defer srv.Close()
	s, err := enroll(context.Background(), &fakePlatform{}, agentState{Server: srv.URL, Pins: []string{pinOf(t, srv)}, DeviceKey: "win:abc"}, "tok-1", "HOST-1", "Windows amd64")
	if err != nil {
		t.Fatal(err)
	}
	if s.CertPEM == "" || s.KeyPEM == "" || s.Bearer != "" || authHeader(s) != "" {
		t.Fatalf("certificate enrollment kept a bearer or lost the key: %+v", s)
	}
}

func TestLoadStateWithoutEnrollment(t *testing.T) {
	if _, err := loadState(filepath.Join(t.TempDir(), "missing.json")); !errors.Is(err, errNotEnrolled) {
		t.Fatalf("missing state = %v, want errNotEnrolled", err)
	}
}

func TestCertNeedsRenewal(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	s := agentState{CertPEM: "x", CertExpiresAt: now.Add(3 * 24 * time.Hour).Format(time.RFC3339)}
	if !certNeedsRenewal(s, now, renewWindow) {
		t.Fatal("certificate 3 days from expiry was not renewed")
	}
	s.CertExpiresAt = now.Add(20 * 24 * time.Hour).Format(time.RFC3339)
	if certNeedsRenewal(s, now, renewWindow) {
		t.Fatal("fresh certificate renewed")
	}
	if certNeedsRenewal(agentState{Bearer: "b"}, now, renewWindow) {
		t.Fatal("bearer-only state tried to renew a certificate")
	}
}

func TestDeviceKeyIsStableAndPrefixed(t *testing.T) {
	a, b := deviceKey(), deviceKey()
	if a != b || !strings.HasPrefix(a, "win:") || len(a) != 4+64 {
		t.Fatalf("device key = %q / %q", a, b)
	}
}

// The state file holds the bearer and the client key, and its read path decides whether the
// agent trusts a stored server. A file an operator did not write (a local user who can plant
// or race it) must not be able to point the agent at a cleartext or unpinned endpoint, and a
// stored value that no longer passes the transport rules must be refused, not used (design
// task 14).
func TestStoredStateIsRevalidatedBeforeUse(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		s    agentState
	}{
		{"cleartext server", agentState{Server: "http://mdm.example:8080", DeviceKey: "win:a", DeviceID: "d", TenantID: "t", Bearer: "b"}},
		{"https without pins", agentState{Server: "https://mdm.example:8443", DeviceKey: "win:a", DeviceID: "d", TenantID: "t", Bearer: "b"}},
		{"empty server", agentState{DeviceKey: "win:a", DeviceID: "d", TenantID: "t", Bearer: "b"}},
		{"malformed pin", agentState{Server: "https://mdm.example:8443", Pins: []string{"not-base64!"}, DeviceKey: "win:a", DeviceID: "d", TenantID: "t", Bearer: "b"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "-")+".json")
			raw, err := json.Marshal(tc.s)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadState(path); err == nil {
				t.Fatalf("loadState accepted %s", tc.name)
			}
		})
	}
}

// A well-formed state still loads: the check must not break the normal path.
func TestStoredStateWithPinsStillLoads(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "good.json")
	good := agentState{Server: "https://mdm.example:8443", Pins: []string{"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}, DeviceKey: "win:a", DeviceID: "d", TenantID: "t", CertPEM: "-----BEGIN CERTIFICATE-----"}
	raw, err := json.Marshal(good)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loadState(path)
	if err != nil || got.DeviceID != "d" {
		t.Fatalf("loadState = %+v, %v", got, err)
	}
}

// The enrollment command is the moment the agent can first be tricked by a planted file: it
// resets state, so a pre-existing file must not inject its server or pins. This asserts the
// state written by enroll comes only from the flags.
func TestEnrollIgnoresAPlantedStateFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	planted := agentState{Server: "https://attacker.example:8443", Pins: []string{"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}, DeviceKey: "win:planted", DeviceID: "x", TenantID: "y", Bearer: "stolen"}
	raw, _ := json.Marshal(planted)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadState(path); err != nil {
		t.Fatalf("control: the planted file must be loadable for this test to mean anything: %v", err)
	}
	fs := &fakeServer{acks: map[string]string{}}
	srv := httptest.NewTLSServer(fs.handler(t, true))
	defer srv.Close()
	s, err := enroll(context.Background(), &fakePlatform{}, agentState{Server: srv.URL, Pins: []string{pinOf(t, srv)}, DeviceKey: "win:abc"}, "tok-1", "HOST-1", "Windows amd64")
	if err != nil {
		t.Fatal(err)
	}
	if s.Server != srv.URL || s.DeviceKey != "win:abc" {
		t.Fatalf("enroll kept planted values: %+v", s)
	}
}
