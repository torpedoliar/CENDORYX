package licenseserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// newRegistrationPayload builds a signed-shaped payload for a fresh Ed25519 identity.
func newRegistrationPayload(t *testing.T, rawCode string, now time.Time) RegistrationPayload {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return RegistrationPayload{
		RegistrationCode: rawCode,
		InstanceID:       newUUIDString(),
		PublicKey:        base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint:   identity.Fingerprint(pub),
		Name:             "MDM Cikarang",
		Platform:         "linux",
		ServerVersion:    "0.2.7",
		Timestamp:        now.Format(time.RFC3339),
	}
}

func TestPGStoreRegistrationCodeLifecycleAndIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	box := testBox(t)
	now := time.Now().UTC().Truncate(time.Second)

	authMgr, err := LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		t.Fatalf("LoadOrInitAuthority: %v", err)
	}
	authorityFP := authMgr.AuthorityFingerprint()
	if len(authorityFP) != 64 {
		t.Fatalf("AuthorityFingerprint len = %d, want 64", len(authorityFP))
	}

	passHash, _ := auth.HashPassword("pg-reg-operator-password-123")
	op, err := st.CreateOperator(ctx, OperatorCreate{
		Email: "reg-op@vendor.example", DisplayName: "Reg Op", Role: RoleOwner, PasswordHash: passHash,
	}, now)
	if err != nil {
		t.Fatalf("CreateOperator: %v", err)
	}
	custA, err := st.CreateCustomer(ctx, CustomerInput{Name: "Cust A"}, op.ID, op.Email, now)
	if err != nil {
		t.Fatalf("CreateCustomer A: %v", err)
	}
	custB, err := st.CreateCustomer(ctx, CustomerInput{Name: "Cust B"}, op.ID, op.Email, now)
	if err != nil {
		t.Fatalf("CreateCustomer B: %v", err)
	}

	raw1 := "CDX-REG-ABCDE-FGHIJ"
	if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: custA.ID, CodeHash: sha256HexString(raw1),
		Label: "Factory 1", ExpiresAt: now.Add(30 * time.Minute), CreatedBy: op.ID, ActorLabel: op.Email,
	}, now); err != nil {
		t.Fatalf("CreateRegistrationCode: %v", err)
	}

	payload := newRegistrationPayload(t, raw1, now)
	instID := payload.InstanceID
	inst, err := st.RedeemRegistrationCode(ctx, sha256HexString(raw1), payload, "10.1.2.3", now)
	if err != nil {
		t.Fatalf("RedeemRegistrationCode: %v", err)
	}
	if inst.ID != instID || inst.CustomerID != custA.ID {
		t.Fatalf("unexpected installation: %+v", inst)
	}
	if inst.LastRegistrationAt == nil || !inst.LastRegistrationAt.Equal(now) || inst.LastRegistrationStatus != "succeeded" {
		t.Fatalf("registration metadata not recorded: %+v", inst)
	}

	codes, err := st.ListRegistrationCodes(ctx)
	if err != nil || len(codes) != 1 {
		t.Fatalf("ListRegistrationCodes = %d, %v, want 1", len(codes), err)
	}
	if codes[0].CodeHash != sha256HexString(raw1) || strings.Contains(codes[0].CodeHash, raw1) {
		t.Fatalf("stored code material is not a hash of the one-time code: %+v", codes[0])
	}
	if codes[0].UsedAt == nil || codes[0].UsedByInstallationID != instID {
		t.Fatalf("code not marked used: %+v", codes[0])
	}

	// Reuse of same code must fail with ErrCodeUsed.
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(raw1), payload, "10.1.2.3", now.Add(time.Minute)); !errors.Is(err, ErrCodeUsed) {
		t.Fatalf("reuse code err = %v, want ErrCodeUsed", err)
	}

	// Re-registration for same customer + same key succeeds without duplicating server.
	raw2 := "CDX-REG-KLMNP-QRSTU"
	if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: custA.ID, CodeHash: sha256HexString(raw2),
		ExpiresAt: now.Add(30 * time.Minute), CreatedBy: op.ID, ActorLabel: op.Email,
	}, now); err != nil {
		t.Fatalf("CreateRegistrationCode 2: %v", err)
	}
	payload.RegistrationCode = raw2
	payload.ServerVersion = "0.2.8"
	instAgain, err := st.RedeemRegistrationCode(ctx, sha256HexString(raw2), payload, "10.1.2.4", now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("re-register same customer/key err = %v", err)
	}
	if instAgain.ID != instID || instAgain.ServerVersion != "0.2.8" {
		t.Fatalf("unexpected re-registered inst: %+v", instAgain)
	}
	allInsts, err := st.ListInstallations(ctx, now)
	if err != nil || len(allInsts) != 1 {
		t.Fatalf("ListInstallations count = %d, err = %v, want 1", len(allInsts), err)
	}

	// Cross-customer registration with same instance_id must fail with ErrCustomerMismatch.
	raw3 := "CDX-REG-VWXYZ-23456"
	if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: custB.ID, CodeHash: sha256HexString(raw3),
		ExpiresAt: now.Add(30 * time.Minute), CreatedBy: op.ID, ActorLabel: op.Email,
	}, now); err != nil {
		t.Fatalf("CreateRegistrationCode 3: %v", err)
	}
	payload.RegistrationCode = raw3
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(raw3), payload, "10.1.2.5", now.Add(3*time.Minute)); !errors.Is(err, ErrCustomerMismatch) {
		t.Fatalf("cross-customer register err = %v, want ErrCustomerMismatch", err)
	}

	// Same instance_id with different key material must fail with ErrInstallationKeyMismatch.
	raw4 := "CDX-REG-KEY00-98765"
	if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: custA.ID, CodeHash: sha256HexString(raw4),
		ExpiresAt: now.Add(30 * time.Minute), CreatedBy: op.ID, ActorLabel: op.Email,
	}, now); err != nil {
		t.Fatalf("CreateRegistrationCode 4: %v", err)
	}
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	keyMismatch := payload
	keyMismatch.RegistrationCode = raw4
	keyMismatch.PublicKey = base64.StdEncoding.EncodeToString(otherPub)
	keyMismatch.KeyFingerprint = identity.Fingerprint(otherPub)
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(raw4), keyMismatch, "10.1.2.6", now.Add(4*time.Minute)); !errors.Is(err, ErrInstallationKeyMismatch) {
		t.Fatalf("changed key err = %v, want ErrInstallationKeyMismatch", err)
	}

	// Expired and revoked codes are rejected atomically.
	raw5 := "CDX-REG-EXPRD-11111"
	if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: custA.ID, CodeHash: sha256HexString(raw5),
		ExpiresAt: now.Add(30 * time.Minute), CreatedBy: op.ID, ActorLabel: op.Email,
	}, now); err != nil {
		t.Fatalf("CreateRegistrationCode 5: %v", err)
	}
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(raw5), newRegistrationPayload(t, raw5, now.Add(31*time.Minute)), "10.1.2.7", now.Add(31*time.Minute)); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("expired code err = %v, want ErrCodeExpired", err)
	}

	raw6 := "CDX-REG-REVKD-22222"
	revokedCode, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: custA.ID, CodeHash: sha256HexString(raw6),
		ExpiresAt: now.Add(30 * time.Minute), CreatedBy: op.ID, ActorLabel: op.Email,
	}, now)
	if err != nil {
		t.Fatalf("CreateRegistrationCode 6: %v", err)
	}
	if _, err := st.RevokeRegistrationCode(ctx, revokedCode.ID, op.ID, op.Email, now); err != nil {
		t.Fatalf("RevokeRegistrationCode: %v", err)
	}
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(raw6), newRegistrationPayload(t, raw6, now), "10.1.2.8", now); !errors.Is(err, ErrCodeRevoked) {
		t.Fatalf("revoked code err = %v, want ErrCodeRevoked", err)
	}

	// Inactive customers cannot be issued codes.
	if _, err := st.UpdateCustomer(ctx, custB.ID, CustomerInput{Name: "Cust B", Active: new(bool)}, op.ID, op.Email, now); err != nil {
		t.Fatalf("UpdateCustomer: %v", err)
	}
	if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: custB.ID, CodeHash: sha256HexString("CDX-REG-INACT-33333"),
		ExpiresAt: now.Add(time.Hour), CreatedBy: op.ID, ActorLabel: op.Email,
	}, now); !errors.Is(err, ErrCustomerInactive) {
		t.Fatalf("inactive customer code err = %v, want ErrCustomerInactive", err)
	}

	// Audit trail is append-only and recorded for create/revoke/redeem.
	audit, err := st.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	wantAudit := map[string]bool{"registration_code.create": false, "registration_code.revoke": false, "installation.register": false}
	for _, e := range audit {
		if _, ok := wantAudit[e.Action]; ok {
			wantAudit[e.Action] = true
		}
	}
	for action, seen := range wantAudit {
		if !seen {
			t.Fatalf("audit action %q missing", action)
		}
	}
}

func TestConcurrentRegistrationCodeRedeem(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	box := testBox(t)
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := LoadOrInitAuthority(ctx, st, box, now); err != nil {
		t.Fatalf("LoadOrInitAuthority: %v", err)
	}
	passHash, _ := auth.HashPassword("pg-race-operator-password-123")
	op, err := st.CreateOperator(ctx, OperatorCreate{
		Email: "race-op@vendor.example", DisplayName: "Race Op", Role: RoleOwner, PasswordHash: passHash,
	}, now)
	if err != nil {
		t.Fatalf("CreateOperator: %v", err)
	}
	cust, err := st.CreateCustomer(ctx, CustomerInput{Name: "Race Cust"}, op.ID, op.Email, now)
	if err != nil {
		t.Fatalf("CreateCustomer: %v", err)
	}

	raw := "CDX-REG-RACE0-00001"
	if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: cust.ID, CodeHash: sha256HexString(raw),
		ExpiresAt: now.Add(30 * time.Minute), CreatedBy: op.ID, ActorLabel: op.Email,
	}, now); err != nil {
		t.Fatalf("CreateRegistrationCode: %v", err)
	}

	const n = 8
	payloads := make([]RegistrationPayload, n)
	for i := range payloads {
		payloads[i] = newRegistrationPayload(t, raw, now)
	}
	start := make(chan struct{})
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int, p RegistrationPayload) {
			defer wg.Done()
			<-start
			_, errs[i] = st.RedeemRegistrationCode(ctx, sha256HexString(raw), p, "10.9.9.9", now)
		}(i, payloads[i])
	}
	close(start)
	wg.Wait()

	success, used := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			success++
		case errors.Is(err, ErrCodeUsed):
			used++
		default:
			t.Fatalf("unexpected concurrent redeem error: %v", err)
		}
	}
	if success != 1 || used != n-1 {
		t.Fatalf("success=%d used=%d, want exactly one claim", success, used)
	}
	insts, err := st.ListInstallations(ctx, now)
	if err != nil || len(insts) != 1 {
		t.Fatalf("ListInstallations count = %d, err = %v, want 1", len(insts), err)
	}
}

func TestAuthorityFingerprintDeterministicAndRevocationAware(t *testing.T) {
	ctx := context.Background()
	mem := NewMemStore()
	box := testBox(t)
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

	authMgr, err := LoadOrInitAuthority(ctx, mem, box, now)
	if err != nil {
		t.Fatalf("LoadOrInitAuthority: %v", err)
	}
	fp1 := authMgr.AuthorityFingerprint()
	if len(fp1) != 64 {
		t.Fatalf("fingerprint len = %d, want 64", len(fp1))
	}
	if _, err := hex.DecodeString(fp1); err != nil || strings.ToLower(fp1) != fp1 {
		t.Fatalf("fingerprint is not lowercase hex: %q", fp1)
	}

	reloaded, err := LoadOrInitAuthority(ctx, mem, box, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("reload authority: %v", err)
	}
	if reloaded.AuthorityFingerprint() != fp1 {
		t.Fatalf("fingerprint changed across reload: %q != %q", reloaded.AuthorityFingerprint(), fp1)
	}

	// Canonical ordering: input order must not change the digest.
	keys := []AuthorityKeyInfo{
		{KeyID: "k2", PublicKey: "BBB", State: KeyStateActive},
		{KeyID: "k1", PublicKey: "AAA", State: KeyStateRetired},
		{KeyID: "k9", PublicKey: "CCC", State: KeyStateRevoked},
	}
	if AuthorityFingerprintFromKeys(keys) != AuthorityFingerprintFromKeys([]AuthorityKeyInfo{keys[2], keys[0], keys[1]}) {
		t.Fatal("AuthorityFingerprintFromKeys is order-dependent")
	}
	withoutRevoked := AuthorityFingerprintFromKeys(keys[:2])
	if withoutRevoked != AuthorityFingerprintFromKeys(keys) {
		t.Fatal("revoked keys must not contribute to the public fingerprint")
	}

	// Adding a staged key changes the fingerprint; revoking it restores the original digest.
	if _, err := authMgr.PrepareKey(ctx, "", now); err != nil {
		t.Fatalf("PrepareKey: %v", err)
	}
	if authMgr.AuthorityFingerprint() == fp1 {
		t.Fatal("fingerprint did not change after staging a new key")
	}
	if _, _, err := authMgr.RevokeKey(ctx, "k2", now); err != nil {
		t.Fatalf("RevokeKey: %v", err)
	}
	if got := authMgr.AuthorityFingerprint(); got != fp1 {
		t.Fatalf("fingerprint after revoke = %q, want original %q", got, fp1)
	}

	info := authMgr.TrustInfo()
	if info.AuthorityFingerprint != fp1 || info.ActiveKeyID != "k1" || len(info.Keys) != 1 || info.Keys[0].KeyID != "k1" {
		t.Fatalf("unexpected TrustInfo: %+v", info)
	}
	if strings.Contains(info.Keys[0].PublicKey, "PRIVATE") {
		t.Fatal("TrustInfo leaked private key material")
	}
}

func TestMemStoreRegistrationCodeLifecycle(t *testing.T) {
	ctx := context.Background()
	mem := NewMemStore()
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	op := Operator{ID: newUUIDString(), Email: "mem-op@vendor.example", Role: RoleOwner}
	cust, err := mem.CreateCustomer(ctx, CustomerInput{Name: "Mem Cust"}, op.ID, op.Email, now)
	if err != nil {
		t.Fatalf("CreateCustomer: %v", err)
	}

	raw := "CDX-REG-MEM00-44444"
	code, err := mem.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: cust.ID, CodeHash: sha256HexString(raw),
		ExpiresAt: now.Add(30 * time.Minute), CreatedBy: op.ID, ActorLabel: op.Email,
	}, now)
	if err != nil {
		t.Fatalf("CreateRegistrationCode: %v", err)
	}
	payload := newRegistrationPayload(t, raw, now)
	inst, err := mem.RedeemRegistrationCode(ctx, sha256HexString(raw), payload, "10.2.2.2", now)
	if err != nil {
		t.Fatalf("RedeemRegistrationCode: %v", err)
	}
	if inst.ID != payload.InstanceID || inst.CustomerID != cust.ID {
		t.Fatalf("unexpected installation: %+v", inst)
	}
	if _, err := mem.RedeemRegistrationCode(ctx, sha256HexString(raw), payload, "10.2.2.2", now.Add(time.Minute)); !errors.Is(err, ErrCodeUsed) {
		t.Fatalf("reuse err = %v, want ErrCodeUsed", err)
	}
	codes, err := mem.ListRegistrationCodes(ctx)
	if err != nil || len(codes) != 1 || codes[0].UsedAt == nil {
		t.Fatalf("ListRegistrationCodes = %+v, %v", codes, err)
	}
	if _, err := mem.RevokeRegistrationCode(ctx, code.ID, op.ID, op.Email, now); !errors.Is(err, ErrCodeUsed) {
		t.Fatalf("revoke used code err = %v, want ErrCodeUsed", err)
	}
}
