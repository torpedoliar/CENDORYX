package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestNotificationFeed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, _, app, _, pool := openIsolatedLicenseSetDB(t, ctx, "")

	const (
		tenantA = "0a710000-0000-4000-8000-000000000001"
		tenantB = "0b710000-0000-4000-8000-000000000001"
		siteA   = "0a710000-0000-4000-8000-000000000002"
		siteB   = "0b710000-0000-4000-8000-000000000002"
		groupA  = "0a710000-0000-4000-8000-000000000003"
		groupB  = "0b710000-0000-4000-8000-000000000003"
	)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`INSERT INTO partner (id, name) VALUES ('0c710000-0000-4000-8000-000000000001', 'p')`)
	for _, x := range [][3]string{{tenantA, siteA, groupA}, {tenantB, siteB, groupB}} {
		exec(`INSERT INTO tenant (id, partner_id, name) VALUES ($1, '0c710000-0000-4000-8000-000000000001', 't')`, x[0])
		exec(`INSERT INTO site (id, tenant_id, name, time_zone) VALUES ($1, $2, 'Gudang Utama', 'UTC')`, x[1], x[0])
		exec(`INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES ($1, $2, $3, 'g', 'dedicated')`, x[2], x[0], x[1])
	}
	admin := func(n int, tenant string) NotificationViewer {
		id := fmt.Sprintf("0d710000-0000-4000-8000-%012d", n)
		exec(`INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role)
			VALUES ($1, $2, $3, 'a', 'x', 'x', 'viewer')`, id, tenant, fmt.Sprintf("a%d@example.com", n))
		return NotificationViewer{AdminID: id}
	}
	one, two, foreign := admin(1, tenantA), admin(2, tenantA), admin(3, tenantB)

	now := time.Now().UTC().Truncate(time.Microsecond)
	devices := 0
	// offline registers a handset and raises its offline alert at the given time.
	offline := func(tenant, site, group string, raised time.Time) (device string) {
		t.Helper()
		devices++
		device = fmt.Sprintf("0e710000-0000-4000-8000-%012d", devices)
		exec(`INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, enrolled_at)
			VALUES ($1, $2, $3, $4, 'android', $5, $6)`, device, tenant, site, group, fmt.Sprintf("HP-%d", devices), now.AddDate(0, -1, 0))
		exec(`INSERT INTO alert (id, tenant_id, device_id, type, severity, status, summary, raised_at)
			VALUES (gen_random_uuid(), $1, $2, 'device.offline', 'warning', 'open', 's', $3)`, tenant, device, raised)
		return device
	}
	alert := func(tenant, kind string, raised time.Time) {
		t.Helper()
		exec(`INSERT INTO alert (id, tenant_id, type, severity, status, summary, raised_at)
			VALUES (gen_random_uuid(), $1, $2, 'warning', 'open', 's', $3)`, tenant, kind, raised)
	}
	list := func(tenant string, v NotificationViewer, resolved bool) NotificationFeed {
		t.Helper()
		feed, err := app.ListNotifications(ctx, tenant, v, resolved, now)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		return feed
	}
	find := func(feed NotificationFeed, key string) *NotificationGroup {
		for i := range feed.Groups {
			if feed.Groups[i].Key == key {
				return &feed.Groups[i]
			}
		}
		return nil
	}
	read := func(v NotificationViewer, key string, upTo time.Time) {
		t.Helper()
		if err := app.MarkNotificationsRead(ctx, tenantA, v, []NotificationRead{{Key: key, UpTo: upTo}}, now); err != nil {
			t.Fatalf("read: %v", err)
		}
	}
	key := "device.offline:" + siteA

	var first string
	for i := 0; i < 40; i++ {
		id := offline(tenantA, siteA, groupA, now.Add(-time.Hour))
		if i == 0 {
			first = id
		}
	}
	offline(tenantB, siteB, groupB, now.Add(-time.Hour))

	feed := list(tenantA, one, false)
	g := find(feed, key)
	if len(feed.Groups) != 1 || g == nil || g.Count != 40 || !g.Unread || feed.Unread != 1 || feed.Truncated {
		t.Fatalf("40 offline handsets at one site: feed = %+v", feed)
	}
	if g.Category != "device" || g.Severity != "warning" || g.SiteName == nil || *g.SiteName != "Gudang Utama" || g.Subject != nil {
		t.Fatalf("group = %+v", g)
	}

	// Read state belongs to one admin, and another tenant cannot touch it.
	read(one, key, g.LatestAt)
	if find(list(tenantA, one, false), key).Unread || !find(list(tenantA, two, false), key).Unread {
		t.Fatal("read by one admin must not be read by another")
	}
	if err := app.MarkNotificationsRead(ctx, tenantB, foreign, []NotificationRead{{Key: key, UpTo: now}}, now); err != nil {
		t.Fatal(err)
	}
	if find(list(tenantB, foreign, false), key) != nil || !find(list(tenantA, two, false), key).Unread {
		t.Fatal("another tenant saw or marked this tenant's group")
	}

	// A recovered handset leaves it read; a 41st makes it unread again.
	exec(`UPDATE alert SET status = 'resolved', resolved_at = $2, acknowledged_at = $2 WHERE device_id = $1`, first, now.Add(-time.Minute))
	if g = find(list(tenantA, one, false), key); g.Count != 39 || g.Unread {
		t.Fatalf("after a recovery: %+v", g)
	}
	offline(tenantA, siteA, groupA, now.Add(-time.Minute))
	if g = find(list(tenantA, one, false), key); g.Count != 40 || !g.Unread {
		t.Fatalf("after a new handset: %+v", g)
	}

	// A future up_to is cut to the server time; a stored value never goes back.
	stored := func() (at time.Time) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT read_up_to FROM notification_read WHERE admin_user_id = $1 AND group_key = $2`, one.AdminID, key).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	read(one, key, now.Add(24*time.Hour))
	if !stored().Equal(now) {
		t.Fatalf("future up_to stored as %s, want %s", stored(), now)
	}
	read(one, key, now.Add(-24*time.Hour))
	if !stored().Equal(now) {
		t.Fatalf("read_up_to went back to %s", stored())
	}
	read(one, "junk:key", now) // unknown keys are ignored, not stored
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM notification_read`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("stored read rows = %d, %v; want 1", rows, err)
	}

	// Mark all only covers what was shown.
	alert(tenantA, "license.set_conflict", now.Add(-2*time.Minute))
	alert(tenantA, "license.package_expiring", now.Add(-10*time.Second))
	shown := now.Add(-30 * time.Second)
	if err := app.MarkAllNotificationsRead(ctx, tenantA, two, shown, now); err != nil {
		t.Fatal(err)
	}
	feed = list(tenantA, two, false)
	if find(feed, key).Unread || find(feed, "license.set_conflict").Unread || !find(feed, "license.package_expiring").Unread || feed.Unread != 1 {
		t.Fatalf("after mark all up to %s: %+v", shown, feed)
	}
	if c := find(feed, "license.set_conflict"); c.Severity != "critical" || c.Category != "license" || c.SiteID != nil || c.Count != 1 {
		t.Fatalf("license group = %+v", c)
	}

	// Finished events stay for 7 days, and a released handset is named without a link.
	old := offline(tenantA, siteA, groupA, now.AddDate(0, 0, -10))
	exec(`UPDATE alert SET status = 'resolved', resolved_at = $2, acknowledged_at = $2 WHERE device_id = $1`, old, now.AddDate(0, 0, -8))
	exec(`UPDATE device SET retired_at = $2 WHERE id = $1`, first, now)
	feed = list(tenantA, one, true)
	g = find(feed, key)
	if len(feed.Groups) != 1 || g == nil || g.Count != 1 || g.Unread || feed.Unread != 0 || !g.LatestAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("finished within 7 days: %+v", feed)
	}
	if g.Subject == nil || g.Subject.DeviceID != first || g.Subject.Name != "HP-1" || !g.Subject.Retired {
		t.Fatalf("released handset subject = %+v", g.Subject)
	}

	// Server events are for the instance admin, refused enrollments for enrollment.issue.
	alert(tenantA, "backup.failed", now.Add(-time.Minute))
	exec(`INSERT INTO update_run (product, trigger, status, started_at, finished_at) VALUES ('cendoryx', 'manual', 'failed', $1, $1)`, now.Add(-time.Hour))
	const installation = "0f710000-0000-4000-8000-000000000001"
	// The second task names another installation: the approval panel does not list it.
	exec(`INSERT INTO remote_task_execution (task_id, installation_id, action_type, status, expires_at, created_at)
		VALUES (gen_random_uuid(), $3, 'backup_local', 'pending_customer_approval', $1, $2),
		       (gen_random_uuid(), gen_random_uuid(), 'backup_local', 'pending_customer_approval', $1, $2)`,
		now.Add(time.Hour), now.Add(-time.Minute), installation)
	var token string
	if err := pool.QueryRow(ctx, `INSERT INTO enrollment_token (id, tenant_id, group_id, token_hash, expires_at, max_uses, server_address)
		VALUES (gen_random_uuid(), $1, $2, sha256('t'), $3, 1, 'https://x') RETURNING id::text`, tenantA, groupA, now.Add(time.Hour)).Scan(&token); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO enrollment_rejection (id, tenant_id, token_id, category, reason_code, occurred_at, last_seen_at)
		VALUES (gen_random_uuid(), $1, $2, 'token', 'token_expired', $3, $3)`, tenantA, token, now.Add(-time.Minute))
	server := []string{"backup.failed", "update_run", "remote_task_execution"}
	feed = list(tenantA, two, false)
	for _, k := range append(server, "enrollment_rejection") {
		if find(feed, k) != nil {
			t.Errorf("a plain viewer sees %s", k)
		}
	}
	instance, issuer := two, two
	instance.InstanceAdmin, issuer.EnrollmentIssue = true, true
	unidentified := instance
	instance.InstallationID = installation
	if find(list(tenantA, unidentified, false), "remote_task_execution") != nil {
		t.Error("a server without an installation identity shows approval tasks")
	}
	feed = list(tenantA, instance, false)
	for _, k := range server {
		if find(feed, k) == nil {
			t.Errorf("the instance admin does not see %s", k)
		}
	}
	if task := find(feed, "remote_task_execution"); task == nil || task.Count != 1 || task.ExpiresAt == nil || !task.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Errorf("approval task = %+v", task)
	}
	if r := find(list(tenantA, issuer, false), "enrollment_rejection"); r == nil || r.Severity != "info" {
		t.Errorf("refused enrollment = %+v", r)
	}
	foreignIssuer := foreign
	foreignIssuer.EnrollmentIssue = true
	if find(list(tenantB, foreignIssuer, false), "enrollment_rejection") != nil {
		t.Error("another tenant sees the refused enrollment")
	}
	// The server events end: a later successful update, and a decided task.
	exec(`INSERT INTO update_run (product, trigger, status, started_at, finished_at) VALUES ('cendoryx', 'manual', 'succeeded', $1, $1)`, now.Add(-time.Minute))
	exec(`UPDATE remote_task_execution SET status = 'rejected', approval_mode = 'admin', approved_at = $1`, now)
	active, done := list(tenantA, instance, false), list(tenantA, instance, true)
	for _, k := range []string{"update_run", "remote_task_execution"} {
		if find(active, k) != nil || find(done, k) == nil {
			t.Errorf("%s did not move to finished", k)
		}
	}
}
