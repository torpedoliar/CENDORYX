package licenseserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/jackc/pgx/v5"
)

func TestLifecycleOutageAndRecoveredAuthority(t *testing.T) {
	dbURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := newTestHarness(t)
	pub, priv, fp := newInstKeys(t)
	id := identity.Identity{ID: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	holder := new(identity.Holder)
	holder.Set(id)
	lc := &Lifecycle{DB: db, Identity: holder, Ring: h.authority.KeyRing(), Version: "test"}
	db.SetManagedLicenseVerifier(lc.Verify)
	audit := store.SettingsAudit{}
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if migURL == "" {
		t.Skip("CENDORYX_TEST_MIGRATOR_URL not set")
	}
	mig, err := pgx.Connect(ctx, migURL)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close(context.Background())
	var existing int
	if err := mig.QueryRow(ctx, `SELECT count(*) FROM instance_settings WHERE key IN ($1,$2)`, statusKey, signedFileKey).Scan(&existing); err != nil || existing != 0 {
		t.Fatalf("test requires a clean license state: %d (%v)", existing, err)
	}
	defer func() {
		_, _ = mig.Exec(context.Background(), `DELETE FROM instance_settings WHERE key IN ($1,$2)`, statusKey, signedFileKey)
	}()
	db.SetAlertDelivery(store.AlertDelivery{EmailTo: "test@example.invalid", EmailTransport: true, TelegramChat: "test", TelegramTransport: true})
	f, _, _, err := h.authority.SignLicenseV2(id.ID, fp, 50, "enterprise", "monthly", 1, 0, h.now)
	if err != nil {
		t.Fatal(err)
	}
	a := httptest.NewServer(http.NotFoundHandler())
	a.Close()
	if err := lc.save(ctx, Connection{URL: a.URL}, &f, audit, h.now); err != nil {
		t.Fatal(err)
	}
	near := f.License.ExpiresAt.Add(-time.Hour)
	defer func() {
		_, _ = mig.Exec(context.Background(), `DELETE FROM alert_notification WHERE alert_id IN (SELECT id FROM alert WHERE type='license.server_unreachable' AND raised_at=$1)`, near)
		_, _ = mig.Exec(context.Background(), `DELETE FROM alert WHERE type='license.server_unreachable' AND raised_at=$1`, near)
	}()
	lc.tick(ctx, near)
	lc.tick(ctx, near)
	var channels int
	if err := mig.QueryRow(ctx, `SELECT count(DISTINCT n.channel) FROM alert_notification n JOIN alert a ON a.id=n.alert_id WHERE a.type='license.server_unreachable' AND a.raised_at=$1`, near).Scan(&channels); err != nil || channels != 2 {
		t.Fatalf("expected email and Telegram notifications: %d (%v)", channels, err)
	}
	s, err := lc.Status(ctx)
	if err != nil || !s.Unreachable || !s.Warned {
		t.Fatalf("outage not recorded: %+v (%v)", s, err)
	}
	rec, err := db.GetInstanceLicense(ctx)
	if err != nil || rec == nil || rec.Seats != 50 {
		t.Fatalf("outage replaced entitlement: %+v (%v)", rec, err)
	}
	var cached license.Payload
	if err := json.Unmarshal(rec.Payload, &cached); err != nil {
		t.Fatal(err)
	}
	if cached.Evaluate(near, true) != license.StateValid || cached.Evaluate(near.Add(2*time.Hour), true) != license.StateGrace || cached.Evaluate(near.Add(15*24*time.Hour), true) != license.StateExpired {
		t.Fatal("wrong outage grace boundaries")
	}
	pack, err := h.authority.ExportRecoveryPack("a sufficiently strong test passphrase", "", near)
	if err != nil {
		t.Fatal(err)
	}
	b := newTestHarness(t)
	if _, err := b.authority.ImportRecoveryPack(ctx, pack, "a sufficiently strong test passphrase", near); err != nil {
		t.Fatal(err)
	}
	b.advance(near.Sub(b.now))
	op := b.signIn(b.opEmail, b.opPass, b.opTOTP)
	var cust Customer
	created := b.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Recovered customer"}, op)
	if err := json.Unmarshal(created.Body.Bytes(), &cust); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("create customer: %d (%v)", created.Code, err)
	}
	request, err := ExportOfflineRequest(id, lc.Version, near)
	if err != nil {
		t.Fatal(err)
	}
	issued := b.do(http.MethodPost, "/v1/offline/sign", map[string]any{
		"customer_id": cust.ID, "seats": 80, "edition": "enterprise", "term": "monthly", "months": 2, "request": request,
	}, op)
	if issued.Code != http.StatusCreated {
		t.Fatalf("register at recovered authority: %d %s", issued.Code, issued.Body.String())
	}
	remote := httptest.NewServer(b.handler)
	defer remote.Close()
	if err := lc.Apply(ctx, "switch", remote.URL, "", nil, audit, near); err != nil {
		t.Fatal(err)
	}
	s, err = lc.Status(ctx)
	if err != nil || s.URL != remote.URL || s.Unreachable || s.LastCheckIn == nil {
		t.Fatalf("switch: %+v (%v)", s, err)
	}
	rec, err = db.GetInstanceLicense(ctx)
	if err != nil || rec == nil || rec.Seats != 80 {
		t.Fatalf("renewal not stored: %+v (%v)", rec, err)
	}
	var offline struct {
		License json.RawMessage `json:"license"`
	}
	if err := json.Unmarshal(issued.Body.Bytes(), &offline); err != nil {
		t.Fatal(err)
	}
	if err := lc.Apply(ctx, "import", "", "", offline.License, audit, near); !errors.Is(err, ErrOfflineSwitchConfirmRequired) {
		t.Fatalf("import without confirm_offline = %v, want ErrOfflineSwitchConfirmRequired", err)
	}
	if err := lc.ApplyWithOptions(ctx, "import", "", "", offline.License, audit, near, ApplyOptions{ConfirmOffline: true}); err == nil {
		t.Fatal("re-importing same IssuedAt while online must be rejected")
	}
	b.advance(time.Second)
	later := near.Add(time.Second)
	issued2 := b.do(http.MethodPost, "/v1/offline/sign", map[string]any{
		"customer_id": cust.ID, "seats": 80, "edition": "enterprise", "term": "monthly", "months": 2, "request": request,
	}, op)
	if issued2.Code != http.StatusCreated {
		t.Fatalf("re-sign offline: %d %s", issued2.Code, issued2.Body.String())
	}
	var offline2 struct {
		License json.RawMessage `json:"license"`
	}
	if err := json.Unmarshal(issued2.Body.Bytes(), &offline2); err != nil {
		t.Fatal(err)
	}
	if err := lc.ApplyWithOptions(ctx, "import", "", "", offline2.License, audit, later, ApplyOptions{ConfirmOffline: true}); err != nil {
		t.Fatal(err)
	}
	s, err = lc.Status(ctx)
	if err != nil || s.URL != "" {
		t.Fatalf("offline import must disconnect: %+v (%v)", s, err)
	}
	rec, err = db.GetInstanceLicense(ctx)
	if err != nil || rec == nil || rec.Seats != 80 {
		t.Fatalf("offline import did not retain entitlement: %+v (%v)", rec, err)
	}
}

func TestRevokeAfterActivateBypassBlocked(t *testing.T) {
	dbURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if dbURL == "" || migURL == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mig, err := pgx.Connect(ctx, migURL)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close(context.Background())

	var existing int
	if err := mig.QueryRow(ctx, `SELECT count(*) FROM instance_settings WHERE key IN ($1,$2)`, statusKey, signedFileKey).Scan(&existing); err != nil || existing != 0 {
		t.Fatalf("test requires a clean license state: %d (%v)", existing, err)
	}
	defer func() {
		_, _ = mig.Exec(context.Background(), `DELETE FROM instance_settings WHERE key IN ($1,$2)`, statusKey, signedFileKey)
	}()

	h := newTestHarness(t)
	pub, priv, fp := newInstKeys(t)
	id := identity.Identity{ID: "dddddddd-dddd-4ddd-8ddd-dddddddddddd", PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	holder := new(identity.Holder)
	holder.Set(id)
	lc := &Lifecycle{DB: db, Identity: holder, Ring: h.authority.KeyRing(), Version: "test"}
	db.SetManagedLicenseVerifier(lc.Verify)

	t1 := h.now.UTC()
	t0 := t1.Add(-time.Hour)
	t2 := t1.Add(time.Hour)
	f0, _, _, err := h.authority.SignLicenseV2(id.ID, fp, 10, "enterprise", "monthly", 1, 0, t0)
	if err != nil {
		t.Fatal(err)
	}
	f1, _, _, err := h.authority.SignLicenseV2(id.ID, fp, 25, "enterprise", "monthly", 1, 0, t1)
	if err != nil {
		t.Fatal(err)
	}
	f2, _, _, err := h.authority.SignLicenseV2(id.ID, fp, 60, "enterprise", "monthly", 1, 0, t2)
	if err != nil {
		t.Fatal(err)
	}

	raw := func(f license.File) json.RawMessage {
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	var activateFile license.File = f1
	var checkRevoked bool
	var checkFile license.File = f1

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/installations/activate":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"license": raw(activateFile)})
		case "/v1/installations/checkin":
			var req CheckInRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			resp := CheckInResponse{Status: "ok", CheckedInAt: t1, Revoked: checkRevoked}
			if checkRevoked {
				resp.RevokedReason = "revoked in test"
			} else {
				resp.License = raw(checkFile)
			}
			if err := h.authority.signCheckInResponse(req, &resp); err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	audit := store.SettingsAudit{}
	if err := lc.Apply(ctx, "activate", srv.URL, "CODE-1", nil, audit, t1); err != nil {
		t.Fatalf("initial activate: %v", err)
	}

	checkRevoked = true
	lc.tick(ctx, t1.Add(24*time.Hour))
	st, err := lc.Status(ctx)
	if err != nil || !st.Revoked {
		t.Fatalf("expected revoked status after check-in, got %+v (%v)", st, err)
	}

	// Replaying the same IssuedAt via activate must be blocked and keep Revoked=true.
	activateFile = f1
	err = lc.Apply(ctx, "activate", srv.URL, "CODE-2", nil, audit, t1.Add(25*time.Hour))
	if err == nil || !strings.Contains(err.Error(), "a newly issued license is required after revocation") {
		t.Fatalf("activate with same IssuedAt = %v, want newly issued license error", err)
	}
	if st, err = lc.Status(ctx); err != nil || !st.Revoked {
		t.Fatalf("same-IssuedAt activate cleared Revoked: %+v (%v)", st, err)
	}

	// Returning an older IssuedAt via activate must also be blocked and keep Revoked=true.
	activateFile = f0
	err = lc.Apply(ctx, "activate", srv.URL, "CODE-3", nil, audit, t1.Add(25*time.Hour))
	if err == nil || !strings.Contains(err.Error(), "a newly issued license is required after revocation") {
		t.Fatalf("activate with older IssuedAt = %v, want newly issued license error", err)
	}
	if st, err = lc.Status(ctx); err != nil || !st.Revoked {
		t.Fatalf("older-IssuedAt activate cleared Revoked: %+v (%v)", st, err)
	}

	// Returning the same IssuedAt via check-in must also be blocked and keep Revoked=true.
	checkRevoked = false
	checkFile = f1
	err = lc.Apply(ctx, "switch", srv.URL, "", nil, audit, t1.Add(25*time.Hour))
	if err == nil || !strings.Contains(err.Error(), "a newly issued license is required after revocation") {
		t.Fatalf("check-in with same IssuedAt = %v, want newly issued license error", err)
	}
	if st, err = lc.Status(ctx); err != nil || !st.Revoked {
		t.Fatalf("same-IssuedAt check-in cleared Revoked: %+v (%v)", st, err)
	}

	// Strictly newer license via activate succeeds and clears Revoked.
	activateFile = f2
	if err := lc.Apply(ctx, "activate", srv.URL, "CODE-4", nil, audit, t2); err != nil {
		t.Fatalf("activate with strictly newer license: %v", err)
	}
	if st, err = lc.Status(ctx); err != nil || st.Revoked || st.URL != srv.URL {
		t.Fatalf("expected active connection after newer license, got %+v (%v)", st, err)
	}
	rec, err := db.GetInstanceLicense(ctx)
	if err != nil || rec == nil || rec.Seats != 60 {
		t.Fatalf("expected 60-seat newer license installed, got %+v (%v)", rec, err)
	}
}
