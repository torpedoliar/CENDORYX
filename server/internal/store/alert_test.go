package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// The alert lifecycle against the real database. Reads and the acknowledge run as the
// least-privilege role, so a missing SELECT or UPDATE grant fails here rather than in
// production; the throwaway rows are inserted by a migrator connection.
func TestAlertLifecycleAndIsolation(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	const alertID = "00000000-0000-0000-0000-0000000002ff"

	cleanup := func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM alert WHERE id = $1", alertID)
	}
	cleanup()
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO alert (id, tenant_id, type, severity, status, summary)
		VALUES ($1, $2, 'offline', 'critical', 'open', 'probe alert')`, alertID, tenantA); err != nil {
		t.Fatalf("insert probe alert: %v", err)
	}
	defer cleanup()

	page, err := pApp.ListAlerts(ctx, tenantA, AlertFilter{Status: "open"}, 10, "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	found := false
	for _, a := range page.Alerts {
		if a.ID == alertID {
			found = true
			if a.Status != "open" || a.DeviceID != nil {
				t.Fatalf("unexpected probe alert state: %+v", a)
			}
		}
	}
	if !found {
		t.Fatal("probe alert not returned by the app role (check the seed and the SELECT grant)")
	}

	const adminID = "00000000-0000-0000-0000-0000000000a1"
	actor := AuditActor{Kind: "admin", Identifier: fmt.Sprintf("reviewer-%d@example.com", time.Now().UnixNano()), ID: adminID}
	auditCount := func() int {
		var n int
		if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM audit_event WHERE action = 'alert.acknowledge' AND actor_identifier = $1", actor.Identifier).Scan(&n); err != nil {
			t.Fatalf("count audit: %v", err)
		}
		return n
	}
	acked, err := pApp.AcknowledgeAlert(ctx, tenantA, alertID, time.Now().UTC(), actor)
	if err != nil || acked.Status != "acknowledged" || acked.AcknowledgedAt == nil {
		t.Fatalf("ack: %+v, %v (a missing UPDATE grant fails here)", acked, err)
	}
	if got := auditCount(); got != 1 {
		t.Fatalf("audit rows after first ack = %d, want 1 (a missing INSERT grant fails here)", got)
	}
	var detailAlertID, detailActorID string
	if err := pMig.pool.QueryRow(ctx, "SELECT details->>'alert_id', details->>'actor_id' FROM audit_event WHERE action = 'alert.acknowledge' AND actor_identifier = $1", actor.Identifier).Scan(&detailAlertID, &detailActorID); err != nil {
		t.Fatalf("read audit details: %v", err)
	}
	if detailAlertID != alertID {
		t.Fatalf("audit details alert_id = %q, want %q", detailAlertID, alertID)
	}
	// The actor is pinned to the immutable id, so a later email change cannot rewrite history.
	if detailActorID != adminID {
		t.Fatalf("audit details actor_id = %q, want %q", detailActorID, adminID)
	}
	again, err := pApp.AcknowledgeAlert(ctx, tenantA, alertID, time.Now().UTC(), actor)
	if err != nil || again.Status != "acknowledged" {
		t.Fatalf("idempotent re-ack: %+v, %v", again, err)
	}
	if got := auditCount(); got != 1 {
		t.Fatalf("audit rows after idempotent re-ack = %d, want still 1 (no duplicate trace)", got)
	}
	// Append-only: reading is now allowed (RLS-scoped, ADR 0026), but rewriting history is not.
	if _, err := pApp.pool.Exec(ctx, "UPDATE audit_event SET action = action"); err == nil {
		t.Fatal("the runtime role can update audit_event; append-only requires UPDATE to be denied")
	}
	if _, err := pApp.pool.Exec(ctx, "DELETE FROM audit_event"); err == nil {
		t.Fatal("the runtime role can delete audit_event; append-only requires DELETE to be denied")
	}
	_, _ = pMig.pool.Exec(ctx, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)

	other, err := pApp.ListAlerts(ctx, tenantB, AlertFilter{}, 10, "")
	if err != nil {
		t.Fatalf("tenant B list: %v", err)
	}
	for _, a := range other.Alerts {
		if a.TenantID == tenantA {
			t.Fatalf("tenant B saw tenant A alert: %+v", a)
		}
	}

	if _, err := pApp.GetAlert(ctx, tenantA, "00000000-0000-0000-0000-0000000002ee"); !errors.Is(err, ErrAlertNotFound) {
		t.Fatalf("unknown alert err = %v, want ErrAlertNotFound", err)
	}
	if _, err := pApp.AcknowledgeAlert(ctx, "short", alertID, time.Now(), actor); !errors.Is(err, ErrInvalidTenant) {
		t.Fatalf("malformed tenant err = %v", err)
	}
}

func TestAcknowledgeResolvedAlertIsAnError(t *testing.T) {
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pApp, _ := Open(ctx, url)
	defer pApp.Close()
	pMig, _ := Open(ctx, migrator)
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const resolvedID = "00000000-0000-0000-0000-0000000002fe"
	_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM alert WHERE id = $1", resolvedID)
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO alert (id, tenant_id, type, severity, status, summary, acknowledged_at, resolved_at)
		VALUES ($1, $2, 'offline', 'critical', 'resolved', 'done', now(), now())`, resolvedID, tenantA); err != nil {
		t.Fatalf("insert resolved alert: %v", err)
	}
	defer func() { _, _ = pMig.pool.Exec(context.Background(), "DELETE FROM alert WHERE id = $1", resolvedID) }()

	if _, err := pApp.AcknowledgeAlert(ctx, tenantA, resolvedID, time.Now(), AuditActor{Kind: "admin", Identifier: "reviewer@example.com"}); !errors.Is(err, ErrAlertResolved) {
		t.Fatalf("ack of resolved alert err = %v, want ErrAlertResolved", err)
	}
}

// The lifecycle test above acknowledges a tenant-wide alert (device_id null). This one
// proves the audit row carries the alert's device, exercising the $2::uuid cast with a
// real value — the one branch the first test never touches.
func TestAuditRecordsTheDeviceOfAcknowledgedAlert(t *testing.T) {
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pApp, _ := Open(ctx, url)
	defer pApp.Close()
	pMig, _ := Open(ctx, migrator)
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const device = "00000000-0000-0000-0000-000000000100" // seeded device in tenant A
	const alertID = "00000000-0000-0000-0000-0000000002fd"
	actor := AuditActor{Kind: "admin", Identifier: fmt.Sprintf("device-reviewer-%d@example.com", time.Now().UnixNano())}
	_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM alert WHERE id = $1", alertID)
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO alert (id, tenant_id, device_id, type, severity, status, summary) VALUES ($1,$2,$3,$4,$5,'open',$6)",
		alertID, tenantA, device, "low_battery", "warning", "battery probe"); err != nil {
		t.Fatalf("insert device alert: %v", err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM alert WHERE id = $1", alertID)
	}()

	if _, err := pApp.AcknowledgeAlert(ctx, tenantA, alertID, time.Now().UTC(), actor); err != nil {
		t.Fatalf("ack device alert: %v", err)
	}
	var gotDevice *string
	if err := pMig.pool.QueryRow(ctx, "SELECT device_id::text FROM audit_event WHERE action = 'alert.acknowledge' AND actor_identifier = $1", actor.Identifier).Scan(&gotDevice); err != nil {
		t.Fatalf("read audit device_id: %v", err)
	}
	if gotDevice == nil || *gotDevice != device {
		t.Fatalf("audit device_id = %v, want %q", gotDevice, device)
	}
}
