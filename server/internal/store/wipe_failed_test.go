package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// 4-25: a handset that shows up again after acknowledging a wipe did not reset. It is not
// released; the wipe reads failed, the admin gets one urgent alert and can send it again.
func TestSurvivedWipe(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := openReleaseProbe(t, ctx)
	admin := AuditActor{Kind: "cli", Identifier: r.tag}
	id := r.enroll("phone", "android").DeviceID

	n := 0
	wipe := func(at time.Time) string {
		t.Helper()
		n++
		key := r.tag + "-w" + string(rune('0'+n))
		c, _, err := r.app.DispatchCommand(ctx, probeTenantA, id, CommandWipe, CommandInput{Confirm: id, RetireOnWipe: true}, key, admin, at)
		if err != nil {
			t.Fatalf("dispatch wipe: %v", err)
		}
		if _, err := r.app.ClaimCommands(ctx, probeTenantA, id, 10, at); err != nil {
			t.Fatalf("claim: %v", err)
		}
		if _, err := r.app.AcknowledgeCommand(ctx, probeTenantA, id, c.ID, "succeeded", "", at); err != nil {
			t.Fatalf("ack: %v", err)
		}
		return c.ID
	}
	heartbeat := func(at time.Time) {
		t.Helper()
		if err := r.app.RecordHeartbeat(ctx, probeTenantA, id, Heartbeat{}, at); err != nil {
			t.Fatalf("heartbeat: %v", err)
		}
	}
	status := func(cmd string) (s string) {
		t.Helper()
		if err := r.mig.pool.QueryRow(ctx, "SELECT status FROM command WHERE id = $1::uuid", cmd).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	alerts := func() (c int) {
		t.Helper()
		if err := r.mig.pool.QueryRow(ctx, "SELECT count(*) FROM alert WHERE device_id = $1::uuid AND type = $2 AND severity = 'critical' AND status = 'open'", id, WipeFailedAlert).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	sweep := func(at time.Time) int {
		t.Helper()
		got, err := r.app.SweepRetireOnWipe(ctx, probeTenantA, at, 100)
		if err != nil {
			t.Fatalf("sweep: %v", err)
		}
		return got
	}

	t0 := r.now
	first := wipe(t0)
	heartbeat(t0.Add(30 * time.Second)) // a request already in flight
	if s := status(first); s != "succeeded" || alerts() != 0 {
		t.Fatalf("within the margin: status %s, %d alerts", s, alerts())
	}
	heartbeat(t0.Add(15 * time.Minute))
	if s := status(first); s != "failed" || alerts() != 1 {
		t.Fatalf("after a later heartbeat: status %s, %d alerts", s, alerts())
	}
	if d, err := r.app.GetDevice(ctx, probeTenantA, id); err != nil || d.RetireOnWipe || d.RetiredAt != nil {
		t.Fatalf("device = retire_on_wipe %v retired %v, %v", d.RetireOnWipe, d.RetiredAt, err)
	}
	if got := sweep(t0.Add(WipeRetireGracePeriod + time.Minute)); got != 0 {
		t.Fatalf("a handset that did not reset was released")
	}

	// Sent again, and the agent itself reports that the reset did not run.
	t1 := t0.Add(time.Hour)
	second := wipe(t1)
	for range 2 { // the report is idempotent in effect
		_, err := r.app.AcknowledgeCommand(ctx, probeTenantA, id, second, "failed", "wipeData threw", t1.Add(time.Second))
		if err != nil && !errors.Is(err, ErrCommandConflict) {
			t.Fatalf("failed after succeeded: %v", err)
		}
	}
	if s := status(second); s != "failed" || alerts() != 1 {
		t.Fatalf("agent report: status %s, %d alerts (want one open)", s, alerts())
	}
	// Only the agent's word so far: nothing states the data is still there, or gone.
	reason := func(cmd string) (s string) {
		t.Helper()
		if err := r.mig.pool.QueryRow(ctx, "SELECT failure_reason FROM command WHERE id = $1::uuid", cmd).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	summary := func() (s string) {
		t.Helper()
		if err := r.mig.pool.QueryRow(ctx, "SELECT summary FROM alert WHERE device_id = $1::uuid AND type = $2 AND status = 'open'", id, WipeFailedAlert).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got := reason(second); got != "not confirmed: wipeData threw" || !strings.Contains(summary(), "Not confirmed") {
		t.Fatalf("unconfirmed report reads %q / %q", got, summary())
	}
	if got := sweep(t1.Add(WipeRetireGracePeriod + time.Minute)); got != 0 {
		t.Fatal("a reported failure was released automatically")
	}
	// Another handset cannot report on this command.
	other := r.enroll("other", "android").DeviceID
	if _, err := r.app.AcknowledgeCommand(ctx, probeTenantA, other, second, "failed", "x", t1); !errors.Is(err, ErrCommandNotFound) {
		t.Fatalf("another device's ack = %v, want not found", err)
	}
	// It shows up again: now the failure is certain.
	heartbeat(t1.Add(20 * time.Minute))
	if got := reason(second); strings.HasPrefix(got, "not confirmed") || !strings.Contains(summary(), "did not reset") || alerts() != 1 {
		t.Fatalf("after contact reads %q / %q, %d alerts", got, summary(), alerts())
	}
	if _, err := r.app.AcknowledgeCommand(ctx, probeTenantA, id, second, "succeeded", "", t1.Add(time.Minute)); !errors.Is(err, ErrCommandConflict) {
		t.Fatalf("succeeded after failed = %v, want conflict", err)
	}

	// Seen only by its doorbell: the sweeper judges before it releases.
	t2 := t1.Add(time.Hour)
	third := wipe(t2)
	mustExec(t, r.mig, "UPDATE device SET last_seen_at = $2 WHERE id = $1", id, t2.Add(10*time.Minute))
	if got := sweep(t2.Add(WipeRetireGracePeriod)); got != 0 || status(third) != "failed" {
		t.Fatalf("doorbell after the ack: released %d, status %s", got, status(third))
	}

	// Silent after a reported failure: never released on its own, but the admin can.
	lone := r.enroll("lone", "android").DeviceID
	c, _, err := r.app.DispatchCommand(ctx, probeTenantA, lone, CommandWipe, CommandInput{Confirm: lone, RetireOnWipe: true}, r.tag+"-lone", admin, t2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.app.ClaimCommands(ctx, probeTenantA, lone, 10, t2); err != nil {
		t.Fatal(err)
	}
	for _, result := range []string{"succeeded", "failed"} {
		if _, err := r.app.AcknowledgeCommand(ctx, probeTenantA, lone, c.ID, result, "", t2); err != nil {
			t.Fatalf("ack %s: %v", result, err)
		}
	}
	if got := sweep(t2.Add(24 * time.Hour)); got != 0 {
		t.Fatalf("released %d after a reported failure", got)
	}
	if out, err := r.app.RetireDevice(ctx, probeTenantA, lone, r.actor, t2.Add(24*time.Hour)); err != nil || out.ReleaseState != ReleasePending {
		t.Fatalf("manual release = %+v, %v", out, err)
	}

	// Silent after the ack: released as before, and a new enrollment is not a failure.
	t3 := t2.Add(time.Hour)
	fourth := wipe(t3)
	if got := sweep(t3.Add(WipeRetireGracePeriod - time.Second)); got != 0 {
		t.Fatal("released inside the grace period")
	}
	if got := sweep(t3.Add(WipeRetireGracePeriod)); got != 1 {
		t.Fatalf("silent handset: released %d, want 1", got)
	}
	raw := r.tag + "-again"
	mustExec(t, r.mig, `INSERT INTO enrollment_token (id, tenant_id, group_id, token_hash, created_at, expires_at, max_uses, uses_count, server_address)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, 1, 0, 'https://release-probe')`,
		probeTenantA, r.groupA, HashEnrollmentToken(raw), t3, t3.Add(24*time.Hour))
	back, err := r.app.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: r.tag + "phone"}, t3.Add(time.Hour))
	if err != nil || back.DeviceID != id {
		t.Fatalf("re-enrolled = %s, %v", back.DeviceID, err)
	}
	heartbeat(t3.Add(2 * time.Hour))
	if s := status(fourth); s != "succeeded" || alerts() != 0 {
		t.Fatalf("after a successful reset and re-enroll: status %s, %d open alerts", s, alerts())
	}
}
