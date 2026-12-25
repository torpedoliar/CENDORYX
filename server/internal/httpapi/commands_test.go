package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

const (
	cmdTestDevice  = "00000000-0000-0000-0000-000000000100"
	cmdTestCommand = "00000000-0000-0000-0000-0000000c0001"
)

type fakeCommands struct {
	cmd         store.Command
	created     bool
	page        store.CommandPage
	dispatchErr error
	listErr     error
	cancelErr   error

	dispatches int
	gotTenant  string
	gotDevice  string
	gotType    string
	gotInput   store.CommandInput
	gotKey     string
	gotActor   store.AuditActor
	gotSize    int
	gotID      string
}

func (f *fakeCommands) DispatchCommand(_ context.Context, tenantID, deviceID, commandType string, in store.CommandInput, key string, actor store.AuditActor, _ time.Time) (store.Command, bool, error) {
	f.dispatches++
	f.gotTenant, f.gotDevice, f.gotType, f.gotInput, f.gotKey, f.gotActor = tenantID, deviceID, commandType, in, key, actor
	return f.cmd, f.created, f.dispatchErr
}

func (f *fakeCommands) ListCommands(_ context.Context, tenantID, deviceID string, pageSize int, _ string) (store.CommandPage, error) {
	f.gotTenant, f.gotDevice, f.gotSize = tenantID, deviceID, pageSize
	return f.page, f.listErr
}

func (f *fakeCommands) CancelCommand(_ context.Context, tenantID, commandID string, actor store.AuditActor, _ time.Time) (store.Command, error) {
	f.gotTenant, f.gotID, f.gotActor = tenantID, commandID, actor
	return f.cmd, f.cancelErr
}

func commandsServer(t *testing.T, fc *fakeCommands, role string, mods ...func(*Options)) (http.Handler, []*http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	opts := Options{Auth: fa, Devices: &fakeReader{}, Commands: fc, AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now}
	for _, mod := range mods {
		mod(&opts)
	}
	h := New(opts)
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	return h, login.Result().Cookies()
}

func queuedCommand() store.Command {
	now := time.Date(2026, 11, 2, 7, 0, 0, 0, time.UTC)
	return store.Command{ID: cmdTestCommand, TenantID: "00000000-0000-0000-0000-000000000011", DeviceID: cmdTestDevice,
		Type: "lock", Payload: map[string]any{}, Status: "queued", IdempotencyKey: "k1",
		CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour), CreatedByType: "admin", CreatedByIdentifier: "owner@example.com"}
}

type cmdReq struct {
	method, path, body, key, origin string
}

func doCmd(h http.Handler, cookies []*http.Cookie, r cmdReq) *httptest.ResponseRecorder {
	req := httptest.NewRequest(r.method, r.path, strings.NewReader(r.body))
	req.Header.Set("Content-Type", "application/json")
	if r.key != "" {
		req.Header.Set(IdempotencyKeyHeader, r.key)
	}
	if r.origin != "" {
		req.Header.Set("Origin", r.origin)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func dispatchPath(device string) string { return "/v1/devices/" + device + "/commands" }

func TestDispatchCommandUsesSessionAndHeader(t *testing.T) {
	fc := &fakeCommands{cmd: queuedCommand(), created: true}
	h, cookies := commandsServer(t, fc, "helpdesk")
	rr := doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), body: `{"type":"lock"}`, key: "k1"})
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if fc.gotTenant != "00000000-0000-0000-0000-000000000011" || fc.gotDevice != cmdTestDevice || fc.gotType != "lock" || fc.gotKey != "k1" {
		t.Fatalf("tenant=%q device=%q type=%q key=%q", fc.gotTenant, fc.gotDevice, fc.gotType, fc.gotKey)
	}
	if fc.gotActor.Kind != "admin" || fc.gotActor.Identifier != "owner@example.com" || fc.gotActor.ID != "admin-1" {
		t.Fatalf("actor = %+v", fc.gotActor)
	}
	var body commandDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || body.ID != cmdTestCommand || body.Status != "queued" || body.CreatedAt != "2026-11-02T07:00:00Z" {
		t.Fatalf("body = %s", rr.Body.String())
	}

	// A replay of the same key answers 200 with the original command.
	fc.created = false
	if rr := doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), body: `{"type":"lock"}`, key: "k1"}); rr.Code != http.StatusOK {
		t.Fatalf("replay status = %d, want 200", rr.Code)
	}
}

func TestDispatchCommandValidation(t *testing.T) {
	long := strings.Repeat("x", 501)
	cases := []struct {
		name, path, body, key string
		want                  int
	}{
		{"missing idempotency key", dispatchPath(cmdTestDevice), `{"type":"lock"}`, "", http.StatusBadRequest},
		{"idempotency key with space", dispatchPath(cmdTestDevice), `{"type":"lock"}`, "a b", http.StatusBadRequest},
		{"idempotency key too long", dispatchPath(cmdTestDevice), `{"type":"lock"}`, strings.Repeat("k", 129), http.StatusBadRequest},
		{"not json", dispatchPath(cmdTestDevice), "type=lock", "k", http.StatusBadRequest},
		{"unknown field", dispatchPath(cmdTestDevice), `{"type":"lock","tenant_id":"x"}`, "k", http.StatusBadRequest},
		{"unknown type", dispatchPath(cmdTestDevice), `{"type":"install"}`, "k", http.StatusBadRequest},
		{"missing type", dispatchPath(cmdTestDevice), `{}`, "k", http.StatusBadRequest},
		{"message without text", dispatchPath(cmdTestDevice), `{"type":"message"}`, "k", http.StatusBadRequest},
		{"message blank text", dispatchPath(cmdTestDevice), `{"type":"message","text":"   "}`, "k", http.StatusBadRequest},
		{"message over 500", dispatchPath(cmdTestDevice), `{"type":"message","text":"` + long + `"}`, "k", http.StatusBadRequest},
		{"wipe without confirm", dispatchPath(cmdTestDevice), `{"type":"wipe"}`, "k", http.StatusBadRequest},
		{"lock with text", dispatchPath(cmdTestDevice), `{"type":"lock","text":"hi"}`, "k", http.StatusBadRequest},
		{"device id not a uuid", dispatchPath("not-a-uuid"), `{"type":"lock"}`, "k", http.StatusNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fc := &fakeCommands{cmd: queuedCommand(), created: true}
			h, cookies := commandsServer(t, fc, "admin")
			rr := doCmd(h, cookies, cmdReq{method: "POST", path: c.path, body: c.body, key: c.key})
			if rr.Code != c.want {
				t.Fatalf("status = %d, want %d body=%s", rr.Code, c.want, rr.Body.String())
			}
			if fc.dispatches != 0 {
				t.Fatalf("store was called %d times for a request rejected at the boundary", fc.dispatches)
			}
		})
	}
}

func TestDispatchCommandStoreOutcomes(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"foreign or unknown device", store.ErrDeviceNotFound, http.StatusNotFound},
		{"wipe confirm mismatch", store.ErrWipeConfirmMismatch, http.StatusBadRequest},
		{"key reused for another command", store.ErrIdempotencyKeyReused, http.StatusConflict},
		{"storage failure", errors.New("pq: permission denied for table command"), http.StatusInternalServerError},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fc := &fakeCommands{dispatchErr: c.err}
			h, cookies := commandsServer(t, fc, "owner")
			rr := doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), body: `{"type":"wipe","confirm":"TC52000101"}`, key: "k"})
			if rr.Code != c.want {
				t.Fatalf("status = %d, want %d", rr.Code, c.want)
			}
			if strings.Contains(rr.Body.String(), "permission denied") {
				t.Fatalf("leaked storage detail: %s", rr.Body.String())
			}
		})
	}
	t.Run("wipe confirm is passed to the store", func(t *testing.T) {
		fc := &fakeCommands{cmd: queuedCommand(), created: true}
		h, cookies := commandsServer(t, fc, "owner")
		doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), body: `{"type":"wipe","confirm":"TC52000101"}`, key: "k"})
		if fc.gotType != "wipe" || fc.gotInput.Confirm != "TC52000101" {
			t.Fatalf("type=%q input=%+v", fc.gotType, fc.gotInput)
		}
	})
}

func TestCommandRoutesRoleGate(t *testing.T) {
	for _, role := range []string{"viewer", "operator_manager"} {
		t.Run(role, func(t *testing.T) {
			fc := &fakeCommands{cmd: queuedCommand(), created: true}
			h, cookies := commandsServer(t, fc, role)
			if rr := doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), body: `{"type":"lock"}`, key: "k"}); rr.Code != http.StatusForbidden {
				t.Fatalf("dispatch status = %d, want 403", rr.Code)
			}
			if rr := doCmd(h, cookies, cmdReq{method: "POST", path: "/v1/commands/" + cmdTestCommand + "/cancel"}); rr.Code != http.StatusForbidden {
				t.Fatalf("cancel status = %d, want 403", rr.Code)
			}
			if fc.dispatches != 0 || fc.gotID != "" {
				t.Fatal("store reached despite a forbidden role")
			}
			// Reading the history only needs devices.read, which both roles hold.
			if rr := doCmd(h, cookies, cmdReq{method: "GET", path: dispatchPath(cmdTestDevice)}); rr.Code != http.StatusOK {
				t.Fatalf("list status = %d, want 200", rr.Code)
			}
		})
	}
	for _, role := range []string{"owner", "admin", "helpdesk"} {
		t.Run(role+" may dispatch", func(t *testing.T) {
			fc := &fakeCommands{cmd: queuedCommand(), created: true}
			h, cookies := commandsServer(t, fc, role)
			if rr := doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), body: `{"type":"reboot"}`, key: "k"}); rr.Code != http.StatusCreated {
				t.Fatalf("status = %d, want 201", rr.Code)
			}
		})
	}
	t.Run("no session", func(t *testing.T) {
		h, _ := commandsServer(t, &fakeCommands{}, "owner")
		if rr := doCmd(h, nil, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), body: `{"type":"lock"}`, key: "k"}); rr.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rr.Code)
		}
	})
}

func TestCommandRoutesOriginGuard(t *testing.T) {
	fc := &fakeCommands{cmd: queuedCommand(), created: true}
	h, cookies := commandsServer(t, fc, "owner")
	for _, r := range []cmdReq{
		{method: "POST", path: dispatchPath(cmdTestDevice), body: `{"type":"lock"}`, key: "k"},
		{method: "POST", path: "/v1/commands/" + cmdTestCommand + "/cancel"},
	} {
		r.origin = "https://evil.example"
		if rr := doCmd(h, cookies, r); rr.Code != http.StatusForbidden {
			t.Fatalf("%s from foreign origin = %d, want 403", r.path, rr.Code)
		}
	}
	if fc.dispatches != 0 || fc.gotID != "" {
		t.Fatal("a cross-origin request reached the store")
	}
	if rr := doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), body: `{"type":"lock"}`, key: "k", origin: "http://localhost:5173"}); rr.Code != http.StatusCreated {
		t.Fatalf("listed origin = %d, want 201", rr.Code)
	}
}

func TestListCommands(t *testing.T) {
	fc := &fakeCommands{page: store.CommandPage{Commands: []store.Command{queuedCommand()}, NextToken: "n"}}
	h, cookies := commandsServer(t, fc, "viewer")
	rr := doCmd(h, cookies, cmdReq{method: "GET", path: dispatchPath(cmdTestDevice) + "?page_size=500"})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if fc.gotSize != 100 || fc.gotDevice != cmdTestDevice || fc.gotTenant != "00000000-0000-0000-0000-000000000011" {
		t.Fatalf("size=%d device=%q tenant=%q", fc.gotSize, fc.gotDevice, fc.gotTenant)
	}
	var body listCommandsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || len(body.Commands) != 1 || body.NextPageToken != "n" {
		t.Fatalf("body = %s", rr.Body.String())
	}
	if rr := doCmd(h, cookies, cmdReq{method: "GET", path: dispatchPath(cmdTestDevice) + "?page_size=0"}); rr.Code != http.StatusBadRequest {
		t.Fatalf("page_size=0 = %d, want 400", rr.Code)
	}
	fc.listErr = store.ErrDeviceNotFound
	if rr := doCmd(h, cookies, cmdReq{method: "GET", path: dispatchPath(cmdTestDevice)}); rr.Code != http.StatusNotFound {
		t.Fatalf("foreign device list = %d, want 404", rr.Code)
	}
}

func TestCancelCommand(t *testing.T) {
	cancelled := queuedCommand()
	cancelled.Status = "cancelled"
	at := time.Now()
	cancelled.CancelledAt = &at
	cases := []struct {
		name string
		path string
		err  error
		want int
	}{
		{"queued becomes cancelled", "/v1/commands/" + cmdTestCommand + "/cancel", nil, http.StatusOK},
		{"not queued is a conflict", "/v1/commands/" + cmdTestCommand + "/cancel", store.ErrCommandNotCancellable, http.StatusConflict},
		{"foreign or unknown is 404", "/v1/commands/" + cmdTestCommand + "/cancel", store.ErrCommandNotFound, http.StatusNotFound},
		{"malformed id is 404", "/v1/commands/nope/cancel", nil, http.StatusNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fc := &fakeCommands{cmd: cancelled, cancelErr: c.err}
			h, cookies := commandsServer(t, fc, "helpdesk")
			rr := doCmd(h, cookies, cmdReq{method: "POST", path: c.path})
			if rr.Code != c.want {
				t.Fatalf("status = %d, want %d body=%s", rr.Code, c.want, rr.Body.String())
			}
			if c.want == http.StatusOK && (fc.gotTenant != "00000000-0000-0000-0000-000000000011" || fc.gotActor.Identifier != "owner@example.com") {
				t.Fatalf("tenant=%q actor=%+v", fc.gotTenant, fc.gotActor)
			}
		})
	}
}

func TestCommandRoutesAbsentWithoutStore(t *testing.T) {
	secret, _ := auth.NewTOTPSecret()
	h := New(Options{Auth: newFakeAuth(t, testPassword, secret, "owner"), Devices: &fakeReader{}, Now: time.Now})
	// Without a command store the route is not mounted at all: 404, not 401.
	if rr := doCmd(h, nil, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), body: "{}", key: "k"}); rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 when no command store is wired", rr.Code)
	}
}

// ADR 0015: install_app by package+channel resolves the newest release of that lane on
// the server side, and uninstall_app carries exactly one package. Both need the catalog
// wired; the fake records what the handler resolved.
func TestDispatchInstallByChannelAndUninstall(t *testing.T) {
	fs := &fakeAppStore{releases: []store.APKRelease{
		{ID: "00000000-0000-0000-0000-0000000000a1", TenantID: "00000000-0000-0000-0000-000000000011",
			Package: "com.wms.app", VersionCode: 7, SHA256: strings.Repeat("a", 64), SizeBytes: 1024, Channel: "stable"},
		{ID: "00000000-0000-0000-0000-0000000000a2", TenantID: "00000000-0000-0000-0000-000000000011",
			Package: "com.wms.app", VersionCode: 9, SHA256: strings.Repeat("b", 64), SizeBytes: 2048, Channel: "pilot"},
	}}
	fc := &fakeCommands{cmd: queuedCommand(), created: true}
	secret, _ := auth.NewTOTPSecret()
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: "admin", ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Commands: fc, Apps: fs, AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	cookies := loginReq(t, h, "owner@example.com", testPassword, code).Result().Cookies()

	// Package+stable resolves the version-7 release, not the pilot build.
	rr := doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), key: "k1",
		body: `{"type":"install_app","package":"com.wms.app","channel":"stable"}`})
	if rr.Code != http.StatusCreated {
		t.Fatalf("install by channel = %d body=%s", rr.Code, rr.Body.String())
	}
	if fc.gotInput.Release == nil || fc.gotInput.Release.VersionCode != 7 {
		t.Fatalf("resolved release = %+v, want the stable v7", fc.gotInput.Release)
	}

	// Package+pilot resolves v9.
	rr = doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), key: "k2",
		body: `{"type":"install_app","package":"com.wms.app","channel":"pilot"` + `}`})
	if rr.Code != http.StatusCreated || fc.gotInput.Release == nil || fc.gotInput.Release.VersionCode != 9 {
		t.Fatalf("install by pilot channel = %d release=%+v", rr.Code, fc.gotInput.Release)
	}

	// An unknown package+channel is 404, not a 500 or a silent resolve.
	rr = doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), key: "k3",
		body: `{"type":"install_app","package":"com.absent","channel":"stable"}`})
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown package = %d, want 404", rr.Code)
	}

	// uninstall_app carries one package through to the store input.
	rr = doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), key: "k4",
		body: `{"type":"uninstall_app","package":"com.old.app"}`})
	if rr.Code != http.StatusCreated || fc.gotInput.Package != "com.old.app" {
		t.Fatalf("uninstall = %d input=%+v", rr.Code, fc.gotInput)
	}

	// uninstall_app without a package is 400.
	rr = doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), key: "k5",
		body: `{"type":"uninstall_app"}`})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("uninstall without package = %d, want 400", rr.Code)
	}

	// clear_app_data carries one package through to the store input.
	rr = doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), key: "k6",
		body: `{"type":"clear_app_data","package":"com.symbol.datawedge"}`})
	if rr.Code != http.StatusCreated || fc.gotInput.Package != "com.symbol.datawedge" {
		t.Fatalf("clear_app_data = %d input=%+v", rr.Code, fc.gotInput)
	}

	// clear_app_data without package or targeting agent self is 400.
	for _, tc := range []struct {
		key  string
		body string
	}{
		{"k7", `{"type":"clear_app_data"}`},
		{"k8", `{"type":"clear_app_data","package":"id.cendoryx.agent"}`},
	} {
		rr = doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), key: tc.key, body: tc.body})
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("clear_app_data %s = %d, want 400", tc.body, rr.Code)
		}
	}
}

func TestDispatchResumeKioskAndRetireOnWipe(t *testing.T) {
	fc := &fakeCommands{cmd: queuedCommand(), created: true}
	hHelpdesk, cookiesHelpdesk := commandsServer(t, fc, "helpdesk")

	// resume_kiosk is allowed for helpdesk (CapDevicesCommand).
	rr := doCmd(hHelpdesk, cookiesHelpdesk, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), key: "rk1", body: `{"type":"resume_kiosk"}`})
	if rr.Code != http.StatusCreated || fc.gotType != store.CommandResumeKiosk {
		t.Fatalf("resume_kiosk helpdesk = %d type=%q body=%s", rr.Code, fc.gotType, rr.Body.String())
	}

	// helpdesk cannot set retire_on_wipe=true (lacks CapDevicesRetire -> 403).
	prevDispatches := fc.dispatches
	rr = doCmd(hHelpdesk, cookiesHelpdesk, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), key: "rw1", body: `{"type":"wipe","confirm":"SN-1","retire_on_wipe":true}`})
	if rr.Code != http.StatusForbidden || fc.dispatches != prevDispatches {
		t.Fatalf("retire_on_wipe helpdesk = %d dispatches=%d/%d body=%s", rr.Code, fc.dispatches, prevDispatches, rr.Body.String())
	}

	// admin/owner can set retire_on_wipe=true on wipe, and retire_on_wipe on non-wipe is 400.
	hOwner, cookiesOwner := commandsServer(t, fc, "owner")
	rr = doCmd(hOwner, cookiesOwner, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), key: "rw2", body: `{"type":"lock","retire_on_wipe":true}`})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("retire_on_wipe on lock = %d, want 400", rr.Code)
	}
	rr = doCmd(hOwner, cookiesOwner, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), key: "rw3", body: `{"type":"wipe","confirm":"SN-1","retire_on_wipe":true}`})
	if rr.Code != http.StatusCreated || !fc.gotInput.RetireOnWipe {
		t.Fatalf("retire_on_wipe owner = %d retire=%v body=%s", rr.Code, fc.gotInput.RetireOnWipe, rr.Body.String())
	}

	// store.ErrForbidden also maps to 403 at HTTP layer.
	fcErr := &fakeCommands{dispatchErr: store.ErrForbidden}
	hErr, cookiesErr := commandsServer(t, fcErr, "owner")
	rr = doCmd(hErr, cookiesErr, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), key: "rw4", body: `{"type":"wipe","confirm":"SN-1","retire_on_wipe":true}`})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("store.ErrForbidden status = %d, want 403", rr.Code)
	}
}

// #85: a malformed push_file is 400 (not a database error), and only an uploaded digest queues.
func TestDispatchPushFileNeedsAnUploadedFile(t *testing.T) {
	dir := t.TempDir()
	sha := strings.Repeat("a", 64)
	files := filepath.Join(dir, "files", "00000000-0000-0000-0000-000000000011")
	if err := os.MkdirAll(files, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(files, sha+".bin"), []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	fc := &fakeCommands{cmd: queuedCommand(), created: true}
	h, cookies := commandsServer(t, fc, "owner", func(o *Options) { o.APKDir = dir })
	body := func(name, sha, url, size string) string {
		return `{"type":"push_file","name":"` + name + `","sha256":"` + sha + `","size_bytes":` + size + `,"url":"` + url + `"}`
	}
	good := "/v1/agent/files/" + sha
	missing := strings.Repeat("b", 64)
	for label, b := range map[string]string{
		"external url":   body("a.txt", sha, "https://evil.example/a", "3"),
		"url of another": body("a.txt", sha, "/v1/agent/files/"+missing, "3"),
		"upper sha":      body("a.txt", strings.ToUpper(sha), good, "3"),
		"traversal sha":  body("a.txt", strings.Repeat("../", 21)+"a", good, "3"),
		"nul name":       body(`a\u0000.txt`, sha, good, "3"),
		"never uploaded": body("a.txt", missing, "/v1/agent/files/"+missing, "3"),
		"wrong size":     body("a.txt", sha, good, "4"),
	} {
		if rr := doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), body: b, key: "k1"}); rr.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", label, rr.Code, rr.Body.String())
		}
	}
	if fc.dispatches != 0 {
		t.Fatalf("refused commands reached the store %d times", fc.dispatches)
	}
	if rr := doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), body: body("a.txt", sha, good, "3"), key: "k2"}); rr.Code != http.StatusCreated {
		t.Fatalf("uploaded file = %d %s", rr.Code, rr.Body.String())
	}
}

// K8: the API refuses a helpdesk wipe before it reaches the store.
func TestDispatchWipeForbiddenForHelpdesk(t *testing.T) {
	for role, want := range map[string]int{"helpdesk": http.StatusForbidden, "admin": http.StatusCreated, "owner": http.StatusCreated} {
		fc := &fakeCommands{cmd: queuedCommand(), created: true}
		h, cookies := commandsServer(t, fc, role)
		rr := doCmd(h, cookies, cmdReq{method: "POST", path: dispatchPath(cmdTestDevice), body: `{"type":"wipe","confirm":"SN1"}`, key: "k1"})
		if rr.Code != want || (want == http.StatusForbidden && fc.dispatches != 0) {
			t.Errorf("wipe as %s = %d (dispatched %d) %s, want %d", role, rr.Code, fc.dispatches, rr.Body.String(), want)
		}
	}
}
