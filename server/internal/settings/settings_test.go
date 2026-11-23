package settings

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// memBackend is an in-memory instance_settings table.
type memBackend struct {
	rows   map[string][]byte
	writes int
}

func (m *memBackend) ListInstanceSettings(context.Context) (map[string][]byte, error) {
	out := map[string][]byte{}
	for k, v := range m.rows {
		out[k] = v
	}
	return out, nil
}

func (m *memBackend) PutInstanceSettings(_ context.Context, values map[string][]byte, _ string, _ store.SettingsAudit, onlyIfAbsent bool, _ time.Time) (int, error) {
	n := 0
	for k, v := range values {
		if _, ok := m.rows[k]; ok && onlyIfAbsent {
			continue
		}
		m.rows[k] = v
		n++
	}
	m.writes++
	return n, nil
}

func newBox(t *testing.T) *secretbox.Box {
	t.Helper()
	k, _ := secretbox.NewKey()
	b, err := secretbox.New(k)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func str(s string) *string { return &s }
func num(n int) *int       { return &n }

func TestApplyRoundTripsAndSecretsAreSealedAndRedacted(t *testing.T) {
	ctx := context.Background()
	be := &memBackend{rows: map[string][]byte{}}
	svc := New(be, newBox(t), Defaults())
	if _, err := svc.Apply(ctx, Patch{SMTPAddr: str("mail.example:587"), SMTPFrom: str("cdx@example.test"),
		SMTPPassword: str("p@ss word "), SessionHours: num(12)}, "admin:test", store.SettingsAudit{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got := svc.Current(); got.SMTPAddr != "mail.example:587" || got.SMTPPassword != "p@ss word " || got.SessionHours != 12 {
		t.Fatalf("current = %+v", got)
	}
	if strings.Contains(string(be.rows[KeySMTPPassword]), "p@ss") {
		t.Fatalf("stored password is plaintext: %s", be.rows[KeySMTPPassword])
	}
	pub, _ := json.Marshal(svc.Public())
	if strings.Contains(string(pub), "p@ss") || !svc.Public().SMTPPasswordSet {
		t.Fatalf("public view leaks or misreports the secret: %s", pub)
	}
	// A patch without the password keeps it; a fresh service on the same table reads it.
	if _, err := svc.Apply(ctx, Patch{SMTPUser: str("cdx")}, "admin:test", store.SettingsAudit{}); err != nil {
		t.Fatal(err)
	}
	other := New(be, svc.box, Defaults())
	if err := other.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if got := other.Current(); got.SMTPPassword != "p@ss word " || got.SMTPUser != "cdx" {
		t.Fatalf("reloaded = %+v", got)
	}
	// An empty secret clears it.
	if _, err := svc.Apply(ctx, Patch{SMTPPassword: str("")}, "admin:test", store.SettingsAudit{}); err != nil {
		t.Fatal(err)
	}
	if svc.Current().SMTPPassword != "" || svc.Public().SMTPPasswordSet {
		t.Fatal("clearing the secret did not stick")
	}
}

func TestInvalidPatchWritesNothing(t *testing.T) {
	be := &memBackend{rows: map[string][]byte{}}
	svc := New(be, newBox(t), Defaults())
	for name, p := range map[string]Patch{
		"session 0":     {SessionHours: num(0)},
		"lock cap<base": {LoginLockSeconds: num(600), LoginLockMaxSeconds: num(60)},
		"retention 10":  {CustodyRetentionDays: num(10)},
		"bad from":      {SMTPFrom: str("not an address")},
		"addr no port":  {SMTPAddr: str("mail.example")},
	} {
		var ve *ValidationError
		if _, err := svc.Apply(context.Background(), p, "admin:test", store.SettingsAudit{}); !errors.As(err, &ve) {
			t.Errorf("%s: err = %v, want ValidationError", name, err)
		}
	}
	if be.writes != 0 || len(be.rows) != 0 {
		t.Fatalf("an invalid patch wrote %d times", be.writes)
	}
}

func TestWrongMasterKeyIsAClearErrorNotAPanic(t *testing.T) {
	ctx := context.Background()
	be := &memBackend{rows: map[string][]byte{}}
	if _, err := New(be, newBox(t), Defaults()).Apply(ctx, Patch{TelegramBotToken: str("123:abc")}, "admin:test", store.SettingsAudit{}); err != nil {
		t.Fatal(err)
	}
	err := New(be, newBox(t), Defaults()).Load(ctx)
	if err == nil || !errors.Is(err, secretbox.ErrWrongKey) || !strings.Contains(err.Error(), KeyTelegramBotToken) {
		t.Fatalf("load with another key = %v, want ErrWrongKey naming the setting", err)
	}
	if err := New(be, nil, Defaults()).Load(ctx); err == nil || !strings.Contains(err.Error(), "no master key") {
		t.Fatalf("load without a key = %v", err)
	}
}

func TestNoMasterKeyRefusesSecretsButKeepsTheRest(t *testing.T) {
	be := &memBackend{rows: map[string][]byte{}}
	svc := New(be, nil, Defaults())
	if _, err := svc.Apply(context.Background(), Patch{SMTPPassword: str("x")}, "admin:test", store.SettingsAudit{}); !errors.Is(err, ErrNoMasterKey) {
		t.Fatalf("secret without a key = %v, want ErrNoMasterKey", err)
	}
	if _, err := svc.Apply(context.Background(), Patch{SessionHours: num(4)}, "admin:test", store.SettingsAudit{}); err != nil {
		t.Fatalf("plain setting without a key: %v", err)
	}
	if svc.Public().SecretsWritable {
		t.Fatal("public view says secrets are writable without a master key")
	}
}

func TestSeedMovesEnvironmentOnceAndNeverOverwrites(t *testing.T) {
	ctx := context.Background()
	be := &memBackend{rows: map[string][]byte{}}
	env := Defaults()
	env.SMTPAddr, env.SMTPFrom, env.SMTPPassword, env.SessionHours = "relay:25", "cdx@example.test", "envpass", 10
	svc := New(be, newBox(t), env)
	if _, err := svc.Seed(ctx, env); err != nil {
		t.Fatal(err)
	}
	if _, ok := be.rows[KeyLoginMaxAttempts]; ok {
		t.Fatal("a default value was frozen into the table")
	}
	if _, err := svc.Apply(ctx, Patch{SMTPAddr: str("ui-relay:587")}, "admin:test", store.SettingsAudit{}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Seed(ctx, env); err != nil { // a restart with the old env
		t.Fatal(err)
	}
	if err := svc.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if got := svc.Current(); got.SMTPAddr != "ui-relay:587" || got.SMTPPassword != "envpass" || got.SessionHours != 10 {
		t.Fatalf("after re-seed = %+v; the dashboard value must win", got)
	}
	// Without a master key the secret is not seeded but keeps applying from the env base.
	be2 := &memBackend{rows: map[string][]byte{}}
	plain := New(be2, nil, env)
	skipped, err := plain.Seed(ctx, env)
	if err != nil || len(skipped) != 1 || skipped[0] != KeySMTPPassword {
		t.Fatalf("seed without key skipped=%v err=%v", skipped, err)
	}
	if err := plain.Load(ctx); err != nil || plain.Current().SMTPPassword != "envpass" {
		t.Fatalf("env secret fallback = %q, %v", plain.Current().SMTPPassword, err)
	}
}

func TestOnChangeRunsAfterEveryReloadAndUnknownKeysAreIgnored(t *testing.T) {
	ctx := context.Background()
	be := &memBackend{rows: map[string][]byte{"network.future_thing": []byte(`{"a":1}`)}}
	svc := New(be, newBox(t), Defaults())
	var seen []int
	svc.OnChange(func(s Snapshot) { seen = append(seen, s.SessionHours) })
	if err := svc.Load(ctx); err != nil {
		t.Fatalf("an unknown key must not fail the load: %v", err)
	}
	if _, err := svc.Apply(ctx, Patch{SessionHours: num(6)}, "admin:test", store.SettingsAudit{}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 3 || seen[2] != 6 {
		t.Fatalf("subscriber saw %v, want [8 8 6]", seen)
	}
}

func boolPtr(b bool) *bool { return &b }

func TestBackupSettingsRoundTripAndValidation(t *testing.T) {
	ctx := context.Background()
	be := &memBackend{rows: map[string][]byte{}}
	svc := New(be, newBox(t), Defaults())
	if d := svc.Current(); d.BackupEnabled || d.BackupTime != "02:00" || d.BackupRetentionCount != 14 {
		t.Fatalf("unexpected defaults: %+v", d)
	}

	if _, err := svc.Apply(ctx, Patch{
		BackupEnabled:        boolPtr(true),
		BackupTime:           str("03:45"),
		BackupDir:            str(`\\nas\backups\cendoryx`),
		BackupRetentionCount: num(30),
		BackupPassphrase:     str("hunter2-backup-pass"),
	}, "admin:test", store.SettingsAudit{}); err != nil {
		t.Fatalf("apply backup settings: %v", err)
	}
	if strings.Contains(string(be.rows[KeyBackupPassphrase]), "hunter2") {
		t.Fatalf("backup passphrase stored in plaintext: %s", be.rows[KeyBackupPassphrase])
	}
	pub, _ := json.Marshal(svc.Public())
	if strings.Contains(string(pub), "hunter2") || !svc.Public().BackupPassphraseSet || !svc.Public().BackupEnabled {
		t.Fatalf("public view mismatch: %s", pub)
	}

	reloaded := New(be, svc.box, Defaults())
	if err := reloaded.Load(ctx); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := reloaded.Current(); !got.BackupEnabled || got.BackupTime != "03:45" || got.BackupDir != `\\nas\backups\cendoryx` || got.BackupRetentionCount != 30 || got.BackupPassphrase != "hunter2-backup-pass" {
		t.Fatalf("reloaded = %+v", got)
	}

	for name, bad := range map[string]Patch{
		"empty time":       {BackupTime: str("")},
		"bad time hour":    {BackupTime: str("24:00")},
		"bad time min":     {BackupTime: str("12:60")},
		"bad time format":  {BackupTime: str("2:00")},
		"retention zero":   {BackupRetentionCount: num(0)},
		"retention high":   {BackupRetentionCount: num(366)},
		"dir newline":      {BackupDir: str("/tmp/a\nb")},
		"dir too long":     {BackupDir: str(strings.Repeat("a", 513))},
	} {
		var ve *ValidationError
		if _, err := svc.Apply(ctx, bad, "admin:test", store.SettingsAudit{}); !errors.As(err, &ve) {
			t.Errorf("%s: err = %v, want ValidationError", name, err)
		}
	}

	// Clearing passphrase works.
	if _, err := svc.Apply(ctx, Patch{BackupPassphrase: str("")}, "admin:test", store.SettingsAudit{}); err != nil {
		t.Fatalf("clear passphrase: %v", err)
	}
	if svc.Current().BackupPassphrase != "" || svc.Public().BackupPassphraseSet {
		t.Fatal("clearing backup passphrase failed")
	}
}
