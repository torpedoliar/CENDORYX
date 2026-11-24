package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/managedconfig"
)

func TestManagedConfigDraftAndPublish(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	id := newProbeUUID(t)
	mustExec(t, f.mig, `INSERT INTO device (id,tenant_id,site_id,group_id,platform) VALUES ($1,$2,$3,$4,'android')`, id, probeTenantA, f.sites[0], f.groupA)
	t.Cleanup(func() { mustExec(t, f.mig, `DELETE FROM device WHERE id=$1`, id) })
	fields := []managedconfig.Field{{Key: "rows", Type: "bundle_array", Children: []managedconfig.Field{{Key: "enabled", Type: "bool"}}}}
	rev, err := managedconfig.Revision(fields)
	if err != nil {
		t.Fatal(err)
	}
	rule := managedconfig.Rule{Package: "com.example.oem", DeviceID: id, Revision: rev, Restrictions: json.RawMessage(`{"rows":[{"enabled":true}]}`)}
	rules, err := json.Marshal(map[string]managedconfig.Rule{"managed_config": rule})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.app.ReplaceManagedConfigSchemas(ctx, probeTenantA, id, []managedconfig.Schema{{Package: rule.Package, Fields: fields}}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	draft, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, 0, rules, now, f.actor)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.app.ReplaceManagedConfigSchemas(ctx, probeTenantA, id, []managedconfig.Schema{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, draft.Policy.Revision, now, f.actor); !errors.As(err, new(*PolicyRulesError)) {
		t.Fatalf("stale publish: %v", err)
	}
	if err := f.app.ReplaceManagedConfigSchemas(ctx, probeTenantA, id, []managedconfig.Schema{{Package: rule.Package, Fields: fields}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, draft.Policy.Revision, now, f.actor); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaSnapshotTenantScope(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	id := newProbeUUID(t)
	mustExec(t, f.mig, `INSERT INTO device (id,tenant_id,site_id,group_id,platform) VALUES ($1,$2,$3,$4,'android')`, id, probeTenantA, f.sites[0], f.groupA)
	t.Cleanup(func() { mustExec(t, f.mig, `DELETE FROM device WHERE id=$1`, id) })
	schemas := []managedconfig.Schema{{Package: "com.example.oem", Fields: []managedconfig.Field{{Key: "scanner", Type: "bundle", Children: []managedconfig.Field{{Key: "enabled", Type: "bool"}}}}}}
	if err := f.app.ReplaceManagedConfigSchemas(ctx, probeTenantB, id, schemas); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("foreign write: %v", err)
	}
	if err := f.app.ReplaceManagedConfigSchemas(ctx, probeTenantA, id, schemas); err != nil {
		t.Fatal(err)
	}
	rows, _, err := f.app.ListManagedConfigSchemas(ctx, probeTenantA, f.policyA, id, "")
	if err != nil || len(rows) != 1 || rows[0].Package != schemas[0].Package || len(rows[0].Revision) != 64 {
		t.Fatalf("list: %+v (%v)", rows, err)
	}
	if _, _, err := f.app.ListManagedConfigSchemas(ctx, probeTenantB, f.policyB, id, ""); !errors.Is(err, ErrPolicyNotFound) {
		t.Fatalf("foreign read: %v", err)
	}
	if err := f.app.ReplaceManagedConfigSchemas(ctx, probeTenantA, id, []managedconfig.Schema{}); err != nil {
		t.Fatal(err)
	}
	rows, _, err = f.app.ListManagedConfigSchemas(ctx, probeTenantA, f.policyA, id, "")
	if err != nil || len(rows) != 0 {
		t.Fatalf("empty snapshot: %+v (%v)", rows, err)
	}
}
