package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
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

// AuthenticateDeviceByCert is the mTLS half of the pre-tenant identity lookup (ADR 0043):
// a certificate fingerprint resolves to the right device through the same narrow hash
// policy the bearer path uses, is pinned to kind='mtls-cert', and stops at revocation.
func TestAuthenticateDeviceByCert(t *testing.T) {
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
	const groupA = "00000000-0000-0000-0000-000000000031"
	suffix := time.Now().UnixNano()
	deviceKey := fmt.Sprintf("probe-cert:%d", suffix)
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("cert-test-%d", suffix)}
	defer func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_credential WHERE device_id IN (SELECT id FROM device WHERE device_key LIKE 'probe-cert%')")
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE device_key LIKE 'probe-cert%'")
	}()

	raw, _, err := newDeviceCredential()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{GroupID: groupA, ServerAddress: "https://mdm.example",
		TokenHash: HashEnrollmentToken(raw), ExpiresAt: now.Add(time.Hour), MaxUses: 1}, now, actor); err != nil {
		t.Fatalf("issue: %v", err)
	}
	dev, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: deviceKey, Platform: "android"}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}

	// A device has exactly one live credential (device_credential_one_live) and one unique
	// secret_hash per tenant. Each subtest uses its own certificate body so it can insert a
	// fresh row.
	revokeLive := func() {
		if _, err := pMig.pool.Exec(ctx, "UPDATE device_credential SET revoked_at = now() WHERE device_id = $1 AND revoked_at IS NULL", dev.DeviceID); err != nil {
			t.Fatal(err)
		}
	}
	insertCred := func(kind, body string, revoked bool) {
		revokeLive()
		revokedSQL := "NULL"
		if revoked {
			revokedSQL = "now()"
		}
		until := now.Add(24 * time.Hour)
		sum := sha256.Sum256([]byte(body))
		_, err := pMig.pool.Exec(ctx, `INSERT INTO device_credential (id, tenant_id, device_id, kind, secret_hash, created_at, expires_at, revoked_at)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, $6, `+revokedSQL+`)`,
			tenantA, dev.DeviceID, kind, sum[:], now, until)
		if err != nil {
			t.Fatalf("insert %s credential: %v", kind, err)
		}
	}

	t.Run("a cert fingerprint resolves to its device", func(t *testing.T) {
		const body = "cert-body-alpha-0123456789abcdef0123456789"
		insertCred("mtls-cert", body, false)
		d, err := pApp.AuthenticateDeviceByCert(ctx, []byte(body), now)
		if err != nil || d.DeviceID != dev.DeviceID || d.TenantID != tenantA {
			t.Fatalf("by-cert = %+v, %v", d, err)
		}
	})

	t.Run("wrong fingerprint is anonymous", func(t *testing.T) {
		if _, err := pApp.AuthenticateDeviceByCert(ctx, []byte("a-different-certificate"), now); !errors.Is(err, ErrDeviceUnauthenticated) {
			t.Fatalf("err = %v, want ErrDeviceUnauthenticated", err)
		}
	})

	t.Run("a revoked certificate is dead", func(t *testing.T) {
		const body = "cert-body-beta-0123456789abcdef0123456789"
		insertCred("mtls-cert", body, true)
		if _, err := pApp.AuthenticateDeviceByCert(ctx, []byte(body), now); !errors.Is(err, ErrDeviceUnauthenticated) {
			t.Fatalf("revoked cert still resolves: %v", err)
		}
	})

	t.Run("kind is pinned: a bearer hash never authenticates as a cert", func(t *testing.T) {
		const body = "bearer-body-parity-0123456789abcdef0123456789"
		insertCred("bearer", body, false)
		if _, err := pApp.AuthenticateDeviceByCert(ctx, []byte(body), now); !errors.Is(err, ErrDeviceUnauthenticated) {
			t.Fatalf("bearer hash authenticated as cert: %v", err)
		}
	})
}

// The attestation nonce is single-use, 10-minute, and bound to one token (ADR 0032 §2).
func TestEnrollmentNonce(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatal(err)
	}
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const groupA = "00000000-0000-0000-0000-000000000031"
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("nonce-test-%d", suffix)}
	issue := func() string {
		raw, _, err := newDeviceCredential()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{GroupID: groupA, ServerAddress: "https://mdm.example",
			TokenHash: HashEnrollmentToken(raw), ExpiresAt: now.Add(time.Hour), MaxUses: 1}, now, actor); err != nil {
			t.Fatalf("issue: %v", err)
		}
		return raw
	}
	tokA, tokB := issue(), issue()

	nonce, until, err := pApp.BeginEnrollmentNonce(ctx, tokA, now)
	if err != nil || nonce == "" || until.Sub(now) != NonceTTL {
		t.Fatalf("begin = %q %v %v", nonce, until, err)
	}
	if err := pApp.ConsumeEnrollmentNonce(ctx, tokA, nonce, now); err != nil {
		t.Fatalf("first consume: %v", err)
	}
	if err := pApp.ConsumeEnrollmentNonce(ctx, tokA, nonce, now); !errors.Is(err, ErrEnrollmentNonce) {
		t.Fatalf("second consume err = %v, want ErrEnrollmentNonce", err)
	}
	// A nonce issued for token A cannot be consumed with token B.
	nonce2, _, err := pApp.BeginEnrollmentNonce(ctx, tokA, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := pApp.ConsumeEnrollmentNonce(ctx, tokB, nonce2, now); !errors.Is(err, ErrEnrollmentNonce) {
		t.Fatalf("cross-token consume err = %v, want ErrEnrollmentNonce", err)
	}
	// Expired nonce.
	if err := pApp.ConsumeEnrollmentNonce(ctx, tokA, nonce2, now.Add(NonceTTL+time.Minute)); !errors.Is(err, ErrEnrollmentNonce) {
		t.Fatalf("expired consume err = %v, want ErrEnrollmentNonce", err)
	}
	// Revoked token cannot begin.
	if _, err := pApp.RevokeEnrollmentToken(ctx, tenantA, tokenIDByHash(t, ctx, pMig, tokA), now, actor); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, _, err := pApp.BeginEnrollmentNonce(ctx, tokA, now); !errors.Is(err, ErrEnrollmentRevoked) {
		t.Fatalf("begin on revoked token err = %v, want ErrEnrollmentRevoked", err)
	}
	// Unknown token.
	if _, _, err := pApp.BeginEnrollmentNonce(ctx, "not-a-token", now); !errors.Is(err, ErrEnrollmentNotFound) {
		t.Fatalf("begin on unknown token err = %v", err)
	}
	_ = tokB
}

func tokenIDByHash(t *testing.T, ctx context.Context, p *PG, rawToken string) string {
	t.Helper()
	var id string
	if err := p.pool.QueryRow(ctx, "SELECT id::text FROM enrollment_token WHERE token_hash = $1", HashEnrollmentToken(rawToken)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSanitizeSerialHintMatchesADBScriptMasking(t *testing.T) {
	cases := []struct {
		name   string
		serial string
		key    string
		want   string
	}{
		{"both_empty", "", "", ""},
		{"short_1", "A", "", "****"},
		{"short_4", "AB12", "", "****"},
		{"mid_5", "SN123", "", "S***3"},
		{"mid_7", "SN12345", "", "S***5"},
		{"long_8", "12345678", "", "****5678"},
		{"long_serial", "SN-EXH-12345678-9876", "", "****9876"},
		{"control_chars_trimmed", " \nSN-12345678\r\t ", "", "****5678"},
		{"device_key_fallback", "", "sn-abcdef123456", "key:****3456"},
		{"device_key_short", "", "k123", "key:****"},
		{"over_64_chars", strings.Repeat("A", 70) + "WXYZ", "", "****WXYZ"},
	}
	for _, tc := range cases {
		if got := SanitizeSerialHint(tc.serial, tc.key); got != tc.want {
			t.Fatalf("%s: SanitizeSerialHint(%q, %q) = %q, want %q", tc.name, tc.serial, tc.key, got, tc.want)
		}
	}
}

func TestRecordEnrollmentRejectionCoalescesWithinCooldown(t *testing.T) {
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
	const groupA = "00000000-0000-0000-0000-000000000031"
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("rej-test-%d", suffix)}
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1 OR (action = 'enrollment.refused' AND tenant_id = $2::uuid AND occurred_at >= $3)", actor.Identifier, tenantA, now.Add(-time.Minute))
		_, _ = pMig.pool.Exec(bg, "DELETE FROM enrollment_token WHERE tenant_id = $1::uuid AND created_at >= $2", tenantA, now.Add(-time.Minute))
	}
	cleanup()
	defer cleanup()

	raw, _, err := newDeviceCredential()
	if err != nil {
		t.Fatal(err)
	}
	tok, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
		GroupID: groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
		ExpiresAt: now.Add(time.Hour), MaxUses: 1,
	}, now, actor)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}

	secondKey := fmt.Sprintf("probe-rej-%d-secretkey", suffix)
	secondSerial := fmt.Sprintf("SN-EXH-%d-9876", suffix)

	// 1. Repeated refusals for the same (token_id, reason_code, serial_hint) within 10m coalesce
	// into 1 enrollment_rejection row (with incremented attempt_count) and 1 audit_event row.
	if err := pApp.RecordTokenRefusalByRawToken(ctx, raw, "token", "token_exhausted", secondSerial, secondKey, now); err != nil {
		t.Fatalf("first refusal: %v", err)
	}
	if err := pApp.RecordTokenRefusalByHash(ctx, HashEnrollmentToken(raw), "token", "token_exhausted", secondSerial, secondKey, 2, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("coalesced refusal: %v", err)
	}
	// Different reason_code starts its own row + audit_event.
	if err := pApp.RecordTokenRefusalByRawToken(ctx, raw, "token", "token_revoked", "", secondKey, now.Add(3*time.Minute)); err != nil {
		t.Fatalf("revoked refusal: %v", err)
	}
	// Same (token_id, reason_code, serial_hint) AFTER 10m cooldown starts a new bucket row + audit.
	if err := pApp.RecordTokenRefusalByRawToken(ctx, raw, "token", "token_exhausted", secondSerial, secondKey, now.Add(RejectionCooldown+time.Minute)); err != nil {
		t.Fatalf("post-cooldown refusal: %v", err)
	}

	progress, err := pApp.EnrollmentBatchProgress(ctx, tenantA, tok.ID, 10, "")
	if err != nil {
		t.Fatalf("EnrollmentBatchProgress: %v", err)
	}
	if len(progress.RecentRejections) != 3 {
		t.Fatalf("rejections count = %d, want 3: %+v", len(progress.RecentRejections), progress.RecentRejections)
	}
	// Ordered newest first by last_seen_at DESC.
	if progress.RecentRejections[0].ReasonCode != "token_exhausted" || progress.RecentRejections[0].AttemptCount != 1 {
		t.Fatalf("newest rejection = %+v, want post-cooldown token_exhausted count=1", progress.RecentRejections[0])
	}
	if progress.RecentRejections[1].ReasonCode != "token_revoked" || progress.RecentRejections[1].AttemptCount != 1 {
		t.Fatalf("second rejection = %+v, want token_revoked count=1", progress.RecentRejections[1])
	}
	if progress.RecentRejections[2].ReasonCode != "token_exhausted" || progress.RecentRejections[2].AttemptCount != 3 {
		t.Fatalf("coalesced rejection = %+v, want attempt_count=3", progress.RecentRejections[2])
	}
	if progress.RecentRejections[2].SerialHint != "****9876" {
		t.Fatalf("serial_hint = %q, want ****9876", progress.RecentRejections[2].SerialHint)
	}
	for _, r := range progress.RecentRejections {
		if strings.Contains(r.SerialHint, raw) || strings.Contains(r.SerialHint, secondKey) || strings.Contains(r.SerialHint, secondSerial) {
			t.Fatalf("serial_hint leaked raw secret/full identifier: %q", r.SerialHint)
		}
	}

	var auditCount int
	if err := pMig.pool.QueryRow(ctx, `SELECT count(*) FROM audit_event
		WHERE tenant_id = $1::uuid AND action = 'enrollment.refused' AND details->>'token_id' = $2`,
		tenantA, tok.ID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 3 {
		t.Fatalf("enrollment.refused audit count = %d, want 3 (coalesced within cooldown)", auditCount)
	}
}

func TestEnrollDeviceDoesNotFailOnUnknownTokenAudit(t *testing.T) {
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

	var beforeRej, beforeAudit int
	if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM enrollment_rejection").Scan(&beforeRej); err != nil {
		t.Fatal(err)
	}
	if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM audit_event WHERE action = 'enrollment.refused'").Scan(&beforeAudit); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	if _, err := pApp.EnrollDevice(ctx, "unknown-raw-token-never-issued", EnrollmentRequest{
		DeviceKey: "probe-unknown-12345678", Platform: "android", SerialNumber: "SN-UNKNOWN-1",
	}, now); !errors.Is(err, ErrEnrollmentNotFound) {
		t.Fatalf("err = %v, want ErrEnrollmentNotFound", err)
	}
	if err := pApp.RecordTokenRefusalByRawToken(ctx, "unknown-raw-token-never-issued", "token", "token_revoked", "SN-UNKNOWN-1", "probe-unknown-12345678", now); err != nil {
		t.Fatalf("RecordTokenRefusalByRawToken unknown: %v", err)
	}

	var afterRej, afterAudit int
	if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM enrollment_rejection").Scan(&afterRej); err != nil {
		t.Fatal(err)
	}
	if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM audit_event WHERE action = 'enrollment.refused'").Scan(&afterAudit); err != nil {
		t.Fatal(err)
	}
	if afterRej != beforeRej || afterAudit != beforeAudit {
		t.Fatalf("unknown token wrote DB rows: rej %d->%d audit %d->%d", beforeRej, afterRej, beforeAudit, afterAudit)
	}
}

func TestEnrollDeviceExhaustedCheckedBeforeOtherTokenDeviceLookup(t *testing.T) {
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
	const groupA = "00000000-0000-0000-0000-000000000031"
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("exh-test-%d", suffix)}
	keyPrefix := fmt.Sprintf("probe-exh-%d", suffix)
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_credential WHERE device_id IN (SELECT id FROM device WHERE device_key LIKE $1)", keyPrefix+"%")
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1 OR actor_identifier LIKE $2", actor.Identifier, "device:"+keyPrefix+"%")
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE device_key LIKE $1", keyPrefix+"%")
		_, _ = pMig.pool.Exec(bg, "DELETE FROM enrollment_token WHERE tenant_id = $1::uuid AND created_at >= $2", tenantA, now.Add(-time.Minute))
	}
	cleanup()
	defer cleanup()

	issue := func() string {
		raw, _, err := newDeviceCredential()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
			GroupID: groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
			ExpiresAt: now.Add(time.Hour), MaxUses: 1,
		}, now, actor); err != nil {
			t.Fatalf("issue: %v", err)
		}
		return raw
	}

	tokA := issue()
	tokB := issue()
	dev1Key := keyPrefix + "-dev1"
	dev2Key := keyPrefix + "-dev2"

	first, err := pApp.EnrollDevice(ctx, tokA, EnrollmentRequest{DeviceKey: dev1Key, Platform: "android"}, now)
	if err != nil {
		t.Fatalf("enroll dev1: %v", err)
	}
	if _, err := pApp.EnrollDevice(ctx, tokB, EnrollmentRequest{DeviceKey: dev2Key, Platform: "android"}, now); err != nil {
		t.Fatalf("enroll dev2: %v", err)
	}

	// Exhausted tokB presenting dev1's key MUST return ErrEnrollmentExhausted, not ErrDeviceAlreadyEnrolled.
	if _, err := pApp.EnrollDevice(ctx, tokB, EnrollmentRequest{DeviceKey: dev1Key, Platform: "android"}, now); !errors.Is(err, ErrEnrollmentExhausted) {
		t.Fatalf("exhausted foreign token err = %v, want ErrEnrollmentExhausted", err)
	}

	// Legitimate idempotent retry with exhausted tokA + dev1's key MUST still rotate and succeed.
	retry, err := pApp.EnrollDevice(ctx, tokA, EnrollmentRequest{DeviceKey: dev1Key, Platform: "android"}, now)
	if err != nil {
		t.Fatalf("same-token retry err = %v, want nil", err)
	}
	if !retry.Rotated || retry.DeviceID != first.DeviceID {
		t.Fatalf("same-token retry did not rotate: %+v", retry)
	}
}

func TestBeginEnrollmentNonceRejectsExpiredToken(t *testing.T) {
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
	const groupA = "00000000-0000-0000-0000-000000000031"
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("nonce-exp-%d", suffix)}
	defer func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM enrollment_token WHERE tenant_id = $1::uuid AND created_at >= $2", tenantA, now.Add(-time.Minute))
	}()

	raw, _, err := newDeviceCredential()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
		GroupID: groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
		ExpiresAt: now.Add(time.Minute), MaxUses: 1,
	}, now, actor); err != nil {
		t.Fatalf("issue: %v", err)
	}

	if _, _, err := pApp.BeginEnrollmentNonce(ctx, raw, now.Add(2*time.Minute)); !errors.Is(err, ErrEnrollmentExpired) {
		t.Fatalf("expired BeginEnrollmentNonce err = %v, want ErrEnrollmentExpired", err)
	}
	if nonce, _, err := pApp.BeginEnrollmentNonce(ctx, raw, now); err != nil || nonce == "" {
		t.Fatalf("valid BeginEnrollmentNonce = %q, %v", nonce, err)
	}
}

func TestSweepEnrollmentRejectionsRetention(t *testing.T) {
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
	const groupB = "00000000-0000-0000-0000-000000000032"
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("sweep-rej-%d", suffix)}
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1 OR (action = 'enrollment.refused' AND occurred_at >= $2)", actor.Identifier, now.Add(-35*24*time.Hour))
		_, _ = pMig.pool.Exec(bg, "DELETE FROM enrollment_token WHERE created_at >= $1", now.Add(-time.Minute))
	}
	cleanup()
	defer cleanup()

	rawA, _, _ := newDeviceCredential()
	rawB, _, _ := newDeviceCredential()
	tokA, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
		GroupID: groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(rawA),
		ExpiresAt: now.Add(time.Hour), MaxUses: 1,
	}, now, actor)
	if err != nil {
		t.Fatalf("issue A: %v", err)
	}
	tokB, err := pApp.IssueEnrollmentToken(ctx, tenantB, IssueEnrollment{
		GroupID: groupB, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(rawB),
		ExpiresAt: now.Add(time.Hour), MaxUses: 1,
	}, now, actor)
	if err != nil {
		t.Fatalf("issue B: %v", err)
	}

	oldTime := now.Add(-31 * 24 * time.Hour)
	freshTime := now.Add(-5 * 24 * time.Hour)
	if err := pApp.RecordEnrollmentRejection(ctx, tenantA, tokA.ID, "token", "token_expired", "SN-OLD-1111", "", oldTime); err != nil {
		t.Fatal(err)
	}
	if err := pApp.RecordEnrollmentRejection(ctx, tenantA, tokA.ID, "token", "token_revoked", "SN-NEW-2222", "", freshTime); err != nil {
		t.Fatal(err)
	}
	if err := pApp.RecordEnrollmentRejection(ctx, tenantB, tokB.ID, "token", "token_expired", "SN-OTR-3333", "", oldTime); err != nil {
		t.Fatal(err)
	}

	cutoff := now.Add(-time.Duration(RejectionRetentionDays) * 24 * time.Hour)
	deleted, err := pApp.SweepEnrollmentRejections(ctx, tenantA, cutoff, 5000)
	if err != nil {
		t.Fatalf("SweepEnrollmentRejections: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1 (only tenantA old row)", deleted)
	}

	var leftA, leftB int
	if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM enrollment_rejection WHERE token_id = $1::uuid", tokA.ID).Scan(&leftA); err != nil {
		t.Fatal(err)
	}
	if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM enrollment_rejection WHERE token_id = $1::uuid", tokB.ID).Scan(&leftB); err != nil {
		t.Fatal(err)
	}
	if leftA != 1 || leftB != 1 {
		t.Fatalf("leftA=%d leftB=%d, want 1/1 (RLS must protect tenantB and keep fresh tenantA)", leftA, leftB)
	}
}
