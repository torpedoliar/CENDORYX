package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// This file pins the Task 3 contract: the MDM only links to a central console after an admin
// confirmed the authority fingerprint out of band AND the authority's active key is already in
// its embedded ring. The fixtures below are entirely local and synthetic.

// memInstanceSettings is a minimal in-memory LifecycleDB. The registration path only persists
// license.connection; rejected attempts must leave it (and the ring) untouched.
type memInstanceSettings struct {
	mu     sync.Mutex
	values map[string][]byte
	puts   int
}

func newMemInstanceSettings() *memInstanceSettings {
	return &memInstanceSettings{values: map[string][]byte{}}
}

func (m *memInstanceSettings) ListInstanceSettings(context.Context) (map[string][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string][]byte, len(m.values))
	for k, v := range m.values {
		out[k] = append([]byte(nil), v...)
	}
	return out, nil
}

func (m *memInstanceSettings) PutInstanceSettings(_ context.Context, values map[string][]byte, _ string, _ store.SettingsAudit, _ bool, _ time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.puts++
	for k, v := range values {
		m.values[k] = append([]byte(nil), v...)
	}
	return len(values), nil
}

func (m *memInstanceSettings) GetLicenseReplacementFloor(context.Context) (*store.LicenseReplacementFloor, error) {
	return nil, nil
}

func (m *memInstanceSettings) GetInstanceLicense(context.Context) (*store.LicenseRecord, error) {
	return nil, nil
}

func (m *memInstanceSettings) InstallationTelemetry(context.Context) (int, string, error) {
	return 0, "", nil
}

func (m *memInstanceSettings) RaiseLicenseOfflineAlert(context.Context, time.Time) error { return nil }

func (m *memInstanceSettings) connection(t *testing.T) licenseserver.Connection {
	t.Helper()
	rows, err := m.ListInstanceSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var conn licenseserver.Connection
	if raw, ok := rows["license.connection"]; ok {
		if err := json.Unmarshal(raw, &conn); err != nil {
			t.Fatalf("decode license.connection: %v", err)
		}
	}
	return conn
}

// syntheticAuthority is a local authority plus the routes Task 2 added, with knobs to simulate
// a wrong fingerprint or a foreign signing key.
type syntheticAuthority struct {
	authority    *licenseserver.Authority
	info         licenseserver.AuthorityTrustInfo
	server       *httptest.Server
	mu           sync.Mutex
	registersHit int32
}

func newSyntheticAuthority(t *testing.T) *syntheticAuthority {
	t.Helper()
	key, err := secretbox.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	st := licenseserver.NewMemStore()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if _, err := licenseserver.LoadOrInitAuthority(context.Background(), st, box, now); err != nil {
		t.Fatalf("authority: %v", err)
	}
	authMgr, err := licenseserver.LoadOrInitAuthority(context.Background(), st, box, now)
	if err != nil {
		t.Fatalf("reload authority: %v", err)
	}
	sa := &syntheticAuthority{authority: authMgr, info: authMgr.TrustInfo()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/authority/info", func(w http.ResponseWriter, r *http.Request) {
		writeJSONSynthetic(w, http.StatusOK, sa.info)
	})
	mux.HandleFunc("POST /v1/installations/register", func(w http.ResponseWriter, r *http.Request) {
		sa.mu.Lock()
		sa.registersHit++
		sa.mu.Unlock()
		var req licenseserver.RegistrationRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONSynthetic(w, http.StatusBadRequest, map[string]string{"status": "invalid_request"})
			return
		}
		// The real route verifies the installation signature before redeeming the code.
		if _, err := licenseserver.VerifyRegistrationRequest(req, time.Now().UTC()); err != nil {
			writeJSONSynthetic(w, http.StatusUnauthorized, map[string]string{"status": "invalid_signature"})
			return
		}
		resp := licenseserver.RegistrationResponse{
			Status:               "registered",
			AuthorityFingerprint: sa.info.AuthorityFingerprint,
			Installation: licenseserver.Installation{
				ID:             req.InstanceID,
				CustomerID:     "synthetic-customer",
				KeyFingerprint: req.KeyFingerprint,
			},
			RegisteredAt: time.Now().UTC(),
		}
		// signWith is the authority used to sign; a foreign authority simulates an impostor.
		if err := sa.authority.SignRegistrationResponse(req, &resp); err != nil {
			writeJSONSynthetic(w, http.StatusInternalServerError, map[string]string{"status": "error"})
			return
		}
		writeJSONSynthetic(w, http.StatusCreated, resp)
	})
	sa.server = httptest.NewServer(mux)
	t.Cleanup(sa.server.Close)
	return sa
}

func writeJSONSynthetic(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

// mdmaFixture wires the MDM lifecycle against a synthetic authority.
type mdmFixture struct {
	lc       *licenseserver.Lifecycle
	db       *memInstanceSettings
	ring     license.KeyRing
	expected string
	cookie   *http.Cookie
	handler  http.Handler
}

func newMDMFixture(t *testing.T, sa *syntheticAuthority, ring license.KeyRing) *mdmFixture {
	t.Helper()
	instPub, instPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(instPub)
	instID := identity.Identity{
		ID:          "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		PublicKey:   instPub,
		PrivateKey:  instPriv,
		Fingerprint: hex.EncodeToString(fpSum[:]),
	}
	holder := new(identity.Holder)
	holder.Set(instID)

	db := newMemInstanceSettings()
	lc := &licenseserver.Lifecycle{DB: db, Identity: holder, Ring: ring, Version: "0.2.7-test", TrustSource: "test"}

	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{
		AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Role: "owner", Email: "owner@example.com", InstanceAdmin: true,
	}
	const token = "test-session-token"
	fa.created[string(auth.HashToken(token))] = true

	f := &mdmFixture{
		lc:       lc,
		db:       db,
		ring:     ring,
		expected: sa.info.AuthorityFingerprint,
		cookie:   &http.Cookie{Name: SessionCookie, Value: token},
	}
	f.handler = New(Options{
		Auth:             fa,
		License:          &fakeLicenseStore{},
		LicenseLifecycle: lc,
		LicenseKeys:      ring,
		AllowedOrigins:   []string{"http://localhost:5173"},
	})
	return f
}

func (f *mdmFixture) post(t *testing.T, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/instance/license", bytes.NewReader(raw))
	req.AddCookie(f.cookie)
	req.Header.Set("Origin", "http://localhost:5173")
	rr := httptest.NewRecorder()
	f.handler.ServeHTTP(rr, req)
	return rr
}

func (f *mdmFixture) getLicense(t *testing.T) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/v1/license", nil)
	req.AddCookie(f.cookie)
	rr := httptest.NewRecorder()
	f.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /v1/license = %d %s", rr.Code, rr.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func statusOf(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rr.Body.String(), err)
	}
	return body.Status
}

// TestRegisterCentralTrustBoundary is the Task 3 acceptance contract.
func TestRegisterCentralTrustBoundary(t *testing.T) {
	sa := newSyntheticAuthority(t)
	trustedRing := sa.authority.KeyRing()

	t.Run("wrong fingerprint is rejected before any code is sent", func(t *testing.T) {
		f := newMDMFixture(t, sa, trustedRing)
		rr := f.post(t, map[string]any{
			"action": "register", "url": sa.server.URL,
			"code":                           "CDX-REG-WRONG-FPRNT",
			"expected_authority_fingerprint": hex.EncodeToString(bytes.Repeat([]byte{0xab}, 32)),
		})
		if rr.Code != http.StatusUnprocessableEntity || statusOf(t, rr) != "authority_fingerprint_mismatch" {
			t.Fatalf("wrong fingerprint = %d %s, want 422 authority_fingerprint_mismatch", rr.Code, rr.Body.String())
		}
		if f.db.puts != 0 || f.db.connection(t).URL != "" {
			t.Fatalf("rejected registration mutated settings (%d puts, conn %+v)", f.db.puts, f.db.connection(t))
		}
		sa.mu.Lock()
		hits := sa.registersHit
		sa.mu.Unlock()
		if hits != 0 {
			t.Fatalf("registration request was sent despite fingerprint mismatch (%d hits)", hits)
		}
		if _, ok := f.ring[sa.info.ActiveKeyID]; !ok {
			t.Fatal("ring lost the trusted key")
		}
	})

	t.Run("untrusted authority key is refused even with matching fingerprint", func(t *testing.T) {
		foreign := newSyntheticAuthority(t)
		f := newMDMFixture(t, foreign, trustedRing)
		rr := f.post(t, map[string]any{
			"action": "register", "url": foreign.server.URL,
			"code":                           "CDX-REG-FOREIGN-01",
			"expected_authority_fingerprint": foreign.info.AuthorityFingerprint,
		})
		if rr.Code != http.StatusUnprocessableEntity || statusOf(t, rr) != "untrusted_authority" {
			t.Fatalf("foreign authority = %d %s, want 422 untrusted_authority", rr.Code, rr.Body.String())
		}
		if f.db.puts != 0 || f.db.connection(t).URL != "" {
			t.Fatal("untrusted authority mutated settings")
		}
		if f.ring.Len() != 1 {
			t.Fatalf("ring was extended by server data: %d keys", f.ring.Len())
		}
	})

	t.Run("key id reuse with different key material is refused", func(t *testing.T) {
		impostor := newSyntheticAuthority(t)
		impostor.info.ActiveKeyID = sa.info.ActiveKeyID // trusted id, foreign key bytes
		f := newMDMFixture(t, impostor, trustedRing)
		rr := f.post(t, map[string]any{
			"action": "register", "url": impostor.server.URL,
			"code":                           "CDX-REG-KEYID-REUSE",
			"expected_authority_fingerprint": impostor.info.AuthorityFingerprint,
		})
		if rr.Code != http.StatusUnprocessableEntity || statusOf(t, rr) != "untrusted_authority" {
			t.Fatalf("key id reuse = %d %s, want 422 untrusted_authority", rr.Code, rr.Body.String())
		}
	})

	t.Run("verified registration stores the connection only", func(t *testing.T) {
		f := newMDMFixture(t, sa, trustedRing)
		rr := f.post(t, map[string]any{
			"action": "register", "url": sa.server.URL,
			"code":                           "CDX-REG-GOOD0-GOOD0",
			"expected_authority_fingerprint": f.expected,
		})
		if rr.Code != http.StatusNoContent {
			t.Fatalf("register = %d %s, want 204", rr.Code, rr.Body.String())
		}
		conn := f.db.connection(t)
		if conn.URL != sa.server.URL || conn.LastCheckIn != nil || conn.Revoked {
			t.Fatalf("stored connection = %+v", conn)
		}
		rows, _ := f.db.ListInstanceSettings(context.Background())
		if _, ok := rows["license.signed_file"]; ok {
			t.Fatal("registration must not write a license file")
		}
		dto := f.getLicense(t)
		if dto["server_url"] != sa.server.URL || dto["managed"] != true {
			t.Fatalf("GET /v1/license after register = %v", dto)
		}
		sa.mu.Lock()
		hits := sa.registersHit
		sa.mu.Unlock()
		if hits != 1 {
			t.Fatalf("registration hits = %d, want 1", hits)
		}
	})

	t.Run("non instance admin is refused", func(t *testing.T) {
		f := newMDMFixture(t, sa, trustedRing)
		fa := newFakeAuth(t, "test-password-1234", "", "owner")
		fa.session = store.Session{
			AdminID: "admin-2", TenantID: "00000000-0000-0000-0000-000000000011",
			Role: "owner", Email: "other@example.com", InstanceAdmin: false,
		}
		fa.created[string(auth.HashToken(f.cookie.Value))] = true
		h := New(Options{Auth: fa, LicenseLifecycle: f.lc, LicenseKeys: f.ring, AllowedOrigins: []string{"http://localhost:5173"}})
		raw, _ := json.Marshal(map[string]any{
			"action": "register", "url": sa.server.URL, "code": "CDX-REG-NOADMIN-1",
			"expected_authority_fingerprint": f.expected,
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/instance/license", bytes.NewReader(raw))
		req.AddCookie(f.cookie)
		req.Header.Set("Origin", "http://localhost:5173")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("non-admin register = %d %s, want 403", rr.Code, rr.Body.String())
		}
		if f.db.puts != 0 {
			t.Fatal("non-admin request mutated settings")
		}
	})

	t.Run("missing or malformed fingerprint is refused", func(t *testing.T) {
		f := newMDMFixture(t, sa, trustedRing)
		for _, fp := range []string{"", "   ", "not-a-fingerprint", f.expected[:63], f.expected + "00"} {
			rr := f.post(t, map[string]any{
				"action": "register", "url": sa.server.URL,
				"code": "CDX-REG-BADFPR-0001", "expected_authority_fingerprint": fp,
			})
			if rr.Code != http.StatusUnprocessableEntity || statusOf(t, rr) != "authority_fingerprint_mismatch" {
				t.Fatalf("fingerprint %q = %d %s, want 422 authority_fingerprint_mismatch", fp, rr.Code, rr.Body.String())
			}
		}
	})

	t.Run("plain http outside loopback is refused", func(t *testing.T) {
		f := newMDMFixture(t, sa, trustedRing)
		rr := f.post(t, map[string]any{
			"action": "register", "url": "http://central.example.com:18800",
			"code": "CDX-REG-HTTP0-00001", "expected_authority_fingerprint": f.expected,
		})
		if rr.Code != http.StatusUnprocessableEntity || statusOf(t, rr) != "license_error" {
			t.Fatalf("plain http = %d %s, want 422 license_error", rr.Code, rr.Body.String())
		}
		if f.db.puts != 0 {
			t.Fatal("rejected transport mutated settings")
		}
	})

	t.Run("tampered signed response is refused", func(t *testing.T) {
		central := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/installations/register" {
				writeJSONSynthetic(w, http.StatusOK, sa.info)
				return
			}
			var req licenseserver.RegistrationRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			// Right shape, wrong signer: signed by a key outside the trusted ring.
			rogue := newSyntheticAuthority(t)
			resp := licenseserver.RegistrationResponse{
				Status: "registered", AuthorityFingerprint: sa.info.AuthorityFingerprint,
				Installation: licenseserver.Installation{ID: req.InstanceID, KeyFingerprint: req.KeyFingerprint},
				RegisteredAt: time.Now().UTC(),
			}
			_ = rogue.authority.SignRegistrationResponse(req, &resp)
			resp.KeyID = sa.info.ActiveKeyID
			writeJSONSynthetic(w, http.StatusCreated, resp)
		}))
		defer central.Close()
		f := newMDMFixture(t, sa, trustedRing)
		rr := f.post(t, map[string]any{
			"action": "register", "url": central.URL,
			"code": "CDX-REG-TAMPR-00001", "expected_authority_fingerprint": f.expected,
		})
		if rr.Code != http.StatusUnprocessableEntity || statusOf(t, rr) != "license_error" {
			t.Fatalf("tampered response = %d %s, want 422 license_error", rr.Code, rr.Body.String())
		}
		if f.db.puts != 0 {
			t.Fatal("unverified response stored a connection")
		}
	})

	t.Run("activate with fingerprint validates trust first", func(t *testing.T) {
		f := newMDMFixture(t, sa, trustedRing)
		rr := f.post(t, map[string]any{
			"action": "activate", "url": sa.server.URL, "code": "CDX-ACT-LEGACY-1",
			"expected_authority_fingerprint": hex.EncodeToString(bytes.Repeat([]byte{0xcd}, 32)),
		})
		if rr.Code != http.StatusUnprocessableEntity || statusOf(t, rr) != "authority_fingerprint_mismatch" {
			t.Fatalf("activate bad fingerprint = %d %s, want 422 authority_fingerprint_mismatch", rr.Code, rr.Body.String())
		}
		if f.db.puts != 0 {
			t.Fatal("rejected activate mutated settings")
		}
	})
}

// TestRegisterKeepsExistingLicense proves a registration-only change leaves an imported
// offline license (signed file) in place while updating the connection.
func TestRegisterKeepsExistingLicense(t *testing.T) {
	sa := newSyntheticAuthority(t)
	f := newMDMFixture(t, sa, sa.authority.KeyRing())

	// Pretend a v2 offline license is already installed.
	signed := []byte(`{"license":{"format_version":2,"instance_id":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","instance_key_fingerprint":"` +
		f.lc.Identity.Current().Fingerprint + `"},"signature":"c2ln"}`)
	f.db.values["license.signed_file"] = signed

	rr := f.post(t, map[string]any{
		"action": "register", "url": sa.server.URL, "code": "CDX-REG-KEEPL-0001",
		"expected_authority_fingerprint": f.expected,
	})
	if rr.Code != http.StatusNoContent {
		t.Fatalf("register = %d %s", rr.Code, rr.Body.String())
	}
	rows, err := f.db.ListInstanceSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rows["license.signed_file"], signed) {
		t.Fatalf("registration rewrote the installed license: %s", rows["license.signed_file"])
	}
	if f.db.connection(t).URL != sa.server.URL {
		t.Fatalf("connection not stored: %+v", f.db.connection(t))
	}
}

func TestRegisterErrorCodesMapped(t *testing.T) {
	sa := newSyntheticAuthority(t)
	trustedRing := sa.authority.KeyRing()

	for _, tc := range []struct {
		name       string
		action     string
		httpStatus int
		srvStatus  string
		wantHTTP   int
		wantStatus string
	}{
		{"code_used", "register", http.StatusConflict, "code_used", http.StatusConflict, "code_used"},
		{"code_expired", "register", http.StatusGone, "code_expired", http.StatusUnprocessableEntity, "code_expired"},
		{"code_revoked", "register", http.StatusGone, "code_revoked", http.StatusUnprocessableEntity, "code_revoked"},
		{"customer_mismatch", "register", http.StatusConflict, "customer_mismatch", http.StatusConflict, "customer_mismatch"},
		{"key_mismatch", "register", http.StatusConflict, "key_mismatch", http.StatusConflict, "key_mismatch"},
		{"customer_inactive", "register", http.StatusForbidden, "customer_inactive", http.StatusForbidden, "customer_inactive"},
		{"reg_not_found", "register", http.StatusNotFound, "not_found", http.StatusUnprocessableEntity, "registration_code_not_found"},
		{"act_not_found", "activate", http.StatusNotFound, "not_found", http.StatusUnprocessableEntity, "activation_code_not_found"},
		{"switch_not_registered", "switch", http.StatusNotFound, "not_found", http.StatusUnprocessableEntity, "installation_not_registered"},
		{"rate_limited", "register", http.StatusTooManyRequests, "rate_limited", http.StatusTooManyRequests, "rate_limited"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			central := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/authority/info" {
					writeJSONSynthetic(w, http.StatusOK, sa.info)
					return
				}
				writeJSONSynthetic(w, tc.httpStatus, map[string]string{"status": tc.srvStatus, "reason": "server detail"})
			}))
			defer central.Close()
			f := newMDMFixture(t, sa, trustedRing)
			payload := map[string]any{
				"action": tc.action, "url": central.URL,
				"code":                           "CDX-REG-ERR00-00001",
				"expected_authority_fingerprint": f.expected,
			}
			rr := f.post(t, payload)
			if rr.Code != tc.wantHTTP || statusOf(t, rr) != tc.wantStatus {
				t.Fatalf("%s: got %d %s, want %d %s", tc.name, rr.Code, rr.Body.String(), tc.wantHTTP, tc.wantStatus)
			}
		})
	}
}

var _ = errors.Is
var _ = base64.StdEncoding
