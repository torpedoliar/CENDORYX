package licenseserver

import (
	"context"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// TestPGStoreActivityIsCustomerBound proves on real PostgreSQL that the activity read carries
// the customer predicate inside SQL: the right pair returns rows, a crossed pair returns none.
func TestPGStoreActivityIsCustomerBound(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Now().UTC().Truncate(time.Second)
	custA, instA, fpA, _ := newPGSyntheticInstallation(t, st, now)

	first := validHealth()
	if _, err := st.RecordCheckIn(ctx, CheckInPayload{
		InstanceID: instA, KeyFingerprint: fpA, ServerVersion: "0.2.7", SeatsUsed: 5,
		Timestamp: now.Format(time.RFC3339), Health: &first,
	}, "10.10.0.2", now); err != nil {
		t.Fatalf("first check-in: %v", err)
	}
	second := first
	second.LastBackupStatus = "failed"
	later := now.Add(time.Minute)
	if _, err := st.RecordCheckIn(ctx, CheckInPayload{
		InstanceID: instA, KeyFingerprint: fpA, ServerVersion: "0.2.8", SeatsUsed: 9,
		Timestamp: later.Format(time.RFC3339), Health: &second,
	}, "10.10.0.3", later); err != nil {
		t.Fatalf("second check-in: %v", err)
	}

	rows, err := st.ListInstallationActivity(ctx, instA, custA.ID, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("matching pair activity = %d, %v, want 1", len(rows), err)
	}
	if rows[0].CustomerID != custA.ID || rows[0].InstallationID != instA {
		t.Fatalf("activity scoping = %+v", rows[0])
	}

	other, err := st.CreateCustomer(ctx, CustomerInput{Name: "Cross Customer"}, "", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := st.ListInstallationActivity(ctx, instA, other.ID, 10); err != nil || len(rows) != 0 {
		t.Fatalf("crossed pair activity = %d, %v, want 0", len(rows), err)
	}
}

// TestPGStoreCustomerDrilldownIsolation reads through ListCustomerInstallations on PostgreSQL:
// each customer sees only its own rows, even when both have activity.
func TestPGStoreCustomerDrilldownIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Now().UTC().Truncate(time.Second)
	custA, instA, fpA, _ := newPGSyntheticInstallation(t, st, now)
	custB, instB, fpB, _ := newPGSyntheticInstallation(t, st, now)

	health := validHealth()
	for _, spec := range []struct{ inst, fp string }{{instA, fpA}, {instB, fpB}} {
		if _, err := st.RecordCheckIn(ctx, CheckInPayload{
			InstanceID: spec.inst, KeyFingerprint: spec.fp, ServerVersion: "0.2.7", SeatsUsed: 3,
			Timestamp: now.Format(time.RFC3339), Health: &health,
		}, "10.10.1.1", now); err != nil {
			t.Fatalf("check-in %s: %v", spec.inst, err)
		}
	}

	aInsts, err := st.ListCustomerInstallations(ctx, custA.ID, now)
	if err != nil || len(aInsts) != 1 || aInsts[0].ID != instA {
		t.Fatalf("customer A = %+v, %v", aInsts, err)
	}
	bInsts, err := st.ListCustomerInstallations(ctx, custB.ID, now)
	if err != nil || len(bInsts) != 1 || bInsts[0].ID != instB {
		t.Fatalf("customer B = %+v, %v", bInsts, err)
	}
	if aInsts[0].ConnectionState != "connected" || bInsts[0].ConnectionState != "connected" {
		t.Fatalf("connection states = %q / %q", aInsts[0].ConnectionState, bInsts[0].ConnectionState)
	}
}
