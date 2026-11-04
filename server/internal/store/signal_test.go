package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The doorbell snapshot and the outbox upload against the real database as the
// least-privilege role (ADR 0031, agent-v1 §8, ADR 0044).
func TestSignalAndEventPipeline(t *testing.T) {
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
	serial := fmt.Sprintf("LOOP-%d", suffix)
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("signal-test-%d", suffix)}
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_event WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1)", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM command WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1)", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE serial_number = $1", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
	}
	cleanup()
	defer cleanup()

	raw, _, err := newDeviceCredential()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
		GroupID: groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
		ExpiresAt: now.Add(time.Hour), MaxUses: 1,
	}, now, actor); err != nil {
		t.Fatalf("issue: %v", err)
	}
	enrolled, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: fmt.Sprintf("sig-%d", suffix), Platform: "android"}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}

	// The zero cursor is deliberately stale on the group dimension: a device's very first
	// long-poll answers immediately and returns the cursor it should carry afterwards.
	_, cur, err := pApp.SignalReasons(ctx, tenantA, enrolled.DeviceID, Cursor{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	// A quiet device with the returned cursor answers no reasons and a stable cursor.
	reasons, cur, err := pApp.SignalReasons(ctx, tenantA, enrolled.DeviceID, cur)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(reasons) != 0 || cur.SignalSeq != 0 {
		t.Fatalf("quiet device reasons=%v seq=%d", reasons, cur.SignalSeq)
	}

	// A dispatched command moves the sequence and rings as new_commands.
	if _, created, err := pApp.DispatchCommand(ctx, tenantA, enrolled.DeviceID, CommandMessage,
		CommandInput{Text: "doorbell"}, fmt.Sprintf("sig-cmd-%d", suffix), actor, now); err != nil || !created {
		t.Fatalf("dispatch: %v created=%v", err, created)
	}
	reasons, cur, err = pApp.SignalReasons(ctx, tenantA, enrolled.DeviceID, cur)
	if err != nil {
		t.Fatalf("snapshot after dispatch: %v", err)
	}
	if len(reasons) != 1 || reasons[0] != ReasonNewCommands || cur.SignalSeq == 0 {
		t.Fatalf("after dispatch reasons=%v seq=%d", reasons, cur.SignalSeq)
	}
	// The same cursor is quiet: this is what makes a re-delivered doorbell harmless.
	reasons, _, err = pApp.SignalReasons(ctx, tenantA, enrolled.DeviceID, cur)
	if err != nil || len(reasons) != 0 {
		t.Fatalf("same cursor reasons=%v err=%v", reasons, err)
	}

	// Outbox upload: accepted, replay duplicate, out-of-order retry, invalid reject.
	event := func(id string, seq int64, kind string, payload string) AgentEvent {
		return AgentEvent{ClientEventID: id, Kind: kind, Sequence: seq,
			Payload: json.RawMessage(payload), OccurredAt: now}
	}
	first := event("11111111-1111-4111-8111-111111111111", 1, "policy_applied", `{"version":2,"state":"applied"}`)
	results, err := pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{first}, now)
	if err != nil || len(results) != 1 || results[0].Disposition != EventAccepted {
		t.Fatalf("first upload: %+v err=%v", results, err)
	}
	results, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{first}, now)
	if err != nil || results[0].Disposition != EventDuplicate {
		t.Fatalf("replay: %+v err=%v", results, err)
	}
	stale := event("22222222-2222-4222-8222-222222222222", 1, "agent_lifecycle", `{"event":"rekeyed"}`)
	results, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{stale}, now)
	if err != nil || results[0].Disposition != EventRetry || results[0].Reason != "out_of_order" {
		t.Fatalf("out of order: %+v err=%v", results, err)
	}
	bad := event("33333333-3333-4333-8333-333333333333", 5, "unknown_kind", `{}`)
	results, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{bad}, now)
	if err != nil || results[0].Disposition != EventRejected {
		t.Fatalf("unknown kind: %+v err=%v", results, err)
	}
	// The lifecycle name set is closed: agent-chosen text must not land in jsonb.
	unknownLifecycle := event("55555555-5555-4555-8555-555555555555", 6, "agent_lifecycle", `{"event":"whatever"}`)
	results, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{unknownLifecycle}, now)
	if err != nil || results[0].Disposition != EventRejected {
		t.Fatalf("unknown lifecycle: %+v err=%v", results, err)
	}
	// Oversized payloads and far-future clocks are refused, never stored.
	big := event("66666666-6666-4666-8666-666666666666", 6, "policy_applied",
		`{"version":1,"state":"applied","pad":"`+strings.Repeat("x", maxEventPayload)+`"}`)
	results, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{big}, now)
	if err != nil || results[0].Disposition != EventRejected {
		t.Fatalf("oversize payload: %+v err=%v", results, err)
	}
	future := event("77777777-7777-4777-8777-777777777777", 6, "agent_lifecycle", `{"event":"started"}`)
	future.OccurredAt = now.Add(48 * time.Hour)
	results, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{future}, now)
	if err != nil || results[0].Disposition != EventRejected {
		t.Fatalf("future occurred_at: %+v err=%v", results, err)
	}
	// A policy_applied with extra keys is normalised, not stored raw.
	extra := event("88888888-8888-4888-8888-888888888888", 6, "policy_applied", `{"version":3,"state":"applied","note":"free text"}`)
	results, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{extra}, now)
	if err != nil || results[0].Disposition != EventAccepted {
		t.Fatalf("extra keys: %+v err=%v", results, err)
	}
	var normalizedRaw string
	if err := pMig.pool.QueryRow(context.Background(),
		`SELECT payload::text FROM device_event WHERE device_id=$1 AND client_event_id=$2`,
		enrolled.DeviceID, extra.ClientEventID).Scan(&normalizedRaw); err != nil {
		t.Fatalf("read normalized: %v", err)
	}
	var normalized map[string]any
	if err := json.Unmarshal([]byte(normalizedRaw), &normalized); err != nil {
		t.Fatalf("parse normalized: %v", err)
	}
	if _, ok := normalized["note"]; ok || len(normalized) != 2 {
		t.Fatalf("payload not normalised: %s", normalizedRaw)
	}
	lifecycle := event("44444444-4444-4444-8444-444444444444", 7, "agent_lifecycle", `{"event":"outbox_overflow","count":12}`)
	results, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{lifecycle}, now)
	if err != nil || results[0].Disposition != EventAccepted {
		t.Fatalf("lifecycle: %+v err=%v", results, err)
	}
	// The stored payload is the normalised one, never the raw agent JSON.
	var storedRaw string
	if err := pMig.pool.QueryRow(context.Background(), `SELECT payload::text FROM device_event WHERE device_id=$1 AND client_event_id=$2`,
		enrolled.DeviceID, "44444444-4444-4444-8444-444444444444").Scan(&storedRaw); err != nil {
		t.Fatalf("read stored: %v", err)
	}
	var stored map[string]any
	if err := json.Unmarshal([]byte(storedRaw), &stored); err != nil {
		t.Fatalf("parse stored: %v", err)
	}
	if stored["event"] != "outbox_overflow" || stored["count"] != float64(12) || len(stored) != 2 {
		t.Fatalf("stored payload=%v", stored)
	}
	// The device's watermark moved to the highest accepted sequence.
	var watermark int64
	if err := pMig.pool.QueryRow(context.Background(), "SELECT event_seq FROM device WHERE id=$1", enrolled.DeviceID).Scan(&watermark); err != nil {
		t.Fatalf("watermark: %v", err)
	}
	if watermark != 7 {
		t.Fatalf("watermark=%d", watermark)
	}
	if _, err := pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, make([]AgentEvent, 101), now); !errors.Is(err, ErrEventBatchTooLarge) {
		t.Fatalf("oversize batch err=%v", err)
	}
}

// The device nonce (ADR 0032 §2/§3): issued for an enrolled device, single use, bound to
// that device, ten minutes.
func TestDeviceNonceLifecycle(t *testing.T) {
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
	serial := fmt.Sprintf("LOOP-%d", suffix)
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("nonce-test-%d", suffix)}
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_nonce WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1)", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE serial_number = $1", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
	}
	cleanup()
	defer cleanup()

	raw, _, err := newDeviceCredential()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
		GroupID: groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
		ExpiresAt: now.Add(time.Hour), MaxUses: 1,
	}, now, actor); err != nil {
		t.Fatalf("issue: %v", err)
	}
	enrolled, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: fmt.Sprintf("nonce-%d", suffix), Platform: "android"}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}

	nonce, until, err := pApp.BeginDeviceNonce(ctx, tenantA, enrolled.DeviceID, now)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if until.Sub(now) > 11*time.Minute {
		t.Fatalf("nonce window too long: %v", until.Sub(now))
	}
	// The right device consumes it exactly once.
	if err := pApp.ConsumeDeviceNonce(ctx, tenantA, enrolled.DeviceID, nonce, now.Add(time.Minute)); err != nil {
		t.Fatalf("consume: %v", err)
	}
	if err := pApp.ConsumeDeviceNonce(ctx, tenantA, enrolled.DeviceID, nonce, now.Add(time.Minute)); err == nil {
		t.Fatal("a replayed nonce must fail")
	}
	// A fresh nonce is bound to its device: another device cannot consume it.
	nonce2, _, err := pApp.BeginDeviceNonce(ctx, tenantA, enrolled.DeviceID, now)
	if err != nil {
		t.Fatalf("begin 2: %v", err)
	}
	if err := pApp.ConsumeDeviceNonce(ctx, tenantA, "00000000-0000-0000-0000-000000000099", nonce2, now.Add(time.Minute)); err == nil {
		t.Fatal("a foreign device must not consume the nonce")
	}
	// Garbage never consumes anything.
	if err := pApp.ConsumeDeviceNonce(ctx, tenantA, enrolled.DeviceID, "not-a-nonce", now); err == nil {
		t.Fatal("garbage nonce must fail")
	}
}

// A re-enrolled handset may have been reinstalled: its outbox sequence restarts at 0 while
// the device row (and its watermark) survive. The rotation resets the watermark so the new
// events are not refused as out_of_order forever; replay safety is the per-event UUID.
func TestReenrollResetsTheEventWatermark(t *testing.T) {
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
	serial := fmt.Sprintf("LOOP-%d", suffix)
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("reenroll-test-%d", suffix)}
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_event WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1)", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE serial_number = $1", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
	}
	cleanup()
	defer cleanup()

	raw, _, err := newDeviceCredential()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
		GroupID: groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
		ExpiresAt: now.Add(time.Hour), MaxUses: 1,
	}, now, actor); err != nil {
		t.Fatalf("issue: %v", err)
	}
	req := EnrollmentRequest{DeviceKey: fmt.Sprintf("reenroll-%d", suffix), Platform: "android"}
	first, err := pApp.EnrollDevice(ctx, raw, req, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	// Upload events so the watermark advances well past zero.
	ev := func(seq int64, id string) AgentEvent {
		return AgentEvent{ClientEventID: id, Kind: "agent_lifecycle", Sequence: seq,
			Payload: json.RawMessage(`{"event":"started"}`), OccurredAt: now}
	}
	if _, err := pApp.UploadEvents(ctx, tenantA, first.DeviceID, []AgentEvent{ev(5, "12121212-1212-4212-8212-121212121212")}, now); err != nil {
		t.Fatalf("upload: %v", err)
	}
	// Re-enroll with the SAME token: a rotation of the same device row.
	if _, err := pApp.EnrollDevice(ctx, raw, req, now.Add(time.Minute)); err != nil {
		t.Fatalf("re-enroll: %v", err)
	}
	var watermarkAfter int64
	if err := pMig.pool.QueryRow(context.Background(), "SELECT event_seq FROM device WHERE id=$1", first.DeviceID).Scan(&watermarkAfter); err != nil {
		t.Fatalf("read watermark: %v", err)
	}
	if watermarkAfter != -1 {
		t.Fatalf("re-enroll must reset the event watermark to the -1 sentinel; got %d", watermarkAfter)
	}
	// A reinstalled agent starts its sequence at 0 again; it must be accepted.
	results, err := pApp.UploadEvents(ctx, tenantA, first.DeviceID, []AgentEvent{ev(0, "13131313-1313-4313-8313-131313131313")}, now.Add(2*time.Minute))
	if err != nil || results[0].Disposition != EventAccepted {
		t.Fatalf("post-reinstall sequence: %+v err=%v", results, err)
	}
}

// The sweeper drops only EXPIRED nonces, and the DELETE policy (migration 0017) refuses a
// live one even if the query is wrong.
func TestNonceSweepAndDeletePolicy(t *testing.T) {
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
	serial := fmt.Sprintf("LOOP-%d", suffix)
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("nonce-sweep-%d", suffix)}
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_nonce WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1)", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE serial_number = $1", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
	}
	cleanup()
	defer cleanup()

	raw, _, err := newDeviceCredential()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
		GroupID: groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
		ExpiresAt: now.Add(time.Hour), MaxUses: 1,
	}, now, actor); err != nil {
		t.Fatalf("issue: %v", err)
	}
	enrolled, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: fmt.Sprintf("sweep-%d", suffix), Platform: "android"}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}

	// One nonce that expired 25 hours ago (well past the retention), one live.
	if _, _, err := pApp.BeginDeviceNonce(ctx, tenantA, enrolled.DeviceID, now.Add(-25*time.Hour)); err != nil {
		t.Fatalf("old nonce: %v", err)
	}
	if _, _, err := pApp.BeginDeviceNonce(ctx, tenantA, enrolled.DeviceID, now); err != nil {
		t.Fatalf("live nonce: %v", err)
	}
	// A wrong query cannot delete the live nonce: the RLS policies bound both the visibility
	// (expired rows only) and the delete itself to expired nonces.
	tag, err := pApp.pool.Exec(ctx, "DELETE FROM device_nonce WHERE device_id = $1", enrolled.DeviceID)
	if err != nil {
		t.Fatalf("policy delete: %v", err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("policy delete removed %d rows, want only the expired one", tag.RowsAffected())
	}
	// The sweeper then finds nothing left to delete but the live nonce stays.
	_, deviceN, err := pApp.SweepNonces(ctx, now)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	_ = deviceN
	var left int
	if err := pMig.pool.QueryRow(context.Background(), "SELECT count(*) FROM device_nonce WHERE device_id=$1", enrolled.DeviceID).Scan(&left); err != nil {
		t.Fatalf("count: %v", err)
	}
	if left != 1 {
		t.Fatalf("live nonce must survive; left=%d", left)
	}
}

// Event telemetry has a retention window (migration 0019): old rows are deleted inside the
// tenant scope, fresh ones stay, and one call is bounded.
func TestSweepEventsRetention(t *testing.T) {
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
	serial := fmt.Sprintf("LOOP-%d", suffix)
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("retention-%d", suffix)}
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_event WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1)", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE serial_number = $1", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
	}
	cleanup()
	defer cleanup()

	raw, _, err := newDeviceCredential()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
		GroupID: groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
		ExpiresAt: now.Add(time.Hour), MaxUses: 1,
	}, now, actor); err != nil {
		t.Fatalf("issue: %v", err)
	}
	enrolled, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: fmt.Sprintf("retention-%d", suffix), Platform: "android"}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	ev := func(seq int64, id string) AgentEvent {
		return AgentEvent{ClientEventID: id, Kind: "agent_lifecycle", Sequence: seq,
			Payload: json.RawMessage(`{"event":"started"}`), OccurredAt: now}
	}
	if _, err := pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{ev(0, "aaaa1111-1111-4111-8111-111111111111")}, now); err != nil {
		t.Fatalf("upload old: %v", err)
	}
	if _, err := pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{ev(1, "bbbb2222-2222-4222-8222-222222222222")}, now); err != nil {
		t.Fatalf("upload fresh: %v", err)
	}
	// Backdate one row past the window (created_at is the sweep key).
	if _, err := pMig.pool.Exec(context.Background(), `UPDATE device_event SET created_at = now() - interval '120 days'
		    WHERE client_event_id = 'aaaa1111-1111-4111-8111-111111111111'`); err != nil {
		t.Fatalf("backdate: %v", err)
	}
	cutoff := time.Now().UTC().Add(-90 * 24 * time.Hour)
	n, err := pApp.SweepEvents(ctx, tenantA, cutoff, 5000)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n != 1 {
		t.Fatalf("swept %d events, want 1", n)
	}
	var left int
	if err := pMig.pool.QueryRow(context.Background(),
		"SELECT count(*) FROM device_event WHERE device_id=$1", enrolled.DeviceID).Scan(&left); err != nil {
		t.Fatalf("count: %v", err)
	}
	if left != 1 {
		t.Fatalf("fresh event must survive; left=%d", left)
	}
}

// Application inventory: a report replaces the device's snapshot atomically, RLS keeps it
// inside the tenant, and a foreign device id reads as not found.
func TestReplaceAndListApps(t *testing.T) {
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
	serial := fmt.Sprintf("LOOP-%d", suffix)
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("inventory-%d", suffix)}
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_app WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1)", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE serial_number = $1", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
	}
	cleanup()
	defer cleanup()

	raw, _, err := newDeviceCredential()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
		GroupID: groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
		ExpiresAt: now.Add(time.Hour), MaxUses: 1,
	}, now, actor); err != nil {
		t.Fatalf("issue: %v", err)
	}
	enrolled, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: fmt.Sprintf("inventory-%d", suffix), Platform: "android"}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}

	if _, err := pApp.ReplaceApps(ctx, tenantA, enrolled.DeviceID, []AppInfo{
		{Package: "com.example.b", VersionName: "2.0", VersionCode: 20, System: false},
		{Package: "com.example.a", VersionName: "1.0", VersionCode: 10, System: true},
	}, now); err != nil {
		t.Fatalf("replace: %v", err)
	}
	apps, err := pApp.ListApps(ctx, tenantA, enrolled.DeviceID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(apps) != 2 || apps[0].Package != "com.example.a" || !apps[0].System || apps[1].VersionCode != 20 {
		t.Fatalf("apps=%+v", apps)
	}
	// A second report REPLACES: the removed package disappears.
	if _, err := pApp.ReplaceApps(ctx, tenantA, enrolled.DeviceID, []AppInfo{{Package: "com.example.c", VersionCode: 30}}, now); err != nil {
		t.Fatalf("replace 2: %v", err)
	}
	apps, err = pApp.ListApps(ctx, tenantA, enrolled.DeviceID)
	if err != nil || len(apps) != 1 || apps[0].Package != "com.example.c" {
		t.Fatalf("after replace apps=%+v err=%v", apps, err)
	}
	// The snapshot is tenant-scoped: the foreign tenant sees nothing (and cannot replace).
	if _, err := pApp.ReplaceApps(ctx, "00000000-0000-0000-0000-000000000012", enrolled.DeviceID, []AppInfo{{Package: "x"}}, now); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("foreign replace err=%v", err)
	}
	if apps, err := pApp.ListApps(ctx, "00000000-0000-0000-0000-000000000012", enrolled.DeviceID); err != nil || len(apps) != 0 {
		t.Fatalf("foreign list apps=%+v err=%v", apps, err)
	}
}
