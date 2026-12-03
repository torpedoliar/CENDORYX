package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The agent loop against the real database, as the least-privilege role: presence in, work
// out, result back (ADR 0034).
func TestAgentLoopHeartbeatAndCommands(t *testing.T) {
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
	serial := fmt.Sprintf("LOOP-%d", suffix)
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("loop-test-%d", suffix)}
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM command WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1)", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE serial_number = $1", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
	}
	cleanup()
	defer cleanup()

	// A device enrolled the way the agent enrolls it.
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
	enrolled, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{
		DeviceKey: fmt.Sprintf("loop:%d", suffix), Platform: "android", SerialNumber: serial,
		Manufacturer: "Zebra Technologies", OsVersion: "13", SdkInt: func() *int { v := 33; return &v }(),
	}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	deviceID, credential := enrolled.DeviceID, enrolled.Credential

	t.Run("a heartbeat turns the device online", func(t *testing.T) {
		battery, free := 88, int64(3_000_000_000)
		policyVersion := uint64(7)
		if err := pApp.RecordHeartbeat(ctx, tenantA, deviceID, Heartbeat{
			BatteryPercent: &battery, StorageFreeBytes: &free, AgentVersion: "0.1.0", PolicyVersionSeen: &policyVersion,
		}, now); err != nil {
			t.Fatalf("heartbeat: %v (a missing UPDATE grant fails here)", err)
		}
		// Walk every page: the shared test tenant holds devices from other tests, so the new
		// device need not be on the first one.
		var page PageResult
		for token := ""; ; {
			next, err := pApp.ListDevices(ctx, tenantA, Filter{}, 100, token)
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			page.Devices = append(page.Devices, next.Devices...)
			if next.NextToken == "" {
				break
			}
			token = next.NextToken
		}
		found := false
		for _, d := range page.Devices {
			if d.ID != deviceID {
				continue
			}
			found = true
			if d.ConnectionState != "online" {
				t.Fatalf("connection_state = %q, want online", d.ConnectionState)
			}
			if d.BatteryPercent == nil || *d.BatteryPercent != 88 {
				t.Fatalf("battery = %v, want 88", d.BatteryPercent)
			}
			if d.PolicyVersionSeen == nil || *d.PolicyVersionSeen != 7 {
				t.Fatalf("policy version seen = %v, want 7", d.PolicyVersionSeen)
			}
		}
		if !found {
			t.Fatal("enrolled device is not in the listing")
		}
	})

	t.Run("single-device read includes the reported policy version", func(t *testing.T) {
		d, err := pApp.GetDevice(ctx, tenantA, deviceID)
		if err != nil {
			t.Fatalf("get device: %v", err)
		}
		if d.PolicyVersionSeen == nil || *d.PolicyVersionSeen != 7 {
			t.Fatalf("policy_version_seen=%v, want 7", d.PolicyVersionSeen)
		}
		if d.BatteryPercent == nil || *d.BatteryPercent != 88 || d.AgentVersion == nil || *d.AgentVersion != "0.1.0" {
			t.Fatalf("facts missing: %+v", d)
		}
		if _, err := pApp.GetDevice(ctx, tenantB, deviceID); !errors.Is(err, ErrDeviceNotFound) {
			t.Fatalf("tenant B err=%v, want not found", err)
		}
	})

	t.Run("a heartbeat without facts keeps the last known values", func(t *testing.T) {
		if err := pApp.RecordHeartbeat(ctx, tenantA, deviceID, Heartbeat{}, now.Add(time.Minute)); err != nil {
			t.Fatalf("heartbeat: %v", err)
		}
		var battery *int
		if err := pMig.pool.QueryRow(ctx, "SELECT battery_percent FROM device WHERE id = $1", deviceID).Scan(&battery); err != nil {
			t.Fatal(err)
		}
		if battery == nil || *battery != 88 {
			t.Fatalf("battery = %v, want it preserved", battery)
		}
		var seen *int64
		if err := pMig.pool.QueryRow(ctx, "SELECT policy_version_seen FROM device WHERE id = $1", deviceID).Scan(&seen); err != nil {
			t.Fatal(err)
		}
		if seen == nil || *seen != 7 {
			t.Fatalf("policy_version_seen=%v, want preserved 7", seen)
		}
	})

	t.Run("the enforcement report is stored and preserved (ADR 0041)", func(t *testing.T) {
		applied := uint64(7)
		state := "applied"
		detail := `{"rules":[{"rule":"camera","state":"applied"},{"rule":"kiosk","state":"applied"}]}`
		if err := pApp.RecordHeartbeat(ctx, tenantA, deviceID, Heartbeat{
			AppliedPolicyVersion: &applied, PolicyApplyState: &state, PolicyApplyDetail: &detail,
		}, now.Add(2*time.Minute)); err != nil {
			t.Fatalf("heartbeat with an enforcement report: %v (a missing UPDATE grant fails here)", err)
		}
		d, err := pApp.GetDevice(ctx, tenantA, deviceID)
		if err != nil {
			t.Fatalf("get device: %v", err)
		}
		if d.AppliedPolicyVersion == nil || *d.AppliedPolicyVersion != 7 {
			t.Fatalf("applied_policy_version=%v, want 7", d.AppliedPolicyVersion)
		}
		if d.PolicyApplyState == nil || *d.PolicyApplyState != "applied" {
			t.Fatalf("policy_apply_state=%v, want applied", d.PolicyApplyState)
		}
		// jsonb normalises whitespace, so compare the shape, not the exact text.
		var got, want any
		if err := json.Unmarshal(d.PolicyApplyDetail, &got); err != nil {
			t.Fatalf("policy_apply_detail is not JSON: %v", err)
		}
		if err := json.Unmarshal([]byte(detail), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("policy_apply_detail=%s, want the reported outcomes", d.PolicyApplyDetail)
		}

		// A later heartbeat that reports none of it must not erase the report.
		if err := pApp.RecordHeartbeat(ctx, tenantA, deviceID, Heartbeat{}, now.Add(3*time.Minute)); err != nil {
			t.Fatalf("plain heartbeat: %v", err)
		}
		d, err = pApp.GetDevice(ctx, tenantA, deviceID)
		if err != nil {
			t.Fatalf("get device: %v", err)
		}
		if d.AppliedPolicyVersion == nil || *d.AppliedPolicyVersion != 7 || d.PolicyApplyState == nil {
			t.Fatalf("enforcement report was erased by a heartbeat without one: %+v", d)
		}
	})

	t.Run("agent_capabilities persists and fails closed when absent on later heartbeat", func(t *testing.T) {
		if err := pApp.RecordHeartbeat(ctx, tenantA, deviceID, Heartbeat{
			AgentCapabilities: []string{"kiosk_categories_v1"},
		}, now.Add(4*time.Minute)); err != nil {
			t.Fatalf("heartbeat with capabilities: %v (missing GRANT UPDATE on agent_capabilities fails here)", err)
		}
		var caps []string
		if err := pMig.pool.QueryRow(ctx, "SELECT agent_capabilities FROM device WHERE id = $1", deviceID).Scan(&caps); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(caps, []string{"kiosk_categories_v1"}) {
			t.Fatalf("agent_capabilities = %v, want [kiosk_categories_v1]", caps)
		}
		// Legacy / downgraded heartbeat without capabilities must overwrite to '{}' (NOT COALESCE).
		if err := pApp.RecordHeartbeat(ctx, tenantA, deviceID, Heartbeat{}, now.Add(5*time.Minute)); err != nil {
			t.Fatalf("heartbeat without capabilities: %v", err)
		}
		if err := pMig.pool.QueryRow(ctx, "SELECT agent_capabilities FROM device WHERE id = $1", deviceID).Scan(&caps); err != nil {
			t.Fatal(err)
		}
		if len(caps) != 0 {
			t.Fatalf("agent_capabilities = %v, want empty '{}' after absent heartbeat", caps)
		}
	})

	t.Run("agent_capabilities constraint rejects NULL array elements", func(t *testing.T) {
		_, err := pMig.pool.Exec(ctx, "UPDATE device SET agent_capabilities = ARRAY['kiosk_categories_v1', NULL::text] WHERE id = $1", deviceID)
		if err == nil {
			t.Fatal("expected CHECK constraint device_agent_capabilities_valid to reject NULL element, got nil")
		}
		if !strings.Contains(err.Error(), "device_agent_capabilities_valid") {
			t.Fatalf("unexpected error for NULL agent_capabilities element: %v", err)
		}
	})

	t.Run("a heartbeat for an unknown device is refused", func(t *testing.T) {
		if err := pApp.RecordHeartbeat(ctx, tenantA, "00000000-0000-0000-0000-0000000009ff", Heartbeat{}, now); !errors.Is(err, ErrDeviceNotFound) {
			t.Fatalf("err = %v, want ErrDeviceNotFound", err)
		}
	})

	dispatch := func(key string) string {
		t.Helper()
		cmd, _, err := pApp.DispatchCommand(ctx, tenantA, deviceID, CommandMessage,
			CommandInput{Text: "shift over"}, key, actor, now)
		if err != nil {
			t.Fatalf("dispatch: %v", err)
		}
		return cmd.ID
	}

	t.Run("claiming hands over queued work exactly once", func(t *testing.T) {
		first, second := dispatch(fmt.Sprintf("loop-a-%d", suffix)), dispatch(fmt.Sprintf("loop-b-%d", suffix))
		cmds, err := pApp.ClaimCommands(ctx, tenantA, deviceID, 10, now)
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		if len(cmds) != 2 {
			t.Fatalf("claimed %d commands, want 2", len(cmds))
		}
		seen := map[string]bool{}
		for _, c := range cmds {
			seen[c.ID] = true
			if c.Type != CommandMessage || c.Payload["text"] != "shift over" {
				t.Fatalf("unexpected payload: %+v", c)
			}
		}
		if !seen[first] || !seen[second] {
			t.Fatalf("claim missed a command: %+v", seen)
		}
		again, err := pApp.ClaimCommands(ctx, tenantA, deviceID, 10, now)
		if err != nil {
			t.Fatalf("second claim: %v", err)
		}
		if len(again) != 0 {
			t.Fatalf("a second claim redelivered %d commands", len(again))
		}

		t.Run("the result is recorded once and succeeded replay is idempotent", func(t *testing.T) {
			cmd, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, first, "succeeded", "", now)
			if err != nil {
				t.Fatalf("ack: %v", err)
			}
			if cmd.ID != first || cmd.DeviceID != deviceID || cmd.Status != "succeeded" {
				t.Fatalf("ack returned %+v, want id=%q device=%q status=succeeded", cmd, first, deviceID)
			}
			var status string
			var finished *time.Time
			if err := pMig.pool.QueryRow(ctx, "SELECT status, finished_at FROM command WHERE id = $1", first).Scan(&status, &finished); err != nil {
				t.Fatal(err)
			}
			if status != "succeeded" || finished == nil {
				t.Fatalf("status=%q finished=%v, want succeeded with a timestamp", status, finished)
			}
			replay, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, first, "succeeded", "", now.Add(time.Minute))
			if err != nil {
				t.Fatalf("idempotent replay err = %v, want nil", err)
			}
			if replay.ID != first || replay.DeviceID != deviceID || replay.Status != "succeeded" {
				t.Fatalf("replay = %+v, want id=%q device=%q status=succeeded", replay, first, deviceID)
			}
			var finishedAfter *time.Time
			if err := pMig.pool.QueryRow(ctx, "SELECT finished_at FROM command WHERE id = $1", first).Scan(&finishedAfter); err != nil {
				t.Fatal(err)
			}
			if finishedAfter == nil || !finishedAfter.Equal(*finished) {
				t.Fatalf("finished_at changed on idempotent replay: before=%v after=%v", finished, finishedAfter)
			}
			if _, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, first, "failed", "mismatch", now.Add(time.Minute)); !errors.Is(err, ErrCommandConflict) {
				t.Fatalf("conflicting replay err = %v, want ErrCommandConflict", err)
			}
			if _, err := pApp.AcknowledgeCommand(ctx, tenantA, "00000000-0000-0000-0000-0000000009fe", first, "succeeded", "", now); !errors.Is(err, ErrCommandNotFound) {
				t.Fatalf("wrong device ack err = %v, want ErrCommandNotFound", err)
			}
		})

		t.Run("expired cancelled and failed commands refuse succeeded ack with ErrCommandConflict", func(t *testing.T) {
			failedID := dispatch(fmt.Sprintf("loop-fail-%d", suffix))
			expiredID := dispatch(fmt.Sprintf("loop-exp-ack-%d", suffix))
			cancelledID := dispatch(fmt.Sprintf("loop-cancel-ack-%d", suffix))
			if _, err := pApp.ClaimCommands(ctx, tenantA, deviceID, 10, now); err != nil {
				t.Fatalf("claim: %v", err)
			}
			if _, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, failedID, "failed", "blocked", now); err != nil {
				t.Fatalf("fail ack: %v", err)
			}
			if _, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, failedID, "succeeded", "", now); !errors.Is(err, ErrCommandConflict) {
				t.Fatalf("succeeded after failed err = %v, want ErrCommandConflict", err)
			}

			if _, err := pMig.pool.Exec(ctx, "UPDATE command SET created_at = $2, expires_at = $3 WHERE id = $1", expiredID, now.Add(-10*time.Minute), now.Add(-5*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if _, err := pApp.ExpireCommands(ctx, tenantA, now, 100); err != nil {
				t.Fatalf("expire: %v", err)
			}
			if _, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, expiredID, "succeeded", "", now); !errors.Is(err, ErrCommandConflict) {
				t.Fatalf("expired command ack err = %v, want ErrCommandConflict", err)
			}

			if _, err := pMig.pool.Exec(ctx, "UPDATE command SET status = 'cancelled', cancelled_at = GREATEST($2::timestamptz, created_at, sent_at) WHERE id = $1", cancelledID, now); err != nil {
				t.Fatal(err)
			}
			if _, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, cancelledID, "succeeded", "", now); !errors.Is(err, ErrCommandConflict) {
				t.Fatalf("cancelled command ack err = %v, want ErrCommandConflict", err)
			}
		})

		t.Run("sent command past expires_at refuses first ack before sweeper runs while pre-expiry succeeded ack still replays", func(t *testing.T) {
			wipeExpired, _, err := pApp.DispatchCommand(ctx, tenantA, deviceID, CommandWipe, CommandInput{Confirm: serial}, fmt.Sprintf("loop-wipe-exp-%d", suffix), actor, now)
			if err != nil {
				t.Fatalf("dispatch wipeExpired: %v", err)
			}
			wipeBoundary, _, err := pApp.DispatchCommand(ctx, tenantA, deviceID, CommandWipe, CommandInput{Confirm: serial}, fmt.Sprintf("loop-wipe-bnd-%d", suffix), actor, now)
			if err != nil {
				t.Fatalf("dispatch wipeBoundary: %v", err)
			}
			wipeEarly, _, err := pApp.DispatchCommand(ctx, tenantA, deviceID, CommandWipe, CommandInput{Confirm: serial}, fmt.Sprintf("loop-wipe-ok-%d", suffix), actor, now)
			if err != nil {
				t.Fatalf("dispatch wipeEarly: %v", err)
			}
			if _, err := pApp.ClaimCommands(ctx, tenantA, deviceID, 10, now); err != nil {
				t.Fatalf("claim: %v", err)
			}

			// Record succeeded before expiry.
			if _, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, wipeEarly.ID, "succeeded", "", now); err != nil {
				t.Fatalf("early ack: %v", err)
			}
			var earlyFinished *time.Time
			if err := pMig.pool.QueryRow(ctx, "SELECT finished_at FROM command WHERE id = $1", wipeEarly.ID).Scan(&earlyFinished); err != nil {
				t.Fatal(err)
			}

			// Move created_at and expires_at so wipeExpired is past due and wipeBoundary is at the
			// exact expires_at <= now cutoff, WITHOUT running ExpireCommands (status stays 'sent').
			if _, err := pMig.pool.Exec(ctx, "UPDATE command SET created_at = $2, expires_at = $3 WHERE id = $1",
				wipeExpired.ID, now.Add(-10*time.Minute), now.Add(-time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := pMig.pool.Exec(ctx, "UPDATE command SET created_at = $2, expires_at = $3 WHERE id = $1",
				wipeBoundary.ID, now.Add(-10*time.Minute), now); err != nil {
				t.Fatal(err)
			}

			for _, tc := range []struct {
				name string
				id   string
			}{
				{name: "past expires_at", id: wipeExpired.ID},
				{name: "at expires_at boundary", id: wipeBoundary.ID},
			} {
				if _, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, tc.id, "succeeded", "", now); !errors.Is(err, ErrCommandConflict) {
					t.Fatalf("%s ack err = %v, want ErrCommandConflict", tc.name, err)
				}
				var status string
				var finished *time.Time
				if err := pMig.pool.QueryRow(ctx, "SELECT status, finished_at FROM command WHERE id = $1", tc.id).Scan(&status, &finished); err != nil {
					t.Fatal(err)
				}
				if status != "sent" || finished != nil {
					t.Fatalf("%s row = (status=%q, finished_at=%v), want ('sent', nil)", tc.name, status, finished)
				}
			}

			// Replaying succeeded after expires_at on a command already recorded succeeded still
			// succeeds idempotently without mutating finished_at.
			replay, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, wipeEarly.ID, "succeeded", "", wipeEarly.ExpiresAt.Add(time.Minute))
			if err != nil {
				t.Fatalf("post-expiry replay of pre-expiry succeeded ack err = %v, want nil", err)
			}
			if replay.ID != wipeEarly.ID || replay.DeviceID != deviceID || replay.Status != "succeeded" {
				t.Fatalf("post-expiry replay = %+v, want id=%q device=%q status=succeeded", replay, wipeEarly.ID, deviceID)
			}
			var replayFinished *time.Time
			if err := pMig.pool.QueryRow(ctx, "SELECT finished_at FROM command WHERE id = $1", wipeEarly.ID).Scan(&replayFinished); err != nil {
				t.Fatal(err)
			}
			if replayFinished == nil || earlyFinished == nil || !replayFinished.Equal(*earlyFinished) {
				t.Fatalf("finished_at changed on post-expiry replay: before=%v after=%v", earlyFinished, replayFinished)
			}
		})

		t.Run("a bad result is refused", func(t *testing.T) {
			if _, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, second, "maybe", "", now); !errors.Is(err, ErrCommandResult) {
				t.Fatalf("err = %v, want ErrCommandResult", err)
			}
		})

		t.Run("reason is stored only for failed results and trimmed while expiry remains fail-closed", func(t *testing.T) {
			succWithReason := dispatch(fmt.Sprintf("loop-succ-reason-%d", suffix))
			failBlankReason := dispatch(fmt.Sprintf("loop-fail-blank-%d", suffix))
			failPaddedReason := dispatch(fmt.Sprintf("loop-fail-pad-%d", suffix))
			expiredWithReason := dispatch(fmt.Sprintf("loop-exp-reason-%d", suffix))
			if _, err := pApp.ClaimCommands(ctx, tenantA, deviceID, 10, now); err != nil {
				t.Fatalf("claim: %v", err)
			}

			// Bug #2 regression: succeeded with non-empty reason must NOT trip command_failure_reason_check.
			got, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, succWithReason, "succeeded", "completed ok", now)
			if err != nil {
				t.Fatalf("succeeded ack with reason err = %v, want nil", err)
			}
			if got.Status != "succeeded" {
				t.Fatalf("status = %q, want succeeded", got.Status)
			}
			var dbStatus string
			var dbReason *string
			if err := pMig.pool.QueryRow(ctx, "SELECT status, failure_reason FROM command WHERE id = $1", succWithReason).Scan(&dbStatus, &dbReason); err != nil {
				t.Fatal(err)
			}
			if dbStatus != "succeeded" || dbReason != nil {
				t.Fatalf("succeeded row = (status=%q, failure_reason=%v), want (succeeded, nil)", dbStatus, dbReason)
			}

			// Whitespace-only reason on failed must normalize to NULL instead of tripping btrim check.
			if _, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, failBlankReason, "failed", "   \t  ", now); err != nil {
				t.Fatalf("failed ack with blank reason err = %v, want nil", err)
			}
			if err := pMig.pool.QueryRow(ctx, "SELECT status, failure_reason FROM command WHERE id = $1", failBlankReason).Scan(&dbStatus, &dbReason); err != nil {
				t.Fatal(err)
			}
			if dbStatus != "failed" || dbReason != nil {
				t.Fatalf("failed blank-reason row = (status=%q, failure_reason=%v), want (failed, nil)", dbStatus, dbReason)
			}

			// Non-empty reason on failed is stored trimmed.
			if _, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, failPaddedReason, "failed", "  policy blocked  ", now); err != nil {
				t.Fatalf("failed ack with reason err = %v, want nil", err)
			}
			if err := pMig.pool.QueryRow(ctx, "SELECT status, failure_reason FROM command WHERE id = $1", failPaddedReason).Scan(&dbStatus, &dbReason); err != nil {
				t.Fatal(err)
			}
			if dbStatus != "failed" || dbReason == nil || *dbReason != "policy blocked" {
				t.Fatalf("failed row = (status=%q, failure_reason=%v), want (failed, \"policy blocked\")", dbStatus, dbReason)
			}

			// Past-expiry sent command with succeeded + reason must still fail closed with ErrCommandConflict.
			if _, err := pMig.pool.Exec(ctx, "UPDATE command SET created_at = $2, expires_at = $3 WHERE id = $1",
				expiredWithReason, now.Add(-10*time.Minute), now.Add(-time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := pApp.AcknowledgeCommand(ctx, tenantA, deviceID, expiredWithReason, "succeeded", "late note", now); !errors.Is(err, ErrCommandConflict) {
				t.Fatalf("expired succeeded+reason err = %v, want ErrCommandConflict", err)
			}
		})
	})

	t.Run("a claim whose lease runs out is redelivered", func(t *testing.T) {
		id := dispatch(fmt.Sprintf("loop-lease-%d", suffix))
		first, err := pApp.ClaimCommands(ctx, tenantA, deviceID, 10, now)
		if err != nil {
			t.Fatalf("first claim: %v", err)
		}
		var claimed bool
		for _, c := range first {
			if c.ID == id {
				claimed = true
			}
		}
		if !claimed {
			t.Fatal("the command was not claimed at all")
		}
		// Inside the lease it must stay reserved, so a live agent is never handed it twice.
		if again, err := pApp.ClaimCommands(ctx, tenantA, deviceID, 10, now.Add(time.Minute)); err != nil || len(again) != 0 {
			t.Fatalf("re-claim inside the lease returned %d commands (err %v)", len(again), err)
		}
		// Past the lease the agent is presumed dead, so the work comes back.
		later := now.Add(ClaimLease + time.Minute)
		redelivered, err := pApp.ClaimCommands(ctx, tenantA, deviceID, 10, later)
		if err != nil {
			t.Fatalf("claim after lease: %v", err)
		}
		var found bool
		for _, c := range redelivered {
			if c.ID == id {
				found = true
			}
		}
		if !found {
			t.Fatal("a command whose lease expired was not redelivered (delivery is not at-least-once)")
		}
	})

	t.Run("an expired command is never handed out", func(t *testing.T) {
		id := dispatch(fmt.Sprintf("loop-exp-%d", suffix))
		if _, err := pMig.pool.Exec(ctx, "UPDATE command SET created_at = now() - interval '10 minutes', expires_at = now() - interval '5 minutes' WHERE id = $1", id); err != nil {
			t.Fatal(err)
		}
		cmds, err := pApp.ClaimCommands(ctx, tenantA, deviceID, 10, now)
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		for _, c := range cmds {
			if c.ID == id {
				t.Fatal("an expired command was delivered")
			}
		}
	})

	t.Run("another tenant cannot claim or acknowledge this device's work", func(t *testing.T) {
		if cmds, err := pApp.ClaimCommands(ctx, tenantB, deviceID, 10, now); err != nil || len(cmds) != 0 {
			t.Fatalf("tenant B claimed %d commands (err %v)", len(cmds), err)
		}
		id := dispatch(fmt.Sprintf("loop-x-%d", suffix))
		if _, err := pApp.AcknowledgeCommand(ctx, tenantB, deviceID, id, "succeeded", "", now); !errors.Is(err, ErrCommandNotFound) {
			t.Fatalf("tenant B ack err = %v, want ErrCommandNotFound", err)
		}
	})

	t.Run("the credential still authenticates the device", func(t *testing.T) {
		d, err := pApp.AuthenticateDevice(ctx, credential, now)
		if err != nil || d.DeviceID != deviceID {
			t.Fatalf("authenticate: %+v, %v", d, err)
		}
	})
	t.Run("hardware facts land at enrollment and refresh via heartbeat", func(t *testing.T) {
		d, err := pApp.GetDevice(ctx, tenantA, deviceID)
		if err != nil {
			t.Fatalf("get device: %v", err)
		}
		if d.Manufacturer == nil || *d.Manufacturer != "Zebra Technologies" {
			t.Fatalf("manufacturer = %v, want Zebra Technologies", d.Manufacturer)
		}
		if d.OsVersion == nil || *d.OsVersion != "13" || d.SdkInt == nil || *d.SdkInt != 33 {
			t.Fatalf("os facts = %v/%v, want 13/33", d.OsVersion, d.SdkInt)
		}
		if d.SecurityPatch != nil || d.BatteryCycleCount != nil {
			t.Fatalf("unreported hardware facts must stay nil, got %v/%v", d.SecurityPatch, d.BatteryCycleCount)
		}
		os, patch, cycles := "14", "2026-10-01", 412
		if err := pApp.RecordHeartbeat(ctx, tenantA, deviceID, Heartbeat{
			BatteryPercent: func() *int { v := 61; return &v }(),
			OsVersion:      &os, SecurityPatch: &patch, BatteryCycleCount: &cycles,
		}, now); err != nil {
			t.Fatalf("heartbeat: %v (a missing UPDATE grant on the hardware columns fails here)", err)
		}
		d2, err := pApp.GetDevice(ctx, tenantA, deviceID)
		if err != nil {
			t.Fatalf("get device after heartbeat: %v", err)
		}
		if d2.OsVersion == nil || *d2.OsVersion != "14" {
			t.Fatalf("os_version after heartbeat = %v, want 14 (OTA refresh)", d2.OsVersion)
		}
		if d2.SecurityPatch == nil || *d2.SecurityPatch != "2026-10-01" || d2.BatteryCycleCount == nil || *d2.BatteryCycleCount != 412 {
			t.Fatalf("hardware refresh = %v/%v, want 2026-10-01/412", d2.SecurityPatch, d2.BatteryCycleCount)
		}
		// An older agent that reports nothing must not erase the last known values.
		if err := pApp.RecordHeartbeat(ctx, tenantA, deviceID, Heartbeat{}, now); err != nil {
			t.Fatalf("bare heartbeat: %v", err)
		}
		d3, err := pApp.GetDevice(ctx, tenantA, deviceID)
		if err != nil {
			t.Fatalf("get device after bare heartbeat: %v", err)
		}
		if d3.OsVersion == nil || *d3.OsVersion != "14" || d3.BatteryCycleCount == nil || *d3.BatteryCycleCount != 412 {
			t.Fatalf("bare heartbeat erased hardware facts: %v/%v", d3.OsVersion, d3.BatteryCycleCount)
		}
	})

	t.Run("ClaimCommands preserves chronological created_at order even against heap order", func(t *testing.T) {
		// Drain any prior queued command on this test device so only this sequence is claimed.
		if _, err := pApp.ClaimCommands(ctx, tenantA, deviceID, 50, now); err != nil {
			t.Fatalf("drain: %v", err)
		}
		// Insert newest first so physical heap order differs from created_at order.
		cReboot, _, err := pApp.DispatchCommand(ctx, tenantA, deviceID, CommandReboot, CommandInput{}, fmt.Sprintf("fifo-3-%d", suffix), actor, now.Add(3*time.Second))
		if err != nil {
			t.Fatalf("dispatch reboot: %v", err)
		}
		cZva, _, err := pApp.DispatchCommand(ctx, tenantA, deviceID, CommandClearAppData, CommandInput{Package: "com.zebra.zvahelper"}, fmt.Sprintf("fifo-2-%d", suffix), actor, now.Add(2*time.Second))
		if err != nil {
			t.Fatalf("dispatch zvahelper: %v", err)
		}
		cDw, _, err := pApp.DispatchCommand(ctx, tenantA, deviceID, CommandClearAppData, CommandInput{Package: "com.symbol.datawedge"}, fmt.Sprintf("fifo-1-%d", suffix), actor, now.Add(1*time.Second))
		if err != nil {
			t.Fatalf("dispatch datawedge: %v", err)
		}
		cmds, err := pApp.ClaimCommands(ctx, tenantA, deviceID, 10, now.Add(4*time.Second))
		if err != nil {
			t.Fatalf("claim fifo: %v", err)
		}
		if len(cmds) != 3 {
			t.Fatalf("claimed %d commands, want 3", len(cmds))
		}
		got := []string{cmds[0].ID, cmds[1].ID, cmds[2].ID}
		want := []string{cDw.ID, cZva.ID, cReboot.ID}
		if got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
			t.Fatalf("ClaimCommands order = %v, want %v (clear datawedge -> clear zvahelper -> reboot)", got, want)
		}
	})
}
