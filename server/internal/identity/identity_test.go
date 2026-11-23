package identity

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

type memStore struct {
	rows map[string][]byte
}

func (m *memStore) ListInstanceSettings(context.Context) (map[string][]byte, error) {
	out := make(map[string][]byte, len(m.rows))
	for k, v := range m.rows {
		cp := make([]byte, len(v))
		copy(cp, v)
		out[k] = cp
	}
	return out, nil
}

func (m *memStore) PutInstanceSettings(_ context.Context, values map[string][]byte, _ string, _ store.SettingsAudit, onlyIfAbsent bool, _ time.Time) (int, error) {
	n := 0
	for k, v := range values {
		if _, exists := m.rows[k]; exists && onlyIfAbsent {
			continue
		}
		cp := make([]byte, len(v))
		copy(cp, v)
		m.rows[k] = cp
		n++
	}
	return n, nil
}

func testBox(t *testing.T) *secretbox.Box {
	t.Helper()
	k, err := secretbox.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	b, err := secretbox.New(k)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEnsureMintsSealedKeypairAndPersistsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	ms := &memStore{rows: map[string][]byte{}}
	box := testBox(t)
	now := time.Date(2026, 11, 23, 7, 0, 0, 0, time.UTC)

	h1 := &Holder{}
	id1, err := h1.Ensure(ctx, ms, box, "setup-wizard:admin@example.com", now)
	if err != nil {
		t.Fatalf("first Ensure: %v", err)
	}
	if !ids.IsUUID(id1.ID) {
		t.Fatalf("ID = %q, want canonical UUID", id1.ID)
	}
	if len(id1.PublicKey) != ed25519.PublicKeySize || len(id1.PrivateKey) != ed25519.PrivateKeySize {
		t.Fatalf("unexpected key lengths pub=%d priv=%d", len(id1.PublicKey), len(id1.PrivateKey))
	}
	if len(id1.Fingerprint) != 64 || id1.Fingerprint != Fingerprint(id1.PublicKey) {
		t.Fatalf("bad fingerprint %q", id1.Fingerprint)
	}
	sig := ed25519.Sign(id1.PrivateKey, []byte("hello-license"))
	if !ed25519.Verify(id1.PublicKey, []byte("hello-license"), sig) {
		t.Fatal("generated Ed25519 keypair failed sign/verify")
	}

	// Private key row in DB must be sealed, not raw seed/key.
	rawPriv := string(ms.rows[KeyPrivateKey])
	if !strings.Contains(rawPriv, `"sealed"`) {
		t.Fatalf("private key row missing sealed wrapper: %s", rawPriv)
	}
	seedB64 := base64.StdEncoding.EncodeToString(id1.PrivateKey.Seed())
	if strings.Contains(rawPriv, seedB64) {
		t.Fatal("private key row stored unencrypted seed")
	}

	// Public view never exposes private key material.
	pubJSON, err := json.Marshal(id1.Public())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(pubJSON), "private") || strings.Contains(string(pubJSON), seedB64) {
		t.Fatalf("public JSON leaked private data: %s", pubJSON)
	}

	// Restart (fresh Holder against same store and same master key) keeps identical identity.
	h2 := &Holder{}
	id2, err := h2.Ensure(ctx, ms, box, "server:startup", now.Add(time.Hour))
	if err != nil {
		t.Fatalf("restart Ensure: %v", err)
	}
	if id2.ID != id1.ID || id2.Fingerprint != id1.Fingerprint || !bytes.Equal(id2.PublicKey, id1.PublicKey) || !bytes.Equal(id2.PrivateKey, id1.PrivateKey) {
		t.Fatalf("identity changed across restart: got=%+v want=%+v", id2.Public(), id1.Public())
	}

	// Wrong master key must fail.
	if _, err := (&Holder{}).Ensure(ctx, ms, testBox(t), "server:startup", now); !errors.Is(err, secretbox.ErrWrongKey) {
		t.Fatalf("wrong master key err = %v, want ErrWrongKey", err)
	}

	// ReadPublic succeeds without a master key and matches Public().
	pubOnly, err := ReadPublic(ctx, ms)
	if err != nil {
		t.Fatalf("ReadPublic: %v", err)
	}
	if pubOnly != id1.Public() {
		t.Fatalf("ReadPublic = %+v, want %+v", pubOnly, id1.Public())
	}
}

func TestEnsurePreservesExistingInstanceID(t *testing.T) {
	ctx := context.Background()
	const existingUUID = "11111111-2222-4333-8444-555555555555"
	ms := &memStore{rows: map[string][]byte{
		KeyInstanceID: []byte(`"` + existingUUID + `"`),
	}}
	id, err := (&Holder{}).Ensure(ctx, ms, testBox(t), "server:startup", time.Now().UTC())
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if id.ID != existingUUID {
		t.Fatalf("ID = %q, want preserved %q", id.ID, existingUUID)
	}
	if len(id.PublicKey) != ed25519.PublicKeySize {
		t.Fatal("expected Ed25519 keypair to be minted for existing installation")
	}
}

func TestEnsureSeparateFreshInstallsGetDistinctIdentities(t *testing.T) {
	ctx := context.Background()
	box := testBox(t)
	now := time.Now().UTC()
	a, err := Ensure(ctx, &memStore{rows: map[string][]byte{}}, box, "setup", now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Ensure(ctx, &memStore{rows: map[string][]byte{}}, box, "setup", now)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == b.ID || a.Fingerprint == b.Fingerprint || bytes.Equal(a.PublicKey, b.PublicKey) {
		t.Fatalf("two fresh stores collided: a=%+v b=%+v", a.Public(), b.Public())
	}
}

func TestEnsureRejectsHalfKeypairState(t *testing.T) {
	ctx := context.Background()
	ms := &memStore{rows: map[string][]byte{
		KeyPublicKey: []byte(`"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="`),
	}}
	if _, err := Ensure(ctx, ms, testBox(t), "server:startup", time.Now().UTC()); err == nil {
		t.Fatal("expected error when public_key exists without private_key")
	}
}

func TestEnsurePostgresPersistenceAndFreshInstall(t *testing.T) {
	appURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if appURL == "" || migURL == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	pApp, err := store.Open(ctx, appURL)
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	defer pApp.Close()
	migPool, err := pgxpool.New(ctx, migURL)
	if err != nil {
		t.Fatalf("open mig: %v", err)
	}
	defer migPool.Close()

	// Snapshot and restore the identity keys so we leave the test DB as we found it.
	keys := []string{KeyInstanceID, KeyPublicKey, KeyPrivateKey}
	prev, err := pApp.ListInstanceSettings(ctx)
	if err != nil {
		t.Fatalf("list existing settings: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = migPool.Exec(bg, `DELETE FROM instance_settings WHERE key = ANY($1)`, keys)
		restore := map[string][]byte{}
		for _, k := range keys {
			if v, ok := prev[k]; ok {
				restore[k] = v
			}
		}
		if len(restore) > 0 {
			_, _ = pApp.PutInstanceSettings(bg, restore, "test:cleanup", store.SettingsAudit{}, false, time.Now().UTC())
		}
	})

	clearID := func() {
		if _, err := migPool.Exec(ctx, `DELETE FROM instance_settings WHERE key = ANY($1)`, keys); err != nil {
			t.Fatalf("clear identity keys: %v", err)
		}
	}

	clearID()
	box := testBox(t)
	h1 := &Holder{}
	id1, err := h1.Ensure(ctx, pApp, box, "setup-wizard:owner@test.local", time.Now().UTC())
	if err != nil {
		t.Fatalf("pg first Ensure: %v", err)
	}

	// Simulated server restart against same Postgres DB keeps same identity.
	h2 := &Holder{}
	id2, err := h2.Ensure(ctx, pApp, box, "server:startup", time.Now().UTC())
	if err != nil {
		t.Fatalf("pg restart Ensure: %v", err)
	}
	if id2.ID != id1.ID || id2.Fingerprint != id1.Fingerprint || !bytes.Equal(id2.PublicKey, id1.PublicKey) {
		t.Fatalf("pg identity mismatch across restart: %+v vs %+v", id2.Public(), id1.Public())
	}

	// Fresh DB (keys cleared) mints a brand new identity.
	clearID()
	id3, err := (&Holder{}).Ensure(ctx, pApp, box, "setup-wizard:new@test.local", time.Now().UTC())
	if err != nil {
		t.Fatalf("pg fresh Ensure: %v", err)
	}
	if id3.ID == id1.ID || id3.Fingerprint == id1.Fingerprint {
		t.Fatalf("fresh DB reused old identity %s", id1.ID)
	}
}
