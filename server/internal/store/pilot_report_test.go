package store

import (
	"context"
	"crypto/rand"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"
)

func testUUID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func TestPilotReportMetricsAndTenantIsolation(t *testing.T) {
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

	partnerID := testUUID(t)
	tenantID := testUUID(t)
	otherTenant := testUUID(t)
	siteID := testUUID(t)
	groupID := testUUID(t)
	devOnline := testUUID(t)
	devOffline := testUUID(t)
	devRetired := testUUID(t)
	opID := testUUID(t)
	now := time.Date(2026, 11, 26, 5, 0, 0, 0, time.UTC)

	if _, err := pMig.pool.Exec(ctx, "INSERT INTO partner (id, name) VALUES ($1, $2)", partnerID, "Pilot Partner "+partnerID[:8]); err != nil {
		t.Fatalf("partner: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO tenant (id, partner_id, name) VALUES ($1, $2, $3), ($4, $2, $5)",
		tenantID, partnerID, "Pilot Tenant "+tenantID[:8], otherTenant, "Other Tenant "+otherTenant[:8]); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO site (id, tenant_id, name, time_zone) VALUES ($1, $2, 'Site 1', 'Asia/Jakarta')", siteID, tenantID); err != nil {
		t.Fatalf("site: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES ($1, $2, $3, 'Group 1', 'shared_login')", groupID, tenantID, siteID); err != nil {
		t.Fatalf("group: %v", err)
	}
	// 2 active devices (1 online within 20m, 1 offline 25m ago) + 1 retired device (excluded from fleet online%).
	enrolledAt := now.Add(-2 * time.Hour)
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, enrolled_at, last_seen_at, retired_at) VALUES
		($1, $2, $3, $4, 'android', $5, $12, $6, NULL),
		($7, $2, $3, $4, 'android', $8, $12, $9, NULL),
		($10, $2, $3, $4, 'android', $11, $12, $6, $6)`,
		devOnline, tenantID, siteID, groupID, "ON-"+devOnline[:8], now.Add(-1*time.Minute),
		devOffline, "OFF-"+devOffline[:8], now.Add(-25*time.Minute),
		devRetired, "RET-"+devRetired[:8], enrolledAt); err != nil {
		t.Fatalf("devices: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO operator (id, tenant_id, site_id, employee_id, name) VALUES ($1, $2, $3, $4, 'Pilot Op')",
		opID, tenantID, siteID, "EMP-"+opID[:8]); err != nil {
		t.Fatalf("operator: %v", err)
	}
	// Commands: 20 rows whose durations are 1s..20s -> p95 of 1..20 (continuous) = 19.05s.
	for i := 1; i <= 20; i++ {
		cCreated := now.Add(-2 * time.Hour).Add(time.Duration(i) * time.Second)
		cFinished := cCreated.Add(time.Duration(i) * time.Second)
		if _, err := pMig.pool.Exec(ctx, `INSERT INTO command (id, tenant_id, device_id, idempotency_key, command_type, status, created_at, sent_at, acknowledged_at, finished_at, expires_at, created_by_type, created_by_identifier)
			VALUES ($1, $2, $3, $4, 'ring', 'succeeded', $5, $5, $6, $6, $7, 'admin', 'owner@example.com')`,
			testUUID(t), tenantID, devOnline, fmt.Sprintf("cmd-%d-%s", i, tenantID[:8]), cCreated, cFinished, cCreated.Add(24*time.Hour)); err != nil {
			t.Fatalf("command %d: %v", i, err)
		}
	}
	// Check-in sessions: 2 shifts (1s and 2s ingest latency -> avg 1.5s, p95 1.95s).
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, ended_at, close_reason, operator_employee_id, operator_name, created_at) VALUES
		($1, $2, $3, $4, $5, $6, $7, $8, 'logout', $9, 'Pilot Op', $10),
		($11, $2, $3, $4, $5, $12, $13, NULL, NULL, $9, 'Pilot Op', $14)`,
		testUUID(t), tenantID, siteID, devOnline, opID, testUUID(t), now.Add(-90*time.Minute), now.Add(-30*time.Minute), "EMP-"+opID[:8], now.Add(-90*time.Minute).Add(1*time.Second),
		testUUID(t), testUUID(t), now.Add(-30*time.Minute), now.Add(-30*time.Minute).Add(2*time.Second)); err != nil {
		t.Fatalf("shift_session: %v", err)
	}
	// Routine audit events do not establish a reset incident or review coverage.
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO audit_event (id, tenant_id, device_id, actor_type, actor_identifier, action, occurred_at) VALUES
		($1, $2, $3, 'admin', 'owner@example.com', 'device.retire', $4),
		($5, $2, $3, 'admin', 'owner@example.com', 'device.reenroll', $4),
		($6, $2, NULL, 'admin', 'owner@example.com', 'policy.publish', $4)`,
		testUUID(t), tenantID, devRetired, now.Add(-time.Hour),
		testUUID(t), testUUID(t)); err != nil {
		t.Fatalf("audit_event: %v", err)
	}
	// Remote sessions: 3 total (2 connected, 1 ended without connecting -> 66.7%).
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO remote_session (id, tenant_id, device_id, started_by_email, status, codec, created_at, connected_at, ended_at) VALUES
		($1, $2, $3, 'owner@example.com', 'ended', 'h264', $4, $5, $6),
		($7, $2, $3, 'owner@example.com', 'ended', 'h264', $4, $5, $6),
		($8, $2, $3, 'owner@example.com', 'ended', 'h264', $4, NULL, $6)`,
		testUUID(t), tenantID, devOnline, now.Add(-20*time.Minute), now.Add(-19*time.Minute), now.Add(-18*time.Minute),
		testUUID(t), testUUID(t)); err != nil {
		t.Fatalf("remote_session: %v", err)
	}
	// Backup run: 1 succeeded run visible across installation.
	backupID := testUUID(t)
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO backup_run (id, trigger, status, started_at, finished_at, file_name)
		VALUES ($1, 'manual', 'succeeded', $2, $2, 'pilot-backup-test.tar.gz')`, backupID, now.Add(-15*time.Minute)); err != nil {
		t.Fatalf("backup_run: %v", err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM backup_run WHERE id = $1", backupID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM remote_session WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM audit_event WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM shift_session WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM command WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM operator WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM device WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM device_group WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM site WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM tenant WHERE partner_id = $1", partnerID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM partner WHERE id = $1", partnerID)
	}()

	day := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	m, err := pApp.PilotReport(ctx, tenantID, day, day, now)
	if err != nil {
		t.Fatalf("PilotReport: %v", err)
	}
	if m.ActiveDevices != 2 || m.OnlineDevices != 1 || m.OnlinePct == nil || math.Abs(*m.OnlinePct-50.0) > 0.01 {
		t.Fatalf("online mismatch: %+v", m)
	}
	if m.CommandSamples != 20 || m.CommandP95Seconds == nil || math.Abs(*m.CommandP95Seconds-19.05) > 0.05 {
		t.Fatalf("command p95 mismatch: %+v", m)
	}
	if m.CheckinSamples != 2 || m.CheckinAvgSeconds == nil || math.Abs(*m.CheckinAvgSeconds-1.5) > 0.01 {
		t.Fatalf("checkin avg mismatch: %+v", m)
	}
	if m.CheckinP95Seconds == nil || math.Abs(*m.CheckinP95Seconds-1.95) > 0.05 {
		t.Fatalf("checkin p95 mismatch: %+v", m)
	}
	if m.ManualResets != 0 || m.ManualResetStatus != "pending" {
		t.Fatalf("routine audit activity must not count as reset incidents or review: %+v", m)
	}
	actor := AuditActor{Kind: "admin", Identifier: "pilot-review@example.invalid"}
	incident := PilotResetIncident{ID: testUUID(t), DeviceID: devOnline, OccurredAt: now.Add(-time.Minute), Classification: "agent_bug"}
	defer func() {
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM pilot_reset_review WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM pilot_reset_incident WHERE tenant_id = $1", tenantID)
	}()
	verifyReset := func(start time.Time, count, unknown int64, status string) {
		t.Helper()
		report, err := pApp.PilotReport(ctx, tenantID, start, start, now)
		if err != nil || report.ManualResets != count || report.UnclassifiedResets != unknown || report.ManualResetStatus != status {
			t.Fatalf("reset report for %s = %+v, %v; want %d/%d/%s", start.Format(time.DateOnly), report, err, count, unknown, status)
		}
	}
	save := func() {
		t.Helper()
		if _, err := pApp.SavePilotReset(ctx, tenantID, incident, actor, now); err != nil {
			t.Fatal(err)
		}
	}
	review := func(date time.Time) {
		t.Helper()
		if err := pApp.ReviewPilotResets(ctx, tenantID, date, date, actor, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pApp.SavePilotReset(ctx, otherTenant, incident, actor, now); err != ErrDeviceNotFound {
		t.Fatalf("saving incident for another tenant's device = %v, want ErrDeviceNotFound", err)
	}
	save()
	save()
	verifyReset(day, 1, 0, "warn")
	if items, err := pApp.ListPilotResets(ctx, tenantID, day, day); err != nil || len(items) != 1 || items[0].ID != incident.ID {
		t.Fatalf("incident list = %+v, %v", items, err)
	}
	if items, err := pApp.ListPilotResets(ctx, otherTenant, day, day); err != nil || len(items) != 0 {
		t.Fatalf("other tenant incident list = %+v, %v", items, err)
	}
	incident.Classification = "unclassified"
	save()
	review(day)
	verifyReset(day, 0, 1, "pending")
	incident.Classification = "not_agent_bug"
	save()
	verifyReset(day, 0, 0, "pending")
	review(day)
	save() // An identical retry does not invalidate review coverage.
	verifyReset(day, 0, 0, "pass")
	previousDay := day.AddDate(0, 0, -1)
	review(previousDay)
	incident.OccurredAt = day.Add(-8 * time.Hour) // 23:00 on the previous day in Jakarta.
	save()
	verifyReset(day, 0, 0, "pending")
	verifyReset(previousDay, 0, 0, "pending")
	review(day)
	verifyReset(day, 0, 0, "pass")
	if _, err := pMig.pool.Exec(ctx, "UPDATE site SET time_zone = 'UTC' WHERE id = $1", siteID); err != nil {
		t.Fatal(err)
	}
	verifyReset(day, 0, 0, "pending")
	if m.RemoteTotal != 3 || m.RemoteConnected != 2 || m.RemoteSuccessPct == nil || math.Abs(*m.RemoteSuccessPct-66.666) > 0.2 {
		t.Fatalf("remote metrics mismatch: %+v", m)
	}
	// backup_run has no tenant column, so a tenant-scoped report must not read it: the
	// status belongs to the instance admin surface only.
	if strings.Contains(fmt.Sprintf("%+v", m), "backup") {
		t.Fatalf("tenant pilot metrics still carry installation-wide backup state: %+v", m)
	}

	// Empty tenant must stay isolated via RLS and return zero/nil samples cleanly.
	empty, err := pApp.PilotReport(ctx, otherTenant, day, day, now)
	if err != nil {
		t.Fatalf("empty tenant PilotReport: %v", err)
	}
	if empty.ActiveDevices != 0 || empty.OnlinePct != nil || empty.CommandSamples != 0 || empty.CommandP95Seconds != nil || empty.ManualResets != 0 || empty.RemoteTotal != 0 {
		t.Fatalf("RLS leak or bad empty defaults: %+v", empty)
	}
}
