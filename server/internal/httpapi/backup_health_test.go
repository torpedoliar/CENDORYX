package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/backup"
	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeBackupRunner struct {
	running    bool
	defaultDir string
	run        store.BackupRun
	err        error
	calls      int
}

func (f *fakeBackupRunner) Running() bool              { return f.running }
func (f *fakeBackupRunner) DefaultDestination() string { return f.defaultDir }
func (f *fakeBackupRunner) RestoreInfo() backup.RestoreInfo {
	return backup.RestoreInfo{InstallKind: "docker", BootstrapIncluded: true}
}
func (f *fakeBackupRunner) RunNow(_ context.Context, trigger, triggeredBy string) (store.BackupRun, error) {
	f.calls++
	if f.err != nil {
		return f.run, f.err
	}
	r := f.run
	if r.Trigger == "" {
		r.Trigger = trigger
	}
	if r.TriggeredBy == "" {
		r.TriggeredBy = triggeredBy
	}
	return r, nil
}

type fakeBackupStore struct {
	runs []store.BackupRun
}

func (f *fakeBackupStore) ListBackupRuns(_ context.Context, _ int) ([]store.BackupRun, error) {
	return f.runs, nil
}

type fakeHealthReader struct {
	metrics store.InstanceHealthMetrics
	err     error
}

func (f *fakeHealthReader) InstanceHealthMetrics(_ context.Context, _ time.Time) (store.InstanceHealthMetrics, error) {
	return f.metrics, f.err
}

func TestBackupAndHealthRequireInstanceAdmin(t *testing.T) {
	h, c, _ := instanceSettingsServerWith(t, false, func(o *Options) {
		o.BackupRunner = &fakeBackupRunner{defaultDir: "/var/lib/cendoryx/backups"}
		o.BackupStore = &fakeBackupStore{}
		o.HealthReader = &fakeHealthReader{metrics: store.InstanceHealthMetrics{DatabaseOK: true, AgentVersions: []store.AgentVersionCount{}}}
	})
	for _, tc := range []struct{ method, path, origin string }{
		{http.MethodGet, "/v1/instance/backups", ""},
		{http.MethodPost, "/v1/instance/backups/run", "http://localhost:5173"},
		{http.MethodGet, "/v1/instance/health", ""},
	} {
		if rr := settingsDo(h, c, tc.method, tc.path, "", tc.origin); rr.Code != http.StatusForbidden {
			t.Errorf("%s %s without instance_admin = %d, want 403", tc.method, tc.path, rr.Code)
		}
	}
}

func TestBackupEndpointsAndHealthResponse(t *testing.T) {
	now := time.Date(2026, 11, 23, 2, 0, 0, 0, time.UTC)
	caExp := now.Add(365 * 24 * time.Hour)
	leafExp := now.Add(60 * 24 * time.Hour)
	runner := &fakeBackupRunner{
		defaultDir: t.TempDir(),
		run: store.BackupRun{
			ID: "run-1", Trigger: "manual", Status: "succeeded", StartedAt: now,
			Destination: "/tmp/backups", FileName: "cendoryx-manual.zip", SizeBytes: 1234, SHA256: "abcd",
		},
	}
	bStore := &fakeBackupStore{runs: []store.BackupRun{runner.run}}
	hReader := &fakeHealthReader{
		metrics: store.InstanceHealthMetrics{
			DatabaseOK:        true,
			DatabaseLatencyMS: 3,
			Notifications:     store.NotificationHealth{Queued: 2, Sending: 1, Failed: 0, Sent24h: 7},
			Devices:           store.DeviceHealthSummary{Total: 10, Online: 8, Offline: 1, NeverSeen: 1},
			AgentVersions:     []store.AgentVersionCount{{Version: "0.2.0", Count: 8}},
			LastBackup:        &runner.run,
		},
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	idHolder := &identity.Holder{}
	idHolder.Set(identity.Identity{
		ID:          "11111111-2222-4333-8444-555555555555",
		PublicKey:   pub,
		PrivateKey:  priv,
		Fingerprint: identity.Fingerprint(pub),
	})
	h, c, _ := instanceSettingsServerWith(t, true, func(o *Options) {
		o.BackupRunner = runner
		o.BackupStore = bStore
		o.HealthReader = hReader
		o.DiskPath = runner.defaultDir
		o.BuildInfo = &buildinfo.Info{Version: "0.2.0-test", Commit: "deadbeef1234", BuiltAt: "2026-11-23T07:00:00Z"}
		o.Identity = idHolder
		o.NetworkStatus = func() NetworkStatus {
			return NetworkStatus{ManagedPKI: true, ServerCANotAfter: &caExp, DeviceCANotAfter: &caExp, LeafNotAfter: &leafExp}
		}
	})

	// Public /v1/version works unauthenticated.
	verRec := httptest.NewRecorder()
	h.ServeHTTP(verRec, httptest.NewRequest(http.MethodGet, "/v1/version", nil))
	if verRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/version = %d %s", verRec.Code, verRec.Body.String())
	}
	var vi buildinfo.Info
	if err := json.Unmarshal(verRec.Body.Bytes(), &vi); err != nil || vi.Version != "0.2.0-test" || vi.Commit != "deadbeef1234" {
		t.Fatalf("version response = %s err=%v", verRec.Body.String(), err)
	}

	// List backups
	rr := settingsDo(h, c, http.MethodGet, "/v1/instance/backups", "", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET backups = %d %s", rr.Code, rr.Body.String())
	}
	var listResp backupsListResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &listResp); err != nil || len(listResp.Runs) != 1 || listResp.DefaultDir != runner.defaultDir || listResp.Restore == nil || listResp.Restore.InstallKind != "docker" {
		t.Fatalf("backups body = %s, err=%v", rr.Body.String(), err)
	}

	// Foreign origin blocked on POST /run
	if rr := settingsDo(h, c, http.MethodPost, "/v1/instance/backups/run", "", "https://evil.example"); rr.Code != http.StatusForbidden {
		t.Fatalf("foreign origin = %d, want 403", rr.Code)
	}

	// Manual run succeeds
	rr = settingsDo(h, c, http.MethodPost, "/v1/instance/backups/run", "", "http://localhost:5173")
	if rr.Code != http.StatusOK || runner.calls != 1 {
		t.Fatalf("POST run = %d calls=%d %s", rr.Code, runner.calls, rr.Body.String())
	}

	// Already running -> 409
	runner.err = backup.ErrAlreadyRunning
	if rr := settingsDo(h, c, http.MethodPost, "/v1/instance/backups/run", "", "http://localhost:5173"); rr.Code != http.StatusConflict {
		t.Fatalf("already running = %d, want 409", rr.Code)
	}

	// Backup failure -> 502 with sanitized reason
	runner.err = errors.New("disk full")
	runner.run = store.BackupRun{ID: "run-2", Trigger: "manual", Status: "failed", ErrorMessage: "disk full"}
	rr = settingsDo(h, c, http.MethodPost, "/v1/instance/backups/run", "", "http://localhost:5173")
	if rr.Code != http.StatusBadGateway || !strings.Contains(rr.Body.String(), "disk full") {
		t.Fatalf("failed run = %d %s", rr.Code, rr.Body.String())
	}

	// Settings patch accepts backup fields and hides passphrase
	rr = settingsDo(h, c, http.MethodPut, "/v1/instance/settings",
		`{"backup_enabled":true,"backup_time":"04:30","backup_retention_count":7,"backup_passphrase":"top-secret-backup-pass"}`, "http://localhost:5173")
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT backup settings = %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "top-secret") || !strings.Contains(rr.Body.String(), `"backup_passphrase_set":true`) {
		t.Fatalf("PUT response = %s", rr.Body.String())
	}

	// Health endpoint returns DB, disk, certs, queue, devices, agent versions, last backup, build and identity
	rr = settingsDo(h, c, http.MethodGet, "/v1/instance/health", "", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET health = %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "private") {
		t.Fatalf("health payload leaked private key: %s", rr.Body.String())
	}
	var hr instanceHealthResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &hr); err != nil {
		t.Fatalf("unmarshal health: %v", err)
	}
	if !hr.Database.OK || hr.Disk.TotalBytes == 0 || !hr.Certificates.ManagedPKI || hr.Certificates.LeafNotAfter == nil ||
		hr.Notifications.Queued != 2 || hr.Devices.Online != 8 || len(hr.AgentVersions) != 1 || hr.LastBackup == nil ||
		hr.Build.Version != "0.2.0-test" || hr.Identity == nil || hr.Identity.InstanceID != "11111111-2222-4333-8444-555555555555" ||
		len(hr.Identity.KeyFingerprint) != 64 || hr.Identity.PublicKey == "" {
		t.Fatalf("unexpected health payload: %+v", hr)
	}
}

func TestInstanceHealthIncludesProvisioningReadiness(t *testing.T) {
	hReader := &fakeHealthReader{
		metrics: store.InstanceHealthMetrics{DatabaseOK: true, AgentVersions: []store.AgentVersionCount{}},
	}

	// Misconfigured: localhost agent URL and no APK.
	hBad, cBad, _ := instanceSettingsServerWith(t, true, func(o *Options) {
		o.HealthReader = hReader
		o.AgentPublicURL = "https://localhost:8443"
		o.AgentSPKIPins = []string{"pin-1"}
	})
	rrBad := settingsDo(hBad, cBad, http.MethodGet, "/v1/instance/health", "", "")
	if rrBad.Code != http.StatusOK {
		t.Fatalf("GET health (bad) = %d %s", rrBad.Code, rrBad.Body.String())
	}
	var hrBad instanceHealthResponse
	if err := json.Unmarshal(rrBad.Body.Bytes(), &hrBad); err != nil {
		t.Fatalf("unmarshal bad health: %v", err)
	}
	if hrBad.Provisioning.ReadyForADBScript || hrBad.Provisioning.ReadyForBlankQR || len(hrBad.Provisioning.Issues) == 0 {
		t.Fatalf("expected provisioning not ready with issues, got %+v", hrBad.Provisioning)
	}

	// Ready: HTTPS non-localhost agent URL, SPKI pin, HTTPS public APK URL, SHA-256, and signature checksum.
	hOk, cOk, _ := instanceSettingsServerWith(t, true, func(o *Options) {
		o.HealthReader = hReader
		o.AgentPublicURL = "https://192.168.1.50:8443"
		o.AgentSPKIPins = []string{"pin-1"}
		o.AgentAPKURL = "https://mdm.example.com/agent/cendoryx-agent.apk"
		o.AgentAPKSHA256 = strings.Repeat("a", 64)
		o.AgentAPKSignatureChecksum = "sig-checksum-123"
	})
	rrOk := settingsDo(hOk, cOk, http.MethodGet, "/v1/instance/health", "", "")
	if rrOk.Code != http.StatusOK {
		t.Fatalf("GET health (ok) = %d %s", rrOk.Code, rrOk.Body.String())
	}
	var hrOk instanceHealthResponse
	if err := json.Unmarshal(rrOk.Body.Bytes(), &hrOk); err != nil {
		t.Fatalf("unmarshal ok health: %v", err)
	}
	if !hrOk.Provisioning.ReadyForADBScript || !hrOk.Provisioning.ReadyForBlankQR || len(hrOk.Provisioning.Issues) != 0 {
		t.Fatalf("expected provisioning ready with 0 issues, got %+v", hrOk.Provisioning)
	}

	// Private APK host with CA: ADB ready, blank QR NOT ready (agent_apk_private_ca_qr_unsupported).
	hPrivCA, cPrivCA, _ := instanceSettingsServerWith(t, true, func(o *Options) {
		o.HealthReader = hReader
		o.AgentPublicURL = "https://192.168.1.50:8443"
		o.AgentSPKIPins = []string{"pin-1"}
		o.AgentAPKURL = "https://192.168.1.50/agent/cendoryx-agent.apk"
		o.AgentAPKSHA256 = strings.Repeat("a", 64)
		o.AgentAPKSignatureChecksum = "sig-checksum-123"
		o.NetworkStatus = func() NetworkStatus {
			return NetworkStatus{StaticTLS: true, ServerCAPEM: "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----"}
		}
	})
	rrPrivCA := settingsDo(hPrivCA, cPrivCA, http.MethodGet, "/v1/instance/health", "", "")
	if rrPrivCA.Code != http.StatusOK {
		t.Fatalf("GET health (private CA) = %d %s", rrPrivCA.Code, rrPrivCA.Body.String())
	}
	var hrPrivCA instanceHealthResponse
	if err := json.Unmarshal(rrPrivCA.Body.Bytes(), &hrPrivCA); err != nil {
		t.Fatalf("unmarshal private CA health: %v", err)
	}
	if !hrPrivCA.Provisioning.ReadyForADBScript || hrPrivCA.Provisioning.ReadyForBlankQR ||
		len(hrPrivCA.Provisioning.Issues) != 1 || hrPrivCA.Provisioning.Issues[0].Code != "agent_apk_private_ca_qr_unsupported" {
		t.Fatalf("expected ADB-ready/QR-blocked provisioning, got %+v", hrPrivCA.Provisioning)
	}
}
