package licenseserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

type loadedKey struct {
	info AuthorityKeyInfo
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

// Authority manages encrypted Ed25519 signing keys and signs v2 licenses.
type Authority struct {
	mu       sync.RWMutex
	store    Store
	box      *secretbox.Box
	activeID string
	keys     map[string]loadedKey
}

// NewAuthorityForRecovery constructs an Authority without reading or decrypting existing
// database keys, allowing disaster recovery under a new master key before ImportRecoveryPack.
func NewAuthorityForRecovery(st Store, box *secretbox.Box) (*Authority, error) {
	if st == nil {
		return nil, errors.New("store is required for license authority recovery")
	}
	if box == nil {
		return nil, errors.New("master key is required for license authority recovery")
	}
	return &Authority{
		store: st,
		box:   box,
		keys:  make(map[string]loadedKey),
	}, nil
}

// LoadOrInitAuthority loads existing encrypted authority keys from store, or generates k1
// on a fresh database. If box cannot decrypt a stored private key, it fails closed.
func LoadOrInitAuthority(ctx context.Context, st Store, box *secretbox.Box, now time.Time) (*Authority, error) {
	if box == nil {
		return nil, errors.New("master key is required for license authority")
	}
	a := &Authority{
		store: st,
		box:   box,
		keys:  make(map[string]loadedKey),
	}
	recs, err := st.ListAuthorityKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("list authority keys: %w", err)
	}
	if len(recs) == 0 {
		rec, lk, err := a.generateKey("k1", true, now)
		if err != nil {
			return nil, err
		}
		if err := st.CreateAuthorityKey(ctx, rec); err != nil {
			// Concurrent init race: reload once before failing.
			recs, rerr := st.ListAuthorityKeys(ctx)
			if rerr != nil || len(recs) == 0 {
				return nil, fmt.Errorf("create initial authority key: %w", err)
			}
			if err := a.loadAll(recs); err != nil {
				return nil, err
			}
			return a, nil
		}
		a.keys[rec.KeyID] = lk
		a.activeID = rec.KeyID
		return a, nil
	}
	if err := a.loadAll(recs); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *Authority) loadAll(recs []AuthorityKeyRecord) error {
	loaded := make(map[string]loadedKey, len(recs))
	var active string
	for _, r := range recs {
		pubRaw, err := base64.StdEncoding.DecodeString(r.PublicKey)
		if err != nil || len(pubRaw) != ed25519.PublicKeySize {
			return fmt.Errorf("authority key %s has invalid public key", r.KeyID)
		}
		seed, err := a.box.Open(r.PrivateKeySealed, authorityKeyLabel(r.KeyID))
		if err != nil {
			return fmt.Errorf("open authority key %s: %w", r.KeyID, err)
		}
		if len(seed) != ed25519.SeedSize {
			return fmt.Errorf("authority key %s decrypted seed has unexpected size %d", r.KeyID, len(seed))
		}
		priv := ed25519.NewKeyFromSeed(seed)
		pub := ed25519.PublicKey(pubRaw)
		if derived, ok := priv.Public().(ed25519.PublicKey); !ok || !derived.Equal(pub) {
			return fmt.Errorf("authority key %s public/private mismatch", r.KeyID)
		}
		loaded[r.KeyID] = loadedKey{
			info: AuthorityKeyInfo{
				KeyID:     r.KeyID,
				PublicKey: r.PublicKey,
				Active:    r.Active,
				CreatedAt: r.CreatedAt,
			},
			pub:  pub,
			priv: priv,
		}
		if r.Active {
			active = r.KeyID
		}
	}
	if active == "" {
		return errors.New("no active authority signing key")
	}
	a.mu.Lock()
	a.keys = loaded
	a.activeID = active
	a.mu.Unlock()
	return nil
}

func (a *Authority) generateKey(keyID string, active bool, now time.Time) (AuthorityKeyRecord, loadedKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return AuthorityKeyRecord{}, loadedKey{}, fmt.Errorf("generate authority key: %w", err)
	}
	sealed, err := a.box.Seal(priv.Seed(), authorityKeyLabel(keyID))
	if err != nil {
		return AuthorityKeyRecord{}, loadedKey{}, fmt.Errorf("seal authority key: %w", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	rec := AuthorityKeyRecord{
		KeyID:            keyID,
		PublicKey:        pubB64,
		PrivateKeySealed: sealed,
		Active:           active,
		CreatedAt:        now.UTC(),
	}
	lk := loadedKey{
		info: AuthorityKeyInfo{
			KeyID:     keyID,
			PublicKey: pubB64,
			Active:    active,
			CreatedAt: rec.CreatedAt,
		},
		pub:  pub,
		priv: priv,
	}
	return rec, lk, nil
}

func authorityKeyLabel(keyID string) string {
	return "license_authority/" + keyID
}

func (a *Authority) signCheckInResponse(req CheckInRequest, resp *CheckInResponse) error {
	a.mu.RLock()
	defer a.mu.RUnlock()
	resp.KeyID = a.activeID
	b, err := resp.signingBytes(req)
	if err != nil {
		return err
	}
	resp.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(a.keys[a.activeID].priv, b))
	return nil
}

func (a *Authority) ActiveKeyID() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.activeID
}

func (a *Authority) KeyRing() license.KeyRing {
	a.mu.RLock()
	defer a.mu.RUnlock()
	ring := make(license.KeyRing, len(a.keys))
	for id, k := range a.keys {
		ring[id] = append(ed25519.PublicKey(nil), k.pub...)
	}
	return ring
}

func (a *Authority) PublicKeys() []AuthorityKeyInfo {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]AuthorityKeyInfo, 0, len(a.keys))
	for _, k := range a.keys {
		out = append(out, k.info)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].KeyID < out[j].KeyID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// RotateKey creates the next numbered authority key (k2, k3, ...) and marks it active.
func (a *Authority) RotateKey(ctx context.Context, now time.Time) (AuthorityKeyRecord, error) {
	a.mu.Lock()
	nextID := nextAuthorityKeyID(a.keys)
	rec, lk, err := a.generateKey(nextID, true, now)
	a.mu.Unlock()
	if err != nil {
		return AuthorityKeyRecord{}, err
	}
	if err := a.store.RotateAuthorityKey(ctx, rec); err != nil {
		return AuthorityKeyRecord{}, fmt.Errorf("persist rotated key: %w", err)
	}
	a.mu.Lock()
	for id, existing := range a.keys {
		existing.info.Active = false
		a.keys[id] = existing
	}
	a.keys[rec.KeyID] = lk
	a.activeID = rec.KeyID
	a.mu.Unlock()
	return rec, nil
}

// ExportRecoveryPack seals all authority keys (active and archived) under passphrase.
func (a *Authority) ExportRecoveryPack(passphrase, publicURL string, now time.Time) ([]byte, error) {
	a.mu.RLock()
	entries := make([]RecoveryKeyEntry, 0, len(a.keys))
	for _, k := range a.keys {
		entries = append(entries, RecoveryKeyEntry{
			KeyID:          k.info.KeyID,
			PublicKey:      k.info.PublicKey,
			PrivateSeedB64: base64.StdEncoding.EncodeToString(k.priv.Seed()),
			Active:         k.info.Active,
			CreatedAt:      k.info.CreatedAt,
		})
	}
	a.mu.RUnlock()
	sort.Slice(entries, func(i, j int) bool { return entries[i].KeyID < entries[j].KeyID })
	return SealRecoveryPack(RecoveryPackPayload{
		FormatVersion: 1,
		CreatedAt:     now.UTC(),
		PublicURL:     strings.TrimSpace(publicURL),
		Keys:          entries,
	}, passphrase)
}

// RecoveryOptions controls how ImportRecoveryPackWithOptions handles existing secrets
// encrypted under an unreachable previous master key.
type RecoveryOptions struct {
	ResetUnreadableSecrets bool
}

// RecoveryReport summarizes a committed recovery pack import without exposing secret values.
type RecoveryReport struct {
	Payload         RecoveryPackPayload
	ResetOperators  []string
	ClearedSettings []string
}

// ImportRecoveryPack decrypts data with passphrase, re-seals all authority private seeds
// under this installation's master key (a.box), persists them atomically, and reloads memory.
func (a *Authority) ImportRecoveryPack(ctx context.Context, data []byte, passphrase string, now time.Time) (RecoveryPackPayload, error) {
	rep, err := a.ImportRecoveryPackWithOptions(ctx, data, passphrase, RecoveryOptions{}, now)
	if err != nil {
		return RecoveryPackPayload{}, err
	}
	return rep.Payload, nil
}

// ImportRecoveryPackWithOptions validates data and passphrase before opening any DB transaction,
// re-seals all authority seeds under a.box, atomically replaces authority keys in-place (preserving
// license_issued foreign keys) and optionally clears unreadable operator TOTP/settings when
// opts.ResetUnreadableSecrets is true, then reloads memory after commit.
func (a *Authority) ImportRecoveryPackWithOptions(ctx context.Context, data []byte, passphrase string, opts RecoveryOptions, now time.Time) (RecoveryReport, error) {
	if a == nil || a.box == nil || a.store == nil {
		return RecoveryReport{}, errors.New("authority recovery requires store and master key")
	}
	payload, err := OpenRecoveryPack(data, passphrase)
	if err != nil {
		return RecoveryReport{}, err
	}
	recs := make([]AuthorityKeyRecord, 0, len(payload.Keys))
	for _, k := range payload.Keys {
		seed, err := base64.StdEncoding.DecodeString(k.PrivateSeedB64)
		if err != nil {
			return RecoveryReport{}, err
		}
		sealed, err := a.box.Seal(seed, authorityKeyLabel(k.KeyID))
		if err != nil {
			return RecoveryReport{}, fmt.Errorf("re-seal authority key %s: %w", k.KeyID, err)
		}
		recs = append(recs, AuthorityKeyRecord{
			KeyID:            k.KeyID,
			PublicKey:        k.PublicKey,
			PrivateKeySealed: sealed,
			Active:           k.Active,
			CreatedAt:        k.CreatedAt,
		})
	}
	resetReport, err := a.store.RecoverAuthorityAndSecrets(ctx, recs, a.box, opts.ResetUnreadableSecrets, now)
	if err != nil {
		return RecoveryReport{}, err
	}
	allRecs, err := a.store.ListAuthorityKeys(ctx)
	if err != nil {
		return RecoveryReport{}, fmt.Errorf("reload authority keys after commit: %w", err)
	}
	if err := a.loadAll(allRecs); err != nil {
		return RecoveryReport{}, err
	}
	return RecoveryReport{
		Payload:         payload,
		ResetOperators:  resetReport.ResetOperators,
		ClearedSettings: resetReport.ClearedSettings,
	}, nil
}

func nextAuthorityKeyID(existing map[string]loadedKey) string {
	maxN := 0
	for id := range existing {
		if strings.HasPrefix(id, "k") {
			if n, err := strconv.Atoi(id[1:]); err == nil && n > maxN {
				maxN = n
			}
		}
	}
	return fmt.Sprintf("k%d", maxN+1)
}

// SignLicenseV2 signs a format_version=2 license bound to instanceID and fingerprint using the active authority key.
func (a *Authority) SignLicenseV2(instanceID, fingerprint string, seats int, edition, term string, months, maintenanceMonths int, now time.Time) (license.File, []byte, string, error) {
	normID := ids.Normalize(instanceID)
	if !ids.IsUUID(normID) {
		return license.File{}, nil, "", errors.New("instance_id must be a canonical UUID")
	}
	fp := strings.ToLower(strings.TrimSpace(fingerprint))
	if len(fp) != 64 {
		return license.File{}, nil, "", errors.New("key_fingerprint must be 64 hex chars")
	}
	if seats < 1 || seats > 1_000_000 {
		return license.File{}, nil, "", errors.New("seats must be 1..1000000")
	}
	if !license.Editions[edition] {
		return license.File{}, nil, "", fmt.Errorf("unknown edition %q", edition)
	}
	if !license.Terms[term] {
		return license.File{}, nil, "", fmt.Errorf("unknown term %q", term)
	}

	a.mu.RLock()
	keyID := a.activeID
	lk, ok := a.keys[keyID]
	a.mu.RUnlock()
	if !ok {
		return license.File{}, nil, "", errors.New("no active authority key loaded")
	}

	issued := now.UTC()
	lp := license.Payload{
		FormatVersion:          2,
		InstanceID:             normID,
		InstanceKeyFingerprint: fp,
		KeyID:                  keyID,
		Seats:                  seats,
		Edition:                edition,
		Term:                   term,
		IssuedAt:               issued,
	}
	if term == "perpetual" {
		if maintenanceMonths < 0 || maintenanceMonths > 120 {
			return license.File{}, nil, "", errors.New("maintenance_months must be between 1 and 120")
		}
		if maintenanceMonths == 0 {
			maintenanceMonths = 12
		}
		m := issued.AddDate(0, maintenanceMonths, 0)
		lp.MaintenanceUntil = &m
	} else {
		if months < 0 || months > 120 {
			return license.File{}, nil, "", errors.New("months must be between 1 and 120")
		}
		if months == 0 {
			if term == "monthly" {
				months = 1
			} else {
				months = 12
			}
		}
		e := issued.AddDate(0, months, 0)
		lp.ExpiresAt = &e
	}

	canonical, err := json.Marshal(lp)
	if err != nil {
		return license.File{}, nil, "", err
	}
	sig := ed25519.Sign(lk.priv, canonical)
	lf := license.File{
		License:   lp,
		Signature: base64.StdEncoding.EncodeToString(sig),
	}
	raw, err := json.MarshalIndent(lf, "", "  ")
	if err != nil {
		return license.File{}, nil, "", err
	}
	return lf, raw, keyID, nil
}
