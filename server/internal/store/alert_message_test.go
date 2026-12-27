package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// 3-22: the queued email and Telegram messages are plain Indonesian, name the handset and
// the next step, and never quote codes or ids.
func TestAlertNotificationWording(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := openReleaseProbe(t, ctx)
	admin := AuditActor{Kind: "cli", Identifier: r.tag}
	id := r.enroll("phone", "android").DeviceID
	// A serial typed by the handset: it must not start a new line or a mail header.
	mustExec(t, r.mig, "UPDATE device SET serial_number = $2, battery_percent = 9 WHERE id = $1::uuid", id, r.tag+"\r\nBcc: x@evil.test‮")
	name := r.tag + " Bcc: x@evil.test"
	r.app.SetAlertDelivery(AlertDelivery{EmailTransport: true, TelegramTransport: true})
	defer ownRecipients(t, r.mig, probeTenantA, "ops@example.test", "-1001")()

	// latest returns the newest queued message and checks both channels carry the same one.
	latest := func() (subject, body string) {
		t.Helper()
		rows, err := r.mig.pool.Query(ctx, `SELECT n.subject, n.body FROM alert_notification n JOIN alert a ON a.id = n.alert_id
			 WHERE a.device_id = $1::uuid ORDER BY n.created_at DESC, a.raised_at DESC LIMIT 2`, id)
		if err != nil {
			t.Fatal(err)
		}
		type msg struct{ Subject, Body string }
		got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[msg])
		if err != nil || len(got) != 2 || got[0] != got[1] {
			t.Fatalf("messages = %+v, %v", got, err)
		}
		return got[0].Subject, got[0].Body
	}
	check := func(label string, want ...string) {
		t.Helper()
		subject, body := latest()
		text := subject + "\n" + body
		for _, w := range append(want, "Yang perlu dilakukan:", "Organisasi: ") {
			if !strings.Contains(text, w) {
				t.Errorf("%s: %q missing in:\n%s", label, w, text)
			}
		}
		for _, bad := range []string{"device.", "operator.", "shift.not", "license.", "backup.", id, "\r", "‮", "\nBcc", "offline since"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s: raw %q in:\n%s", label, bad, text)
			}
		}
	}
	raise := func(kind, severity, summary string) {
		t.Helper()
		if err := r.app.withTenantWrite(ctx, probeTenantA, func(tx pgx.Tx) error {
			return r.app.raiseConditionAlert(ctx, tx, probeTenantA, id, kind, severity, summary, time.Now())
		}); err != nil {
			t.Fatalf("raise %s: %v", kind, err)
		}
	}

	for _, c := range []struct{ kind, summary, want string }{
		{"device.offline", "x offline since y", "tidak menghubungi server"},
		{"device.battery_low", "x battery at 9%", "tinggal 9%"},
		{"device.storage_low", "x storage low", "Ruang simpan"},
		{"device.geofence", "x left the site geofence", "di luar area lokasi"},
		{"shift.not_shared_mode", "Shift login refused: device is not in shared-login mode", "dipakai bergantian"},
		{"operator.unknown", unknownOperatorSummary + "NOBODY-1", "Nomor karyawan NOBODY-1"},
		{"license.package_expiring", "Paket lisensi 1234", "segera berakhir"},
		{"something.new", "raw something.new text", "Ada peringatan baru"},
	} {
		raise(c.kind, "warning", c.summary)
		if strings.HasPrefix(c.kind, "license.") {
			check(c.kind, c.want) // about the installation, not one handset
		} else {
			check(c.kind, c.want, name)
		}
	}

	// The wipe verdicts, through the real flow: the agent's word is not certain, a later
	// contact is.
	at := r.now
	cmd, _, err := r.app.DispatchCommand(ctx, probeTenantA, id, CommandWipe, CommandInput{Confirm: id, RetireOnWipe: true}, r.tag+"-wipe", admin, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.app.ClaimCommands(ctx, probeTenantA, id, 10, at); err != nil {
		t.Fatal(err)
	}
	for _, result := range []string{"succeeded", "failed"} {
		if _, err := r.app.AcknowledgeCommand(ctx, probeTenantA, id, cmd.ID, result, "", at); err != nil {
			t.Fatalf("ack %s: %v", result, err)
		}
	}
	check("unconfirmed wipe", name, "MENDESAK", "belum pasti", "Lepas perangkat")
	if err := r.app.RecordHeartbeat(ctx, probeTenantA, id, Heartbeat{}, at.Add(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	check("survived wipe", name, "MENDESAK", "datanya masih ada", "Lepas perangkat")
	if subject, body := latest(); strings.Contains(subject+body, "belum pasti") {
		t.Errorf("a confirmed failure still reads unconfirmed:\n%s\n%s", subject, body)
	}
}
