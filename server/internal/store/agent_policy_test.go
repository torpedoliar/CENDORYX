package store

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

// The agent's read-only policy fetch (ADR 0036): only a published version is served, the
// newest one wins, a draft is never exposed, and another tenant sees nothing.
func TestPublishedPolicyForGroup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	now := time.Now().UTC().Truncate(time.Microsecond)
	rulesOf := func(pol PublishedPolicy, wantKey string, wantValue any) {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal(pol.Rules, &m); err != nil {
			t.Fatalf("rules are not a JSON object: %v (%s)", err, pol.Rules)
		}
		// Deep-compare on purpose: a rule value can be a JSON object, and comparing
		// interfaces that hold maps at runtime panics instead of failing the test.
		got, ok := m[wantKey]
		if !ok || !reflect.DeepEqual(got, wantValue) {
			t.Fatalf("rules = %v, want %s = %v", m, wantKey, wantValue)
		}
	}

	// A policy that was never published, and a draft that was saved but not published, are
	// both "nothing to apply": a draft must never reach an agent.
	if _, err := f.app.PublishedPolicyForGroup(ctx, probeTenantA, f.groupA); !errors.Is(err, ErrNoPublishedPolicy) {
		t.Fatalf("a fresh policy err = %v, want ErrNoPublishedPolicy", err)
	}
	d, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, 0, []byte(`{"camera":{"disabled":false}}`), now, f.actor)
	if err != nil {
		t.Fatalf("save draft: %v", err)
	}
	if _, err := f.app.PublishedPolicyForGroup(ctx, probeTenantA, f.groupA); !errors.Is(err, ErrNoPublishedPolicy) {
		t.Fatalf("a draft-only policy err = %v, want ErrNoPublishedPolicy", err)
	}

	// Publishing version 1 makes it readable, with its rules verbatim.
	if d, err = f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now, f.actor); err != nil {
		t.Fatalf("publish: %v", err)
	}
	pol, err := f.app.PublishedPolicyForGroup(ctx, probeTenantA, f.groupA)
	if err != nil {
		t.Fatalf("read published policy: %v (a missing SELECT grant or the RLS policy fails here)", err)
	}
	if pol.PolicyID != f.policyA || pol.Version != 1 {
		t.Fatalf("policy = %s version %d, want %s version 1", pol.PolicyID, pol.Version, f.policyA)
	}
	if delta := pol.PublishedAt.Sub(now); delta < -time.Second || delta > time.Second {
		t.Fatalf("published_at = %v, want about %v", pol.PublishedAt, now)
	}
	rulesOf(pol, "camera", map[string]any{"disabled": false})

	// A newer published version wins; a newer draft on top does not hide it.
	if d, err = f.app.SaveDraft(ctx, probeTenantA, f.policyA, d.Policy.Revision, []byte(`{"camera":{"disabled":true}}`), now.Add(time.Minute), f.actor); err != nil {
		t.Fatalf("save second draft: %v", err)
	}
	if d, err = f.app.PublishPolicy(ctx, probeTenantA, f.policyA, d.Policy.Revision, now.Add(time.Minute), f.actor); err != nil {
		t.Fatalf("publish second version: %v", err)
	}
	if pol, err = f.app.PublishedPolicyForGroup(ctx, probeTenantA, f.groupA); err != nil || pol.Version != 2 {
		t.Fatalf("newest published version = %+v, %v; want version 2", pol, err)
	}
	rulesOf(pol, "camera", map[string]any{"disabled": true})
	if _, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, d.Policy.Revision, []byte(`{"camera":{"disabled":false}}`), now.Add(2*time.Minute), f.actor); err != nil {
		t.Fatalf("save third draft: %v", err)
	}
	if pol, err = f.app.PublishedPolicyForGroup(ctx, probeTenantA, f.groupA); err != nil || pol.Version != 2 {
		t.Fatalf("an unpublished draft changed the answer: %+v, %v; want version 2", pol, err)
	}
	rulesOf(pol, "camera", map[string]any{"disabled": true})

	// Tenant isolation: B's published policy is invisible from A and the other way round.
	if d, err = f.app.SaveDraft(ctx, probeTenantB, f.policyB, 0, []byte(`{"camera":{"disabled":true}}`), now, f.actor); err != nil {
		t.Fatalf("save draft in tenant B: %v", err)
	}
	if _, err = f.app.PublishPolicy(ctx, probeTenantB, f.policyB, d.Policy.Revision, now, f.actor); err != nil {
		t.Fatalf("publish in tenant B: %v", err)
	}
	if _, err := f.app.PublishedPolicyForGroup(ctx, probeTenantA, f.groupB); !errors.Is(err, ErrNoPublishedPolicy) {
		t.Fatalf("tenant A read tenant B's group: err = %v, want ErrNoPublishedPolicy", err)
	}
	if _, err := f.app.PublishedPolicyForGroup(ctx, probeTenantB, f.groupA); !errors.Is(err, ErrNoPublishedPolicy) {
		t.Fatalf("tenant B read tenant A's group: err = %v, want ErrNoPublishedPolicy", err)
	}
	if _, err := f.app.PublishedPolicyForGroup(ctx, probeTenantB, f.groupB); err != nil {
		t.Fatalf("tenant B cannot read its own published policy: %v", err)
	}

	// A malformed group id is answered like "no policy", never with a SQL cast error.
	if _, err := f.app.PublishedPolicyForGroup(ctx, probeTenantA, "not-a-uuid"); !errors.Is(err, ErrNoPublishedPolicy) {
		t.Fatalf("malformed group err = %v, want ErrNoPublishedPolicy", err)
	}
}
