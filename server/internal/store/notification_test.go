package store

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Alert notifications (ADR 0010): a raised alert enqueues one row per configured channel in
// the same transaction; the worker leases rows with retries and gives up after the attempt
// cap; the retention sweep removes finished history. RLS keeps tenants apart and a channel
// that was never configured enqueues nothing.
func TestAlertNotificationLifecycle(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	var siteID, groupID, deviceID string
	bg := context.Background()
	if err := pMig.pool.QueryRow(bg, `INSERT INTO site (id, tenant_id, name, time_zone)
		VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`,
		tenantA, fmt.Sprintf("Notify site %d", suffix)).Scan(&siteID); err != nil {
		t.Fatalf("site: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
		VALUES (gen_random_uuid(), $1, $2, $3, 'shared_login') RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("Notify group %d", suffix)).Scan(&groupID); err != nil {
		t.Fatalf("group: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number)
		VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4) RETURNING id::text`,
		tenantA, siteID, groupID, fmt.Sprintf("NOTIFYDEV-%d", suffix)).Scan(&deviceID); err != nil {
		t.Fatalf("device: %v", err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM alert_notification WHERE tenant_id = $1 AND destination IN ('ops@example.test','-1001')", tenantA)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM alert WHERE device_id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_event WHERE device_id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = $1", deviceID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1", groupID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1", siteID)
	}()
	ev := func(seq int64, id, payload string, at time.Time) AgentEvent {
		return AgentEvent{ClientEventID: id, Kind: "shift_login", Sequence: seq,
			Payload: json.RawMessage(payload), OccurredAt: at}
	}
	// One refused login with both channels configured: an alert plus two notifications.
	pApp.SetAlertDelivery(AlertDelivery{EmailTransport: true, TelegramTransport: true})
	defer ownRecipients(t, pMig, tenantA, "ops@example.test", "-1001")()
	results, _, err := pApp.UploadEvents(ctx, tenantA, deviceID, []AgentEvent{
		ev(1, "aaaaaaaa-1111-4111-8111-111111111111", `{"operator":"NOBODY-1"}`, now),
	}, now)
	if err != nil || results[0].Disposition != EventRejected {
		t.Fatalf("refused login: %+v err=%v", results, err)
	}
	// clock is the worker's "now": retries wait out a backoff, so the test walks time forward.
	clock := time.Now().UTC()
	rows := func() []AlertNotification {
		t.Helper()
		claimed, err := pApp.ClaimAlertNotifications(ctx, tenantA, clock, 10)
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		return claimed
	}
	claimed := rows()
	if len(claimed) != 2 {
		t.Fatalf("claimed %d notifications, want 2 (email+telegram)", len(claimed))
	}
	channels := map[string]string{}
	for _, n := range claimed {
		channels[n.Channel] = n.Destination
		if n.Attempts != 1 {
			t.Fatalf("claim must bump attempts: %+v", n)
		}
		if !strings.Contains(n.Subject, "Login operator ditolak") || !strings.Contains(n.Body, "NOBODY-1") {
			t.Fatalf("notification content = %q / %q", n.Subject, n.Body)
		}
	}
	if channels["email"] != "ops@example.test" || channels["telegram"] != "-1001" {
		t.Fatalf("destinations = %+v", channels)
	}

	// Deliver one; the other fails once and returns to the queue (attempts 1 < 5).
	byChannel := map[string]AlertNotification{}
	for _, n := range claimed {
		byChannel[n.Channel] = n
	}
	if err := pApp.FinishAlertNotification(ctx, tenantA, byChannel["email"].ID, true, "", time.Now().UTC()); err != nil {
		t.Fatalf("finish sent: %v", err)
	}
	if err := pApp.FinishAlertNotification(ctx, tenantA, byChannel["telegram"].ID, false, "HTTP 500", clock); err != nil {
		t.Fatalf("finish retry: %v", err)
	}
	// The failed row backs off: not claimable now, claimable once the first delay (1 min)
	// has passed.
	if early := rows(); len(early) != 0 {
		t.Fatalf("a failed row was retried before its backoff: %+v", early)
	}
	var waitUntil time.Time
	if err := pMig.pool.QueryRow(bg, `SELECT locked_until FROM alert_notification WHERE id = $1::uuid`, byChannel["telegram"].ID).Scan(&waitUntil); err != nil {
		t.Fatalf("read backoff: %v", err)
	}
	if d := waitUntil.Sub(clock); d < 59*time.Second || d > 61*time.Second {
		t.Fatalf("first backoff = %v, want 1m", d)
	}
	var status string
	var sentAt *time.Time
	if err := pMig.pool.QueryRow(bg, `SELECT status, sent_at FROM alert_notification WHERE id = $1::uuid`, byChannel["email"].ID).Scan(&status, &sentAt); err != nil {
		t.Fatalf("read sent row: %v", err)
	}
	if status != "sent" || sentAt == nil {
		t.Fatalf("sent row = %q sent_at=%v", status, sentAt)
	}

	// Retry until the attempt cap: each claim + failure walks attempts to 5, then failed.
	var span time.Duration
	for i := 0; i < NotificationMaxAttempts-1; i++ {
		// Jump past whatever backoff the last failure set (it doubles, capped at 1h).
		var next time.Time
		if err := pMig.pool.QueryRow(bg, `SELECT locked_until FROM alert_notification WHERE id = $1::uuid`, byChannel["telegram"].ID).Scan(&next); err != nil {
			t.Fatalf("read backoff %d: %v", i, err)
		}
		span += next.Sub(clock)
		clock = next.Add(time.Second)
		retry := rows()
		if len(retry) != 1 || retry[0].Channel != "telegram" {
			t.Fatalf("retry claim %d = %+v", i, retry)
		}
		if err := pApp.FinishAlertNotification(ctx, tenantA, retry[0].ID, false, "HTTP 500", clock); err != nil {
			t.Fatalf("retry finish: %v", err)
		}
	}
	// 1+2+4+8+16+32+60 minutes: an outage of about two hours still gets a delivery attempt.
	if span < 2*time.Hour || span > 2*time.Hour+5*time.Minute {
		t.Fatalf("retries spanned %v, want about 2h3m", span)
	}
	if err := pMig.pool.QueryRow(bg, `SELECT status FROM alert_notification WHERE id = $1::uuid`, byChannel["telegram"].ID).Scan(&status); err != nil {
		t.Fatalf("read failed row: %v", err)
	}
	if status != "failed" {
		t.Fatalf("telegram row after the cap = %q, want failed", status)
	}
	if retry := rows(); len(retry) != 0 {
		t.Fatalf("a failed row must leave the queue: %+v", retry)
	}

	// RLS: another tenant claims nothing.
	if other, err := pApp.ClaimAlertNotifications(ctx, tenantB, time.Now().UTC(), 10); err != nil || len(other) != 0 {
		t.Fatalf("tenant isolation: %+v err=%v", other, err)
	}

	// No channel configured -> a raised alert enqueues nothing (the alert itself still lands).
	pApp.SetAlertDelivery(AlertDelivery{})
	var device2 string
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number)
		VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4) RETURNING id::text`,
		tenantA, siteID, groupID, fmt.Sprintf("NOTIFYDEV2-%d", suffix)).Scan(&device2); err != nil {
		t.Fatalf("device 2: %v", err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM alert WHERE device_id = $1", device2)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_event WHERE device_id = $1", device2)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = $1", device2)
	}()
	if _, _, err := pApp.UploadEvents(ctx, tenantA, device2, []AgentEvent{
		ev(1, "bbbbbbbb-1111-4111-8111-111111111111", `{"operator":"NOBODY-2"}`, now),
	}, now); err != nil {
		t.Fatalf("second refused login: %v", err)
	}
	var alerts, notifications int
	if err := pMig.pool.QueryRow(bg, `SELECT count(*) FROM alert WHERE device_id = $1::uuid`, device2).Scan(&alerts); err != nil {
		t.Fatalf("count alerts: %v", err)
	}
	if alerts != 1 {
		t.Fatalf("alerts for device2 = %d, want 1", alerts)
	}
	if err := pMig.pool.QueryRow(bg, `SELECT count(*) FROM alert_notification n JOIN alert a ON a.id = n.alert_id WHERE a.device_id = $1::uuid`, device2).Scan(&notifications); err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if notifications != 0 {
		t.Fatalf("unconfigured channels enqueued %d rows", notifications)
	}

	// Retention: a finished row older than the window is swept; a fresh one survives.
	var oldID string
	if err := pMig.pool.QueryRow(bg, `INSERT INTO alert_notification (id, tenant_id, alert_id, channel, destination, subject, body, status, attempts, created_at, sent_at)
		SELECT gen_random_uuid(), $1, a.id, 'email', 'ops@example.test', 's', 'b', 'sent', 1, now() - interval '100 days', now() - interval '100 days'
		  FROM alert a WHERE a.device_id = $2::uuid LIMIT 1 RETURNING id::text`,
		tenantA, deviceID).Scan(&oldID); err != nil {
		t.Fatalf("insert old row: %v", err)
	}
	n, err := pApp.SweepAlertNotifications(ctx, tenantA, time.Now().UTC().Add(-90*24*time.Hour), 1000)
	if err != nil || n < 1 {
		t.Fatalf("sweep = %d err=%v", n, err)
	}
	var gone bool
	if err := pMig.pool.QueryRow(bg, `SELECT NOT EXISTS (SELECT 1 FROM alert_notification WHERE id = $1::uuid)`, oldID).Scan(&gone); err != nil || !gone {
		t.Fatalf("old row survived: gone=%v err=%v", gone, err)
	}
	if err := pMig.pool.QueryRow(bg, `SELECT EXISTS (SELECT 1 FROM alert_notification WHERE id = $1::uuid)`, byChannel["email"].ID).Scan(&gone); err != nil || !gone {
		t.Fatalf("fresh sent row was swept: exists=%v err=%v", gone, err)
	}
}
