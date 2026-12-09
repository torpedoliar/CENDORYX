package licenseserver

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func TestPGStoreA5ParitySuite(t *testing.T) {
	t.Run("CheckInTrustCapsHeaderN1Compatible", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		runCheckInTrustCapsParity(t, NewPGStore(pool))
	})
	t.Run("ReadinessRejectsVersionOnlyWithoutKeyCap", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		runReadinessRejectsVersionOnlyParity(t, NewPGStore(pool))
	})
	t.Run("ActivateBlocksOfflineAndN1UnlessForcedWithReason", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		runActivateBlocksOfflineAndN1Parity(t, NewPGStore(pool))
	})
	t.Run("TwoStageRotationRollbackAndIrreversibleRevoke", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		runTwoStageRotationRollbackAndRevokeParity(t, NewPGStore(pool))
	})
	t.Run("RecoveryPackPreservesKeyStates", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		runRecoveryPackPreservesKeyStatesParity(t, NewPGStore(pool))
	})
	t.Run("RotateStepUpAndReadinessGate", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		runRotateStepUpAndReadinessParity(t, NewPGStore(pool))
	})
	t.Run("RetiredKeysClearPlaintextPrivAndStillUnseal", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		runRetiredKeysClearPrivParity(t, NewPGStore(pool))
	})
	t.Run("Migration0010IdempotentAndSyncsActiveFlag", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		st := NewPGStore(pool)
		h := newTestHarnessWithStore(t, st)

		if _, err := h.authority.PrepareKey(ctx, "0.3.0", h.now); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := h.authority.ActivateKey(ctx, "k2", h.now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := h.authority.RevokeKey(ctx, "k1", h.now.Add(2*time.Minute)); err != nil {
			t.Fatal(err)
		}
		// Re-applying 0010_authority_rotation_states.sql must be idempotent and preserve states.
		sqlBytes, err := os.ReadFile(filepath.Join("..", "..", "migrations-central", "0010_authority_rotation_states.sql"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(sqlBytes)); err != nil {
			t.Fatalf("re-apply 0010 migration: %v", err)
		}
		keys, err := st.ListAuthorityKeys(ctx)
		if err != nil {
			t.Fatal(err)
		}
		byID := map[string]AuthorityKeyRecord{}
		for _, k := range keys {
			byID[k.KeyID] = k
		}
		if byID["k1"].State != KeyStateRevoked || byID["k1"].Active {
			t.Fatalf("k1 after idempotent 0010 = %+v", byID["k1"])
		}
		if byID["k2"].State != KeyStateActive || !byID["k2"].Active {
			t.Fatalf("k2 after idempotent 0010 = %+v", byID["k2"])
		}
	})
}
