package store

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// update.* is the server admin's business: who is mailed, and who sees it in the alert list.
func TestUpdateRemindersAreForTheServerAdmin(t *testing.T) {
	const (
		partner = "0c740000-0000-4000-8000-000000000001"
		other   = "0a740000-0000-4000-8000-000000000001" // sorts first on purpose
		server  = "0a740000-0000-4000-8000-000000000002" // the server admin's organisation
	)
	offer := UpdateOffer{Installed: "0.6.0", Available: "0.7.0"}
	type world struct {
		ctx  context.Context
		app  *PG
		exec func(string, ...any)
		// sent lists "destination" of every queued message, sorted.
		sent func() []string
	}
	setup := func(t *testing.T, serverEmail string, tenants ...string) world {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		t.Cleanup(cancel)
		_, _, app, _, pool := openIsolatedLicenseSetDB(t, ctx, "")
		app.SetAlertDelivery(AlertDelivery{EmailTo: serverEmail, EmailTransport: true})
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := pool.Exec(ctx, sql, args...); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		exec(`INSERT INTO partner (id, name) VALUES ($1, 'p')`, partner)
		for _, id := range tenants {
			exec(`INSERT INTO tenant (id, partner_id, name) VALUES ($1, $2, 't')`, id, partner)
			exec(`INSERT INTO tenant_settings (tenant_id, alert_email_to, updated_by) VALUES ($1, $2, 'test')`, id, "org-"+id[len(id)-1:]+"@example.com")
		}
		sent := func() []string {
			t.Helper()
			rows, err := pool.Query(ctx, `SELECT destination FROM alert_notification ORDER BY destination`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			out := []string{}
			for rows.Next() {
				var d string
				if err := rows.Scan(&d); err != nil {
					t.Fatal(err)
				}
				out = append(out, d)
			}
			return out
		}
		return world{ctx, app, exec, sent}
	}
	raise := func(t *testing.T, w world) {
		t.Helper()
		if err := w.app.SyncUpdateReminder(w.ctx, offer, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := w.app.RaiseUpdateNotStarted(w.ctx, "0.7.0", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	serverAdmin := `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, role, instance_admin)
		VALUES (gen_random_uuid(), $1, 'admin@example.com', 'Admin', 'x', 'owner', true)`

	t.Run("two organisations, only the server recipient is mailed", func(t *testing.T) {
		w := setup(t, "server@example.com", other, server)
		w.exec(serverAdmin, server)
		raise(t, w)
		if got := w.sent(); !slices.Equal(got, []string{"server@example.com", "server@example.com"}) {
			t.Errorf("messages = %v, want one per alert to the server recipient", got)
		}
		// An ordinary caller's alert list keeps the other alerts and leaves update.* out.
		if err := w.app.RaiseBackupFailedAlert(w.ctx, "Backup failed", time.Now()); err != nil {
			t.Fatal(err)
		}
		for _, tenant := range []string{other, server} {
			page, err := w.app.ListAlerts(w.ctx, tenant, AlertFilter{}, 50, "")
			if err != nil {
				t.Fatal(err)
			}
			kinds := []string{}
			for _, a := range page.Alerts {
				kinds = append(kinds, a.Type)
			}
			if strings.Join(kinds, ",") != "backup.failed" {
				t.Errorf("tenant %s lists %v, want backup.failed only", tenant, kinds)
			}
		}
	})
	t.Run("two organisations without a server recipient, nobody is mailed", func(t *testing.T) {
		w := setup(t, "", other, server)
		w.exec(serverAdmin, server)
		raise(t, w)
		if got := w.sent(); len(got) != 0 {
			t.Fatalf("messages = %v, want none", got)
		}
	})
	t.Run("one organisation without a server recipient gets one", func(t *testing.T) {
		w := setup(t, "", server)
		if err := w.app.SyncUpdateReminder(w.ctx, offer, time.Now()); err != nil {
			t.Fatal(err)
		}
		if got := w.sent(); !slices.Equal(got, []string{"org-2@example.com"}) {
			t.Fatalf("messages = %v, want one to the organisation", got)
		}
	})
}
