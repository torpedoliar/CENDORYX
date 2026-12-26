package store

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The audit read path runs as the least-privilege role: the SELECT grant must exist, and
// RLS must keep one tenant out of the other's trail even though the caller passes the id.
func TestListAuditEventsIsTenantScoped(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const tenantB = "00000000-0000-0000-0000-000000000012"
	const marker = "probe.audit.read"
	cleanup := func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM audit_event WHERE action = $1", marker)
	}
	cleanup()
	defer cleanup()
	seed := func(tenant, actor string, ago time.Duration) {
		_, err := pMig.pool.Exec(ctx, `INSERT INTO audit_event (id, tenant_id, device_id, actor_type, actor_identifier, action, details, occurred_at)
			VALUES (gen_random_uuid(), $1, NULL, 'admin', $2, $3, '{"probe":"yes"}'::jsonb, now() - $4::interval)`, tenant, actor, marker, ago.String())
		if err != nil {
			t.Fatalf("seed audit: %v", err)
		}
	}
	seed(tenantA, "older@example.com", 2*time.Minute)
	seed(tenantA, "newer@example.com", time.Minute)
	seed(tenantB, "other@example.com", 0)

	// The dev database may hold other rows for this tenant (a browser run, another test), so
	// assert isolation and ordering rather than a total count.
	page, err := pApp.ListAuditEvents(ctx, tenantA, AuditFilter{}, 1000, "")
	if err != nil {
		t.Fatalf("list tenant A: %v (a missing SELECT grant fails here)", err)
	}
	var olderAt, newerAt int = -1, -1
	for i, e := range page.Events {
		if e.TenantID != tenantA {
			t.Fatalf("tenant A listing leaked tenant %s", e.TenantID)
		}
		switch e.ActorIdentifier {
		case "older@example.com":
			olderAt = i
		case "newer@example.com":
			newerAt = i
		}
	}
	if olderAt < 0 || newerAt < 0 {
		t.Fatalf("probe rows missing: older=%d newer=%d", olderAt, newerAt)
	}
	if newerAt > olderAt {
		t.Fatalf("not newest first: newer at %d, older at %d", newerAt, olderAt)
	}
	if page.Events[newerAt].Details["probe"] != "yes" {
		t.Fatalf("details did not decode: %+v", page.Events[newerAt].Details)
	}

	first, err := pApp.ListAuditEvents(ctx, tenantA, AuditFilter{}, 1, "")
	if err != nil || len(first.Events) != 1 || first.NextToken == "" {
		t.Fatalf("first page: %d rows, token %q, err %v", len(first.Events), first.NextToken, err)
	}
	second, err := pApp.ListAuditEvents(ctx, tenantA, AuditFilter{}, 1, first.NextToken)
	if err != nil || len(second.Events) != 1 {
		t.Fatalf("second page: %d rows, err %v", len(second.Events), err)
	}
	if second.Events[0].ID == first.Events[0].ID {
		t.Fatal("pagination returned the same row twice")
	}

	other, err := pApp.ListAuditEvents(ctx, tenantB, AuditFilter{}, 20, "")
	if err != nil {
		t.Fatalf("list tenant B: %v", err)
	}
	for _, e := range other.Events {
		if e.TenantID != tenantB {
			t.Fatalf("tenant B listing leaked tenant %s", e.TenantID)
		}
	}
}

// 3-19: names come only from the caller's tenant, a deleted target keeps its id, the
// filters narrow the trail and paging does not shift when new events arrive.
func TestListAuditEventsNamesAndFilters(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := openReleaseProbe(t, ctx)
	device := r.enroll("phone", "android").DeviceID
	const gone = "99999999-9999-9999-9999-999999999999"
	var adminA, emailA, nameA, adminB, emailB string
	admin := func(tenant, label string, id, email, name *string) {
		t.Helper()
		if err := r.mig.pool.QueryRow(ctx, `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, role)
			VALUES (gen_random_uuid(), $1::uuid, $2, $3, 'x', 'viewer')
			RETURNING id::text, email, display_name`, tenant, label+"-"+r.tag+"@example.test", "Budi "+label).Scan(id, email, name); err != nil {
			t.Fatalf("seed admin: %v", err)
		}
		t.Cleanup(func() {
			_, _ = r.mig.pool.Exec(context.Background(), "DELETE FROM admin_user WHERE email = $1", *email)
		})
	}
	var nameB string
	admin(probeTenantA, "a", &adminA, &emailA, &nameA)
	admin("00000000-0000-0000-0000-000000000012", "b", &adminB, &emailB, &nameB)

	action := "probe.names." + r.tag
	t.Cleanup(func() {
		_, _ = r.mig.pool.Exec(context.Background(), "DELETE FROM audit_event WHERE action = $1", action)
	})
	base := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	seed := func(minute int, actorType, actor string, deviceID *string, details string) {
		t.Helper()
		mustExec(t, r.mig, `INSERT INTO audit_event (id, tenant_id, device_id, actor_type, actor_identifier, action, details, occurred_at)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, $6::jsonb, $7)`,
			probeTenantA, deviceID, actorType, actor, action, details, base.Add(time.Duration(minute)*time.Minute))
	}
	seed(1, "admin", emailA, &device, `{"actor_id":"`+adminA+`","group_id":"`+r.groupA+`","operator_id":"`+gone+`"}`)
	seed(2, "admin", emailA, nil, `{"target_admin_id":"`+adminB+`"}`) // no actor_id: matched by email
	seed(3, "admin", emailB, nil, `{"actor_id":"`+adminB+`"}`)        // another tenant's admin
	seed(4, "agent", "device:"+device, &device, `{"device_id":"`+device+`"}`)

	window := AuditFilter{From: base, To: base.Add(time.Hour)}
	list := func(f AuditFilter, size int, token string) AuditPage {
		t.Helper()
		page, err := r.app.ListAuditEvents(ctx, probeTenantA, f, size, token)
		if err != nil {
			t.Fatalf("list %+v: %v", f, err)
		}
		return page
	}
	all := list(window, 10, "").Events
	if len(all) != 4 {
		t.Fatalf("got %d events, want 4", len(all))
	}
	var groupName, serial string
	if err := r.mig.pool.QueryRow(ctx, `SELECT g.name, COALESCE(NULLIF(d.serial_number, ''), d.id::text)
		FROM device d JOIN device_group g ON g.id = d.group_id WHERE d.id = $1::uuid`, device).Scan(&groupName, &serial); err != nil {
		t.Fatal(err)
	}
	first := all[3]
	want := []AuditTarget{{"device", device, serial}, {"group", r.groupA, groupName}, {"operator", gone, ""}}
	if first.ActorName != nameA || !slices.Equal(first.Targets, want) {
		t.Fatalf("named = %q %+v, want %q %+v", first.ActorName, first.Targets, nameA, want)
	}
	if all[2].ActorName != nameA || !slices.Equal(all[2].Targets, []AuditTarget{{"admin", adminB, ""}}) {
		t.Fatalf("email match / foreign target = %q %+v", all[2].ActorName, all[2].Targets)
	}
	if all[1].ActorName != "" {
		t.Fatalf("another tenant's admin was named %q", all[1].ActorName)
	}
	if all[0].ActorName != serial {
		t.Fatalf("device actor = %q, want %q", all[0].ActorName, serial)
	}

	for label, c := range map[string]struct {
		f    AuditFilter
		want int
	}{
		"actor id":    {AuditFilter{Actor: adminA}, 1},
		"actor email": {AuditFilter{Actor: emailA}, 2},
		"device":      {AuditFilter{Target: strings.ToUpper(device)}, 2},
		"group":       {AuditFilter{Target: r.groupA}, 1},
		"deleted":     {AuditFilter{Target: gone}, 1},
		"dates":       {AuditFilter{From: base.Add(2 * time.Minute), To: base.Add(4 * time.Minute)}, 2},
	} {
		if c.f.From.IsZero() {
			c.f.From, c.f.To = window.From, window.To
		}
		if got := len(list(c.f, 10, "").Events); got != c.want {
			t.Errorf("%s: %d events, want %d", label, got, c.want)
		}
	}

	f := AuditFilter{Actor: emailA, From: window.From, To: window.To}
	page := list(f, 1, "")
	seed(30, "admin", emailA, nil, `{}`) // arrives between the two pages
	next := list(f, 1, page.NextToken)
	if len(next.Events) != 1 || next.Events[0].ID != first.ID || next.NextToken != "" {
		t.Fatalf("second page = %+v, token %q", next.Events, next.NextToken)
	}
	if _, err := r.app.ListAuditEvents(ctx, probeTenantA, f, 1, encodeToken(1)); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("an offset token = %v, want invalid token", err)
	}
}
