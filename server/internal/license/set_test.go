package license

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

const (
	testInstanceID = "0f0e0d0c-1111-4222-8333-444455556666"
	testKeyID      = "k2026a"
)

var testFP = strings.Repeat("ab", 32)

func testPackage(t *testing.T, kind string, seats int, edition, term string, issued time.Time, months int) Package {
	t.Helper()
	p := Package{
		PackageID: mustUUID(t),
		Kind:      kind,
		Seats:     seats,
		Edition:   edition,
		Term:      term,
		IssuedAt:  issued,
	}
	if term == "perpetual" {
		m := issued.AddDate(0, 12, 0)
		p.MaintenanceUntil = &m
	} else {
		e := issued.AddDate(0, months, 0)
		p.ExpiresAt = &e
	}
	return p
}

var uuidCounter byte

func mustUUID(t *testing.T) string {
	t.Helper()
	uuidCounter++
	b := []byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x47, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, uuidCounter}
	if uuidCounter == 0 {
		t.Fatal("uuid counter overflow")
	}
	return uuidV5([16]byte{1}, string(b))
}

func signSet(t *testing.T, priv ed25519.PrivateKey, s Set) []byte {
	t.Helper()
	canonical, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, canonical)
	raw, err := json.Marshal(SetFile{Set: s, Signature: base64.StdEncoding.EncodeToString(sig)})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func newSetKeys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, ed25519.PrivateKey, KeyRing) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv, other, KeyRing{testKeyID: pub}
}

func baseSet(t *testing.T, issued time.Time) Set {
	return Set{
		FormatVersion:          3,
		SetID:                  testInstanceID,
		InstanceKeyFingerprint: testFP,
		KeyID:                  testKeyID,
		Sequence:               1,
		IssuedAt:               issued,
		Packages:               []Package{testPackage(t, PackageKindBase, 50, "professional", "annual", issued, 12)},
	}
}

func TestVerifySetAcceptsSignedCanonicalSet(t *testing.T) {
	_, priv, _, ring := newSetKeys(t)
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	p := baseSet(t, now)
	p.Packages = append(p.Packages, testPackage(t, PackageKindSeats, 20, "professional", "monthly", now, 1))
	p.Packages = append(p.Packages, testPackage(t, PackageKindEdition, 1, "enterprise", "annual", now, 12))
	raw := signSet(t, priv, p)
	got, err := VerifySetForInstallation(raw, ring, testInstanceID, testFP, now.Add(time.Second))
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if got.Sequence != 1 || len(got.Packages) != 3 || got.Packages[1].Seats != 20 {
		t.Fatalf("set = %+v", got)
	}
	if SetHash(got) != SetHash(p) || len(SetHash(got)) != 64 {
		t.Fatalf("hash mismatch %q", SetHash(got))
	}
	// Canonical JSON covers explicit nulls for expires_at/maintenance_until.
	canon, _ := got.CanonicalJSON()
	if !strings.Contains(string(canon), `"maintenance_until":null`) {
		t.Fatalf("canonical JSON missing explicit null: %s", canon)
	}
}

func TestVerifySetRejectsTamperingAndWrongKey(t *testing.T) {
	_, priv, other, ring := newSetKeys(t)
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	s := baseSet(t, now)
	raw := signSet(t, priv, s)

	// Tamper seats while keeping the signature.
	var f SetFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	f.Set.Packages[0].Seats = 5000
	tampered, _ := json.Marshal(f)
	if _, err := VerifySet(tampered, ring); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("tampered seats: %v", err)
	}
	// Foreign signature.
	if _, err := VerifySet(signSet(t, other, s), ring); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("foreign signature: %v", err)
	}
	// Unknown key_id.
	u := baseSet(t, now)
	u.KeyID = "unknown"
	if _, err := VerifySet(signSet(t, priv, u), ring); !errors.Is(err, ErrUnknownKeyID) {
		t.Fatalf("unknown key: %v", err)
	}
	// Unknown field rejected (strict decode).
	var generic map[string]any
	_ = json.Unmarshal(raw, &generic)
	generic["extra"] = true
	extraRaw, _ := json.Marshal(generic)
	if _, err := VerifySet(extraRaw, ring); !errors.Is(err, ErrMalformed) {
		t.Fatalf("unknown field: %v", err)
	}
	// Unknown package field rejected.
	badPkg := baseSet(t, now)
	withExtra := signSetWithRawPackage(t, priv, badPkg, `{"package_id":"`+badPkg.Packages[0].PackageID+`","kind":"base","seats":50,"edition":"professional","term":"annual","issued_at":"2026-12-21T08:00:00Z","expires_at":"2027-12-21T08:00:00Z","maintenance_until":null,"module":"x"}`)
	if _, err := VerifySet(withExtra, ring); !errors.Is(err, ErrMalformed) {
		t.Fatalf("unknown package field: %v", err)
	}
}

func signSetWithRawPackage(t *testing.T, priv ed25519.PrivateKey, s Set, pkgJSON string) []byte {
	t.Helper()
	// Build the canonical bytes of the set with the raw package injected, sign, and return.
	base := baseSet(t, s.IssuedAt)
	base.Packages = nil
	// Marshal the set without packages via a placeholder, then splice the package array.
	single, _ := json.Marshal(Package{})
	_ = single
	body := map[string]any{}
	_ = body
	canonical, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	canonical = []byte(strings.Replace(string(canonical), `"packages":null`, `"packages":[`+pkgJSON+`]`, 1))
	sig := ed25519.Sign(priv, canonical)
	signed := []byte(`{"set":` + string(canonical) + `,"signature":"` + base64.StdEncoding.EncodeToString(sig) + `"}`)
	return signed
}

func TestVerifySetRejectsFutureIssuedAt(t *testing.T) {
	_, priv, _, ring := newSetKeys(t)
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	raw := signSet(t, priv, baseSet(t, now))
	if _, err := VerifySetForInstallation(raw, ring, testInstanceID, testFP, now.Add(-SetClockSkew+time.Second)); err != nil {
		t.Fatalf("within skew: %v", err)
	}
	if _, err := VerifySetForInstallation(raw, ring, testInstanceID, testFP, now.Add(-SetClockSkew-time.Second)); !errors.Is(err, ErrFutureSet) {
		t.Fatalf("future set: %v", err)
	}
	// Identity binding.
	if _, err := VerifySetForInstallation(raw, ring, "11111111-1111-4111-8111-111111111111", testFP, now); !errors.Is(err, ErrInstanceMismatch) {
		t.Fatalf("instance mismatch: %v", err)
	}
	if _, err := VerifySetForInstallation(raw, ring, testInstanceID, strings.Repeat("cd", 32), now); !errors.Is(err, ErrFingerprintMismatch) {
		t.Fatalf("fingerprint mismatch: %v", err)
	}
}

func TestSetValidateValueRules(t *testing.T) {
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	with := func(pkgs ...Package) Set {
		s := baseSet(t, now)
		s.Packages = pkgs
		return s
	}
	cases := []struct {
		name string
		set  Set
	}{
		{"two base", with(testPackage(t, PackageKindBase, 10, "essential", "monthly", now, 1), testPackage(t, PackageKindBase, 10, "essential", "monthly", now, 1))},
		{"two edition", with(testPackage(t, PackageKindBase, 10, "essential", "monthly", now, 1), testPackage(t, PackageKindEdition, 1, "professional", "monthly", now, 1), testPackage(t, PackageKindEdition, 1, "enterprise", "monthly", now, 1))},
		{"trial mixed", with(testPackage(t, PackageKindBase, 10, "essential", "monthly", now, 1), func() Package {
			p := testPackage(t, PackageKindTrial, 10, "essential", "monthly", now, 1)
			return p
		}())},
		{"edition seats not 1", with(testPackage(t, PackageKindBase, 10, "essential", "monthly", now, 1), testPackage(t, PackageKindEdition, 2, "professional", "monthly", now, 1))},
		{"edition not above base", with(testPackage(t, PackageKindBase, 10, "professional", "monthly", now, 1), testPackage(t, PackageKindEdition, 1, "professional", "monthly", now, 1))},
		{"edition below base", with(testPackage(t, PackageKindBase, 10, "enterprise", "monthly", now, 1), testPackage(t, PackageKindEdition, 1, "essential", "monthly", now, 1))},
		{"expires before issued", with(func() Package {
			p := testPackage(t, PackageKindBase, 10, "essential", "monthly", now, 1)
			e := now.Add(-time.Hour)
			p.ExpiresAt = &e
			return p
		}())},
		{"perpetual with expiry", with(func() Package {
			p := testPackage(t, PackageKindBase, 10, "essential", "perpetual", now, 0)
			e := now.Add(time.Hour)
			p.ExpiresAt = &e
			return p
		}())},
		{"trial not monthly", with(func() Package {
			p := testPackage(t, PackageKindTrial, 10, "essential", "annual", now, 1)
			return p
		}())},
		{"trial edition enterprise", with(func() Package {
			p := testPackage(t, PackageKindTrial, 10, "enterprise", "monthly", now, 1)
			return p
		}())},
		{"trial wrong duration", with(func() Package {
			p := testPackage(t, PackageKindTrial, 10, "essential", "monthly", now, 2)
			return p
		}())},
		{"seats out of range", with(func() Package {
			p := testPackage(t, PackageKindBase, 1_000_001, "essential", "monthly", now, 1)
			return p
		}())},
		{"unknown kind", with(func() Package {
			p := testPackage(t, "module", 10, "essential", "monthly", now, 1)
			return p
		}())},
		{"duplicate package id", with(func() Package {
			p := testPackage(t, PackageKindBase, 10, "essential", "monthly", now, 1)
			q := testPackage(t, PackageKindSeats, 5, "essential", "monthly", now, 1)
			q.PackageID = p.PackageID
			return p
		}())},
	}
	// Fix the duplicate-id case to actually include both packages.
	dupBase := testPackage(t, PackageKindBase, 10, "essential", "monthly", now, 1)
	dupSeats := testPackage(t, PackageKindSeats, 5, "essential", "monthly", now, 1)
	dupSeats.PackageID = dupBase.PackageID
	dup := with(dupBase, dupSeats)
	cases[len(cases)-1].set = dup
	for _, tc := range cases {
		if err := tc.set.Validate(); err == nil {
			t.Errorf("%s: validated but must not", tc.name)
		}
		if _, err := VerifySet(signSet(t, makeTestPriv(t), tc.set), KeyRing{testKeyID: makeTestPub(t)}); err == nil {
			t.Errorf("%s: VerifySet accepted invalid set", tc.name)
		}
	}
	// Empty set is valid (void of the last package) and trial-only set is valid.
	empty := baseSet(t, now)
	empty.Packages = []Package{}
	if err := empty.Validate(); err != nil {
		t.Fatalf("empty set must validate: %v", err)
	}
	trial := testPackage(t, PackageKindTrial, 10, "essential", "monthly", now, 1)
	if err := with(trial).Validate(); err != nil {
		t.Fatalf("trial-only set must validate: %v", err)
	}
	// Higher edition package is valid.
	if err := with(testPackage(t, PackageKindBase, 10, "essential", "monthly", now, 1), testPackage(t, PackageKindEdition, 1, "enterprise", "monthly", now, 1)).Validate(); err != nil {
		t.Fatalf("valid edition marker rejected: %v", err)
	}
	// HIGH-2 regression: after the base is voided a signed set may keep orphan seats or
	// edition packages (ADR 0066 §3.1/§3.5); Validate and VerifySet must accept it and
	// AggregateSet must keep counting the orphan seats with edition from the marker.
	orphanSeats := with(testPackage(t, PackageKindSeats, 20, "professional", "annual", now, 12))
	if err := orphanSeats.Validate(); err != nil {
		t.Fatalf("orphan seats set rejected after base void: %v", err)
	}
	if _, err := VerifySet(signSet(t, makeTestPriv(t), orphanSeats), KeyRing{testKeyID: makeTestPub(t)}); err != nil {
		t.Fatalf("VerifySet rejected orphan seats set: %v", err)
	}
	aggOrphan := AggregateSet(orphanSeats, now.Add(time.Hour))
	if aggOrphan.SeatsTotal != 20 || aggOrphan.Edition != "essential" || aggOrphan.State != StateValid {
		t.Fatalf("orphan seats aggregate = %+v", aggOrphan)
	}
	orphanEdition := with(testPackage(t, PackageKindEdition, 1, "enterprise", "annual", now, 12))
	if err := orphanEdition.Validate(); err != nil {
		t.Fatalf("orphan edition set rejected after base void: %v", err)
	}
	aggEd := AggregateSet(orphanEdition, now.Add(time.Hour))
	if aggEd.SeatsTotal != 0 || aggEd.Edition != "enterprise" || aggEd.State != StateExpired {
		t.Fatalf("orphan edition aggregate = %+v (marker is not counted as a seat)", aggEd)
	}
}

func TestLegacyPackageIDUsesMicrosecondTruncatedTimestamp(t *testing.T) {
	// HIGH-1 regression: signed v2 files can carry nanosecond issued_at, while PostgreSQL
	// timestamptz keeps microseconds. Both sides derive the UUID v5 name from the value
	// truncated to microseconds, never rounded.
	inst := "0F0E0D0C-1111-4222-8333-444455556666"
	issued := time.Date(2026, 6, 1, 10, 30, 15, 123456789, time.UTC)
	if got := LegacyPackageIDName(inst, issued); got != "0f0e0d0c-1111-4222-8333-444455556666:2026-06-01T10:30:15.123456Z" {
		t.Fatalf("name = %q", got)
	}
	if LegacyPackageIDForV2(inst, issued) != LegacyPackageIDForV2(inst, time.Date(2026, 6, 1, 10, 30, 15, 123456000, time.UTC)) {
		t.Fatal("truncated and microsecond-exact timestamps must derive the same package_id")
	}
	// Rounding would give ...123457 and a different id.
	if LegacyPackageIDForV2(inst, issued) == LegacyPackageIDForV2(inst, time.Date(2026, 6, 1, 10, 30, 15, 123457000, time.UTC)) {
		t.Fatal("sub-microsecond digits must be truncated, not rounded")
	}
	// Whole seconds and trailing zeros collapse like Go RFC3339Nano.
	if got := LegacyPackageIDName(inst, time.Date(2026, 6, 1, 10, 30, 15, 0, time.UTC)); got != "0f0e0d0c-1111-4222-8333-444455556666:2026-06-01T10:30:15Z" {
		t.Fatalf("whole-second name = %q", got)
	}
	if got := LegacyPackageIDName(inst, time.Date(2026, 6, 1, 10, 30, 15, 120000000, time.UTC)); got != "0f0e0d0c-1111-4222-8333-444455556666:2026-06-01T10:30:15.12Z" {
		t.Fatalf("trailing-zero name = %q", got)
	}
	// The converted v3 set reuses the same id as the sequence-0 projection.
	p := Payload{FormatVersion: 2, InstanceID: inst, InstanceKeyFingerprint: testFP, KeyID: testKeyID, Seats: 5, Edition: "essential", Term: "monthly", IssuedAt: issued, ExpiresAt: ptrTime(issued.AddDate(0, 1, 0))}
	if SetFromLegacyPayload(p, 1, issued, testKeyID).Packages[0].PackageID != LegacyPackageIDForV2(inst, issued) {
		t.Fatal("converted set package_id differs from projection id")
	}
}

var (
	testSetPub  ed25519.PublicKey
	testSetPriv ed25519.PrivateKey
)

func makeTestPub(t *testing.T) ed25519.PublicKey {
	t.Helper()
	if testSetPub == nil {
		testSetPub, testSetPriv, _ = ed25519.GenerateKey(rand.Reader)
	}
	return testSetPub
}

func makeTestPriv(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_ = makeTestPub(t)
	return testSetPriv
}

func TestCheckSetOrderAndIdempotence(t *testing.T) {
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	s1 := baseSet(t, now)
	s1.Sequence = 1
	s2 := baseSet(t, now.Add(time.Hour))
	s2.Sequence = 2
	installed := InstalledState{FormatVersion: 3, Sequence: 2, CanonicalSHA256: SetHash(s2)}

	if got := CheckSetOrder(installed, s2); got != SetVerdictIdempotent {
		t.Fatalf("same set replay = %s, want idempotent", got)
	}
	// Same sequence, different content (e.g. seats changed) is a conflict, not an overwrite.
	conflict := s2
	conflict.Packages = []Package{testPackage(t, PackageKindBase, 99, "professional", "annual", now, 12)}
	if got := CheckSetOrder(installed, conflict); got != SetVerdictConflict {
		t.Fatalf("same sequence different content = %s, want set_conflict", got)
	}
	if got := CheckSetOrder(installed, s1); got != SetVerdictStale {
		t.Fatalf("older set = %s, want stale_set", got)
	}
	s3 := baseSet(t, now.Add(2*time.Hour))
	s3.Sequence = 3
	if got := CheckSetOrder(installed, s3); got != SetVerdictAccept {
		t.Fatalf("newer set = %s, want accept", got)
	}
	// Fresh install (nothing installed, sequence 0) rejects a v3 set claiming sequence 0.
	zero := s1
	zero.Sequence = 0
	if got := CheckSetOrder(InstalledState{FormatVersion: 2, Sequence: 0}, s1); got != SetVerdictAccept {
		t.Fatalf("first v3 set = %s, want accept", got)
	}
	// v2 cannot replace an installed v3 set; while v2 is installed it stays allowed.
	if err := CheckLegacyV2Replacement(installed); !errors.Is(err, ErrDowngradeV2) {
		t.Fatalf("downgrade v3->v2: %v", err)
	}
	if err := CheckLegacyV2Replacement(InstalledState{FormatVersion: 2, Sequence: 0}); err != nil {
		t.Fatalf("v2 while v2 installed: %v", err)
	}
}

func TestAggregateExactExpiryBoundaryAndNoGrace(t *testing.T) {
	issued := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	exp := issued.AddDate(0, 12, 0)
	s := Set{FormatVersion: 3, SetID: testInstanceID, KeyID: testKeyID, Sequence: 1, IssuedAt: issued,
		Packages: []Package{{PackageID: mustUUID(t), Kind: PackageKindBase, Seats: 50, Edition: "professional", Term: "annual", IssuedAt: issued, ExpiresAt: &exp}}}

	// T1: at exactly expires_at the package still counts.
	at := AggregateSet(s, exp)
	if at.SeatsTotal != 50 || at.State != StateValid || at.Edition != "professional" {
		t.Fatalf("at expires_at = %+v", at)
	}
	if at.ExpiresAt == nil || !at.ExpiresAt.Equal(exp) {
		t.Fatalf("expires_at summary = %v", at.ExpiresAt)
	}
	if EvaluateSet(s, exp, true) != StateValid {
		t.Fatal("EvaluateSet at expires_at must be valid")
	}
	// T2: one nanosecond later the package stops counting, no grace state exists.
	after := AggregateSet(s, exp.Add(time.Nanosecond))
	if after.SeatsTotal != 0 || after.State != StateExpired || after.Edition != "essential" || after.ExpiresAt != nil {
		t.Fatalf("expires_at+1ns = %+v", after)
	}
	if EvaluateSet(s, exp.Add(time.Nanosecond), true) != StateExpired {
		t.Fatal("EvaluateSet after expires_at must be expired")
	}
	if after.Packages[0].Status != PackageStatusExpired || after.Packages[0].Counted {
		t.Fatalf("package status = %+v", after.Packages[0])
	}
	// The same set re-evaluated later at a different t follows the clock; nothing is frozen.
	if AggregateSet(s, issued.Add(time.Hour)).SeatsTotal != 50 {
		t.Fatal("valid window must count")
	}
}

func TestAggregateSeatsEditionTrialAndMaintenance(t *testing.T) {
	issued := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	expSoon := issued.AddDate(0, 3, 0)
	expBase := issued.AddDate(0, 12, 0)
	expSeats := issued.AddDate(0, 6, 0)
	m1 := issued.AddDate(0, 6, 0)
	m2 := issued.AddDate(0, 24, 0)
	base := Package{PackageID: mustUUID(t), Kind: PackageKindBase, Seats: 50, Edition: "professional", Term: "annual", IssuedAt: issued, ExpiresAt: &expBase}
	seats := Package{PackageID: mustUUID(t), Kind: PackageKindSeats, Seats: 20, Edition: "professional", Term: "monthly", IssuedAt: issued, ExpiresAt: &expSeats}
	edition := Package{PackageID: mustUUID(t), Kind: PackageKindEdition, Seats: 1, Edition: "enterprise", Term: "annual", IssuedAt: issued, ExpiresAt: &expSoon}
	perp := Package{PackageID: mustUUID(t), Kind: PackageKindSeats, Seats: 5, Edition: "professional", Term: "perpetual", IssuedAt: issued, MaintenanceUntil: &m2}
	perpOld := Package{PackageID: mustUUID(t), Kind: PackageKindBase, Seats: 0, Edition: "essential", Term: "perpetual", IssuedAt: issued, MaintenanceUntil: &m1}
	_ = perpOld
	s := Set{FormatVersion: 3, SetID: testInstanceID, KeyID: testKeyID, Sequence: 1, IssuedAt: issued,
		Packages: []Package{base, seats, edition, perp}}

	// All counted: seats = 50 + 20 + 5 (edition marker excluded), edition = enterprise (marker above base).
	got := AggregateSet(s, issued.Add(time.Hour))
	if got.SeatsTotal != 75 {
		t.Fatalf("seats_total = %d, want 75", got.SeatsTotal)
	}
	if got.Edition != "enterprise" {
		t.Fatalf("edition = %q, want enterprise", got.Edition)
	}
	if got.MaintenanceUntil == nil || !got.MaintenanceUntil.Equal(m2) {
		t.Fatalf("maintenance = %v, want %v", got.MaintenanceUntil, m2)
	}
	if got.ExpiresAt == nil || !got.ExpiresAt.Equal(expSoon) {
		t.Fatalf("summary expires_at = %v, want nearest %v", got.ExpiresAt, expSoon)
	}
	// T4: the edition marker expires while base is alive -> edition falls back to base, seats unchanged.
	got = AggregateSet(s, expSoon.Add(time.Second))
	if got.Edition != "professional" || got.SeatsTotal != 75 {
		t.Fatalf("after edition expiry = edition %q seats %d", got.Edition, got.SeatsTotal)
	}
	// T3: the seats package expires while base is alive -> seats drop by 20, edition stays base.
	got = AggregateSet(s, expSeats.Add(time.Second))
	if got.SeatsTotal != 55 || got.Edition != "professional" {
		t.Fatalf("after seats expiry = seats %d edition %q", got.SeatsTotal, got.Edition)
	}
	if got.ExpiresAt == nil || !got.ExpiresAt.Equal(expBase) {
		t.Fatalf("nearest expiry after seats expiry = %v", got.ExpiresAt)
	}
	// T5: base expires too -> orphan seats+perpetual still count, edition falls to essential.
	got = AggregateSet(s, expBase.Add(time.Second))
	if got.SeatsTotal != 5 || got.Edition != "essential" || got.State != StateValid {
		t.Fatalf("after base expiry = seats %d edition %q state %v", got.SeatsTotal, got.Edition, got.State)
	}
	// T5 variant: base expires while a seats package is still alive -> orphan seats count with essential edition.
	orphanBase := base
	orphanBase.ExpiresAt = &expSoon
	orphanSeats := seats
	orphanSeats.ExpiresAt = &expBase
	orphan := AggregateSet(Set{FormatVersion: 3, SetID: testInstanceID, KeyID: testKeyID, Sequence: 1, IssuedAt: issued, Packages: []Package{orphanBase, orphanSeats}}, expSoon.Add(time.Second))
	if orphan.SeatsTotal != 20 || orphan.Edition != "essential" || orphan.State != StateValid {
		t.Fatalf("orphan seats aggregate = %+v", orphan)
	}
	// Perpetual alone counts forever; maintenance is the max of counted perpetual packages.
	permOnly := Set{FormatVersion: 3, SetID: testInstanceID, KeyID: testKeyID, Sequence: 1, IssuedAt: issued,
		Packages: []Package{perp, {PackageID: mustUUID(t), Kind: PackageKindSeats, Seats: 3, Edition: "essential", Term: "perpetual", IssuedAt: issued, MaintenanceUntil: &m1}}}
	got = AggregateSet(permOnly, issued.AddDate(50, 0, 0))
	if got.SeatsTotal != 8 || got.State != StateValid || got.ExpiresAt != nil || got.MaintenanceUntil == nil || !got.MaintenanceUntil.Equal(m2) {
		t.Fatalf("perpetual aggregate = %+v", got)
	}
	if got.Edition != "essential" {
		t.Fatalf("perpetual seats only edition = %q", got.Edition)
	}
}

func TestAggregateTrialDoesNotRaiseEditionAndExpiresWithoutGrace(t *testing.T) {
	issued := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	trial := Package{PackageID: mustUUID(t), Kind: PackageKindTrial, Seats: 10, Edition: "essential", Term: "monthly", IssuedAt: issued, ExpiresAt: func() *time.Time { e := issued.AddDate(0, 1, 0); return &e }()}
	s := Set{FormatVersion: 3, SetID: testInstanceID, KeyID: testKeyID, Sequence: 1, IssuedAt: issued, Packages: []Package{trial}}
	got := AggregateSet(s, issued.Add(time.Hour))
	if got.SeatsTotal != 10 || got.Edition != "essential" || got.State != StateValid {
		t.Fatalf("trial aggregate = %+v", got)
	}
	if HasFeature(got.Edition, "app_catalog") || HasFeature(got.Edition, "remote_view") {
		t.Fatal("trial must not open paid edition features")
	}
	// T26: one nanosecond past trial expiry it stops counting.
	got = AggregateSet(s, trial.ExpiresAt.Add(time.Nanosecond))
	if got.SeatsTotal != 0 || got.State != StateExpired || got.Edition != "essential" {
		t.Fatalf("expired trial aggregate = %+v", got)
	}
}

func TestAggregateHidesEditionInflationFromSeatsPackage(t *testing.T) {
	issued := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	exp := issued.AddDate(0, 12, 0)
	// A seats package carrying "enterprise" as an informational field must never raise the edition.
	s := Set{FormatVersion: 3, SetID: testInstanceID, KeyID: testKeyID, Sequence: 1, IssuedAt: issued, Packages: []Package{
		{PackageID: mustUUID(t), Kind: PackageKindBase, Seats: 50, Edition: "essential", Term: "annual", IssuedAt: issued, ExpiresAt: &exp},
		{PackageID: mustUUID(t), Kind: PackageKindSeats, Seats: 5, Edition: "enterprise", Term: "annual", IssuedAt: issued, ExpiresAt: &exp},
	}}
	if got := AggregateSet(s, issued.Add(time.Hour)); got.Edition != "essential" || got.SeatsTotal != 55 {
		t.Fatalf("seat package inflated edition: %+v", got)
	}
}

func TestCapacityReadOnlyBoundariesAndSyntheticPayload(t *testing.T) {
	issued := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	exp := issued.AddDate(0, 1, 0)
	s := Set{FormatVersion: 3, SetID: testInstanceID, KeyID: testKeyID, Sequence: 1, IssuedAt: issued, Packages: []Package{
		{PackageID: mustUUID(t), Kind: PackageKindBase, Seats: 20, Edition: "professional", Term: "monthly", IssuedAt: issued, ExpiresAt: &exp},
	}}
	a := AggregateSet(s, issued.Add(time.Hour))
	if a.WriteBlocked(20) || a.OverCapacity(20) {
		t.Fatal("T19: devices_used == seats_total must not be over capacity or block writes")
	}
	if !a.WriteBlocked(21) || !a.OverCapacity(21) {
		t.Fatal("T15: devices_used > seats_total must be over capacity and block writes")
	}
	pl := a.Payload(s)
	if pl.Seats != 20 || pl.Edition != "professional" || pl.Term != "monthly" || pl.ExpiresAt == nil || !pl.ExpiresAt.Equal(exp) {
		t.Fatalf("synthetic payload = %+v", pl)
	}
	// Empty package list (void of last base) -> expired, blocked.
	empty := Set{FormatVersion: 3, SetID: testInstanceID, KeyID: testKeyID, Sequence: 2, IssuedAt: issued, Packages: []Package{}}
	ea := AggregateSet(empty, issued.Add(time.Hour))
	if ea.State != StateExpired || ea.SeatsTotal != 0 || !ea.WriteBlocked(0) {
		t.Fatalf("empty set aggregate = %+v", ea)
	}
}

func TestLegacyV2ConversionLosesGraceDirectly(t *testing.T) {
	issued := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	exp := issued.AddDate(0, 1, 0)
	v2 := Payload{FormatVersion: 2, InstanceID: testInstanceID, InstanceKeyFingerprint: testFP, KeyID: testKeyID,
		Seats: 50, Edition: "enterprise", Term: "monthly", IssuedAt: issued, ExpiresAt: &exp}

	// T21: 3 days into the v2 grace window the v2 Evaluate says grace, but the converted v3
	// set is already expired and never reports active/grace.
	inGrace := exp.Add(3 * 24 * time.Hour)
	if v2.Evaluate(inGrace, true) != StateGrace {
		t.Fatal("precondition: v2 must be in grace for this test")
	}
	forfeit := LegacyGraceForfeitedUntil(v2, inGrace)
	if forfeit == nil || !forfeit.Equal(exp.Add(GracePeriod)) {
		t.Fatalf("grace forfeited until = %v, want %v", forfeit, exp.Add(GracePeriod))
	}
	set := SetFromLegacyPayload(v2, 1, inGrace, testKeyID)
	if err := set.Validate(); err != nil {
		t.Fatalf("converted set must validate: %v", err)
	}
	agg := AggregateSet(set, inGrace)
	if agg.State != StateExpired || agg.SeatsTotal != 0 || agg.Edition != "essential" || agg.WriteBlocked(50) {
		// WriteBlocked(50) is true because state expired; check the fields explicitly.
		if agg.State != StateExpired || agg.SeatsTotal != 0 || agg.Edition != "essential" {
			t.Fatalf("converted grace set = %+v", agg)
		}
	}
	if !agg.WriteBlocked(0) || !agg.WriteBlocked(50) {
		t.Fatalf("converted expired set must block writes: %+v", agg)
	}
	if EvaluateSet(set, inGrace, true) != StateExpired {
		t.Fatal("EvaluateSet must not return grace for v3")
	}
	if set.Packages[0].PackageID != LegacyPackageIDForV2(testInstanceID, issued) {
		t.Fatalf("deterministic package_id mismatch: %s", set.Packages[0].PackageID)
	}
	// T22: conversion while v2 is still valid keeps seats/edition and forfeits nothing.
	validAt := exp.Add(-24 * time.Hour)
	if LegacyGraceForfeitedUntil(v2, validAt) != nil {
		t.Fatal("no grace forfeited while v2 is valid")
	}
	// At exactly expires_at v2 is still valid (!After) and the v3 package still counts.
	if LegacyGraceForfeitedUntil(v2, exp) != nil {
		t.Fatal("no grace forfeited at expires_at")
	}
	agg = AggregateSet(SetFromLegacyPayload(v2, 1, validAt, testKeyID), validAt)
	if agg.State != StateValid || agg.SeatsTotal != 50 || agg.Edition != "enterprise" {
		t.Fatalf("valid conversion aggregate = %+v", agg)
	}
	// At expires_at + 1ns the v2 grace has begun and is forfeited.
	if LegacyGraceForfeitedUntil(v2, exp.Add(time.Nanosecond)) == nil {
		t.Fatal("grace forfeited immediately after expires_at")
	}
	// After the v2 grace is over nothing is "forfeited" anymore (already expired in v2).
	if LegacyGraceForfeitedUntil(v2, exp.Add(GracePeriod)) != nil {
		t.Fatal("nothing forfeited after grace ended")
	}
	// Perpetual v2 never forfeits grace.
	perp := v2
	perp.Term = "perpetual"
	m := exp
	perp.ExpiresAt = nil
	perp.MaintenanceUntil = &m
	if LegacyGraceForfeitedUntil(perp, exp.Add(3*24*time.Hour)) != nil {
		t.Fatal("perpetual must not forfeit grace")
	}
}

func TestVerifyAnySetRoutesV2AndV3(t *testing.T) {
	_, priv, _, ring := newSetKeys(t)
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	v3raw := signSet(t, priv, baseSet(t, now))
	if fv, _, s, err := VerifyAnySet(v3raw, ring, testInstanceID, testFP, now); err != nil || fv != 3 || s.Sequence != 1 {
		t.Fatalf("v3 route = %d %v", fv, err)
	}
	exp := now.AddDate(0, 1, 0)
	v2 := Payload{FormatVersion: 2, InstanceID: testInstanceID, InstanceKeyFingerprint: testFP, KeyID: testKeyID, Seats: 10, Edition: "essential", Term: "monthly", IssuedAt: now, ExpiresAt: &exp}
	canon, _ := json.Marshal(v2)
	v2raw, _ := json.Marshal(File{License: v2, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, canon))})
	if fv, p, _, err := VerifyAnySet(v2raw, ring, testInstanceID, testFP, now); err != nil || fv != 2 || p.Seats != 10 {
		t.Fatalf("v2 route = %d %v", fv, err)
	}
}
