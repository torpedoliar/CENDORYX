package store

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// The server-wide recipient may belong to someone outside the company the alert is about, so
// it stands in for a missing company recipient only while the server holds one company.
func TestServerDefaultRecipientOnlyWithASingleCompany(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, _, app, mig, _ := openIsolatedLicenseSetDB(t, ctx, "")

	scan := func(sql string, args ...any) (out string) {
		t.Helper()
		if err := mig.pool.QueryRow(ctx, sql, args...).Scan(&out); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return out
	}
	partner := scan(`INSERT INTO partner (id, name) VALUES (gen_random_uuid(), 'P') RETURNING id::text`)
	tenant := func(name string) string {
		return scan(`INSERT INTO tenant (id, partner_id, name) VALUES (gen_random_uuid(), $1, $2) RETURNING id::text`, partner, name)
	}
	app.SetAlertDelivery(AlertDelivery{EmailTo: "server@example.test", TelegramChat: "server-chat", EmailTransport: true, TelegramTransport: true})

	queued := func(alertID string) map[string]string {
		t.Helper()
		rows, err := mig.pool.Query(ctx, `SELECT channel, destination FROM alert_notification WHERE alert_id = $1::uuid`, alertID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		got := map[string]string{}
		for rows.Next() {
			var channel, destination string
			if err := rows.Scan(&channel, &destination); err != nil {
				t.Fatal(err)
			}
			got[channel] = destination
		}
		return got
	}
	// raise records one company alert the way the alert paths do, under the runtime role.
	raise := func(tn string) map[string]string {
		t.Helper()
		var alertID string
		if err := app.withTenantWrite(ctx, tn, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `INSERT INTO alert (id, tenant_id, type, severity, status, summary)
				VALUES (gen_random_uuid(), $1::uuid, 'test.probe', 'warning', 'open', 'probe') RETURNING id::text`, tn).Scan(&alertID); err != nil {
				return err
			}
			if err := app.enqueueAlertNotifications(ctx, tx, tn, alertID, "test.probe", "warning", "probe", time.Now()); err != nil {
				return err
			}
			// Counting companies must not leave the transaction able to see the others.
			var visible int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM tenant`).Scan(&visible); err != nil {
				return err
			}
			if visible != 1 {
				t.Errorf("tenant rows visible after enqueue = %d, want 1", visible)
			}
			return nil
		}); err != nil {
			t.Fatalf("raise: %v", err)
		}
		return queued(alertID)
	}
	expect := func(what string, got, want map[string]string) {
		t.Helper()
		if !maps.Equal(got, want) {
			t.Fatalf("%s: queued %v, want %v", what, got, want)
		}
	}
	missing := func(tn string) bool {
		t.Helper()
		s, err := app.GetTenantSettings(ctx, tn)
		if err != nil {
			t.Fatal(err)
		}
		return s.SeveralTenants
	}
	both := map[string]string{"email": "server@example.test", "telegram": "server-chat"}

	a := tenant("A")
	expect("one company without settings", raise(a), both)
	if missing(a) {
		t.Fatal("one company: the server default applies")
	}

	b := tenant("B")
	expect("several companies, no settings", raise(a), map[string]string{})
	if !missing(a) {
		t.Fatal("several companies: the settings must say the server default does not apply")
	}
	own := "b@example.test"
	saved, err := app.UpsertTenantSettings(ctx, b, TenantSettings{AlertEmailTo: &own}, time.Now(), AuditActor{Kind: "admin", Identifier: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	if !saved.SeveralTenants {
		t.Fatal("the saved settings must carry the same fact as a read")
	}
	expect("own e-mail only", raise(b), map[string]string{"email": own})

	// An alert about the server itself carries no company data and still reaches its admin.
	if err := app.RaiseBackupFailedAlert(ctx, "disk full", time.Now()); err != nil {
		t.Fatal(err)
	}
	expect("server alert filed under A", queued(scan(`SELECT id::text FROM alert WHERE type = 'backup.failed' AND tenant_id = $1::uuid`, a)), both)
}

// ownRecipients gives a tenant of the shared test database its own recipients, because with
// several companies the server default no longer stands in. The returned func restores it.
func ownRecipients(t *testing.T, mig *PG, tenantID, email, chat string) (restore func()) {
	t.Helper()
	ctx := context.Background()
	var oldEmail, oldChat *string
	had := mig.pool.QueryRow(ctx, `SELECT alert_email_to, alert_telegram_chat_id FROM tenant_settings WHERE tenant_id = $1::uuid`,
		tenantID).Scan(&oldEmail, &oldChat) == nil
	mustExec(t, mig, `INSERT INTO tenant_settings (tenant_id, alert_email_to, alert_telegram_chat_id, updated_by)
		VALUES ($1::uuid, $2, $3, 'test')
		ON CONFLICT (tenant_id) DO UPDATE SET alert_email_to = $2, alert_telegram_chat_id = $3`, tenantID, email, chat)
	return func() {
		if had {
			mustExec(t, mig, `UPDATE tenant_settings SET alert_email_to = $2, alert_telegram_chat_id = $3 WHERE tenant_id = $1::uuid`,
				tenantID, oldEmail, oldChat)
			return
		}
		mustExec(t, mig, `DELETE FROM tenant_settings WHERE tenant_id = $1::uuid`, tenantID)
	}
}
