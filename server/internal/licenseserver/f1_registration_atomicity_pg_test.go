package licenseserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// newRegistrationKey returns a synthetic Ed25519 public key and its canonical fingerprint.
func newRegistrationKey(t *testing.T) (string, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return base64.StdEncoding.EncodeToString(pub), identity.Fingerprint(pub)
}

// createTestRegistrationCode persists a synthetic code and returns its record.
func createTestRegistrationCode(t *testing.T, st *PGStore, customerID, raw string, now time.Time) RegistrationCode {
	t.Helper()
	rc, err := st.CreateRegistrationCode(context.Background(), RegistrationCodeCreate{
		CustomerID: customerID, CodeHash: sha256HexString(raw),
		ExpiresAt: now.Add(30 * time.Minute),
	}, now)
	if err != nil {
		t.Fatalf("CreateRegistrationCode %s: %v", raw, err)
	}
	return rc
}

func testRegistrationPayload(raw, instID, pub, fp string, now time.Time) RegistrationPayload {
	return RegistrationPayload{
		RegistrationCode: raw,
		InstanceID:       instID,
		PublicKey:        pub,
		KeyFingerprint:   fp,
		Name:             "MDM " + raw,
		Platform:         "linux",
		ServerVersion:    "0.2.7",
		Timestamp:        now.Format(time.RFC3339),
	}
}

// codeUsage reads every registration code and returns id -> used_at presence.
func codeUsage(t *testing.T, st *PGStore) map[string]bool {
	t.Helper()
	codes, err := st.ListRegistrationCodes(context.Background())
	if err != nil {
		t.Fatalf("ListRegistrationCodes: %v", err)
	}
	out := make(map[string]bool, len(codes))
	for _, rc := range codes {
		out[rc.ID] = rc.UsedAt != nil
	}
	return out
}

// redeemConcurrently starts n redeem calls together and returns their errors.
func redeemConcurrently(n int, redeem func(i int) error) []error {
	start := make(chan struct{})
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = redeem(i)
		}(i)
	}
	close(start)
	wg.Wait()
	return errs
}

// TestPGStoreRegistrationConcurrentFirstWriteIsAtomic is the reviewer/QA regression: a
// first registration has no row to lock, so the write must rely on PostgreSQL's conflict
// primitive. Concurrent codes from two customers must yield exactly one owning customer,
// every loser must receive ErrCustomerMismatch (never a raw duplicate error), and no losing
// code may be consumed.
func TestPGStoreRegistrationConcurrentFirstWriteIsAtomic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Now().UTC().Truncate(time.Second)

	custA, err := st.CreateCustomer(ctx, CustomerInput{Name: "Atomic A"}, "", "", now)
	if err != nil {
		t.Fatalf("CreateCustomer A: %v", err)
	}
	custB, err := st.CreateCustomer(ctx, CustomerInput{Name: "Atomic B"}, "", "", now)
	if err != nil {
		t.Fatalf("CreateCustomer B: %v", err)
	}

	pub, fp := newRegistrationKey(t)
	instID := newUUIDString()

	const n = 12
	type codeRef struct {
		id         string
		raw        string
		customerID string
	}
	refs := make([]codeRef, n)
	for i := 0; i < n; i++ {
		raw := fmt.Sprintf("CDX-REG-ATOM%d-%05d", i%2, i)
		customerID := custA.ID
		if i%2 == 1 {
			customerID = custB.ID
		}
		rc := createTestRegistrationCode(t, st, customerID, raw, now)
		refs[i] = codeRef{id: rc.ID, raw: raw, customerID: customerID}
	}

	payloads := make([]RegistrationPayload, n)
	for i, ref := range refs {
		payloads[i] = testRegistrationPayload(ref.raw, instID, pub, fp, now)
	}
	errs := redeemConcurrently(n, func(i int) error {
		_, err := st.RedeemRegistrationCode(ctx, sha256HexString(payloads[i].RegistrationCode), payloads[i], "10.7.0.1", now)
		return err
	})

	successes := 0
	winnerCustomerID := ""
	for i, err := range errs {
		switch {
		case err == nil:
			successes++
			winnerCustomerID = refs[i].customerID
		case errors.Is(err, ErrCustomerMismatch):
			// Expected domain rejection for the losing customer.
		default:
			t.Fatalf("redeem %d returned %v, want nil or ErrCustomerMismatch", i, err)
		}
	}
	if successes != n/2 || winnerCustomerID == "" {
		t.Fatalf("successes = %d (winner %q), want all %d codes of one customer", successes, winnerCustomerID, n/2)
	}

	insts, err := st.ListInstallations(ctx, now)
	if err != nil || len(insts) != 1 {
		t.Fatalf("ListInstallations = %d, err = %v, want exactly 1", len(insts), err)
	}
	if insts[0].ID != instID || insts[0].CustomerID != winnerCustomerID {
		t.Fatalf("installation = %+v, want owner %s", insts[0], winnerCustomerID)
	}
	if insts[0].LastRegistrationStatus != "succeeded" || insts[0].LastRegistrationAt == nil {
		t.Fatalf("registration metadata missing: %+v", insts[0])
	}

	usage := codeUsage(t, st)
	for _, ref := range refs {
		wantUsed := ref.customerID == winnerCustomerID
		if usage[ref.id] != wantUsed {
			t.Fatalf("code %s used = %v, want %v (customer %s, winner %s)", ref.raw, usage[ref.id], wantUsed, ref.customerID, winnerCustomerID)
		}
	}

	// A rejected code stays redeemable for its own (losing) customer and fails the same way.
	loserIdx := 0
	for i, ref := range refs {
		if ref.customerID != winnerCustomerID {
			loserIdx = i
			break
		}
	}
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(refs[loserIdx].raw), payloads[loserIdx], "10.7.0.2", now.Add(time.Minute)); !errors.Is(err, ErrCustomerMismatch) {
		t.Fatalf("replay of rejected code err = %v, want ErrCustomerMismatch", err)
	}
	if codeUsage(t, st)[refs[loserIdx].id] {
		t.Fatal("rejected code was consumed by a later rejected attempt")
	}
}

// TestPGStoreRegistrationConcurrentKeyMismatchIsAtomic covers the same first-write race for
// two key pairs of one customer: one key owns the identity, the other is rejected with
// ErrInstallationKeyMismatch and its codes stay unused.
func TestPGStoreRegistrationConcurrentKeyMismatchIsAtomic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Now().UTC().Truncate(time.Second)

	cust, err := st.CreateCustomer(ctx, CustomerInput{Name: "Key Race"}, "", "", now)
	if err != nil {
		t.Fatalf("CreateCustomer: %v", err)
	}

	pub1, fp1 := newRegistrationKey(t)
	pub2, fp2 := newRegistrationKey(t)
	instID := newUUIDString()

	const n = 8
	raws := make([]string, n)
	ids := make([]string, n)
	for i := 0; i < n; i++ {
		raws[i] = fmt.Sprintf("CDX-REG-KEYR%d-%05d", i%2, i)
		ids[i] = createTestRegistrationCode(t, st, cust.ID, raws[i], now).ID
	}

	errs := redeemConcurrently(n, func(i int) error {
		pub, fp := pub1, fp1
		if i%2 == 1 {
			pub, fp = pub2, fp2
		}
		p := testRegistrationPayload(raws[i], instID, pub, fp, now)
		_, err := st.RedeemRegistrationCode(ctx, sha256HexString(raws[i]), p, "10.8.0.1", now)
		return err
	})

	winnerParity := -1
	for i, err := range errs {
		switch {
		case err == nil:
			if winnerParity >= 0 && winnerParity != i%2 {
				t.Fatalf("both key pairs succeeded (indexes %d and %d)", i, winnerParity)
			}
			winnerParity = i % 2
		case errors.Is(err, ErrInstallationKeyMismatch):
			// Expected domain rejection for the losing key material.
		default:
			t.Fatalf("redeem %d returned %v, want nil or ErrInstallationKeyMismatch", i, err)
		}
	}
	if winnerParity < 0 {
		t.Fatal("no key pair succeeded")
	}

	insts, err := st.ListInstallations(ctx, now)
	if err != nil || len(insts) != 1 {
		t.Fatalf("ListInstallations = %d, err = %v, want exactly 1", len(insts), err)
	}
	wantFP := fp1
	if winnerParity == 1 {
		wantFP = fp2
	}
	if insts[0].KeyFingerprint != wantFP {
		t.Fatalf("installation fingerprint = %s, want winner %s", insts[0].KeyFingerprint, wantFP)
	}

	usage := codeUsage(t, st)
	for i, id := range ids {
		wantUsed := i%2 == winnerParity
		if usage[id] != wantUsed {
			t.Fatalf("code %s used = %v, want %v", raws[i], usage[id], wantUsed)
		}
	}
}

// TestPGStoreRejectedRegistrationDoesNotConsumeCode pins the sequential contract: a
// cross-customer or changed-key rejection must leave the code unused so the legitimate
// owner can still redeem it.
func TestPGStoreRejectedRegistrationDoesNotConsumeCode(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Now().UTC().Truncate(time.Second)

	custA, err := st.CreateCustomer(ctx, CustomerInput{Name: "Owner A"}, "", "", now)
	if err != nil {
		t.Fatalf("CreateCustomer A: %v", err)
	}
	custB, err := st.CreateCustomer(ctx, CustomerInput{Name: "Other B"}, "", "", now)
	if err != nil {
		t.Fatalf("CreateCustomer B: %v", err)
	}

	pub1, fp1 := newRegistrationKey(t)
	pub2, fp2 := newRegistrationKey(t)
	instID := newUUIDString()

	initial := createTestRegistrationCode(t, st, custA.ID, "CDX-REG-SEQ00-00001", now)
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString("CDX-REG-SEQ00-00001"), testRegistrationPayload("CDX-REG-SEQ00-00001", instID, pub1, fp1, now), "10.9.0.1", now); err != nil {
		t.Fatalf("initial redeem: %v", err)
	}
	if usage := codeUsage(t, st); !usage[initial.ID] {
		t.Fatal("initial code should be used")
	}

	// Cross-customer rejection: the other customer's code must survive.
	crossRaw := "CDX-REG-SEQ00-00002"
	cross := createTestRegistrationCode(t, st, custB.ID, crossRaw, now)
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(crossRaw), testRegistrationPayload(crossRaw, instID, pub1, fp1, now), "10.9.0.2", now); !errors.Is(err, ErrCustomerMismatch) {
		t.Fatalf("cross-customer err = %v, want ErrCustomerMismatch", err)
	}
	if codeUsage(t, st)[cross.ID] {
		t.Fatal("cross-customer rejection consumed the code")
	}

	// Changed-key rejection: the code must survive for the real key holder.
	keyRaw := "CDX-REG-SEQ00-00003"
	keyCode := createTestRegistrationCode(t, st, custA.ID, keyRaw, now)
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(keyRaw), testRegistrationPayload(keyRaw, instID, pub2, fp2, now), "10.9.0.3", now); !errors.Is(err, ErrInstallationKeyMismatch) {
		t.Fatalf("changed-key err = %v, want ErrInstallationKeyMismatch", err)
	}
	if codeUsage(t, st)[keyCode.ID] {
		t.Fatal("changed-key rejection consumed the code")
	}

	// The rejected-for-wrong-key code still works for the registered key.
	inst, err := st.RedeemRegistrationCode(ctx, sha256HexString(keyRaw), testRegistrationPayload(keyRaw, instID, pub1, fp1, now), "10.9.0.4", now)
	if err != nil {
		t.Fatalf("legitimate redeem of previously rejected code: %v", err)
	}
	if inst.ID != instID || inst.CustomerID != custA.ID {
		t.Fatalf("unexpected installation: %+v", inst)
	}
	if !codeUsage(t, st)[keyCode.ID] {
		t.Fatal("legitimate redeem did not consume the code")
	}
	if insts, err := st.ListInstallations(ctx, now); err != nil || len(insts) != 1 {
		t.Fatalf("ListInstallations = %d, err = %v, want 1", len(insts), err)
	}

	// The losing customer's code is still redeemable for its own fresh identity, proving the
	// earlier rejection did not burn it.
	freshID := newUUIDString()
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(crossRaw), testRegistrationPayload(crossRaw, freshID, pub1, fp1, now), "10.9.0.5", now); err != nil {
		t.Fatalf("cross-customer code should still redeem for a fresh identity: %v", err)
	}
}
