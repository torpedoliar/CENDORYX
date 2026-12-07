package licenseserver

import (
	"context"
	"errors"
	"fmt"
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
