package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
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

func TestKioskPreflightAndPublishStage2(t *testing.T) {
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

	insertDev := func(serial, mfr, model string, lastSeen time.Time, caps []string, ver string, verCode int64) string {
		id := newProbeUUID(t)
		if caps == nil {
			caps = []string{}
		}
		mustExec(t, f.mig, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, manufacturer, model, last_seen_at, enrolled_at, agent_capabilities, agent_version, agent_version_code)
			VALUES ($1, $2, $3, $4, 'android', $5, NULLIF($6, ''), NULLIF($7, ''), $8, $8, $9, NULLIF($10, ''), $11)`,
			id, probeTenantA, siteA, f.groupA, serial, mfr, model, lastSeen, caps, ver, verCode)
		return id
	}
	insertApp := func(devID, pkg string, isSystem bool, launchable *bool, cats, defCats []string, reportedAt time.Time) {
		if cats == nil {
			cats = []string{}
		}
		if defCats == nil {
			defCats = []string{}
		}
		mustExec(t, f.mig, `INSERT INTO device_app (id, tenant_id, device_id, package_name, is_system, reported_at, label, launchable, categories, default_categories)
			VALUES ($1, $2, $3, $4, $5, $6, $4, $7, $8, $9)
			ON CONFLICT (tenant_id, device_id, package_name) DO UPDATE SET
			  is_system = EXCLUDED.is_system,
			  reported_at = EXCLUDED.reported_at,
			  launchable = EXCLUDED.launchable,
			  categories = EXCLUDED.categories,
			  default_categories = EXCLUDED.default_categories`,
			newProbeUUID(t), probeTenantA, devID, pkg, isSystem, reportedAt, launchable, cats, defCats)
	}

	// 1. 0 target devices -> blocked with no_capable_target_devices (draft saves, publish rolls back 422).
	catRules := []byte(`{"kiosk":{"items":[{"type":"category","category":"camera"}],"model_overrides":[{"manufacturer":"Zebra Technologies","model":"TC52","category":"camera","package":"com.zebra.cam"}]}}`)
	d, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, 0, catRules, now, f.actor)
	if err != nil {
		t.Fatalf("save category draft: %v", err)
	}
	report, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, nil, now)
	if err != nil {
		t.Fatalf("preflight 0 devices: %v", err)
	}
	if report.Ready || report.PublishBlockedReason != PublishBlockedNoCapableTargetDevices || report.TargetDeviceCount != 0 {
		t.Fatalf("0-device category preflight = %+v", report)
	}
	var pfErr *KioskPreflightError
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor); !errors.As(err, &pfErr) || pfErr.Report.PublishBlockedReason != PublishBlockedNoCapableTargetDevices {
		t.Fatalf("publish category draft with 0 devices err = %v", err)
	}
	if got := f.auditCount(t, "policy.publish", "policy_id", f.policyA); got != 0 {
		t.Fatalf("blocked category publish wrote %d audit rows", got)
	}
	afterBlocked, err := f.app.GetPolicy(ctx, probeTenantA, f.policyA)
	if err != nil || afterBlocked.Policy.Revision != d.Policy.Revision || !afterBlocked.Policy.HasDraft || afterBlocked.Policy.PublishedVersion != nil {
		t.Fatalf("blocked publish mutated policy state: %+v (%v)", afterBlocked.Policy, err)
	}

	// 2. Populate devices: legacy pre-PR2, online capable, offline <24h capable, offline >=24h, no inventory.
	boolTrue, boolFalse := true, false
	pr2Caps := []string{KioskCapabilityCategoriesV1, KioskCapabilitySingleV1}
	devOnline := insertDev(f.tag+"-ON", "Samsung", "SM-G736B", now.Add(-1*time.Minute), pr2Caps, "0.3.0", 9)
	devOfflineFresh := insertDev(f.tag+"-OFF23", "Zebra Technologies", "TC52", now.Add(-2*time.Hour), pr2Caps, "0.3.0", 9)
	devOfflineStale := insertDev(f.tag+"-OFF24", "Samsung", "SM-A52", now.Add(-2*time.Hour), pr2Caps, "0.3.0", 9)
	devNoInv := insertDev(f.tag+"-NOINV", "Samsung", "SM-A52", now.Add(-1*time.Minute), pr2Caps, "0.3.0", 9)
	devLegacy := insertDev(f.tag+"-LEGACY", "Samsung", "SM-A52", now.Add(-1*time.Minute), nil, "0.2.0-pr1", 8)

	insertApp(devOnline, "com.sec.android.app.camera", true, &boolTrue, []string{"camera"}, []string{"camera"}, now.Add(-10*time.Minute))
	insertApp(devOnline, "com.sli.qc", false, &boolTrue, nil, nil, now.Add(-10*time.Minute))
	insertApp(devOnline, "com.sli.service", false, &boolFalse, nil, nil, now.Add(-10*time.Minute))

	insertApp(devOfflineFresh, "com.zebra.cam", false, &boolTrue, nil, nil, now.Add(-23*time.Hour))
	insertApp(devOfflineFresh, "com.sli.qc", false, &boolTrue, nil, nil, now.Add(-23*time.Hour))

	insertApp(devOfflineStale, "com.sec.android.app.camera", true, &boolTrue, []string{"camera"}, nil, now.Add(-24*time.Hour))
	insertApp(devLegacy, "com.sec.android.app.camera", true, &boolTrue, []string{"camera"}, nil, now.Add(-10*time.Minute))

	// Category preflight with legacy device present -> blocked with agent_upgrade_required, devLegacy has agent_unsupported + version info.
	catReport, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, catRules, now)
	if err != nil {
		t.Fatalf("preflight 5 devices: %v", err)
	}
	if catReport.Ready || catReport.PublishBlockedReason != PublishBlockedAgentUpgradeRequired ||
		catReport.TargetDeviceCount != 5 || catReport.SatisfiedCount != 2 || catReport.OfflineCachedCount != 1 || len(catReport.UnmetDevices) != 3 {
		t.Fatalf("category preflight 5 devices = %+v", catReport)
	}
	unmetByID := map[string]KioskPreflightUnmetDevice{}
	for _, u := range catReport.UnmetDevices {
		unmetByID[u.DeviceID] = u
	}
	if unmetByID[devOfflineStale].Reason != "stale_inventory" || unmetByID[devNoInv].Reason != "no_inventory" {
		t.Fatalf("unmet reasons = %+v", unmetByID)
	}
	leg := unmetByID[devLegacy]
	if leg.Reason != "agent_unsupported" || leg.AgentVersion == nil || *leg.AgentVersion != "0.2.0-pr1" || leg.AgentVersionCode == nil || *leg.AgentVersionCode != 8 {
		t.Fatalf("legacy unmet device = %+v", leg)
	}

	// Override package missing on matching model -> rejected even if another camera app is present.
	insertApp(devOfflineFresh, "com.other.camera", false, &boolTrue, []string{"camera"}, nil, now.Add(-23*time.Hour))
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

	// 3. apps.blocked filtering: blocked_by_apps_rule when only candidate is blocked; passes when another candidate exists.
	insertApp(devOnline, "com.blocked.notes", false, &boolTrue, []string{"notes"}, nil, now.Add(-5*time.Minute))
	blockedNotesReport, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, []byte(`{"apps":{"blocked":["com.blocked.notes"]},"kiosk":{"items":[{"type":"category","category":"notes"}]}}`), now)
	if err != nil {
		t.Fatalf("preflight blocked notes: %v", err)
	}
	foundBlockedNotes := false
	for _, u := range blockedNotesReport.UnmetDevices {
		if u.DeviceID == devOnline && len(u.UnmetItems) == 1 && u.UnmetItems[0].Reason == "blocked_by_apps_rule" {
			foundBlockedNotes = true
		}
	}
	if !foundBlockedNotes {
		t.Fatalf("expected blocked_by_apps_rule on devOnline, got %+v", blockedNotesReport.UnmetDevices)
	}

	// 4. Deterministic tie-break parity (is_system DESC, packageName ASC; default_categories packageName ASC).
	if pkg, reason, _ := resolveDeviceCategoryPackage(&preflightDeviceState{
		apps: map[string]preflightAppRow{
			"com.a.user":   {isSystem: false, launchable: &boolTrue, categories: []string{"notes"}},
			"com.z.system": {isSystem: true, launchable: &boolTrue, categories: []string{"notes"}},
		},
	}, "notes", nil, map[string]bool{}); reason != "" || pkg != "com.z.system" {
		t.Fatalf("system tie-break = (%q, %q), want com.z.system", pkg, reason)
	}
	if pkg, reason, _ := resolveDeviceCategoryPackage(&preflightDeviceState{
		apps: map[string]preflightAppRow{
			"com.b.def": {isSystem: true, launchable: &boolTrue, categories: []string{"notes"}, defaultCategories: []string{"notes"}},
			"com.a.def": {isSystem: false, launchable: &boolTrue, categories: []string{"notes"}, defaultCategories: []string{"notes"}},
		},
	}, "notes", nil, map[string]bool{}); reason != "" || pkg != "com.a.def" {
		t.Fatalf("default tie-break = (%q, %q), want com.a.def", pkg, reason)
	}

	// 5. Legacy allowlist compatibility: package-only items without allowlist still blocked by mismatch while devLegacy lacks cap,
	//    and devLegacy MUST appear in UnmetDevices with agent_unsupported across all Stage 2 policy shapes.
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
	}
	insertApp(devLegacy, "com.sli.qc", false, &boolTrue, nil, nil, now.Add(-10*time.Minute))
	for _, stage2Rule := range []string{
		`{"kiosk":{"items":[{"type":"category","category":"camera"}]}}`,
		`{"kiosk":{"items":[{"type":"category","category":"camera"}],"layout":{"mode":"single"}}}`,
		`{"kiosk":{"items":[{"type":"category","category":"camera"}],"model_overrides":[{"manufacturer":"Zebra Technologies","model":"TC52","category":"camera","package":"com.zebra.cam"}]}}`,
		`{"kiosk":{"allowlist":["id.cendoryx.agent","com.sli.qc"],"items":[{"type":"category","category":"camera"},{"type":"package","package":"com.sli.qc"}]}}`,
		`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}]}}`,
	} {
		rep, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, []byte(stage2Rule), now)
		if err != nil {
			t.Fatalf("stage2 unsupported check %s: %v", stage2Rule, err)
		}
		if rep.Ready {
			t.Fatalf("stage2 %s unexpectedly ready while devLegacy lacks cap: %+v", stage2Rule, rep)
		}
		var foundLegacy *KioskPreflightUnmetDevice
		for i := range rep.UnmetDevices {
			if rep.UnmetDevices[i].DeviceID == devLegacy {
				foundLegacy = &rep.UnmetDevices[i]
				break
			}
		}
		if foundLegacy == nil || foundLegacy.Reason != "agent_unsupported" ||
			foundLegacy.AgentVersion == nil || *foundLegacy.AgentVersion != "0.2.0-pr1" ||
			foundLegacy.AgentVersionCode == nil || *foundLegacy.AgentVersionCode != 8 {
			t.Fatalf("stage2 %s missing agent_unsupported for devLegacy: %+v", stage2Rule, rep.UnmetDevices)
		}
	}

	// {"kiosk":{"items":[]}} WITHOUT allowlist requires PR2 (pre-PR1 agents reject kiosk rules without
	// "allowlist"), so it MUST block while devLegacy lacks kiosk_categories_v1; explicit allowlist: []
	// remains safe for ALL agents (pre-PR1, PR1, PR2).
	curPreClear, err := f.app.GetPolicy(ctx, probeTenantA, f.policyA)
	if err != nil {
		t.Fatal(err)
	}
	clearDraft, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, curPreClear.Policy.Revision, []byte(`{"kiosk":{"items":[]}}`), now, f.actor)
	if err != nil {
		t.Fatalf("save items:[] without allowlist: %v", err)
	}
	clearRep, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, nil, now)
	if err != nil || clearRep.Ready || clearRep.PublishBlockedReason != PublishBlockedAgentUpgradeRequired {
		t.Fatalf("items:[] without allowlist preflight with devLegacy = %+v (%v), want agent_upgrade_required", clearRep, err)
	}
	var foundLegacyClear bool
	for _, u := range clearRep.UnmetDevices {
		if u.DeviceID == devLegacy && u.Reason == "agent_unsupported" {
			foundLegacyClear = true
		}
	}
	if !foundLegacyClear {
		t.Fatalf("items:[] without allowlist missing agent_unsupported for devLegacy: %+v", clearRep.UnmetDevices)
	}
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, clearDraft.Policy.Revision, now, f.actor); !errors.As(err, &pfErr) || pfErr.Report.PublishBlockedReason != PublishBlockedAgentUpgradeRequired {
		t.Fatalf("publish items:[] without allowlist with devLegacy err = %v, want agent_upgrade_required", err)
	}

	for _, safeClearRules := range []string{
		`{"kiosk":{"allowlist":[],"items":[]}}`,
		`{"kiosk":{"allowlist":[]}}`,
	} {
		curClear, err := f.app.GetPolicy(ctx, probeTenantA, f.policyA)
		if err != nil {
			t.Fatal(err)
		}
		dClear, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, curClear.Policy.Revision, []byte(safeClearRules), now, f.actor)
		if err != nil {
			t.Fatalf("save %s: %v", safeClearRules, err)
		}
		repClear, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, nil, now)
		if err != nil || !repClear.Ready || repClear.PublishBlockedReason != "" || len(repClear.UnmetDevices) != 0 {
			t.Fatalf("preflight %s with devLegacy = %+v (%v), want ready=true", safeClearRules, repClear, err)
		}
		if pubClear, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, dClear.Policy.Revision, now, f.actor); err != nil || pubClear.Policy.PublishedVersion == nil {
			t.Fatalf("publish %s with devLegacy failed: %v", safeClearRules, err)
		}
	}

	// 6. Upgrade devLegacy + give fresh inventory to all devices -> items:[] without allowlist and category policy both pass & publish!
	mustExec(t, f.mig, `UPDATE device SET agent_capabilities = $2, agent_version = '0.3.0', agent_version_code = 9 WHERE id = $1`, devLegacy, pr2Caps)
	if repPR2Clear, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, []byte(`{"kiosk":{"items":[]}}`), now); err != nil || !repPR2Clear.Ready || repPR2Clear.PublishBlockedReason != "" || len(repPR2Clear.UnmetDevices) != 0 {
		t.Fatalf("items:[] without allowlist preflight after PR2 upgrade = %+v (%v), want ready=true", repPR2Clear, err)
	}
	insertApp(devOfflineStale, "com.sec.android.app.camera", true, &boolTrue, []string{"camera"}, nil, now.Add(-1*time.Hour))
	insertApp(devOfflineStale, "com.sli.qc", false, &boolTrue, nil, nil, now.Add(-1*time.Hour))
	insertApp(devNoInv, "com.sec.android.app.camera", true, &boolTrue, []string{"camera"}, nil, now.Add(-1*time.Hour))
	insertApp(devNoInv, "com.sli.qc", false, &boolTrue, nil, nil, now.Add(-1*time.Hour))
	insertApp(devLegacy, "com.sli.qc", false, &boolTrue, nil, nil, now.Add(-1*time.Hour))

	// Mixed category + package + single mode with 1 category item (without allowlist) both succeed!
	for _, okCatRules := range []string{
		`{"kiosk":{"items":[{"type":"category","category":"camera"}],"layout":{"mode":"single"}}}`,
		`{"kiosk":{"allowlist":["id.cendoryx.agent","com.sli.qc"],"items":[{"type":"category","category":"camera"},{"type":"package","package":"com.sli.qc"}],"model_overrides":[{"manufacturer":"Zebra Technologies","model":"TC52","category":"camera","package":"com.zebra.cam"}]}}`,
	} {
		cur, err := f.app.GetPolicy(ctx, probeTenantA, f.policyA)
		if err != nil {
			t.Fatal(err)
		}
		d, err = f.app.SaveDraft(ctx, probeTenantA, f.policyA, cur.Policy.Revision, []byte(okCatRules), now, f.actor)
		if err != nil {
			t.Fatalf("save %s: %v", okCatRules, err)
		}
		rep, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, nil, now)
		if err != nil {
			t.Fatalf("preflight %s: %v", okCatRules, err)
		}
		if !rep.Ready || rep.SatisfiedCount != 5 || rep.OfflineCachedCount != 2 {
			t.Fatalf("ready preflight %s = %+v", okCatRules, rep)
		}
		pub, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor)
		if err != nil || pub.Policy.PublishedVersion == nil {
			t.Fatalf("publish %s failed: %v", okCatRules, err)
		}
	}

	// 7. Rollback without APK downgrade: republish package-only allowlist policy or explicit clear kiosk.
	for _, rollbackRules := range []string{
		`{"kiosk":{"allowlist":["id.cendoryx.agent","com.sli.qc"],"items":[{"type":"package","package":"com.sli.qc"}]}}`,
		`{"kiosk":{"allowlist":["id.cendoryx.agent","com.sli.qc"]}}`,
		`{"kiosk":{"allowlist":["id.cendoryx.agent"]}}`,
		`{"kiosk":{"allowlist":[],"items":[]}}`,
		`{"kiosk":{"items":[]}}`,
		`{"kiosk":{"allowlist":[]}}`,
	} {
		cur, err := f.app.GetPolicy(ctx, probeTenantA, f.policyA)
		if err != nil {
			t.Fatal(err)
		}
		d, err = f.app.SaveDraft(ctx, probeTenantA, f.policyA, cur.Policy.Revision, []byte(rollbackRules), now, f.actor)
		if err != nil {
			t.Fatalf("save rollback %s: %v", rollbackRules, err)
		}
		pub, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor)
		if err != nil || pub.Policy.PublishedVersion == nil {
			t.Fatalf("publish rollback %s failed: %v", rollbackRules, err)
		}
	}

	// 8. Stage 2 launchable IS NULL parity: manual package and model_overrides with launchable = NULL
	//    MUST be rejected (ready=false, publish returns KioskPreflightError/422) when Stage 2 is required,
	//    while legacy allowlist-only continues to accept launchable = NULL.
	insertApp(devOnline, "com.sli.qc", false, nil, nil, nil, now.Add(-5*time.Minute))
	insertApp(devOfflineFresh, "com.zebra.cam", false, nil, nil, nil, now.Add(-1*time.Hour))

	for _, tc := range []struct {
		name  string
		rules string
		devID string
		pkg   string
	}{
		{
			name:  "manual package mixed with category",
			rules: `{"kiosk":{"items":[{"type":"category","category":"camera"},{"type":"package","package":"com.sli.qc"}]}}`,
			devID: devOnline,
			pkg:   "com.sli.qc",
		},
		{
			name:  "manual package-only without allowlist",
			rules: `{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}]}}`,
			devID: devOnline,
			pkg:   "com.sli.qc",
		},
		{
			name:  "model_overrides target with launchable NULL",
			rules: `{"kiosk":{"items":[{"type":"category","category":"camera"}],"model_overrides":[{"manufacturer":"Zebra Technologies","model":"TC52","category":"camera","package":"com.zebra.cam"}]}}`,
			devID: devOfflineFresh,
			pkg:   "com.zebra.cam",
		},
	} {
		cur, err := f.app.GetPolicy(ctx, probeTenantA, f.policyA)
		if err != nil {
			t.Fatal(err)
		}
		d, err = f.app.SaveDraft(ctx, probeTenantA, f.policyA, cur.Policy.Revision, []byte(tc.rules), now, f.actor)
		if err != nil {
			t.Fatalf("%s save draft: %v", tc.name, err)
		}
		rep, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, nil, now)
		if err != nil {
			t.Fatalf("%s preflight: %v", tc.name, err)
		}
		if rep.Ready {
			t.Fatalf("%s unexpectedly ready with launchable IS NULL: %+v", tc.name, rep)
		}
		matched := false
		for _, u := range rep.UnmetDevices {
			if u.DeviceID == tc.devID {
				for _, item := range u.UnmetItems {
					if item.Package == tc.pkg && item.Reason == "not_launchable" {
						matched = true
					}
				}
			}
		}
		if !matched {
			t.Fatalf("%s missing not_launchable for %s (%s): %+v", tc.name, tc.devID, tc.pkg, rep.UnmetDevices)
		}
		var nullLaunchErr *KioskPreflightError
		if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor); !errors.As(err, &nullLaunchErr) {
			t.Fatalf("%s publish err = %v, want *KioskPreflightError", tc.name, err)
		}
	}

	// Legacy allowlist-only policy MUST still accept launchable = NULL.
	cur, err := f.app.GetPolicy(ctx, probeTenantA, f.policyA)
	if err != nil {
		t.Fatal(err)
	}
	d, err = f.app.SaveDraft(ctx, probeTenantA, f.policyA, cur.Policy.Revision, []byte(`{"kiosk":{"allowlist":["id.cendoryx.agent","com.sli.qc"]}}`), now, f.actor)
	if err != nil {
		t.Fatalf("save legacy allowlist with launchable NULL: %v", err)
	}
	legacyRep, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, nil, now)
	if err != nil || !legacyRep.Ready {
		t.Fatalf("legacy allowlist with launchable NULL = %+v (%v), want ready=true", legacyRep, err)
	}
	if pub, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor); err != nil || pub.Policy.PublishedVersion == nil {
		t.Fatalf("publish legacy allowlist with launchable NULL failed: %v", err)
	}
}

func TestKioskPrerequisitePreflightPublishHydrateAndRevoke(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	now := time.Now().UTC().Truncate(time.Microsecond)

	var realAdminID string
	if err := f.mig.pool.QueryRow(ctx, "SELECT id::text FROM admin_user WHERE tenant_id = $1::uuid LIMIT 1", probeTenantA).Scan(&realAdminID); err != nil {
		t.Fatalf("find admin user: %v", err)
	}
	adminActor := AuditActor{Kind: "admin", Identifier: f.actor.Identifier, ID: realAdminID}

	minSDK28 := 28
	targetSDK34 := 34
	certHex := strings.Repeat("12", 32)
	scheme3 := 3
	launchTrue := true
	launchFalse := false

	// Create releases in tenant A and tenant B.
	relOK, err := f.app.CreateAPKRelease(ctx, APKRelease{
		TenantID: probeTenantA, Package: "com.sli.qc", VersionName: "2.0.0", VersionCode: 20,
		SHA256: strings.Repeat("aa", 32), SizeBytes: 10 << 20, StoredName: "qc20.apk", Channel: "stable",
		MinSDK: &minSDK28, TargetSDK: &targetSDK34, SupportedABIs: []string{"arm64-v8a"},
		SigningCertSHA256: &certHex, SignatureScheme: &scheme3, HasLauncherActivity: &launchTrue,
	}, adminActor, now)
	if err != nil {
		t.Fatalf("create relOK: %v", err)
	}
	relNonLaunch, err := f.app.CreateAPKRelease(ctx, APKRelease{
		TenantID: probeTenantA, Package: "com.sli.service", VersionName: "1.0.0", VersionCode: 5,
		SHA256: strings.Repeat("bb", 32), SizeBytes: 1 << 20, StoredName: "svc.apk", Channel: "stable",
		MinSDK: &minSDK28, TargetSDK: &targetSDK34, SupportedABIs: []string{"arm64-v8a"},
		SigningCertSHA256: &certHex, SignatureScheme: &scheme3, HasLauncherActivity: &launchFalse,
	}, adminActor, now)
	if err != nil {
		t.Fatalf("create relNonLaunch: %v", err)
	}
	relForeign, err := f.app.CreateAPKRelease(ctx, APKRelease{
		TenantID: probeTenantB, Package: "com.sli.qc", VersionName: "2.0.0", VersionCode: 20,
		SHA256: strings.Repeat("cc", 32), SizeBytes: 1 << 20, StoredName: "foreign.apk", Channel: "stable",
		MinSDK: &minSDK28, TargetSDK: &targetSDK34, SupportedABIs: []string{"arm64-v8a"},
		SigningCertSHA256: &certHex, SignatureScheme: &scheme3, HasLauncherActivity: &launchTrue,
	}, adminActor, now)
	if err != nil {
		t.Fatalf("create relForeign: %v", err)
	}
	defer func() {
		_, _ = f.mig.pool.Exec(context.Background(), "DELETE FROM apk_release WHERE id IN ($1::uuid, $2::uuid, $3::uuid)", relOK.ID, relNonLaunch.ID, relForeign.ID)
	}()

	if _, err := f.app.UpdateAPKReleaseKioskApproval(ctx, probeTenantB, relForeign.ID, true, nil, adminActor, now); err != nil {
		t.Fatalf("approve foreign: %v", err)
	}

	// Helper to insert a test device in groupA.
	insertDev := func(tag string, caps []string, sdk *int, abis []string, freeBytes *int64) string {
		var devID string
		err := f.mig.pool.QueryRow(ctx, `INSERT INTO device
			(id, tenant_id, site_id, group_id, platform, serial_number, manufacturer, model,
			 agent_version, agent_version_code, agent_capabilities, sdk_int, supported_abis, storage_free_bytes, last_seen_at, device_key)
			VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4, 'Zebra', 'TC52',
			        '0.3.0', 10, $5, $6, $7, $8, $9, $10)
			RETURNING id::text`,
			probeTenantA, f.sites[0], f.groupA, tag, caps, sdk, abis, freeBytes, now, "key-"+tag).Scan(&devID)
		if err != nil {
			t.Fatalf("insert device %s: %v", tag, err)
		}
		_, _ = f.mig.pool.Exec(ctx, `INSERT INTO device_app
			(id, tenant_id, device_id, package_name, version_name, version_code, is_system, label, launchable, categories, default_categories, reported_at)
			VALUES (gen_random_uuid(), $1, $2, 'com.android.settings', '1.0', 1, true, 'Settings', false, '{}', '{}', $3)`,
			probeTenantA, devID, now)
		return devID
	}

	var createdDevs []string
	defer func() {
		for _, id := range createdDevs {
			_, _ = f.mig.pool.Exec(context.Background(), "DELETE FROM device_app WHERE device_id = $1::uuid", id)
			_, _ = f.mig.pool.Exec(context.Background(), "DELETE FROM device WHERE id = $1::uuid", id)
		}
	}()

	// SaveDraft rejects unapproved, non-launchable, and cross-tenant releases.
	cur, _ := f.app.GetPolicy(ctx, probeTenantA, f.policyA)
	for _, badRules := range []string{
		fmt.Sprintf(`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}],"prerequisites":[{"for_type":"package","package":"com.sli.qc","release_id":%q}]}}`, relForeign.ID),
		fmt.Sprintf(`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}],"prerequisites":[{"for_type":"package","package":"com.sli.qc","release_id":%q}]}}`, relOK.ID),
		fmt.Sprintf(`{"kiosk":{"items":[{"type":"package","package":"com.sli.service"}],"prerequisites":[{"for_type":"package","package":"com.sli.service","release_id":%q}]}}`, relNonLaunch.ID),
	} {
		if _, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, cur.Policy.Revision, []byte(badRules), now, adminActor); !errors.As(err, new(*PolicyRulesError)) {
			t.Fatalf("SaveDraft(%s) err = %v, want *PolicyRulesError", badRules, err)
		}
	}

	// Approve relOK now.
	if _, err := f.app.UpdateAPKReleaseKioskApproval(ctx, probeTenantA, relOK.ID, true, nil, adminActor, now); err != nil {
		t.Fatalf("approve relOK: %v", err)
	}

	rulesJSON := fmt.Sprintf(`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}],"prerequisites":[{"for_type":"package","package":"com.sli.qc","release_id":%q}]}}`, relOK.ID)
	d, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, cur.Policy.Revision, []byte(rulesJSON), now, adminActor)
	if err != nil {
		t.Fatalf("SaveDraft approved: %v", err)
	}

	// Add an incompatible device (SDK 26 < min_sdk 28, wrong ABI, low storage) and check preflight rejections.
	sdk26 := 26
	sdk33 := 33
	lowStorage := int64(20 << 20)
	highStorage := int64(500 << 20)
	devBadSDK := insertDev(f.tag+"-sdk", []string{KioskCapabilityCategoriesV1, KioskCapabilityPrereqInstallV1, KioskCapabilitySingleV1}, &sdk26, []string{"arm64-v8a"}, &highStorage)
	devBadABI := insertDev(f.tag+"-abi", []string{KioskCapabilityCategoriesV1, KioskCapabilityPrereqInstallV1, KioskCapabilitySingleV1}, &sdk33, []string{"armeabi-v7a"}, &highStorage)
	devLowDisk := insertDev(f.tag+"-disk", []string{KioskCapabilityCategoriesV1, KioskCapabilityPrereqInstallV1, KioskCapabilitySingleV1}, &sdk33, []string{"arm64-v8a"}, &lowStorage)
	devOldCap := insertDev(f.tag+"-cap", []string{KioskCapabilityCategoriesV1}, &sdk33, []string{"arm64-v8a"}, &highStorage)
	devReady := insertDev(f.tag+"-ok", []string{KioskCapabilityCategoriesV1, KioskCapabilityPrereqInstallV1, KioskCapabilitySingleV1}, &sdk33, []string{"arm64-v8a"}, &highStorage)
	createdDevs = append(createdDevs, devBadSDK, devBadABI, devLowDisk, devOldCap, devReady)

	rep, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, nil, now)
	if err != nil {
		t.Fatalf("preflight: %v", err)
	}
	if rep.Ready || rep.PendingInstallCount != 1 || len(rep.PlannedInstalls) != 1 || rep.PlannedInstalls[0].DeviceID != devReady {
		t.Fatalf("preflight = %+v", rep)
	}
	reasonsByDev := map[string]string{}
	for _, u := range rep.UnmetDevices {
		if len(u.UnmetItems) > 0 {
			reasonsByDev[u.DeviceID] = u.UnmetItems[0].Reason
		}
	}
	if reasonsByDev[devBadSDK] != "incompatible_sdk" || reasonsByDev[devBadABI] != "incompatible_abi" ||
		reasonsByDev[devLowDisk] != "insufficient_storage" || reasonsByDev[devOldCap] != "agent_unsupported" {
		t.Fatalf("unmet reasons = %+v", reasonsByDev)
	}
	var pfErr *KioskPreflightError
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, adminActor); !errors.As(err, &pfErr) {
		t.Fatalf("publish with incompatible devices err = %v, want *KioskPreflightError", err)
	}

	// Remove incompatible devices so only devReady remains, then publish succeeds.
	for _, id := range []string{devBadSDK, devBadABI, devLowDisk, devOldCap} {
		_, _ = f.mig.pool.Exec(ctx, "DELETE FROM device_app WHERE device_id = $1::uuid", id)
		_, _ = f.mig.pool.Exec(ctx, "DELETE FROM device WHERE id = $1::uuid", id)
	}
	pub, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, adminActor)
	if err != nil || pub.Policy.PublishedVersion == nil {
		t.Fatalf("publish ready: %v", err)
	}

	// GET /v1/agent/policy hydrates approved=true + valid URL.
	pol, err := f.app.PublishedPolicyForGroup(ctx, probeTenantA, f.groupA)
	if err != nil {
		t.Fatalf("PublishedPolicyForGroup: %v", err)
	}
	if len(pol.KioskPrerequisites) != 1 || !pol.KioskPrerequisites[0].Approved || pol.KioskPrerequisites[0].URL != "/v1/agent/apps/"+relOK.ID+"/apk" {
		t.Fatalf("hydrated prereqs = %+v", pol.KioskPrerequisites)
	}

	// Revoke approval post-publish -> PublishedPolicyForGroup still emits entry with approved=false and empty URL.
	if _, err := f.app.UpdateAPKReleaseKioskApproval(ctx, probeTenantA, relOK.ID, false, nil, adminActor, now.Add(time.Minute)); err != nil {
		t.Fatalf("revoke relOK: %v", err)
	}
	polAfterRevoke, err := f.app.PublishedPolicyForGroup(ctx, probeTenantA, f.groupA)
	if err != nil {
		t.Fatalf("PublishedPolicyForGroup after revoke: %v", err)
	}
	if len(polAfterRevoke.KioskPrerequisites) != 1 || polAfterRevoke.KioskPrerequisites[0].Approved || polAfterRevoke.KioskPrerequisites[0].URL != "" {
		t.Fatalf("revoked hydrated prereqs = %+v", polAfterRevoke.KioskPrerequisites)
	}
}
