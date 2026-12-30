package licenseserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

// MemStore is an in-memory Store for unit and HTTP surface tests.
type MemStore struct {
	mu                sync.Mutex
	authorityKeys     map[string]AuthorityKeyRecord
	operators         map[string]Operator
	totpLastSteps     map[string]int64
	sessions          map[string]OperatorSession
	throttle          map[string]ThrottleState
	throttleLast      map[string]time.Time
	customers         map[string]Customer
	installations     map[string]Installation
	codes             map[string]ActivationCode
	registrationCodes map[string]RegistrationCode
	activities        []InstallationActivity
	nextActivityID    int64
	remoteTasks       map[string]RemoteTask
	notificationReads map[string]map[string]time.Time // operator id -> group key
	updateReports     map[string]StoredUpdateReport   // installation id/report id
	licenses          map[string]IssuedLicense
	licenseSeq        map[string]int64
	licenseSets       map[string][]LicenseSetRecord
	licensePackages   map[string]map[string]LicensePackageRecord
	setStates         map[string]LicenseSetInstallationState
	nextLicSeq        int64
	releaseTokens     map[string]ReleaseToken
	releases          map[string]ReleaseRecord
	releaseLockMu     sync.Mutex
	releaseLocks      map[string]*sync.Mutex
	setupState        SetupState
	settings          map[string][]byte
	backupRuns        []BackupRun
	updateRuns        []UpdateRun
	audit             []AuditEntry
	nextAuditID       int64
}

func NewMemStore() *MemStore {
	return &MemStore{
		authorityKeys:     make(map[string]AuthorityKeyRecord),
		operators:         make(map[string]Operator),
		totpLastSteps:     make(map[string]int64),
		sessions:          make(map[string]OperatorSession),
		throttle:          make(map[string]ThrottleState),
		throttleLast:      make(map[string]time.Time),
		customers:         make(map[string]Customer),
		installations:     make(map[string]Installation),
		codes:             make(map[string]ActivationCode),
		registrationCodes: make(map[string]RegistrationCode),
		remoteTasks:       make(map[string]RemoteTask),
		licenses:          make(map[string]IssuedLicense),
		licenseSeq:        make(map[string]int64),
		licenseSets:       make(map[string][]LicenseSetRecord),
		licensePackages:   make(map[string]map[string]LicensePackageRecord),
		setStates:         make(map[string]LicenseSetInstallationState),
		releaseTokens:     make(map[string]ReleaseToken),
		releases:          make(map[string]ReleaseRecord),
		releaseLocks:      make(map[string]*sync.Mutex),
		settings:          make(map[string][]byte),
	}
}

func (m *MemStore) appendAuditLocked(at time.Time, actorType, actorID, actorLabel, action, targetType, targetID string, details map[string]any) {
	m.nextAuditID++
	b, _ := json.Marshal(details)
	m.audit = append(m.audit, AuditEntry{
		ID:         m.nextAuditID,
		OccurredAt: at,
		ActorType:  actorType,
		ActorID:    actorID,
		ActorLabel: actorLabel,
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		Details:    b,
	})
}

func (m *MemStore) ListAuthorityKeys(context.Context) ([]AuthorityKeyRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AuthorityKeyRecord, 0, len(m.authorityKeys))
	for _, r := range m.authorityKeys {
		out = append(out, normalizeAuthorityKeyRecord(r))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].KeyID < out[j].KeyID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (m *MemStore) CreateAuthorityKey(_ context.Context, rec AuthorityKeyRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.authorityKeys[rec.KeyID]; exists {
		return ErrDuplicate
	}
	m.authorityKeys[rec.KeyID] = normalizeAuthorityKeyRecord(rec)
	return nil
}

func (m *MemStore) RotateAuthorityKey(_ context.Context, rec AuthorityKeyRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, k := range m.authorityKeys {
		k = normalizeAuthorityKeyRecord(k)
		if k.State == KeyStateActive || k.Active {
			k.Active = false
			k.State = KeyStateRetired
			if k.RetiredAt == nil {
				t := rec.CreatedAt
				k.RetiredAt = &t
			}
			m.authorityKeys[id] = k
		}
	}
	rec.Active = true
	rec.State = KeyStateActive
	if rec.ActivatedAt == nil {
		t := rec.CreatedAt
		rec.ActivatedAt = &t
	}
	m.authorityKeys[rec.KeyID] = normalizeAuthorityKeyRecord(rec)
	return nil
}

func (m *MemStore) ActivateAuthorityKey(_ context.Context, keyID string, now time.Time) (string, string, AuthorityKeyRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	target, ok := m.authorityKeys[keyID]
	if !ok {
		return "", "", AuthorityKeyRecord{}, ErrNotFound
	}
	target = normalizeAuthorityKeyRecord(target)
	if target.State == KeyStateRevoked {
		return "", "", AuthorityKeyRecord{}, ErrKeyRevoked
	}
	var prevActiveID string
	for id, k := range m.authorityKeys {
		k = normalizeAuthorityKeyRecord(k)
		if k.State == KeyStateActive || k.Active {
			prevActiveID = id
		}
	}
	prevState := target.State
	if target.State == KeyStateActive && target.Active {
		return prevActiveID, prevState, target, nil
	}
	for id, k := range m.authorityKeys {
		k = normalizeAuthorityKeyRecord(k)
		if (k.State == KeyStateActive || k.Active) && id != keyID {
			k.Active = false
			k.State = KeyStateRetired
			t := now
			k.RetiredAt = &t
			m.authorityKeys[id] = k
		}
	}
	t := now
	target.Active = true
	target.State = KeyStateActive
	target.ActivatedAt = &t
	m.authorityKeys[keyID] = target
	return prevActiveID, prevState, target, nil
}

func (m *MemStore) RetireAuthorityKey(_ context.Context, keyID string, now time.Time) (string, AuthorityKeyRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.authorityKeys[keyID]
	if !ok {
		return "", AuthorityKeyRecord{}, ErrNotFound
	}
	cur = normalizeAuthorityKeyRecord(cur)
	if cur.State == KeyStateActive || cur.Active {
		return "", AuthorityKeyRecord{}, ErrActiveKeyCannotRetire
	}
	if cur.State == KeyStateRevoked {
		return "", AuthorityKeyRecord{}, ErrKeyRevoked
	}
	prevState := cur.State
	if cur.State == KeyStateRetired {
		return prevState, cur, nil
	}
	t := now
	cur.Active = false
	cur.State = KeyStateRetired
	cur.RetiredAt = &t
	m.authorityKeys[keyID] = cur
	return prevState, cur, nil
}

func (m *MemStore) RevokeAuthorityKey(_ context.Context, keyID string, now time.Time) (string, AuthorityKeyRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.authorityKeys[keyID]
	if !ok {
		return "", AuthorityKeyRecord{}, ErrNotFound
	}
	cur = normalizeAuthorityKeyRecord(cur)
	if cur.State == KeyStateActive || cur.Active {
		return "", AuthorityKeyRecord{}, ErrActiveKeyCannotRevoke
	}
	if cur.State == KeyStateRevoked {
		return "", AuthorityKeyRecord{}, ErrAlreadyRevoked
	}
	prevState := cur.State
	t := now
	cur.Active = false
	cur.State = KeyStateRevoked
	cur.RevokedAt = &t
	m.authorityKeys[keyID] = cur
	return prevState, cur, nil
}

func (m *MemStore) GetOperatorByEmail(_ context.Context, email string) (Operator, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	norm := auth.NormalizeEmail(email)
	for _, op := range m.operators {
		if op.Email == norm {
			return op, nil
		}
	}
	return Operator{}, ErrNotFound
}

func (m *MemStore) GetOperator(_ context.Context, id string) (Operator, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	op, ok := m.operators[id]
	if !ok {
		return Operator{}, ErrNotFound
	}
	return op, nil
}

func (m *MemStore) ListOperators(context.Context) ([]Operator, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Operator, 0, len(m.operators))
	for _, op := range m.operators {
		out = append(out, op)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Email < out[j].Email })
	return out, nil
}

func (m *MemStore) CreateOperator(_ context.Context, in OperatorCreate, now time.Time) (Operator, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	norm := auth.NormalizeEmail(in.Email)
	for _, op := range m.operators {
		if op.Email == norm {
			return Operator{}, ErrDuplicate
		}
	}
	op := Operator{
		ID:               newUUIDString(),
		Email:            norm,
		DisplayName:      strings.TrimSpace(in.DisplayName),
		Role:             in.Role,
		PasswordHash:     in.PasswordHash,
		TOTPSecretSealed: in.TOTPSecretSealed,
		TOTPEnabled:      in.TOTPSecretSealed != "",
		Active:           true,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	m.operators[op.ID] = op
	return op, nil
}

func (m *MemStore) UpdateOperator(_ context.Context, id string, in OperatorUpdate, now time.Time) (Operator, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.operators[id]
	if !ok {
		return Operator{}, ErrNotFound
	}
	op := cur
	if in.DisplayName != nil {
		op.DisplayName = strings.TrimSpace(*in.DisplayName)
	}
	if in.Role != nil {
		op.Role = *in.Role
	}
	if in.Active != nil {
		op.Active = *in.Active
	}
	totpChanged := in.TOTPSecretSealed != nil
	if totpChanged {
		op.TOTPSecretSealed = *in.TOTPSecretSealed
		if *in.TOTPSecretSealed != "" {
			// Enrolled/replaced factor: the first-run skip cannot outlive it.
			op.TotpDeferred = false
		}
	}
	if cur.Role == RoleOwner && cur.Active && (op.Role != RoleOwner || !op.Active) {
		activeOwners := 0
		for _, candidate := range m.operators {
			if candidate.Role == RoleOwner && candidate.Active {
				activeOwners++
			}
		}
		if activeOwners <= 1 {
			return Operator{}, ErrLastOwner
		}
	}
	op.TOTPEnabled = op.TOTPSecretSealed != ""
	op.UpdatedAt = now
	m.operators[id] = op
	if totpChanged {
		delete(m.totpLastSteps, id)
	}
	for k, s := range m.sessions {
		if s.Operator.ID == id {
			if !op.Active || op.Role != cur.Role || totpChanged {
				delete(m.sessions, k)
			} else {
				s.Operator = op
				m.sessions[k] = s
			}
		}
	}
	return op, nil
}

func (m *MemStore) ConsumeTOTPCode(_ context.Context, operatorID string, step int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.operators[operatorID]; !ok {
		return false, ErrNotFound
	}
	if last, ok := m.totpLastSteps[operatorID]; ok && step <= last {
		return false, nil
	}
	m.totpLastSteps[operatorID] = step
	return true, nil
}

func (m *MemStore) CreateSession(_ context.Context, operatorID string, tokenHash []byte, expiresAt, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	op, ok := m.operators[operatorID]
	if !ok {
		return ErrNotFound
	}
	m.sessions[string(tokenHash)] = OperatorSession{
		TokenHash: append([]byte(nil), tokenHash...),
		Operator:  op,
		ExpiresAt: expiresAt,
	}
	return nil
}

func (m *MemStore) LookupSession(_ context.Context, tokenHash []byte, now time.Time) (OperatorSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[string(tokenHash)]
	if !ok || !now.Before(s.ExpiresAt) {
		return OperatorSession{}, ErrNotFound
	}
	op, ok := m.operators[s.Operator.ID]
	if !ok || !op.Active {
		return OperatorSession{}, ErrNotFound
	}
	s.Operator = op
	return s, nil
}

func (m *MemStore) RevokeSession(_ context.Context, tokenHash []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, string(tokenHash))
	return nil
}

func (m *MemStore) RevokeOperatorSessions(_ context.Context, operatorID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, s := range m.sessions {
		if s.Operator.ID == operatorID {
			delete(m.sessions, k)
		}
	}
	return nil
}

func (m *MemStore) LoginThrottleState(_ context.Context, keyHash []byte) (ThrottleState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.throttle[string(keyHash)], nil
}

func (m *MemStore) RecordLoginFailure(_ context.Context, keyHash []byte, now time.Time, window time.Duration) (ThrottleState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := string(keyHash)
	st := m.throttle[k]
	last := m.throttleLast[k]
	if last.IsZero() || last.Before(now.Add(-window)) {
		st.Failures = 1
	} else {
		st.Failures++
	}
	m.throttleLast[k] = now
	m.throttle[k] = st
	return st, nil
}

func (m *MemStore) LockLogin(_ context.Context, keyHash []byte, until time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := string(keyHash)
	st := m.throttle[k]
	u := until
	st.LockedUntil = &u
	m.throttle[k] = st
	return nil
}

func (m *MemStore) ClearLoginFailures(_ context.Context, keyHash []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.throttle, string(keyHash))
	delete(m.throttleLast, string(keyHash))
	return nil
}

func (m *MemStore) ListCustomers(context.Context) ([]Customer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Customer, 0, len(m.customers))
	for _, c := range m.customers {
		count := 0
		for _, i := range m.installations {
			if i.CustomerID == c.ID {
				count++
			}
		}
		c.InstallationCount = count
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemStore) GetCustomer(_ context.Context, id string) (Customer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.customers[id]
	if !ok {
		return Customer{}, ErrNotFound
	}
	for _, i := range m.installations {
		if i.CustomerID == c.ID {
			c.InstallationCount++
		}
	}
	return c, nil
}

func (m *MemStore) CreateCustomer(_ context.Context, in CustomerInput, actorID, actorLabel string, now time.Time) (Customer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := Customer{
		ID:           newUUIDString(),
		Name:         strings.TrimSpace(in.Name),
		ContactName:  strings.TrimSpace(in.ContactName),
		ContactEmail: strings.TrimSpace(in.ContactEmail),
		Notes:        strings.TrimSpace(in.Notes),
		SupportName:  trimmedOr(in.SupportName, ""),
		SupportPhone: trimmedOr(in.SupportPhone, ""),
		Active:       true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	m.customers[c.ID] = c
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "customer.create", "customer", c.ID, map[string]any{"name": c.Name})
	return c, nil
}

func (m *MemStore) UpdateCustomer(_ context.Context, id string, in CustomerInput, actorID, actorLabel string, now time.Time) (Customer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.customers[id]
	if !ok {
		return Customer{}, ErrNotFound
	}
	if strings.TrimSpace(in.Name) != "" {
		c.Name = strings.TrimSpace(in.Name)
	}
	c.ContactName = strings.TrimSpace(in.ContactName)
	c.ContactEmail = strings.TrimSpace(in.ContactEmail)
	c.Notes = strings.TrimSpace(in.Notes)
	c.SupportName, c.SupportPhone = trimmedOr(in.SupportName, c.SupportName), trimmedOr(in.SupportPhone, c.SupportPhone)
	if in.Active != nil {
		c.Active = *in.Active
	}
	c.UpdatedAt = now
	m.customers[id] = c
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "customer.update", "customer", c.ID, map[string]any{"name": c.Name, "active": c.Active})
	return c, nil
}

func (m *MemStore) putLicenseLocked(lic IssuedLicense) {
	if m.licenseSeq == nil {
		m.licenseSeq = make(map[string]int64)
	}
	m.nextLicSeq++
	m.licenseSeq[lic.ID] = m.nextLicSeq
	m.licenses[lic.ID] = lic
}

func (m *MemStore) latestLicenseLocked(instID string) *IssuedLicense {
	var latest *IssuedLicense
	for _, l := range m.licenses {
		if l.InstallationID != instID {
			continue
		}
		if latest == nil {
			cp := l
			latest = &cp
			continue
		}
		newer := l.IssuedAt.After(latest.IssuedAt) ||
			(l.IssuedAt.Equal(latest.IssuedAt) && l.CreatedAt.After(latest.CreatedAt)) ||
			(l.IssuedAt.Equal(latest.IssuedAt) && l.CreatedAt.Equal(latest.CreatedAt) && l.RevokedAt == nil && latest.RevokedAt != nil) ||
			(l.IssuedAt.Equal(latest.IssuedAt) && l.CreatedAt.Equal(latest.CreatedAt) && (l.RevokedAt == nil) == (latest.RevokedAt == nil) && m.licenseSeq[l.ID] > m.licenseSeq[latest.ID])
		if newer {
			cp := l
			latest = &cp
		}
	}
	return latest
}

func (m *MemStore) latestLicenseSetLocked(instID string) *LicenseSetRecord {
	var latest *LicenseSetRecord
	for _, r := range m.licenseSets[ids.Normalize(instID)] {
		if latest == nil || r.Sequence > latest.Sequence {
			cp := r
			latest = &cp
		}
	}
	return latest
}

func (m *MemStore) buildInstallationLocked(inst Installation, now time.Time) Installation {
	if c, ok := m.customers[inst.CustomerID]; ok {
		inst.CustomerName = c.Name
		inst.CustomerActive = c.Active
	}
	if len(inst.TrustedKeyIDs) > 0 {
		inst.TrustedKeyIDs = append([]string(nil), inst.TrustedKeyIDs...)
	}
	inst.LatestLicense = m.latestLicenseLocked(inst.ID)
	st := m.setInstStateLocked(inst.ID)
	inst.SupportsV3 = st.SupportsV3
	inst.LastSequence = st.LastSequence
	inst.TrialUsedAt = utcTimePtr(st.TrialUsedAt)
	if st.MDMInstalledSequence != nil {
		seq := *st.MDMInstalledSequence
		inst.MDMInstalledSequence = &seq
	}
	inst.MDMInstalledSHA256 = st.MDMInstalledSHA256
	inst.LegacyMDMOnV3 = st.LegacyMDMOnV3
	inst.ConvertedV3At = utcTimePtr(st.ConvertedV3At)
	inst.GraceForfeitedUntil = utcTimePtr(st.GraceForfeitedUntil)
	if latestSet := m.latestLicenseSetLocked(inst.ID); latestSet != nil {
		inst.LatestSetFormat = latestSet.FormatVersion
		inst.LatestSetSHA256 = latestSet.SHA256
		if latestSet.FormatVersion >= license.SetFormatVersion {
			inst.Aggregate = ComputeInstallationAggregate(inst, latestSet, now)
		}
	}
	return enrichInstallation(inst, now)
}

func (m *MemStore) ListInstallations(_ context.Context, now time.Time) ([]Installation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Installation, 0, len(m.installations))
	for _, inst := range m.installations {
		out = append(out, m.buildInstallationLocked(inst, now))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemStore) GetInstallation(_ context.Context, id string, now time.Time) (Installation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.installations[id]
	if !ok {
		return Installation{}, ErrNotFound
	}
	return m.buildInstallationLocked(inst, now), nil
}

func (m *MemStore) UpsertOfflineInstallationAndLicense(_ context.Context, customerID string, req OfflineLicenseRequest, lic IssuedLicense, actorID, actorLabel string, now time.Time) (Installation, IssuedLicense, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, err := m.offlineInstallationLocked(customerID, req, now)
	if err != nil {
		return Installation{}, IssuedLicense{}, err
	}
	inst.LicenseState = computeAuthoritativeLicenseState(&lic, now)
	m.installations[inst.ID] = inst

	lic.ID = newUUIDString()
	lic.InstallationID = inst.ID
	lic.CreatedAt = now
	m.putLicenseLocked(lic)
	offlineAudit := map[string]any{
		"license_id": lic.ID, "seats": lic.Seats, "edition": lic.Edition, "term": lic.Term, "key_id": lic.KeyID,
	}
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "license.offline_sign", "installation", inst.ID, offlineAudit)
	return m.buildInstallationLocked(inst, now), lic, nil
}

// offlineInstallationLocked returns the installation row an offline request would leave behind,
// without storing it, so callers can refuse before anything changes.
func (m *MemStore) offlineInstallationLocked(customerID string, req OfflineLicenseRequest, now time.Time) (Installation, error) {
	cust, ok := m.customers[customerID]
	if !ok {
		return Installation{}, ErrNotFound
	}
	if !cust.Active {
		return Installation{}, ErrCustomerInactive
	}
	newFP := strings.ToLower(strings.TrimSpace(req.KeyFingerprint))
	inst, exists := m.installations[req.InstanceID]
	if !exists {
		inst = Installation{
			ID:             req.InstanceID,
			CustomerID:     customerID,
			PublicKey:      strings.TrimSpace(req.PublicKey),
			KeyFingerprint: newFP,
			LicenseState:   "unlicensed",
			CreatedAt:      now,
		}
	} else if inst.CustomerID != customerID || !strings.EqualFold(inst.KeyFingerprint, newFP) {
		return Installation{}, ErrRekeyRequired
	}
	if s := strings.TrimSpace(req.Name); s != "" {
		inst.Name = s
	}
	if s := strings.TrimSpace(req.Platform); s != "" {
		inst.Platform = s
	}
	if s := strings.TrimSpace(req.Region); s != "" {
		inst.Region = s
	}
	if s := strings.TrimSpace(req.ServerVersion); s != "" {
		inst.ServerVersion = s
	}
	inst.UpdatedAt = now
	return inst, nil
}

func (m *MemStore) RekeyInstallation(ctx context.Context, instID, newCustomerID, publicKey, keyFingerprint, reason, actorID, actorLabel string, now time.Time) (Installation, error) {
	inst, _, err := m.RekeyInstallationWithSet(ctx, instID, newCustomerID, publicKey, keyFingerprint, reason, actorID, actorLabel, now, nil)
	return inst, err
}

func (m *MemStore) RekeyInstallationWithSet(_ context.Context, instID, newCustomerID, publicKey, keyFingerprint, reason, actorID, actorLabel string, now time.Time, signerV3 SetSigner) (Installation, *LicenseSetRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	instID = ids.Normalize(instID)
	inst, ok := m.installations[instID]
	if !ok {
		return Installation{}, nil, ErrNotFound
	}
	oldCustomerID := inst.CustomerID
	oldFP := inst.KeyFingerprint
	targetCustomerID := oldCustomerID
	if newCustomerID != "" {
		cust, ok := m.customers[newCustomerID]
		if !ok {
			return Installation{}, nil, ErrNotFound
		}
		if !cust.Active {
			return Installation{}, nil, ErrCustomerInactive
		}
		targetCustomerID = newCustomerID
	}
	newFP := strings.ToLower(strings.TrimSpace(keyFingerprint))
	keyChanged := !strings.EqualFold(oldFP, newFP)
	inst.CustomerID = targetCustomerID
	inst.PublicKey = strings.TrimSpace(publicKey)
	inst.KeyFingerprint = newFP
	inst.DuplicateWarning = false
	inst.DuplicateWarningReason = ""
	inst.DuplicateWarningAt = nil

	var rekeySet *LicenseSetRecord
	if keyChanged {
		for id, l := range m.licenses {
			if l.InstallationID == instID && l.RevokedAt == nil {
				t := now
				l.RevokedAt = &t
				l.RevokedReason = "installation rekeyed"
				l.RevokedBy = actorID
				m.licenses[id] = l
			}
		}
		st := m.setInstStateLocked(instID)
		latestSet := m.latestLicenseSetLocked(instID)
		isV3 := st.SupportsV3 || (latestSet != nil && latestSet.FormatVersion >= license.SetFormatVersion)
		if isV3 && signerV3 != nil {
			var activePkgs []license.Package
			for _, p := range m.licensePackages[instID] {
				if p.EndedAt == nil {
					activePkgs = append(activePkgs, license.Package{
						PackageID: p.ID, Kind: p.Kind, Seats: p.Seats, Edition: p.Edition, Term: p.Term,
						IssuedAt: p.IssuedAt.UTC(), ExpiresAt: utcTimePtr(p.ExpiresAt), MaintenanceUntil: utcTimePtr(p.MaintenanceUntil),
					})
				}
			}
			if len(activePkgs) > 0 || (latestSet != nil && latestSet.FormatVersion >= license.SetFormatVersion) {
				activePkgs = sortCanonicalPackages(activePkgs)
				seq := NextSequence(st.LastSequence, st.MDMInstalledSequence)
				sf, raw, keyID, serr := signerV3(instID, newFP, activePkgs, seq, now)
				if serr != nil {
					return Installation{}, nil, serr
				}
				setRec := LicenseSetRecord{
					ID: newUUIDString(), InstallationID: instID, Sequence: sf.Set.Sequence,
					KeyID: keyID, FormatVersion: license.SetFormatVersion, IssuedAt: sf.Set.IssuedAt,
					SignedFile: raw, SHA256: license.SetHash(sf.Set), Reason: "rekey", IssuedBy: actorID, CreatedAt: now.UTC(),
				}
				if m.licenseSets == nil {
					m.licenseSets = make(map[string][]LicenseSetRecord)
				}
				m.licenseSets[instID] = append(m.licenseSets[instID], setRec)
				if setRec.Sequence > st.LastSequence {
					st.LastSequence = setRec.Sequence
				}
				m.setInstStateLockedSet(instID, st)
				for pid, p := range m.licensePackages[instID] {
					if p.EndedAt == nil {
						p.UpdatedSetID = setRec.ID
						p.UpdatedAt = now.UTC()
						m.licensePackages[instID][pid] = p
					}
				}
				inst.LicenseState = computeAuthoritativeSetState(sf.Set, now)
				rekeySet = &setRec
			}
		} else {
			t := now.UTC()
			for pid, p := range m.licensePackages[instID] {
				if p.EndedAt == nil {
					p.EndedAt = &t
					p.EndedReason = "void"
					p.EndedBy = actorID
					p.UpdatedAt = t
					m.licensePackages[instID][pid] = p
				}
			}
			inst.LicenseState = computeAuthoritativeLicenseState(m.latestLicenseLocked(instID), now)
		}
	}
	inst.UpdatedAt = now
	m.installations[instID] = inst
	auditDetails := map[string]any{
		"old_customer_id": oldCustomerID,
		"new_customer_id": targetCustomerID,
		"old_fingerprint": oldFP,
		"new_fingerprint": newFP,
		"reason":          strings.TrimSpace(reason),
	}
	if rekeySet != nil {
		auditDetails["rekey_set_id"] = rekeySet.ID
		auditDetails["rekey_set_sequence"] = rekeySet.Sequence
	}
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "installation.rekey", "installation", instID, auditDetails)
	return m.buildInstallationLocked(inst, now), rekeySet, nil
}

func (m *MemStore) IssueLicense(_ context.Context, lic IssuedLicense, expectedKeyFingerprint, actorID, actorLabel string, now time.Time) (IssuedLicense, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.installations[lic.InstallationID]
	if !ok {
		return IssuedLicense{}, ErrNotFound
	}
	if c, ok := m.customers[inst.CustomerID]; !ok || !c.Active {
		return IssuedLicense{}, ErrCustomerInactive
	}
	if strings.TrimSpace(expectedKeyFingerprint) == "" || !strings.EqualFold(strings.TrimSpace(inst.KeyFingerprint), strings.TrimSpace(expectedKeyFingerprint)) {
		return IssuedLicense{}, ErrInstallationKeyMismatch
	}
	if lic.Kind == LicenseKindTrial {
		var anyLic, anyTrial bool
		for _, l := range m.licenses {
			if l.InstallationID == lic.InstallationID {
				anyLic = true
				anyTrial = anyTrial || l.Kind == LicenseKindTrial
			}
		}
		if err := trialVerdict(anyLic, anyTrial); err != nil {
			return IssuedLicense{}, err
		}
	}
	lic.ID = newUUIDString()
	lic.CreatedAt = now
	m.putLicenseLocked(lic)
	inst.LicenseState = computeAuthoritativeLicenseState(&lic, now)
	inst.UpdatedAt = now
	m.installations[inst.ID] = inst
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "license.issue", "installation", inst.ID, map[string]any{
		"license_id": lic.ID, "seats": lic.Seats, "edition": lic.Edition, "term": lic.Term, "key_id": lic.KeyID,
	})
	return lic, nil
}

func (m *MemStore) ListInstallationLicenses(_ context.Context, instID string) ([]IssuedLicense, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []IssuedLicense{}
	for _, l := range m.licenses {
		if l.InstallationID == instID {
			out = append(out, l)
		}
	}
	m.sortInstLicensesLocked(out)
	return out, nil
}

func (m *MemStore) sortInstLicensesLocked(out []IssuedLicense) {
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.IssuedAt.Equal(b.IssuedAt) {
			return a.IssuedAt.After(b.IssuedAt)
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		if (a.RevokedAt == nil) != (b.RevokedAt == nil) {
			return a.RevokedAt == nil
		}
		return m.licenseSeq[a.ID] > m.licenseSeq[b.ID]
	})
}

func (m *MemStore) ListLicenses(_ context.Context, filter GlobalLicenseFilter, now time.Time) (GlobalLicensesPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	byInst := map[string][]IssuedLicense{}
	for _, l := range m.licenses {
		byInst[l.InstallationID] = append(byInst[l.InstallationID], l)
	}

	var summary GlobalLicenseSummary
	all := make([]GlobalLicenseView, 0, len(m.licenses))
	nowUTC := now.UTC()
	add := func(v GlobalLicenseView) {
		summary.Total++
		switch v.Status {
		case "aktif":
			summary.Aktif++
		case "dicabut":
			summary.Dicabut++
		case "digantikan":
			summary.Digantikan++
		case "kedaluwarsa":
			summary.Kedaluwarsa++
		}
		switch v.DeliveryState {
		case "terpasang":
			summary.Terpasang++
		case "terbit_belum_diambil":
			summary.Pending++
		}
		if matchesGlobalLicenseFilter(v, filter, nowUTC) {
			all = append(all, v)
		}
	}
	for instID, list := range byInst {
		m.sortInstLicensesLocked(list)
		packaged := m.packagedLocked(instID)
		inst, hasInst := m.installations[instID]
		custName := ""
		if hasInst {
			custName = inst.CustomerName
			if cust, ok := m.customers[inst.CustomerID]; ok && cust.Name != "" {
				custName = cust.Name
			}
		}
		for i, l := range list {
			l.SignedFile = nil
			st := licenseStatus(l, i == 0 && !packaged, nowUTC)
			var instIssuedAt, lastCheckIn *time.Time
			instName, custID := "", ""
			if hasInst {
				instIssuedAt = inst.InstalledIssuedAt
				lastCheckIn = inst.LastCheckinAt
				instName = inst.Name
				custID = inst.CustomerID
			}
			del := licenseDeliveryState(l, st, instIssuedAt)
			var prevSeats *int
			prevEdition := ""
			if i+1 < len(list) {
				ps := list[i+1].Seats
				prevSeats = &ps
				prevEdition = list[i+1].Edition
			}
			issuerLabel := ""
			if l.IssuedBy != "" {
				if op, ok := m.operators[l.IssuedBy]; ok {
					issuerLabel = op.DisplayName
					if issuerLabel == "" {
						issuerLabel = op.Email
					}
				}
			}

			v := GlobalLicenseView{
				LicenseView:      LicenseView{IssuedLicense: l, Status: st},
				CustomerID:       custID,
				CustomerName:     custName,
				InstallationName: instName,
				DeliveryState:    del,
				ActionKind:       deriveActionKind(l, prevSeats, prevEdition),
				IssuedByLabel:    issuerLabel,
				LastCheckInAt:    lastCheckIn,
			}
			add(v)
		}
	}

	// A package (v3) server is listed by its packages; its older records above are history.
	for instID, pkgs := range m.licensePackages {
		inst, ok := m.installations[instID]
		if !ok || !m.packagedLocked(instID) {
			continue
		}
		custName := inst.CustomerName
		if cust, ok := m.customers[inst.CustomerID]; ok && cust.Name != "" {
			custName = cust.Name
		}
		state := m.setInstStateLocked(instID)
		for _, p := range pkgs {
			l := IssuedLicense{
				ID: p.ID, InstallationID: instID, FormatVersion: license.SetFormatVersion, Seats: p.Seats, Edition: p.Edition,
				Term: p.Term, IssuedAt: p.IssuedAt, ExpiresAt: p.ExpiresAt, MaintenanceUntil: p.MaintenanceUntil, CreatedAt: p.CreatedAt,
			}
			if p.Kind == license.PackageKindTrial {
				l.Kind = LicenseKindTrial
			}
			for _, set := range m.licenseSets[instID] {
				if set.ID == p.CreatedSetID {
					l.KeyID, l.IssuedBy = set.KeyID, set.IssuedBy
				}
			}
			st := "aktif"
			switch {
			case p.EndedReason == "void":
				st, l.RevokedAt, l.RevokedBy = "dicabut", p.EndedAt, p.EndedBy
			case p.EndedAt != nil:
				st = "digantikan"
			case p.Term != "perpetual" && p.ExpiresAt != nil && p.ExpiresAt.Before(nowUTC):
				st = "kedaluwarsa"
			}
			del := st
			if st == "aktif" {
				del = "terbit_belum_diambil"
				if state.MDMInstalledSequence != nil && *state.MDMInstalledSequence >= state.LastSequence {
					del = "terpasang"
				}
			}
			issuerLabel := ""
			if op, ok := m.operators[l.IssuedBy]; ok {
				issuerLabel = op.DisplayName
				if issuerLabel == "" {
					issuerLabel = op.Email
				}
			}
			add(GlobalLicenseView{
				LicenseView: LicenseView{IssuedLicense: l, Status: st},
				CustomerID:  inst.CustomerID, CustomerName: custName, InstallationName: inst.Name,
				DeliveryState: del, ActionKind: packageActionKind(p.Kind), IssuedByLabel: issuerLabel,
				LastCheckInAt: inst.LastCheckinAt,
			})
		}
	}

	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		if !a.IssuedAt.Equal(b.IssuedAt) {
			return a.IssuedAt.After(b.IssuedAt)
		}
		return m.licenseSeq[a.ID] > m.licenseSeq[b.ID]
	})

	total := len(all)
	start := offset
	if start > total {
		start = total
	}
	end := start + limit
	if end > total {
		end = total
	}
	return GlobalLicensesPage{
		Licenses: all[start:end],
		Total:    total,
		Limit:    limit,
		Offset:   offset,
		Summary:  summary,
	}, nil
}

func (m *MemStore) GetLicense(_ context.Context, id string) (IssuedLicense, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.licenses[id]
	if !ok {
		return IssuedLicense{}, ErrNotFound
	}
	return l, nil
}

func (m *MemStore) RevokeLicense(_ context.Context, licenseID, reason string, actorID, actorLabel string, now time.Time) (IssuedLicense, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lic, ok := m.licenses[licenseID]
	if !ok {
		return IssuedLicense{}, ErrNotFound
	}
	if lic.RevokedAt != nil {
		return IssuedLicense{}, ErrAlreadyRevoked
	}
	r := strings.TrimSpace(reason)
	inst, hasInst := m.installations[lic.InstallationID]
	isLatest := false
	if hasInst {
		latest := m.latestLicenseLocked(lic.InstallationID)
		isLatest = latest != nil && latest.ID == lic.ID
	}
	// On a v3 package set a license_issued row is a leftover: revoking it touches only
	// that row. Cancelling the whole server is done by voiding its packages.
	if set := m.latestLicenseSetLocked(lic.InstallationID); set != nil && set.FormatVersion >= license.SetFormatVersion {
		isLatest = false
	}

	lic.RevokedAt = &now
	lic.RevokedReason = r
	lic.RevokedBy = actorID
	m.licenses[licenseID] = lic
	if hasInst {
		if isLatest {
			inst.LicenseState = computeAuthoritativeLicenseState(&lic, now)
			inst.UpdatedAt = now
			m.installations[inst.ID] = inst
			t := now.UTC()
			for pid, p := range m.licensePackages[lic.InstallationID] {
				if p.EndedAt == nil {
					p.EndedAt = &t
					p.EndedReason = "void"
					p.EndedBy = actorID
					p.UpdatedAt = t
					m.licensePackages[lic.InstallationID][pid] = p
				}
			}
		}
	}
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "license.revoke", "license", lic.ID, map[string]any{
		"installation_id": lic.InstallationID, "reason": r,
	})
	return lic, nil
}

func (m *MemStore) ClearDuplicateWarning(_ context.Context, instID, actorID, actorLabel string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.installations[instID]
	if !ok {
		return ErrNotFound
	}
	inst.DuplicateWarning = false
	inst.DuplicateWarningReason = ""
	inst.DuplicateWarningAt = nil
	inst.UpdatedAt = now
	m.installations[instID] = inst
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "installation.clear_duplicate_warning", "installation", instID, map[string]any{})
	return nil
}

func (m *MemStore) ListActivationCodes(context.Context) ([]ActivationCode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ActivationCode, 0, len(m.codes))
	for _, ac := range m.codes {
		if c, ok := m.customers[ac.CustomerID]; ok {
			ac.CustomerName = c.Name
		}
		out = append(out, ac)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemStore) CreateActivationCode(_ context.Context, in ActivationCodeCreate, now time.Time) (ActivationCode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.customers[in.CustomerID]
	if !ok {
		return ActivationCode{}, ErrNotFound
	}
	if !c.Active {
		return ActivationCode{}, ErrCustomerInactive
	}
	ac := ActivationCode{
		ID:             newUUIDString(),
		CustomerID:     in.CustomerID,
		CustomerName:   c.Name,
		CodeHash:       in.CodeHash,
		CodePrefix:     in.CodePrefix,
		Label:          strings.TrimSpace(in.Label),
		Seats:          in.Seats,
		Edition:        in.Edition,
		Term:           in.Term,
		DurationMonths: in.DurationMonths,
		ExpiresAt:      in.ExpiresAt,
		CreatedBy:      in.CreatedBy,
		CreatedAt:      now,
	}
	m.codes[ac.ID] = ac
	m.appendAuditLocked(now, "operator", in.CreatedBy, in.ActorLabel, "activation_code.create", "activation_code", ac.ID, map[string]any{
		"customer_id": ac.CustomerID, "customer_name": c.Name, "seats": ac.Seats, "edition": ac.Edition, "term": ac.Term, "code_prefix": ac.CodePrefix,
	})
	return ac, nil
}

func (m *MemStore) RevokeActivationCode(_ context.Context, id, actorID, actorLabel string, now time.Time) (ActivationCode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ac, ok := m.codes[id]
	if !ok {
		return ActivationCode{}, ErrNotFound
	}
	if ac.RevokedAt != nil {
		return ActivationCode{}, ErrAlreadyRevoked
	}
	if ac.UsedAt != nil {
		return ActivationCode{}, ErrCodeUsed
	}
	ac.RevokedAt = &now
	m.codes[id] = ac
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "activation_code.revoke", "activation_code", ac.ID, map[string]any{"code_prefix": ac.CodePrefix})
	return ac, nil
}

func (m *MemStore) ListRegistrationCodes(context.Context) ([]RegistrationCode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]RegistrationCode, 0, len(m.registrationCodes))
	for _, rc := range m.registrationCodes {
		if c, ok := m.customers[rc.CustomerID]; ok {
			rc.CustomerName = c.Name
		}
		out = append(out, rc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemStore) CreateRegistrationCode(_ context.Context, in RegistrationCodeCreate, now time.Time) (RegistrationCode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cust, ok := m.customers[in.CustomerID]
	if !ok {
		return RegistrationCode{}, ErrNotFound
	}
	if !cust.Active {
		return RegistrationCode{}, ErrCustomerInactive
	}
	for _, rc := range m.registrationCodes {
		if rc.CodeHash == in.CodeHash {
			return RegistrationCode{}, ErrDuplicate
		}
	}
	id := newUUIDString()
	rc := RegistrationCode{
		ID:           id,
		CustomerID:   in.CustomerID,
		CustomerName: cust.Name,
		CodeHash:     in.CodeHash,
		CodePrefix:   registrationCodePrefix(id),
		Label:        strings.TrimSpace(in.Label),
		ExpiresAt:    in.ExpiresAt,
		CreatedBy:    in.CreatedBy,
		CreatedAt:    now,
	}
	m.registrationCodes[rc.ID] = rc
	m.appendAuditLocked(now, "operator", in.CreatedBy, in.ActorLabel, "registration_code.create", "registration_code", rc.ID, map[string]any{
		"customer_id": rc.CustomerID, "customer_name": cust.Name, "code_prefix": rc.CodePrefix, "expires_at": rc.ExpiresAt,
	})
	return rc, nil
}

func (m *MemStore) RevokeRegistrationCode(_ context.Context, id, actorID, actorLabel string, now time.Time) (RegistrationCode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rc, ok := m.registrationCodes[id]
	if !ok {
		return RegistrationCode{}, ErrNotFound
	}
	if rc.RevokedAt != nil {
		return RegistrationCode{}, ErrAlreadyRevoked
	}
	if rc.UsedAt != nil {
		return RegistrationCode{}, ErrCodeUsed
	}
	rc.RevokedAt = &now
	m.registrationCodes[id] = rc
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "registration_code.revoke", "registration_code", rc.ID, map[string]any{"code_prefix": rc.CodePrefix})
	return rc, nil
}

func (m *MemStore) RedeemRegistrationCode(_ context.Context, codeHash string, payload RegistrationPayload, clientIP string, now time.Time) (Installation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var target *RegistrationCode
	for _, rc := range m.registrationCodes {
		if rc.CodeHash == codeHash {
			cp := rc
			target = &cp
			break
		}
	}
	if target == nil {
		return Installation{}, ErrNotFound
	}
	if target.UsedAt != nil {
		return Installation{}, ErrCodeUsed
	}
	if target.RevokedAt != nil {
		return Installation{}, ErrCodeRevoked
	}
	if !now.Before(target.ExpiresAt) {
		return Installation{}, ErrCodeExpired
	}
	cust, ok := m.customers[target.CustomerID]
	if !ok {
		return Installation{}, ErrNotFound
	}
	if !cust.Active {
		return Installation{}, ErrCustomerInactive
	}

	instID := ids.Normalize(payload.InstanceID)
	if !ids.IsUUID(instID) {
		return Installation{}, ErrNotFound
	}
	newFP := strings.ToLower(strings.TrimSpace(payload.KeyFingerprint))
	inst, exists := m.installations[instID]
	if exists {
		if inst.CustomerID != target.CustomerID {
			return Installation{}, ErrCustomerMismatch
		}
		if !strings.EqualFold(inst.KeyFingerprint, newFP) {
			return Installation{}, ErrInstallationKeyMismatch
		}
	} else {
		inst = Installation{
			ID:             instID,
			CustomerID:     target.CustomerID,
			PublicKey:      strings.TrimSpace(payload.PublicKey),
			KeyFingerprint: newFP,
			LicenseState:   "unlicensed",
			CreatedAt:      now,
		}
	}
	if s := strings.TrimSpace(payload.Name); s != "" {
		inst.Name = s
	}
	if s := strings.TrimSpace(payload.Platform); s != "" {
		inst.Platform = s
	}
	if s := strings.TrimSpace(payload.Region); s != "" {
		inst.Region = s
	}
	if s := strings.TrimSpace(payload.ServerVersion); s != "" {
		inst.ServerVersion = s
	}
	inst.LastIP = clientIP
	inst.LastRegistrationAt = &now
	inst.LastRegistrationStatus = "succeeded"
	inst.UpdatedAt = now
	m.installations[inst.ID] = inst

	used := now
	target.UsedAt = &used
	target.UsedByInstallationID = inst.ID
	m.registrationCodes[target.ID] = *target
	m.appendAuditLocked(now, "installation", inst.ID, inst.Name, "installation.register", "installation", inst.ID, map[string]any{
		"customer_id": target.CustomerID, "customer_name": cust.Name, "code_id": target.ID, "code_prefix": target.CodePrefix, "client_ip": clientIP,
	})
	return m.buildInstallationLocked(inst, now), nil
}

func (m *MemStore) RedeemActivationCode(_ context.Context, codeHash string, payload ActivationPayload, clientIP string, now time.Time, issueFn func(code ActivationCode) (IssuedLicense, error)) (Installation, IssuedLicense, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var target *ActivationCode
	for id, ac := range m.codes {
		if ac.CodeHash == codeHash {
			cp := ac
			cp.ID = id
			target = &cp
			break
		}
	}
	if target == nil {
		return Installation{}, IssuedLicense{}, ErrNotFound
	}
	if target.UsedAt != nil {
		return Installation{}, IssuedLicense{}, ErrCodeUsed
	}
	if target.RevokedAt != nil {
		return Installation{}, IssuedLicense{}, ErrCodeRevoked
	}
	if now.After(target.ExpiresAt) {
		return Installation{}, IssuedLicense{}, ErrCodeExpired
	}

	cust, ok := m.customers[target.CustomerID]
	if !ok {
		return Installation{}, IssuedLicense{}, ErrNotFound
	}
	if !cust.Active {
		return Installation{}, IssuedLicense{}, ErrCustomerInactive
	}

	newFP := strings.ToLower(strings.TrimSpace(payload.KeyFingerprint))
	inst, exists := m.installations[payload.InstanceID]
	if !exists {
		inst = Installation{
			ID:        payload.InstanceID,
			CreatedAt: now,
		}
	} else {
		if inst.CustomerID != target.CustomerID {
			return Installation{}, IssuedLicense{}, ErrCustomerMismatch
		}
		if !strings.EqualFold(inst.KeyFingerprint, newFP) {
			return Installation{}, IssuedLicense{}, ErrInstallationKeyMismatch
		}
	}
	inst.CustomerID = target.CustomerID
	if payload.Name != "" {
		inst.Name = payload.Name
	}
	if payload.Platform != "" {
		inst.Platform = payload.Platform
	}
	if payload.Region != "" {
		inst.Region = payload.Region
	}
	if payload.ServerVersion != "" {
		inst.ServerVersion = payload.ServerVersion
	}
	inst.PublicKey = strings.TrimSpace(payload.PublicKey)
	inst.KeyFingerprint = newFP
	inst.LastIP = clientIP
	inst.UpdatedAt = now

	lic, err := issueFn(*target)
	if err != nil {
		return Installation{}, IssuedLicense{}, err
	}
	lic.ID = newUUIDString()
	lic.InstallationID = inst.ID
	lic.CreatedAt = now
	inst.LicenseState = computeAuthoritativeLicenseState(&lic, now)

	m.installations[inst.ID] = inst
	m.putLicenseLocked(lic)
	target.UsedAt = &now
	target.UsedByInstallationID = inst.ID
	m.codes[target.ID] = *target
	m.appendAuditLocked(now, "installation", inst.ID, payload.Name, "installation.activate", "installation", inst.ID, map[string]any{
		"customer_id": target.CustomerID, "code_prefix": target.CodePrefix, "license_id": lic.ID, "client_ip": clientIP,
	})
	return m.buildInstallationLocked(inst, now), lic, nil
}

func (m *MemStore) RecordCheckIn(ctx context.Context, payload CheckInPayload, clientIP string, now time.Time) (Installation, error) {
	return m.RecordCheckInWithTrustCaps(ctx, payload, clientIP, nil, now)
}

// ListCustomerInstallations returns one customer's installations, newest first.
func (m *MemStore) ListCustomerInstallations(_ context.Context, customerID string, now time.Time) ([]Installation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Installation{}
	for _, inst := range m.installations {
		if inst.CustomerID != customerID {
			continue
		}
		out = append(out, m.buildInstallationLocked(inst, now))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// ListInstallationActivity returns one installation's activity inside one customer.
func (m *MemStore) ListInstallationActivity(_ context.Context, instID, customerID string, limit int) ([]InstallationActivity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	out := []InstallationActivity{}
	for i := len(m.activities) - 1; i >= 0 && len(out) < limit; i-- {
		if m.activities[i].InstallationID == instID && m.activities[i].CustomerID == customerID {
			out = append(out, m.activities[i])
		}
	}
	return out, nil
}

// CreateRemoteTask stores an operator proposal for an installation that must exist.
func (m *MemStore) CreateRemoteTask(_ context.Context, task RemoteTask, auditDetails map[string]any, now time.Time) (RemoteTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.installations[task.InstallationID]
	if !ok {
		return RemoteTask{}, ErrNotFound
	}
	if task.CustomerID != "" && task.CustomerID != inst.CustomerID {
		return RemoteTask{}, ErrCustomerMismatch
	}
	task.CustomerID = inst.CustomerID
	task.ID = newUUIDString()
	task.ProposedAt = now.UTC()
	task.Status = TaskStatusPendingDelivery
	m.remoteTasks[task.ID] = task
	details := map[string]any{}
	for k, v := range auditDetails {
		details[k] = v
	}
	details["action_type"] = task.ActionType
	details["requires_approval"] = task.RequiresApproval
	details["expires_at"] = task.ExpiresAt
	m.appendAuditLocked(now, "operator", task.ProposedBy, task.ProposedByLabel, "task.propose", "remote_task", task.ID, details)
	m.nextActivityID++
	oldRaw, _ := json.Marshal(map[string]any{})
	newRaw, _ := json.Marshal(map[string]any{"action_type": task.ActionType, "status": task.Status})
	m.activities = append(m.activities, InstallationActivity{
		ID: m.nextActivityID, InstallationID: task.InstallationID, CustomerID: task.CustomerID,
		OccurredAt: now, Kind: "task", Summary: "Task " + task.ActionType + " proposed",
		OldState: oldRaw, NewState: newRaw, TaskID: task.ID,
	})
	return task, nil
}

func (m *MemStore) expireTasksLocked(instID string, now time.Time) {
	expired := 0
	for id, t := range m.remoteTasks {
		if t.InstallationID != instID || !now.After(t.ExpiresAt) || taskStatusTerminal(t.Status) {
			continue
		}
		t.Status = TaskStatusExpired
		m.remoteTasks[id] = t
		m.discardTaskLicenseLocked(id, now)
		expired++
	}
	if expired > 0 {
		m.appendAuditLocked(now, "system", "", "central", "task.expired", "installation", instID, map[string]any{"count": expired})
	}
}

func (m *MemStore) ListRemoteTasks(_ context.Context, instID string, now time.Time) ([]RemoteTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireTasksLocked(instID, now)
	out := []RemoteTask{}
	for _, t := range m.remoteTasks {
		if t.InstallationID == instID {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProposedAt.After(out[j].ProposedAt) })
	return out, nil
}

func (m *MemStore) CancelRemoteTask(_ context.Context, instID, taskID, actorID, actorLabel string, now time.Time) (RemoteTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.remoteTasks[taskID]
	if !ok || t.InstallationID != instID {
		return RemoteTask{}, ErrNotFound
	}
	if taskStatusTerminal(t.Status) {
		return RemoteTask{}, ErrTaskTerminal
	}
	prev := t.Status
	t.Status = TaskStatusCancelled
	m.remoteTasks[taskID] = t
	m.discardTaskLicenseLocked(taskID, now)
	t = m.remoteTasks[taskID]
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "task.cancel", "remote_task", taskID, map[string]any{
		"previous_status": prev, "installation_id": instID,
	})
	return t, nil
}

func (m *MemStore) PollRemoteTasks(_ context.Context, instID string, now time.Time) ([]RemoteTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireTasksLocked(instID, now)
	out := []RemoteTask{}
	for id, t := range m.remoteTasks {
		if t.InstallationID != instID || !t.ExpiresAt.After(now) {
			continue
		}
		switch t.Status {
		case TaskStatusPendingDelivery, TaskStatusDelivered, TaskStatusPendingCustomerApprove, TaskStatusApproved:
			if t.Status == TaskStatusPendingDelivery {
				delivered := now
				t.Status = TaskStatusDelivered
				t.DeliveredAt = &delivered
				m.remoteTasks[id] = t
			}
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProposedAt.Before(out[j].ProposedAt) })
	return out, nil
}

func (m *MemStore) ReportRemoteTask(_ context.Context, report TaskReportRequest, now time.Time, issue TaskLicenseIssuer) (RemoteTask, *IssuedLicense, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.remoteTasks[report.TaskID]
	if !ok || t.InstallationID != report.InstanceID {
		return RemoteTask{}, nil, ErrNotFound
	}
	if taskStatusTerminal(t.Status) {
		if t.Status == report.Status {
			return t, m.licenseForTaskLocked(t), nil
		}
		return RemoteTask{}, nil, ErrTaskTerminal
	}
	// Expiry wins over the same-status shortcut and over any late approval/execution report.
	if !now.Before(t.ExpiresAt) && report.Status != TaskStatusExpired {
		m.expireTaskLocked(t, now)
		return RemoteTask{}, nil, ErrTaskExpired
	}
	// The MDM also repeats "approved" while executing, which is how it fetches the license.
	fetch := t.ActionType == TaskActionSyncLicense && t.Status == TaskStatusExecuting && report.Status == TaskStatusApproved
	if t.Status == report.Status || fetch {
		lic := m.licenseForTaskLocked(t)
		if lic != nil && lic.RevokedAt != nil {
			lic = nil
		}
		return t, lic, nil
	}
	next, ok := taskTransitions(t.Status, report.Status, t.RequiresApproval)
	if !ok {
		return RemoteTask{}, nil, ErrTaskInvalidTransition
	}
	// Captured before the transition so the audit and activity trail keep the real prior state.
	prevStatus := t.Status
	t.Status = next
	if s := strings.TrimSpace(report.Summary); s != "" {
		t.ResultSummary = s
	}
	if len(report.Meta) > 0 {
		t.ResultMeta = sanitizeReportMeta(report.Meta)
	}
	if s := strings.TrimSpace(report.Error); s != "" {
		t.ErrorMessage = s
	}
	if next == TaskStatusApproved || next == TaskStatusRejected {
		t.DecidedAt = &now
	}
	if next == TaskStatusExecuting && t.StartedAt == nil {
		t.StartedAt = &now
	}
	if taskStatusTerminal(next) && t.FinishedAt == nil {
		t.FinishedAt = &now
	}
	var issued *IssuedLicense
	if next == TaskStatusApproved && t.ActionType == TaskActionSyncLicense {
		if t.LicenseID != "" {
			if l, ok := m.licenses[t.LicenseID]; ok {
				cp := l
				issued = &cp
			}
		} else if set := m.latestLicenseSetLocked(t.InstallationID); set == nil || set.FormatVersion < license.SetFormatVersion {
			// A v2 license on a package server would cover its packages, so none is issued.
			if issue == nil {
				return RemoteTask{}, nil, errors.New("sync_license approval requires a license issuer")
			}
			inst := m.installations[t.InstallationID]
			lic, ierr := issue(t, m.buildInstallationLocked(inst, now))
			if ierr != nil {
				return RemoteTask{}, nil, ierr
			}
			lic.ID = newUUIDString()
			lic.InstallationID = t.InstallationID
			lic.CreatedAt = now
			m.putLicenseLocked(lic)
			inst.LicenseState = computeAuthoritativeLicenseState(&lic, now)
			inst.UpdatedAt = now
			m.installations[inst.ID] = inst
			t.LicenseID = lic.ID
			issued = &lic
		}
	}
	m.remoteTasks[t.ID] = t
	if taskEndedUnsuccessfully(next) {
		m.discardTaskLicenseLocked(t.ID, now)
		t = m.remoteTasks[t.ID]
	}
	if action, ok := taskReportAudit[next]; ok {
		m.appendAuditLocked(now, "installation", report.InstanceID, report.InstanceID, action, "remote_task", report.TaskID, map[string]any{
			"installation_id": report.InstanceID, "status": next, "previous_status": prevStatus, "action_type": t.ActionType,
		})
	}
	if taskStatusTerminal(next) {
		// prevStatus is captured before the transition, so the trail never shows the new
		// status as both sides of the diff.
		oldRaw, _ := json.Marshal(map[string]string{"status": prevStatus})
		newRaw, _ := json.Marshal(map[string]string{"status": next})
		m.nextActivityID++
		m.activities = append(m.activities, InstallationActivity{
			ID: m.nextActivityID, InstallationID: t.InstallationID, CustomerID: t.CustomerID,
			OccurredAt: now, Kind: "task", Summary: "Task " + t.ActionType + " " + next,
			OldState: oldRaw, NewState: newRaw, TaskID: t.ID,
		})
	}
	return t, issued, nil
}

// discardTaskLicenseLocked mirrors discardTaskLicense.
func (m *MemStore) discardTaskLicenseLocked(taskID string, now time.Time) {
	t := m.remoteTasks[taskID]
	lic, ok := m.licenses[t.LicenseID]
	if !ok || lic.RevokedAt != nil {
		return
	}
	inst := m.installations[lic.InstallationID]
	if inst.InstalledIssuedAt != nil && !inst.InstalledIssuedAt.Before(lic.IssuedAt) {
		return
	}
	delete(m.licenses, lic.ID)
	t.LicenseID = ""
	m.remoteTasks[taskID] = t
	// A package server's state comes from its set, not from leftover license records.
	if !m.packagedLocked(inst.ID) {
		inst.LicenseState = computeAuthoritativeLicenseState(m.latestLicenseLocked(inst.ID), now)
		inst.UpdatedAt = now
		m.installations[inst.ID] = inst
	}
	m.appendAuditLocked(now, "system", "", "central", "license.discard", "license", lic.ID, map[string]any{
		"installation_id": inst.ID, "task_id": taskID,
	})
}

// packagedLocked reports whether the installation's latest set is a v3 package set.
func (m *MemStore) packagedLocked(instID string) bool {
	set := m.latestLicenseSetLocked(instID)
	return set != nil && set.FormatVersion >= license.SetFormatVersion
}

// licenseForTaskLocked returns the license referenced by a task, if it still exists.
func (m *MemStore) licenseForTaskLocked(t RemoteTask) *IssuedLicense {
	if t.LicenseID == "" {
		return nil
	}
	l, ok := m.licenses[t.LicenseID]
	if !ok {
		return nil
	}
	return &l
}

// expireTaskLocked marks one task expired with audit and activity.
func (m *MemStore) expireTaskLocked(t RemoteTask, now time.Time) {
	t.Status = TaskStatusExpired
	t.FinishedAt = &now
	m.remoteTasks[t.ID] = t
	m.discardTaskLicenseLocked(t.ID, now)
	m.appendAuditLocked(now, "system", "", "central", "task.expired", "remote_task", t.ID, map[string]any{
		"installation_id": t.InstallationID, "action_type": t.ActionType,
	})
	oldRaw, _ := json.Marshal(map[string]string{"status": t.Status})
	newRaw, _ := json.Marshal(map[string]string{"status": TaskStatusExpired})
	m.nextActivityID++
	m.activities = append(m.activities, InstallationActivity{
		ID: m.nextActivityID, InstallationID: t.InstallationID, CustomerID: t.CustomerID,
		OccurredAt: now, Kind: "task", Summary: "Task " + t.ActionType + " expired",
		OldState: oldRaw, NewState: newRaw, TaskID: t.ID,
	})
}

func (m *MemStore) RecordCheckInWithTrustCaps(ctx context.Context, payload CheckInPayload, clientIP string, caps *VerifiedTrustCaps, now time.Time) (Installation, error) {
	res, err := m.RecordCheckInWithCaps(ctx, payload, clientIP, caps, nil, now, nil, nil)
	return res.Installation, err
}

func (m *MemStore) RecordCheckInWithCaps(_ context.Context, payload CheckInPayload, clientIP string, caps *VerifiedTrustCaps, licCaps *VerifiedLicenseCaps, now time.Time, signerV3 SetSigner, signerV2 LegacyV2PayloadSigner) (CheckInStoreResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	instID := ids.Normalize(payload.InstanceID)
	inst, ok := m.installations[instID]
	if !ok {
		return CheckInStoreResult{}, ErrNotFound
	}
	if inst.LastIP != "" && clientIP != "" && inst.LastIP != clientIP && inst.LastCheckinAt != nil && now.Sub(*inst.LastCheckinAt) < RapidIPChangeWindow {
		shouldAuditDup := !inst.DuplicateWarning || inst.DuplicateWarningAt == nil || now.Sub(*inst.DuplicateWarningAt) >= time.Hour
		if shouldAuditDup {
			inst.DuplicateWarning = true
			inst.DuplicateWarningReason = fmt.Sprintf("check-in IP changed rapidly (%s -> %s)", inst.LastIP, clientIP)
			inst.DuplicateWarningAt = &now
			m.appendAuditLocked(now, "installation", inst.ID, inst.ID, "installation.duplicate_identity", "installation", inst.ID, map[string]any{
				"reason": inst.DuplicateWarningReason, "client_ip": clientIP,
			})
		}
	}
	if payload.ServerVersion != "" {
		inst.ServerVersion = payload.ServerVersion
	}
	if payload.AgentVersion != "" {
		inst.AgentVersion = payload.AgentVersion
	}
	inst.DeviceCount = payload.DeviceCount
	inst.SeatsUsed = payload.SeatsUsed

	st := m.setInstStateLocked(instID)
	latestLic := m.latestLicenseLocked(instID)
	latestSet := m.latestLicenseSetLocked(instID)
	var res CheckInStoreResult

	if licCaps != nil && licCaps.SupportsV3 {
		st.SupportsV3 = true
		st.LegacyMDMOnV3 = false
		seqCopy := licCaps.InstalledSequence
		st.MDMInstalledSequence = &seqCopy
		st.MDMInstalledSHA256 = licCaps.InstalledSHA256

		needsConvert := false
		var v2ToConvert *license.Payload
		var convertTrial bool
		if latestSet != nil && latestSet.FormatVersion == 2 && (latestLic == nil || latestLic.RevokedAt == nil) {
			var f license.File
			if json.Unmarshal(latestSet.SignedFile, &f) == nil && f.License.Edition != "" {
				lp := f.License
				v2ToConvert = &lp
				needsConvert = true
				convertTrial = latestLic != nil && latestLic.Kind == LicenseKindTrial
			}
		} else if latestSet == nil && latestLic != nil && latestLic.RevokedAt == nil && latestLic.FormatVersion == 2 {
			var f license.File
			if json.Unmarshal(latestLic.SignedFile, &f) == nil && f.License.Edition != "" {
				lp := f.License
				v2ToConvert = &lp
				needsConvert = true
				convertTrial = latestLic.Kind == LicenseKindTrial
			}
		}

		if needsConvert && v2ToConvert != nil && signerV3 != nil {
			pkg := license.LegacyV2Package(*v2ToConvert)
			if convertTrial {
				pkg.Kind = license.PackageKindTrial
				pkg.Edition = "essential"
				pkg.Term = "monthly"
			}
			// Reuse the projection row's id and issued_at: the kind must be final before the
			// lookup (a backfilled trial is stored as kind trial), and a rollback v2 artifact
			// carries issued_at = rollback time with the package's original (possibly past)
			// expires_at, which the signer rejects.
			for _, existingPkg := range m.licensePackages[instID] {
				if existingPkg.EndedAt == nil && existingPkg.Kind == pkg.Kind {
					pkg.PackageID = existingPkg.ID
					if !existingPkg.IssuedAt.IsZero() {
						pkg.IssuedAt = existingPkg.IssuedAt.UTC()
					}
					break
				}
			}
			if convertTrial {
				exp := pkg.IssuedAt.AddDate(0, 1, 0)
				pkg.ExpiresAt = &exp
				pkg.MaintenanceUntil = nil
			}
			newSeq := NextSequence(st.LastSequence, st.MDMInstalledSequence)
			sf, raw, keyID, serr := signerV3(instID, inst.KeyFingerprint, []license.Package{pkg}, newSeq, now)
			if serr != nil {
				return CheckInStoreResult{}, serr
			}
			setRec := LicenseSetRecord{
				ID: newUUIDString(), InstallationID: instID, Sequence: sf.Set.Sequence,
				KeyID: keyID, FormatVersion: license.SetFormatVersion, IssuedAt: sf.Set.IssuedAt,
				SignedFile: raw, SHA256: license.SetHash(sf.Set), Reason: "convert_v3", CreatedAt: now.UTC(),
			}
			if m.licenseSets == nil {
				m.licenseSets = make(map[string][]LicenseSetRecord)
			}
			m.licenseSets[instID] = append(m.licenseSets[instID], setRec)
			if m.licensePackages == nil {
				m.licensePackages = make(map[string]map[string]LicensePackageRecord)
			}
			if m.licensePackages[instID] == nil {
				m.licensePackages[instID] = make(map[string]LicensePackageRecord)
			}
			recPkg := PackageFromSet(instID, pkg, setRec.ID, now)
			if prev, exists := m.licensePackages[instID][recPkg.ID]; exists && prev.EndedAt == nil {
				recPkg.CreatedAt = prev.CreatedAt
				recPkg.CreatedSetID = prev.CreatedSetID
			}
			m.licensePackages[instID][recPkg.ID] = recPkg
			if setRec.Sequence > st.LastSequence {
				st.LastSequence = setRec.Sequence
			}
			tConv := now.UTC()
			if st.ConvertedV3At == nil {
				st.ConvertedV3At = &tConv
			}
			if st.GraceForfeitedUntil == nil {
				st.GraceForfeitedUntil = license.LegacyGraceForfeitedUntil(*v2ToConvert, now)
			}
			inst.LicenseState = computeAuthoritativeSetState(sf.Set, now)
			m.appendAuditLocked(now, "system", "", "system:checkin", "license.convert_v3", "installation", instID, map[string]any{
				"set_id": setRec.ID, "sequence": setRec.Sequence, "package_id": pkg.PackageID,
				"seats": pkg.Seats, "edition": pkg.Edition, "term": pkg.Term, "expires_at": pkg.ExpiresAt,
				"grace_forfeited_until": st.GraceForfeitedUntil, "resulting_state": inst.LicenseState,
			})
			res.License = setRec.SignedFile
			seqOut := setRec.Sequence
			res.LicenseSequence = &seqOut
			res.LicenseSHA256 = setRec.SHA256
		} else if latestSet != nil && latestSet.FormatVersion >= license.SetFormatVersion && !revokedLicenseActive(latestLic, latestSet) {
			if s, serr := decodeStoredSet(latestSet.SignedFile); serr == nil {
				inst.LicenseState = computeAuthoritativeSetState(s, now)
			} else {
				inst.LicenseState = "expired"
			}
			if licCaps.InstalledSequence <= latestSet.Sequence {
				res.License = latestSet.SignedFile
				seqOut := latestSet.Sequence
				res.LicenseSequence = &seqOut
				res.LicenseSHA256 = latestSet.SHA256
			}
			if licCaps.InstalledSequence == latestSet.Sequence && licCaps.InstalledSHA256 != "" && latestSet.SHA256 != "" && !strings.EqualFold(licCaps.InstalledSHA256, latestSet.SHA256) {
				m.appendAuditLocked(now, "installation", instID, instID, "license.set_conflict", "installation", instID, map[string]any{
					"sequence": latestSet.Sequence, "ls_sha256": latestSet.SHA256, "mdm_sha256": licCaps.InstalledSHA256,
				})
			}
			if licCaps.InstalledSequence > latestSet.Sequence {
				m.appendAuditLocked(now, "installation", instID, instID, "license.mdm_ahead", "installation", instID, map[string]any{
					"server_sequence": latestSet.Sequence, "mdm_installed_sequence": licCaps.InstalledSequence,
				})
			}
		} else if latestLic != nil {
			inst.LicenseState = computeAuthoritativeLicenseState(latestLic, now)
			if latestLic.RevokedAt != nil {
				res.Revoked = true
				res.RevokedAt = latestLic.RevokedAt
				res.RevokedReason = latestLic.RevokedReason
			} else if licenseMatchesInstallation(latestLic.SignedFile, instID, inst.KeyFingerprint) {
				res.License = latestLic.SignedFile
			}
		} else {
			inst.LicenseState = "unlicensed"
		}
	} else {
		if revokedLicenseActive(latestLic, latestSet) {
			inst.LicenseState = "revoked"
			res.Revoked = true
			res.RevokedAt = latestLic.RevokedAt
			res.RevokedReason = latestLic.RevokedReason
		} else if latestSet != nil && latestSet.FormatVersion >= license.SetFormatVersion {
			var activePkgs []LicensePackageRecord
			for _, p := range m.licensePackages[instID] {
				if p.EndedAt == nil {
					activePkgs = append(activePkgs, p)
				}
			}
			if len(activePkgs) == 1 && activePkgs[0].Kind == license.PackageKindBase && signerV2 != nil {
				p := activePkgs[0]
				lp := license.Payload{
					FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: strings.ToLower(strings.TrimSpace(inst.KeyFingerprint)),
					Seats: p.Seats, Edition: p.Edition, Term: p.Term, IssuedAt: now.UTC(),
					ExpiresAt: utcTimePtr(p.ExpiresAt), MaintenanceUntil: utcTimePtr(p.MaintenanceUntil),
				}
				lf, raw, keyID, serr := signerV2(lp)
				if serr != nil {
					return CheckInStoreResult{}, serr
				}
				licKind := ""
				if p.Kind == license.PackageKindTrial {
					licKind = LicenseKindTrial
				}
				v2Lic := IssuedLicense{
					ID: newUUIDString(), InstallationID: instID, KeyID: keyID, FormatVersion: 2,
					Seats: lf.License.Seats, Edition: lf.License.Edition, Term: lf.License.Term,
					IssuedAt: lf.License.IssuedAt, ExpiresAt: lf.License.ExpiresAt, MaintenanceUntil: lf.License.MaintenanceUntil,
					SignedFile: raw, Kind: licKind, CreatedAt: now.UTC(),
				}
				m.putLicenseLocked(v2Lic)
				seq := NextSequence(st.LastSequence, nil)
				v2Set := LicenseSetRecord{
					ID: newUUIDString(), InstallationID: instID, Sequence: seq, KeyID: keyID, FormatVersion: 2,
					IssuedAt: lf.License.IssuedAt, SignedFile: raw, SHA256: license.LegacyV2CanonicalSHA256(lf.License),
					Reason: "rollback_v2", CreatedAt: now.UTC(),
				}
				if m.licenseSets == nil {
					m.licenseSets = make(map[string][]LicenseSetRecord)
				}
				m.licenseSets[instID] = append(m.licenseSets[instID], v2Set)
				if seq > st.LastSequence {
					st.LastSequence = seq
				}
				st.SupportsV3 = false
				st.LegacyMDMOnV3 = false
				inst.LicenseState = computeAuthoritativeLicenseState(&v2Lic, now)
				m.appendAuditLocked(now, "system", "", "system:checkin", "license.rollback_v2", "installation", instID, map[string]any{
					"license_id": v2Lic.ID, "set_id": v2Set.ID, "sequence": v2Set.Sequence, "package_id": p.ID,
				})
				res.License = v2Lic.SignedFile
			} else {
				st.LegacyMDMOnV3 = true
				if s, serr := decodeStoredSet(latestSet.SignedFile); serr == nil {
					inst.LicenseState = computeAuthoritativeSetState(s, now)
				} else {
					inst.LicenseState = "expired"
				}
			}
		} else {
			st.SupportsV3 = false
			st.LegacyMDMOnV3 = false
			inst.LicenseState = computeAuthoritativeLicenseState(latestLic, now)
			if latestLic != nil {
				if latestLic.RevokedAt != nil {
					res.Revoked = true
					res.RevokedAt = latestLic.RevokedAt
					res.RevokedReason = latestLic.RevokedReason
				} else if licenseMatchesInstallation(latestLic.SignedFile, instID, inst.KeyFingerprint) {
					res.License = latestLic.SignedFile
				}
			}
		}
	}
	m.setInstStateLockedSet(instID, st)

	if s := strings.TrimSpace(payload.LastUpdateStatus); s != "" {
		inst.LastUpdateStatus = s
	}
	if v := strings.TrimSpace(payload.LastUpdateVersion); v != "" {
		inst.LastUpdateVersion = v
	}
	if rawUpd := strings.TrimSpace(payload.LastUpdateAt); rawUpd != "" {
		if ts, err := time.Parse(time.RFC3339, rawUpd); err == nil {
			u := ts.UTC()
			inst.LastUpdateAt = &u
		}
	}
	if caps != nil {
		inst.TrustedKeyIDs = append([]string(nil), caps.TrustedKeyIDs...)
		inst.TrustSource = caps.TrustSource
		tCaps := now.UTC()
		inst.TrustedKeysAt = &tCaps
	} else {
		inst.TrustedKeyIDs = nil
		inst.TrustSource = ""
		inst.TrustedKeysAt = nil
	}
	// Metadata-only inventory: only a health-bearing check-in advances the snapshot, so a
	// legacy payload keeps the stored health and both snapshots intact.
	if payload.Health != nil {
		h := *payload.Health
		inst.LastHealth = &h
		newSnap := checkInSnapshot(payload, caps)
		newSnap.LicenseState = inst.LicenseState
		hasBaseline := !snapshotIsZero(inst.CurrentSnapshot)
		if hasBaseline && !snapshotsEqual(inst.CurrentSnapshot, newSnap) {
			inst.PreviousSnapshot = inst.CurrentSnapshot
			oldRaw, _ := json.Marshal(inst.PreviousSnapshot)
			newRaw, _ := json.Marshal(newSnap)
			m.nextActivityID++
			m.activities = append(m.activities, InstallationActivity{
				ID:             m.nextActivityID,
				InstallationID: inst.ID,
				CustomerID:     inst.CustomerID,
				OccurredAt:     now,
				Kind:           "checkin_diff",
				Summary:        "Check-in changed reported state",
				OldState:       oldRaw,
				NewState:       newRaw,
			})
		}
		inst.CurrentSnapshot = newSnap
	}
	if at := parseInstalledIssuedAt(payload.InstalledIssuedAt); at != nil {
		inst.InstalledIssuedAt = at
	}
	t := now
	inst.LastCheckinAt = &t
	inst.LastIP = clientIP
	inst.UpdatedAt = now
	m.installations[inst.ID] = inst
	res.Installation = m.buildInstallationLocked(inst, now)
	return res, nil
}

func (m *MemStore) UpdateInstallationTrustCaps(_ context.Context, instID string, caps VerifiedTrustCaps, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.installations[instID]
	if !ok {
		return ErrNotFound
	}
	inst.TrustedKeyIDs = append([]string(nil), caps.TrustedKeyIDs...)
	inst.TrustSource = caps.TrustSource
	tCaps := now.UTC()
	inst.TrustedKeysAt = &tCaps
	inst.UpdatedAt = now
	m.installations[instID] = inst
	return nil
}

func (m *MemStore) FlagDuplicateIdentity(_ context.Context, instID, reason, clientIP string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.installations[instID]
	if !ok {
		return ErrNotFound
	}
	inst.DuplicateWarning = true
	inst.DuplicateWarningReason = reason
	inst.DuplicateWarningAt = &now
	inst.UpdatedAt = now
	m.installations[instID] = inst
	m.appendAuditLocked(now, "installation", instID, instID, "installation.duplicate_identity", "installation", instID, map[string]any{
		"reason": reason, "client_ip": clientIP,
	})
	return nil
}

func (m *MemStore) RecordAudit(_ context.Context, entry AuditEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextAuditID++
	entry.ID = m.nextAuditID
	if len(entry.Details) == 0 {
		entry.Details = json.RawMessage(`{}`)
	}
	m.audit = append(m.audit, entry)
	return nil
}

func (m *MemStore) ListAudit(_ context.Context, limit int) ([]AuditEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	out := make([]AuditEntry, 0, min(limit, len(m.audit)))
	for i := len(m.audit) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, m.audit[i])
	}
	return out, nil
}

func (m *MemStore) ReplaceAuthorityKeys(_ context.Context, recs []AuthorityKeyRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	for id, k := range m.authorityKeys {
		k = normalizeAuthorityKeyRecord(k)
		if k.State == KeyStateActive || k.Active {
			k.Active = false
			k.State = KeyStateRetired
			if k.RetiredAt == nil {
				t := now
				k.RetiredAt = &t
			}
			m.authorityKeys[id] = k
		}
	}
	for _, r := range recs {
		m.authorityKeys[r.KeyID] = normalizeAuthorityKeyRecord(r)
	}
	return nil
}

func (m *MemStore) RecoverAuthorityAndSecrets(_ context.Context, recs []AuthorityKeyRecord, box *secretbox.Box, resetUnreadableSecrets bool, now time.Time) (RecoveryResetReport, error) {
	if box == nil {
		return RecoveryResetReport{}, errors.New("master key box is required")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	byID := make(map[string]AuthorityKeyRecord, len(recs))
	var activeKeyID string
	for _, r := range recs {
		byID[r.KeyID] = r
		if r.Active {
			activeKeyID = r.KeyID
		}
	}

	for keyID, ek := range m.authorityKeys {
		if inc, ok := byID[keyID]; ok {
			if ek.PublicKey != inc.PublicKey {
				hasIssued := false
				for _, l := range m.licenses {
					if l.KeyID == keyID {
						hasIssued = true
						break
					}
				}
				if m.setupState.CompletedAt != nil || hasIssued {
					return RecoveryResetReport{}, fmt.Errorf("%w: key %s", ErrRecoveryKeyMismatch, keyID)
				}
			}
		} else {
			if _, err := box.Open(ek.PrivateKeySealed, authorityKeyLabel(keyID)); err != nil {
				return RecoveryResetReport{}, fmt.Errorf("%w: existing authority key %s is not in recovery pack and cannot be opened with current master key", ErrRecoveryKeyMismatch, keyID)
			}
		}
	}

	var unreadableOps []Operator
	for _, op := range m.operators {
		if op.TOTPSecretSealed == "" {
			continue
		}
		if _, err := box.Open(op.TOTPSecretSealed, operatorTOTPLabel(op.Email)); err != nil {
			unreadableOps = append(unreadableOps, op)
		}
	}
	sort.Slice(unreadableOps, func(i, j int) bool { return unreadableOps[i].Email < unreadableOps[j].Email })

	var unreadableSettings []string
	for k, v := range m.settings {
		if isUnreadableSealedSetting(k, v, box) {
			unreadableSettings = append(unreadableSettings, k)
		}
	}
	sort.Strings(unreadableSettings)

	if (len(unreadableOps) > 0 || len(unreadableSettings) > 0) && !resetUnreadableSecrets {
		return RecoveryResetReport{}, fmt.Errorf("%w (%d operator 2FA secret(s), %d encrypted setting(s))",
			ErrUnreadableSecretsRequireReset, len(unreadableOps), len(unreadableSettings))
	}

	for id, k := range m.authorityKeys {
		k = normalizeAuthorityKeyRecord(k)
		if k.State == KeyStateActive || k.Active {
			k.Active = false
			k.State = KeyStateRetired
			if k.RetiredAt == nil {
				t := now
				k.RetiredAt = &t
			}
			m.authorityKeys[id] = k
		}
	}
	for _, r := range recs {
		m.authorityKeys[r.KeyID] = normalizeAuthorityKeyRecord(r)
	}

	report := RecoveryResetReport{
		ResetOperators:  make([]string, 0, len(unreadableOps)),
		ClearedSettings: append([]string{}, unreadableSettings...),
	}
	for _, op := range unreadableOps {
		op.TOTPSecretSealed = ""
		op.TOTPEnabled = false
		op.UpdatedAt = now
		m.operators[op.ID] = op
		delete(m.totpLastSteps, op.ID)
		for tok, s := range m.sessions {
			if s.Operator.ID == op.ID {
				delete(m.sessions, tok)
			}
		}
		m.appendAuditLocked(now, "cli", op.ID, "restore-recovery-pack", "operator.2fa_reset", "operator", op.ID, map[string]any{
			"email":  op.Email,
			"reason": "recovery_new_master_key",
		})
		report.ResetOperators = append(report.ResetOperators, op.Email)
	}

	clearedJSON, _ := json.Marshal(sealedSetting{Sealed: ""})
	for _, k := range unreadableSettings {
		m.settings[k] = append([]byte(nil), clearedJSON...)
	}

	t := now
	m.setupState.RecoveryPackDownloadedAt = &t
	tsJSON, _ := json.Marshal(now.UTC().Format(time.RFC3339))
	staleFalse, _ := json.Marshal(false)
	m.settings[SettingLastRecoveryPackAt] = tsJSON
	m.settings[SettingRecoveryPackStale] = staleFalse

	m.appendAuditLocked(now, "cli", "", "restore-recovery-pack", "authority_key.recovery_pack_restored", "authority_key", activeKeyID, map[string]any{
		"restored_keys":            len(recs),
		"active_key_id":            activeKeyID,
		"reset_unreadable_secrets": resetUnreadableSecrets,
		"totp_reset_count":         len(report.ResetOperators),
		"cleared_settings":         report.ClearedSettings,
	})
	return report, nil
}

func (m *MemStore) CountOperators(context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.operators), nil
}

func (m *MemStore) GetSetupState(context.Context) (SetupState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.setupState, nil
}

func (m *MemStore) SetSetupCodeHash(_ context.Context, hash []byte, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setupState.CodeHash = append([]byte(nil), hash...)
	t := now
	m.setupState.CodeCreatedAt = &t
	return nil
}

func (m *MemStore) MarkRecoveryPackDownloaded(_ context.Context, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := now
	m.setupState.RecoveryPackDownloadedAt = &t
	return nil
}

func (m *MemStore) CompleteSetup(_ context.Context, in OperatorCreate, initialSettings map[string][]byte, now time.Time) (Operator, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.operators) > 0 || m.setupState.CompletedAt != nil {
		return Operator{}, ErrDuplicate
	}
	op := Operator{
		ID:               newUUIDString(),
		Email:            auth.NormalizeEmail(in.Email),
		DisplayName:      strings.TrimSpace(in.DisplayName),
		Role:             in.Role,
		PasswordHash:     in.PasswordHash,
		TOTPSecretSealed: in.TOTPSecretSealed,
		TOTPEnabled:      in.TOTPSecretSealed != "",
		TotpDeferred:     in.SkipTOTPEnrollment && in.TOTPSecretSealed == "",
		Active:           true,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	m.operators[op.ID] = op
	for k, v := range initialSettings {
		m.settings[k] = append([]byte(nil), v...)
	}
	m.setupState.CodeHash = nil
	t := now
	m.setupState.CompletedAt = &t
	m.appendAuditLocked(now, "operator", op.ID, op.Email, "setup.complete", "operator", op.ID, map[string]any{"email": op.Email})
	return op, nil
}

func (m *MemStore) GetAllServerSettings(context.Context) (map[string][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string][]byte, len(m.settings))
	for k, v := range m.settings {
		out[k] = append([]byte(nil), v...)
	}
	return out, nil
}

func (m *MemStore) PutServerSettings(_ context.Context, values map[string][]byte, _ string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range values {
		m.settings[k] = append([]byte(nil), v...)
	}
	return nil
}

func (m *MemStore) InsertBackupRun(_ context.Context, run BackupRun) (BackupRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	run.ID = newUUIDString()
	m.backupRuns = append(m.backupRuns, run)
	return run, nil
}

func (m *MemStore) FinishBackupRun(_ context.Context, id, status, fileName string, sizeBytes int64, sha256, errMsg string, finishedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.backupRuns {
		if m.backupRuns[i].ID == id {
			m.backupRuns[i].Status = status
			m.backupRuns[i].FileName = fileName
			m.backupRuns[i].SizeBytes = sizeBytes
			m.backupRuns[i].SHA256 = sha256
			m.backupRuns[i].ErrorMessage = errMsg
			t := finishedAt
			m.backupRuns[i].FinishedAt = &t
			return nil
		}
	}
	return ErrNotFound
}

func (m *MemStore) ListBackupRuns(_ context.Context, limit int) ([]BackupRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	out := make([]BackupRun, 0, min(limit, len(m.backupRuns)))
	for i := len(m.backupRuns) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, m.backupRuns[i])
	}
	return out, nil
}

func (m *MemStore) CreateReleaseToken(_ context.Context, label, prefix string, tokenHash []byte, createdBy string, now time.Time) (ReleaseToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tok := ReleaseToken{
		ID:          newUUIDString(),
		Label:       strings.TrimSpace(label),
		TokenPrefix: prefix,
		TokenHash:   append([]byte(nil), tokenHash...),
		CreatedBy:   createdBy,
		CreatedAt:   now,
	}
	m.releaseTokens[tok.ID] = tok
	return tok, nil
}

func (m *MemStore) ListReleaseTokens(_ context.Context) ([]ReleaseToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ReleaseToken, 0, len(m.releaseTokens))
	for _, tok := range m.releaseTokens {
		out = append(out, tok)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemStore) RevokeReleaseToken(_ context.Context, id, actorID, actorLabel string, now time.Time) (ReleaseToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tok, ok := m.releaseTokens[id]
	if !ok {
		return ReleaseToken{}, ErrNotFound
	}
	if tok.RevokedAt != nil {
		return ReleaseToken{}, ErrAlreadyRevoked
	}
	t := now
	tok.RevokedAt = &t
	m.releaseTokens[id] = tok
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "release_token.revoke", "release_token", tok.ID, map[string]any{"label": tok.Label})
	return tok, nil
}

func (m *MemStore) AuthenticateReleaseToken(_ context.Context, tokenHash []byte, now time.Time) (ReleaseToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, tok := range m.releaseTokens {
		if tok.RevokedAt == nil && bytes.Equal(tok.TokenHash, tokenHash) {
			t := now
			tok.LastUsedAt = &t
			m.releaseTokens[id] = tok
			return tok, nil
		}
	}
	return ReleaseToken{}, ErrNotFound
}

func (m *MemStore) MaxCendoryxAndroidVersionCode(_ context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var maxCode int64
	for _, r := range m.releases {
		if r.Product == release.ProductCendoryx && r.AndroidVersionCode > maxCode {
			maxCode = r.AndroidVersionCode
		}
	}
	return maxCode, nil
}

func (m *MemStore) HasRelease(_ context.Context, product, version string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.releases {
		if r.Product == product && r.Version == version {
			return true, nil
		}
	}
	return false, nil
}

func (m *MemStore) WithReleaseLock(ctx context.Context, product, version string, fn func(context.Context) error) error {
	key := product + "\x00" + version
	m.releaseLockMu.Lock()
	if m.releaseLocks == nil {
		m.releaseLocks = make(map[string]*sync.Mutex)
	}
	lk, ok := m.releaseLocks[key]
	if !ok {
		lk = &sync.Mutex{}
		m.releaseLocks[key] = lk
	}
	m.releaseLockMu.Unlock()

	lk.Lock()
	defer lk.Unlock()
	return fn(ctx)
}

func (m *MemStore) CleanupRuntimeRetention(_ context.Context, now time.Time) (int64, int64, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	sessCutoff := now.Add(-24 * time.Hour)
	throttleCutoff := now.Add(-7 * 24 * time.Hour)

	m.mu.Lock()
	defer m.mu.Unlock()

	var sessDeleted int64
	for k, s := range m.sessions {
		if s.ExpiresAt.Before(sessCutoff) {
			delete(m.sessions, k)
			sessDeleted++
		}
	}

	var throtDeleted int64
	for k, st := range m.throttle {
		lockedOK := st.LockedUntil == nil || st.LockedUntil.Before(throttleCutoff)
		last, hasLast := m.throttleLast[k]
		lastOK := !hasLast || last.IsZero() || last.Before(throttleCutoff)
		if lockedOK && lastOK {
			delete(m.throttle, k)
			delete(m.throttleLast, k)
			throtDeleted++
		}
	}
	return sessDeleted, throtDeleted, nil
}

func (m *MemStore) CreateRelease(_ context.Context, rec ReleaseRecord, actorType, actorID, actorLabel string, now time.Time) (ReleaseRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var maxCode int64
	for _, existing := range m.releases {
		if existing.Product == rec.Product && existing.Version == rec.Version {
			return ReleaseRecord{}, ErrDuplicate
		}
		if existing.Product == release.ProductCendoryx && existing.AndroidVersionCode > maxCode {
			maxCode = existing.AndroidVersionCode
		}
	}
	if rec.Product == release.ProductCendoryx && rec.AndroidVersionCode > 0 && rec.AndroidVersionCode <= maxCode {
		return ReleaseRecord{}, fmt.Errorf("%w: got %d, must be > %d", ErrVersionCodeRegression, rec.AndroidVersionCode, maxCode)
	}
	rec.ID = newUUIDString()
	rec.CreatedAt = now
	rec.EffectiveChannel = rec.effectiveChannel()
	m.releases[rec.ID] = rec
	m.appendAuditLocked(now, actorType, actorID, actorLabel, "release.upload", "release", rec.ID,
		map[string]any{"product": rec.Product, "version": rec.Version, "channel": rec.Channel, "signer_key_id": rec.SignerKeyID, "android_version_code": rec.AndroidVersionCode})
	return rec, nil
}

func (m *MemStore) ListReleases(_ context.Context, product string) ([]ReleaseRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []ReleaseRecord{}
	for _, r := range m.releases {
		if product != "" && r.Product != product {
			continue
		}
		r.EffectiveChannel = r.effectiveChannel()
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ReleasedAt.After(out[j].ReleasedAt) })
	return out, nil
}

func (m *MemStore) GetRelease(_ context.Context, id string) (ReleaseRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.releases[id]
	if !ok {
		return ReleaseRecord{}, ErrNotFound
	}
	r.EffectiveChannel = r.effectiveChannel()
	return r, nil
}

func (m *MemStore) PromoteRelease(_ context.Context, id, channel, actor string) (ReleaseRecord, error) {
	if !release.ValidChannel(channel) {
		return ReleaseRecord{}, fmt.Errorf("invalid channel %q", channel)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.releases[id]
	if !ok {
		return ReleaseRecord{}, ErrNotFound
	}
	r.PublishedChannel = channel
	r.EffectiveChannel = r.effectiveChannel()
	m.releases[id] = r
	m.appendAuditLocked(time.Now().UTC(), "operator", "", actor, "release.promote", "release", r.ID,
		map[string]any{"product": r.Product, "version": r.Version, "channel": channel})
	return r, nil
}

func (m *MemStore) YankRelease(_ context.Context, id, reason, actor string, now time.Time) (ReleaseRecord, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	reason = strings.TrimSpace(reason)
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.releases[id]
	if !ok {
		return ReleaseRecord{}, ErrNotFound
	}
	t := now.UTC()
	r.YankedAt = &t
	r.YankedReason = reason
	r.YankedBy = actor
	r.EffectiveChannel = r.effectiveChannel()
	m.releases[id] = r
	m.appendAuditLocked(t, "operator", "", actor, "release.yank", "release", r.ID,
		map[string]any{"product": r.Product, "version": r.Version, "reason": reason})
	return r, nil
}

func (m *MemStore) UnyankRelease(_ context.Context, id, actor string) (ReleaseRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.releases[id]
	if !ok {
		return ReleaseRecord{}, ErrNotFound
	}
	r.YankedAt = nil
	r.YankedReason = ""
	r.YankedBy = ""
	r.EffectiveChannel = r.effectiveChannel()
	m.releases[id] = r
	m.appendAuditLocked(time.Now().UTC(), "operator", "", actor, "release.unyank", "release", r.ID,
		map[string]any{"product": r.Product, "version": r.Version})
	return r, nil
}

func (m *MemStore) SetInstallationPin(_ context.Context, id, version, actor string) (Installation, error) {
	now := time.Now().UTC()
	version = strings.TrimSpace(version)
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.installations[id]
	if !ok {
		return Installation{}, ErrNotFound
	}
	inst.PinnedVersion = version
	inst.UpdatedAt = now
	m.installations[id] = inst
	m.appendAuditLocked(now, "operator", "", actor, "installation.pin", "installation", inst.ID,
		map[string]any{"pinned_version": version})
	return m.buildInstallationLocked(inst, now), nil
}

func (m *MemStore) InsertUpdateRun(_ context.Context, run UpdateRun) (UpdateRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if run.ID == "" {
		run.ID = newUUIDString()
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now().UTC()
	}
	if run.Status == "" {
		run.Status = "running"
	}
	if run.Product == "" {
		run.Product = release.ProductLicenseServer
	}
	m.updateRuns = append(m.updateRuns, run)
	return run, nil
}

func (m *MemStore) SetUpdaterRunID(_ context.Context, id, updaterRunID, toVersion string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.updateRuns {
		if m.updateRuns[i].ID == id {
			if updaterRunID != "" {
				m.updateRuns[i].UpdaterRunID = updaterRunID
			}
			if toVersion != "" {
				m.updateRuns[i].ToVersion = toVersion
			}
			return nil
		}
	}
	return ErrNotFound
}

func (m *MemStore) FinishUpdateRun(_ context.Context, id, status, toVersion, backupPath, rollbackReason, errMsg string, finishedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.updateRuns {
		if m.updateRuns[i].ID == id {
			m.updateRuns[i].Status = status
			if toVersion != "" {
				m.updateRuns[i].ToVersion = toVersion
			}
			if backupPath != "" {
				m.updateRuns[i].BackupPath = backupPath
			}
			m.updateRuns[i].RollbackReason = rollbackReason
			m.updateRuns[i].ErrorMessage = errMsg
			t := finishedAt
			if t.IsZero() {
				t = time.Now().UTC()
			}
			m.updateRuns[i].FinishedAt = &t
			return nil
		}
	}
	return ErrNotFound
}

func (m *MemStore) ListUpdateRuns(_ context.Context, limit int) ([]UpdateRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	out := make([]UpdateRun, 0, min(limit, len(m.updateRuns)))
	for i := len(m.updateRuns) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, m.updateRuns[i])
	}
	return out, nil
}

// ---- ADR 0066 Fase A: v3 sets & packages (MemStore parity with PGStore) ------------

// InsertLicenseSet mirrors PGStore.InsertLicenseSet: allocates the next sequence when
// rec.Sequence == 0, stores the set under the store mutex, and returns
// ErrSequenceConflict when a different set already holds that sequence.
func (m *MemStore) InsertLicenseSet(_ context.Context, rec LicenseSetRecord, actorID, actorLabel string, now time.Time) (LicenseSetRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec = normalizeLicSet(rec)
	inst, ok := m.installations[rec.InstallationID]
	if !ok {
		return LicenseSetRecord{}, ErrNotFound
	}
	if m.licenseSets == nil {
		m.licenseSets = make(map[string][]LicenseSetRecord)
	}
	if rec.ID == "" {
		rec.ID = newUUIDString()
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now.UTC()
	}
	if rec.Sequence < 0 {
		return LicenseSetRecord{}, errors.New("sequence must be >= 0")
	}
	if rec.Sequence > 0 {
		if err := validateSetRecordForStore(rec); err != nil {
			return LicenseSetRecord{}, err
		}
	}
	st := m.setInstStateLocked(rec.InstallationID)
	if rec.Sequence == 0 && rec.FormatVersion != 2 {
		rec.FormatVersion = license.SetFormatVersion
		rec.Sequence = NextSequence(st.LastSequence, st.MDMInstalledSequence)
	}
	if err := validateSetRecordForStore(rec); err != nil {
		return LicenseSetRecord{}, err
	}
	for _, existing := range m.licenseSets[rec.InstallationID] {
		if existing.Sequence == rec.Sequence {
			if existing.SHA256 != "" && rec.SHA256 != "" && existing.SHA256 == rec.SHA256 {
				return existing, nil
			}
			return LicenseSetRecord{}, ErrSequenceConflict
		}
	}
	m.licenseSets[rec.InstallationID] = append(m.licenseSets[rec.InstallationID], rec)
	if rec.Sequence > st.LastSequence {
		st.LastSequence = rec.Sequence
	}
	m.setInstStateLockedSet(rec.InstallationID, st)
	inst.UpdatedAt = now.UTC()
	m.installations[inst.ID] = inst
	m.appendAuditLocked(now.UTC(), "operator", actorID, actorLabel, "license.set_issue", "installation", rec.InstallationID, map[string]any{
		"set_id": rec.ID, "sequence": rec.Sequence, "format_version": rec.FormatVersion, "reason": rec.Reason, "sha256": rec.SHA256,
	})
	return rec, nil
}

func (m *MemStore) ListLicenseSets(_ context.Context, instID string) ([]LicenseSetRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]LicenseSetRecord{}, m.licenseSets[ids.Normalize(instID)]...)
	sort.Slice(out, func(i, j int) bool { return out[i].Sequence > out[j].Sequence })
	return out, nil
}

func (m *MemStore) LatestLicenseSet(_ context.Context, instID string) (*LicenseSetRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var latest *LicenseSetRecord
	for _, r := range m.licenseSets[ids.Normalize(instID)] {
		if latest == nil || r.Sequence > latest.Sequence {
			cp := r
			latest = &cp
		}
	}
	return latest, nil
}

// UpsertLicensePackage mirrors PGStore.UpsertLicensePackage (and its ended-package and
// cross-installation guards). package_id is a global primary key in PostgreSQL, so an id
// owned by another installation is rejected with ErrSequenceConflict, never duplicated.
func (m *MemStore) UpsertLicensePackage(_ context.Context, p LicensePackageRecord, now time.Time) (LicensePackageRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.ID == "" {
		p.ID = newUUIDString()
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now.UTC()
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now.UTC()
	}
	p = normalizeLicPackage(p)
	if _, ok := m.installations[p.InstallationID]; !ok {
		return LicensePackageRecord{}, ErrNotFound
	}
	if err := validatePackageRecordForStore(p); err != nil {
		return LicensePackageRecord{}, err
	}
	if m.licensePackages == nil {
		m.licensePackages = make(map[string]map[string]LicensePackageRecord)
	}
	for instID, pkgs := range m.licensePackages {
		if instID == p.InstallationID {
			continue
		}
		if _, taken := pkgs[p.ID]; taken {
			return LicensePackageRecord{}, ErrSequenceConflict
		}
	}
	if m.licensePackages[p.InstallationID] == nil {
		m.licensePackages[p.InstallationID] = make(map[string]LicensePackageRecord)
	}
	if existing, ok := m.licensePackages[p.InstallationID][p.ID]; ok {
		if existing.EndedAt != nil {
			return existing, nil
		}
		p.CreatedAt = existing.CreatedAt
		p.CreatedSetID = existing.CreatedSetID
	}
	// Partial unique indexes: one active base / edition / trial per installation.
	for id, other := range m.licensePackages[p.InstallationID] {
		if id == p.ID || other.EndedAt != nil {
			continue
		}
		if other.Kind == p.Kind && (p.Kind == "base" || p.Kind == "edition" || p.Kind == "trial") {
			return LicensePackageRecord{}, ErrSequenceConflict
		}
	}
	m.licensePackages[p.InstallationID][p.ID] = p
	return p, nil
}

// VoidLicensePackage mirrors PGStore.VoidLicensePackage.
func (m *MemStore) VoidLicensePackage(_ context.Context, instID, packageID, reason, endedSetID, actorID string, now time.Time) (LicensePackageRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if reason != "void" && reason != "trial_superseded" {
		return LicensePackageRecord{}, errors.New("ended reason must be void or trial_superseded")
	}
	instID = ids.Normalize(instID)
	p, ok := m.licensePackages[instID][ids.Normalize(packageID)]
	if !ok {
		return LicensePackageRecord{}, ErrNotFound
	}
	if p.EndedAt != nil {
		return LicensePackageRecord{}, ErrAlreadyRevoked
	}
	t := now.UTC()
	p.EndedAt = &t
	p.EndedReason = reason
	p.EndedBy = actorID
	p.EndedSetID = endedSetID
	p.UpdatedAt = t
	m.licensePackages[instID][p.ID] = p
	return p, nil
}

func (m *MemStore) ListLicensePackages(_ context.Context, instID string) ([]LicensePackageRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	instID = ids.Normalize(instID)
	out := make([]LicensePackageRecord, 0, len(m.licensePackages[instID]))
	for _, p := range m.licensePackages[instID] {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		ai, aj := out[i].EndedAt == nil, out[j].EndedAt == nil
		if ai != aj {
			return ai
		}
		if !out[i].IssuedAt.Equal(out[j].IssuedAt) {
			return out[i].IssuedAt.After(out[j].IssuedAt)
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *MemStore) setInstStateLocked(instID string) LicenseSetInstallationState {
	if m.setStates == nil {
		m.setStates = make(map[string]LicenseSetInstallationState)
	}
	return m.setStates[ids.Normalize(instID)]
}

func (m *MemStore) setInstStateLockedSet(instID string, st LicenseSetInstallationState) {
	if m.setStates == nil {
		m.setStates = make(map[string]LicenseSetInstallationState)
	}
	m.setStates[ids.Normalize(instID)] = st
}

// GetLicenseSetInstallationState mirrors PGStore.GetLicenseSetInstallationState.
func (m *MemStore) GetLicenseSetInstallationState(_ context.Context, instID string) (LicenseSetInstallationState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.installations[ids.Normalize(instID)]; !ok {
		return LicenseSetInstallationState{}, ErrNotFound
	}
	return m.setInstStateLocked(instID), nil
}

// SetLicenseSetInstallationState stores the v3 conversion bookkeeping for an installation.
func (m *MemStore) SetLicenseSetInstallationState(instID string, st LicenseSetInstallationState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setInstStateLockedSet(instID, st)
}

func (m *MemStore) loadPlanInputMemLocked(instID string, now time.Time) (PlanInput, Installation, bool, error) {
	instID = ids.Normalize(instID)
	inst, ok := m.installations[instID]
	if !ok {
		return PlanInput{}, Installation{}, false, ErrNotFound
	}
	custActive := true
	if c, ok := m.customers[inst.CustomerID]; ok {
		custActive = c.Active
	}
	st := m.setInstStateLocked(instID)
	in := PlanInput{
		Now:             now.UTC(),
		InstallationID:  instID,
		SupportsV3:      st.SupportsV3,
		LastSequence:    st.LastSequence,
		TrialUsedAt:     utcTimePtr(st.TrialUsedAt),
		MDMSequence:     st.MDMInstalledSequence,
		DevicesUsed:     inst.DeviceCount,
		EndedPackageIDs: make(map[string]bool),
	}
	if latestSet := m.latestLicenseSetLocked(instID); latestSet != nil {
		cp := *latestSet
		in.CurrentSet = &cp
		in.HasAnyHistory = true
	}
	if latestLic := m.latestLicenseLocked(instID); latestLic != nil {
		in.HasAnyHistory = true
		if latestLic.RevokedAt != nil {
			if in.CurrentSet == nil || in.CurrentSet.FormatVersion == 2 {
				in.Revoked = true
			}
		} else {
			cp := *latestLic
			in.LegacyV2 = &cp
		}
		if latestLic.Kind == LicenseKindTrial && in.TrialUsedAt == nil {
			t := latestLic.CreatedAt.UTC()
			in.TrialUsedAt = &t
		}
	}
	if !in.HasAnyHistory {
		for _, l := range m.licenses {
			if ids.Normalize(l.InstallationID) == instID {
				in.HasAnyHistory = true
				break
			}
		}
	}
	for _, p := range m.licensePackages[instID] {
		if p.EndedAt != nil {
			in.EndedPackageIDs[ids.Normalize(p.ID)] = true
		} else {
			in.ActivePackages = append(in.ActivePackages, p)
		}
	}
	sort.Slice(in.ActivePackages, func(i, j int) bool {
		if !in.ActivePackages[i].IssuedAt.Equal(in.ActivePackages[j].IssuedAt) {
			return in.ActivePackages[i].IssuedAt.Before(in.ActivePackages[j].IssuedAt)
		}
		if in.ActivePackages[i].Kind != in.ActivePackages[j].Kind {
			return in.ActivePackages[i].Kind < in.ActivePackages[j].Kind
		}
		return in.ActivePackages[i].ID < in.ActivePackages[j].ID
	})
	return in, inst, custActive, nil
}

func (m *MemStore) PlanLicenseChange(_ context.Context, instID string, req PlanRequest, now time.Time) (LicensePlan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	in, _, _, err := m.loadPlanInputMemLocked(instID, now)
	if err != nil {
		return LicensePlan{}, err
	}
	return PlanChange(in, req)
}

func (m *MemStore) applyPackageMutationsMemLocked(instID, setID string, plan LicensePlan, actorID string, now time.Time) {
	if m.licensePackages == nil {
		m.licensePackages = make(map[string]map[string]LicensePackageRecord)
	}
	if m.licensePackages[instID] == nil {
		m.licensePackages[instID] = make(map[string]LicensePackageRecord)
	}
	for _, endID := range plan.endedPackageIDs {
		reason := plan.endedReason
		if reason == "" {
			reason = "void"
		}
		if rec, ok := m.licensePackages[instID][ids.Normalize(endID)]; ok && rec.EndedAt == nil {
			t := now.UTC()
			rec.EndedAt = &t
			rec.EndedReason = reason
			rec.EndedBy = actorID
			rec.EndedSetID = setID
			rec.UpdatedAt = t
			m.licensePackages[instID][rec.ID] = rec
		}
	}
	for _, pkg := range plan.upsertPackages {
		pid := ids.Normalize(pkg.PackageID)
		rec, exists := m.licensePackages[instID][pid]
		if !exists {
			rec = LicensePackageRecord{
				ID:             pid,
				InstallationID: instID,
				CreatedSetID:   setID,
				CreatedAt:      now,
			}
		}
		rec.Kind = pkg.Kind
		rec.Seats = pkg.Seats
		rec.Edition = pkg.Edition
		rec.Term = pkg.Term
		rec.IssuedAt = pkg.IssuedAt.UTC()
		rec.ExpiresAt = utcTimePtr(pkg.ExpiresAt)
		rec.MaintenanceUntil = utcTimePtr(pkg.MaintenanceUntil)
		rec.UpdatedSetID = setID
		rec.UpdatedAt = now
		m.licensePackages[instID][pid] = rec
	}
}

func (m *MemStore) ExecuteLicenseChange(_ context.Context, instID string, req LicenseChangeExecRequest, signerV3 SetSigner, signerV2 LegacyV2PayloadSigner, actorID, actorLabel string, now time.Time) (LicenseChangeResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now = now.UTC()
	instID = ids.Normalize(instID)
	o := req.offline
	if o == nil {
		return m.executeLicenseChangeLocked(instID, req, signerV3, signerV2, actorID, actorLabel, now)
	}
	// Mirror the PG transaction: a refused plan leaves no installation and no v3 flag behind.
	inst, err := m.offlineInstallationLocked(o.customerID, o.request, now)
	if err != nil {
		return LicenseChangeResult{}, err
	}
	prev, existed := m.installations[instID]
	prevState := m.setInstStateLocked(instID)
	m.installations[instID] = inst
	st := prevState
	st.SupportsV3 = true
	m.setInstStateLockedSet(instID, st)
	res, err := m.executeLicenseChangeLocked(instID, req, signerV3, signerV2, actorID, actorLabel, now)
	if err != nil || o.preview {
		m.setInstStateLockedSet(instID, prevState)
		if existed {
			m.installations[instID] = prev
		} else {
			delete(m.installations, instID)
		}
		return res, err
	}
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "license.offline_sign", "installation", instID, offlineSignAudit(o, res.Plan))
	return res, nil
}

func (m *MemStore) executeLicenseChangeLocked(instID string, req LicenseChangeExecRequest, signerV3 SetSigner, signerV2 LegacyV2PayloadSigner, actorID, actorLabel string, now time.Time) (LicenseChangeResult, error) {
	in, inst, custActive, err := m.loadPlanInputMemLocked(instID, now)
	if err != nil {
		return LicenseChangeResult{}, err
	}
	if !custActive {
		return LicenseChangeResult{}, ErrCustomerInactive
	}
	plan, err := PlanChange(in, req.PlanRequest)
	if err != nil {
		return LicenseChangeResult{}, err
	}
	if req.offline != nil && req.offline.preview {
		return LicenseChangeResult{Plan: plan}, nil
	}
	if err := checkPlanPreconditions(plan, req.ExpectedPlanHash, req.AcknowledgeDowngrade, req.ConfirmConversion); err != nil {
		return LicenseChangeResult{}, err
	}
	if req.offline != nil {
		plan.SequenceAfter = offlineSequence(plan.SequenceAfter, now)
	}

	var res LicenseChangeResult
	res.Plan = plan
	res.Legacy = plan.LegacyMDM
	res.Packages = plan.PackagesAfter

	st := m.setInstStateLocked(instID)
	if !plan.LegacyMDM {
		if signerV3 == nil {
			return LicenseChangeResult{}, errors.New("v3 set signer is required")
		}
		sf, raw, keyID, err := signerV3(instID, strings.ToLower(strings.TrimSpace(inst.KeyFingerprint)), plan.nextPackages, plan.SequenceAfter, now)
		if err != nil {
			return LicenseChangeResult{}, err
		}
		setRec := LicenseSetRecord{
			ID:             newUUIDString(),
			InstallationID: instID,
			Sequence:       sf.Set.Sequence,
			KeyID:          keyID,
			FormatVersion:  license.SetFormatVersion,
			IssuedAt:       sf.Set.IssuedAt,
			SignedFile:     raw,
			SHA256:         license.SetHash(sf.Set),
			Reason:         plan.setReason,
			IssuedBy:       actorID,
			CreatedAt:      now,
		}
		for _, existing := range m.licenseSets[instID] {
			if existing.Sequence == setRec.Sequence {
				return LicenseChangeResult{}, ErrSequenceConflict
			}
		}
		m.licenseSets[instID] = append(m.licenseSets[instID], setRec)
		m.applyPackageMutationsMemLocked(instID, setRec.ID, plan, actorID, now)

		if setRec.Sequence > st.LastSequence {
			st.LastSequence = setRec.Sequence
		}
		if plan.Action == "trial" && st.TrialUsedAt == nil {
			t := now
			st.TrialUsedAt = &t
		}
		if plan.FormatBefore == 2 && st.ConvertedV3At == nil {
			t := now
			st.ConvertedV3At = &t
		}
		if plan.GraceForfeited.Applies && st.GraceForfeitedUntil == nil && plan.GraceForfeited.Until != nil {
			t := plan.GraceForfeited.Until.UTC()
			st.GraceForfeitedUntil = &t
		}
		m.setInstStateLockedSet(instID, st)
		inst.LicenseState = plan.After.State
		inst.UpdatedAt = now
		m.installations[instID] = inst

		if plan.FormatBefore == 2 {
			m.appendAuditLocked(now, "operator", actorID, actorLabel, "license.convert_v3", "installation", instID, map[string]any{
				"set_id": setRec.ID, "sequence": setRec.Sequence, "grace_forfeited_until": plan.GraceForfeited.Until, "plan": planAuditSummary(plan),
			})
		}
		if plan.Action == "renew" {
			m.appendAuditLocked(now, "operator", actorID, actorLabel, "license.renew", "installation", instID, map[string]any{
				"set_id":                 setRec.ID,
				"sequence":               setRec.Sequence,
				"package_id":             targetPackageID(plan),
				"before":                 plan.targetPackageBefore,
				"after":                  plan.targetPackageAfter,
				"acknowledged_downgrade": req.AcknowledgeDowngrade,
				"plan":                   planAuditSummary(plan),
			})
		} else {
			m.appendAuditLocked(now, "operator", actorID, actorLabel, "license.package_issue", "installation", instID, map[string]any{
				"set_id":     setRec.ID,
				"sequence":   setRec.Sequence,
				"action":     plan.Action,
				"package_id": firstUpsertPackageID(plan),
				"plan":       planAuditSummary(plan),
			})
		}
		res.Set = &setRec
		res.Sequence = setRec.Sequence
	} else {
		if signerV2 == nil || plan.legacyV2 == nil {
			return LicenseChangeResult{}, errors.New("v2 license signer is required")
		}
		lp := license.Payload{
			FormatVersion:          2,
			InstanceID:             instID,
			InstanceKeyFingerprint: strings.ToLower(strings.TrimSpace(inst.KeyFingerprint)),
			Seats:                  plan.legacyV2.Seats,
			Edition:                plan.legacyV2.Edition,
			Term:                   plan.legacyV2.Term,
			IssuedAt:               now,
			ExpiresAt:              utcTimePtr(plan.legacyV2.ExpiresAt),
			MaintenanceUntil:       utcTimePtr(plan.legacyV2.MaintenanceUntil),
		}
		lf, raw, keyID, err := signerV2(lp)
		if err != nil {
			return LicenseChangeResult{}, err
		}
		lic := IssuedLicense{
			ID:               newUUIDString(),
			InstallationID:   instID,
			KeyID:            keyID,
			FormatVersion:    2,
			Seats:            lf.License.Seats,
			Edition:          lf.License.Edition,
			Term:             lf.License.Term,
			IssuedAt:         lf.License.IssuedAt,
			ExpiresAt:        lf.License.ExpiresAt,
			MaintenanceUntil: lf.License.MaintenanceUntil,
			SignedFile:       raw,
			IssuedBy:         actorID,
			Kind:             plan.legacyV2.Kind,
			CreatedAt:        now,
		}
		m.putLicenseLocked(lic)
		setRec := LicenseSetRecord{
			ID:             newUUIDString(),
			InstallationID: instID,
			Sequence:       plan.SequenceAfter,
			KeyID:          keyID,
			FormatVersion:  2,
			IssuedAt:       lf.License.IssuedAt,
			SignedFile:     raw,
			SHA256:         license.LegacyV2CanonicalSHA256(lf.License),
			Reason:         plan.setReason,
			IssuedBy:       actorID,
			CreatedAt:      now,
		}
		for _, existing := range m.licenseSets[instID] {
			if existing.Sequence == setRec.Sequence {
				return LicenseChangeResult{}, ErrSequenceConflict
			}
		}
		m.licenseSets[instID] = append(m.licenseSets[instID], setRec)
		m.applyPackageMutationsMemLocked(instID, setRec.ID, plan, actorID, now)

		if setRec.Sequence > st.LastSequence {
			st.LastSequence = setRec.Sequence
		}
		if plan.Action == "trial" && st.TrialUsedAt == nil {
			t := now
			st.TrialUsedAt = &t
		}
		m.setInstStateLockedSet(instID, st)
		inst.LicenseState = computeAuthoritativeLicenseState(&lic, now)
		inst.UpdatedAt = now
		m.installations[instID] = inst

		m.appendAuditLocked(now, "operator", actorID, actorLabel, "license.issue", "installation", instID, map[string]any{
			"license_id": lic.ID, "seats": lic.Seats, "edition": lic.Edition, "term": lic.Term, "key_id": lic.KeyID,
			"action": plan.Action, "acknowledged_downgrade": req.AcknowledgeDowngrade, "plan": planAuditSummary(plan),
		})
		res.Set = &setRec
		res.Sequence = setRec.Sequence
		res.IssuedLicense = &lic
	}
	return res, nil
}

func (m *MemStore) VoidInstallationPackage(_ context.Context, instID, packageID, reason string, req VoidPackageExecRequest, signerV3 SetSigner, actorID, actorLabel string, now time.Time) (LicenseChangeResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now = now.UTC()
	instID = ids.Normalize(instID)
	packageID = ids.Normalize(packageID)
	reason = strings.TrimSpace(reason)

	in, inst, _, err := m.loadPlanInputMemLocked(instID, now)
	if err != nil {
		return LicenseChangeResult{}, err
	}
	plan, err := PlanChange(in, PlanRequest{
		Action:            "void",
		PackageID:         packageID,
		ExpectedSequence:  req.ExpectedSequence,
		ConfirmConversion: req.ConfirmConversion,
		Reason:            reason,
	})
	if err != nil {
		return LicenseChangeResult{}, err
	}
	if err := checkPlanPreconditions(plan, req.ExpectedPlanHash, false, req.ConfirmConversion); err != nil {
		return LicenseChangeResult{}, err
	}

	var res LicenseChangeResult
	res.Plan = plan
	res.Legacy = plan.LegacyMDM
	res.Packages = plan.PackagesAfter

	if plan.LegacyMDM {
		if rec, ok := m.licensePackages[instID][packageID]; ok && rec.EndedAt == nil {
			t := now
			rec.EndedAt = &t
			rec.EndedReason = "void"
			rec.EndedBy = actorID
			rec.UpdatedAt = t
			m.licensePackages[instID][packageID] = rec
		}
		for id, l := range m.licenses {
			if ids.Normalize(l.InstallationID) == instID && l.RevokedAt == nil {
				t := now
				l.RevokedAt = &t
				l.RevokedReason = reason
				l.RevokedBy = actorID
				m.licenses[id] = l
			}
		}
		inst.LicenseState = "revoked"
		inst.UpdatedAt = now
		m.installations[instID] = inst
		m.appendAuditLocked(now, "operator", actorID, actorLabel, "license.package_void", "installation", instID, map[string]any{
			"package_id": packageID, "reason": reason, "legacy": true, "plan": planAuditSummary(plan),
		})
		res.Sequence = plan.SequenceBefore
		return res, nil
	}

	if signerV3 == nil {
		return LicenseChangeResult{}, errors.New("v3 set signer is required")
	}
	sf, raw, keyID, err := signerV3(instID, strings.ToLower(strings.TrimSpace(inst.KeyFingerprint)), plan.nextPackages, plan.SequenceAfter, now)
	if err != nil {
		return LicenseChangeResult{}, err
	}
	setRec := LicenseSetRecord{
		ID:             newUUIDString(),
		InstallationID: instID,
		Sequence:       sf.Set.Sequence,
		KeyID:          keyID,
		FormatVersion:  license.SetFormatVersion,
		IssuedAt:       sf.Set.IssuedAt,
		SignedFile:     raw,
		SHA256:         license.SetHash(sf.Set),
		Reason:         "void",
		IssuedBy:       actorID,
		CreatedAt:      now,
	}
	for _, existing := range m.licenseSets[instID] {
		if existing.Sequence == setRec.Sequence {
			return LicenseChangeResult{}, ErrSequenceConflict
		}
	}
	m.licenseSets[instID] = append(m.licenseSets[instID], setRec)
	if rec, ok := m.licensePackages[instID][packageID]; ok && rec.EndedAt == nil {
		t := now
		rec.EndedAt = &t
		rec.EndedReason = "void"
		rec.EndedBy = actorID
		rec.EndedSetID = setRec.ID
		rec.UpdatedAt = t
		m.licensePackages[instID][packageID] = rec
	}
	st := m.setInstStateLocked(instID)
	if setRec.Sequence > st.LastSequence {
		st.LastSequence = setRec.Sequence
	}
	if plan.FormatBefore == 2 && st.ConvertedV3At == nil {
		t := now
		st.ConvertedV3At = &t
	}
	if plan.GraceForfeited.Applies && st.GraceForfeitedUntil == nil && plan.GraceForfeited.Until != nil {
		t := plan.GraceForfeited.Until.UTC()
		st.GraceForfeitedUntil = &t
	}
	m.setInstStateLockedSet(instID, st)
	inst.LicenseState = plan.After.State
	inst.UpdatedAt = now
	m.installations[instID] = inst
	if plan.FormatBefore == 2 {
		m.appendAuditLocked(now, "operator", actorID, actorLabel, "license.convert_v3", "installation", instID, map[string]any{
			"set_id": setRec.ID, "sequence": setRec.Sequence, "grace_forfeited_until": plan.GraceForfeited.Until, "plan": planAuditSummary(plan),
		})
	}
	m.appendAuditLocked(now, "operator", actorID, actorLabel, "license.package_void", "installation", instID, map[string]any{
		"package_id": packageID, "reason": reason, "sequence": setRec.Sequence, "set_id": setRec.ID, "plan": planAuditSummary(plan),
	})
	res.Set = &setRec
	res.Sequence = setRec.Sequence
	return res, nil
}
