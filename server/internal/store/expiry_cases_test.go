package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Expiry: queued and sent commands past expires_at become expired; nothing else moves, the
// limit is respected and one real transition writes exactly one audit row (ADR 0036).
func TestExpireCommands(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	f := openExpiryFixture(t, ctx)
	e := &expiryTools{f: f, ctx: ctx, tenant: f.tenants[0], device: f.devices[0], now: time.Now().UTC()}
	other := &expiryTools{f: f, ctx: ctx, tenant: f.tenants[1], device: f.devices[1], now: e.now}

	t.Run("queued and sent expire, finished and cancelled do not", func(t *testing.T) {
		sent := e.dispatch(e.tenant, e.device)
		if _, err := f.app.ClaimCommands(ctx, e.tenant, e.device, 10, e.now); err != nil {
			t.Fatalf("claim: %v", err)
		}
		succeeded := e.dispatch(e.tenant, e.device)
		if _, err := f.app.ClaimCommands(ctx, e.tenant, e.device, 10, e.now); err != nil {
			t.Fatalf("claim: %v", err)
		}
		if _, err := f.app.AcknowledgeCommand(ctx, e.tenant, e.device, succeeded.ID, "succeeded", "", e.now); err != nil {
			t.Fatalf("ack: %v", err)
		}
		cancelled := e.dispatch(e.tenant, e.device)
		if _, err := f.app.CancelCommand(ctx, e.tenant, cancelled.ID, f.actor, e.now); err != nil {
			t.Fatalf("cancel: %v", err)
		}
		queued := e.dispatch(e.tenant, e.device)
		notDue := e.dispatch(e.tenant, e.device)
		for _, id := range []string{sent.ID, succeeded.ID, cancelled.ID, queued.ID} {
			e.backdate(id)
		}

		before, auditBefore := e.summary(e.tenant), e.auditRows()
		n, err := f.app.ExpireCommands(ctx, e.tenant, time.Now().UTC(), 100)
		if err != nil {
			t.Fatalf("expire: %v (a missing SELECT/UPDATE grant fails here)", err)
		}
		if n != 2 {
			t.Fatalf("expired %d commands, want 2", n)
		}
		for _, id := range []string{sent.ID, queued.ID} {
			if st := e.state(id); st.status != "expired" || st.finishedAt == nil || st.cancelledAt != nil {
				t.Fatalf("%s = %+v, want expired with finished_at and no cancelled_at", id, st)
			}
		}
		if st := e.state(succeeded.ID); st.status != "succeeded" || st.finishedAt == nil {
			t.Fatalf("succeeded = %+v, must be untouched", st)
		}
		if st := e.state(cancelled.ID); st.status != "cancelled" || st.cancelledAt == nil {
			t.Fatalf("cancelled = %+v, must be untouched", st)
		}
		if st := e.state(notDue.ID); st.status != "queued" || st.finishedAt != nil {
			t.Fatalf("not-yet-due = %+v, must stay queued", st)
		}
		if got := e.auditRows() - auditBefore; got != 1 {
			t.Fatalf("audit rows from the sweep = %d, want exactly 1", got)
		}
		after := e.summary(e.tenant)
		if after.Expired-before.Expired != 2 || after.Queued != before.Queued-1 || after.Sent != before.Sent-1 {
			t.Fatalf("summary moved the wrong way: before=%+v after=%+v", before, after)
		}
		if after.Total != before.Total {
			t.Fatalf("total changed from %d to %d: expiry neither creates nor deletes rows", before.Total, after.Total)
		}
		if n, err := f.app.ExpireCommands(ctx, e.tenant, time.Now().UTC(), 100); err != nil || n != 0 {
			t.Fatalf("second sweep = %d, %v; want 0, nil", n, err)
		}
		if got := e.auditRows() - auditBefore; got != 1 {
			t.Fatalf("an empty sweep wrote an audit row (%d so far)", got)
		}
	})

	t.Run("the limit bounds one call", func(t *testing.T) {
		for i := 0; i < 3; i++ {
			cmd := e.dispatch(e.tenant, e.device)
			e.backdate(cmd.ID)
		}
		if n, err := f.app.ExpireCommands(ctx, e.tenant, time.Now().UTC(), 2); err != nil || n != 2 {
			t.Fatalf("first call = %d, %v; want 2", n, err)
		}
		if n, err := f.app.ExpireCommands(ctx, e.tenant, time.Now().UTC(), 2); err != nil || n != 1 {
			t.Fatalf("second call = %d, %v; want 1", n, err)
		}
		if n, err := f.app.ExpireCommands(ctx, e.tenant, time.Now().UTC(), 2); err != nil || n != 0 {
			t.Fatalf("third call = %d, %v; want 0", n, err)
		}
	})

	t.Run("another tenant is untouched", func(t *testing.T) {
		foreign := other.dispatch(other.tenant, other.device)
		other.backdate(foreign.ID)
		if n, err := f.app.ExpireCommands(ctx, e.tenant, time.Now().UTC(), 100); err != nil || n != 0 {
			t.Fatalf("tenant A expired %d rows, %v; want none", n, err)
		}
		if st := other.state(foreign.ID); st.status != "queued" {
			t.Fatalf("tenant B command = %q before its own sweep", st.status)
		}
		if n, err := f.app.ExpireCommands(ctx, other.tenant, time.Now().UTC(), 100); err != nil || n != 1 {
			t.Fatalf("tenant B sweep = %d, %v; want 1", n, err)
		}
		if st := other.state(foreign.ID); st.status != "expired" || st.finishedAt == nil {
			t.Fatalf("tenant B command = %+v after its own sweep", st)
		}
	})

	t.Run("bad input", func(t *testing.T) {
		if n, err := f.app.ExpireCommands(ctx, "short", time.Now().UTC(), 10); !errors.Is(err, ErrInvalidTenant) || n != 0 {
			t.Fatalf("invalid tenant = %d, %v; want ErrInvalidTenant", n, err)
		}
		cmd := other.dispatch(other.tenant, other.device)
		other.backdate(cmd.ID)
		if n, err := f.app.ExpireCommands(ctx, other.tenant, time.Now().UTC(), 0); err != nil || n != 1 {
			t.Fatalf("limit 0 = %d, %v; want the default batch size to expire the one due row", n, err)
		}
	})
}

// The summary the dashboard reads: one count per status, exact for a throwaway tenant, and
// never leaking another tenant's rows (ADR 0036).
func TestCommandSummaryCountsPerStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	f := openExpiryFixture(t, ctx)
	e := &expiryTools{f: f, ctx: ctx, tenant: f.tenants[0], device: f.devices[0], now: time.Now().UTC()}
	claimAndAck := func(id, result, reason string) {
		t.Helper()
		if _, err := f.app.ClaimCommands(ctx, e.tenant, e.device, 10, e.now); err != nil {
			t.Fatalf("claim: %v", err)
		}
		if _, err := f.app.AcknowledgeCommand(ctx, e.tenant, e.device, id, result, reason, e.now); err != nil {
			t.Fatalf("ack %s: %v", result, err)
		}
	}
	claimAndAck(e.dispatch(e.tenant, e.device).ID, "succeeded", "")
	claimAndAck(e.dispatch(e.tenant, e.device).ID, "failed", "device offline")
	sent := e.dispatch(e.tenant, e.device)
	if _, err := f.app.ClaimCommands(ctx, e.tenant, e.device, 10, e.now); err != nil {
		t.Fatalf("claim: %v", err)
	}
	_ = sent
	cancelled := e.dispatch(e.tenant, e.device)
	if _, err := f.app.CancelCommand(ctx, e.tenant, cancelled.ID, f.actor, e.now); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	expired := e.dispatch(e.tenant, e.device)
	e.backdate(expired.ID)
	queued := e.dispatch(e.tenant, e.device) // not due: stays queued
	_ = queued
	if n, err := f.app.ExpireCommands(ctx, e.tenant, time.Now().UTC(), 100); err != nil || n != 1 {
		t.Fatalf("expire = %d, %v; want 1", n, err)
	}

	got, err := f.app.CommandSummary(ctx, e.tenant)
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	want := CommandSummary{Queued: 1, Sent: 1, Succeeded: 1, Failed: 1, Cancelled: 1, Expired: 1, Total: 6}
	if got != want {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}
	other, err := f.app.CommandSummary(ctx, f.tenants[1])
	if err != nil {
		t.Fatalf("summary for the other tenant: %v", err)
	}
	if other.Total != 0 {
		t.Fatalf("the other tenant's summary = %+v, want all zeroes", other)
	}
	if _, err := f.app.CommandSummary(ctx, "short"); !errors.Is(err, ErrInvalidTenant) {
		t.Fatalf("invalid tenant summary err = %v, want ErrInvalidTenant", err)
	}
}

// The sweeper visits every tenant and leaves the sweep scope behind: the tenant list is
// readable only inside ExpiryTenants' own transaction (ADR 0036).
func TestSweepExpiredVisitsEveryTenant(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	f := openExpiryFixture(t, ctx)
	a := &expiryTools{f: f, ctx: ctx, tenant: f.tenants[0], device: f.devices[0], now: time.Now().UTC()}
	b := &expiryTools{f: f, ctx: ctx, tenant: f.tenants[1], device: f.devices[1], now: a.now}
	ca := a.dispatch(a.tenant, a.device)
	a.backdate(ca.ID)
	cb := b.dispatch(b.tenant, b.device)
	b.backdate(cb.ID)

	tenants, err := f.app.ExpiryTenants(ctx)
	if err != nil {
		t.Fatalf("list tenants: %v (a missing tenant RLS policy fails here)", err)
	}
	seen := make(map[string]bool, len(tenants))
	for _, id := range tenants {
		seen[id] = true
	}
	for _, want := range f.tenants {
		if !seen[want] {
			t.Fatalf("the sweep never visits probe tenant %s", want)
		}
	}

	n, err := f.app.SweepExpired(ctx, time.Now().UTC())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n < 2 {
		t.Fatalf("the sweep expired %d commands, want at least the two probe rows", n)
	}
	for _, c := range []struct {
		id string
		e  *expiryTools
	}{{ca.ID, a}, {cb.ID, b}} {
		if st := c.e.state(c.id); st.status != "expired" || st.finishedAt == nil {
			t.Fatalf("command %s = %+v after the sweep", c.id, st)
		}
	}

	// The sweep GUC is transaction-local: outside ExpiryTenants the runtime role still sees
	// no tenant at all, so the exception did not become a standing window.
	var visible int
	if err := f.app.pool.QueryRow(ctx, "SELECT count(*) FROM tenant").Scan(&visible); err != nil {
		t.Fatalf("count tenants: %v", err)
	}
	if visible != 0 {
		t.Fatalf("the runtime role can list %d tenants outside the sweep; RLS must stay closed", visible)
	}
}
