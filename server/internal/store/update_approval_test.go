package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestUpdateApprovalAndRunColumns(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// Start on the 0.5.0 schema with a finished run, then upgrade.
	_, _, app, _, pool := openIsolatedLicenseSetDB(t, ctx, "0072")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`INSERT INTO update_run (product, trigger, status, from_version, to_version) VALUES ('cendoryx', 'manual', 'succeeded', '0.4.0', '0.5.0')`)
	migration, err := os.ReadFile(filepath.Join("..", "..", "migrations", "0073_update_approval.sql"))
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	exec(string(migration)) // a second run changes nothing
	applyAppRoleSQL(t, ctx, pool)

	runs, err := app.ListUpdateRuns(ctx, 10)
	if err != nil || len(runs) != 1 || runs[0].DataUnchanged || runs[0].Recovered || runs[0].Step != "" || runs[0].ReportAttempts != 0 {
		t.Fatalf("run from 0.5.0 after the upgrade = %+v, %v", runs, err)
	}
	// The insert a 0.5.0 server still sends works on the new schema.
	run, err := app.InsertUpdateRun(ctx, UpdateRun{FromVersion: "0.5.0", ToVersion: "0.6.0", Trigger: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	evidence := UpdateRunEvidence{Step: "migrate", ReasonCode: "migration_failed", Detail: json.RawMessage(`{"sqlstate":"42P01"}`), Recovered: true, DataUnchanged: true}
	if err := app.RecordUpdateRunEvidence(ctx, run.ID, evidence); err != nil {
		t.Fatal(err)
	}
	// A later, poorer report clears nothing.
	if err := app.RecordUpdateRunEvidence(ctx, run.ID, UpdateRunEvidence{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := app.MarkUpdateRunReport(ctx, run.ID, false, now); err != nil {
		t.Fatal(err)
	}
	if err := app.MarkUpdateRunReport(ctx, run.ID, true, now); err != nil {
		t.Fatal(err)
	}
	runs, err = app.ListUpdateRuns(ctx, 1)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	got := runs[0]
	if got.Step != "migrate" || got.ReasonCode != "migration_failed" || !strings.Contains(string(got.Detail), "42P01") ||
		!got.Recovered || !got.DataUnchanged || got.ReportAttempts != 2 || got.ReportSentAt == nil || !got.ReportSentAt.Equal(now) {
		t.Fatalf("run = %+v", got)
	}

	if a, err := app.LatestUpdateApproval(ctx); err != nil || a != nil {
		t.Fatalf("no approval yet: %+v, %v", a, err)
	}
	request := func(by string) UpdateApproval {
		return UpdateApproval{Version: "0.6.0", Source: "server", ReleaseID: "rel-1", StartAt: now, DeadlineAt: now.Add(30 * time.Minute),
			Timezone: "Asia/Jakarta", ApprovedBy: by}
	}
	// Two admins press at once: one approval, and the other is told whose it is.
	var wg sync.WaitGroup
	results := make([]UpdateApproval, 2)
	errs := make([]error, 2)
	for i, by := range []string{"a@example.com", "b@example.com"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = app.CreateUpdateApproval(ctx, request(by))
		}()
	}
	wg.Wait()
	winner, loser := 0, 1
	if errs[0] != nil {
		winner, loser = 1, 0
	}
	if errs[winner] != nil || !errors.Is(errs[loser], ErrUpdateAlreadyApproved) {
		t.Fatalf("two inserts: %v / %v", errs[0], errs[1])
	}
	first := results[winner]
	if first.Status != "scheduled" || results[loser].ID != first.ID || results[loser].ApprovedBy != first.ApprovedBy {
		t.Fatalf("winner %+v, loser was told %+v", first, results[loser])
	}

	// Cancel against claim: exactly one wins.
	var claimed, cancelled bool
	var claimErr, cancelErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		claimed, claimErr = app.TransitionUpdateApproval(ctx, first.ID, "scheduled", "starting", "")
	}()
	go func() {
		defer wg.Done()
		cancelled, cancelErr = app.TransitionUpdateApproval(ctx, first.ID, "scheduled", "cancelled", "")
	}()
	wg.Wait()
	if claimErr != nil || cancelErr != nil || claimed == cancelled {
		t.Fatalf("claim %v (%v), cancel %v (%v): want exactly one", claimed, claimErr, cancelled, cancelErr)
	}
	if claimed {
		if ok, err := app.TransitionUpdateApproval(ctx, first.ID, "starting", "blocked", "release_withdrawn"); err != nil || !ok {
			t.Fatalf("finish: %v %v", ok, err)
		}
	}
	// Once nothing is active, a new approval is accepted and is the latest.
	second, err := app.CreateUpdateApproval(ctx, request("c@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if latest, err := app.LatestUpdateApproval(ctx); err != nil || latest == nil || latest.ID != second.ID || latest.ReleaseID != "rel-1" {
		t.Fatalf("latest = %+v, %v", latest, err)
	}
}

func TestUpdateReminder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, _, app, _, pool := openIsolatedLicenseSetDB(t, ctx, "")
	app.SetAlertDelivery(AlertDelivery{EmailTransport: true})
	const tenant = "0a730000-0000-4000-8000-000000000001"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`INSERT INTO partner (id, name) VALUES ('0c730000-0000-4000-8000-000000000001', 'p')`)
	exec(`INSERT INTO tenant (id, partner_id, name) VALUES ($1, '0c730000-0000-4000-8000-000000000001', 't')`, tenant)
	exec(`INSERT INTO tenant_settings (tenant_id, alert_email_to, updated_by) VALUES ($1, 'ops@example.com', 'test')`, tenant)

	start := time.Now().UTC().Truncate(time.Second).AddDate(0, 0, -100)
	day := func(n int) time.Time { return start.AddDate(0, 0, n) }
	offer := UpdateOffer{Installed: "0.6.0", Available: "0.7.0"}
	sync1 := func(o UpdateOffer, at time.Time) {
		t.Helper()
		if err := app.SyncUpdateReminder(ctx, o, at); err != nil {
			t.Fatalf("sync: %v", err)
		}
	}
	// open lists the unresolved update alerts.
	open := func() string {
		t.Helper()
		var kinds string
		if err := pool.QueryRow(ctx, `SELECT COALESCE(string_agg(type, ',' ORDER BY type), '') FROM alert
			WHERE tenant_id = $1 AND status <> 'resolved' AND type LIKE 'update.%'`, tenant).Scan(&kinds); err != nil {
			t.Fatal(err)
		}
		return kinds
	}

	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := app.SyncUpdateReminder(ctx, offer, day(0)); err != nil {
				t.Errorf("sync: %v", err)
			}
		}()
	}
	wg.Wait()
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM alert WHERE tenant_id = $1`, tenant).Scan(&rows); err != nil || rows != 1 || open() != "update.available" {
		t.Fatalf("two sweeps at once: %d alerts, open %q, %v", rows, open(), err)
	}
	for _, step := range []struct {
		at   int
		o    UpdateOffer
		want string
	}{
		{29, offer, "update.available"},
		{30, offer, "update.overdue_30"},
		// A newer version does not restart the count.
		{60, UpdateOffer{Installed: "0.6.0", Available: "0.7.1"}, "update.overdue_60"},
		{61, UpdateOffer{Installed: "0.6.0", Available: "0.7.1", Security: true}, "update.security"},
		{62, UpdateOffer{Installed: "0.6.0", Available: "0.7.1", Security: true, Unsupported: true}, "update.unsupported"},
		// A level never steps down while the reminder is open.
		{63, UpdateOffer{Installed: "0.6.0", Available: "0.7.1"}, "update.unsupported"},
	} {
		sync1(step.o, day(step.at))
		if got := open(); got != step.want {
			t.Fatalf("day %d: open = %q, want %q", step.at, got, step.want)
		}
	}
	// One message per level reached, not one per sweep.
	sent := func() (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM alert_notification`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if sent() != 5 {
		t.Fatalf("messages after the climb = %d, want 5", sent())
	}
	version, since, err := app.UpdateAvailability(ctx)
	if err != nil || version != "0.7.1" || !since.Equal(day(0)) {
		t.Fatalf("availability = %q since %s, %v", version, since, err)
	}
	var subject, body string
	if err := pool.QueryRow(ctx, `SELECT n.subject, n.body FROM alert_notification n JOIN alert a ON a.id = n.alert_id
		WHERE a.type = 'update.security'`).Scan(&subject, &body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(subject, "keamanan") || !strings.Contains(body, "0.7.1") {
		t.Fatalf("security reminder = %q / %q", subject, body)
	}

	if err := app.RaiseUpdateNotStarted(ctx, "0.7.1", day(63)); err != nil {
		t.Fatal(err)
	}
	if err := app.RaiseUpdateNotStarted(ctx, "0.7.1", day(63)); err != nil {
		t.Fatal(err)
	}
	if got := open(); got != "update.not_started,update.unsupported" {
		t.Fatalf("after a missed schedule: %q", got)
	}

	// The bell shows them to the server admin only.
	seen := func(instanceAdmin bool) (n int) {
		t.Helper()
		feed, err := app.ListNotifications(ctx, tenant, NotificationViewer{AdminID: "0d730000-0000-4000-8000-000000000001", InstanceAdmin: instanceAdmin}, false, day(63))
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range feed.Groups {
			if strings.HasPrefix(g.Type, "update.") {
				if g.Category != "server" {
					t.Errorf("%s category = %q", g.Type, g.Category)
				}
				n++
			}
		}
		return n
	}
	if seen(true) != 2 || seen(false) != 0 {
		t.Fatalf("bell: server admin sees %d (want 2), ordinary admin %d (want 0)", seen(true), seen(false))
	}

	for instanceAdmin, want := range map[bool]int{true: 2, false: 0} {
		page, err := app.ListAlerts(ctx, tenant, AlertFilter{Status: "open", InstanceAdmin: instanceAdmin}, 50, "")
		if err != nil || len(page.Alerts) != want {
			t.Fatalf("alert list, server admin %v: %d open alerts, want %d (%v)", instanceAdmin, len(page.Alerts), want, err)
		}
	}

	// Installing the offered version closes everything, even when the list cannot be read
	// and the caller still passes the stored offer.
	sync1(UpdateOffer{Installed: "0.7.1", Available: "0.7.1"}, day(64))
	if got := open(); got != "" {
		t.Fatalf("after the upgrade: %q", got)
	}
	// The next newer version starts a new count.
	sync1(UpdateOffer{Installed: "0.7.1", Available: "0.8.0"}, day(70))
	if _, since, err = app.UpdateAvailability(ctx); err != nil || !since.Equal(day(70)) || open() != "update.available" {
		t.Fatalf("new offer: since %s, open %q, %v", since, open(), err)
	}

	// A reminder an admin closed by hand does not come back.
	exec(`UPDATE alert SET status = 'resolved', acknowledged_at = now(), resolved_at = now() WHERE type = 'update.available' AND status = 'open'`)
	before := sent()
	sync1(UpdateOffer{Installed: "0.7.1", Available: "0.8.0"}, day(71))
	if got := open(); got != "" || sent() != before {
		t.Fatalf("after closing by hand: open %q, %d new messages", got, sent()-before)
	}
}

func TestUpdateResultMessageClaimsSafeDataOnlyWhenProven(t *testing.T) {
	at := time.Date(2026, 12, 30, 2, 0, 0, 0, time.UTC)
	for kind, safe := range map[string]bool{"ok": false, "not_started": true, "restored": true, "check": false, "help": false, "something_new": false} {
		subject, body := UpdateResultMessage(kind, "0.6.0", "0.7.0", at, time.UTC)
		if !strings.HasPrefix(subject, "[Cendoryx] ") || !strings.Contains(body, "0.7.0") {
			t.Errorf("%s: %q / %q", kind, subject, body)
		}
		claims := strings.Contains(body, "data aman") || strings.Contains(body, "data tidak disentuh")
		if claims != safe {
			t.Errorf("%s: claims safe data = %v, want %v: %q", kind, claims, safe, body)
		}
	}
}
