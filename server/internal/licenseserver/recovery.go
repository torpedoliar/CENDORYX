package licenseserver

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"golang.org/x/crypto/argon2"
)

const recoverySealLabel = "cendoryx-license-recovery-v1"

// RecoveryKeyEntry holds one authority Ed25519 key inside a decrypted recovery pack.
type RecoveryKeyEntry struct {
	KeyID          string     `json:"key_id"`
	PublicKey      string     `json:"public_key"`
	PrivateSeedB64 string     `json:"private_seed_b64"`
	Active         bool       `json:"active"`
	State          string     `json:"state,omitempty"`
	MinMDMVersion  string     `json:"min_mdm_version,omitempty"`
	PreparedAt     *time.Time `json:"prepared_at,omitempty"`
	ActivatedAt    *time.Time `json:"activated_at,omitempty"`
	RetiredAt      *time.Time `json:"retired_at,omitempty"`
	RevokedAt      *time.Time `json:"revoked_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// RecoveryPackPayload is the plaintext structure sealed into an encrypted recovery pack.
type RecoveryPackPayload struct {
	FormatVersion int                `json:"format_version"`
	CreatedAt     time.Time          `json:"created_at"`
	PublicURL     string             `json:"public_url,omitempty"`
	Keys          []RecoveryKeyEntry `json:"keys"`
}

type sealedRecoveryPack struct {
	Version    int    `json:"v"`
	Kind       string `json:"kind"`
	Salt       string `json:"salt"`
	Ciphertext string `json:"ciphertext"`
}

// SealRecoveryPack encrypts all authority private seeds with Argon2id + AES-256-GCM under passphrase.
func SealRecoveryPack(payload RecoveryPackPayload, passphrase string) ([]byte, error) {
	if len(passphrase) < 12 {
		return nil, errors.New("recovery passphrase must be at least 12 characters")
	}
	if len(payload.Keys) == 0 {
		return nil, errors.New("recovery pack requires at least one authority key")
	}
	payload.FormatVersion = 1
	plain, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key := argon2.IDKey([]byte(passphrase), salt, 1, 64*1024, 1, secretbox.KeySize)
	box, err := secretbox.New(key)
	if err != nil {
		return nil, err
	}
	ct, err := box.Seal(plain, recoverySealLabel)
	if err != nil {
		return nil, err
	}
	out, err := json.MarshalIndent(sealedRecoveryPack{
		Version:    1,
		Kind:       "cendoryx-license-recovery-pack",
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Ciphertext: ct,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// OpenRecoveryPack decrypts and validates an encrypted recovery pack.
func OpenRecoveryPack(data []byte, passphrase string) (RecoveryPackPayload, error) {
	if passphrase == "" {
		return RecoveryPackPayload{}, errors.New("recovery passphrase is required")
	}
	var env sealedRecoveryPack
	if err := json.Unmarshal(data, &env); err != nil {
		return RecoveryPackPayload{}, fmt.Errorf("invalid recovery pack format: %w", err)
	}
	if env.Version != 1 || env.Kind != "cendoryx-license-recovery-pack" || env.Salt == "" || env.Ciphertext == "" {
		return RecoveryPackPayload{}, errors.New("unsupported recovery pack envelope")
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil || len(salt) != 16 {
		return RecoveryPackPayload{}, errors.New("invalid recovery pack salt")
	}
	key := argon2.IDKey([]byte(passphrase), salt, 1, 64*1024, 1, secretbox.KeySize)
	box, err := secretbox.New(key)
	if err != nil {
		return RecoveryPackPayload{}, err
	}
	plain, err := box.Open(env.Ciphertext, recoverySealLabel)
	if err != nil {
		return RecoveryPackPayload{}, errors.New("wrong recovery passphrase or corrupted recovery pack")
	}
	var payload RecoveryPackPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return RecoveryPackPayload{}, fmt.Errorf("invalid decrypted recovery payload: %w", err)
	}
	if payload.FormatVersion != 1 || len(payload.Keys) == 0 {
		return RecoveryPackPayload{}, errors.New("recovery pack contains no authority keys")
	}
	activeCount := 0
	seen := make(map[string]bool, len(payload.Keys))
	for i, k := range payload.Keys {
		keyID := strings.TrimSpace(k.KeyID)
		if keyID == "" || len(keyID) > 64 {
			return RecoveryPackPayload{}, errors.New("recovery pack entry has invalid key_id")
		}
		if seen[keyID] {
			return RecoveryPackPayload{}, fmt.Errorf("recovery pack contains duplicate key_id %q", keyID)
		}
		seen[keyID] = true
		payload.Keys[i].KeyID = keyID
		pubRaw, err := base64.StdEncoding.DecodeString(k.PublicKey)
		if err != nil || len(pubRaw) != ed25519.PublicKeySize {
			return RecoveryPackPayload{}, fmt.Errorf("recovery pack key %s has invalid public key", keyID)
		}
		seed, err := base64.StdEncoding.DecodeString(k.PrivateSeedB64)
		if err != nil || len(seed) != ed25519.SeedSize {
			return RecoveryPackPayload{}, fmt.Errorf("recovery pack key %s has invalid private seed", keyID)
		}
		priv := ed25519.NewKeyFromSeed(seed)
		if derived, ok := priv.Public().(ed25519.PublicKey); !ok || !derived.Equal(ed25519.PublicKey(pubRaw)) {
			return RecoveryPackPayload{}, fmt.Errorf("recovery pack key %s public/private mismatch", keyID)
		}
		state := strings.TrimSpace(k.State)
		if state == "" {
			if k.Active {
				state = KeyStateActive
			} else {
				state = KeyStateRetired
			}
		} else {
			if !ValidKeyState(state) {
				return RecoveryPackPayload{}, fmt.Errorf("recovery pack key %s has invalid state %q", keyID, state)
			}
			if (state == KeyStateActive) != k.Active {
				return RecoveryPackPayload{}, fmt.Errorf("recovery pack key %s has inconsistent active=%v and state=%q", keyID, k.Active, state)
			}
		}
		payload.Keys[i].State = state
		if k.Active {
			activeCount++
		}
	}
	if activeCount != 1 {
		return RecoveryPackPayload{}, errors.New("recovery pack must designate exactly one active key")
	}
	return payload, nil
}

// isUnreadableSealedSetting reports whether a server setting row holds an encrypted
// secret that cannot be opened with box.
func isUnreadableSealedSetting(key string, raw []byte, box *secretbox.Box) bool {
	if len(raw) == 0 {
		return false
	}
	knownEncrypted := key == SettingSMTPPassword || key == SettingTelegramBotToken || key == SettingBackupPassphrase
	var sw sealedSetting
	if err := json.Unmarshal(raw, &sw); err != nil {
		return knownEncrypted
	}
	if sw.Sealed == "" {
		return false
	}
	if box == nil {
		return true
	}
	_, err := box.Open(sw.Sealed, "ls_setting:"+key)
	return err != nil
}
