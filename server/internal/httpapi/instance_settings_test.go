package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// settingsBackend is an in-memory instance_settings table that remembers the last audit.
type settingsBackend struct {
	rows      map[string][]byte
	lastAudit store.SettingsAudit
	writes    int
}

func (b *settingsBackend) ListInstanceSettings(context.Context) (map[string][]byte, error) {
	out := map[string][]byte{}
	for k, v := range b.rows {
		out[k] = v
	}
	return out, nil
}

func (b *settingsBackend) PutInstanceSettings(_ context.Context, values map[string][]byte, _ string, audit store.SettingsAudit, _ bool, _ time.Time) (int, error) {
	for k, v := range values {
		b.rows[k] = v
	}
	b.lastAudit = audit
	b.writes++
	return len(values), nil
}

func instanceSettingsServer(t *testing.T, instanceAdmin bool) (http.Handler, *http.Cookie, *settingsBackend) {
	t.Helper()
	return instanceSettingsServerWith(t, instanceAdmin, nil)
}

func instanceSettingsServerWith(t *testing.T, instanceAdmin bool, tweak func(*Options)) (http.Handler, *http.Cookie, *settingsBackend) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Email: "owner@example.com",
		DisplayName: "Owner", Role: "owner", InstanceAdmin: instanceAdmin, ExpiresAt: time.Now().Add(time.Hour)}
	key, _ := secretbox.NewKey()
	box, _ := secretbox.New(key)
	be := &settingsBackend{rows: map[string][]byte{}}
	svc := settings.New(be, box, settings.Defaults())
	opts := Options{Auth: fa, Devices: &fakeReader{}, AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now, InstanceSettings: svc}
	if tweak != nil {
		tweak(&opts)
	}
	h := New(opts)
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login=%d", login.Code)
	}
	return h, login.Result().Cookies()[0], be
}

func settingsDo(h http.Handler, c *http.Cookie, method, path, body, origin string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.AddCookie(c)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// Only an instance admin reaches the settings; a tenant owner without the flag is refused.
func TestInstanceSettingsRequireTheInstanceAdminFlag(t *testing.T) {
	h, c, be := instanceSettingsServer(t, false)
	if rr := settingsDo(h, c, "GET", "/v1/instance/settings", "", ""); rr.Code != http.StatusForbidden {
		t.Fatalf("GET without the flag = %d, want 403", rr.Code)
	}
	if rr := settingsDo(h, c, "PUT", "/v1/instance/settings", `{"session_hours":4}`, "http://localhost:5173"); rr.Code != http.StatusForbidden || be.writes != 0 {
		t.Fatalf("PUT without the flag = %d writes=%d, want 403/0", rr.Code, be.writes)
	}
}

// PUT stores the change with an audit in the admin's tenant; the password is write-only.
func TestInstanceSettingsPutAuditsAndNeverReturnsSecrets(t *testing.T) {
	h, c, be := instanceSettingsServer(t, true)
	rr := settingsDo(h, c, "PUT", "/v1/instance/settings",
		`{"smtp_addr":"mail.example:587","smtp_from":"cdx@example.test","smtp_password":"hunter2-pass","session_hours":6}`, "http://localhost:5173")
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "hunter2") || !strings.Contains(rr.Body.String(), `"smtp_password_set":true`) {
		t.Fatalf("PUT response = %s", rr.Body.String())
	}
	if be.lastAudit.TenantID != "00000000-0000-0000-0000-000000000011" || be.lastAudit.Actor.Identifier != "owner@example.com" {
		t.Fatalf("audit = %+v", be.lastAudit)
	}
	if strings.Contains(string(be.rows[settings.KeySMTPPassword]), "hunter2") {
		t.Fatal("the password was stored in plaintext")
	}
	get := settingsDo(h, c, "GET", "/v1/instance/settings", "", "")
	var pub settings.Public
	if err := json.Unmarshal(get.Body.Bytes(), &pub); err != nil || pub.SMTPAddr != "mail.example:587" || pub.SessionHours != 6 || !pub.SMTPPasswordSet {
		t.Fatalf("GET = %s, %v", get.Body.String(), err)
	}
	for name, body := range map[string]string{
		"invalid value": `{"session_hours":0}`,
		"unknown field": `{"smtp_host":"x"}`,
	} {
		if rr := settingsDo(h, c, "PUT", "/v1/instance/settings", body, "http://localhost:5173"); rr.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", name, rr.Code)
		}
	}
	if rr := settingsDo(h, c, "PUT", "/v1/instance/settings", `{"session_hours":5}`, "https://evil.example"); rr.Code != http.StatusForbidden {
		t.Fatalf("foreign origin = %d, want 403", rr.Code)
	}
}

// "Kirim tes" sends through the configured relay right now, and reports its error.
func TestInstanceSettingsTestEmail(t *testing.T) {
	h, c, _ := instanceSettingsServer(t, true)
	if rr := settingsDo(h, c, "POST", "/v1/instance/settings/test", `{"channel":"email","destination":"ops@example.test"}`, "http://localhost:5173"); rr.Code != http.StatusConflict {
		t.Fatalf("test before SMTP is set = %d, want 409", rr.Code)
	}
	addr, got := oneShotSMTP(t)
	settingsDo(h, c, "PUT", "/v1/instance/settings", `{"smtp_addr":"`+addr+`","smtp_from":"cdx@example.test"}`, "http://localhost:5173")
	rr := settingsDo(h, c, "POST", "/v1/instance/settings/test", `{"channel":"email","destination":"ops@example.test"}`, "http://localhost:5173")
	if rr.Code != http.StatusOK {
		t.Fatalf("test email = %d %s", rr.Code, rr.Body.String())
	}
	select {
	case data := <-got:
		if !strings.Contains(data, "Subject: [Cendoryx] test notification") || !strings.Contains(data, "To: ops@example.test") {
			t.Fatalf("relay got %q", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the relay received nothing")
	}
	settingsDo(h, c, "PUT", "/v1/instance/settings", `{"smtp_addr":"127.0.0.1:1"}`, "http://localhost:5173")
	if rr := settingsDo(h, c, "POST", "/v1/instance/settings/test", `{"channel":"email","destination":"ops@example.test"}`, "http://localhost:5173"); rr.Code != http.StatusBadGateway || !strings.Contains(rr.Body.String(), "smtp connect failed") {
		t.Fatalf("test against a dead relay = %d %s, want 502 with the reason", rr.Code, rr.Body.String())
	}
}

// oneShotSMTP accepts one message and hands its DATA section over.
func oneShotSMTP(t *testing.T) (string, chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		say := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		say("220 test")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch line = strings.TrimRight(line, "\r\n"); {
			case line == "DATA":
				say("354 go")
				var b strings.Builder
				for {
					l, err := r.ReadString('\n')
					if err != nil || l == ".\r\n" {
						break
					}
					b.WriteString(l)
				}
				got <- b.String()
				say("250 ok")
			case line == "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	return ln.Addr().String(), got
}
