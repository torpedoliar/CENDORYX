package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/central"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

// Task 15: end-to-end acceptance of the central console, entirely local. One Central runs as
// a real httptest server (MemStore + real Authority), two MDM installations register against
// it as separate customers, and each MDM drives the real task runner, in-process executor and
// signed channel. The updater and backup are synthetic no-op doubles: no MSI lifecycle, no
// real upgrade, no shell, no live host.

// e2eUpgrader is a no-op Upgrader: it records a synthetic run and applies nothing.
type e2eUpgrader struct {
	mu       sync.Mutex
	recorded int
	applied  int
}

func (u *e2eUpgrader) RecordRun(context.Context, central.Task, string) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.recorded++
	return "00000000-0000-4000-8000-0000000000e1", nil
}

func (u *e2eUpgrader) Apply(context.Context, central.Task, string) (central.UpgradeRun, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.applied++
	return central.UpgradeRun{ID: "upd-e2e-1", ToVersion: "0.3.0", Applied: true}, nil
}

func (u *e2eUpgrader) FailRun(context.Context, string, string) error { return nil }

// e2eBackup is a no-op Backup: synthetic metadata, nothing written.
type e2eBackup struct{ calls int }

func (b *e2eBackup) RunNow(context.Context, string, string) (central.BackupRunResult, error) {
	b.calls++
	finished := time.Date(2026, 12, 15, 10, 5, 0, 0, time.UTC)
	return central.BackupRunResult{
		ID: "88888888-8888-4888-8888-888888888888", Status: "succeeded",
		FileName: "cendoryx-manual-e2e.tar.gz", SizeBytes: 1024,
		SHA256: strings.Repeat("ab", 32), FinishedAt: &finished,
	}, nil
}

// e2eCentral is the Central side: the real License Server handler over MemStore, with an
// operator row for direct store calls and a cookie-authenticated operator for the API.
type e2eCentral struct {
	store      *licenseserver.MemStore
	authority  *licenseserver.Authority
	handler    http.Handler
	server     *httptest.Server
	op         *http.Cookie
	now        time.Time
	ring       license.KeyRing
	totpSecret string
}

func newE2ECentral(t *testing.T) *e2eCentral {
	t.Helper()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	key, err := secretbox.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	st := licenseserver.NewMemStore()
	ctx := context.Background()
	authMgr, err := licenseserver.LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	passHash, err := auth.HashPassword(e2eOperatorPass)
	if err != nil {
		t.Fatal(err)
	}
	totpSecret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	sealedTOTP, err := box.Seal([]byte(totpSecret), "operator_totp:"+e2eOperatorEmail)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateOperator(ctx, licenseserver.OperatorCreate{
		Email: e2eOperatorEmail, DisplayName: "E2E Operator", Role: licenseserver.RoleOwner,
		PasswordHash: passHash, TOTPSecretSealed: sealedTOTP,
	}, now); err != nil {
		t.Fatal(err)
	}
	handler := licenseserver.NewHandler(licenseserver.Options{
		Store: st, Authority: authMgr, Box: box, SessionTTL: 8 * time.Hour,
		LoginPolicy: auth.DefaultLoginPolicy, LoginLimiter: ratelimit.New(200, 600),
		Now: func() time.Time { return now },
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	// 2FA is mandatory, so the operator logs in with a TOTP code for the fixed clock.
	code, err := auth.TOTPCode(totpSecret, uint64(now.Unix()/30))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"email": e2eOperatorEmail, "password": e2eOperatorPass, "totp_code": code})
	resp, err := http.Post(srv.URL+"/v1/auth/login", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login = %d", resp.StatusCode)
	}
	var cookie *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == licenseserver.SessionCookie {
			cookie = ck
		}
	}
	if cookie == nil {
		t.Fatal("no session cookie")
	}
	return &e2eCentral{store: st, authority: authMgr, handler: handler, server: srv, op: cookie, now: now, ring: authMgr.KeyRing(), totpSecret: totpSecret}
}

const (
	e2eOperatorEmail = "e2e-owner@vendor.example"
	e2eOperatorPass  = "e2e-owner-password-1"
)

// do sends one request to the Central handler with the operator session.
func (c *e2eCentral) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf strings.Builder
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(raw)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(buf.String()))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.op != nil {
		req.AddCookie(c.op)
	}
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	return rec
}

// e2eMDM is one synthetic MDM installation with its local task runner.
type e2eMDM struct {
	name       string
	customerID string
	instID     string
	fp         string
	priv       ed25519.PrivateKey
	runner     *central.TaskRunner
	store      *central.MemStore
	channel    *central.Channel
	upgrader   *e2eUpgrader
	backup     *e2eBackup
}

// register creates a customer and registers one installation through the real API, then
// builds the MDM's local runner bound to that identity.
func (c *e2eCentral) register(t *testing.T, name string) *e2eMDM {
	t.Helper()
	custRec := c.do(t, http.MethodPost, "/v1/customers", map[string]string{"name": name})
	if custRec.Code != http.StatusCreated {
		t.Fatalf("create customer = %d %s", custRec.Code, custRec.Body.String())
	}
	var cust licenseserver.Customer
	if err := json.Unmarshal(custRec.Body.Bytes(), &cust); err != nil {
		t.Fatal(err)
	}
	code := c.newRegistrationCode(t, cust.ID)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fp := identity.Fingerprint(pub)
	instID := e2eUUID()
	reg, err := licenseserver.SignRegistrationRequest(licenseserver.RegistrationPayload{
		RegistrationCode: code, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		ServerVersion: "0.2.8", Timestamp: c.now.Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if rec := c.do(t, http.MethodPost, "/v1/installations/register", reg); rec.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
	}

	id := identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	channel := &central.Channel{
		ServerURL: func(context.Context) string { return c.server.URL },
		Identity:  func() identity.Identity { return id },
		Ring:      c.ring,
		Now:       func() time.Time { return c.now },
	}
	st := central.NewMemStore()
	m := &e2eMDM{
		name: name, customerID: cust.ID, instID: instID, fp: fp, priv: priv,
		store: st, channel: channel, upgrader: &e2eUpgrader{}, backup: &e2eBackup{},
	}
	m.runner = central.NewTaskRunner(instID, st, func() central.Policy { return central.Policy{} },
		// The Lifecycle is a synthetic no-op (nil DB): TriggerCheckIn returns without doing
		// anything, so refresh_status is exercised without a license server or network.
		&central.TaskExecutor{Lifecycle: &licenseserver.Lifecycle{}, Upgrade: m.upgrader, Backup: m.backup}, channel)
	m.runner.Now = func() time.Time { return c.now }
	m.runner.Poll = channel.Poll
	return m
}

// propose creates a task for the installation as the Central operator.
func (c *e2eCentral) propose(t *testing.T, m *e2eMDM, body map[string]any) licenseserver.RemoteTask {
	t.Helper()
	rec := c.do(t, http.MethodPost, "/v1/installations/"+m.instID+"/tasks", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("propose %v = %d %s", body["action_type"], rec.Code, rec.Body.String())
	}
	var task licenseserver.RemoteTask
	if err := json.Unmarshal(rec.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	return task
}

// poll runs one poll on the MDM, which pulls Central's queue itself over the signed channel.
func (m *e2eMDM) poll(t *testing.T) {
	t.Helper()
	if err := m.runner.PollOnceFromServer(context.Background()); err != nil {
		t.Fatalf("poll: %v", err)
	}
}

// reportTask sends one signed status report for the installation.
func (c *e2eCentral) reportTask(t *testing.T, m *e2eMDM, taskID, status string, meta string) (int, licenseserver.TaskReportResponse) {
	t.Helper()
	payload := licenseserver.TaskReportPayload{
		InstanceID: m.instID, KeyFingerprint: m.fp, TaskID: taskID, Status: status,
		Timestamp: c.now.Format(time.RFC3339),
	}
	if meta != "" {
		payload.Meta = json.RawMessage(meta)
	}
	req, err := licenseserver.SignTaskReport(payload, m.priv)
	if err != nil {
		t.Fatal(err)
	}
	rec := c.do(t, http.MethodPost, "/v1/installations/tasks/"+taskID+"/report", req)
	var out licenseserver.TaskReportResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// newRegistrationCode mints a one-time code for customerID through the operator API.
func (c *e2eCentral) newRegistrationCode(t *testing.T, customerID string) string {
	t.Helper()
	rec := c.do(t, http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": customerID})
	if rec.Code != http.StatusCreated {
		t.Fatalf("registration code = %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Code == "" {
		t.Fatalf("code = %s (%v)", rec.Body.String(), err)
	}
	return out.Code
}

// TestCentralAcceptanceEndToEnd covers the locally runnable checklist items. Items that need
// real staging (MSI/Linux lifecycle, a real host upgrade) are not attempted here; the task
// report lists them.
func TestCentralAcceptanceEndToEnd(t *testing.T) {
	ctx := context.Background()
	c := newE2ECentral(t)
	a := c.register(t, "Pelanggan A")
	b := c.register(t, "Pelanggan B")

	t.Run("1 two customers stay isolated", func(t *testing.T) {
		if a.customerID == b.customerID {
			t.Fatal("fixtures share a customer")
		}
		listA, err := c.store.ListCustomerInstallations(ctx, a.customerID, c.now)
		if err != nil || len(listA) != 1 || listA[0].ID != a.instID {
			t.Fatalf("customer A installations = %+v, %v", listA, err)
		}
		if listB, _ := c.store.ListCustomerInstallations(ctx, b.customerID, c.now); len(listB) != 1 || listB[0].ID != b.instID {
			t.Fatalf("customer B installations = %+v", listB)
		}
		// Activity reads are customer-scoped in the query: pairing B's customer id with A's
		// installation returns nothing, never A's trail.
		if acts, err := c.store.ListInstallationActivity(ctx, a.instID, b.customerID, 10); err != nil || len(acts) != 0 {
			t.Fatalf("customer B read customer A's activity: %+v, %v", acts, err)
		}
		// A task proposed for A is never delivered to B.
		task := c.propose(t, a, map[string]any{"action_type": "refresh_status"})
		b.poll(t)
		if _, err := b.store.GetTask(ctx, task.ID); !errors.Is(err, central.ErrTaskNotFound) {
			t.Fatalf("B received A's task: %v", err)
		}
		a.poll(t)
		if _, err := a.store.GetTask(ctx, task.ID); err != nil {
			t.Fatalf("A did not receive its own task: %v", err)
		}
	})

	t.Run("2 registration codes: expired, used, revoked are refused", func(t *testing.T) {
		redeem := func(code string) error {
			pub, _, gerr := ed25519.GenerateKey(rand.Reader)
			if gerr != nil {
				t.Fatal(gerr)
			}
			_, err := c.store.RedeemRegistrationCode(ctx, e2eCodeHash(code), licenseserver.RegistrationPayload{
				RegistrationCode: code, InstanceID: e2eUUID(),
				PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: identity.Fingerprint(pub),
				ServerVersion: "0.2.8", Timestamp: c.now.Format(time.RFC3339),
			}, "127.0.0.1", c.now)
			return err
		}
		used := c.newRegistrationCode(t, a.customerID)
		if err := redeem(used); err != nil {
			t.Fatalf("first redeem: %v", err)
		}
		if err := redeem(used); !errors.Is(err, licenseserver.ErrCodeUsed) {
			t.Fatalf("reused code = %v, want ErrCodeUsed", err)
		}
		expired := c.newRegistrationCode(t, a.customerID)
		c.advance(48 * time.Hour)
		if err := redeem(expired); !errors.Is(err, licenseserver.ErrCodeExpired) {
			t.Fatalf("expired code = %v, want ErrCodeExpired", err)
		}
		c.advance(-48 * time.Hour)
		revoked := c.newRegistrationCode(t, a.customerID)
		codes, _ := c.store.ListRegistrationCodes(ctx)
		for _, rc := range codes {
			if rc.CodeHash == e2eCodeHash(revoked) {
				if _, err := c.store.RevokeRegistrationCode(ctx, rc.ID, "ops@vendor.example", "ops@vendor.example", c.now); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := redeem(revoked); !errors.Is(err, licenseserver.ErrCodeRevoked) {
			t.Fatalf("revoked code = %v, want ErrCodeRevoked", err)
		}
	})

	t.Run("3 wrong fingerprint or untrusted authority never changes MDM trust", func(t *testing.T) {
		id := identity.Identity{ID: a.instID, PublicKey: a.priv.Public().(ed25519.PublicKey), PrivateKey: a.priv, Fingerprint: a.fp}
		if _, err := licenseserver.Register(ctx, c.server.URL, "CDX-REG-AAAAA-BBBBB", strings.Repeat("0", 64), id, "0.2.8", c.now, c.ring); !errors.Is(err, licenseserver.ErrAuthorityFingerprintMismatch) {
			t.Fatalf("wrong fingerprint = %v, want ErrAuthorityFingerprintMismatch", err)
		}
		if _, err := licenseserver.Register(ctx, c.server.URL, "CDX-REG-AAAAA-BBBBB", strings.Repeat("0", 64), id, "0.2.8", c.now, license.KeyRing{}); !errors.Is(err, licenseserver.ErrUntrustedAuthority) && !errors.Is(err, licenseserver.ErrAuthorityFingerprintMismatch) {
			t.Fatalf("empty ring = %v, want untrusted/mismatch", err)
		}
	})

	t.Run("4 legacy activation and offline request/sign still work", func(t *testing.T) {
		custRec := c.do(t, http.MethodPost, "/v1/customers", map[string]string{"name": "Legacy Cust"})
		var cust licenseserver.Customer
		_ = json.Unmarshal(custRec.Body.Bytes(), &cust)
		codeRec := c.do(t, http.MethodPost, "/v1/activation-codes", map[string]any{
			"customer_id": cust.ID, "seats": 12, "edition": "enterprise", "term": "annual", "duration_months": 12, "valid_hours": 48,
		})
		var codeOut struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(codeRec.Body.Bytes(), &codeOut); err != nil || codeOut.Code == "" {
			t.Fatalf("activation code = %d %s", codeRec.Code, codeRec.Body.String())
		}
		pub, priv, gerr := ed25519.GenerateKey(rand.Reader)
		if gerr != nil {
			t.Fatal(gerr)
		}
		fp := identity.Fingerprint(pub)
		instID := e2eUUID()
		req, err := licenseserver.SignActivationRequest(licenseserver.ActivationPayload{
			ActivationCode: codeOut.Code, InstanceID: instID,
			PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
			ServerVersion: "0.2.0", Timestamp: c.now.Format(time.RFC3339),
		}, priv)
		if err != nil {
			t.Fatal(err)
		}
		rec := c.do(t, http.MethodPost, "/v1/installations/activate", req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("activate = %d %s", rec.Code, rec.Body.String())
		}
		var actResp struct {
			License json.RawMessage `json:"license"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &actResp)
		if _, err := license.VerifyForInstallation(actResp.License, c.ring, instID, fp); err != nil {
			t.Fatalf("activation license does not verify: %v", err)
		}

		offID := identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
		offReq, err := licenseserver.ExportOfflineRequest(offID, "0.2.0", c.now)
		if err != nil {
			t.Fatal(err)
		}
		// Login consumed the current TOTP step, so step-up uses the next one.
		totp, err := auth.TOTPCode(c.totpSecret, uint64(c.now.Unix()/30)+1)
		if err != nil {
			t.Fatal(err)
		}
		rec = c.do(t, http.MethodPost, "/v1/offline/sign", map[string]any{
			"customer_id": cust.ID, "seats": 12, "edition": "enterprise", "term": "annual", "months": 12, "request": offReq,
			"password": e2eOperatorPass, "totp_code": totp,
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("offline sign = %d %s", rec.Code, rec.Body.String())
		}
		var offResp struct {
			License json.RawMessage `json:"license"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &offResp)
		if _, err := license.VerifyForInstallation(offResp.License, c.ring, instID, fp); err != nil {
			t.Fatalf("offline license does not verify: %v", err)
		}
	})

	t.Run("6 metadata-only check-in and disconnected is not dead", func(t *testing.T) {
		first := e2eHealth()
		checkReq, err := licenseserver.SignCheckIn(licenseserver.CheckInPayload{
			InstanceID: a.instID, KeyFingerprint: a.fp, ServerVersion: "0.2.7", SeatsUsed: 5,
			Timestamp: c.now.Format(time.RFC3339), Health: &first,
		}, a.priv)
		if err != nil {
			t.Fatal(err)
		}
		if rec := c.do(t, http.MethodPost, "/v1/installations/checkin", checkReq); rec.Code != http.StatusOK {
			t.Fatalf("check-in = %d %s", rec.Code, rec.Body.String())
		}
		inst, err := c.store.GetInstallation(ctx, a.instID, c.now)
		if err != nil {
			t.Fatal(err)
		}
		if inst.LastHealth == nil || inst.LastHealth.LastBackupStatus != "succeeded" {
			t.Fatalf("health not stored: %+v", inst.LastHealth)
		}
		raw, _ := json.Marshal(inst.LastHealth)
		for _, forbidden := range []string{"backup_path", "destination", "last_backup_file", "error_message"} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("stored health carries %q: %s", forbidden, raw)
			}
		}
		if inst.ConnectionState != "connected" {
			t.Fatalf("connection_state = %q, want connected", inst.ConnectionState)
		}
		laterInst, _ := c.store.GetInstallation(ctx, a.instID, c.now.Add(27*time.Hour))
		if laterInst.ConnectionState != "disconnected" {
			t.Fatalf("silent installation = %q, want disconnected", laterInst.ConnectionState)
		}
	})

	t.Run("7 approval and window are enforced", func(t *testing.T) {
		task := c.propose(t, a, map[string]any{"action_type": "sync_license", "params": map[string]any{
			"seats": 5, "edition": "enterprise", "term": "annual", "months": 12,
		}})
		a.poll(t)
		if stored, _ := a.store.GetTask(ctx, task.ID); stored.Status != central.StatusPendingApproval {
			t.Fatalf("mutating task without approval = %s", stored.Status)
		}
		late := c.propose(t, a, map[string]any{"action_type": "refresh_status", "window": map[string]any{
			"start": c.now.Add(-2 * time.Hour).Format(time.RFC3339), "end": c.now.Add(-time.Hour).Format(time.RFC3339),
		}})
		a.poll(t)
		if got, _ := a.store.GetTask(ctx, late.ID); got.Status != central.StatusExpired {
			t.Fatalf("past-window task = %s, want expired", got.Status)
		}
	})

	t.Run("8 duplicate is executed once; crash is not auto-rerun", func(t *testing.T) {
		task := c.propose(t, a, map[string]any{"action_type": "refresh_status"})
		a.poll(t)
		before, _ := a.store.GetTask(ctx, task.ID)
		a.poll(t)
		after, _ := a.store.GetTask(ctx, task.ID)
		if before.Status != central.StatusSucceeded || after.Status != central.StatusSucceeded || !after.UpdatedAt.Equal(before.UpdatedAt) {
			t.Fatalf("replay changed the task: %+v -> %+v", before, after)
		}
		crash := central.Task{
			TaskID: e2eUUID(), InstallationID: a.instID, ActionType: central.ActionBackupLocal,
			Params: json.RawMessage(`{}`), Status: central.StatusExecuting, ExpiresAt: c.now.Add(time.Hour),
		}
		if _, _, err := a.store.UpsertPolledTask(ctx, crash, c.now); err != nil {
			t.Fatal(err)
		}
		if err := a.runner.ReconcileStartup(ctx); err != nil {
			t.Fatal(err)
		}
		if got, _ := a.store.GetTask(ctx, crash.TaskID); got.Status != central.StatusManualCheck {
			t.Fatalf("crash-left task = %s, want manual_check_required", got.Status)
		}
		if a.backup.calls != 0 {
			t.Fatal("crash-left backup was re-run")
		}
	})

	t.Run("9 invalid package metadata and terminal idempotency", func(t *testing.T) {
		// Reported directly (not polled) so the Central state machine itself is exercised:
		// delivered -> executing -> succeeded, then a terminal replay and a rewind attempt.
		task := c.propose(t, b, map[string]any{"action_type": "refresh_status"})
		if code, _ := c.reportTask(t, b, task.ID, licenseserver.TaskStatusDelivered, ""); code != http.StatusOK {
			t.Fatalf("delivered report = %d", code)
		}
		if code, _ := c.reportTask(t, b, task.ID, licenseserver.TaskStatusExecuting, ""); code != http.StatusOK {
			t.Fatalf("executing report = %d", code)
		}
		if code, _ := c.reportTask(t, b, task.ID, licenseserver.TaskStatusSucceeded, ""); code != http.StatusOK {
			t.Fatalf("succeeded report = %d", code)
		}
		// Identical replay is acknowledged; a different status on a terminal task is refused.
		if code, resp := c.reportTask(t, b, task.ID, licenseserver.TaskStatusSucceeded, ""); code != http.StatusOK || resp.Task.Status != licenseserver.TaskStatusSucceeded {
			t.Fatalf("idempotent replay = %d %+v", code, resp.Task)
		}
		if code, _ := c.reportTask(t, b, task.ID, licenseserver.TaskStatusExecuting, ""); code != http.StatusConflict {
			t.Fatalf("rewind terminal = %d, want 409", code)
		}
		// Path-shaped metadata is refused before storage.
		task2 := c.propose(t, b, map[string]any{"action_type": "refresh_status"})
		if code, _ := c.reportTask(t, b, task2.ID, licenseserver.TaskStatusDelivered, `{"file_name":"/var/backups/x.tar.gz"}`); code != http.StatusBadRequest {
			t.Fatalf("path metadata = %d, want 400", code)
		}
		// An upgrade proposal naming an unknown release is refused before any task exists,
		// so no task can ever hand an invalid package to the updater.
		rec := c.do(t, http.MethodPost, "/v1/installations/"+b.instID+"/tasks", map[string]any{
			"action_type": "upgrade_official", "params": map[string]any{"release_id": e2eUUID()},
			"window": map[string]any{"start": c.now.Format(time.RFC3339), "end": c.now.Add(time.Hour).Format(time.RFC3339)},
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("unknown release proposal = %d %s, want 400", rec.Code, rec.Body.String())
		}
	})

	t.Run("mutating task runs only after local approval (synthetic backup)", func(t *testing.T) {
		task := c.propose(t, a, map[string]any{"action_type": "backup_local"})
		a.poll(t)
		if err := a.runner.ApproveAndExecute(ctx, task.ID, "owner@example.com"); err != nil {
			t.Fatalf("approve backup: %v", err)
		}
		if a.backup.calls != 1 {
			t.Fatalf("backup calls = %d", a.backup.calls)
		}
		if got, _ := a.store.GetTask(ctx, task.ID); got.Status != central.StatusSucceeded {
			t.Fatalf("backup task = %s", got.Status)
		}
	})
}

var _ = secretbox.New

// advance moves the shared fixed clock.
func (c *e2eCentral) advance(d time.Duration) { c.now = c.now.Add(d) }

// e2eCodeHash mirrors the server's normalization before hashing a one-time code.
func e2eCodeHash(code string) string {
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(code))))
	return hex.EncodeToString(sum[:])
}

// e2eHealth is a metadata-only health report with every allowlisted field set.
func e2eHealth() licenseserver.ReportedHealth {
	return licenseserver.ReportedHealth{
		DatabaseOK: true, DiskFreeBytes: 1 << 30, CertificatesOK: true, UpdaterReachable: true,
		LastBackupStatus: "succeeded", LastBackupSizeByte: 2048,
		LastBackupSHA256: strings.Repeat("ab", 32), LastBackupAt: "2026-12-14T09:00:00Z",
	}
}

// e2eUUID returns a random RFC 4122 v4 UUID.
func e2eUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
