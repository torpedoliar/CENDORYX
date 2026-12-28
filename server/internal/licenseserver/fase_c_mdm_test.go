package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type memLifecycleSetDB struct {
	*memLifecycleDB
	mu          sync.Mutex
	curSet      *store.InstalledLicenseSet
	pkgs        []license.Package
	reminderLog map[string]store.LicenseReminderEntry
	alerts      []memAlertRecord
	revoked     bool
}

type memAlertRecord struct {
	Kind     string
	Severity string
	Summary  string
	At       time.Time
}

func newMemLifecycleSetDB() *memLifecycleSetDB {
	return &memLifecycleSetDB{
		memLifecycleDB: newMemLifecycleDB(),
		reminderLog:    make(map[string]store.LicenseReminderEntry),
	}
}

func (m *memLifecycleSetDB) GetInstalledLicenseSet(context.Context) (*store.InstalledLicenseSet, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.curSet == nil {
		return nil, nil
	}
	cp := *m.curSet
	cp.SignedFile = append([]byte(nil), m.curSet.SignedFile...)
	return &cp, nil
}

func (m *memLifecycleSetDB) ListInstalledLicensePackages(context.Context) ([]license.Package, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]license.Package(nil), m.pkgs...), nil
}

func (m *memLifecycleSetDB) InstallLicenseSet(_ context.Context, raw []byte, set license.Set, convertedFromV2 bool, graceForfeitedUntil *time.Time, now time.Time) (license.SetVerdict, error) {
	if err := set.Validate(); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var state license.InstalledState
	if m.curSet != nil {
		state = m.curSet.InstalledState()
	}
	v := license.CheckSetOrder(state, set)
	if v != license.SetVerdictAccept {
		return v, nil
	}
	prevConverted := false
	var prevGrace *time.Time
	var prevAck *time.Time
	if m.curSet != nil && m.curSet.FormatVersion >= 3 {
		prevConverted = m.curSet.ConvertedFromV2
		prevGrace = m.curSet.GraceForfeitedUntil
		prevAck = m.curSet.NoticeAckAt
	}
	nextConverted := convertedFromV2
	nextGrace := graceForfeitedUntil
	var nextAck *time.Time
	if !convertedFromV2 && prevConverted {
		nextConverted = true
		nextGrace = prevGrace
		nextAck = prevAck
	}
	m.curSet = &store.InstalledLicenseSet{
		FormatVersion:       set.FormatVersion,
		SetID:               set.SetID,
		Sequence:            set.Sequence,
		KeyID:               set.KeyID,
		IssuedAt:            set.IssuedAt.UTC(),
		CanonicalSHA256:     license.SetHash(set),
		ConvertedFromV2:     nextConverted,
		GraceForfeitedUntil: nextGrace,
		NoticeAckAt:         nextAck,
		SignedFile:          append([]byte(nil), raw...),
		InstalledAt:         now.UTC(),
	}
	m.pkgs = append([]license.Package(nil), set.Packages...)
	m.vals[signedFileKey] = append([]byte(nil), raw...)
	return license.SetVerdictAccept, nil
}

func (m *memLifecycleSetDB) RecordLegacyV2LicenseSet(_ context.Context, raw []byte, payload license.Payload, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.curSet != nil && m.curSet.FormatVersion >= 3 {
		return license.ErrDowngradeV2
	}
	m.curSet = &store.InstalledLicenseSet{
		FormatVersion:   2,
		SetID:           payload.InstanceID,
		Sequence:        0,
		KeyID:           payload.KeyID,
		IssuedAt:        payload.IssuedAt.UTC(),
		CanonicalSHA256: license.LegacyV2CanonicalSHA256(payload),
		SignedFile:      append([]byte(nil), raw...),
		InstalledAt:     now.UTC(),
	}
	m.pkgs = []license.Package{license.LegacyV2Package(payload)}
	m.vals[signedFileKey] = append([]byte(nil), raw...)
	return nil
}

func (m *memLifecycleSetDB) RecordLicenseReminders(_ context.Context, primary store.LicenseReminderEntry, alsoMark []store.LicenseReminderEntry, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range alsoMark {
		k := e.PackageID + "|" + e.Threshold + "|" + e.Ref
		if _, exists := m.reminderLog[k]; !exists {
			e.SentAt = now.UTC()
			m.reminderLog[k] = e
		}
	}
	pk := primary.PackageID + "|" + primary.Threshold + "|" + primary.Ref
	if _, exists := m.reminderLog[pk]; exists {
		return false, nil
	}
	primary.SentAt = now.UTC()
	m.reminderLog[pk] = primary
	return true, nil
}

func (m *memLifecycleSetDB) ListLicenseReminders(_ context.Context, thresholds []string, since time.Time) ([]store.LicenseReminderEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []store.LicenseReminderEntry
	for _, e := range m.reminderLog {
		if slices.Contains(thresholds, e.Threshold) && !e.SentAt.Before(since.UTC()) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (m *memLifecycleSetDB) RaiseLicenseAlert(_ context.Context, kind, severity, summary string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.alerts = append(m.alerts, memAlertRecord{Kind: kind, Severity: severity, Summary: summary, At: now.UTC()})
	return nil
}

func TestFaseCMDMLifecycleConversionAntiReplayAndReminders(t *testing.T) {
	st := NewMemStore()
	h := newTestHarnessWithStore(t, st)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)
	srv := httptest.NewServer(h.handler)
	defer srv.Close()

	var cust Customer
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Fase C Cust"}, op).Body.Bytes(), &cust)
	var rc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(h.do(http.MethodPost, "/v1/registration-codes", map[string]any{"customer_id": cust.ID, "valid_minutes": 60}, op).Body.Bytes(), &rc)

	pub, priv, fp := newInstKeys(t)
	instID := newUUIDString()
	ident := identity.Identity{ID: instID, PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	regReq, _ := SignRegistrationRequest(RegistrationPayload{
		RegistrationCode: rc.Code, InstanceID: instID,
		PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
		Name: "MDM Fase C", Timestamp: h.now.Format(time.RFC3339),
	}, priv)
	if r := h.do(http.MethodPost, "/v1/installations/register", regReq, nil); r.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", r.Code, r.Body.String())
	}

	// Issue a v2 monthly license (1 month from h.now) before MDM upgrades to 0.3.0.
	if r := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"seats": 25, "edition": "professional", "term": "monthly", "months": 1,
	}), op); r.Code != http.StatusCreated {
		t.Fatalf("issue v2 = %d %s", r.Code, r.Body.String())
	}

	// Simulate MDM 0.2.9 checking in and storing that v2 license locally before upgrade.
	db := newMemLifecycleSetDB()
	connRaw, _ := json.Marshal(Connection{URL: srv.URL})
	db.vals[statusKey] = connRaw
	ciV2Resp, err := CheckInWithTrustCaps(context.Background(), srv.URL, ident, CheckInPayload{
		ServerVersion: "0.2.9", Timestamp: h.now.Format(time.RFC3339),
	}, h.authority.KeyRing(), TrustCapsSpec{Ring: h.authority.KeyRing()})
	if err != nil || len(ciV2Resp.License) == 0 {
		t.Fatalf("pre-upgrade 0.2.9 check-in failed: resp=%+v err=%v", ciV2Resp, err)
	}
	v2File, err := license.VerifyManagedFile(ciV2Resp.License, h.authority.KeyRing(), instID, fp)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.RecordLegacyV2LicenseSet(context.Background(), ciV2Resp.License, v2File.License, h.now)

	// Advance clock 34 days so the v2 license expired 3-4 days ago and is inside its 14-day grace.
	h.advance(34 * 24 * time.Hour)
	op = h.signIn(h.opEmail, h.opPass, h.opTOTP)

	holder := new(identity.Holder)
	holder.Set(ident)
	lc := &Lifecycle{DB: db, Identity: holder, Ring: h.authority.KeyRing(), Version: "0.3.0", noAutoCheckIn: true}

	// First check-in by 0.3.0 MDM triggers direct v2->v3 conversion (T21): grace forfeited immediately!
	ctx := context.Background()
	res, err := lc.runCheck(ctx, Connection{URL: srv.URL}, h.now)
	if err != nil || res != ResultOK {
		t.Fatalf("runCheck = %s, err=%v", res, err)
	}
	cur, err := db.GetInstalledLicenseSet(ctx)
	if err != nil || cur == nil || cur.FormatVersion != 3 || cur.Sequence != 2 {
		t.Fatalf("installed set = %+v, err=%v", cur, err)
	}
	if !cur.ConvertedFromV2 || cur.GraceForfeitedUntil == nil {
		t.Fatalf("expected ConvertedFromV2 + GraceForfeitedUntil, got %+v", cur)
	}
	// Aggregate on v3 set must immediately report expired (no grace in v3).
	var sf license.SetFile
	_ = json.Unmarshal(cur.SignedFile, &sf)
	agg := license.AggregateSet(sf.Set, h.now)
	if agg.State != license.StateExpired || agg.SeatsTotal != 0 {
		t.Fatalf("converted expired v3 aggregate = %+v, want expired & 0 seats", agg)
	}
	if len(db.alerts) != 1 || db.alerts[0].Kind != "license.v2_grace_forfeited" {
		t.Fatalf("expected exactly 1 license.v2_grace_forfeited alert, got %+v", db.alerts)
	}

	// Repeat check-in with same set must be idempotent (T8: no extra alerts, same sequence).
	res2, err := lc.runCheck(ctx, Connection{URL: srv.URL}, h.now.Add(time.Minute))
	if err != nil || res2 != ResultOK {
		t.Fatalf("repeat runCheck = %s, err=%v", res2, err)
	}
	if len(db.alerts) != 1 {
		t.Fatalf("idempotent check-in emitted extra alerts: %+v", db.alerts)
	}

	// Check LS bookkeeping reflected the conversion and mdm_installed_sequence == 2.
	instLS, err := st.GetInstallation(ctx, instID, h.now)
	if err != nil || !instLS.SupportsV3 || instLS.ConvertedV3At == nil || instLS.GraceForfeitedUntil == nil {
		t.Fatalf("LS installation state = %+v, err=%v", instLS, err)
	}
	if instLS.MDMInstalledSequence == nil || *instLS.MDMInstalledSequence != 2 {
		t.Fatalf("mdm_installed_sequence = %v, want 2", instLS.MDMInstalledSequence)
	}

	// Operator renews base (+3 months, 30 seats) from LS; next MDM check-in installs sequence 3.
	h.advance(time.Minute)
	if r := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"action": "renew", "add_months": 3, "seats": 30, "expected_sequence": 2,
	}), op); r.Code != http.StatusCreated {
		t.Fatalf("renew v3 = %d %s", r.Code, r.Body.String())
	}
	// Notice seq 3 preserves ConvertedFromV2/GraceForfeitedUntil (T31) and activates 30 seats.
	res3, err := lc.runCheck(ctx, Connection{URL: srv.URL}, h.now)
	if err != nil || res3 != ResultOK {
		t.Fatalf("post-renew check-in = %s, err=%v", res3, err)
	}
	cur2, _ := db.GetInstalledLicenseSet(ctx)
	if cur2.Sequence != 3 || !cur2.ConvertedFromV2 {
		t.Fatalf("cur2 = %+v, want seq 3 preserving ConvertedFromV2", cur2)
	}

	// Anti-replay: stale seq 2 via ApplySignedLicense rejected; conflicting seq 3 rejected with alert.
	if _, err := lc.ApplySignedLicense(ctx, cur.SignedFile, store.SettingsAudit{}, h.now); !errors.Is(err, license.ErrStaleSet) {
		t.Fatalf("stale ApplySignedLicense err = %v, want ErrStaleSet", err)
	}
	_, altRaw, _, err := h.authority.SignLicenseV3(instID, fp, []license.Package{{
		PackageID: sf.Set.Packages[0].PackageID, Kind: license.PackageKindBase, Seats: 99, Edition: "enterprise", Term: "perpetual",
		IssuedAt: h.now, MaintenanceUntil: func() *time.Time { m := h.now.AddDate(1, 0, 0); return &m }(),
	}}, 3, h.now)
	if err != nil {
		t.Fatal(err)
	}
	alertsBefore := len(db.alerts)
	if _, err := lc.ApplySignedLicense(ctx, altRaw, store.SettingsAudit{}, h.now); !errors.Is(err, license.ErrSetConflict) {
		t.Fatalf("conflict ApplySignedLicense err = %v, want ErrSetConflict", err)
	}
	if len(db.alerts) != alertsBefore+1 || db.alerts[len(db.alerts)-1].Kind != "license.set_conflict" {
		t.Fatalf("expected license.set_conflict alert, got %+v", db.alerts)
	}

	// V2 downgrade rejected after v3 installed.
	_, v2Raw, _, _ := h.authority.SignLicenseV2Payload(license.Payload{
		FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp, Seats: 50, Edition: "enterprise", Term: "annual",
		IssuedAt: h.now.Add(time.Minute), ExpiresAt: func() *time.Time { e := h.now.AddDate(1, 0, 0); return &e }(),
	})
	if _, err := lc.ApplySignedLicense(ctx, v2Raw, store.SettingsAudit{}, h.now.Add(time.Minute)); !errors.Is(err, license.ErrDowngradeV2) {
		t.Fatalf("v2 downgrade ApplySignedLicense err = %v, want ErrDowngradeV2", err)
	}

	// Add an addon seats package (seq 4), then void it (seq 5) -> void alert & banner emitted once!
	h.advance(time.Minute)
	rSeat := h.do(http.MethodPost, "/v1/installations/"+instID+"/licenses", h.withOpStepUp(map[string]any{
		"action": "seats", "seats": 10, "term": "annual", "months": 12, "expected_sequence": 3,
	}), op)
	if rSeat.Code != http.StatusCreated {
		t.Fatalf("issue seats = %d %s", rSeat.Code, rSeat.Body.String())
	}
	var seatResp struct {
		Packages []PackageStatusView `json:"packages"`
	}
	_ = json.Unmarshal(rSeat.Body.Bytes(), &seatResp)
	var seatsPkgID string
	for _, p := range seatResp.Packages {
		if p.Kind == "seats" {
			seatsPkgID = p.PackageID
		}
	}
	if res, err := lc.runCheck(ctx, Connection{URL: srv.URL}, h.now); err != nil || res != ResultOK {
		t.Fatalf("seq 4 check-in = %s, %v", res, err)
	}

	h.advance(time.Minute)
	if r := h.do(http.MethodPost, "/v1/installations/"+instID+"/packages/"+seatsPkgID+"/void", h.withOpStepUp(map[string]any{
		"reason": "kurangi seat", "expected_sequence": 4,
	}), op); r.Code != http.StatusOK {
		t.Fatalf("void seats = %d %s", r.Code, r.Body.String())
	}
	alertsBeforeVoid := len(db.alerts)
	if res, err := lc.runCheck(ctx, Connection{URL: srv.URL}, h.now); err != nil || res != ResultOK {
		t.Fatalf("seq 4 check-in = %s, %v", res, err)
	}
	if len(db.alerts) != alertsBeforeVoid+1 || db.alerts[len(db.alerts)-1].Kind != "license.package_voided" {
		t.Fatalf("expected license.package_voided alert, got %+v", db.alerts)
	}
	cur4, _ := db.GetInstalledLicenseSet(ctx)
	var sf4 license.SetFile
	_ = json.Unmarshal(cur4.SignedFile, &sf4)
	events, _ := db.ListLicenseReminders(ctx, []string{"voided", "trial_superseded"}, h.now.Add(-time.Hour))
	banners := BuildLicenseReminders(sf4.Set, h.now, events)
	foundVoid := false
	for _, b := range banners {
		if b.Kind == "voided" && b.PackageID == seatsPkgID {
			foundVoid = true
		}
	}
	if !foundVoid {
		t.Fatalf("expected voided reminder banner for %s, got %+v", seatsPkgID, banners)
	}
}

func TestFaseCMissedReminderThresholdsAndTrialSuperseded(t *testing.T) {
	ctx := context.Background()
	db := newMemLifecycleSetDB()
	instID := newUUIDString()
	pkgID := newUUIDString()
	t0 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	exp := t0.Add(90 * 24 * time.Hour)
	set := license.Set{
		FormatVersion: 3, SetID: instID, Sequence: 1, KeyID: "k1", IssuedAt: t0,
		Packages: []license.Package{{
			PackageID: pkgID, Kind: license.PackageKindBase, Seats: 20, Edition: "professional", Term: "annual", IssuedAt: t0, ExpiresAt: &exp,
		}},
	}

	// MDM offline until 5 days before expiry (missed 60d, 30d, 14d; inside 7d).
	// Must send ONLY 1 alert for 7d, not 4 alerts!
	EvaluateLicenseSetReminders(ctx, db, nil, &set, nil, exp.Add(-5*24*time.Hour))
	if len(db.alerts) != 1 || db.alerts[0].Kind != "license.package_expiring" {
		t.Fatalf("expected 1 alert on missed thresholds, got %+v", db.alerts)
	}
	// Calling again at same instant or at 6d/20d marks no duplicates.
	EvaluateLicenseSetReminders(ctx, db, nil, &set, nil, exp.Add(-5*24*time.Hour))
	EvaluateLicenseSetReminders(ctx, db, nil, &set, nil, exp.Add(-20*24*time.Hour))
	if len(db.alerts) != 1 {
		t.Fatalf("expected still 1 alert after repeat/earlier threshold check, got %+v", db.alerts)
	}
	// Advancing to 12 hours before expiry hits 1d threshold.
	EvaluateLicenseSetReminders(ctx, db, nil, &set, nil, exp.Add(-12*time.Hour))
	if len(db.alerts) != 2 {
		t.Fatalf("expected 2 alerts at 1d, got %+v", db.alerts)
	}
	// Exactly at t == exp (T1): still counted, NOT expired!
	EvaluateLicenseSetReminders(ctx, db, nil, &set, nil, exp)
	if len(db.alerts) != 2 {
		t.Fatalf("at exact expiry (T1), expected no expiry alert yet, got %+v", db.alerts)
	}
	// At t == exp + 1ns (T2): expired alert fires once.
	EvaluateLicenseSetReminders(ctx, db, nil, &set, nil, exp.Add(time.Nanosecond))
	if len(db.alerts) != 3 || db.alerts[2].Kind != "license.package_expired" {
		t.Fatalf("at exp+1ns (T2), expected license.package_expired, got %+v", db.alerts)
	}
	// Summaries carry the same clock as the messages (WIB), never UTC.
	for _, a := range db.alerts {
		at := exp.In(time.FixedZone("WIB", 7*3600))
		if strings.Contains(a.Summary, "UTC") || !strings.Contains(a.Summary, at.Format("2006-01-02 15:04")+" WIB") {
			t.Fatalf("summary is not on WIB: %q", a.Summary)
		}
	}
	EvaluateLicenseSetReminders(ctx, db, nil, &set, nil, exp.Add(time.Hour))
	if len(db.alerts) != 3 {
		t.Fatalf("expected expiry alert deduplicated, got %+v", db.alerts)
	}

	// Trial replaced by new paid base logs trial_superseded info banner without raising a warning alert.
	trialID := newUUIDString()
	prevPkgs := []license.Package{{PackageID: trialID, Kind: license.PackageKindTrial, Seats: 10, Edition: "essential", Term: "monthly", IssuedAt: t0, ExpiresAt: &exp}}
	newSet := set
	newSet.Sequence = 2
	alertsPre := len(db.alerts)
	EvaluateLicenseSetReminders(ctx, db, prevPkgs, &newSet, nil, t0.Add(time.Hour))
	if len(db.alerts) != alertsPre {
		t.Fatalf("trial_superseded must not emit warning alert, got %+v", db.alerts[alertsPre:])
	}
	evs, _ := db.ListLicenseReminders(ctx, []string{"trial_superseded"}, t0)
	if len(evs) != 1 || evs[0].PackageID != trialID {
		t.Fatalf("expected trial_superseded log entry, got %+v", evs)
	}
}
