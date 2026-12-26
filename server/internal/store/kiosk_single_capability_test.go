package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A one-app kiosk on an app other than the agent is only held by an agent that reports
// kiosk_single_v1. Older agents (0.4.0) accept it and report it applied while nothing is
// pinned, so publishing it is refused the same way a category kiosk is.
func TestKioskSingleAppCapabilityPreflight(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = f.mig.pool.Exec(bg, "DELETE FROM device_app WHERE device_id IN (SELECT id FROM device WHERE group_id = $1)", f.groupA)
		_, _ = f.mig.pool.Exec(bg, "DELETE FROM device WHERE group_id = $1", f.groupA)
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	launchable := true

	insertDev := func(serial string, caps []string) string {
		id := newProbeUUID(t)
		if caps == nil {
			caps = []string{}
		}
		mustExec(t, f.mig, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, manufacturer, model, last_seen_at, enrolled_at, agent_capabilities, agent_version, agent_version_code)
			VALUES ($1, $2, $3, $4, 'android', $5, 'Samsung', 'SM-A52', $6, $6, $7, '0.4.0', 10)`,
			id, probeTenantA, f.sites[0], f.groupA, serial, now.Add(-time.Minute), caps)
		return id
	}
	insertApp := func(devID, pkg string) {
		mustExec(t, f.mig, `INSERT INTO device_app (id, tenant_id, device_id, package_name, is_system, reported_at, label, launchable, categories, default_categories)
			VALUES ($1, $2, $3, $4, false, $5, $4, $6, '{}', '{}')`,
			newProbeUUID(t), probeTenantA, devID, pkg, now.Add(-time.Minute), launchable)
	}

	legacy := insertDev(f.tag+"-LEGACY", []string{KioskCapabilityCategoriesV1})
	singleCap := insertDev(f.tag+"-SINGLE", []string{KioskCapabilityCategoriesV1, KioskCapabilitySingleV1})
	for _, dev := range []string{legacy, singleCap} {
		insertApp(dev, "com.sli.qc")
	}

	// Two rules that differ only in the app: the old agent blocks the first publish.
	const (
		singleQc    = `{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}],"allowlist":["com.sli.qc"]}}`
		singleOther = `{"kiosk":{"items":[{"type":"package","package":"com.other.app"}],"allowlist":["com.other.app"]}}`
	)
	// com.other.app is installed on both, so once the old agent reports kiosk_single_v1
	// nothing but the capability check can still block it.
	insertApp(legacy, "com.other.app")
	insertApp(singleCap, "com.other.app")

	saveDraft := func(rules string) int64 {
		cur, err := f.app.GetPolicy(ctx, probeTenantA, f.policyA)
		if err != nil {
			t.Fatal(err)
		}
		d, err := f.app.SaveDraft(ctx, probeTenantA, f.policyA, cur.Policy.Revision, []byte(rules), now, f.actor)
		if err != nil {
			t.Fatalf("save draft %s: %v", rules, err)
		}
		return d.Policy.Revision
	}
	legacyUnmet := func(rep KioskPreflightReport) bool {
		for _, u := range rep.UnmetDevices {
			if u.DeviceID == legacy && u.Reason == "agent_unsupported" && len(u.UnmetItems) == 1 && u.UnmetItems[0].Package == "com.sli.qc" {
				return true
			}
		}
		return false
	}
	// legacyUnsupported matches the old agent on any single-app kiosk, whatever the package.
	legacyUnsupported := func(rep KioskPreflightReport) bool {
		for _, u := range rep.UnmetDevices {
			if u.DeviceID == legacy && u.Reason == "agent_unsupported" {
				return true
			}
		}
		return false
	}

	// 1. The old agent blocks publishing: 422 carries its id and name.
	rev := saveDraft(singleQc)
	rep, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, nil, now)
	if err != nil {
		t.Fatalf("preflight single-app: %v", err)
	}
	if rep.Ready || rep.PublishBlockedReason != PublishBlockedAgentUpgradeRequired || len(rep.UnmetDevices) != 1 || !legacyUnmet(rep) {
		t.Fatalf("single-app preflight = %+v, want only the old agent unmet", rep)
	}
	if u := rep.UnmetDevices[0]; u.DeviceName != f.tag+"-LEGACY" || u.AgentVersion == nil || *u.AgentVersion != "0.4.0" {
		t.Fatalf("unmet device = %+v, want the old agent's id, name and version", u)
	}
	var pfErr *KioskPreflightError
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, rev, now, f.actor); !errors.As(err, &pfErr) ||
		pfErr.Report.PublishBlockedReason != PublishBlockedAgentUpgradeRequired || !legacyUnmet(pfErr.Report) {
		t.Fatalf("publish single-app with old agent err = %v", err)
	}

	// 2. The agent itself as the only app is not a single-app kiosk: it pins itself.
	rev = saveDraft(`{"kiosk":{"items":[{"type":"package","package":"id.cendoryx.agent"}],"allowlist":["id.cendoryx.agent"]}}`)
	if pub, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, rev, now, f.actor); err != nil || pub.Policy.PublishedVersion == nil {
		t.Fatalf("publish self-pin with old agent failed: %v", err)
	}

	// 3. New content is still refused for the old agent.
	rev = saveDraft(singleOther)
	if _, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, rev, now, f.actor); !errors.As(err, &pfErr) {
		t.Fatalf("publish changed single app with old agent err = %v, want refused", err)
	}

	// 4. Once the agent reports kiosk_single_v1, the same rule publishes.
	mustExec(t, f.mig, `UPDATE device SET agent_capabilities = $2 WHERE id = $1`,
		legacy, []string{KioskCapabilityCategoriesV1, KioskCapabilitySingleV1})
	if pub, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, rev, now, f.actor); err != nil || pub.Policy.PublishedVersion == nil {
		t.Fatalf("publish single app after upgrade failed: %v", err)
	}

	// 5. Republishing the same content (the old agent downgrades again) is not refused, and
	// the preflight lists the old agent as a warning (unmet_devices) without blocking.
	mustExec(t, f.mig, `UPDATE device SET agent_capabilities = $2 WHERE id = $1`, legacy, []string{KioskCapabilityCategoriesV1})
	rev = saveDraft(singleOther)
	warnRep, err := f.app.PreflightKiosk(ctx, probeTenantA, f.policyA, nil, now)
	if err != nil {
		t.Fatalf("republish preflight: %v", err)
	}
	if !warnRep.Ready || warnRep.PublishBlockedReason != "" {
		t.Fatalf("republish preflight = %+v, want ready without a blocking reason", warnRep)
	}
	if !legacyUnsupported(warnRep) {
		t.Fatalf("republish preflight must still list the old agent as a warning: %+v", warnRep.UnmetDevices)
	}
	if pub, err := f.app.PublishPolicy(ctx, probeTenantA, f.policyA, rev, now, f.actor); err != nil || pub.Policy.PublishedVersion == nil {
		t.Fatalf("republish unchanged single app with old agent failed: %v", err)
	}
}
