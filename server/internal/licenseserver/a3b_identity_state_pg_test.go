package licenseserver

import (
	"context"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func TestPGStoreA3bParitySuite(t *testing.T) {
	t.Run("RedeemRejectsWrongCustomerAndKeyMismatch", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		st := NewPGStore(pool)
		h := newTestHarnessWithStore(t, st)
		runStoreParityRedeemRejectsWrongCustomerAndKeyMismatch(t, st, h)
	})
	t.Run("ConcurrentRedeemSameCodeAndInstance", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		st := NewPGStore(pool)
		h := newTestHarnessWithStore(t, st)
		runStoreParityConcurrentRedeem(t, st, h)
	})
	t.Run("UnauthenticatedCheckInDoesNotMutateOrAudit", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		st := NewPGStore(pool)
		h := newTestHarnessWithStore(t, st)
		runStoreParityUnauthenticatedCheckInAndCoalesce(t, st, h)
	})
	t.Run("AuthoritativeLicenseStateAfterRevokeAndCheckIn", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		st := NewPGStore(pool)
		h := newTestHarnessWithStore(t, st)
		runStoreParityAuthoritativeLicenseState(t, st, h)
	})
	t.Run("InactiveCustomerAndExplicitRekeyFlow", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		st := NewPGStore(pool)
		h := newTestHarnessWithStore(t, st)
		runStoreParityInactiveCustomerAndRekey(t, st, h)
	})
	t.Run("RekeyStepUpOrderAndSecretFreeAudit", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		st := NewPGStore(pool)
		h := newTestHarnessWithStore(t, st)
		runStoreParityRekeyStepUpOrderAndSecretFreeAudit(t, st, h)
	})
	t.Run("IssueLicenseTransactionalKeyBinding", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		st := NewPGStore(pool)
		h := newTestHarnessWithStore(t, st)
		runStoreParityIssueLicenseTransactionalKeyBinding(t, st, h)
	})
	t.Run("PostRekeyIssuanceAndCheckInFlow", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, pool := testpg.CentralDB(t, ctx, true)
		st := NewPGStore(pool)
		h := newTestHarnessWithStore(t, st)
		runStoreParityPostRekeyIssuanceAndCheckInFlow(t, st, h)
	})
}
