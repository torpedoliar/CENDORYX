package licenseserver

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// newPGSyntheticInstallation registers one customer + installation through the real store
// contract and returns a signing key so check-ins can be persisted on PostgreSQL.
func newPGSyntheticInstallation(t *testing.T, st *PGStore, now time.Time) (cust Customer, instID, fp string, priv ed25519.PrivateKey) {
	t.Helper()
	ctx := context.Background()
	cust, err := st.CreateCustomer(ctx, CustomerInput{Name: "PG Inventory Cust"}, "", "", now)
	if err != nil {
		t.Fatalf("CreateCustomer: %v", err)
	}
	raw := "CDX-REG-PGINV-" + newUUIDString()[:6]
	if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{
		CustomerID: cust.ID, CodeHash: sha256HexString(raw), ExpiresAt: now.Add(time.Hour),
	}, now); err != nil {
		t.Fatalf("CreateRegistrationCode: %v", err)
	}
	pub, priv, fp := newInstKeys(t)
	instID = newUUIDString()
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(raw), RegistrationPayload{
		InstanceID: instID, PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
	}, "10.10.0.1", now); err != nil {
		t.Fatalf("RedeemRegistrationCode: %v", err)
	}
	return cust, instID, fp, priv
}

// TestPGStoreCheckInMetadataAndDiff proves the Phase 2 inventory contract on PostgreSQL:
// snapshots persist, changes produce one diff row scoped to the customer, repeats do not
// flood the trail, and a legacy check-in without health erases nothing.
func TestPGStoreCheckInMetadataAndDiff(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Now().UTC().Truncate(time.Second)
	cust, instID, fp, _ := newPGSyntheticInstallation(t, st, now)

	first := validHealth()
	inst, err := st.RecordCheckIn(ctx, CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, ServerVersion: "0.2.7", SeatsUsed: 5,
		Timestamp: now.Format(time.RFC3339), Health: &first,
	}, "10.10.0.2", now)
	if err != nil {
		t.Fatalf("first check-in: %v", err)
	}
	if inst.LastHealth == nil || inst.LastHealth.LastBackupStatus != "succeeded" {
		t.Fatalf("LastHealth = %+v", inst.LastHealth)
	}
	if inst.CurrentSnapshot.SeatsUsed != 5 || inst.ConnectionState != "connected" {
		t.Fatalf("installation = %+v", inst)
	}
	if acts, err := st.ListInstallationActivity(ctx, instID, cust.ID, 10); err != nil || len(acts) != 0 {
		t.Fatalf("first check-in activity = %d, %v", len(acts), err)
	}

	second := first
	second.LastBackupStatus = "failed"
	later := now.Add(2 * time.Minute)
	inst, err = st.RecordCheckIn(ctx, CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, ServerVersion: "0.2.8", SeatsUsed: 9,
		Timestamp: later.Format(time.RFC3339), Health: &second,
	}, "10.10.0.3", later)
	if err != nil {
		t.Fatalf("second check-in: %v", err)
	}
	if inst.PreviousSnapshot.SeatsUsed != 5 || inst.PreviousSnapshot.LastBackupStatus != "succeeded" {
		t.Fatalf("PreviousSnapshot = %+v", inst.PreviousSnapshot)
	}
	if inst.CurrentSnapshot.SeatsUsed != 9 || inst.CurrentSnapshot.LastBackupStatus != "failed" {
		t.Fatalf("CurrentSnapshot = %+v", inst.CurrentSnapshot)
	}
	acts, err := st.ListInstallationActivity(ctx, instID, cust.ID, 10)
	if err != nil || len(acts) != 1 {
		t.Fatalf("activity = %d, %v, want 1", len(acts), err)
	}
	if acts[0].Kind != "checkin_diff" || acts[0].CustomerID != cust.ID || acts[0].InstallationID != instID {
		t.Fatalf("activity row = %+v", acts[0])
	}
	var oldState, newState InstallationSnapshot
	if err := json.Unmarshal(acts[0].OldState, &oldState); err != nil || oldState.SeatsUsed != 5 {
		t.Fatalf("old_state = %s, %v", acts[0].OldState, err)
	}
	if err := json.Unmarshal(acts[0].NewState, &newState); err != nil || newState.SeatsUsed != 9 {
		t.Fatalf("new_state = %s, %v", acts[0].NewState, err)
	}
	// No backup file name or path may reach the stored snapshot or the activity trail.
	for _, raw := range []string{string(acts[0].OldState), string(acts[0].NewState)} {
		for _, forbidden := range []string{"last_backup_file", "nightly.dump", ".dump", "/backups/"} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("activity leaked %q: %s", forbidden, raw)
			}
		}
	}

	// Repeat with identical data: no second activity row.
	if _, err := st.RecordCheckIn(ctx, CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, ServerVersion: "0.2.8", SeatsUsed: 9,
		Timestamp: later.Add(time.Minute).Format(time.RFC3339), Health: &second,
	}, "10.10.0.3", later.Add(time.Minute)); err != nil {
		t.Fatalf("repeat check-in: %v", err)
	}
	if acts, err := st.ListInstallationActivity(ctx, instID, cust.ID, 10); err != nil || len(acts) != 1 {
		t.Fatalf("repeat check-in activity = %d, %v", len(acts), err)
	}

	// Legacy check-in without health keeps health + snapshots.
	legacyAt := later.Add(2 * time.Minute)
	inst, err = st.RecordCheckIn(ctx, CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, ServerVersion: "0.2.8", SeatsUsed: 9,
		Timestamp: legacyAt.Format(time.RFC3339),
	}, "10.10.0.3", legacyAt)
	if err != nil {
		t.Fatalf("legacy check-in: %v", err)
	}
	if inst.LastHealth == nil || inst.LastHealth.LastBackupStatus != "failed" || inst.LastHealth.LastBackupSHA256 != second.LastBackupSHA256 {
		t.Fatalf("legacy check-in erased LastHealth: %+v", inst.LastHealth)
	}
	if inst.PreviousSnapshot.SeatsUsed != 5 || inst.CurrentSnapshot.SeatsUsed != 9 {
		t.Fatalf("legacy check-in erased snapshots: %+v / %+v", inst.PreviousSnapshot, inst.CurrentSnapshot)
	}

	// Customer-scoped reads never leak across customers.
	other, err := st.CreateCustomer(ctx, CustomerInput{Name: "PG Other Cust"}, "", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if otherInsts, err := st.ListCustomerInstallations(ctx, other.ID, later); err != nil || len(otherInsts) != 0 {
		t.Fatalf("cross-customer leak: %+v, %v", otherInsts, err)
	}
	mine, err := st.ListCustomerInstallations(ctx, cust.ID, later.Add(27*time.Hour))
	if err != nil || len(mine) != 1 || mine[0].ID != instID {
		t.Fatalf("ListCustomerInstallations = %+v, %v", mine, err)
	}
	if mine[0].ConnectionState != "disconnected" {
		t.Fatalf("connection state = %q, want disconnected", mine[0].ConnectionState)
	}
}

// TestPGStoreCheckInLegacyStillWorks pins N-1 compatibility: a check-in shaped exactly like the
// previous binary's payload (no health) succeeds against the current schema.
func TestPGStoreCheckInLegacyStillWorks(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Now().UTC().Truncate(time.Second)
	_, instID, fp, _ := newPGSyntheticInstallation(t, st, now)

	inst, err := st.RecordCheckIn(ctx, CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, DeviceCount: 3, SeatsUsed: 3,
		Timestamp: now.Format(time.RFC3339),
	}, "10.10.1.1", now)
	if err != nil {
		t.Fatalf("legacy check-in: %v", err)
	}
	if inst.LastCheckinAt == nil || inst.ConnectionState != "connected" {
		t.Fatalf("legacy check-in not recorded: %+v", inst)
	}
	if inst.LastHealth != nil || !snapshotIsZero(inst.CurrentSnapshot) {
		t.Fatalf("legacy check-in invented inventory: %+v / %+v", inst.LastHealth, inst.CurrentSnapshot)
	}
	if insts, err := st.ListInstallations(ctx, now); err != nil || len(insts) != 1 {
		t.Fatalf("ListInstallations = %d, %v", len(insts), err)
	}
}
