package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// The USB script prints success only on "accepted"; a refusal carries no more than the
// category the refused enrollment already answered with.
func TestEnrollmentResult(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	t.Cleanup(func() { // before the fixture's cleanup: devices and refusals go before groups
		sub := "(SELECT id FROM device WHERE group_id = $1::uuid)"
		for _, q := range []string{
			"DELETE FROM audit_event WHERE device_id IN " + sub,
			"DELETE FROM device_credential WHERE device_id IN " + sub,
			"DELETE FROM device WHERE group_id = $1::uuid",
			"DELETE FROM audit_event WHERE details->>'token_id' IN (SELECT id::text FROM enrollment_token WHERE group_id = $1::uuid)",
			"DELETE FROM enrollment_rejection WHERE token_id IN (SELECT id FROM enrollment_token WHERE group_id = $1::uuid)",
		} {
			if _, err := f.mig.pool.Exec(context.Background(), q, f.groupA); err != nil {
				t.Logf("cleanup %s: %v", q, err)
			}
		}
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	token := func(name string) string {
		raw := fmt.Sprintf("%s-%s", f.tag, name)
		mustExec(t, f.mig, `INSERT INTO enrollment_token (id, tenant_id, group_id, token_hash, created_at, expires_at, max_uses, uses_count, server_address)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, 1, 0, 'https://result-probe')`,
			probeTenantA, f.groupA, HashEnrollmentToken(raw), now.Add(-time.Minute), now.Add(time.Hour))
		return raw
	}
	check := func(label, raw, serial string, want EnrollmentResult) {
		t.Helper()
		got, err := f.app.EnrollmentResult(ctx, raw, serial, now)
		if err != nil || got != want {
			t.Errorf("%s = %+v, %v; want %+v", label, got, err, want)
		}
	}
	serial, other := "SN-"+f.tag, "OTHER-"+f.tag
	good := token("good")
	check("before enrolling", good, serial, EnrollmentResult{})
	d, err := f.app.EnrollDevice(ctx, good, EnrollmentRequest{DeviceKey: f.tag + "-a", SerialNumber: serial}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	check("enrolled", good, serial, EnrollmentResult{Accepted: true})
	check("another handset on the same token", good, other, EnrollmentResult{})
	check("unknown token", f.tag+"-nope", serial, EnrollmentResult{})

	// An agent without a readable serial: the single-use token names the device.
	blind := token("blind")
	if _, err := f.app.EnrollDevice(ctx, blind, EnrollmentRequest{DeviceKey: f.tag + "-b"}, now); err != nil {
		t.Fatalf("enroll without serial: %v", err)
	}
	check("no serial stored", blind, other, EnrollmentResult{Accepted: true})

	// A refusal on this token for this handset; a retired device is not "accepted".
	refused := token("refused")
	if err := f.app.RecordTokenRefusalByRawToken(ctx, refused, "license", "seat_limit_reached", serial, "", now); err != nil {
		t.Fatalf("record refusal: %v", err)
	}
	check("refused", refused, serial, EnrollmentResult{Refused: "license"})
	check("refusal of another handset", refused, "ZZZZ-9999", EnrollmentResult{})
	// A refusal that names no serial may be another handset's: a likely cause only.
	for name, key := range map[string]string{"anonymous": "", "by-key": f.tag + "-key"} {
		raw := token(name)
		if err := f.app.RecordTokenRefusalByRawToken(ctx, raw, "device", "device_already_enrolled", "", key, now); err != nil {
			t.Fatalf("record refusal: %v", err)
		}
		check(name, raw, serial, EnrollmentResult{Possible: "device"})
	}
	if _, err := f.app.RetireDevice(ctx, probeTenantA, d.DeviceID, f.actor, now); err != nil {
		t.Fatalf("retire: %v", err)
	}
	check("retired", good, serial, EnrollmentResult{})
}
