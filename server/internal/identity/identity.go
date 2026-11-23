// Package identity manages the installation's persistent identity (pilot plan Task 10):
// an installation UUID (instance.id) and an Ed25519 keypair stored in instance_settings
// with the private seed encrypted via secretbox under the installation master key.
//
// Once created, the identity persists across restarts and backup/restore so offline
// licenses (Task 11) and License Server check-ins (Task 14) remain bound to this server.
package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

const (
	KeyInstanceID = "instance.id"
	KeyPublicKey  = "instance.public_key"
	KeyPrivateKey = "instance.private_key"
)

// Store matches store.PG's instance_settings persistence methods.
type Store interface {
	ListInstanceSettings(ctx context.Context) (map[string][]byte, error)
	PutInstanceSettings(ctx context.Context, values map[string][]byte, updatedBy string, audit store.SettingsAudit, onlyIfAbsent bool, now time.Time) (int, error)
}

// Identity holds the installation's ID and signing keypair.
type Identity struct {
	ID          string
	PublicKey   ed25519.PublicKey
	PrivateKey  ed25519.PrivateKey
	Fingerprint string
}

// Public is the redacted representation safe for API responses and logs.
type Public struct {
	InstanceID     string `json:"instance_id"`
	PublicKey      string `json:"public_key,omitempty"`
	KeyFingerprint string `json:"key_fingerprint,omitempty"`
}

// Public returns the redacted installation identity. Private key material never leaves.
func (id Identity) Public() Public {
	pubB64 := ""
	if len(id.PublicKey) > 0 {
		pubB64 = base64.StdEncoding.EncodeToString(id.PublicKey)
	}
	return Public{
		InstanceID:     id.ID,
		PublicKey:      pubB64,
		KeyFingerprint: id.Fingerprint,
	}
}

// ReadPublic reads instance.id and instance.public_key from st without decrypting
// instance.private_key, allowing offline tools (like license activation) to verify
// identity binding without needing the master key.
func ReadPublic(ctx context.Context, st Store) (Public, error) {
	rows, err := st.ListInstanceSettings(ctx)
	if err != nil {
		return Public{}, fmt.Errorf("read installation identity: %w", err)
	}
	idStr, hasID, err := parseUUIDSetting(rows[KeyInstanceID])
	if err != nil {
		return Public{}, fmt.Errorf("invalid %s: %w", KeyInstanceID, err)
	}
	if !hasID {
		return Public{}, nil
	}
	out := Public{InstanceID: idStr}
	if rawPub, ok := rows[KeyPublicKey]; ok {
		var pubB64 string
		if err := json.Unmarshal(rawPub, &pubB64); err != nil {
			return Public{}, fmt.Errorf("decode %s: %w", KeyPublicKey, err)
		}
		pubBytes, err := base64.StdEncoding.DecodeString(pubB64)
		if err != nil || len(pubBytes) != ed25519.PublicKeySize {
			return Public{}, fmt.Errorf("invalid %s length or encoding", KeyPublicKey)
		}
		out.PublicKey = pubB64
		out.KeyFingerprint = Fingerprint(ed25519.PublicKey(pubBytes))
	}
	return out, nil
}

// Fingerprint returns the SHA-256 hex digest of an Ed25519 public key.
func Fingerprint(pub ed25519.PublicKey) string {
	if len(pub) != ed25519.PublicKeySize {
		return ""
	}
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])
}

// Holder keeps the loaded installation identity thread-safely for HTTP handlers and workers.
type Holder struct {
	mu sync.RWMutex
	id Identity
}

// Current returns a copy of the loaded identity.
func (h *Holder) Current() Identity {
	if h == nil {
		return Identity{}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return cloneIdentity(h.id)
}

// Set replaces the held identity.
func (h *Holder) Set(id Identity) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.id = cloneIdentity(id)
	h.mu.Unlock()
}

// Ensure loads or creates the installation identity in st and stores it in h.
func (h *Holder) Ensure(ctx context.Context, st Store, box *secretbox.Box, actor string, now time.Time) (Identity, error) {
	id, err := Ensure(ctx, st, box, actor, now)
	if err != nil {
		return Identity{}, err
	}
	h.Set(id)
	return cloneIdentity(id), nil
}

// Ensure guarantees instance.id (and when box != nil, an Ed25519 keypair) exist in
// instance_settings and returns the canonical persisted identity. Concurrent callers
// write with onlyIfAbsent and re-read so every process converges on the same rows.
func Ensure(ctx context.Context, st Store, box *secretbox.Box, actor string, now time.Time) (Identity, error) {
	rows, err := st.ListInstanceSettings(ctx)
	if err != nil {
		return Identity{}, fmt.Errorf("read installation identity: %w", err)
	}

	toWrite := map[string][]byte{}
	existingID, hasID, err := parseUUIDSetting(rows[KeyInstanceID])
	if err != nil {
		return Identity{}, fmt.Errorf("invalid %s: %w", KeyInstanceID, err)
	}
	if !hasID {
		newID, err := newUUIDv4()
		if err != nil {
			return Identity{}, fmt.Errorf("generate instance id: %w", err)
		}
		existingID = newID
		toWrite[KeyInstanceID] = mustJSONString(newID)
	}

	_, hasPub := rows[KeyPublicKey]
	_, hasPriv := rows[KeyPrivateKey]
	if hasPub != hasPriv {
		return Identity{}, errors.New("corrupt installation keypair state in instance_settings")
	}

	if !hasPub && box != nil {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return Identity{}, fmt.Errorf("generate installation keypair: %w", err)
		}
		sealed, err := box.Seal(priv.Seed(), KeyPrivateKey)
		if err != nil {
			return Identity{}, fmt.Errorf("seal installation private key: %w", err)
		}
		toWrite[KeyPublicKey] = mustJSONString(base64.StdEncoding.EncodeToString(pub))
		toWrite[KeyPrivateKey], err = json.Marshal(sealedWrapper{Sealed: sealed})
		if err != nil {
			return Identity{}, err
		}
	}

	if len(toWrite) > 0 {
		if _, err := st.PutInstanceSettings(ctx, toWrite, actor, store.SettingsAudit{}, true, now); err != nil {
			return Identity{}, fmt.Errorf("persist installation identity: %w", err)
		}
		rows, err = st.ListInstanceSettings(ctx)
		if err != nil {
			return Identity{}, fmt.Errorf("reload installation identity: %w", err)
		}
	}

	return loadFromRows(rows, box, existingID)
}

type sealedWrapper struct {
	Sealed string `json:"sealed"`
}

func loadFromRows(rows map[string][]byte, box *secretbox.Box, fallbackID string) (Identity, error) {
	idStr, hasID, err := parseUUIDSetting(rows[KeyInstanceID])
	if err != nil {
		return Identity{}, fmt.Errorf("invalid %s: %w", KeyInstanceID, err)
	}
	if !hasID {
		idStr = fallbackID
	}
	out := Identity{ID: idStr}

	rawPub, hasPub := rows[KeyPublicKey]
	rawPriv, hasPriv := rows[KeyPrivateKey]
	if !hasPub && !hasPriv {
		return out, nil
	}
	if hasPub != hasPriv {
		return Identity{}, errors.New("corrupt installation keypair state in instance_settings")
	}

	var pubB64 string
	if err := json.Unmarshal(rawPub, &pubB64); err != nil {
		return Identity{}, fmt.Errorf("decode %s: %w", KeyPublicKey, err)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return Identity{}, fmt.Errorf("invalid %s length or encoding", KeyPublicKey)
	}
	pub := ed25519.PublicKey(pubBytes)

	var sw sealedWrapper
	if err := json.Unmarshal(rawPriv, &sw); err != nil || sw.Sealed == "" {
		return Identity{}, fmt.Errorf("decode %s: missing sealed payload", KeyPrivateKey)
	}
	if box == nil {
		return Identity{}, fmt.Errorf("%s is encrypted but no master key is configured", KeyPrivateKey)
	}
	plain, err := box.Open(sw.Sealed, KeyPrivateKey)
	if err != nil {
		return Identity{}, fmt.Errorf("open %s: %w", KeyPrivateKey, err)
	}

	var priv ed25519.PrivateKey
	switch len(plain) {
	case ed25519.SeedSize:
		priv = ed25519.NewKeyFromSeed(plain)
	case ed25519.PrivateKeySize:
		priv = ed25519.PrivateKey(plain)
	default:
		return Identity{}, fmt.Errorf("unexpected decrypted %s size %d", KeyPrivateKey, len(plain))
	}
	if derived, ok := priv.Public().(ed25519.PublicKey); !ok || !derived.Equal(pub) {
		return Identity{}, errors.New("installation public and private keys do not match")
	}

	out.PublicKey = pub
	out.PrivateKey = priv
	out.Fingerprint = Fingerprint(pub)
	return out, nil
}

func parseUUIDSetting(raw []byte) (string, bool, error) {
	if len(raw) == 0 {
		return "", false, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false, err
	}
	if s == "" {
		return "", false, nil
	}
	n := ids.Normalize(s)
	if !ids.IsUUID(n) {
		return "", false, fmt.Errorf("%q is not a UUID", s)
	}
	return n, true, nil
}

func newUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func mustJSONString(s string) []byte {
	b, _ := json.Marshal(s)
	return b
}

func cloneIdentity(in Identity) Identity {
	out := Identity{ID: in.ID, Fingerprint: in.Fingerprint}
	if len(in.PublicKey) > 0 {
		out.PublicKey = append(ed25519.PublicKey(nil), in.PublicKey...)
	}
	if len(in.PrivateKey) > 0 {
		out.PrivateKey = append(ed25519.PrivateKey(nil), in.PrivateKey...)
	}
	return out
}
