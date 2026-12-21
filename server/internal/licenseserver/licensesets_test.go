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
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ADR 0066 Fase A: License Server v3 set/package storage parity (PGStore + MemStore).
// The MemStore run always executes; the PG run uses testpg.CentralDB (skipped when
// CENDORYX_CENTRAL_TEST_DATABASE_URL is unset).

type licSetStore interface {
	Store
	InsertLicenseSet(ctx context.Context, rec LicenseSetRecord, actorID, actorLabel string, now time.Time) (LicenseSetRecord, error)
	ListLicenseSets(ctx context.Context, instID string) ([]LicenseSetRecord, error)
	LatestLicenseSet(ctx context.Context, instID string) (*LicenseSetRecord, error)
	UpsertLicensePackage(ctx context.Context, p LicensePackageRecord, now time.Time) (LicensePackageRecord, error)
	VoidLicensePackage(ctx context.Context, instID, packageID, reason, endedSetID, actorID string, now time.Time) (LicensePackageRecord, error)
	ListLicensePackages(ctx context.Context, instID string) ([]LicensePackageRecord, error)
}

type memSetStore struct{ *MemStore }

func (m memSetStore) GetLicenseSetInstallationState(ctx context.Context, instID string) (LicenseSetInstallationState, error) {
	return m.MemStore.GetLicenseSetInstallationState(ctx, instID)
}

type pgSetStore struct{ *PGStore }

func (p pgSetStore) InsertLicenseSet(ctx context.Context, rec LicenseSetRecord, actorID, actorLabel string, now time.Time) (LicenseSetRecord, error) {
	return p.PGStore.InsertLicenseSet(ctx, rec, actorID, actorLabel, now)
}
func (p pgSetStore) ListLicenseSets(ctx context.Context, instID string) ([]LicenseSetRecord, error) {
	return p.PGStore.ListLicenseSets(ctx, instID)
}
func (p pgSetStore) LatestLicenseSet(ctx context.Context, instID string) (*LicenseSetRecord, error) {
	return p.PGStore.LatestLicenseSet(ctx, instID)
}
func (p pgSetStore) UpsertLicensePackage(ctx context.Context, pk LicensePackageRecord, now time.Time) (LicensePackageRecord, error) {
	return p.PGStore.UpsertLicensePackage(ctx, pk, now)
}
func (p pgSetStore) VoidLicensePackage(ctx context.Context, instID, packageID, reason, endedSetID, actorID string, now time.Time) (LicensePackageRecord, error) {
	return p.PGStore.VoidLicensePackage(ctx, instID, packageID, reason, endedSetID, actorID, now)
}
func (p pgSetStore) ListLicensePackages(ctx context.Context, instID string) ([]LicensePackageRecord, error) {
	return p.PGStore.ListLicensePackages(ctx, instID)
}

func (p pgSetStore) GetLicenseSetInstallationState(ctx context.Context, instID string) (LicenseSetInstallationState, error) {
	return p.PGStore.GetLicenseSetInstallationState(ctx, instID)
}

type setInstStateReader interface {
	GetLicenseSetInstallationState(ctx context.Context, instID string) (LicenseSetInstallationState, error)
}

func seedInstallation(t *testing.T, st Store, now time.Time, name string) (instID string) {
	t.Helper()
	ctx := context.Background()
	if _, err := st.CreateOperator(ctx, OperatorCreate{Email: "op-" + strings.ToLower(name) + "@sets.example", DisplayName: "Op", Role: RoleOwner, PasswordHash: "x"}, now); err != nil && !errors.Is(err, ErrDuplicate) {
		// Operator email unique only matters in PG; MemStore tolerates duplicates by id.
	}
	// Customer via direct creation is not exposed without operator; use CreateCustomer with an actor.
	// Find an operator id (existing one if the email was a duplicate).
	ops, _ := st.ListOperators(ctx)
	var actor string
	if len(ops) > 0 {
		actor = ops[0].ID
	} else {
		op, err := st.CreateOperator(ctx, OperatorCreate{Email: "actor-" + strings.ToLower(name) + "@sets.example", DisplayName: "Actor", Role: RoleOwner, PasswordHash: "x"}, now)
		if err != nil {
			t.Fatalf("CreateOperator: %v", err)
		}
		actor = op.ID
	}
	cust, err := st.CreateCustomer(ctx, CustomerInput{Name: "Cust " + name}, actor, "actor", now)
	if err != nil {
		t.Fatalf("CreateCustomer: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(pub)
	fp := hex.EncodeToString(fpSum[:])
	instID = newUUIDString()
	regCode := "CDX-REG-SET-" + strings.ToUpper(name) + "-1"
	if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{CustomerID: cust.ID, CodeHash: sha256HexString(regCode), ExpiresAt: now.Add(time.Hour)}, now); err != nil {
		t.Fatalf("CreateRegistrationCode: %v", err)
	}
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(regCode), RegistrationPayload{
		InstanceID: instID, PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp, Name: "Inst " + name,
	}, "10.0.0.1", now); err != nil {
		t.Fatalf("RedeemRegistrationCode: %v", err)
	}
	return instID
}

func signTestSet(t *testing.T, priv ed25519.PrivateKey, s license.Set) []byte {
	t.Helper()
	canon, err := s.CanonicalJSON()
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, canon)
	raw, err := json.Marshal(license.SetFile{Set: s, Signature: base64.StdEncoding.EncodeToString(sig)})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func runSetStoreSuite(t *testing.T, st setStoreForSuite, now time.Time) {
	ctx := context.Background()
	if keys, _ := st.ListAuthorityKeys(ctx); len(keys) == 0 {
		_ = st.CreateAuthorityKey(ctx, AuthorityKeyRecord{KeyID: "k1", PublicKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), PrivateKeySealed: "sealed", Active: true, State: KeyStateActive, CreatedAt: now})
	}
	instID := seedInstallation(t, st, now, "A")
	otherInst := seedInstallation(t, st, now, "B")

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(pub)
	fp := hex.EncodeToString(fpSum[:])
	// Installations were created with random keys; bind the test set to another installation
	// only for identity-binding checks, not for storage. Storage does not check signatures.
	_ = fp
	_ = otherInst

	mkSet := func(seq int64, seats int) license.Set {
		exp := now.AddDate(1, 0, 0)
		return license.Set{
			FormatVersion: 3, SetID: instID, InstanceKeyFingerprint: strings.Repeat("ab", 32), KeyID: "k1", Sequence: seq, IssuedAt: now,
			Packages: []license.Package{{PackageID: newUUIDString(), Kind: license.PackageKindBase, Seats: seats, Edition: "professional", Term: "annual", IssuedAt: now, ExpiresAt: &exp}},
		}
	}

	// 1. First stored v3 set gets sequence 1 (allocation when rec.Sequence == 0).
	s1 := mkSet(0, 50)
	raw1 := signTestSet(t, priv, mkSet(1, 50))
	// Make the signed bytes match the allocated set exactly.
	s1 = mkSet(1, 50)
	raw1 = signTestSet(t, priv, s1)
	rec1, err := st.InsertLicenseSet(ctx, LicenseSetRecord{InstallationID: instID, KeyID: "k1", FormatVersion: 3, IssuedAt: now, SignedFile: raw1, SHA256: license.SetHash(s1), Reason: "issue"}, "", "", now)
	if err != nil {
		t.Fatalf("InsertLicenseSet #1: %v", err)
	}
	if rec1.Sequence != 1 {
		t.Fatalf("allocated sequence = %d, want 1", rec1.Sequence)
	}
	// 2. Re-delivery of the identical sequence+hash is idempotent (same row, no error).
	again, err := st.InsertLicenseSet(ctx, LicenseSetRecord{InstallationID: instID, Sequence: 1, KeyID: "k1", FormatVersion: 3, IssuedAt: now, SignedFile: raw1, SHA256: license.SetHash(s1), Reason: "issue"}, "", "", now)
	if err != nil {
		t.Fatalf("idempotent re-delivery: %v", err)
	}
	if again.ID != rec1.ID || again.Sequence != 1 {
		t.Fatalf("idempotent delivery returned different row: %+v vs %+v", again, rec1)
	}
	// 3. Same sequence with different content/hash is a conflict.
	s1b := mkSet(1, 99)
	raw1b := signTestSet(t, priv, s1b)
	if _, err := st.InsertLicenseSet(ctx, LicenseSetRecord{InstallationID: instID, Sequence: 1, KeyID: "k1", FormatVersion: 3, IssuedAt: now, SignedFile: raw1b, SHA256: license.SetHash(s1b), Reason: "issue"}, "", "", now); !errors.Is(err, ErrSequenceConflict) {
		t.Fatalf("same sequence different hash = %v, want ErrSequenceConflict", err)
	}
	// 4. Next set allocates sequence 2; listing returns newest first; latest is sequence 2.
	s2 := mkSet(2, 60)
	raw2 := signTestSet(t, priv, s2)
	rec2, err := st.InsertLicenseSet(ctx, LicenseSetRecord{InstallationID: instID, Sequence: 2, KeyID: "k1", FormatVersion: 3, IssuedAt: now.Add(time.Minute), SignedFile: raw2, SHA256: license.SetHash(s2), Reason: "add_package"}, "", "", now)
	if err != nil || rec2.Sequence != 2 {
		t.Fatalf("InsertLicenseSet #2 = %+v, %v", rec2, err)
	}
	if stt, err := st.GetLicenseSetInstallationState(ctx, instID); err == nil {
		if stt.LastSequence != 2 {
			t.Fatalf("last_sequence = %d, want 2", stt.LastSequence)
		}
	} else {
		t.Fatalf("GetLicenseSetInstallationState: %v", err)
	}
	sets, err := st.ListLicenseSets(ctx, instID)
	if err != nil || len(sets) != 2 || sets[0].Sequence != 2 || sets[1].Sequence != 1 {
		t.Fatalf("ListLicenseSets = %+v, %v", sets, err)
	}
	latest, err := st.LatestLicenseSet(ctx, instID)
	if err != nil || latest == nil || latest.Sequence != 2 {
		t.Fatalf("LatestLicenseSet = %+v, %v", latest, err)
	}
	if none, err := st.LatestLicenseSet(ctx, otherInst); err != nil || none != nil {
		t.Fatalf("LatestLicenseSet of empty installation = %+v, %v", none, err)
	}

	// 5. Package projection: upsert base + seats + edition marker, void, list order.
	expBase := now.AddDate(1, 0, 0)
	base := LicensePackageRecord{ID: newUUIDString(), InstallationID: instID, Kind: "base", Seats: 50, Edition: "professional", Term: "annual", IssuedAt: now, ExpiresAt: &expBase, CreatedSetID: rec2.ID, UpdatedSetID: rec2.ID}
	seats := LicensePackageRecord{ID: newUUIDString(), InstallationID: instID, Kind: "seats", Seats: 20, Edition: "professional", Term: "monthly", IssuedAt: now, ExpiresAt: &expBase, CreatedSetID: rec2.ID, UpdatedSetID: rec2.ID}
	edition := LicensePackageRecord{ID: newUUIDString(), InstallationID: instID, Kind: "edition", Seats: 1, Edition: "enterprise", Term: "annual", IssuedAt: now, ExpiresAt: &expBase, CreatedSetID: rec2.ID, UpdatedSetID: rec2.ID}
	for _, p := range []LicensePackageRecord{base, seats, edition} {
		if _, err := st.UpsertLicensePackage(ctx, p, now); err != nil {
			t.Fatalf("UpsertLicensePackage %s: %v", p.Kind, err)
		}
	}
	// Renew updates seats in place: same package_id, new seats.
	seats2 := seats
	seats2.Seats = 35
	if got, err := st.UpsertLicensePackage(ctx, seats2, now.Add(time.Hour)); err != nil || got.Seats != 35 || got.ID != seats.ID {
		t.Fatalf("renew upsert = %+v, %v", got, err)
	}
	// Invalid package kinds/seats are rejected before storage.
	bad := base
	bad.ID = newUUIDString()
	bad.Kind = "edition"
	bad.Seats = 2
	if _, err := st.UpsertLicensePackage(ctx, bad, now); err == nil {
		t.Fatal("edition package with seats != 1 accepted")
	}
	// A second active base for the same installation violates the partial unique index.
	base2 := base
	base2.ID = newUUIDString()
	if _, err := st.UpsertLicensePackage(ctx, base2, now); err == nil {
		t.Fatal("second active base package accepted")
	}
	// Void the seats package; voiding again is ErrAlreadyRevoked; the ended row is not resurrected by upsert.
	voided, err := st.VoidLicensePackage(ctx, instID, seats.ID, "void", rec2.ID, "", now.Add(2*time.Hour))
	if err != nil || voided.EndedAt == nil || voided.EndedReason != "void" {
		t.Fatalf("VoidLicensePackage = %+v, %v", voided, err)
	}
	if _, err := st.VoidLicensePackage(ctx, instID, seats.ID, "void", rec2.ID, "", now); !errors.Is(err, ErrAlreadyRevoked) {
		t.Fatalf("second void = %v, want ErrAlreadyRevoked", err)
	}
	resurrect := seats
	resurrect.Seats = 99
	if got, err := st.UpsertLicensePackage(ctx, resurrect, now.Add(3*time.Hour)); err != nil || got.Seats != 35 || got.EndedAt == nil {
		t.Fatalf("upsert of ended package = %+v, %v (must keep the ended row unchanged)", got, err)
	}
	if _, err := st.VoidLicensePackage(ctx, instID, newUUIDString(), "void", rec2.ID, "", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("void missing package = %v, want ErrNotFound", err)
	}
	// After voiding the seats package a new active seats package is allowed (partial index only covers active rows).
	seats3 := seats
	seats3.ID = newUUIDString()
	seats3.Seats = 10
	if _, err := st.UpsertLicensePackage(ctx, seats3, now.Add(4*time.Hour)); err != nil {
		t.Fatalf("new seats package after void: %v", err)
	}
	pkgs, err := st.ListLicensePackages(ctx, instID)
	if err != nil {
		t.Fatalf("ListLicensePackages: %v", err)
	}
	if len(pkgs) != 4 {
		t.Fatalf("ListLicensePackages len = %d, want 4", len(pkgs))
	}
	if pkgs[len(pkgs)-1].ID != seats.ID || pkgs[len(pkgs)-1].EndedAt == nil {
		t.Fatalf("ended package must sort last: %+v", pkgs)
	}
	if _, err := st.InsertLicenseSet(ctx, LicenseSetRecord{InstallationID: newUUIDString(), Sequence: 1, KeyID: "k1", FormatVersion: 3, IssuedAt: now, SignedFile: raw1, SHA256: "x"}, "", "", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("insert for unknown installation = %v, want ErrNotFound", err)
	}
	_ = pub
}

type setStoreForSuite interface {
	licSetStore
	setInstStateReader
}

func TestLicenseSetStoreMemStore(t *testing.T) {
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	runSetStoreSuite(t, memSetStore{NewMemStore()}, now)
}

func TestLicenseSetStorePG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	st := pgSetStore{NewPGStore(pool)}
	runSetStoreSuite(t, st, time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC))
}

// TestLicenseSetPGConcurrentSequenceRace: two concurrent allocations on the same
// installation never produce two sets with the same sequence; UNIQUE(installation_id,
// sequence) plus the FOR UPDATE lock serialize them (one wins, the other gets 1 or 2).
func TestLicenseSetPGConcurrentSequenceRace(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	st := pgSetStore{NewPGStore(pool)}
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	instID := seedInstallation(t, st, now, "RACE")
	_ = st.CreateAuthorityKey(ctx, AuthorityKeyRecord{KeyID: "k1", PublicKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), PrivateKeySealed: "sealed", Active: true, State: KeyStateActive, CreatedAt: now})
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			exp := now.AddDate(1, 0, 0)
			s := license.Set{FormatVersion: 3, SetID: instID, InstanceKeyFingerprint: strings.Repeat("ab", 32), KeyID: "k1", Sequence: 1 + int64(i), IssuedAt: now,
				Packages: []license.Package{{PackageID: newUUIDString(), Kind: license.PackageKindBase, Seats: 10 + i, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: &exp}}}
			raw := signTestSet(t, priv, s)
			_, errs[i] = st.InsertLicenseSet(ctx, LicenseSetRecord{InstallationID: instID, Sequence: s.Sequence, KeyID: "k1", FormatVersion: 3, IssuedAt: now, SignedFile: raw, SHA256: license.SetHash(s)}, "", "", now)
		}(i)
	}
	wg.Wait()
	var okCount int
	for _, err := range errs {
		if err == nil {
			okCount++
		} else if !errors.Is(err, ErrSequenceConflict) {
			t.Fatalf("unexpected race error: %v", err)
		}
	}
	if okCount == 0 {
		t.Fatal("no winner in concurrent insert")
	}
	sets, err := st.ListLicenseSets(ctx, instID)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for _, s := range sets {
		if seen[s.Sequence] {
			t.Fatalf("duplicate sequence %d", s.Sequence)
		}
		seen[s.Sequence] = true
	}
}

// TestCentralMigrationBackfillsV2Sets: applying the central migrations up to 0014,
// seeding legacy v2 license_issued rows (active + trial + expired grace-in-window), and
// then applying 0015 twice must backfill set sequence 0 + base package deterministically
// and idempotently, fill trial_used_at, and leave the v2 rows untouched.
func TestCentralMigrationBackfillsV2Sets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, false)
	applyCentralUpTo(t, ctx, pool, "0014")
	// The DDL half of 0015 is idempotent; applying it before seeding lets the
	// Go backfill-listing helper run against the real schema. The backfill half runs
	// again (empty at this point) after the rows are seeded.
	applyFile(t, ctx, pool, filepath.Join("..", "..", "migrations-central", "0015_license_packages.sql"))

	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	mustExec(t, ctx, pool, `INSERT INTO license_authority_key (key_id, public_key, private_key_sealed, active, state, created_at) VALUES ('k1','pub','sealed',true,'active',$1)`, now)
	custID, instA, instB, instT := newUUIDString(), newUUIDString(), newUUIDString(), newUUIDString()
	mustExec(t, ctx, pool, `INSERT INTO license_customer (id, name, active, created_at, updated_at) VALUES ($1::uuid,'C',true,$2,$2)`, custID, now)
	for _, id := range []string{instA, instB, instT} {
		mustExec(t, ctx, pool, `INSERT INTO license_installation (id, customer_id, name, public_key, key_fingerprint, created_at, updated_at) VALUES ($1::uuid,$2::uuid,'n','pub',$3,$4,$4)`, id, custID, strings.Repeat("ab", 32), now)
	}
	issuedA := now.Add(-90 * 24 * time.Hour)
	expA := now.AddDate(0, 6, 0)
	v2A := v2FileJSON(t, instA, issuedA, expA, 50, "professional", "annual")
	mustExec(t, ctx, pool, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, created_at) VALUES ($1::uuid,$2::uuid,'k1',2,50,'professional','annual',$3,$4,$5::jsonb,'',$3)`,
		newUUIDString(), instA, issuedA, expA, string(v2A))
	// Installation A also has an older superseded row; the newest non-revoked row wins.
	older := issuedA.Add(-24 * time.Hour)
	mustExec(t, ctx, pool, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, created_at) VALUES ($1::uuid,$2::uuid,'k1',2,10,'essential','monthly',$3,$4,$5::jsonb,'',$3)`,
		newUUIDString(), instA, older, older.AddDate(0, 1, 0), string(v2FileJSON(t, instA, older, older.AddDate(0, 1, 0), 10, "essential", "monthly")))
	// Installation B only has a revoked row -> nothing is backfilled.
	mustExec(t, ctx, pool, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, revoked_at, created_at) VALUES ($1::uuid,$2::uuid,'k1',2,5,'essential','monthly',$3,$4,$5::jsonb,'',$3,$3)`,
		newUUIDString(), instB, issuedA, expA, string(v2FileJSON(t, instB, issuedA, expA, 5, "essential", "monthly")))
	// Installation T: used a trial (renewed into a regular base) -> base package is the regular one, trial_used_at filled.
	tTrial := now.Add(-60 * 24 * time.Hour)
	mustExec(t, ctx, pool, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, created_at) VALUES ($1::uuid,$2::uuid,'k1',2,10,'essential','monthly',$3,$4,$5::jsonb,'trial',$3)`,
		newUUIDString(), instT, tTrial, tTrial.AddDate(0, 1, 0), string(v2FileJSON(t, instT, tTrial, tTrial.AddDate(0, 1, 0), 10, "essential", "monthly")))
	tPaid := now.Add(-30 * 24 * time.Hour)
	expT := now.AddDate(11, 0, 0)
	mustExec(t, ctx, pool, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, created_at) VALUES ($1::uuid,$2::uuid,'k1',2,25,'professional','annual',$3,$4,$5::jsonb,'',$3)`,
		newUUIDString(), instT, tPaid, expT, string(v2FileJSON(t, instT, tPaid, expT, 25, "professional", "annual")))

	// MEDIUM-2 regression: R has an older non-revoked row and a NEWER revoked row. The
	// canonical latest is the revoked one, so R stays unprojected (not revived from the
	// older superseded license).
	instR := newUUIDString()
	mustExec(t, ctx, pool, `INSERT INTO license_installation (id, customer_id, name, public_key, key_fingerprint, created_at, updated_at) VALUES ($1::uuid,$2::uuid,'n','pub',$3,$4,$4)`, instR, custID, strings.Repeat("ab", 32), now)
	oldR := issuedA.Add(-48 * time.Hour)
	mustExec(t, ctx, pool, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, created_at) VALUES ($1::uuid,$2::uuid,'k1',2,10,'essential','monthly',$3,$4,$5::jsonb,'',$3)`,
		newUUIDString(), instR, oldR, expA, string(v2FileJSON(t, instR, oldR, expA, 10, "essential", "monthly")))
	mustExec(t, ctx, pool, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, revoked_at, created_at) VALUES ($1::uuid,$2::uuid,'k1',2,20,'professional','annual',$3,$4,$5::jsonb,'',$3,$3)`,
		newUUIDString(), instR, issuedA, expA, string(v2FileJSON(t, instR, issuedA, expA, 20, "professional", "annual")))

	// MEDIUM-2 regression: TR is on an ACTIVE trial (its only row, kind='trial'). It must
	// project as kind='trial' (monthly/essential) so the first paid base supersedes it
	// instead of colliding on license_package_one_base; trial_used_at is filled.
	instTR := newUUIDString()
	mustExec(t, ctx, pool, `INSERT INTO license_installation (id, customer_id, name, public_key, key_fingerprint, created_at, updated_at) VALUES ($1::uuid,$2::uuid,'n','pub',$3,$4,$4)`, instTR, custID, strings.Repeat("ab", 32), now)
	trialIssued := now.Add(-24 * time.Hour)
	trialExp := trialIssued.AddDate(0, 1, 0)
	mustExec(t, ctx, pool, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, created_at) VALUES ($1::uuid,$2::uuid,'k1',2,10,'essential','monthly',$3,$4,$5::jsonb,'trial',$3)`,
		newUUIDString(), instTR, trialIssued, trialExp, string(v2FileJSON(t, instTR, trialIssued, trialExp, 10, "essential", "monthly")))

	// HIGH-1 regression: NS has a v2 issued_at with nanosecond digits (as production v2
	// issuance writes them via time.Now().UTC()). The backfilled package_id must equal
	// Go's LegacyPackageIDForV2 (microsecond truncation), not a PG-rounded variant.
	instNS := newUUIDString()
	mustExec(t, ctx, pool, `INSERT INTO license_installation (id, customer_id, name, public_key, key_fingerprint, created_at, updated_at) VALUES ($1::uuid,$2::uuid,'n','pub',$3,$4,$4)`, instNS, custID, strings.Repeat("ab", 32), now)
	nsIssued := time.Date(2026, 6, 1, 10, 30, 15, 123456789, time.UTC)
	nsRaw := v2FileJSONRawIssued(t, instNS, "2026-06-01T10:30:15.123456789Z", expA, 15, "essential", "annual")
	mustExec(t, ctx, pool, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, created_at) VALUES ($1::uuid,$2::uuid,'k1',2,15,'essential','annual',$3,$4,$5::jsonb,'',$3)`,
		newUUIDString(), instNS, nsIssued, expA, string(nsRaw))

	// LOW-2 (re-review of 5ade29b): V1 has an older non-revoked v2 row and a newer
	// format_version=1 row. The canonical latest is format 1, so neither 0015 nor
	// ListInstallationsForSetBackfill may project/list it.
	instV1 := newUUIDString()
	mustExec(t, ctx, pool, `INSERT INTO license_installation (id, customer_id, name, public_key, key_fingerprint, created_at, updated_at) VALUES ($1::uuid,$2::uuid,'n','pub',$3,$4,$4)`, instV1, custID, strings.Repeat("ab", 32), now)
	mustExec(t, ctx, pool, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, created_at) VALUES ($1::uuid,$2::uuid,'k1',2,10,'essential','monthly',$3,$4,$5::jsonb,'',$3)`,
		newUUIDString(), instV1, oldR, expA, string(v2FileJSON(t, instV1, oldR, expA, 10, "essential", "monthly")))
	mustExec(t, ctx, pool, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, created_at) VALUES ($1::uuid,$2::uuid,'k1',1,12,'essential','monthly',$3,$4,$5::jsonb,'',$3)`,
		newUUIDString(), instV1, issuedA, expA, string(v2FileJSON(t, instV1, issuedA, expA, 12, "essential", "monthly")))

	// LOW-2: before the migration, ListInstallationsForSetBackfill must name exactly the
	// installations 0015 would project: A, T (paid latest), TR (active trial), NS — and
	// NOT B (revoked only), R (revoked latest over an older row) or V1 (format 1 latest).
	st := NewPGStore(pool)
	listed, err := st.ListInstallationsForSetBackfill(ctx)
	if err != nil {
		t.Fatalf("ListInstallationsForSetBackfill: %v", err)
	}
	gotListed := map[string]bool{}
	for _, id := range listed {
		gotListed[id] = true
	}
	wantListed := map[string]bool{instA: true, instT: true, instTR: true, instNS: true}
	if len(gotListed) != len(wantListed) {
		t.Fatalf("ListInstallationsForSetBackfill = %v, want exactly {%s %s %s %s}", listed, instA, instT, instTR, instNS)
	}
	for id := range wantListed {
		if !gotListed[id] {
			t.Fatalf("ListInstallationsForSetBackfill missing %s (got %v)", id, listed)
		}
	}
	for _, excluded := range []string{instB, instR, instV1} {
		if gotListed[excluded] {
			t.Fatalf("ListInstallationsForSetBackfill listed %s, which 0015 does not project", excluded)
		}
	}

	applyFile(t, ctx, pool, filepath.Join("..", "..", "migrations-central", "0015_license_packages.sql"))
	applyFile(t, ctx, pool, filepath.Join("..", "..", "migrations-central", "0015_license_packages.sql")) // idempotent re-run

	// A: one set seq 0 format 2 with one base package whose id matches Go's LegacyPackageIDForV2.
	var seq int64
	var fv int
	var pkgs int
	if err := pool.QueryRow(ctx, `SELECT sequence, format_version FROM license_license_set WHERE installation_id=$1::uuid`, instA).Scan(&seq, &fv); err != nil || seq != 0 || fv != 2 {
		t.Fatalf("A set = seq %d fmt %d err %v", seq, fv, err)
	}
	var pkgID string
	var seats int
	if err := pool.QueryRow(ctx, `SELECT id::text, seats FROM license_package WHERE installation_id=$1::uuid`, instA).Scan(&pkgID, &seats); err != nil || seats != 50 {
		t.Fatalf("A package = %s seats %d err %v", pkgID, seats, err)
	}
	wantID := license.LegacyPackageIDForV2(instA, issuedA)
	if pkgID != wantID {
		t.Fatalf("backfilled package_id = %s, Go LegacyPackageIDForV2 = %s (SQL and Go must agree)", pkgID, wantID)
	}
	_ = pkgs
	// B: revoked only -> no set, no package.
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM license_license_set WHERE installation_id=$1::uuid`, instB).Scan(&pkgs); err != nil || pkgs != 0 {
		t.Fatalf("B set count = %d err %v, want 0", pkgs, err)
	}
	// T: trial_used_at filled; projected base is the paid row.
	var trialAt *time.Time
	if err := pool.QueryRow(ctx, `SELECT trial_used_at FROM license_installation WHERE id=$1::uuid`, instT).Scan(&trialAt); err != nil || trialAt == nil || !trialAt.Equal(tTrial) {
		t.Fatalf("T trial_used_at = %v err %v, want %v", trialAt, err, tTrial)
	}
	if err := pool.QueryRow(ctx, `SELECT id::text, seats, edition FROM license_package WHERE installation_id=$1::uuid`, instT).Scan(&pkgID, &seats, new(string)); err != nil || seats != 25 {
		t.Fatalf("T package seats = %d err %v, want 25", seats, err)
	}
	// R: latest row is revoked -> no set, no package (not revived from the older row).
	var rCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM license_license_set WHERE installation_id=$1::uuid`, instR).Scan(&rCount); err != nil || rCount != 0 {
		t.Fatalf("R (revoked latest) set count = %d err %v, want 0", rCount, err)
	}
	// TR: active trial -> package kind='trial' (essential, monthly); trial_used_at filled.
	var trKind, trEdition, trTerm string
	var trSeats int
	if err := pool.QueryRow(ctx, `SELECT kind, seats, edition, term FROM license_package WHERE installation_id=$1::uuid`, instTR).Scan(&trKind, &trSeats, &trEdition, &trTerm); err != nil || trKind != "trial" || trSeats != 10 || trEdition != "essential" || trTerm != "monthly" {
		t.Fatalf("TR package = kind %q seats %d edition %q term %q err %v", trKind, trSeats, trEdition, trTerm, err)
	}
	if err := pool.QueryRow(ctx, `SELECT trial_used_at FROM license_installation WHERE id=$1::uuid`, instTR).Scan(&trialAt); err != nil || trialAt == nil || !trialAt.Equal(trialIssued) {
		t.Fatalf("TR trial_used_at = %v err %v, want %v", trialAt, err, trialIssued)
	}
	// NS: nanosecond issued_at -> package_id equals Go's LegacyPackageIDForV2 (truncated).
	if err := pool.QueryRow(ctx, `SELECT id::text FROM license_package WHERE installation_id=$1::uuid`, instNS).Scan(&pkgID); err != nil {
		t.Fatalf("NS package: %v", err)
	}
	if want := license.LegacyPackageIDForV2(instNS, nsIssued); pkgID != want {
		t.Fatalf("NS package_id = %s, Go LegacyPackageIDForV2 = %s (nanosecond truncation must agree)", pkgID, want)
	}
	// A re-run must not duplicate rows: A, T, TR, NS = 4 sets and 4 packages.
	var setCount, pkgCount int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM license_license_set`).Scan(&setCount)
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM license_package`).Scan(&pkgCount)
	if setCount != 4 || pkgCount != 4 {
		t.Fatalf("after double apply: sets=%d packages=%d, want 4 and 4", setCount, pkgCount)
	}
	// LOW-2: V1 (format-1 latest) was not projected, and after the migration
	// ListInstallationsForSetBackfill is empty (every eligible installation has a set;
	// B/R/V1 are not eligible).
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM license_license_set WHERE installation_id=$1::uuid`, instV1).Scan(&rCount); err != nil || rCount != 0 {
		t.Fatalf("V1 set count = %d err %v, want 0", rCount, err)
	}
	if left, err := st.ListInstallationsForSetBackfill(ctx); err != nil || len(left) != 0 {
		t.Fatalf("ListInstallationsForSetBackfill after migration = %v, %v, want empty", left, err)
	}
	// New columns default cleanly for the N-1 binary path.
	var supports bool
	var lastSeq int64
	if err := pool.QueryRow(ctx, `SELECT supports_v3, last_sequence FROM license_installation WHERE id=$1::uuid`, instA).Scan(&supports, &lastSeq); err != nil || supports || lastSeq != 0 {
		t.Fatalf("new columns default = %v %d %v", supports, lastSeq, err)
	}
}

// TestProjectPackagesEvaluatesSetWithoutGrace checks the serve-time projection used by
// the operator package listing: v3 aggregates without grace (t == expires_at counted,
// +1ns not), v2 legacy keeps the 14-day grace wording through Evaluate.
func TestProjectPackagesEvaluatesSetWithoutGrace(t *testing.T) {
	issued := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	exp := issued.AddDate(0, 1, 0)
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	s := license.Set{FormatVersion: 3, SetID: newUUIDString(), InstanceKeyFingerprint: strings.Repeat("ab", 32), KeyID: "k1", Sequence: 1, IssuedAt: issued,
		Packages: []license.Package{{PackageID: newUUIDString(), Kind: license.PackageKindBase, Seats: 50, Edition: "enterprise", Term: "monthly", IssuedAt: issued, ExpiresAt: &exp}}}
	raw := signTestSet(t, priv, s)
	rec := &LicenseSetRecord{FormatVersion: 3, Sequence: 1, SignedFile: raw}
	atExp, err := ProjectPackages(rec, exp)
	if err != nil || len(atExp) != 1 || !atExp[0].Counted || atExp[0].Status != license.PackageStatusActive {
		t.Fatalf("v3 at expires_at = %+v, %v", atExp, err)
	}
	afterExp, err := ProjectPackages(rec, exp.Add(time.Nanosecond))
	if err != nil || len(afterExp) != 1 || afterExp[0].Counted || afterExp[0].Status != license.PackageStatusExpired || afterExp[0].LegacyV2 {
		t.Fatalf("v3 at expires_at+1ns = %+v, %v", afterExp, err)
	}
	// v2 legacy fixture: Evaluate still reports grace for 14 days (ADR 0066 no. 15).
	v2 := license.Payload{FormatVersion: 2, InstanceID: newUUIDString(), InstanceKeyFingerprint: strings.Repeat("ab", 32), KeyID: "k1", Seats: 10, Edition: "essential", Term: "monthly", IssuedAt: issued, ExpiresAt: &exp}
	canon, _ := json.Marshal(v2)
	v2raw, _ := json.Marshal(license.File{License: v2, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, canon))})
	legacy := &LicenseSetRecord{FormatVersion: 2, Sequence: 0, SignedFile: v2raw}
	inGrace, err := ProjectPackages(legacy, exp.Add(3*24*time.Hour))
	if err != nil || len(inGrace) != 1 || !inGrace[0].Counted || !inGrace[0].LegacyV2 || inGrace[0].Status != license.PackageStatusActive {
		t.Fatalf("v2 grace projection = %+v, %v", inGrace, err)
	}
	afterGrace, err := ProjectPackages(legacy, exp.Add(license.GracePeriod))
	if err != nil || afterGrace[0].Counted || afterGrace[0].Status != license.PackageStatusExpired {
		t.Fatalf("v2 after grace = %+v, %v", afterGrace, err)
	}
	empty, err := ProjectPackages(nil, exp)
	if err != nil || len(empty) != 0 {
		t.Fatalf("nil set projection = %+v, %v", empty, err)
	}
}

func v2FileJSON(t *testing.T, instID string, issued, expires time.Time, seats int, edition, term string) []byte {
	t.Helper()
	p := license.Payload{FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: strings.Repeat("ab", 32), KeyID: "k1",
		Seats: seats, Edition: edition, Term: term, IssuedAt: issued, ExpiresAt: &expires}
	b, err := json.Marshal(license.File{License: p, Signature: base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// v2FileJSONRawIssued builds a v2 signed-file JSON whose issued_at text is given verbatim
// (e.g. nanosecond precision that a time.Time JSON round-trip would still keep, but whose
// timestamptz cast rounds).
func v2FileJSONRawIssued(t *testing.T, instID, issuedText string, expires time.Time, seats int, edition, term string) []byte {
	t.Helper()
	raw := fmt.Sprintf(`{"license":{"format_version":2,"instance_id":%q,"instance_key_fingerprint":%q,"key_id":"k1","seats":%d,"edition":%q,"term":%q,"issued_at":%q,"expires_at":%q},"signature":%q}`,
		instID, strings.Repeat("ab", 32), seats, edition, term, issuedText, expires.UTC().Format(time.RFC3339Nano), base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)))
	if !json.Valid([]byte(raw)) {
		t.Fatalf("invalid raw v2 json: %s", raw)
	}
	return []byte(raw)
}

func applyCentralUpTo(t *testing.T, ctx context.Context, pool *pgxpool.Pool, maxName string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "migrations-central", "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("glob migrations-central: %v", err)
	}
	sort.Strings(files)
	for _, f := range files {
		base := filepath.Base(f)
		if len(base) >= 4 && base[:4] > maxName {
			continue
		}
		applyFile(t, ctx, pool, f)
	}
}

func applyFile(t *testing.T, ctx context.Context, pool *pgxpool.Pool, path string) {
	t.Helper()
	sql, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(sql)); err != nil {
		t.Fatalf("apply %s: %v", filepath.Base(path), err)
	}
}

func mustExec(t *testing.T, ctx context.Context, pool *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(ctx, q, args...); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

// TestLicenseSetPGAllocateSequenceConcurrent (MEDIUM-1 regression): callers that pass
// Sequence 0 ask InsertLicenseSet to allocate. Allocation happens inside the FOR UPDATE
// transaction on license_installation, so N concurrent callers serialize into sequences
// 1..N with no ErrSequenceConflict and no duplicates — and no pgx.ErrNoRows leak for an
// unknown installation.
func TestLicenseSetPGAllocateSequenceConcurrent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	st := pgSetStore{NewPGStore(pool)}
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	instID := seedInstallation(t, st, now, "ALLOC")
	_ = st.CreateAuthorityKey(ctx, AuthorityKeyRecord{KeyID: "k1", PublicKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), PrivateKeySealed: "sealed", Active: true, State: KeyStateActive, CreatedAt: now})
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	const n = 4
	var wg sync.WaitGroup
	seqs := make([]int64, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			exp := now.AddDate(1, 0, 0)
			s := license.Set{FormatVersion: 3, SetID: instID, InstanceKeyFingerprint: strings.Repeat("ab", 32), KeyID: "k1", Sequence: 1 + int64(i), IssuedAt: now,
				Packages: []license.Package{{PackageID: newUUIDString(), Kind: license.PackageKindBase, Seats: 10 + i, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: &exp}}}
			raw := signTestSet(t, priv, s)
			// Sequence 0 = allocate; FormatVersion left zero by the caller is treated as v3.
			rec, err := st.InsertLicenseSet(ctx, LicenseSetRecord{InstallationID: instID, Sequence: 0, KeyID: "k1", IssuedAt: now, SignedFile: raw, SHA256: license.SetHash(s)}, "", "", now)
			seqs[i], errs[i] = rec.Sequence, err
		}(i)
	}
	wg.Wait()
	seen := map[int64]bool{}
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("allocator call %d failed: %v", i, errs[i])
		}
		if seqs[i] < 1 || seqs[i] > n || seen[seqs[i]] {
			t.Fatalf("allocated sequences = %v, want a permutation of 1..%d", seqs, n)
		}
		seen[seqs[i]] = true
	}
	stt, err := st.GetLicenseSetInstallationState(ctx, instID)
	if err != nil || stt.LastSequence != n {
		t.Fatalf("last_sequence = %d err %v, want %d", stt.LastSequence, err, n)
	}
	// An unknown installation with Sequence 0 returns ErrNotFound (not a raw pgx.ErrNoRows).
	if _, err := st.InsertLicenseSet(ctx, LicenseSetRecord{InstallationID: newUUIDString(), Sequence: 0, KeyID: "k1", IssuedAt: now, SignedFile: raw0(t, instID, priv, now)}, "", "", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown installation Sequence 0 = %v, want ErrNotFound", err)
	}
}

func raw0(t *testing.T, instID string, priv ed25519.PrivateKey, now time.Time) []byte {
	t.Helper()
	return signTestSet(t, priv, license.Set{FormatVersion: 3, SetID: instID, InstanceKeyFingerprint: strings.Repeat("ab", 32), KeyID: "k1", Sequence: 1, IssuedAt: now, Packages: []license.Package{}})
}

// TestLicenseSetStoreMemStorePGParity (MEDIUM-4 regression): MemStore normalizes UUID
// inputs and rejects cross-installation package_id reuse / invalid term dates exactly
// like PGStore.
func TestLicenseSetStoreMemStorePGParity(t *testing.T) {
	run := func(t *testing.T, st setStoreForSuite) {
		ctx := context.Background()
		now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
		if keys, _ := st.ListAuthorityKeys(ctx); len(keys) == 0 {
			_ = st.CreateAuthorityKey(ctx, AuthorityKeyRecord{KeyID: "k1", PublicKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), PrivateKeySealed: "sealed", Active: true, State: KeyStateActive, CreatedAt: now})
		}
		instA := seedInstallation(t, st, now, "PARITYA")
		instB := seedInstallation(t, st, now, "PARITYB")
		_, priv, _ := ed25519.GenerateKey(rand.Reader)
		exp := now.AddDate(1, 0, 0)
		s := license.Set{FormatVersion: 3, SetID: instA, InstanceKeyFingerprint: strings.Repeat("ab", 32), KeyID: "k1", Sequence: 1, IssuedAt: now,
			Packages: []license.Package{{PackageID: newUUIDString(), Kind: license.PackageKindBase, Seats: 10, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: &exp}}}
		raw := signTestSet(t, priv, s)
		upperInst := strings.ToUpper(instA)
		if _, err := st.InsertLicenseSet(ctx, LicenseSetRecord{InstallationID: upperInst, Sequence: 1, KeyID: "k1", FormatVersion: 3, IssuedAt: now, SignedFile: raw, SHA256: license.SetHash(s)}, "", "", now); err != nil {
			t.Fatalf("uppercase installation_id insert: %v", err)
		}
		for _, lookup := range []string{instA, upperInst} {
			if got, err := st.ListLicenseSets(ctx, lookup); err != nil || len(got) != 1 {
				t.Fatalf("ListLicenseSets(%s) = %d, %v", lookup, len(got), err)
			}
			if got, err := st.LatestLicenseSet(ctx, lookup); err != nil || got == nil || got.Sequence != 1 {
				t.Fatalf("LatestLicenseSet(%s) = %+v, %v", lookup, got, err)
			}
		}
		// Packages: uppercase installation_id accepted, then looked up lowercase/uppercase.
		pkgID := newUUIDString()
		base := LicensePackageRecord{ID: strings.ToUpper(pkgID), InstallationID: upperInst, Kind: "base", Seats: 10, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: &exp}
		got, err := st.UpsertLicensePackage(ctx, base, now)
		if err != nil || got.ID != pkgID || got.InstallationID != instA {
			t.Fatalf("uppercase upsert = %+v, %v", got, err)
		}
		if pkgs, err := st.ListLicensePackages(ctx, upperInst); err != nil || len(pkgs) != 1 || pkgs[0].ID != pkgID {
			t.Fatalf("ListLicensePackages(upper) = %+v, %v", pkgs, err)
		}
		if _, err := st.VoidLicensePackage(ctx, upperInst, strings.ToUpper(pkgID), "void", "", "", now); err != nil {
			t.Fatalf("void with uppercase ids: %v", err)
		}
		// A package_id owned by installation A cannot be reused or overwritten by B.
		reused := LicensePackageRecord{ID: pkgID, InstallationID: instB, Kind: "seats", Seats: 5, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: &exp}
		if _, err := st.UpsertLicensePackage(ctx, reused, now); !errors.Is(err, ErrSequenceConflict) {
			t.Fatalf("cross-installation package_id reuse = %v, want ErrSequenceConflict", err)
		}
		if pkgs, _ := st.ListLicensePackages(ctx, instB); len(pkgs) != 0 {
			t.Fatalf("installation B received a package it does not own: %+v", pkgs)
		}
		// Term/date rules mirror the license_package CHECK constraints.
		badTerm := LicensePackageRecord{ID: newUUIDString(), InstallationID: instA, Kind: "seats", Seats: 5, Edition: "essential", Term: "monthly", IssuedAt: now}
		if _, err := st.UpsertLicensePackage(ctx, badTerm, now); err == nil {
			t.Fatal("monthly package without expires_at accepted")
		}
		badPerp := LicensePackageRecord{ID: newUUIDString(), InstallationID: instA, Kind: "seats", Seats: 5, Edition: "essential", Term: "perpetual", IssuedAt: now, ExpiresAt: &exp}
		if _, err := st.UpsertLicensePackage(ctx, badPerp, now); err == nil {
			t.Fatal("perpetual package with expires_at accepted")
		}
		goodPerp := LicensePackageRecord{ID: newUUIDString(), InstallationID: instA, Kind: "seats", Seats: 5, Edition: "essential", Term: "perpetual", IssuedAt: now, MaintenanceUntil: &exp}
		if _, err := st.UpsertLicensePackage(ctx, goodPerp, now); err != nil {
			t.Fatalf("valid perpetual package rejected: %v", err)
		}
	}
	t.Run("MemStore", func(t *testing.T) { run(t, memSetStore{NewMemStore()}) })
	t.Run("PGStore", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		run(t, pgSetStore{NewPGStore(pool)})
	})
}
