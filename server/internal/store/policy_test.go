package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type pgxTx = pgx.Tx

// Policy and enrollment against the real database. Every read and write runs as the
// least-privilege role, so a missing grant or a wrong RLS policy fails here; the probe
// site, groups and policies are created (and removed) by a migrator connection and carry
// a unique suffix so parallel streams sharing the dev database never collide.

const (
	probeTenantA = "00000000-0000-0000-0000-000000000011"
	probeTenantB = "00000000-0000-0000-0000-000000000012"
)

func newProbeUUID(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

type policyFixture struct {
	app, mig *PG
	tag      string
	// per tenant: one site, one group, one policy
	groupA, groupB   string
	policyA, policyB string
	sites            []string
	actor            AuditActor
}

func openPolicyFixture(t *testing.T, ctx context.Context) *policyFixture {
	t.Helper()
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL not set")
	}
	app, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	mig, err := Open(ctx, migrator)
	if err != nil {
		app.Close()
		t.Fatalf("open migrator: %v", err)
	}
	f := &policyFixture{app: app, mig: mig, tag: fmt.Sprintf("c-policy-probe-%d", time.Now().UnixNano())}
	f.actor = AuditActor{Kind: "admin", Identifier: f.tag + "@example.com", ID: "00000000-0000-0000-0000-0000000000a1"}
	t.Cleanup(f.cleanup)
	for _, tenant := range []string{probeTenantA, probeTenantB} {
		site, group, policy := newProbeUUID(t), newProbeUUID(t), newProbeUUID(t)
		f.sites = append(f.sites, site)
		mustExec(t, mig, "INSERT INTO site (id, tenant_id, name, time_zone) VALUES ($1, $2, $3, 'Asia/Jakarta')", site, tenant, f.tag)
		mustExec(t, mig, "INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES ($1, $2, $3, $4, 'dedicated')", group, tenant, site, f.tag)
		mustExec(t, mig, "INSERT INTO policy (id, tenant_id, group_id, name) VALUES ($1, $2, $3, $4)", policy, tenant, group, f.tag)
		if tenant == probeTenantA {
			f.groupA, f.policyA = group, policy
		} else {
			f.groupB, f.policyB = group, policy
		}
	}
	return f
}

func mustExec(t *testing.T, p *PG, sql string, args ...any) {
	t.Helper()
	if _, err := p.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// cleanup removes every probe row. The migrator is a superuser in dev and bypasses RLS;
// audit rows are matched by the probe's actor or by the probe's token ids.
func (f *policyFixture) cleanup() {
	ctx := context.Background()
	groups := []string{f.groupA, f.groupB}
	_, _ = f.mig.pool.Exec(ctx, "DELETE FROM audit_event WHERE actor_identifier = $1", f.actor.Identifier)
	_, _ = f.mig.pool.Exec(ctx, "DELETE FROM audit_event WHERE action LIKE 'enrollment.%' AND details->>'group_id' = ANY($1)", groups)
	_, _ = f.mig.pool.Exec(ctx, "DELETE FROM enrollment_token WHERE group_id = ANY($1::uuid[])", groups)
	_, _ = f.mig.pool.Exec(ctx, "DELETE FROM policy_version WHERE policy_id = ANY($1::uuid[])", []string{f.policyA, f.policyB})
	_, _ = f.mig.pool.Exec(ctx, "DELETE FROM policy WHERE id = ANY($1::uuid[])", []string{f.policyA, f.policyB})
	_, _ = f.mig.pool.Exec(ctx, "DELETE FROM device_group WHERE id = ANY($1::uuid[])", groups)
	_, _ = f.mig.pool.Exec(ctx, "DELETE FROM site WHERE id = ANY($1::uuid[])", f.sites)
	f.app.Close()
	f.mig.Close()
}

func (f *policyFixture) auditCount(t *testing.T, action, key, value string) int {
	t.Helper()
	var n int
	if err := f.mig.pool.QueryRow(context.Background(),
		"SELECT count(*) FROM audit_event WHERE action = $1 AND details->>$2 = $3", action, key, value).Scan(&n); err != nil {
		t.Fatalf("count audit: %v", err)
	}
	return n
}

func TestPolicyDraftPublishAndIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	now := time.Now().UTC().Truncate(time.Microsecond)

	d, err := f.app.GetPolicy(ctx, probeTenantA, f.policyA)
	if err != nil {
		t.Fatalf("get policy: %v (a missing SELECT grant fails here)", err)
	}
	if d.Policy.Revision != 0 || d.Policy.HasDraft || d.Policy.PublishedVersion != nil || len(d.Versions) != 0 {
		t.Fatalf("fresh policy = %+v", d)
	}

	// Publishing with no draft is refused and leaves the revision untouched.
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, 0, now, f.actor); !errors.Is(err, ErrPolicyNoDraft) {
		t.Fatalf("publish without draft err = %v", err)
	}

	d, err = f.app.SaveDraft(ctx, probeTenantA, f.policyA, 0, []byte(`{"camera":{"disabled":false}}`), now, f.actor)
	if err != nil {
		t.Fatalf("save draft: %v", err)
	}
	if d.Policy.Revision != 1 || !d.Policy.HasDraft || len(d.Versions) != 1 || d.Versions[0].State != "draft" || d.Versions[0].VersionNumber != 1 {
		t.Fatalf("after first save = %+v", d)
	}
	// A second save edits the same draft row rather than adding a version.
	d, err = f.app.SaveDraft(ctx, probeTenantA, f.policyA, 1, []byte(`{"camera":{"disabled":true}}`), now, f.actor)
	if err != nil || d.Policy.Revision != 2 || len(d.Versions) != 1 {
		t.Fatalf("second save = %+v, %v", d, err)
	}
	// Stale revision: rejected, and nothing changes. The rules stay schema-valid here so
	// the test exercises the revision gate, not the rule schema.
	if _, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, 1, []byte(`{}`), now, f.actor); !errors.Is(err, ErrPolicyRevisionConflict) {
		t.Fatalf("stale save err = %v, want ErrPolicyRevisionConflict", err)
	}
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, 1, now, f.actor); !errors.Is(err, ErrPolicyRevisionConflict) {
		t.Fatalf("stale publish err = %v, want ErrPolicyRevisionConflict", err)
	}
	if got := f.auditCount(t, "policy.draft_save", "policy_id", f.policyA); got != 2 {
		t.Fatalf("draft_save audit rows = %d, want 2 (refusals write none)", got)
	}

	d, err = f.app.PublishPolicy(ctx, probeTenantA, f.policyA, 2, now, f.actor)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if d.Policy.Revision != 3 || d.Policy.HasDraft || d.Policy.PublishedVersion == nil || *d.Policy.PublishedVersion != 1 {
		t.Fatalf("after publish = %+v", d.Policy)
	}
	v1 := d.Versions[0]
	// jsonb normalises whitespace, so compare the parsed rules, not the exact text.
	var rules map[string]any
	if err := json.Unmarshal(v1.Rules, &rules); err != nil {
		t.Fatalf("published rules are not JSON: %v (%s)", err, v1.Rules)
	}
	camera, ok := rules["camera"].(map[string]any)
	// The draft that went live is the second save (disabled: true), see the save above.
	if v1.State != "published" || v1.PublishedAt == nil || !ok || camera["disabled"] != true {
		t.Fatalf("published version = %+v rules=%s", v1, v1.Rules)
	}
	if got := f.auditCount(t, "policy.publish", "version_id", v1.ID); got != 1 {
		t.Fatalf("policy.publish audit rows = %d, want 1", got)
	}
	var auditActor string
	if err := f.mig.pool.QueryRow(ctx, "SELECT actor_identifier FROM audit_event WHERE action = 'policy.publish' AND details->>'version_id' = $1", v1.ID).Scan(&auditActor); err != nil || auditActor != f.actor.Identifier {
		t.Fatalf("publish audit actor = %q, %v", auditActor, err)
	}

	// The published version is immutable even for a role that holds UPDATE on rules.
	if err := f.app.withPolicyTenantTx(ctx, probeTenantA, func(tx pgxTx) error {
		_, err := tx.Exec(ctx, "UPDATE policy_version SET rules = '{}'::jsonb WHERE id = $1", v1.ID)
		return err
	}); err == nil {
		t.Fatal("runtime role rewrote a published policy_version")
	}
	if err := f.app.withPolicyTenantTx(ctx, probeTenantA, func(tx pgxTx) error {
		_, err := tx.Exec(ctx, "DELETE FROM policy_version WHERE id = $1", v1.ID)
		return err
	}); err == nil {
		t.Fatal("runtime role deleted a policy_version")
	}

	// Next draft becomes version 2; publishing it keeps version 1 intact.
	if _, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, 3, []byte(`{"camera":{"disabled":false}}`), now, f.actor); err != nil {
		t.Fatalf("draft v2: %v", err)
	}
	d, err = f.app.PublishPolicy(ctx, probeTenantA, f.policyA, 4, now, f.actor)
	if err != nil || *d.Policy.PublishedVersion != 2 || len(d.Versions) != 2 || d.Versions[1].ID != v1.ID || string(d.Versions[1].Rules) != string(v1.Rules) {
		t.Fatalf("publish v2 = %+v, %v", d, err)
	}

	// Tenant isolation: B cannot see, edit or publish A's policy, and A's list holds no B row.
	if _, err := f.app.GetPolicy(ctx, probeTenantB, f.policyA); !errors.Is(err, ErrPolicyNotFound) {
		t.Fatalf("tenant B read of A's policy err = %v", err)
	}
	if _, err := f.app.SaveDraft(ctx, probeTenantB, f.policyA, 5, []byte(`{}`), now, f.actor); !errors.Is(err, ErrPolicyNotFound) {
		t.Fatalf("tenant B save on A's policy err = %v", err)
	}
	if _, err := f.app.PublishPolicy(ctx, probeTenantB, f.policyA, 5, now, f.actor); !errors.Is(err, ErrPolicyNotFound) {
		t.Fatalf("tenant B publish on A's policy err = %v", err)
	}
	page, err := f.app.ListPolicies(ctx, probeTenantA, 100, "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	sawA := false
	for _, p := range page.Policies {
		if p.TenantID != probeTenantA || p.ID == f.policyB {
			t.Fatalf("tenant A list leaked %+v", p)
		}
		sawA = sawA || p.ID == f.policyA
	}
	if !sawA {
		t.Fatal("tenant A list misses its own probe policy")
	}
}

// The rule schema (ADR 0041) gates both writes: a draft save refuses an unknown rule in
// the store, not just the HTTP layer, and publish refuses a draft that pre-dates the
// schema, because a published version is immutable and the agent enforces against it.
func TestPolicyRuleSchemaGate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	now := time.Now().UTC().Truncate(time.Microsecond)

	if _, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, 0, []byte(`{"probe":true}`), now, f.actor); !errors.As(err, new(*PolicyRulesError)) {
		t.Fatalf("save with an unknown rule err = %v, want a PolicyRulesError", err)
	}
	if got := f.auditCount(t, "policy.draft_save", "policy_id", f.policyA); got != 0 {
		t.Fatalf("a refused save wrote %d audit rows", got)
	}

	// Plant a draft the way a pre-schema writer could have, then try to publish it.
	d, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, 0, []byte(`{"camera":{"disabled":false}}`), now, f.actor)
	if err != nil {
		t.Fatalf("save a valid draft: %v", err)
	}
	if _, err := f.mig.pool.Exec(ctx, "UPDATE policy_version SET rules = '{\"probe\":true}'::jsonb WHERE policy_id = $1 AND state = 'draft'", f.policyA); err != nil {
		t.Fatalf("plant an invalid draft: %v", err)
	}
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor); !errors.As(err, new(*PolicyRulesError)) {
		t.Fatalf("publish of an invalid draft err = %v, want a PolicyRulesError", err)
	}
	if got := f.auditCount(t, "policy.publish", "policy_id", f.policyA); got != 0 {
		t.Fatalf("a refused publish wrote %d audit rows", got)
	}
	// The refused publish rolled back, so the draft is still there and publishable once fixed.
	if _, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, d.Policy.Revision, []byte(`{"kiosk":{"allowlist":["com.example.kiosk"]}}`), now, f.actor); err != nil {
		t.Fatalf("fix the draft: %v", err)
	}
	d, err = f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision+1, now, f.actor)
	if err != nil || d.Policy.PublishedVersion == nil {
		t.Fatalf("publish after the fix = %+v, %v", d.Policy, err)
	}
}

// Two writers holding the same revision: exactly one save wins, the other is a conflict.
func TestPolicyConcurrentSavesSerialise(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = f.app.SaveDraft(ctx, probeTenantA, f.policyA, 0, []byte(`{"camera":{"disabled":true}}`), time.Now(), f.actor)
		}(i)
	}
	wg.Wait()
	ok, conflict := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrPolicyRevisionConflict):
			conflict++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("ok=%d conflict=%d, want 1 and 1", ok, conflict)
	}
}

func TestEnrollmentIssueRevokeRedeem(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	now := time.Now().UTC().Truncate(time.Microsecond)
	raw := f.tag + "-raw-token"

	tok, err := f.app.IssueEnrollmentToken(ctx, probeTenantA, IssueEnrollment{GroupID: f.groupA, ServerAddress: "https://mdm.example",
		TokenHash: HashEnrollmentToken(raw), ExpiresAt: now.Add(24 * time.Hour), MaxUses: 2}, now, f.actor)
	if err != nil {
		t.Fatalf("issue: %v (a missing INSERT grant fails here)", err)
	}
	if tok.TenantID != probeTenantA || tok.GroupID != f.groupA || tok.UsesCount != 0 || tok.Status(now) != "active" {
		t.Fatalf("issued = %+v", tok)
	}
	if got := f.auditCount(t, "enrollment.issue", "token_id", tok.ID); got != 1 {
		t.Fatalf("enrollment.issue audit rows = %d", got)
	}
	// Only the hash is stored.
	var stored []byte
	if err := f.mig.pool.QueryRow(ctx, "SELECT token_hash FROM enrollment_token WHERE id = $1", tok.ID).Scan(&stored); err != nil || hex.EncodeToString(stored) != hex.EncodeToString(HashEnrollmentToken(raw)) {
		t.Fatalf("stored hash = %x, %v", stored, err)
	}

	// Another tenant's group is not found, not a foreign-key error.
	if _, err := f.app.IssueEnrollmentToken(ctx, probeTenantA, IssueEnrollment{GroupID: f.groupB, ServerAddress: "https://mdm.example",
		TokenHash: HashEnrollmentToken(raw + "-b"), ExpiresAt: now.Add(time.Hour), MaxUses: 1}, now, f.actor); !errors.Is(err, ErrGroupNotFound) {
		t.Fatalf("issue into B's group err = %v", err)
	}

	r, err := f.app.RedeemEnrollmentToken(ctx, raw, now)
	if err != nil || r.TenantID != probeTenantA || r.GroupID != f.groupA || r.UsesCount != 1 {
		t.Fatalf("first redeem = %+v, %v", r, err)
	}
	if _, err := f.app.RedeemEnrollmentToken(ctx, raw, now); err != nil {
		t.Fatalf("second redeem: %v", err)
	}
	if _, err := f.app.RedeemEnrollmentToken(ctx, raw, now); !errors.Is(err, ErrEnrollmentExhausted) {
		t.Fatalf("third redeem err = %v, want exhausted", err)
	}
	if got := f.auditCount(t, "enrollment.redeem", "token_id", tok.ID); got != 2 {
		t.Fatalf("enrollment.redeem audit rows = %d, want 2", got)
	}
	if _, err := f.app.RedeemEnrollmentToken(ctx, "not-a-token-"+f.tag, now); !errors.Is(err, ErrEnrollmentNotFound) {
		t.Fatalf("unknown token err = %v", err)
	}
	if _, err := f.app.RedeemEnrollmentToken(ctx, raw, now.Add(48*time.Hour)); !errors.Is(err, ErrEnrollmentExhausted) {
		t.Fatalf("exhausted wins over expired, got %v", err)
	}

	// Expired.
	rawExp := f.tag + "-expiring"
	if _, err := f.app.IssueEnrollmentToken(ctx, probeTenantA, IssueEnrollment{GroupID: f.groupA, ServerAddress: "https://mdm.example",
		TokenHash: HashEnrollmentToken(rawExp), ExpiresAt: now.Add(time.Hour), MaxUses: 1}, now, f.actor); err != nil {
		t.Fatalf("issue expiring: %v", err)
	}
	if _, err := f.app.RedeemEnrollmentToken(ctx, rawExp, now.Add(2*time.Hour)); !errors.Is(err, ErrEnrollmentExpired) {
		t.Fatalf("expired redeem err = %v", err)
	}

	// Revoke: once, audited once, then redemption is refused.
	rawRev := f.tag + "-revoked"
	rev, err := f.app.IssueEnrollmentToken(ctx, probeTenantA, IssueEnrollment{GroupID: f.groupA, ServerAddress: "https://mdm.example",
		TokenHash: HashEnrollmentToken(rawRev), ExpiresAt: now.Add(time.Hour), MaxUses: 5}, now, f.actor)
	if err != nil {
		t.Fatalf("issue revocable: %v", err)
	}
	if _, err := f.app.RevokeEnrollmentToken(ctx, probeTenantB, rev.ID, now, f.actor); !errors.Is(err, ErrEnrollmentNotFound) {
		t.Fatalf("tenant B revoke of A's token err = %v", err)
	}
	got, err := f.app.RevokeEnrollmentToken(ctx, probeTenantA, rev.ID, now, f.actor)
	if err != nil || got.RevokedAt == nil || got.Status(now) != "revoked" {
		t.Fatalf("revoke = %+v, %v", got, err)
	}
	again, err := f.app.RevokeEnrollmentToken(ctx, probeTenantA, rev.ID, now.Add(time.Minute), f.actor)
	if err != nil || !again.RevokedAt.Equal(*got.RevokedAt) {
		t.Fatalf("idempotent revoke = %+v, %v", again, err)
	}
	if n := f.auditCount(t, "enrollment.revoke", "token_id", rev.ID); n != 1 {
		t.Fatalf("enrollment.revoke audit rows = %d, want 1", n)
	}
	if _, err := f.app.RedeemEnrollmentToken(ctx, rawRev, now); !errors.Is(err, ErrEnrollmentRevoked) {
		t.Fatalf("revoked redeem err = %v", err)
	}

	// Listing: tenant-scoped, and the row type has no raw-token field to leak.
	pageA, err := f.app.ListEnrollmentTokens(ctx, probeTenantA, 100, "")
	if err != nil {
		t.Fatalf("list A: %v", err)
	}
	for _, x := range pageA.Tokens {
		if x.TenantID != probeTenantA {
			t.Fatalf("tenant A list leaked %+v", x)
		}
	}
	pageB, err := f.app.ListEnrollmentTokens(ctx, probeTenantB, 100, "")
	if err != nil {
		t.Fatalf("list B: %v", err)
	}
	for _, x := range pageB.Tokens {
		if x.ID == tok.ID || x.ID == rev.ID {
			t.Fatalf("tenant B saw A's token %+v", x)
		}
	}

	// Without either GUC, the runtime role sees no token at all.
	var n int
	if err := f.app.pool.QueryRow(ctx, "SELECT count(*) FROM enrollment_token").Scan(&n); err != nil || n != 0 {
		t.Fatalf("unscoped token count = %d, %v", n, err)
	}
	// Fixed-at-issue columns cannot be moved even inside the tenant.
	if err := f.app.withPolicyTenantTx(ctx, probeTenantA, func(tx pgxTx) error {
		_, err := tx.Exec(ctx, "UPDATE enrollment_token SET uses_count = 0 WHERE id = $1", tok.ID)
		return err
	}); err == nil {
		t.Fatal("runtime role decreased uses_count")
	}
	if err := f.app.withPolicyTenantTx(ctx, probeTenantA, func(tx pgxTx) error {
		_, err := tx.Exec(ctx, "UPDATE enrollment_token SET revoked_at = NULL WHERE id = $1", rev.ID)
		return err
	}); err == nil {
		t.Fatal("runtime role un-revoked a token")
	}
}

// Two concurrent redeems of a single-use token: exactly one succeeds.
func TestEnrollmentSingleUseRedeemRace(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	now := time.Now().UTC()
	for round := 0; round < 5; round++ {
		raw := fmt.Sprintf("%s-race-%d", f.tag, round)
		if _, err := f.app.IssueEnrollmentToken(ctx, probeTenantA, IssueEnrollment{GroupID: f.groupA, ServerAddress: "https://mdm.example",
			TokenHash: HashEnrollmentToken(raw), ExpiresAt: now.Add(time.Hour), MaxUses: 1}, now, f.actor); err != nil {
			t.Fatalf("issue: %v", err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make([]error, 2)
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, errs[i] = f.app.RedeemEnrollmentToken(ctx, raw, now)
			}(i)
		}
		close(start)
		wg.Wait()
		ok, exhausted := 0, 0
		for _, err := range errs {
			switch {
			case err == nil:
				ok++
			case errors.Is(err, ErrEnrollmentExhausted):
				exhausted++
			default:
				t.Fatalf("round %d unexpected error: %v", round, err)
			}
		}
		if ok != 1 || exhausted != 1 {
			t.Fatalf("round %d: ok=%d exhausted=%d, want 1 and 1", round, ok, exhausted)
		}
	}
}

func TestKioskPreflightAndPublishGuardrail(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = f.mig.pool.Exec(bg, "DELETE FROM device_app WHERE device_id IN (SELECT id FROM device WHERE group_id = $1)", f.groupA)
		_, _ = f.mig.pool.Exec(bg, "DELETE FROM device WHERE group_id = $1", f.groupA)
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	siteA := f.sites[0]

	insertDev := func(serial, mfr, model string, lastSeen time.Time) string {
		id := newProbeUUID(t)
		mustExec(t, f.mig, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, manufacturer, model, last_seen_at, enrolled_at)
			VALUES ($1, $2, $3, $4, 'android', $5, NULLIF($6, ''), NULLIF($7, ''), $8, $8)`,
			id, probeTenantA, siteA, f.groupA, serial, mfr, model, lastSeen)
		return id
	}
	insertApp := func(devID, pkg string, launchable *bool, cats []string, reportedAt time.Time) {
		if cats == nil {
			cats = []string{}
		}
		mustExec(t, f.mig, `INSERT INTO device_app (id, tenant_id, device_id, package_name, is_system, reported_at, label, launchable, categories, default_categories)
			VALUES ($1, $2, $3, $4, false, $5, $4, $6, $7, '{}')`,
			newProbeUUID(t), probeTenantA, devID, pkg, reportedAt, launchable, cats)
	}

	// 1. Category guardrail even with 0 target devices: draft saves, preflight evaluates (ready=false), publish returns 422 and rolls back.
	catRules := []byte(`{"kiosk":{"items":[{"type":"category","category":"camera"}],"model_overrides":[{"manufacturer":"Zebra Technologies","model":"TC52","category":"camera","package":"com.zebra.cam"}]}}`)
	d, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, 0, catRules, now, f.actor)
	if err != nil {
		t.Fatalf("save category draft: %v", err)
	}
	report, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, nil, now)
	if err != nil {
		t.Fatalf("preflight 0 devices: %v", err)
	}
	if report.Ready || report.PublishBlockedReason != PublishBlockedCategoryPendingPR2 || report.TargetDeviceCount != 0 {
		t.Fatalf("0-device category preflight = %+v", report)
	}
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor); !errors.As(err, new(*KioskPreflightError)) {
		t.Fatalf("publish category draft with 0 devices err = %v, want KioskPreflightError", err)
	}
	if got := f.auditCount(t, "policy.publish", "policy_id", f.policyA); got != 0 {
		t.Fatalf("blocked category publish wrote %d audit rows", got)
	}
	afterBlocked, err := f.app.GetPolicy(ctx, probeTenantA, f.policyA)
	if err != nil || afterBlocked.Policy.Revision != d.Policy.Revision || !afterBlocked.Policy.HasDraft || afterBlocked.Policy.PublishedVersion != nil {
		t.Fatalf("blocked publish mutated policy state: %+v (%v)", afterBlocked.Policy, err)
	}

	// 2. Populate devices to verify online/offline, <24h vs >=24h, launchable, no_inventory, and model_overrides.
	boolTrue, boolFalse := true, false
	devOnline := insertDev(f.tag+"-ON", "Samsung", "SM-G736B", now.Add(-1*time.Minute))
	devOfflineFresh := insertDev(f.tag+"-OFF23", "Zebra Technologies", "TC52", now.Add(-2*time.Hour))
	devOfflineStale := insertDev(f.tag+"-OFF24", "Samsung", "SM-A52", now.Add(-2*time.Hour))
	devNoInv := insertDev(f.tag+"-NOINV", "Samsung", "SM-A52", now.Add(-1*time.Minute))

	insertApp(devOnline, "com.sec.android.app.camera", &boolTrue, []string{"camera"}, now.Add(-10*time.Minute))
	insertApp(devOnline, "com.sli.qc", &boolTrue, nil, now.Add(-10*time.Minute))
	insertApp(devOnline, "com.sli.service", &boolFalse, nil, now.Add(-10*time.Minute))

	// Offline 23h ago: Zebra TC52 has override package com.zebra.cam (no category tag needed when override matches case-insensitively).
	insertApp(devOfflineFresh, "com.zebra.cam", &boolTrue, nil, now.Add(-23*time.Hour))
	insertApp(devOfflineFresh, "com.sli.qc", nil, nil, now.Add(-23*time.Hour)) // legacy nil launchable valid for package

	// Offline 24h ago: stale_inventory even if package is present.
	insertApp(devOfflineStale, "com.sec.android.app.camera", &boolTrue, []string{"camera"}, now.Add(-24*time.Hour))

	// Category preflight with all 4 devices: 2 satisfied (1 offline cached), 2 unmet, still Ready=false due to PR 1 guardrail.
	catReport, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, []byte(`{"kiosk":{"items":[{"type":"category","category":"camera"}],"model_overrides":[{"manufacturer":"zebra technologies","model":"tc52","category":"camera","package":"com.zebra.cam"}]}}`), now)
	if err != nil {
		t.Fatalf("preflight 4 devices: %v", err)
	}
	if catReport.Ready || catReport.PublishBlockedReason != PublishBlockedCategoryPendingPR2 ||
		catReport.TargetDeviceCount != 4 || catReport.SatisfiedCount != 2 || catReport.OfflineCachedCount != 1 || len(catReport.UnmetDevices) != 2 {
		t.Fatalf("category preflight 4 devices = %+v", catReport)
	}
	reasons := map[string]string{}
	for _, u := range catReport.UnmetDevices {
		reasons[u.DeviceID] = u.Reason
	}
	if reasons[devOfflineStale] != "stale_inventory" || reasons[devNoInv] != "no_inventory" {
		t.Fatalf("unmet reasons = %+v", reasons)
	}

	// Override package missing on matching model -> rejected even if another camera app is present.
	insertApp(devOfflineFresh, "com.other.camera", &boolTrue, []string{"camera"}, now.Add(-23*time.Hour))
	overrideMiss, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, []byte(`{"kiosk":{"items":[{"type":"category","category":"camera"}],"model_overrides":[{"manufacturer":"Zebra Technologies","model":"TC52","category":"camera","package":"com.zebra.missing"}]}}`), now)
	if err != nil {
		t.Fatalf("preflight override miss: %v", err)
	}
	foundTC52Miss := false
	for _, u := range overrideMiss.UnmetDevices {
		if u.DeviceID == devOfflineFresh && len(u.UnmetItems) == 1 && u.UnmetItems[0].Package == "com.zebra.missing" && u.UnmetItems[0].Reason == "missing_package" {
			foundTC52Miss = true
		}
	}
	if !foundTC52Miss {
		t.Fatalf("expected TC52 override miss, got %+v", overrideMiss.UnmetDevices)
	}

	// 3. Manual package policy (without category) checks readiness & publishes when satisfied.
	// First test non-launchable rejection.
	d, err = f.app.SaveDraft(ctx, probeTenantA, f.policyA, afterBlocked.Policy.Revision, []byte(`{"kiosk":{"allowlist":["id.cendoryx.agent","com.sli.service"]}}`), now, f.actor)
	if err != nil {
		t.Fatalf("save non-launchable draft: %v", err)
	}
	var pfErr *KioskPreflightError
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor); !errors.As(err, &pfErr) {
		t.Fatalf("publish non-launchable err = %v", err)
	}
	foundNotLaunchable := false
	for _, u := range pfErr.Report.UnmetDevices {
		if u.DeviceID == devOnline && len(u.UnmetItems) == 1 && u.UnmetItems[0].Reason == "not_launchable" {
			foundNotLaunchable = true
		}
	}
	if !foundNotLaunchable {
		t.Fatalf("expected not_launchable for devOnline, got %+v", pfErr.Report.UnmetDevices)
	}

	// Make devOfflineStale and devNoInv fresh with com.sli.qc -> manual package items-only policy publishes!
	insertApp(devOfflineStale, "com.sli.qc", &boolTrue, nil, now.Add(-1*time.Hour))
	insertApp(devNoInv, "com.sli.qc", &boolTrue, nil, now.Add(-1*time.Hour))

	// 4. Regression checks: mixed category + manual package stays blocked; inconsistent package-only
	//    items vs allowlist is rejected before publish; extra allowlist packages are still checked;
	//    explicit clear kiosk & legacy allowlist-only (including self-pin) remain publishable.
	mixedRules := []byte(`{"kiosk":{"allowlist":["id.cendoryx.agent","com.sli.qc"],"items":[{"type":"category","category":"camera"},{"type":"package","package":"com.sli.qc"}]}}`)
	d, err = f.app.SaveDraft(ctx, probeTenantA, f.policyA, d.Policy.Revision, mixedRules, now, f.actor)
	if err != nil {
		t.Fatalf("save mixed category+package draft: %v", err)
	}
	mixedReport, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, nil, now)
	if err != nil {
		t.Fatalf("preflight mixed: %v", err)
	}
	if mixedReport.Ready || mixedReport.PublishBlockedReason != PublishBlockedCategoryPendingPR2 {
		t.Fatalf("mixed category+package preflight = %+v", mixedReport)
	}
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor); !errors.As(err, new(*KioskPreflightError)) {
		t.Fatalf("publish mixed category+package err = %v, want KioskPreflightError", err)
	}

	// Extra package in allowlist not in items -> checked against devices AND rejected as mismatch.
	extraAllow := []byte(`{"kiosk":{"allowlist":["id.cendoryx.agent","com.sli.qc","com.missing.extra"],"items":[{"type":"package","package":"com.sli.qc"}]}}`)
	extraReport, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, extraAllow, now)
	if err != nil {
		t.Fatalf("preflight extra allowlist: %v", err)
	}
	if extraReport.Ready || extraReport.PublishBlockedReason != PublishBlockedItemsAllowlistMismatch || len(extraReport.UnmetDevices) != 4 {
		t.Fatalf("extra allowlist preflight = %+v", extraReport)
	}

	// Inconsistent package-only configs must fail preflight and rollback PublishPolicy (422) without audit rows.
	auditBeforeMismatch := f.auditCount(t, "policy.publish", "policy_id", f.policyA)
	for _, bad := range []string{
		`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}]}}`,
		`{"kiosk":{"allowlist":["id.cendoryx.agent","com.sli.qc","com.extra.pkg"],"items":[{"type":"package","package":"com.sli.qc"}]}}`,
		`{"kiosk":{"allowlist":["id.cendoryx.agent"],"items":[{"type":"package","package":"com.sli.qc"}]}}`,
		`{"kiosk":{"allowlist":["com.sli.qc"],"items":[]}}`,
		`{"kiosk":{"allowlist":["id.cendoryx.agent"],"items":[]}}`,
	} {
		rep, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, []byte(bad), now)
		if err != nil {
			t.Fatalf("preflight %s: %v", bad, err)
		}
		if rep.Ready || rep.PublishBlockedReason != PublishBlockedItemsAllowlistMismatch {
			t.Fatalf("preflight %s = %+v, want mismatch", bad, rep)
		}
		d, err = f.app.SaveDraft(ctx, probeTenantA, f.policyA, d.Policy.Revision, []byte(bad), now, f.actor)
		if err != nil {
			t.Fatalf("save mismatch draft %s: %v", bad, err)
		}
		var mErr *KioskPreflightError
		if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor); !errors.As(err, &mErr) || mErr.Report.PublishBlockedReason != PublishBlockedItemsAllowlistMismatch {
			t.Fatalf("publish mismatch %s err = %v", bad, err)
		}
	}
	if got := f.auditCount(t, "policy.publish", "policy_id", f.policyA); got != auditBeforeMismatch {
		t.Fatalf("mismatched publish attempts wrote audit rows: got %d want %d", got, auditBeforeMismatch)
	}

	// Consistent package-only items + allowlist publishes!
	d, err = f.app.SaveDraft(ctx, probeTenantA, f.policyA, d.Policy.Revision, []byte(`{"kiosk":{"allowlist":["id.cendoryx.agent","com.sli.qc"],"items":[{"type":"package","package":"com.sli.qc"}]}}`), now, f.actor)
	if err != nil {
		t.Fatalf("save manual package items draft: %v", err)
	}
	pub, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor)
	if err != nil || pub.Policy.PublishedVersion == nil {
		t.Fatalf("publish manual package items failed: %v", err)
	}
	if got := f.auditCount(t, "policy.publish", "policy_id", f.policyA); got != 1 {
		t.Fatalf("expected 1 publish audit row, got %d", got)
	}

	// Legacy allowlist-only (multi-app), self-pin, and explicit clear kiosk remain publishable.
	for _, okRules := range []string{
		`{"kiosk":{"allowlist":["id.cendoryx.agent","com.sli.qc"]}}`,
		`{"kiosk":{"allowlist":["id.cendoryx.agent"]}}`,
		`{"kiosk":{"allowlist":[],"items":[]}}`,
		`{"kiosk":{"allowlist":[]}}`,
	} {
		d, err = f.app.SaveDraft(ctx, probeTenantA, f.policyA, pub.Policy.Revision, []byte(okRules), now, f.actor)
		if err != nil {
			t.Fatalf("save compat draft %s: %v", okRules, err)
		}
		pub, err = f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor)
		if err != nil || pub.Policy.PublishedVersion == nil {
			t.Fatalf("publish compat %s failed: %v", okRules, err)
		}
	}
}
