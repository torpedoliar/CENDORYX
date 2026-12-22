package licenseserver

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
	info   AuthorityKeyInfo
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
	sealed string
}

// Authority manages encrypted Ed25519 signing keys and signs v2 licenses.
type Authority struct {
	mu       sync.RWMutex
	opMu     sync.Mutex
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
		rec, lk, err := a.generateKey("k1", KeyStateActive, "", now)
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

func authorityKeyInfoFromRecord(r AuthorityKeyRecord) AuthorityKeyInfo {
	r = normalizeAuthorityKeyRecord(r)
	return AuthorityKeyInfo{
		KeyID:         r.KeyID,
		PublicKey:     r.PublicKey,
		Active:        r.Active,
		State:         r.State,
		MinMDMVersion: r.MinMDMVersion,
		PreparedAt:    r.PreparedAt,
		ActivatedAt:   r.ActivatedAt,
		RetiredAt:     r.RetiredAt,
		RevokedAt:     r.RevokedAt,
		CreatedAt:     r.CreatedAt,
	}
}

func (a *Authority) loadAll(recs []AuthorityKeyRecord) error {
	loaded := make(map[string]loadedKey, len(recs))
	var active string
	for _, r := range recs {
		r = normalizeAuthorityKeyRecord(r)
		pubRaw, err := base64.StdEncoding.DecodeString(r.PublicKey)
		if err != nil || len(pubRaw) != ed25519.PublicKeySize {
			return fmt.Errorf("authority key %s has invalid public key", r.KeyID)
		}
		seed, err := a.box.Open(r.PrivateKeySealed, authorityKeyLabel(r.KeyID))
		if err != nil {
			return fmt.Errorf("open authority key %s: %w", r.KeyID, err)
		}
		if len(seed) != ed25519.SeedSize {
			clear(seed)
			return fmt.Errorf("authority key %s decrypted seed has unexpected size %d", r.KeyID, len(seed))
		}
		priv := ed25519.NewKeyFromSeed(seed)
		clear(seed)
		pub := ed25519.PublicKey(pubRaw)
		if derived, ok := priv.Public().(ed25519.PublicKey); !ok || !derived.Equal(pub) {
			clear(priv)
			return fmt.Errorf("authority key %s public/private mismatch", r.KeyID)
		}
		// Never retain plaintext private keys in memory for non-active keys (staged, retired, revoked).
		if r.State != KeyStateActive {
			clear(priv)
			priv = nil
		}
		loaded[r.KeyID] = loadedKey{
			info:   authorityKeyInfoFromRecord(r),
			pub:    pub,
			priv:   priv,
			sealed: r.PrivateKeySealed,
		}
		if r.State == KeyStateActive {
			if active != "" {
				return errors.New("multiple active authority signing keys")
			}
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

func (a *Authority) generateKey(keyID, state, minMDMVersion string, now time.Time) (AuthorityKeyRecord, loadedKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return AuthorityKeyRecord{}, loadedKey{}, fmt.Errorf("generate authority key: %w", err)
	}
	sealed, err := a.box.Seal(priv.Seed(), authorityKeyLabel(keyID))
	if err != nil {
		clear(priv)
		return AuthorityKeyRecord{}, loadedKey{}, fmt.Errorf("seal authority key: %w", err)
	}
	nowUTC := now.UTC()
	state = normalizeKeyState(state, state == KeyStateActive)
	active := state == KeyStateActive
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	rec := AuthorityKeyRecord{
		KeyID:            keyID,
		PublicKey:        pubB64,
		PrivateKeySealed: sealed,
		Active:           active,
		State:            state,
		MinMDMVersion:    strings.TrimSpace(minMDMVersion),
		CreatedAt:        nowUTC,
	}
	switch state {
	case KeyStateStaged:
		t := nowUTC
		rec.PreparedAt = &t
	case KeyStateActive:
		t := nowUTC
		rec.ActivatedAt = &t
	case KeyStateRetired:
		t := nowUTC
		rec.RetiredAt = &t
	case KeyStateRevoked:
		t := nowUTC
		rec.RevokedAt = &t
	}
	if state != KeyStateActive {
		clear(priv)
		priv = nil
	}
	lk := loadedKey{
		info:   authorityKeyInfoFromRecord(rec),
		pub:    pub,
		priv:   priv,
		sealed: sealed,
	}
	return rec, lk, nil
}

func authorityKeyLabel(keyID string) string {
	return "license_authority/" + keyID
}

func (a *Authority) signCheckInResponse(req CheckInRequest, resp *CheckInResponse) error {
	a.mu.RLock()
	lk, ok := a.keys[a.activeID]
	if !ok || lk.info.State != KeyStateActive || !lk.info.Active || len(lk.priv) != ed25519.PrivateKeySize {
		a.mu.RUnlock()
		return errors.New("no active authority key loaded")
	}
	resp.KeyID = a.activeID
	b, err := resp.signingBytes(req)
	if err != nil {
		a.mu.RUnlock()
		return err
	}
	sig := ed25519.Sign(lk.priv, b)
	a.mu.RUnlock()
	resp.Signature = base64.StdEncoding.EncodeToString(sig)
	return nil
}

// signRegistrationResponse signs the acknowledgement with the active authority key, binding
// the request and the persisted installation inside domain cendoryx/registration-response/v1.
func (a *Authority) SignRegistrationResponse(req RegistrationRequest, resp *RegistrationResponse) error {
	a.mu.RLock()
	lk, ok := a.keys[a.activeID]
	if !ok || lk.info.State != KeyStateActive || !lk.info.Active || len(lk.priv) != ed25519.PrivateKeySize {
		a.mu.RUnlock()
		return errors.New("no active authority key loaded")
	}
	resp.KeyID = a.activeID
	b, err := resp.signingBytes(req)
	if err != nil {
		a.mu.RUnlock()
		return err
	}
	sig := ed25519.Sign(lk.priv, b)
	a.mu.RUnlock()
	resp.Signature = base64.StdEncoding.EncodeToString(sig)
	return nil
}

// signWithActive reads the active key id and signs b while holding one read lock, so the id
// reported to the caller is always the id of the key that produced the signature, even if a
// rotation happens concurrently.
func (a *Authority) signWithActive(b func(keyID string) ([]byte, error)) (string, string, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	lk, ok := a.keys[a.activeID]
	if !ok || lk.info.State != KeyStateActive || !lk.info.Active || len(lk.priv) != ed25519.PrivateKeySize {
		return "", "", errors.New("no active authority key loaded")
	}
	keyID := a.activeID
	raw, err := b(keyID)
	if err != nil {
		return "", "", err
	}
	return keyID, base64.StdEncoding.EncodeToString(ed25519.Sign(lk.priv, raw)), nil
}

// SignTaskPollResponse signs a poll answer under the task-poll domain. The key id is part of
// the signed bytes, so the bytes are built with the id read under the same lock that signs.
func (a *Authority) SignTaskPollResponse(req TaskPollRequest, resp *TaskPollResponse) error {
	keyID, sig, err := a.signWithActive(func(keyID string) ([]byte, error) {
		resp.KeyID = keyID
		return resp.signingBytes(req)
	})
	if err != nil {
		return err
	}
	resp.KeyID, resp.Signature = keyID, sig
	return nil
}

// SignTaskReportResponse signs a report acknowledgement under the task-report domain.
func (a *Authority) SignTaskReportResponse(req TaskReportRequest, resp *TaskReportResponse) error {
	keyID, sig, err := a.signWithActive(func(keyID string) ([]byte, error) {
		resp.KeyID = keyID
		return resp.signingBytes(req)
	})
	if err != nil {
		return err
	}
	resp.KeyID, resp.Signature = keyID, sig
	return nil
}

// NextKeyID returns the next sequential authority key ID that PrepareKey or RotateKey will allocate.
func (a *Authority) NextKeyID() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return nextAuthorityKeyID(a.keys)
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
		if k.info.State == KeyStateRevoked {
			continue
		}
		ring[id] = append(ed25519.PublicKey(nil), k.pub...)
	}
	return ring
}

func (a *Authority) GetKey(keyID string) (AuthorityKeyInfo, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	k, ok := a.keys[keyID]
	if !ok {
		return AuthorityKeyInfo{}, false
	}
	return k.info, true
}

// EmbeddedKeysSnippet returns the comma-separated CENDORYX_EMBEDDED_LICENSE_KEYS value
// containing all non-revoked authority public keys (active + staged + retired).
func (a *Authority) EmbeddedKeysSnippet() string {
	keys := a.PublicKeys()
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if k.State == KeyStateRevoked {
			continue
		}
		parts = append(parts, k.KeyID+":"+k.PublicKey)
	}
	return strings.Join(parts, ",")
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

// PrepareKey creates the next numbered authority key (k2, k3, ...) in staged state (active=false).
// AuthorityTrustInfo describes the authority's public trust fingerprint without private key material.
type AuthorityTrustInfo struct {
	AuthorityFingerprint string             `json:"authority_fingerprint"`
	ActiveKeyID          string             `json:"active_key_id"`
	Keys                 []AuthorityKeyInfo `json:"keys"`
}

// AuthorityFingerprint returns the SHA-256 hex digest over the sorted non-revoked
// "<key_id>:<public_key>" entries, so an MDM admin can compare one short value through a
// trusted channel instead of transcribing every key. It is derived only from public data.
func (a *Authority) AuthorityFingerprint() string {
	return AuthorityFingerprintFromKeys(a.PublicKeys())
}

// AuthorityFingerprintFromKeys computes the canonical fingerprint over public key info,
// ignoring revoked keys and input order (sorted by key_id).
func AuthorityFingerprintFromKeys(keys []AuthorityKeyInfo) string {
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if k.State == KeyStateRevoked {
			continue
		}
		parts = append(parts, k.KeyID+":"+k.PublicKey)
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, ",")))
	return hex.EncodeToString(sum[:])
}

// TrustInfo exposes the fingerprint, the active key id, and the non-revoked public keys.
func (a *Authority) TrustInfo() AuthorityTrustInfo {
	keys := a.PublicKeys()
	filtered := make([]AuthorityKeyInfo, 0, len(keys))
	for _, k := range keys {
		if k.State == KeyStateRevoked {
			continue
		}
		filtered = append(filtered, k)
	}
	return AuthorityTrustInfo{
		AuthorityFingerprint: AuthorityFingerprintFromKeys(keys),
		ActiveKeyID:          a.ActiveKeyID(),
		Keys:                 filtered,
	}
}

func (a *Authority) PrepareKey(ctx context.Context, minMDMVersion string, now time.Time) (AuthorityKeyRecord, error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	a.mu.RLock()
	nextID := nextAuthorityKeyID(a.keys)
	a.mu.RUnlock()
	rec, lk, err := a.generateKey(nextID, KeyStateStaged, minMDMVersion, now)
	if err != nil {
		return AuthorityKeyRecord{}, err
	}
	if err := a.store.CreateAuthorityKey(ctx, rec); err != nil {
		return AuthorityKeyRecord{}, fmt.Errorf("persist staged authority key: %w", err)
	}
	a.mu.Lock()
	a.keys[rec.KeyID] = lk
	a.mu.Unlock()
	return rec, nil
}

// ActivateKey promotes a staged or retired authority key to active and retires the previous active key.
func (a *Authority) ActivateKey(ctx context.Context, keyID string, now time.Time) (prevActiveID, prevState string, rec AuthorityKeyRecord, err error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	nowUTC := now.UTC()
	prevActiveID, prevState, rec, err = a.store.ActivateAuthorityKey(ctx, keyID, nowUTC)
	if err != nil {
		return "", "", AuthorityKeyRecord{}, err
	}
	seed, err := a.box.Open(rec.PrivateKeySealed, authorityKeyLabel(rec.KeyID))
	if err != nil {
		return "", "", AuthorityKeyRecord{}, fmt.Errorf("open activated authority key %s: %w", rec.KeyID, err)
	}
	if len(seed) != ed25519.SeedSize {
		clear(seed)
		return "", "", AuthorityKeyRecord{}, fmt.Errorf("activated authority key %s seed has unexpected size %d", rec.KeyID, len(seed))
	}
	priv := ed25519.NewKeyFromSeed(seed)
	clear(seed)
	pubRaw, err := base64.StdEncoding.DecodeString(rec.PublicKey)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		clear(priv)
		return "", "", AuthorityKeyRecord{}, fmt.Errorf("activated authority key %s has invalid public key", rec.KeyID)
	}
	pub := ed25519.PublicKey(pubRaw)
	if derived, ok := priv.Public().(ed25519.PublicKey); !ok || !derived.Equal(pub) {
		clear(priv)
		return "", "", AuthorityKeyRecord{}, fmt.Errorf("activated authority key %s public/private mismatch", rec.KeyID)
	}

	a.mu.Lock()
	if prevActiveID != "" && prevActiveID != rec.KeyID {
		if prev, ok := a.keys[prevActiveID]; ok {
			prev.info.Active = false
			prev.info.State = KeyStateRetired
			t := nowUTC
			prev.info.RetiredAt = &t
			clear(prev.priv)
			prev.priv = nil
			a.keys[prevActiveID] = prev
		}
	}
	a.keys[rec.KeyID] = loadedKey{
		info:   authorityKeyInfoFromRecord(rec),
		pub:    pub,
		priv:   priv,
		sealed: rec.PrivateKeySealed,
	}
	a.activeID = rec.KeyID
	a.mu.Unlock()
	return prevActiveID, prevState, rec, nil
}

// RetireKey moves a staged key to retired without activating it. Active keys cannot be retired directly.
func (a *Authority) RetireKey(ctx context.Context, keyID string, now time.Time) (string, AuthorityKeyRecord, error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	nowUTC := now.UTC()
	prevState, rec, err := a.store.RetireAuthorityKey(ctx, keyID, nowUTC)
	if err != nil {
		return "", AuthorityKeyRecord{}, err
	}
	a.mu.Lock()
	if cur, ok := a.keys[rec.KeyID]; ok {
		clear(cur.priv)
		cur.priv = nil
		cur.info = authorityKeyInfoFromRecord(rec)
		a.keys[rec.KeyID] = cur
	}
	a.mu.Unlock()
	return prevState, rec, nil
}

// RevokeKey permanently revokes a non-active key, wipes its private key from memory, and removes it from KeyRing.
func (a *Authority) RevokeKey(ctx context.Context, keyID string, now time.Time) (string, AuthorityKeyRecord, error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	nowUTC := now.UTC()
	prevState, rec, err := a.store.RevokeAuthorityKey(ctx, keyID, nowUTC)
	if err != nil {
		return "", AuthorityKeyRecord{}, err
	}
	a.mu.Lock()
	if cur, ok := a.keys[rec.KeyID]; ok {
		clear(cur.priv)
		cur.priv = nil
		cur.info = authorityKeyInfoFromRecord(rec)
		a.keys[rec.KeyID] = cur
	}
	a.mu.Unlock()
	return prevState, rec, nil
}

// RotateKey creates the next numbered authority key (k2, k3, ...) and marks it active.
func (a *Authority) RotateKey(ctx context.Context, now time.Time) (AuthorityKeyRecord, error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	nowUTC := now.UTC()
	a.mu.RLock()
	nextID := nextAuthorityKeyID(a.keys)
	a.mu.RUnlock()
	rec, lk, err := a.generateKey(nextID, KeyStateActive, "", nowUTC)
	if err != nil {
		return AuthorityKeyRecord{}, err
	}
	if err := a.store.RotateAuthorityKey(ctx, rec); err != nil {
		return AuthorityKeyRecord{}, fmt.Errorf("persist rotated key: %w", err)
	}
	a.mu.Lock()
	for id, existing := range a.keys {
		if existing.info.State == KeyStateActive || existing.info.Active {
			existing.info.Active = false
			existing.info.State = KeyStateRetired
			t := nowUTC
			existing.info.RetiredAt = &t
			clear(existing.priv)
			existing.priv = nil
			a.keys[id] = existing
		}
	}
	a.keys[rec.KeyID] = lk
	a.activeID = rec.KeyID
	a.mu.Unlock()
	return rec, nil
}

// ExportRecoveryPack seals all authority keys (including staged, retired, and revoked states) under passphrase.
func (a *Authority) ExportRecoveryPack(passphrase, publicURL string, now time.Time) ([]byte, error) {
	a.mu.RLock()
	snapshot := make([]loadedKey, 0, len(a.keys))
	for _, k := range a.keys {
		snapshot = append(snapshot, k)
	}
	a.mu.RUnlock()

	entries := make([]RecoveryKeyEntry, 0, len(snapshot))
	for _, k := range snapshot {
		var seedB64 string
		if len(k.priv) == ed25519.PrivateKeySize {
			seedB64 = base64.StdEncoding.EncodeToString(k.priv.Seed())
		} else {
			seed, err := a.box.Open(k.sealed, authorityKeyLabel(k.info.KeyID))
			if err != nil {
				return nil, fmt.Errorf("open sealed authority key %s for recovery pack: %w", k.info.KeyID, err)
			}
			seedB64 = base64.StdEncoding.EncodeToString(seed)
			clear(seed)
		}
		entries = append(entries, RecoveryKeyEntry{
			KeyID:          k.info.KeyID,
			PublicKey:      k.info.PublicKey,
			PrivateSeedB64: seedB64,
			Active:         k.info.Active,
			State:          k.info.State,
			MinMDMVersion:  k.info.MinMDMVersion,
			PreparedAt:     k.info.PreparedAt,
			ActivatedAt:    k.info.ActivatedAt,
			RetiredAt:      k.info.RetiredAt,
			RevokedAt:      k.info.RevokedAt,
			CreatedAt:      k.info.CreatedAt,
		})
	}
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
		clear(seed)
		if err != nil {
			return RecoveryReport{}, fmt.Errorf("re-seal authority key %s: %w", k.KeyID, err)
		}
		recs = append(recs, normalizeAuthorityKeyRecord(AuthorityKeyRecord{
			KeyID:            k.KeyID,
			PublicKey:        k.PublicKey,
			PrivateKeySealed: sealed,
			Active:           k.Active,
			State:            k.State,
			MinMDMVersion:    k.MinMDMVersion,
			PreparedAt:       k.PreparedAt,
			ActivatedAt:      k.ActivatedAt,
			RetiredAt:        k.RetiredAt,
			RevokedAt:        k.RevokedAt,
			CreatedAt:        k.CreatedAt,
		}))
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

// signWithActiveKeyID reads the active key id, locks once, and signs canonical bytes produced by build.
func (a *Authority) signWithActiveKeyID(build func(keyID string) ([]byte, error)) (string, []byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	keyID := a.activeID
	lk, ok := a.keys[keyID]
	if !ok || lk.info.State != KeyStateActive || !lk.info.Active || len(lk.priv) != ed25519.PrivateKeySize {
		return "", nil, errors.New("no active authority key loaded")
	}
	canonical, err := build(keyID)
	if err != nil {
		return "", nil, err
	}
	return keyID, ed25519.Sign(lk.priv, canonical), nil
}

// SignLicenseV2 signs a format_version=2 license bound to instanceID and fingerprint using the active authority key.
// ValidateV2LicenseParams checks the license parameters of a v2 issue without signing,
// so a handler can reject a 400 request before consuming an operator step-up code.
func ValidateV2LicenseParams(seats int, edition, term string, months, maintenanceMonths int) error {
	if seats < 1 || seats > 1_000_000 {
		return errors.New("seats must be 1..1000000")
	}
	if !license.Editions[edition] {
		return fmt.Errorf("unknown edition %q", edition)
	}
	if !license.Terms[term] {
		return fmt.Errorf("unknown term %q", term)
	}
	if term == "perpetual" {
		if maintenanceMonths < 0 || maintenanceMonths > 120 {
			return errors.New("maintenance_months must be between 1 and 120")
		}
	} else if months < 0 || months > 120 {
		return errors.New("months must be between 1 and 120")
	}
	return nil
}

func (a *Authority) SignLicenseV2(instanceID, fingerprint string, seats int, edition, term string, months, maintenanceMonths int, now time.Time) (license.File, []byte, string, error) {
	normID := ids.Normalize(instanceID)
	if !ids.IsUUID(normID) {
		return license.File{}, nil, "", errors.New("instance_id must be a canonical UUID")
	}
	fp := strings.ToLower(strings.TrimSpace(fingerprint))
	if len(fp) != 64 {
		return license.File{}, nil, "", errors.New("key_fingerprint must be 64 hex chars")
	}
	if err := ValidateV2LicenseParams(seats, edition, term, months, maintenanceMonths); err != nil {
		return license.File{}, nil, "", err
	}

	issued := now.UTC()
	lp := license.Payload{
		FormatVersion:          2,
		InstanceID:             normID,
		InstanceKeyFingerprint: fp,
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
	return a.SignLicenseV2Payload(lp)
}

// SignLicenseV2Payload signs a pre-populated format_version=2 payload (used by v2 issuance
// and explicit v3 -> v2 rollback where exact expires_at/maintenance_until are preserved).
func (a *Authority) SignLicenseV2Payload(lp license.Payload) (license.File, []byte, string, error) {
	lp.FormatVersion = 2
	lp.InstanceID = ids.Normalize(lp.InstanceID)
	lp.InstanceKeyFingerprint = strings.ToLower(strings.TrimSpace(lp.InstanceKeyFingerprint))
	if !ids.IsUUID(lp.InstanceID) {
		return license.File{}, nil, "", errors.New("instance_id must be a canonical UUID")
	}
	if len(lp.InstanceKeyFingerprint) != 64 {
		return license.File{}, nil, "", errors.New("key_fingerprint must be 64 hex chars")
	}
	if lp.Seats < 1 || lp.Seats > 1_000_000 {
		return license.File{}, nil, "", errors.New("seats must be 1..1000000")
	}
	if !license.Editions[lp.Edition] {
		return license.File{}, nil, "", fmt.Errorf("unknown edition %q", lp.Edition)
	}
	if !license.Terms[lp.Term] {
		return license.File{}, nil, "", fmt.Errorf("unknown term %q", lp.Term)
	}
	if lp.IssuedAt.IsZero() {
		return license.File{}, nil, "", errors.New("issued_at is required")
	}
	lp.IssuedAt = lp.IssuedAt.UTC()
	if lp.Term == "perpetual" {
		if lp.ExpiresAt != nil || lp.MaintenanceUntil == nil {
			return license.File{}, nil, "", errors.New("perpetual requires maintenance_until and no expires_at")
		}
		m := lp.MaintenanceUntil.UTC()
		lp.MaintenanceUntil = &m
	} else {
		if lp.ExpiresAt == nil || lp.MaintenanceUntil != nil {
			return license.File{}, nil, "", errors.New("term license requires expires_at and no maintenance_until")
		}
		e := lp.ExpiresAt.UTC()
		lp.ExpiresAt = &e
	}

	keyID, sig, err := a.signWithActiveKeyID(func(kid string) ([]byte, error) {
		lp.KeyID = kid
		return json.Marshal(lp)
	})
	if err != nil {
		return license.File{}, nil, "", err
	}
	lp.KeyID = keyID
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

// SignLicenseV3 builds and signs a format_version=3 stacked license set (ADR 0066 §3.3).
func (a *Authority) SignLicenseV3(instanceID, fingerprint string, packages []license.Package, sequence int64, now time.Time) (license.SetFile, []byte, string, error) {
	normID := ids.Normalize(instanceID)
	if !ids.IsUUID(normID) {
		return license.SetFile{}, nil, "", errors.New("instance_id must be a canonical UUID")
	}
	fp := strings.ToLower(strings.TrimSpace(fingerprint))
	if len(fp) != 64 {
		return license.SetFile{}, nil, "", errors.New("key_fingerprint must be 64 hex chars")
	}
	if sequence < 1 {
		return license.SetFile{}, nil, "", errors.New("sequence must be >= 1")
	}
	pkgs := make([]license.Package, len(packages))
	for i, p := range packages {
		p.PackageID = ids.Normalize(p.PackageID)
		p.IssuedAt = p.IssuedAt.UTC()
		p.ExpiresAt = utcTimePtr(p.ExpiresAt)
		p.MaintenanceUntil = utcTimePtr(p.MaintenanceUntil)
		pkgs[i] = p
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	set := license.Set{
		FormatVersion:          license.SetFormatVersion,
		SetID:                  normID,
		InstanceKeyFingerprint: fp,
		Sequence:               sequence,
		IssuedAt:               now.UTC(),
		Packages:               pkgs,
	}
	keyID, sig, err := a.signWithActiveKeyID(func(kid string) ([]byte, error) {
		set.KeyID = kid
		if err := set.Validate(); err != nil {
			return nil, err
		}
		return set.CanonicalJSON()
	})
	if err != nil {
		return license.SetFile{}, nil, "", err
	}
	set.KeyID = keyID
	sf := license.SetFile{
		Set:       set,
		Signature: base64.StdEncoding.EncodeToString(sig),
	}
	raw, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return license.SetFile{}, nil, "", err
	}
	return sf, raw, keyID, nil
}
