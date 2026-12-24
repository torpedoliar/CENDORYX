package licenseserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func TestPGUpdateOperatorLastOwnerAndConcurrency(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	box := testBox(t)
	now := time.Now().UTC().Truncate(time.Second)

	passHash, _ := auth.HashPassword("pg-owner-password-123")
	sec1, _ := auth.NewTOTPSecret()
	sealed1, _ := box.Seal([]byte(sec1), operatorTOTPLabel("owner1@vendor.example"))
	owner1, err := st.CreateOperator(ctx, OperatorCreate{
		Email: "owner1@vendor.example", DisplayName: "Owner 1", Role: RoleOwner,
		PasswordHash: passHash, TOTPSecretSealed: sealed1,
	}, now)
	if err != nil {
		t.Fatal(err)
	}

	// Consume a TOTP step and verify anti-replay in PGStore.
	step := now.Unix() / 30
	ok1, err := st.ConsumeTOTPCode(ctx, owner1.ID, step)
	if err != nil || !ok1 {
		t.Fatalf("first ConsumeTOTPCode = %v, %v", ok1, err)
	}
	ok2, err := st.ConsumeTOTPCode(ctx, owner1.ID, step)
	if err != nil || ok2 {
		t.Fatalf("replay ConsumeTOTPCode = %v, %v, want false", ok2, err)
	}

	// Demoting or deactivating the last active owner returns ErrLastOwner.
	demote := RoleOperator
	if _, err := st.UpdateOperator(ctx, owner1.ID, OperatorUpdate{Role: &demote}, now); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("demote last owner = %v, want ErrLastOwner", err)
	}
	inactive := false
	if _, err := st.UpdateOperator(ctx, owner1.ID, OperatorUpdate{Active: &inactive}, now); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("deactivate last owner = %v, want ErrLastOwner", err)
	}

	// Create a second operator and a session; concurrently deactivate vs rotate TOTP.
	sec2, _ := auth.NewTOTPSecret()
	sealed2, _ := box.Seal([]byte(sec2), operatorTOTPLabel("op2@vendor.example"))
	op2, err := st.CreateOperator(ctx, OperatorCreate{
		Email: "op2@vendor.example", DisplayName: "Op 2", Role: RoleOperator,
		PasswordHash: passHash, TOTPSecretSealed: sealed2,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	_, tokHash, _ := auth.NewSessionToken()
	if err := st.CreateSession(ctx, op2.ID, tokHash, now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}

	sec3, _ := auth.NewTOTPSecret()
	sealed3, _ := box.Seal([]byte(sec3), operatorTOTPLabel("op2@vendor.example"))

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		f := false
		_, _ = st.UpdateOperator(ctx, op2.ID, OperatorUpdate{Active: &f}, now)
	}()
	go func() {
		defer wg.Done()
		<-start
		_, _ = st.UpdateOperator(ctx, op2.ID, OperatorUpdate{TOTPSecretSealed: &sealed3}, now)
	}()
	close(start)
	wg.Wait()

	gotOp2, err := st.GetOperator(ctx, op2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotOp2.Active {
		t.Fatalf("concurrent deactivate + TOTP update left operator active=true")
	}
	if _, err := st.LookupSession(ctx, tokHash, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session after concurrent UpdateOperator = %v, want ErrNotFound", err)
	}

	// Updating TOTP clears totp_last_step so the new secret works on the same step.
	sec4, _ := auth.NewTOTPSecret()
	sealed4, _ := box.Seal([]byte(sec4), operatorTOTPLabel(owner1.Email))
	if _, err := st.UpdateOperator(ctx, owner1.ID, OperatorUpdate{TOTPSecretSealed: &sealed4}, now); err != nil {
		t.Fatal(err)
	}
	okAfterRotate, err := st.ConsumeTOTPCode(ctx, owner1.ID, step)
	if err != nil || !okAfterRotate {
		t.Fatalf("ConsumeTOTPCode after TOTP secret change = %v, %v, want true", okAfterRotate, err)
	}
}

func TestAuditLogAppendOnlyForAppRole(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dbURL, pool := testpg.CentralDB(t, ctx, true)

	// Ensure role cendoryx_license exists with a synthetic test password and apply deploy/license-server-role.sql.
	testPass := "synthetic_role_test_pw"
	if _, err := pool.Exec(ctx, fmt.Sprintf(`DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_license') THEN
    CREATE ROLE cendoryx_license LOGIN PASSWORD '%s' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT;
  ELSE
    ALTER ROLE cendoryx_license PASSWORD '%s';
  END IF;
END $$;`, testPass, testPass)); err != nil {
		t.Fatalf("ensure cendoryx_license role: %v", err)
	}

	// migrate-central and the installers keep their bookkeeping in this schema.
	if _, err := pool.Exec(ctx, `CREATE SCHEMA cendoryx_deploy; CREATE TABLE cendoryx_deploy.applied_migration (name text PRIMARY KEY); REVOKE ALL ON SCHEMA cendoryx_deploy FROM PUBLIC`); err != nil {
		t.Fatal(err)
	}

	roleSQL, err := os.ReadFile(filepath.Join("..", "..", "..", "deploy", "license-server-role.sql"))
	if err != nil {
		t.Fatalf("read license-server-role.sql: %v", err)
	}
	if _, err := pool.Exec(ctx, string(roleSQL)); err != nil {
		t.Fatalf("apply license-server-role.sql: %v", err)
	}

	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword("cendoryx_license", testPass)
	appConn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatalf("connect as cendoryx_license: %v", err)
	}
	defer appConn.Close(context.Background())

	var id int64
	if err := appConn.QueryRow(ctx, `INSERT INTO license_audit_log (actor_type, actor_id, actor_label, action, target_type, target_id, details)
		VALUES ('operator', 'id-1', 'op@test', 'test.insert', 'operator', 'id-1', '{}'::jsonb) RETURNING id`).Scan(&id); err != nil {
		t.Fatalf("INSERT as cendoryx_license failed: %v", err)
	}

	assertDenied42501 := func(label, sql string, args ...any) {
		t.Helper()
		_, err := appConn.Exec(ctx, sql, args...)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("%s as cendoryx_license = %v, want SQLSTATE 42501", label, err)
		}
	}
	// The in-app backup runs pg_dump as this role, so it must be able to read that schema.
	if _, err := appConn.Exec(ctx, `BEGIN; LOCK TABLE cendoryx_deploy.applied_migration IN ACCESS SHARE MODE; COMMIT`); err != nil {
		t.Fatalf("backup lock on cendoryx_deploy as cendoryx_license: %v", err)
	}
	assertDenied42501("write applied_migration", `INSERT INTO cendoryx_deploy.applied_migration (name) VALUES ('x')`)
	assertDenied42501("UPDATE license_audit_log", `UPDATE license_audit_log SET action = 'tampered' WHERE id = $1`, id)
	assertDenied42501("DELETE license_audit_log", `DELETE FROM license_audit_log WHERE id = $1`, id)
	assertDenied42501("TRUNCATE license_audit_log", `TRUNCATE TABLE license_audit_log`)

	// Also verify Migration 0007 schema additions are present and expand-only.
	var dataType, isNullable string
	if err := pool.QueryRow(ctx, `SELECT data_type, is_nullable FROM information_schema.columns
		WHERE table_name = 'license_operator' AND column_name = 'totp_last_step'`).Scan(&dataType, &isNullable); err != nil {
		t.Fatalf("check totp_last_step column: %v", err)
	}
	if !strings.EqualFold(dataType, "bigint") || !strings.EqualFold(isNullable, "YES") {
		t.Fatalf("totp_last_step = (%s, nullable=%s), want (bigint, YES)", dataType, isNullable)
	}
}

func TestPGConcurrentOwnerDemoteDeactivateSerialized(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	box := testBox(t)
	now := time.Now().UTC().Truncate(time.Second)

	passHash, err := auth.HashPassword("concurrent-owner-test-pw")
	if err != nil {
		t.Fatal(err)
	}
	makeOwner := func(email string) Operator {
		sec, err := auth.NewTOTPSecret()
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := box.Seal([]byte(sec), operatorTOTPLabel(email))
		if err != nil {
			t.Fatal(err)
		}
		op, err := st.CreateOperator(ctx, OperatorCreate{
			Email:            email,
			DisplayName:      email,
			Role:             RoleOwner,
			PasswordHash:     passHash,
			TOTPSecretSealed: sealed,
		}, now)
		if err != nil {
			t.Fatal(err)
		}
		return op
	}

	// 1. Direct PGStore concurrency stress: 5 rounds racing demote vs deactivate on 2 owners.
	for iter := 0; iter < 5; iter++ {
		o1 := makeOwner(fmt.Sprintf("race-a-%d@test", iter))
		o2 := makeOwner(fmt.Sprintf("race-b-%d@test", iter))

		// Clean previous owners so exactly 2 active owners exist for this round.
		ops, err := st.ListOperators(ctx)
		if err != nil {
			t.Fatal(err)
		}
		demote := RoleOperator
		for _, op := range ops {
			if op.ID != o1.ID && op.ID != o2.ID && op.Role == RoleOwner && op.Active {
				if _, err := st.UpdateOperator(ctx, op.ID, OperatorUpdate{Role: &demote}, now); err != nil {
					t.Fatal(err)
				}
			}
		}

		inactive := false
		start := make(chan struct{})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, errs[0] = st.UpdateOperator(ctx, o1.ID, OperatorUpdate{Role: &demote}, now)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, errs[1] = st.UpdateOperator(ctx, o2.ID, OperatorUpdate{Active: &inactive}, now)
		}()
		close(start)
		wg.Wait()

		okCount := 0
		lastOwnerCount := 0
		for _, e := range errs {
			if e == nil {
				okCount++
			} else if errors.Is(e, ErrLastOwner) {
				lastOwnerCount++
			} else {
				t.Fatalf("iter %d: unexpected concurrent UpdateOperator error (possible deadlock): %v", iter, e)
			}
		}
		if okCount != 1 || lastOwnerCount != 1 {
			t.Fatalf("iter %d: got ok=%d last_owner=%d errs=%v, want 1 and 1", iter, okCount, lastOwnerCount, errs)
		}
	}

	// 2. HTTP handler concurrency: two owners race PATCH /v1/operators/{id}; expect one 200 and one 409 (never 500).
	ops, err := st.ListOperators(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var curOwnerID string
	for _, op := range ops {
		if op.Role == RoleOwner && op.Active {
			curOwnerID = op.ID
		}
	}
	if curOwnerID == "" {
		t.Fatal("missing surviving active owner")
	}
	actorSec1, _ := auth.NewTOTPSecret()
	sealed1, _ := box.Seal([]byte(actorSec1), operatorTOTPLabel("http-owner1@test"))
	hOwner1, err := st.CreateOperator(ctx, OperatorCreate{
		Email: "http-owner1@test", DisplayName: "O1", Role: RoleOwner,
		PasswordHash: passHash, TOTPSecretSealed: sealed1,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	actorSec2, _ := auth.NewTOTPSecret()
	sealed2, _ := box.Seal([]byte(actorSec2), operatorTOTPLabel("http-owner2@test"))
	hOwner2, err := st.CreateOperator(ctx, OperatorCreate{
		Email: "http-owner2@test", DisplayName: "O2", Role: RoleOwner,
		PasswordHash: passHash, TOTPSecretSealed: sealed2,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	// Remove extra surviving owner so only hOwner1 + hOwner2 remain active owners.
	demote := RoleOperator
	if _, err := st.UpdateOperator(ctx, curOwnerID, OperatorUpdate{Role: &demote}, now); err != nil {
		t.Fatal(err)
	}

	authMgr, err := LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(Options{
		Store:        st,
		Authority:    authMgr,
		Box:          box,
		DataDir:      t.TempDir(),
		SessionTTL:   time.Hour,
		LoginPolicy:  auth.DefaultLoginPolicy,
		LoginLimiter: ratelimit.New(50, 100),
		Now:          func() time.Time { return now },
	})
	signInPG := func(email, totpSec string) *http.Cookie {
		code, _ := auth.TOTPCode(totpSec, uint64(now.Unix()/30))
		body, _ := json.Marshal(map[string]string{
			"email": email, "password": "concurrent-owner-test-pw", "totp_code": code,
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/login", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("login %s = %d %s", email, rec.Code, rec.Body.String())
		}
		return rec.Result().Cookies()[0]
	}
	c1 := signInPG("http-owner1@test", actorSec1)
	c2 := signInPG("http-owner2@test", actorSec2)

	stepNow := now.Add(30 * time.Second)
	code1, _ := auth.TOTPCode(actorSec1, uint64(stepNow.Unix()/30))
	code2, _ := auth.TOTPCode(actorSec2, uint64(stepNow.Unix()/30))
	now = stepNow

	start := make(chan struct{})
	codes := make([]int, 2)
	bodies := make([]string, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	patchRace := func(idx int, targetID string, actorCookie *http.Cookie, totpCode string) {
		defer wg.Done()
		raw, _ := json.Marshal(map[string]any{
			"active": false, "password": "concurrent-owner-test-pw", "totp_code": totpCode,
		})
		req := httptest.NewRequest(http.MethodPatch, "/v1/operators/"+targetID, strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(actorCookie)
		rec := httptest.NewRecorder()
		<-start
		handler.ServeHTTP(rec, req)
		codes[idx] = rec.Code
		bodies[idx] = rec.Body.String()
	}
	go patchRace(0, hOwner2.ID, c1, code1)
	go patchRace(1, hOwner1.ID, c2, code2)
	close(start)
	wg.Wait()

	got200, got409 := 0, 0
	for i, code := range codes {
		if code == http.StatusOK {
			got200++
		} else if code == http.StatusConflict && strings.Contains(bodies[i], "last_owner") {
			got409++
		} else {
			t.Fatalf("HTTP concurrent owner deactivate returned unexpected %d %s", code, bodies[i])
		}
	}
	if got200 != 1 || got409 != 1 {
		t.Fatalf("HTTP race codes = %v (%v), want one 200 and one 409 last_owner", codes, bodies)
	}
}
