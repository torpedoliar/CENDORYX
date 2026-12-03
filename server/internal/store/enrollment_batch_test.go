package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestEnrollmentBatchProgressTenantScopeAndQuota(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	// Enrolled devices point at the fixture group, so the fixture's own cleanup cannot
	// delete the group until they are gone. Remove them first, in FK-safe order.
	t.Cleanup(func() {
		bg := context.Background()
		// Child rows first: the FK chain would otherwise keep the devices, and a leftover
		// device blocks the fixture's group and site cleanup, leaking into later tests.
		ids := "SELECT id FROM device WHERE device_key LIKE $1"
		for _, table := range []string{"audit_event", "command", "device_event", "alert", "shift_session", "device_credential", "device_location", "device_app"} {
			_, _ = f.mig.pool.Exec(bg, "DELETE FROM "+table+" WHERE device_id IN ("+ids+")", f.tag+"-%")
		}
		_, _ = f.mig.pool.Exec(bg, "DELETE FROM device WHERE device_key LIKE $1", f.tag+"-%")
	})
	now := time.Now().UTC()
	raw := f.tag + "-batch"
	tok, err := f.app.IssueEnrollmentToken(ctx, probeTenantA, IssueEnrollment{GroupID: f.groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw), ExpiresAt: now.Add(time.Hour), MaxUses: 2}, now, f.actor)
	if err != nil {
		t.Fatal(err)
	}
	enroll := func(s string) (EnrolledDevice, error) {
		return f.app.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: f.tag + "-" + s, SerialNumber: f.tag + "-" + s, Platform: "android"}, now)
	}
	first, err := enroll("one")
	if err != nil {
		t.Fatal(err)
	}
	retry, err := enroll("one")
	if err != nil || retry.DeviceID != first.DeviceID {
		t.Fatalf("retry: %v, same device=%v", err, retry.DeviceID == first.DeviceID)
	}
	if _, err := enroll("two"); err != nil {
		t.Fatal(err)
	}
	if _, err := enroll("three"); !errors.Is(err, ErrEnrollmentExhausted) {
		t.Fatalf("expected exhausted, got %v", err)
	}
	page, err := f.app.EnrollmentBatchProgress(ctx, probeTenantA, tok.ID, 1, "")
	if err != nil || page.Token.UsesCount != 2 || page.ActiveDeviceCount != 2 || len(page.Devices) != 1 || page.NextToken == "" {
		t.Fatalf("first page: %+v (%v)", page, err)
	}
	next, err := f.app.EnrollmentBatchProgress(ctx, probeTenantA, tok.ID, 1, page.NextToken)
	if err != nil || len(next.Devices) != 1 || next.Devices[0].ID == page.Devices[0].ID || next.NextToken != "" {
		t.Fatalf("second page: %+v (%v)", next, err)
	}
	if _, err := f.app.EnrollmentBatchProgress(ctx, probeTenantB, tok.ID, 1, ""); !errors.Is(err, ErrEnrollmentNotFound) {
		t.Fatalf("foreign token: %v", err)
	}
}

func TestIssueEnrollmentTokensAtomicRollback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	now := time.Now().UTC()

	before, err := f.app.ListEnrollmentTokens(ctx, probeTenantA, 100, "")
	if err != nil {
		t.Fatal(err)
	}

	// Good batch commits every token atomically.
	okReqs := []IssueEnrollment{
		{GroupID: f.groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(f.tag + "-b1"), ExpiresAt: now.Add(time.Hour), MaxUses: 1},
		{GroupID: f.groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(f.tag + "-b2"), ExpiresAt: now.Add(time.Hour), MaxUses: 1},
	}
	issued, err := f.app.IssueEnrollmentTokens(ctx, probeTenantA, okReqs, now, f.actor)
	if err != nil {
		t.Fatalf("atomic batch issue: %v", err)
	}
	if len(issued) != 2 || issued[0].ID == issued[1].ID {
		t.Fatalf("unexpected issued slice: %+v", issued)
	}
	afterOk, err := f.app.ListEnrollmentTokens(ctx, probeTenantA, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(afterOk.Tokens) != len(before.Tokens)+2 {
		t.Fatalf("after good batch count = %d, want %d", len(afterOk.Tokens), len(before.Tokens)+2)
	}

	// Duplicate hash on item 3 must roll back items 1 and 2 in the same transaction.
	dupHash := HashEnrollmentToken(f.tag + "-b-dup")
	badReqs := []IssueEnrollment{
		{GroupID: f.groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(f.tag + "-b-orphan-check"), ExpiresAt: now.Add(time.Hour), MaxUses: 1},
		{GroupID: f.groupA, ServerAddress: "https://mdm.example", TokenHash: dupHash, ExpiresAt: now.Add(time.Hour), MaxUses: 1},
		{GroupID: f.groupA, ServerAddress: "https://mdm.example", TokenHash: dupHash, ExpiresAt: now.Add(time.Hour), MaxUses: 1},
	}
	if _, err := f.app.IssueEnrollmentTokens(ctx, probeTenantA, badReqs, now, f.actor); err == nil {
		t.Fatal("expected duplicate token_hash failure")
	}
	afterRollback, err := f.app.ListEnrollmentTokens(ctx, probeTenantA, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(afterRollback.Tokens) != len(afterOk.Tokens) {
		t.Fatalf("expected rollback leaving %d committed tokens, got %d", len(afterOk.Tokens), len(afterRollback.Tokens))
	}
}
