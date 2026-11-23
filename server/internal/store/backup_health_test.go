package store

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestBackupHistoryAlertAndHealth(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	defer pApp.Close()

	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const summaryTag = "backup test failure marker 9912"
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, `DELETE FROM backup_run WHERE destination LIKE '/tmp/cdx-test-bk%'`)
		_, _ = pMig.pool.Exec(bg, `DELETE FROM alert_notification WHERE alert_id IN (SELECT id FROM alert WHERE type = 'backup.failed' AND summary = $1)`, summaryTag)
		_, _ = pMig.pool.Exec(bg, `DELETE FROM alert WHERE type = 'backup.failed' AND summary = $1`, summaryTag)
	}
	cleanup()
	defer cleanup()

	t0 := time.Now().UTC().Add(-2 * time.Minute)
	run, err := pApp.InsertBackupRun(ctx, BackupRun{
		Trigger:     "manual",
		Status:      "running",
		StartedAt:   t0,
		Destination: "/tmp/cdx-test-bk-1",
		TriggeredBy: "admin:owner@sinarlogam.example",
	})
	if err != nil {
		t.Fatalf("insert backup run: %v", err)
	}
	if run.ID == "" || run.Status != "running" {
		t.Fatalf("unexpected inserted run: %+v", run)
	}

	if err := pApp.FinishBackupRun(ctx, run.ID, "succeeded", "cendoryx-manual-20261123T000000Z.zip", 4096, "deadbeef", "", t0.Add(3*time.Second)); err != nil {
		t.Fatalf("finish backup run: %v", err)
	}

	runs, err := pApp.ListBackupRuns(ctx, 10)
	if err != nil {
		t.Fatalf("list backup runs: %v", err)
	}
	var found *BackupRun
	for i := range runs {
		if runs[i].ID == run.ID {
			found = &runs[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("run %s not in list", run.ID)
	}
	if found.Status != "succeeded" || found.SizeBytes != 4096 || found.SHA256 != "deadbeef" || found.FileName == "" || found.FinishedAt == nil {
		t.Fatalf("unexpected listed run: %+v", *found)
	}

	// Backup failure raises critical backup.failed alert + enqueues notification when transport is ready.
	pApp.SetAlertDelivery(AlertDelivery{EmailTo: "ops@example.test", EmailTransport: true})
	defer pApp.SetAlertDelivery(AlertDelivery{})
	if err := pApp.RaiseBackupFailedAlert(ctx, summaryTag, time.Now().UTC()); err != nil {
		t.Fatalf("raise backup failed alert: %v", err)
	}
	var alertCount, notifCount int
	if err := pMig.pool.QueryRow(ctx, `SELECT count(*) FROM alert WHERE tenant_id = $1::uuid AND type = 'backup.failed' AND severity = 'critical' AND summary = $2`, tenantA, summaryTag).Scan(&alertCount); err != nil {
		t.Fatalf("query alert: %v", err)
	}
	if alertCount != 1 {
		t.Fatalf("alertCount = %d, want 1", alertCount)
	}
	if err := pMig.pool.QueryRow(ctx, `SELECT count(*) FROM alert_notification n JOIN alert a ON a.id = n.alert_id WHERE a.tenant_id = $1::uuid AND a.type = 'backup.failed' AND a.summary = $2`, tenantA, summaryTag).Scan(&notifCount); err != nil {
		t.Fatalf("query notification: %v", err)
	}
	if notifCount < 1 {
		t.Fatalf("notifCount = %d, want >= 1", notifCount)
	}

	// Health metrics succeed as runtime role and report DB status + non-nil slices.
	health, err := pApp.InstanceHealthMetrics(ctx, time.Now().UTC())
	if err != nil {
		t.Fatalf("instance health metrics: %v", err)
	}
	if !health.DatabaseOK || health.AgentVersions == nil {
		t.Fatalf("unexpected health metrics: %+v", health)
	}
	if health.LastBackup == nil || health.LastBackup.ID == "" {
		t.Fatalf("expected last_backup in health metrics, got %+v", health)
	}
}
