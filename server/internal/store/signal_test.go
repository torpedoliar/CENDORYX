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
	results, _, err := pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{first}, now)
	if err != nil || len(results) != 1 || results[0].Disposition != EventAccepted {
		t.Fatalf("first upload: %+v err=%v", results, err)
	}
	results, _, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{first}, now)
	if err != nil || results[0].Disposition != EventDuplicate {
		t.Fatalf("replay: %+v err=%v", results, err)
	}
	stale := event("22222222-2222-4222-8222-222222222222", 1, "agent_lifecycle", `{"event":"rekeyed"}`)
	results, responseWatermark, err := pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{stale}, now)
	if err != nil || results[0].Disposition != EventRetry || results[0].Reason != "out_of_order" {
		t.Fatalf("out of order: %+v err=%v", results, err)
	}
	// The response carries the watermark (highest accepted sequence) so the agent can
	// renumber its unseen events past it instead of retrying out_of_order forever.
	if responseWatermark != 1 {
		t.Fatalf("out-of-order response watermark=%d, want 1", responseWatermark)
	}
	// The recovery the agent performs after renumbering: the next unseen event lands at
	// watermark+1 and is accepted, keeping the same device identity.
	renumbered := event("2b222222-2222-4222-8222-222222222222", 2, "agent_lifecycle", `{"event":"rekeyed"}`)
	results, responseWatermark, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{renumbered}, now)
	if err != nil || results[0].Disposition != EventAccepted || responseWatermark != 2 {
		t.Fatalf("renumbered upload: %+v watermark=%d err=%v", results, responseWatermark, err)
	}
	bad := event("33333333-3333-4333-8333-333333333333", 5, "unknown_kind", `{}`)
	results, _, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{bad}, now)
	if err != nil || results[0].Disposition != EventRejected {
		t.Fatalf("unknown kind: %+v err=%v", results, err)
	}
	// The lifecycle name set is closed: agent-chosen text must not land in jsonb.
	unknownLifecycle := event("55555555-5555-4555-8555-555555555555", 6, "agent_lifecycle", `{"event":"whatever"}`)
	results, _, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{unknownLifecycle}, now)
	if err != nil || results[0].Disposition != EventRejected {
		t.Fatalf("unknown lifecycle: %+v err=%v", results, err)
	}
	// Oversized payloads and far-future clocks are refused, never stored.
	big := event("66666666-6666-4666-8666-666666666666", 6, "policy_applied",
		`{"version":1,"state":"applied","pad":"`+strings.Repeat("x", maxEventPayload)+`"}`)
	results, _, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{big}, now)
	if err != nil || results[0].Disposition != EventRejected {
		t.Fatalf("oversize payload: %+v err=%v", results, err)
	}
	future := event("77777777-7777-4777-8777-777777777777", 6, "agent_lifecycle", `{"event":"started"}`)
	future.OccurredAt = now.Add(48 * time.Hour)
	results, _, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{future}, now)
	if err != nil || results[0].Disposition != EventRejected {
		t.Fatalf("future occurred_at: %+v err=%v", results, err)
	}
	// A plausible clock skew (2h ahead) is CLAMPED to server time, not dropped: offline
	// warehouse devices run wrong clocks and must not lose telemetry.
	skewed := event("99999999-9999-4999-8999-999999999999", 6, "agent_lifecycle", `{"event":"started"}`)
	skewed.OccurredAt = now.Add(2 * time.Hour)
	results, _, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{skewed}, now)
	if err != nil || results[0].Disposition != EventAccepted {
		t.Fatalf("skewed occurred_at: %+v err=%v", results, err)
	}
	var storedAt time.Time
	if err := pMig.pool.QueryRow(context.Background(), `SELECT occurred_at FROM device_event WHERE client_event_id=$1`,
		skewed.ClientEventID).Scan(&storedAt); err != nil {
		t.Fatalf("read skewed event: %v", err)
	}
	if storedAt.After(now.Add(2 * time.Minute)) {
		t.Fatalf("skewed occurred_at was not clamped: %v", storedAt)
	}
	// A policy_applied with extra keys is normalised, not stored raw.
	extra := event("88888888-8888-4888-8888-888888888888", 7, "policy_applied", `{"version":3,"state":"applied","note":"free text"}`)
	results, _, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{extra}, now)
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
	lifecycle := event("44444444-4444-4444-8444-444444444444", 8, "agent_lifecycle", `{"event":"outbox_overflow","count":12}`)
	results, _, err = pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{lifecycle}, now)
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
	for i, name := range []string{"kiosk_exit", "kiosk_exit_pin_failed"} {
		e := event(fmt.Sprintf("99999999-9999-4999-8999-%012d", i), int64(9+i), "agent_lifecycle", fmt.Sprintf(`{"event":%q,"pin":"test-value"}`, name))
		results, _, err := pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{e}, now)
		if err != nil || len(results) != 1 || results[0].Disposition != EventAccepted {
			t.Fatalf("%s upload: %+v err=%v", name, results, err)
		}
		var payload string
		if err := pMig.pool.QueryRow(ctx, `SELECT payload::text FROM device_event WHERE device_id=$1 AND client_event_id=$2 AND kind='agent_lifecycle'`, enrolled.DeviceID, e.ClientEventID).Scan(&payload); err != nil {
			t.Fatalf("read %s event: %v", name, err)
		}
		if payload != fmt.Sprintf(`{"event": %q}`, name) {
			t.Fatalf("unexpected stored %s payload: %s", name, payload)
		}
	}
	if watermark != 8 {
		t.Fatalf("watermark=%d", watermark)
	}
	// Stage 3: kiosk_prereq_installed and kiosk_prereq_failed lifecycle events preserve bounded fields.
	relID := "00000000-0000-0000-0000-0000000000b1"
	for i, tc := range []struct {
		ev      string
		payload string
	}{
		{"kiosk_prereq_installed", fmt.Sprintf(`{"event":"kiosk_prereq_installed","policy_version":3,"release_id":%q,"package":"com.sli.qc","extra":"dropped"}`, relID)},
		{"kiosk_prereq_failed", fmt.Sprintf(`{"event":"kiosk_prereq_failed","policy_version":3,"release_id":%q,"package":"com.sli.qc","reason":"INSTALL_FAILED_OLDER_SDK"}`, relID)},
	} {
		e := event(fmt.Sprintf("88888888-8888-4888-8888-%012d", i), int64(11+i), "agent_lifecycle", tc.payload)
		results, _, err := pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{e}, now)
		if err != nil || len(results) != 1 || results[0].Disposition != EventAccepted {
			t.Fatalf("%s upload: %+v err=%v", tc.ev, results, err)
		}
		var raw string
		if err := pMig.pool.QueryRow(ctx, `SELECT payload::text FROM device_event WHERE device_id=$1 AND client_event_id=$2`, enrolled.DeviceID, e.ClientEventID).Scan(&raw); err != nil {
			t.Fatalf("read %s: %v", tc.ev, err)
		}
		var storedMap map[string]any
		if err := json.Unmarshal([]byte(raw), &storedMap); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.ev, err)
		}
		if storedMap["event"] != tc.ev || storedMap["release_id"] != relID || storedMap["package"] != "com.sli.qc" || storedMap["extra"] != nil {
			t.Fatalf("unexpected %s stored payload: %s", tc.ev, raw)
		}
	}
	if _, _, err := pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, make([]AgentEvent, 101), now); !errors.Is(err, ErrEventBatchTooLarge) {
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
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1)", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE employee_id = $1", serial)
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
	if _, _, err := pApp.UploadEvents(ctx, tenantA, first.DeviceID, []AgentEvent{ev(5, "12121212-1212-4212-8212-121212121212")}, now); err != nil {
		t.Fatalf("upload: %v", err)
	}
	// An open shift session before the re-enroll: reinstalling ended that custody too.
	var siteID string
	if err := pMig.pool.QueryRow(context.Background(), "SELECT site_id::text FROM device WHERE id = $1", first.DeviceID).Scan(&siteID); err != nil {
		t.Fatalf("site: %v", err)
	}
	var operatorID string
	if err := pMig.pool.QueryRow(context.Background(), `INSERT INTO operator (id, tenant_id, site_id, employee_id, name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4) RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("LOOP-%d", suffix), "Loop Tester").Scan(&operatorID); err != nil {
		t.Fatalf("operator: %v", err)
	}
	var sessionID string
	if err := pMig.pool.QueryRow(context.Background(), `INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, operator_employee_id, operator_name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, gen_random_uuid(), now(), $5, $6) RETURNING id::text`,
		tenantA, siteID, first.DeviceID, operatorID, fmt.Sprintf("LOOP-%d", suffix), "Loop Tester").Scan(&sessionID); err != nil {
		t.Fatalf("open session: %v", err)
	}
	// Re-enroll with the SAME token: a rotation of the same device row.
	if _, err := pApp.EnrollDevice(ctx, raw, req, now.Add(time.Minute)); err != nil {
		t.Fatalf("re-enroll: %v", err)
	}
	var reason string
	var endedAt *time.Time
	if err := pMig.pool.QueryRow(context.Background(), `SELECT ended_at, close_reason FROM shift_session WHERE id = $1`, sessionID).
		Scan(&endedAt, &reason); err != nil {
		t.Fatalf("read session: %v", err)
	}
	if endedAt == nil || reason != "re_enrolled" {
		t.Fatalf("re-enroll must close the open session as re_enrolled, got ended=%v reason=%q", endedAt, reason)
	}
	var watermarkAfter int64
	if err := pMig.pool.QueryRow(context.Background(), "SELECT event_seq FROM device WHERE id=$1", first.DeviceID).Scan(&watermarkAfter); err != nil {
		t.Fatalf("read watermark: %v", err)
	}
	if watermarkAfter != -1 {
		t.Fatalf("re-enroll must reset the event watermark to the -1 sentinel; got %d", watermarkAfter)
	}
	// A reinstalled agent starts its sequence at 0 again; it must be accepted.
	results, _, err := pApp.UploadEvents(ctx, tenantA, first.DeviceID, []AgentEvent{ev(0, "13131313-1313-4313-8313-131313131313")}, now.Add(2*time.Minute))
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
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1)", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE employee_id = $1", serial)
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
	if _, _, err := pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{ev(0, "aaaa1111-1111-4111-8111-111111111111")}, now); err != nil {
		t.Fatalf("upload old: %v", err)
	}
	if _, _, err := pApp.UploadEvents(ctx, tenantA, enrolled.DeviceID, []AgentEvent{ev(1, "bbbb2222-2222-4222-8222-222222222222")}, now); err != nil {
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

	launchTrue := true
	launchFalse := false
	if _, err := pApp.ReplaceApps(ctx, tenantA, enrolled.DeviceID, []AppInfo{
		{Package: "com.example.b", VersionName: "2.0", VersionCode: 20, System: false, Label: "App B", Launchable: &launchFalse},
		{Package: "com.example.a", VersionName: "1.0", VersionCode: 10, System: true, Label: "Camera A", Launchable: &launchTrue, Categories: []string{"camera"}, DefaultCategories: []string{"camera"}},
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
	if apps[0].Label != "Camera A" || apps[0].Launchable == nil || !*apps[0].Launchable || len(apps[0].Categories) != 1 || apps[0].Categories[0] != "camera" || len(apps[0].DefaultCategories) != 1 || apps[0].ReportedAt.IsZero() {
		t.Fatalf("app[0] metadata=%+v", apps[0])
	}
	if apps[1].Launchable == nil || *apps[1].Launchable || len(apps[1].Categories) != 0 {
		t.Fatalf("app[1] metadata=%+v", apps[1])
	}
	// A second report REPLACES: the removed package disappears; nil Launchable stays nil (legacy compat).
	if _, err := pApp.ReplaceApps(ctx, tenantA, enrolled.DeviceID, []AppInfo{{Package: "com.example.c", VersionCode: 30}}, now); err != nil {
		t.Fatalf("replace 2: %v", err)
	}
	apps, err = pApp.ListApps(ctx, tenantA, enrolled.DeviceID)
	if err != nil || len(apps) != 1 || apps[0].Package != "com.example.c" || apps[0].Launchable != nil {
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

// Certificate health counts for the dashboard card: live, expiring within 30 days, expired.
func TestCredentialExpirySummary(t *testing.T) {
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
	now := time.Now().UTC()
	// Rows are inserted as the owner: the summary must not depend on the writer.
	siteOf := map[string]string{tenantA: "00000000-0000-0000-0000-000000000021"}
	groupOf := map[string]string{tenantA: "00000000-0000-0000-0000-000000000031"}
	mk := func(tenant, serial string, notAfter *time.Time, revoked bool) {
		if tenant == tenantB {
			siteOf[tenantB] = "00000000-0000-0000-0000-0000000000b2"
			groupOf[tenantB] = "00000000-0000-0000-0000-0000000000b3"
		}
		var deviceID string
		if err := pMig.pool.QueryRow(context.Background(), `
			INSERT INTO device(id,tenant_id,site_id,group_id,platform,serial_number,device_key)
			VALUES (gen_random_uuid(),$1::uuid,$3::uuid,$4::uuid,'android',$2,$2)
			RETURNING id::text`, tenant, serial, siteOf[tenant], groupOf[tenant]).Scan(&deviceID); err != nil {
			t.Fatalf("device: %v", err)
		}
		revokedAt := "NULL"
		if revoked {
			revokedAt = "now()"
		}
		if _, err := pMig.pool.Exec(context.Background(), `
			INSERT INTO device_credential(id,tenant_id,device_id,kind,secret_hash,created_at,expires_at,not_after,revoked_at)
			VALUES (gen_random_uuid(),$1::uuid,$2::uuid,'mtls-cert',sha256($3::bytea),now(),now()+interval '30 days',$4,`+revokedAt+`)`,
			tenant, deviceID, serial, notAfter); err != nil {
			t.Fatalf("credential: %v", err)
		}
	}
	// Tenant B has no site/group in the seed; create its own so the composite FK holds.
	siteB := "00000000-0000-0000-0000-0000000000b2"
	groupB := "00000000-0000-0000-0000-0000000000b3"
	if _, err := pMig.pool.Exec(context.Background(), `INSERT INTO site(id,tenant_id,name,time_zone)
		    VALUES ($1::uuid,$2::uuid,'Tenant B site','Asia/Jakarta') ON CONFLICT (id) DO NOTHING`, siteB, tenantB); err != nil {
		t.Fatalf("tenant B site: %v", err)
	}
	if _, err := pMig.pool.Exec(context.Background(), `INSERT INTO device_group(id,tenant_id,site_id,name,device_mode)
		    VALUES ($1::uuid,$2::uuid,$3::uuid,'Tenant B group','dedicated') ON CONFLICT (id) DO NOTHING`, groupB, tenantB, siteB); err != nil {
		t.Fatalf("tenant B group: %v", err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM device_group WHERE id=$1::uuid", groupB)
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM site WHERE id=$1::uuid", siteB)
	}()
	// The test database is shared with other tests that create credentials, so the
	// assertions below use the DELTA this test adds.
	before, err := pApp.CredentialExpirySummary(ctx, tenantA)
	if err != nil {
		t.Fatalf("summary before: %v", err)
	}
	sfx := fmt.Sprintf("%d", now.UnixNano())
	mk(tenantA, "EXP-SOON-"+sfx, ptrTime(now.Add(10*24*time.Hour)), false)
	mk(tenantA, "EXP-LATER-"+sfx, ptrTime(now.Add(100*24*time.Hour)), false)
	mk(tenantA, "EXP-PAST-"+sfx, ptrTime(now.Add(-time.Hour)), false)
	mk(tenantA, "EXP-REVOKED-"+sfx, ptrTime(now.Add(5*24*time.Hour)), true)
	mk(tenantB, "EXP-OTHER-"+sfx, ptrTime(now.Add(5*24*time.Hour)), false)
	defer func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM device_credential WHERE device_id IN (SELECT id FROM device WHERE serial_number LIKE $1)", "EXP-%-"+sfx)
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM device WHERE serial_number LIKE $1", "EXP-%-"+sfx)
	}()

	summary, err := pApp.CredentialExpirySummary(ctx, tenantA)
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if summary.Live-before.Live != 3 || summary.ExpiringIn30d-before.ExpiringIn30d != 1 || summary.Expired-before.Expired != 1 {
		t.Fatalf("delta live=%d expiring=%d expired=%d (want 3/1/1)", summary.Live-before.Live, summary.ExpiringIn30d-before.ExpiringIn30d, summary.Expired-before.Expired)
	}
	// Tenant isolation: tenant B counts only its own credential.
	other, err := pApp.CredentialExpirySummary(ctx, tenantB)
	if err != nil || other.Live != 1 {
		t.Fatalf("other=%+v err=%v", other, err)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

// Shift custody events (ADR 0009, migration 0021): a login opens a session, a logout closes
// it, an unknown operator is rejected with an alert, and a second device replaces the first.
func TestShiftEvents(t *testing.T) {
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
	const siteA = "00000000-0000-0000-0000-000000000021"
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("shift-%d", suffix)}
	const anonymousGroup = "00000000-0000-0000-0000-000000000033"
	deviceIDs := make(map[string]bool)
	recordDevice := func(dev EnrolledDevice) { deviceIDs[dev.DeviceID] = true }
	cleanup := func() {
		bg := context.Background()
		ids := make([]string, 0, len(deviceIDs))
		for id := range deviceIDs {
			ids = append(ids, id)
		}
		if len(ids) > 0 {
			// device_id is a uuid; the explicit array type is what lets pgx encode the
			// []string as uuid[] rather than erroring and silently leaking each run.
			_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id = ANY($1::uuid[])", ids)
			_, _ = pMig.pool.Exec(bg, "DELETE FROM alert WHERE device_id = ANY($1::uuid[])", ids)
			_, _ = pMig.pool.Exec(bg, "DELETE FROM device_event WHERE device_id = ANY($1::uuid[])", ids)
			_, _ = pMig.pool.Exec(bg, "DELETE FROM device_credential WHERE device_id = ANY($1::uuid[])", ids)
			_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = ANY($1::uuid[])", ids)
		}
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE employee_id LIKE $1", "EMP-"+fmt.Sprint(suffix)+"%")
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
	}
	cleanup()
	defer cleanup()

	// An operator the device's site knows.
	employee := fmt.Sprintf("EMP-%d", suffix)
	if _, err := pMig.pool.Exec(context.Background(), `INSERT INTO operator (id, tenant_id, site_id, employee_id, name)
		    VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, 'Shift Tester')`, tenantA, siteA, employee); err != nil {
		t.Fatalf("operator: %v", err)
	}
	// Two devices in the same group (the second proves the replace-on-other-device rule).
	mkDevice := func(key string) EnrolledDevice {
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
		dev, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: fmt.Sprintf("%s-%d", key, suffix), Platform: "android"}, now)
		if err != nil {
			t.Fatalf("enroll: %v", err)
		}
		return dev
	}
	devA, devB := mkDevice("shift-a"), mkDevice("shift-b")
	recordDevice(devA)
	recordDevice(devB)

	ev := func(kind string, seq int64, id string, payload string) AgentEvent {
		return AgentEvent{ClientEventID: id, Kind: kind, Sequence: seq, Payload: json.RawMessage(payload), OccurredAt: now}
	}
	loginID := "aaaa0000-0000-4000-8000-000000000001"
	logoutID := "aaaa0000-0000-4000-8000-000000000002"
	// The e2e device clock runs ahead: a login two hours in the future must still open the
	// session (the timestamp is clamped to server time, not dropped).
	skewedLogin := ev("shift_login", 0, loginID, `{"operator":"`+employee+`"}`)
	skewedLogin.OccurredAt = now.Add(2 * time.Hour)
	results, _, err := pApp.UploadEvents(ctx, tenantA, devA.DeviceID, []AgentEvent{skewedLogin}, now)
	if err != nil || results[0].Disposition != EventAccepted {
		t.Fatalf("skewed login: %+v err=%v", results, err)
	}
	var startedAt time.Time
	var opName string
	if err := pMig.pool.QueryRow(context.Background(), `SELECT s.started_at, o.name FROM shift_session s JOIN operator o ON o.id=s.operator_id
		    WHERE s.device_id=$1 AND s.ended_at IS NULL`, devA.DeviceID).Scan(&startedAt, &opName); err != nil {
		t.Fatalf("active session: %v", err)
	}
	if opName != "Shift Tester" {
		t.Fatalf("session operator=%q", opName)
	}
	// The device detail exposes the holder.
	if detail, err := pApp.GetDevice(ctx, tenantA, devA.DeviceID); err != nil || detail.CurrentShift == nil || detail.CurrentShift.OperatorEmployeeID != employee {
		t.Fatalf("detail holder: %+v err=%v", detail.CurrentShift, err)
	}

	// The same operator logging in on the other device replaces the first session.
	if _, _, err := pApp.UploadEvents(ctx, tenantA, devB.DeviceID, []AgentEvent{
		ev("shift_login", 0, "aaaa0000-0000-4000-8000-000000000003", `{"operator":"`+employee+`"}`),
	}, now.Add(3*time.Hour)); err != nil {
		t.Fatalf("login B: %v", err)
	}
	var reason string
	if err := pMig.pool.QueryRow(context.Background(), `SELECT close_reason FROM shift_session WHERE device_id=$1 AND ended_at IS NOT NULL`, devA.DeviceID).Scan(&reason); err != nil {
		t.Fatalf("closed session: %v", err)
	}
	if reason != "replaced_on_other_device" {
		t.Fatalf("close_reason=%q", reason)
	}

	// Logout closes the session and a replay is harmless.
	if _, _, err := pApp.UploadEvents(ctx, tenantA, devB.DeviceID, []AgentEvent{
		ev("shift_logout", 1, logoutID, `{"session_client_event_id":"aaaa0000-0000-4000-8000-000000000003"}`),
	}, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, _, err := pApp.UploadEvents(ctx, tenantA, devB.DeviceID, []AgentEvent{
		ev("shift_logout", 1, logoutID, `{"session_client_event_id":"aaaa0000-0000-4000-8000-000000000003"}`),
	}, now.Add(3*time.Minute)); err != nil {
		t.Fatalf("logout replay: %v", err)
	}
	var open int
	if err := pMig.pool.QueryRow(context.Background(), "SELECT count(*) FROM shift_session WHERE device_id=$1 AND ended_at IS NULL", devB.DeviceID).Scan(&open); err != nil {
		t.Fatalf("open count: %v", err)
	}
	if open != 0 {
		t.Fatalf("open sessions=%d, want 0", open)
	}

	// An unknown employee is refused AND raises an alert (ADR 0009).
	results, _, err = pApp.UploadEvents(ctx, tenantA, devA.DeviceID, []AgentEvent{
		ev("shift_login", 1, "aaaa0000-0000-4000-8000-000000000004", `{"operator":"NO-SUCH-EMP"}`),
	}, now.Add(4*time.Minute))
	if err != nil || results[0].Disposition != EventRejected || results[0].Reason != "unknown_operator" {
		t.Fatalf("unknown operator: %+v err=%v", results, err)
	}
	var alerts int
	if err := pMig.pool.QueryRow(context.Background(), "SELECT count(*) FROM alert WHERE device_id=$1 AND type='operator.unknown'", devA.DeviceID).Scan(&alerts); err != nil {
		t.Fatalf("alert count: %v", err)
	}
	if alerts != 1 {
		t.Fatalf("operator.unknown alerts=%d, want 1", alerts)
	}
	// A permanently refused login still consumes its sequence and records only a minimal
	// receipt, so later events progress without persisting the unknown employee ID.
	var rejectedPayload []byte
	var rejectedSequence int64
	if err := pMig.pool.QueryRow(context.Background(), `SELECT payload, sequence FROM device_event WHERE device_id=$1 AND client_event_id=$2`,
		devA.DeviceID, "aaaa0000-0000-4000-8000-000000000004").Scan(&rejectedPayload, &rejectedSequence); err != nil {
		t.Fatalf("read rejected receipt: %v", err)
	}
	if string(rejectedPayload) != `{"rejected": "unknown_operator"}` && string(rejectedPayload) != `{"rejected":"unknown_operator"}` {
		t.Fatalf("unknown employee id must not be stored: %s", rejectedPayload)
	}
	if rejectedSequence != 1 {
		t.Fatalf("rejected login sequence=%d, want 1", rejectedSequence)
	}
	var watermark int64
	if err := pMig.pool.QueryRow(context.Background(), "SELECT event_seq FROM device WHERE id=$1", devA.DeviceID).Scan(&watermark); err != nil {
		t.Fatalf("read rejected event watermark: %v", err)
	}
	if watermark != 1 {
		t.Fatalf("rejected login watermark=%d, want 1", watermark)
	}
	// Replay preserves the original rejection rather than degrading to DUPLICATE.
	results, _, err = pApp.UploadEvents(ctx, tenantA, devA.DeviceID, []AgentEvent{
		ev("shift_login", 1, "aaaa0000-0000-4000-8000-000000000004", `{"operator":"NO-SUCH-EMP"}`),
	}, now.Add(5*time.Minute))
	if err != nil || results[0].Disposition != EventRejected || results[0].Reason != "unknown_operator" {
		t.Fatalf("unknown operator replay: %+v err=%v", results, err)
	}
	if err := pMig.pool.QueryRow(context.Background(), "SELECT count(*) FROM alert WHERE device_id=$1 AND type='operator.unknown'", devA.DeviceID).Scan(&alerts); err != nil {
		t.Fatalf("alert recount: %v", err)
	}
	if alerts != 1 {
		t.Fatalf("rejected login replay raised operator.unknown alerts=%d, want 1", alerts)
	}
	// The rejected login still consumed its sequence, so the next valid event advances.
	results, _, err = pApp.UploadEvents(ctx, tenantA, devA.DeviceID, []AgentEvent{
		ev("agent_lifecycle", 2, "aaaa0000-0000-4000-8000-000000000005", `{"event":"started"}`),
	}, now.Add(6*time.Minute))
	if err != nil || results[0].Disposition != EventAccepted {
		t.Fatalf("next sequence after rejection: %+v err=%v", results, err)
	}
	// A logout for a rejected login must be accepted as a harmless no-op, not wedge forever.
	results, _, err = pApp.UploadEvents(ctx, tenantA, devA.DeviceID, []AgentEvent{
		ev("shift_logout", 3, "aaaa0000-0000-4000-8000-000000000006", `{"session_client_event_id":"aaaa0000-0000-4000-8000-000000000004"}`),
	}, now.Add(7*time.Minute))
	if err != nil || results[0].Disposition != EventAccepted {
		t.Fatalf("logout after rejected login: %+v err=%v", results, err)
	}
	// Start a real active session, then prove an older delayed login cannot reopen over it.
	otherEmployee := fmt.Sprintf("EMP-%d-OTHER", suffix)
	if _, err := pMig.pool.Exec(context.Background(), `INSERT INTO operator (id, tenant_id, site_id, employee_id, name)
	    VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, 'Other Shift Tester')`, tenantA, siteA, otherEmployee); err != nil {
		t.Fatalf("other operator: %v", err)
	}
	activeOther := ev("shift_login", 4, "aaaa0000-0000-4000-8000-000000000007", `{"operator":"`+otherEmployee+`"}`)
	activeOther.OccurredAt = now.Add(time.Minute)
	results, _, err = pApp.UploadEvents(ctx, tenantA, devA.DeviceID, []AgentEvent{activeOther}, now.Add(8*time.Minute))
	if err != nil || results[0].Disposition != EventAccepted {
		t.Fatalf("other active login: %+v err=%v", results, err)
	}
	activeLogin := ev("shift_login", 5, "aaaa0000-0000-4000-8000-000000000008", `{"operator":"`+employee+`"}`)
	activeLogin.OccurredAt = now.Add(time.Minute)
	activeLogin.Sequence = 6
	results, _, err = pApp.UploadEvents(ctx, tenantA, devA.DeviceID, []AgentEvent{activeLogin}, now.Add(8*time.Minute))
	if err != nil || results[0].Disposition != EventAccepted {
		t.Fatalf("active login for stale test: %+v err=%v", results, err)
	}
	if err := pMig.pool.QueryRow(context.Background(), "SELECT count(*) FROM shift_session WHERE device_id=$1 AND ended_at IS NULL", devA.DeviceID).Scan(&open); err != nil || open != 1 {
		t.Fatalf("active login setup: open=%d err=%v", open, err)
	}
	// The delayed login is now stale relative to the active session and must be a no-op receipt.
	late := ev("shift_login", 7, "aaaa0000-0000-4000-8000-00000000000b", `{"operator":"`+employee+`"}`)
	late.OccurredAt = now.Add(-time.Hour)
	results, _, err = pApp.UploadEvents(ctx, tenantA, devA.DeviceID, []AgentEvent{late}, now.Add(8*time.Minute))
	if err != nil || results[0].Disposition != EventAccepted {
		t.Fatalf("stale offline login: %+v err=%v", results, err)
	}
	if err := pMig.pool.QueryRow(context.Background(), "SELECT count(*) FROM shift_session WHERE device_id=$1 AND ended_at IS NULL", devA.DeviceID).Scan(&open); err != nil {
		t.Fatalf("open after stale login: %v", err)
	}
	if open != 1 {
		t.Fatalf("stale login reopened custody; open sessions=%d", open)
	}
	// Late custody upload is accepted beyond the telemetry 31-day bound.
	old := ev("shift_login", 8, "aaaa0000-0000-4000-8000-00000000000c", `{"operator":"`+employee+`"}`)
	old.OccurredAt = now.Add(-60 * 24 * time.Hour)
	results, _, err = pApp.UploadEvents(ctx, tenantA, devA.DeviceID, []AgentEvent{old}, now.Add(9*time.Minute))
	if err != nil || results[0].Disposition != EventAccepted {
		t.Fatalf("late custody login: %+v err=%v", results, err)
	}
	// Named custody must not be recorded when the device group is not shared-login.
	if _, err := pMig.pool.Exec(context.Background(), `INSERT INTO device_group(id,tenant_id,site_id,name,device_mode)
	    VALUES ($1::uuid,$2::uuid,$3::uuid,'Anonymous test','shared_anonymous') ON CONFLICT (id) DO NOTHING`, anonymousGroup, tenantA, siteA); err != nil {
		t.Fatalf("anonymous group: %v", err)
	}
	mkModeDevice := func() EnrolledDevice {
		raw, _, err := newDeviceCredential()
		if err != nil {
			t.Fatalf("token: %v", err)
		}
		if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
			GroupID: anonymousGroup, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
			ExpiresAt: now.Add(time.Hour), MaxUses: 1,
		}, now, actor); err != nil {
			t.Fatalf("issue: %v", err)
		}
		dev, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: fmt.Sprintf("anonymous-%d", suffix), Platform: "android"}, now)
		if err != nil {
			t.Fatalf("enroll: %v", err)
		}
		return dev
	}
	devC := mkModeDevice()
	recordDevice(devC)
	results, _, err = pApp.UploadEvents(ctx, tenantA, devC.DeviceID, []AgentEvent{
		ev("shift_login", 0, "aaaa0000-0000-4000-8000-00000000000a", `{"operator":"`+employee+`"}`),
	}, now.Add(10*time.Minute))
	if err != nil || results[0].Disposition != EventRejected || results[0].Reason != "unknown_operator" {
		t.Fatalf("anonymous group login: %+v err=%v", results, err)
	}
	// The refusal is a configuration mismatch, not an unknown employee: it must raise
	// shift.not_shared_mode (never operator.unknown, which describes a different cause).
	var notShared int
	if err := pMig.pool.QueryRow(context.Background(), "SELECT count(*) FROM alert WHERE device_id=$1 AND type='shift.not_shared_mode'", devC.DeviceID).Scan(&notShared); err != nil {
		t.Fatalf("not-shared alert count: %v", err)
	}
	if notShared != 1 {
		t.Fatalf("non-login-mode refusals=%d, want 1 shift.not_shared_mode alert", notShared)
	}
	var wrongType int
	if err := pMig.pool.QueryRow(context.Background(), "SELECT count(*) FROM alert WHERE device_id=$1 AND type='operator.unknown'", devC.DeviceID).Scan(&wrongType); err != nil {
		t.Fatalf("wrong alert count: %v", err)
	}
	if wrongType != 0 {
		t.Fatalf("non-login-mode raised %d operator.unknown alerts, want 0", wrongType)
	}
	var anonOpen int
	if err := pMig.pool.QueryRow(context.Background(), "SELECT count(*) FROM shift_session WHERE device_id=$1 AND ended_at IS NULL", devC.DeviceID).Scan(&anonOpen); err != nil {
		t.Fatalf("anonymous open count: %v", err)
	}
	if anonOpen != 0 {
		t.Fatalf("anonymous group recorded custody; open=%d", anonOpen)
	}
}

// A shift_login refused at validation leaves a receipt, so a logout that references it is
// a harmless no-op instead of RETRY login_missing forever (the P3 loop recorded in the
// custody ledger).
func TestRejectedLoginReceiptPreventsLogoutRetryLoop(t *testing.T) {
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
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	var siteID, groupID, deviceID string
	bg := context.Background()
	if err := pMig.pool.QueryRow(bg, `INSERT INTO site (id, tenant_id, name, time_zone)
		VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`,
		tenantA, fmt.Sprintf("Loop site %d", suffix)).Scan(&siteID); err != nil {
		t.Fatalf("site: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
		VALUES (gen_random_uuid(), $1, $2, $3, 'shared_login') RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("Loop group %d", suffix)).Scan(&groupID); err != nil {
		t.Fatalf("group: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number)
		VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4) RETURNING id::text`,
		tenantA, siteID, groupID, fmt.Sprintf("LOOPDEV-%d", suffix)).Scan(&deviceID); err != nil {
		t.Fatalf("device: %v", err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_event WHERE device_id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1", groupID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1", siteID)
	}()
	loginID := "cccccccc-1111-4111-8111-111111111111"
	logoutID := "dddddddd-1111-4111-8111-111111111111"
	ev := func(id, kind, payload string, seq int64) AgentEvent {
		return AgentEvent{ClientEventID: id, Kind: kind, Sequence: seq, Payload: json.RawMessage(payload), OccurredAt: now}
	}
	// A malformed login is refused before it ever reaches the shift pipeline.
	results, _, err := pApp.UploadEvents(ctx, tenantA, deviceID, []AgentEvent{
		ev(loginID, "shift_login", `{"operator":"   "}`, 1),
	}, now)
	if err != nil || results[0].Disposition != EventRejected {
		t.Fatalf("malformed login: %+v err=%v", results, err)
	}
	// Its logout must be accepted as a no-op, not retried forever.
	results, _, err = pApp.UploadEvents(ctx, tenantA, deviceID, []AgentEvent{
		ev(logoutID, "shift_logout", `{"session_client_event_id":"`+loginID+`"}`, 2),
	}, now)
	if err != nil || results[0].Disposition != EventAccepted {
		t.Fatalf("logout after invalid login: %+v err=%v (want ACCEPTED, not RETRY login_missing)", results, err)
	}
	var open int
	if err := pMig.pool.QueryRow(bg, "SELECT count(*) FROM shift_session WHERE device_id = $1", deviceID).Scan(&open); err != nil || open != 0 {
		t.Fatalf("a refused login must not open a session: open=%d err=%v", open, err)
	}
	// A replay is re-validated (the malformed payload fails the same check again) and stays
	// REJECTED — the receipt exists for the logout reference, not to change this answer.
	results, _, err = pApp.UploadEvents(ctx, tenantA, deviceID, []AgentEvent{
		ev(loginID, "shift_login", `{"operator":"   "}`, 1),
	}, now)
	if err != nil || results[0].Disposition != EventRejected || !strings.Contains(results[0].Reason, "requires an operator") {
		t.Fatalf("replay of invalid login: %+v err=%v", results, err)
	}
}
