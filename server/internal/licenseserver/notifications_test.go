package licenseserver

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func TestNotificationGroups(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	at := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	expiring := func(id, cust string, left time.Duration) Installation {
		return Installation{ID: id, CustomerID: cust, CustomerName: "PT " + cust, CustomerActive: true, ExpiringSoon: true,
			DeliveryState: "terpasang", LatestLicense: &IssuedLicense{Seats: 5, Term: "annual", IssuedAt: now.Add(-300 * day), ExpiresAt: at(left)}}
	}
	group := func(n Notifications, kind string) *NotificationGroup {
		for i := range n.Groups {
			if n.Groups[i].Type == kind {
				return &n.Groups[i]
			}
		}
		return nil
	}
	customers := []Customer{{ID: "a", Name: "PT a", Active: true}, {ID: "b", Name: "PT b", Active: true}, {ID: "c", Name: "PT c", Active: true}}
	insts := []Installation{expiring("i1", "a", 20*day), expiring("i2", "b", 25*day), expiring("i3", "c", 29*day)}

	t.Run("three_expiring_licenses_are_one_group", func(t *testing.T) {
		n := buildNotifications(problemInput{Customers: customers, Installations: insts}, nil, RoleViewer, false, now)
		g := group(n, "expiring")
		if len(n.Groups) != 1 || n.Unread != 1 || g == nil || g.Count != 3 || g.Key != "expiring" || g.Severity != "warning" || g.Subject != nil || !g.Unread {
			t.Fatalf("got %+v", n)
		}
		// The newest entry into the 30 day window is i3's.
		if want := now.Add(29*day - ExpiringSoonWindow); !g.LatestAt.Equal(want) {
			t.Fatalf("latest_at = %v, want %v", g.LatestAt, want)
		}
	})

	t.Run("renewed_license_leaves_the_group", func(t *testing.T) {
		renewed := []Installation{insts[0], insts[1], expiring("i3", "c", 400*day)}
		renewed[1].ExpiringSoon, renewed[2].ExpiringSoon = false, false
		g := group(buildNotifications(problemInput{Customers: customers, Installations: renewed}, nil, RoleViewer, false, now), "expiring")
		if g == nil || g.Count != 1 || g.Subject == nil || *g.Subject != (NotificationSubject{CustomerID: "a", InstallationID: "i1", Name: "PT a"}) {
			t.Fatalf("got %+v", g)
		}
	})

	t.Run("seven_days_turns_urgent_and_unread_again", func(t *testing.T) {
		near := []Installation{expiring("i1", "a", 6*day)}
		reads := map[string]time.Time{"expiring": now.Add(-10 * day)}
		g := group(buildNotifications(problemInput{Customers: customers[:1], Installations: near}, reads, RoleViewer, false, now), "expiring")
		if g == nil || g.Severity != "critical" || !g.Unread {
			t.Fatalf("got %+v", g)
		}
	})

	t.Run("problems_the_browser_counted", func(t *testing.T) {
		list := []Installation{
			{ID: "x1", CustomerID: "a", CustomerName: "PT a", CustomerActive: true, DeliveryState: "terpasang",
				DuplicateWarning: true, DuplicateWarningAt: at(-day),
				LatestLicense: &IssuedLicense{Term: "annual", ExpiresAt: at(-20 * day)}},
			// v3 set that ran out: the aggregate carries no end date of its own.
			{ID: "x2", CustomerID: "b", CustomerName: "PT b", CustomerActive: true, DeliveryState: "terpasang", LatestSetFormat: 3,
				Aggregate: &InstallationAggregateView{State: "expired", LapsedAt: at(-2 * day)}},
			// cancelled: no end date, not "expired"
			{ID: "x3", CustomerID: "b", CustomerName: "PT b", CustomerActive: true, DeliveryState: "terpasang", LatestSetFormat: 3,
				Aggregate: &InstallationAggregateView{State: "expired"}},
		}
		n := buildNotifications(problemInput{Customers: customers, Installations: list}, nil, RoleViewer, false, now)
		if g := group(n, "expired"); g == nil || g.Count != 2 || g.Severity != "critical" {
			t.Fatalf("expired = %+v", g)
		}
		if g := group(n, "duplicate_identity"); g == nil || g.Count != 1 || g.Severity != "critical" {
			t.Fatalf("duplicate = %+v", g)
		}
		if g := group(n, "no_server"); g == nil || g.Count != 1 || g.Severity != "info" || g.Subject.CustomerID != "c" {
			t.Fatalf("no server = %+v", g)
		}
		if n.Groups[0].Severity != "critical" || n.Groups[len(n.Groups)-1].Severity != "info" {
			t.Fatalf("urgent groups come first: %+v", n.Groups)
		}
	})

	t.Run("owner_rows_and_run_recovery", func(t *testing.T) {
		run := func(status string, d time.Duration) BackupRun {
			return BackupRun{Status: status, StartedAt: now.Add(d), FinishedAt: at(d)}
		}
		in := problemInput{Backups: []BackupRun{run("failed", -time.Hour), run("succeeded", -day)},
			Updates: []UpdateRun{{Status: "succeeded", StartedAt: now.Add(-time.Hour), FinishedAt: at(-time.Hour)}, {Status: "rolled_back", StartedAt: now.Add(-day), FinishedAt: at(-day)}}}
		if n := buildNotifications(in, nil, RoleOperator, false, now); len(n.Groups) != 0 || n.Unread != 0 {
			t.Fatalf("operator sees owner rows: %+v", n)
		}
		n := buildNotifications(in, nil, RoleOwner, false, now)
		if len(n.Groups) != 1 || n.Groups[0].Type != "backup_failed" || n.Groups[0].Subject != nil {
			t.Fatalf("owner = %+v", n)
		}
		done := buildNotifications(in, nil, RoleOwner, true, now)
		if len(done.Groups) != 1 || done.Groups[0].Type != "update_failed" || done.Groups[0].Unread || done.Groups[0].ResolvedAt == nil || done.Unread != 1 {
			t.Fatalf("resolved = %+v", done)
		}
	})
}

func TestNotificationsAPIMemStore(t *testing.T) {
	runNotificationsAPI(t, func(t *testing.T) Store { return NewMemStore() })
}

func TestNotificationsAPIPGStore(t *testing.T) {
	runNotificationsAPI(t, func(t *testing.T) Store {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		t.Cleanup(cancel)
		_, pool := testpg.CentralDB(t, ctx, true)
		return NewPGStore(pool)
	})
}

func runNotificationsAPI(t *testing.T, newStore func(*testing.T) Store) {
	st := newStore(t)
	h := newTestHarnessWithStore(t, st)
	ctx := context.Background()
	owner := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	viewer := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)

	get := func(cookie *http.Cookie, query string) (Notifications, string) {
		t.Helper()
		rec := h.do(http.MethodGet, "/v1/notifications"+query, nil, cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("get = %d %s", rec.Code, rec.Body.String())
		}
		var n Notifications
		if err := json.Unmarshal(rec.Body.Bytes(), &n); err != nil {
			t.Fatal(err)
		}
		return n, rec.Body.String()
	}
	read := func(cookie *http.Cookie, body any) int {
		t.Helper()
		return h.do(http.MethodPost, "/v1/notifications/read", body, cookie).Code
	}
	byType := func(n Notifications, kind string) NotificationGroup {
		for _, g := range n.Groups {
			if g.Type == kind {
				return g
			}
		}
		return NotificationGroup{}
	}

	if rec := h.do(http.MethodGet, "/v1/notifications", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous get = %d", rec.Code)
	}
	if code := read(nil, map[string]any{"all_up_to": h.now.Format(time.RFC3339Nano)}); code != http.StatusUnauthorized {
		t.Fatalf("anonymous read = %d", code)
	}

	// Three licenses that end within 30 days, and one failed remote task.
	ownerOp, err := st.GetOperatorByEmail(ctx, h.ownerEmail)
	if err != nil {
		t.Fatal(err)
	}
	cust, err := st.CreateCustomer(ctx, CustomerInput{Name: "PT Uji"}, ownerOp.ID, ownerOp.Email, h.now)
	if err != nil {
		t.Fatal(err)
	}
	soon := h.now.Add(10 * 24 * time.Hour)
	id, lic := seedA5Installation(t, st, h.authority, cust.ID, ownerOp.ID, ownerOp.Email, "s1", "0.4.0", "annual", &soon, h.now)
	for _, name := range []string{"s2", "s3"} {
		seedA5Installation(t, st, h.authority, cust.ID, ownerOp.ID, ownerOp.Email, name, "0.4.0", "annual", &soon, h.now)
	}
	task, err := st.CreateRemoteTask(ctx, RemoteTask{InstallationID: id.ID, ActionType: TaskActionRefreshStatus,
		Params: json.RawMessage(`{}`), ExpiresAt: h.now.Add(time.Hour), ProposedByLabel: "x", ProposedBy: ownerOp.ID}, nil, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PollRemoteTasks(ctx, id.ID, h.now); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{TaskStatusExecuting, TaskStatusFailed} {
		report, err := SignTaskReport(TaskReportPayload{InstanceID: id.ID, KeyFingerprint: id.Fingerprint, TaskID: task.ID,
			Status: status, Error: "rahasia-internal", Timestamp: h.now.Format(time.RFC3339)}, id.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.ReportRemoteTask(ctx, report, h.now, nil); err != nil {
			t.Fatalf("report %s: %v", status, err)
		}
	}
	fail, err := st.InsertBackupRun(ctx, BackupRun{Trigger: "scheduled", Status: "running", StartedAt: h.now})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishBackupRun(ctx, fail.ID, "failed", "", 0, "", "disk penuh", h.now); err != nil {
		t.Fatal(err)
	}

	n, body := get(viewer, "")
	if g := byType(n, "expiring"); g.Count != 3 || g.Subject != nil || !g.Unread {
		t.Fatalf("expiring = %+v (%s)", g, body)
	}
	if g := byType(n, "task_failed"); g.Count != 1 || g.Subject == nil || g.Subject.InstallationID != id.ID || g.Severity != "critical" {
		t.Fatalf("task = %+v (%s)", g, body)
	}
	if byType(n, "backup_failed").Count != 0 {
		t.Fatalf("viewer got an owner row: %s", body)
	}
	for _, secret := range []string{string(lic.SignedFile), "signature", "signed_file", "rahasia-internal", "CDX", lic.ID} {
		if secret != "" && strings.Contains(body, secret) {
			t.Fatalf("answer leaks %q: %s", secret, body)
		}
	}
	ownerView, _ := get(owner, "")
	if byType(ownerView, "backup_failed").Count != 1 || ownerView.Unread != n.Unread+1 {
		t.Fatalf("owner = %+v, viewer unread %d", ownerView, n.Unread)
	}

	for name, bad := range map[string]any{
		"empty":       map[string]any{},
		"both":        map[string]any{"all_up_to": h.now.Format(time.RFC3339Nano), "groups": []any{map[string]any{"key": "expiring", "up_to": h.now.Format(time.RFC3339Nano)}}},
		"unknown key": map[string]any{"groups": []any{map[string]any{"key": "nope", "up_to": h.now.Format(time.RFC3339Nano)}}},
		"bad time":    map[string]any{"all_up_to": "kemarin"},
		"no groups":   map[string]any{"groups": []any{}},
		"too many": map[string]any{"groups": func() (out []any) {
			for range 101 {
				out = append(out, map[string]any{"key": "expiring", "up_to": h.now.Format(time.RFC3339Nano)})
			}
			return out
		}()},
	} {
		if code := read(viewer, bad); code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400", name, code)
		}
	}
	if rec := h.do(http.MethodPost, "/v1/notifications/read", map[string]any{"all_up_to": h.now.Format(time.RFC3339Nano)}, viewer, "Origin", "https://jahat.example"); rec.Code != http.StatusForbidden {
		t.Fatalf("cross origin = %d", rec.Code)
	}

	// Reading is per operator and per group.
	expiring := byType(n, "expiring")
	if code := read(viewer, map[string]any{"groups": []any{map[string]any{"key": expiring.Key, "up_to": expiring.LatestAt.Format(time.RFC3339Nano)}}}); code != http.StatusNoContent {
		t.Fatalf("read = %d", code)
	}
	after, _ := get(viewer, "")
	if byType(after, "expiring").Unread || !byType(after, "task_failed").Unread || after.Unread != n.Unread-1 {
		t.Fatalf("after read = %+v", after)
	}
	if ownerAfter, _ := get(owner, ""); !byType(ownerAfter, "expiring").Unread {
		t.Fatal("another operator's read mark applied to the owner")
	}
	// An older mark never moves the stored one back.
	if code := read(viewer, map[string]any{"groups": []any{map[string]any{"key": "expiring", "up_to": "2000-01-01T00:00:00Z"}}}); code != http.StatusNoContent {
		t.Fatalf("old read = %d", code)
	}
	if again, _ := get(viewer, ""); byType(again, "expiring").Unread {
		t.Fatal("read mark moved backwards")
	}

	// "Mark all" covers only what was on screen; a later problem stays unread. A future
	// time is cut to the server's clock.
	if code := read(owner, map[string]any{"all_up_to": h.now.Add(48 * time.Hour).Format(time.RFC3339Nano)}); code != http.StatusNoContent {
		t.Fatalf("read all = %d", code)
	}
	if all, _ := get(owner, ""); all.Unread != 0 {
		t.Fatalf("after read all = %+v", all)
	}
	reads, err := st.ListNotificationReads(ctx, ownerOp.ID)
	if err != nil || !reads["backup_failed"].Equal(h.now) {
		t.Fatalf("future mark not cut: %v %v", reads["backup_failed"], err)
	}
	h.now = h.now.Add(time.Minute)
	later, err := st.InsertBackupRun(ctx, BackupRun{Trigger: "scheduled", Status: "running", StartedAt: h.now})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishBackupRun(ctx, later.ID, "failed", "", 0, "", "disk penuh", h.now); err != nil {
		t.Fatal(err)
	}
	if newer, _ := get(owner, ""); !byType(newer, "backup_failed").Unread || newer.Unread != 1 {
		t.Fatalf("later failure = %+v", newer)
	}
	if rec := h.do(http.MethodGet, "/v1/notifications?scope=semua", nil, owner); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad scope = %d", rec.Code)
	}
}
