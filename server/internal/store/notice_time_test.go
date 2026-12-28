package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Messages and alert summaries read on the site's clock, including the ones about no handset
// (licence, backup), which used to fall back to UTC.
func TestNoticeTimesUseSiteClock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := openReleaseProbe(t, ctx)
	id := r.enroll("phone", "android").DeviceID
	r.app.SetAlertDelivery(AlertDelivery{EmailTransport: true})
	defer ownRecipients(t, r.mig, probeTenantA, "ops@example.test", "-1002")()

	// Every site of the tenant on one zone that is neither UTC nor the WIB fallback.
	rows, err := r.mig.pool.Query(ctx, "SELECT id::text, time_zone FROM site WHERE tenant_id = $1::uuid", probeTenantA)
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]string{}
	for rows.Next() {
		var site, zone string
		if err := rows.Scan(&site, &zone); err != nil {
			t.Fatal(err)
		}
		old[site] = zone
	}
	rows.Close()
	mustExec(t, r.mig, "UPDATE site SET time_zone = 'Asia/Makassar' WHERE tenant_id = $1::uuid", probeTenantA)
	defer func() {
		for site, zone := range old {
			mustExec(t, r.mig, "UPDATE site SET time_zone = $2 WHERE id = $1::uuid", site, zone)
		}
	}()

	now := time.Now().UTC()
	// The licence alert reaches every tenant and has no device to be cleaned up with.
	defer func() {
		mustExec(t, r.mig, "DELETE FROM alert_notification WHERE alert_id IN (SELECT id FROM alert WHERE raised_at >= $1)", now.Add(-time.Second))
		mustExec(t, r.mig, "DELETE FROM alert WHERE raised_at >= $1", now.Add(-time.Second))
	}()
	if err := r.app.RaiseLicenseOfflineAlert(ctx, now); err != nil {
		t.Fatal(err)
	}
	var body string
	if err := r.mig.pool.QueryRow(ctx, `SELECT n.body FROM alert_notification n JOIN alert a ON a.id = n.alert_id
		 WHERE a.tenant_id = $1::uuid AND a.type = 'license.server_unreachable' AND a.raised_at >= $2
		 ORDER BY n.created_at DESC LIMIT 1`, probeTenantA, now.Add(-time.Second)).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, " WITA") || strings.Contains(body, "UTC") {
		t.Errorf("licence message is not on the site clock:\n%s", body)
	}

	mustExec(t, r.mig, "UPDATE device SET last_seen_at = $2 WHERE id = $1::uuid", id, now.Add(-3*time.Hour))
	if _, err := r.app.DeriveConditionAlerts(ctx, probeTenantA, now); err != nil {
		t.Fatal(err)
	}
	var summary string
	if err := r.mig.pool.QueryRow(ctx, "SELECT summary FROM alert WHERE device_id = $1::uuid AND type = 'device.offline'", id).Scan(&summary); err != nil {
		t.Fatal(err)
	}
	want := now.Add(-3*time.Hour).In(time.FixedZone("WITA", 8*3600)).Format("2006-01-02 15:04") + " WITA"
	if !strings.Contains(summary, "offline since "+want) {
		t.Errorf("summary = %q, want time %q", summary, want)
	}
}
