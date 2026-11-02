package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// Enrollment completion against the real database, as the least-privilege role: it proves
// the INSERT grant on device, the narrow credential lookup, and that a retry cannot strand
// a handset (ADR 0033).
func TestEnrollDeviceIsAtomicAndIdempotent(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const tenantB = "00000000-0000-0000-0000-000000000012"
	const groupA = "00000000-0000-0000-0000-000000000031"
	suffix := time.Now().UnixNano()
	deviceKey := fmt.Sprintf("probe:%d", suffix)
	otherKey := fmt.Sprintf("probe-other:%d", suffix)
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("enroll-test-%d", suffix)}
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_credential WHERE device_id IN (SELECT id FROM device WHERE device_key LIKE 'probe%')")
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1 OR actor_identifier LIKE 'device:probe%'", actor.Identifier)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE device_key LIKE 'probe%'")
		_, _ = pMig.pool.Exec(bg, "DELETE FROM enrollment_token WHERE tenant_id = $1 AND created_at > now() - interval '1 hour'", tenantA)
	}
	cleanup()
	defer cleanup()

	issue := func(maxUses int) string {
		raw, _, err := newDeviceCredential()
		if err != nil {
			t.Fatalf("token: %v", err)
		}
		tok, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
			GroupID: groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
			ExpiresAt: now.Add(time.Hour), MaxUses: maxUses,
		}, now, actor)
		if err != nil {
			t.Fatalf("issue: %v", err)
		}
		if tok.ID == "" {
			t.Fatal("issue returned no id")
		}
		return raw
	}

	t.Run("creates the device and one credential", func(t *testing.T) {
		raw := issue(1)
		out, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: deviceKey, Platform: "android", SerialNumber: "SN-" + fmt.Sprint(suffix), Model: "TC52"}, now)
		if err != nil {
			t.Fatalf("enroll: %v (missing INSERT on device fails here)", err)
		}
		if out.Rotated || out.Credential == "" || out.TenantID != tenantA || out.GroupID != groupA {
			t.Fatalf("unexpected result: %+v", out)
		}
		var devices, creds, audits int
		if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM device WHERE device_key = $1", deviceKey).Scan(&devices); err != nil {
			t.Fatal(err)
		}
		if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM device_credential WHERE device_id = $1 AND revoked_at IS NULL", out.DeviceID).Scan(&creds); err != nil {
			t.Fatal(err)
		}
		if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM audit_event WHERE action = 'device.enroll' AND details->>'device_id' = $1", out.DeviceID).Scan(&audits); err != nil {
			t.Fatal(err)
		}
		if devices != 1 || creds != 1 || audits != 1 {
			t.Fatalf("devices=%d creds=%d audits=%d, want 1/1/1", devices, creds, audits)
		}
		d, err := pApp.AuthenticateDevice(ctx, out.Credential, now)
		if err != nil || d.DeviceID != out.DeviceID {
			t.Fatalf("authenticate: %+v, %v", d, err)
		}

		t.Run("a retry rotates instead of stranding the handset", func(t *testing.T) {
			again, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: deviceKey, Platform: "android"}, now)
			if err != nil {
				t.Fatalf("retry: %v", err)
			}
			if !again.Rotated || again.DeviceID != out.DeviceID || again.Credential == out.Credential {
				t.Fatalf("retry did not rotate: %+v", again)
			}
			if _, err := pApp.AuthenticateDevice(ctx, out.Credential, now); !errors.Is(err, ErrDeviceUnauthenticated) {
				t.Fatalf("the previous credential still works: %v", err)
			}
			var devices, live int
			_ = pMig.pool.QueryRow(ctx, "SELECT count(*) FROM device WHERE device_key = $1", deviceKey).Scan(&devices)
			_ = pMig.pool.QueryRow(ctx, "SELECT count(*) FROM device_credential WHERE device_id = $1 AND revoked_at IS NULL", out.DeviceID).Scan(&live)
			if devices != 1 || live != 1 {
				t.Fatalf("devices=%d live creds=%d, want 1/1", devices, live)
			}
			var uses int
			_ = pMig.pool.QueryRow(ctx, "SELECT uses_count FROM enrollment_token WHERE token_hash = $1", HashEnrollmentToken(raw)).Scan(&uses)
			if uses != 1 {
				t.Fatalf("uses=%d after retry, want 1 (a retry must not spend another use)", uses)
			}
		})

		t.Run("another token cannot take over the handset", func(t *testing.T) {
			other := issue(1)
			if _, err := pApp.EnrollDevice(ctx, other, EnrollmentRequest{DeviceKey: deviceKey}, now); !errors.Is(err, ErrDeviceAlreadyEnrolled) {
				t.Fatalf("err = %v, want ErrDeviceAlreadyEnrolled", err)
			}
		})

		t.Run("a revoked credential stops working", func(t *testing.T) {
			if _, err := pMig.pool.Exec(ctx, "UPDATE device_credential SET revoked_at = now() WHERE device_id = $1", out.DeviceID); err != nil {
				t.Fatal(err)
			}
			if _, err := pApp.AuthenticateDevice(ctx, out.Credential, now); !errors.Is(err, ErrDeviceUnauthenticated) {
				t.Fatalf("revoked credential still resolves: %v", err)
			}
		})
	})

	t.Run("a single-use token cannot enrol a second handset", func(t *testing.T) {
		raw := issue(1)
		if _, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: otherKey}, now); err != nil {
			t.Fatalf("first: %v", err)
		}
		second := fmt.Sprintf("probe-third:%d", suffix)
		if _, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: second}, now); !errors.Is(err, ErrEnrollmentExhausted) {
			t.Fatalf("err = %v, want ErrEnrollmentExhausted", err)
		}
		var devices int
		_ = pMig.pool.QueryRow(ctx, "SELECT count(*) FROM device WHERE device_key = $1", second).Scan(&devices)
		if devices != 0 {
			t.Fatalf("a refused enrollment left %d device rows", devices)
		}
	})

	t.Run("an unknown token is refused", func(t *testing.T) {
		if _, err := pApp.EnrollDevice(ctx, "not-a-real-token", EnrollmentRequest{DeviceKey: fmt.Sprintf("probe-x:%d", suffix)}, now); !errors.Is(err, ErrEnrollmentNotFound) {
			t.Fatalf("err = %v, want ErrEnrollmentNotFound", err)
		}
	})

	t.Run("a malformed device key is refused before anything is written", func(t *testing.T) {
		raw := issue(1)
		if _, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: "bad key!"}, now); !errors.Is(err, ErrDeviceKeyInvalid) {
			t.Fatalf("err = %v, want ErrDeviceKeyInvalid", err)
		}
		var uses int
		_ = pMig.pool.QueryRow(ctx, "SELECT uses_count FROM enrollment_token WHERE token_hash = $1", HashEnrollmentToken(raw)).Scan(&uses)
		if uses != 0 {
			t.Fatalf("uses=%d, want 0 (a refused request must not spend a use)", uses)
		}
	})

	t.Run("a duplicate serial is refused cleanly", func(t *testing.T) {
		serial := "DUP-" + fmt.Sprint(suffix)
		first := issue(1)
		if _, err := pApp.EnrollDevice(ctx, first, EnrollmentRequest{DeviceKey: fmt.Sprintf("probe-dup-a:%d", suffix), SerialNumber: serial}, now); err != nil {
			t.Fatalf("first: %v", err)
		}
		second := issue(1)
		_, err := pApp.EnrollDevice(ctx, second, EnrollmentRequest{DeviceKey: fmt.Sprintf("probe-dup-b:%d", suffix), SerialNumber: serial}, now)
		if !errors.Is(err, ErrDeviceSerialConflict) {
			t.Fatalf("err = %v, want ErrDeviceSerialConflict (a unique violation must not surface as 500)", err)
		}
		var devices int
		_ = pMig.pool.QueryRow(ctx, "SELECT count(*) FROM device WHERE serial_number = $1", serial).Scan(&devices)
		if devices != 1 {
			t.Fatalf("devices with that serial = %d, want 1", devices)
		}
	})

	t.Run("the device lands in the token tenant only", func(t *testing.T) {
		var leaked int
		if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM device WHERE tenant_id = $1 AND device_key LIKE 'probe%'", tenantB).Scan(&leaked); err != nil {
			t.Fatal(err)
		}
		if leaked != 0 {
			t.Fatalf("%d probe devices leaked into tenant B", leaked)
		}
	})
}
