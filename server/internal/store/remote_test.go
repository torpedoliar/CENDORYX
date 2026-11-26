package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestRemoteSessionStorePG(t *testing.T) {
	appURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if appURL == "" || migURL == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pApp, err := Open(ctx, appURL)
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migURL)
	if err != nil {
		t.Fatalf("open mig: %v", err)
	}
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const tenantB = "00000000-0000-0000-0000-000000000012"
	const deviceA = "00000000-0000-0000-0000-000000000100"
	now := time.Now().UTC()
	actor := AuditActor{Kind: "admin", Identifier: fmt.Sprintf("remote-test-%d@example.com", now.UnixNano())}

	var cmdID, sessID string
	t.Cleanup(func() {
		bg := context.Background()
		if sessID != "" {
			_, _ = pMig.pool.Exec(bg, "DELETE FROM remote_session WHERE id = $1::uuid", sessID)
		}
		if cmdID != "" {
			_, _ = pMig.pool.Exec(bg, "DELETE FROM command WHERE id = $1::uuid", cmdID)
		}
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
	})

	sess, cmd, err := pApp.CreateRemoteSession(ctx, tenantA, deviceA, 300, actor, now)
	if err != nil {
		t.Fatalf("CreateRemoteSession: %v", err)
	}
	sessID, cmdID = sess.ID, cmd.ID
	if sess.Status != RemoteStatusPending || cmd.Type != CommandRemoteSession {
		t.Fatalf("got sess=%+v cmd=%+v", sess, cmd)
	}

	// Cross-tenant isolation hides the session.
	if _, err := pApp.GetRemoteSession(ctx, tenantB, sessID); !errors.Is(err, ErrRemoteSessionNotFound) {
		t.Fatalf("cross-tenant GetRemoteSession = %v, want ErrRemoteSessionNotFound", err)
	}

	if err := pApp.MarkRemoteSessionActive(ctx, tenantA, sessID, "h264", now.Add(time.Second)); err != nil {
		t.Fatalf("MarkRemoteSessionActive: %v", err)
	}
	got, err := pApp.GetRemoteSession(ctx, tenantA, sessID)
	if err != nil || got.Status != RemoteStatusActive || got.Codec != "h264" || got.ConnectedAt == nil {
		t.Fatalf("active session = %+v, err=%v", got, err)
	}

	// FinishRemoteSession writes device.remote.stop once even if called twice.
	firstStop, err := pApp.FinishRemoteSession(ctx, tenantA, sessID, "viewer_closed", actor, now.Add(5*time.Second))
	if err != nil || !firstStop {
		t.Fatalf("first FinishRemoteSession = (%v, %v), want (true, nil)", firstStop, err)
	}
	secondStop, err := pApp.FinishRemoteSession(ctx, tenantA, sessID, "agent_closed", actor, now.Add(6*time.Second))
	if err != nil || secondStop {
		t.Fatalf("second FinishRemoteSession = (%v, %v), want (false, nil)", secondStop, err)
	}

	var starts, stops int
	if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM audit_event WHERE actor_identifier = $1 AND action = 'device.remote.start'", actor.Identifier).Scan(&starts); err != nil || starts != 1 {
		t.Fatalf("starts audit = %d (err %v), want 1", starts, err)
	}
	if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM audit_event WHERE actor_identifier = $1 AND action = 'device.remote.stop'", actor.Identifier).Scan(&stops); err != nil || stops != 1 {
		t.Fatalf("stops audit = %d (err %v), want 1", stops, err)
	}
}

func TestHeartbeatControlAvailablePG(t *testing.T) {
	appURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if appURL == "" || migURL == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pApp, err := Open(ctx, appURL)
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migURL)
	if err != nil {
		t.Fatalf("open mig: %v", err)
	}
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const deviceA = "00000000-0000-0000-0000-000000000100"
	now := time.Now().UTC()
	t.Cleanup(func() {
		_, _ = pMig.pool.Exec(context.Background(), "UPDATE device SET control_available = false WHERE id = $1::uuid", deviceA)
	})

	ctrlTrue, ctrlFalse := true, false
	if err := pApp.RecordHeartbeat(ctx, tenantA, deviceA, Heartbeat{ControlAvailable: &ctrlTrue}, now); err != nil {
		t.Fatalf("RecordHeartbeat(true): %v", err)
	}
	d, err := pApp.GetDevice(ctx, tenantA, deviceA)
	if err != nil || !d.ControlAvailable {
		t.Fatalf("GetDevice after true = %v (err=%v), want ControlAvailable=true", d.ControlAvailable, err)
	}
	// Omitting ControlAvailable keeps last reported value.
	if err := pApp.RecordHeartbeat(ctx, tenantA, deviceA, Heartbeat{}, now.Add(time.Second)); err != nil {
		t.Fatalf("RecordHeartbeat(nil): %v", err)
	}
	page, err := pApp.ListDevices(ctx, tenantA, Filter{}, 50, "")
	if err != nil {
		t.Fatalf("ListDevices: %v", err)
	}
	found := false
	for _, item := range page.Devices {
		if item.ID == deviceA {
			found = true
			if !item.ControlAvailable {
				t.Fatalf("ListDevices item ControlAvailable = false, want true")
			}
		}
	}
	if !found {
		t.Fatalf("deviceA not in ListDevices")
	}

	if err := pApp.RecordHeartbeat(ctx, tenantA, deviceA, Heartbeat{ControlAvailable: &ctrlFalse}, now.Add(2*time.Second)); err != nil {
		t.Fatalf("RecordHeartbeat(false): %v", err)
	}
	d, err = pApp.GetDevice(ctx, tenantA, deviceA)
	if err != nil || d.ControlAvailable {
		t.Fatalf("GetDevice after false = %v (err=%v), want ControlAvailable=false", d.ControlAvailable, err)
	}
}
