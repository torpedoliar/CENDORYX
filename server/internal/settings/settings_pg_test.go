package settings

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/jackc/pgx/v5"
)

// Two API processes on one database: a write through one is applied by the other through
// NOTIFY, without a restart, and the audit row names the keys but never the secret.
func TestSecondInstanceSeesChangesThroughNotify(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	mig, err := pgx.Connect(ctx, migrator)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close(context.Background())
	cleanup := func() {
		_, _ = mig.Exec(context.Background(), "DELETE FROM instance_settings")
		_, _ = mig.Exec(context.Background(), "DELETE FROM audit_event WHERE action = 'instance.settings.update' AND actor_identifier = 'settings-pg-test'")
	}
	cleanup()
	defer cleanup()

	box := newBox(t)
	writer := New(a, box, Defaults())
	reader := New(a, box, Defaults())
	if err := reader.Load(ctx); err != nil {
		t.Fatal(err)
	}
	changed := make(chan Snapshot, 8)
	reader.OnChange(func(s Snapshot) { changed <- s })
	<-changed // the immediate call
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	go reader.Watch(watchCtx, url, func(err error) { t.Errorf("watch reload: %v", err) })
	<-changed // first connect re-read: LISTEN is live from here

	const tenant = "00000000-0000-0000-0000-000000000011"
	audit := store.SettingsAudit{TenantID: tenant, Actor: store.AuditActor{Kind: "admin", Identifier: "settings-pg-test"}}
	if _, err := writer.Apply(ctx, Patch{SMTPAddr: str("relay-b:2525"), SMTPFrom: str("cdx@example.test"), SMTPPassword: str("s3cret-value")}, "admin:settings-pg-test", audit); err != nil {
		t.Fatalf("apply: %v", err)
	}
	select {
	case s := <-changed:
		if s.SMTPAddr != "relay-b:2525" || s.SMTPPassword != "s3cret-value" {
			t.Fatalf("second instance reloaded %+v", s)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the second instance did not see the change within 10 s")
	}
	var details string
	if err := mig.QueryRow(ctx, "SELECT details::text FROM audit_event WHERE action = 'instance.settings.update' AND actor_identifier = 'settings-pg-test' ORDER BY occurred_at DESC LIMIT 1").Scan(&details); err != nil {
		t.Fatalf("audit row: %v", err)
	}
	if !contains(details, "smtp.password") || contains(details, "s3cret") {
		t.Fatalf("audit details = %s; want the key named and the value absent", details)
	}
	var stored string
	if err := mig.QueryRow(ctx, "SELECT value::text FROM instance_settings WHERE key = 'smtp.password'").Scan(&stored); err != nil || contains(stored, "s3cret") {
		t.Fatalf("stored secret = %s, %v", stored, err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
