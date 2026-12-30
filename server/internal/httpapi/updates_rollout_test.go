package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/backup"
	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/central"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/notify"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/updater"
	"github.com/jackc/pgx/v5/pgxpool"
)

type rolloutDevice struct {
	*fakeDevice
	id string
}

func (r *rolloutDevice) AuthenticateDevice(context.Context, string, time.Time) (store.EnrolledDevice, error) {
	return store.EnrolledDevice{DeviceID: r.id, TenantID: "00000000-0000-0000-0000-000000000011", GroupID: "grp-1", DeviceMode: "shared_login"}, nil
}

func TestAgentRolloutDeterministicAndChannel(t *testing.T) {
	apps := &fakeAppStore{releases: []store.APKRelease{
		{
			ID: "00000000-0000-0000-0000-0000000000b1", Package: "id.cendoryx.agent",
			VersionCode: 3, SHA256: strings.Repeat("a", 64), SizeBytes: 1024, Channel: "stable",
		},
		{
			ID: "00000000-0000-0000-0000-0000000000b2", Package: "id.cendoryx.agent",
			VersionCode: 4, SHA256: strings.Repeat("b", 64), SizeBytes: 1024, Channel: "pilot",
		},
	}}
	be := &settingsBackend{rows: map[string][]byte{}}
	boxKey, _ := secretbox.NewKey()
	box, _ := secretbox.New(boxKey)
	svc := settings.New(be, box, settings.Defaults())

	makeHandlerForDevice := func(devID string) http.Handler {
		return New(Options{
			Enrollment:       &rolloutDevice{fakeDevice: &fakeDevice{}, id: devID},
			Agent:            &fakeAgent{},
			Apps:             apps,
			AgentPackage:     "id.cendoryx.agent",
			InstanceSettings: svc,
			Now:              time.Now,
		})
	}

	// Default: stable channel (v3), rollout 100%.
	rr := agentDo(makeHandlerForDevice("00000000-0000-0000-0000-000000000001"), http.MethodPost, "/v1/agent/heartbeat", `{"agent_version_code":2}`, "cred")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"version_code":3`) {
		t.Fatalf("default stable rollout = %d %s", rr.Code, rr.Body.String())
	}

	// Switch to pilot channel (v4) and 25% rollout, verify deterministic bucket + persistence of 0% & 100%.
	pilotCh := "pilot"
	pct0 := 0
	if _, err := svc.Apply(context.Background(), settings.Patch{
		AgentUpdateChannel:        &pilotCh,
		AgentUpdateRolloutPercent: &pct0,
	}, "admin", store.SettingsAudit{}); err != nil {
		t.Fatalf("apply 0%%: %v", err)
	}
	if err := svc.Load(context.Background()); err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	if got := svc.Current().AgentUpdateRolloutPercent; got != 0 {
		t.Fatalf("persisted 0%% rollout got %d, want 0", got)
	}
	rr0 := agentDo(makeHandlerForDevice("00000000-0000-0000-0000-000000000001"), http.MethodPost, "/v1/agent/heartbeat", `{"agent_version_code":2}`, "cred")
	if strings.Contains(rr0.Body.String(), "agent_update_required") {
		t.Fatalf("0%% rollout still flagged update: %s", rr0.Body.String())
	}

	pct25 := 25
	if _, err := svc.Apply(context.Background(), settings.Patch{AgentUpdateRolloutPercent: &pct25}, "admin", store.SettingsAudit{}); err != nil {
		t.Fatalf("apply 25%%: %v", err)
	}
	selected := 0
	for i := 1; i <= 100; i++ {
		id := fmt.Sprintf("00000000-0000-0000-0000-%012d", i)
		h := makeHandlerForDevice(id)
		r1 := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{"agent_version_code":2}`, "cred")
		r2 := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{"agent_version_code":2}`, "cred")
		if r1.Body.String() != r2.Body.String() {
			t.Fatalf("rollout non-deterministic for device %s: %s vs %s", id, r1.Body.String(), r2.Body.String())
		}
		if strings.Contains(r1.Body.String(), `"version_code":4`) {
			selected++
		}
	}
	if selected < 10 || selected > 45 {
		t.Fatalf("25%% rollout selected %d/100 devices, expected roughly ~25", selected)
	}
}

type memUpdateStore struct {
	mu          sync.Mutex
	runs        []store.UpdateRun
	finishCalls int

	approvals  []store.UpdateApproval
	notStarted []string
	offers     []store.UpdateOffer
	settings   map[string][]byte
	reports    map[string]bool
}

func (m *memUpdateStore) InsertUpdateRun(_ context.Context, run store.UpdateRun) (store.UpdateRun, error) {
	if run.ID == "" {
		run.ID = "00000000-0000-0000-0000-000000000099"
	}
	m.runs = append(m.runs, run)
	return run, nil
}

func (m *memUpdateStore) FinishUpdateRun(_ context.Context, id, status, toVersion, backupPath, rollbackReason, errMsg string, finishedAt time.Time) error {
	m.finishCalls++
	for i := range m.runs {
		if m.runs[i].ID == id {
			m.runs[i].Status = status
			if toVersion != "" {
				m.runs[i].ToVersion = toVersion
			}
			if backupPath != "" {
				m.runs[i].BackupPath = backupPath
			}
			m.runs[i].RollbackReason = rollbackReason
			m.runs[i].ErrorMessage = errMsg
			t := finishedAt
			m.runs[i].FinishedAt = &t
		}
	}
	return nil
}

func (m *memUpdateStore) SetUpdaterRunID(_ context.Context, id, updaterRunID, toVersion string) error {
	for i := range m.runs {
		if m.runs[i].ID == id {
			if updaterRunID != "" {
				m.runs[i].UpdaterRunID = updaterRunID
			}
			if toVersion != "" {
				m.runs[i].ToVersion = toVersion
			}
		}
	}
	return nil
}

func (m *memUpdateStore) MarkUpdateRunNotified(_ context.Context, id string, notifiedAt time.Time) error {
	for i := range m.runs {
		if m.runs[i].ID == id && m.runs[i].NotifiedAt == nil {
			t := notifiedAt
			m.runs[i].NotifiedAt = &t
		}
	}
	return nil
}

func (m *memUpdateStore) ListUpdateRuns(_ context.Context, _ int) ([]store.UpdateRun, error) {
	return append([]store.UpdateRun(nil), m.runs...), nil
}

type fakeLicenseReader struct {
	rec *store.LicenseRecord
}

func (f *fakeLicenseReader) GetLicense(context.Context, string) (*store.LicenseRecord, error) {
	return f.rec, nil
}
func (f *fakeLicenseReader) CountTenantDevices(context.Context, string) (int, error) { return 1, nil }
func (f *fakeLicenseReader) LicenseState(context.Context, string) (store.LicenseState, error) {
	return store.LicenseState{Record: f.rec, DevicesUsed: 1}, nil
}

func TestMDMUpdatesAPIFilterAndHistory(t *testing.T) {
	now := time.Now().UTC()
	maintUntil := now.Add(-150 * 24 * time.Hour)

	idPub, idPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := identity.Identity{
		ID:          "00000000-0000-0000-0000-000000000055",
		PublicKey:   idPub,
		PrivateKey:  idPriv,
		Fingerprint: identity.Fingerprint(idPub),
	}
	holder := &identity.Holder{}
	holder.Set(id)

	// Mock License Server serving two releases (one inside maintenance, one past maintenance_until).
	lsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/installations/releases" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.ReadAll(r.Body)
		resp := licenseserver.InstallationReleasesResponse{
			CurrentVersion:   "0.1.0",
			MaintenanceUntil: &maintUntil,
			Term:             "perpetual",
			Edition:          "professional",
			Releases: []licenseserver.AvailableReleaseDTO{
				{
					ID: "00000000-0000-0000-0000-000000000201", Product: release.ProductCendoryx,
					Version: "0.2.0", Channel: "stable", ReleasedAt: maintUntil.Add(-24 * time.Hour), Eligible: true,
				},
				{
					ID: "00000000-0000-0000-0000-000000000202", Product: release.ProductCendoryx,
					Version: "0.3.0", Channel: "stable", ReleasedAt: maintUntil.Add(48 * time.Hour), Eligible: true,
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer lsSrv.Close()

	// Mock Updater returning health + disk rollback record.
	updSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer upd-secret-token-123456" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/health":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok", "version": "0.1.0", "product": "cendoryx", "mode": "native", "busy": false,
				"history": []updater.RunRecord{{
					ID: "upd-disk-1", Product: "cendoryx", FromVersion: "0.1.0", ToVersion: "0.2.0-bad",
					Trigger: "manual", Status: "rolled_back", ErrorMessage: "health check failed",
					StartedAt: now.Add(-10 * time.Minute),
				}},
			})
		case "/v1/apply":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "failed", "reason": "invalid release signature"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer updSrv.Close()

	lp := license.Payload{
		InstanceID:       id.ID,
		Edition:          "professional",
		Term:             "perpetual",
		Seats:            50,
		IssuedAt:         maintUntil.Add(-365 * 24 * time.Hour),
		MaintenanceUntil: &maintUntil,
	}
	lpJSON, _ := json.Marshal(lp)
	uStore := &memUpdateStore{}

	h, cookie, _ := instanceSettingsServerWith(t, true, func(o *Options) {
		o.BuildInfo = &buildinfo.Info{Version: "0.1.0"}
		o.Identity = holder
		o.CentralURL = lsSrv.URL
		o.UpdaterURL = updSrv.URL
		o.UpdaterToken = "upd-secret-token-123456"
		o.UpdateStore = uStore
		o.License = &fakeLicenseReader{rec: &store.LicenseRecord{Payload: lpJSON, Term: "perpetual", Edition: "professional", MaintenanceUntil: &maintUntil}}
		o.Now = func() time.Time { return now }
	})

	req := httptest.NewRequest(http.MethodGet, "/v1/instance/updates", nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /v1/instance/updates = %d %s", rr.Code, rr.Body.String())
	}
	var body struct {
		CurrentVersion string                              `json:"current_version"`
		Updater        updater.HealthStatus                `json:"updater"`
		Releases       []licenseserver.AvailableReleaseDTO `json:"releases"`
		History        []store.UpdateRun                   `json:"history"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.CurrentVersion != "0.1.0" || !body.Updater.Reachable {
		t.Fatalf("unexpected header status: %+v", body)
	}
	if len(body.Releases) != 2 || !body.Releases[0].Eligible || body.Releases[1].Eligible {
		t.Fatalf("local license filter failed: %+v", body.Releases)
	}
	if len(body.History) != 1 || body.History[0].Status != "rolled_back" {
		t.Fatalf("merged disk history missing rollback: %+v", body.History)
	}

	// The two old ways of starting an update are gone (contract 0.6.0 2).
	for _, path := range []string{"/v1/instance/updates/apply", "/v1/instance/updates/upload"} {
		if rr := settingsDo(h, cookie, http.MethodPost, path, "{}", "http://localhost:5173"); rr.Code != http.StatusNotFound && rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s = %d, want it removed", path, rr.Code)
		}
	}
	if len(uStore.runs) != 0 {
		t.Fatalf("a removed route recorded a run: %+v", uStore.runs)
	}
}

func TestMDMUpdatesRollbackEndpoint(t *testing.T) {
	var gotAuth string
	var gotBody struct {
		Trigger string `json:"trigger"`
		Async   bool   `json:"async"`
	}
	rollbackCalled := false
	updSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/v1/rollback" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		rollbackCalled = true
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "running",
			"run": updater.RunRecord{
				ID:          "upd-rb-1",
				Product:     release.ProductCendoryx,
				FromVersion: "0.2.0",
				ToVersion:   "0.1.0",
				Trigger:     "rollback",
				Status:      "running",
			},
		})
	}))
	defer updSrv.Close()

	// 1. Non-instance-admin rejected (403).
	hNonAdmin, nonCookie, _ := instanceSettingsServerWith(t, false, func(o *Options) {
		o.BuildInfo = &buildinfo.Info{Version: "0.2.0"}
		o.UpdaterURL = updSrv.URL
		o.UpdaterToken = "upd-secret-token-123456"
	})
	reqNon := httptest.NewRequest(http.MethodPost, "/v1/instance/updates/rollback", nil)
	reqNon.Header.Set("Origin", "http://localhost:5173")
	reqNon.AddCookie(nonCookie)
	rrNon := httptest.NewRecorder()
	hNonAdmin.ServeHTTP(rrNon, reqNon)
	if rrNon.Code != http.StatusForbidden {
		t.Fatalf("non-instance-admin rollback = %d %s, want 403", rrNon.Code, rrNon.Body.String())
	}
	if rollbackCalled {
		t.Fatal("updater /v1/rollback must not be called for non-instance-admin")
	}

	// 2. Unauthenticated rejected (401).
	uStore := &memUpdateStore{}
	h, cookie, _ := instanceSettingsServerWith(t, true, func(o *Options) {
		o.BuildInfo = &buildinfo.Info{Version: "0.2.0"}
		o.UpdaterURL = updSrv.URL
		o.UpdaterToken = "upd-secret-token-123456"
		o.UpdateStore = uStore
	})
	reqUnauth := httptest.NewRequest(http.MethodPost, "/v1/instance/updates/rollback", nil)
	reqUnauth.Header.Set("Origin", "http://localhost:5173")
	rrUnauth := httptest.NewRecorder()
	h.ServeHTTP(rrUnauth, reqUnauth)
	if rrUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth rollback = %d %s, want 401", rrUnauth.Code, rrUnauth.Body.String())
	}

	// 3. Instance admin triggers rollback -> forwards to updater /v1/rollback and records run.
	reqOK := httptest.NewRequest(http.MethodPost, "/v1/instance/updates/rollback", nil)
	reqOK.Header.Set("Origin", "http://localhost:5173")
	reqOK.AddCookie(cookie)
	rrOK := httptest.NewRecorder()
	h.ServeHTTP(rrOK, reqOK)
	if rrOK.Code != http.StatusAccepted {
		t.Fatalf("instance-admin rollback = %d %s, want 202", rrOK.Code, rrOK.Body.String())
	}
	if !rollbackCalled || gotAuth != "Bearer upd-secret-token-123456" || gotBody.Trigger != "rollback" || !gotBody.Async {
		t.Fatalf("updater call mismatch: called=%v auth=%q body=%+v", rollbackCalled, gotAuth, gotBody)
	}
	if len(uStore.runs) != 1 || uStore.runs[0].Trigger != "rollback" || uStore.runs[0].FromVersion != "0.2.0" || uStore.runs[0].UpdaterRunID != "upd-rb-1" {
		t.Fatalf("recorded update runs = %+v", uStore.runs)
	}
}

type fakeNotifySender struct {
	msgs []notify.Message
}

func (f *fakeNotifySender) Send(_ context.Context, msg notify.Message) error {
	f.msgs = append(f.msgs, msg)
	return nil
}

func TestReconcileUpdateRunsFinalizesCentralUpgradeTask(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	started := now.Add(-2 * time.Minute)
	finished := now.Add(-30 * time.Second)
	const taskID = "55555555-5555-4555-8555-555555555555"

	updSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/health" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok", "product": "cendoryx", "busy": false,
			"history": []updater.RunRecord{{
				ID: "upd-async-1", Product: release.ProductCendoryx, FromVersion: "0.2.0", ToVersion: "0.3.0",
				Trigger: "manual", Status: "succeeded", StartedAt: started, FinishedAt: &finished,
			}},
		})
	}))
	defer updSrv.Close()

	uStore := &memUpdateStore{runs: []store.UpdateRun{{
		ID: "00000000-0000-0000-0000-0000000000b2", Product: release.ProductCendoryx,
		FromVersion: "0.2.0", Trigger: "manual", Status: "running",
		TriggeredBy: "central:" + taskID, UpdaterRunID: "upd-async-1", StartedAt: started,
	}}}
	fin := &recordingFinalizer{}
	opts := Options{
		TenantID:     "00000000-0000-0000-0000-000000000011",
		UpdaterURL:   updSrv.URL,
		UpdaterToken: "upd-secret-token-123456",
		UpdateStore:  uStore,
		CentralTasks: fin,
		Now:          func() time.Time { return now },
	}
	reconcileUpdateRuns(context.Background(), opts)

	if len(fin.calls) != 1 {
		t.Fatalf("finalizer calls = %v, want 1", fin.calls)
	}
	got := fin.calls[0]
	if got.taskID != taskID || got.updaterRunID != "upd-async-1" || got.outcome.Status != "succeeded" || got.toVersion != "0.3.0" {
		t.Fatalf("finalize call = %+v", got)
	}
	// Already reconciled (status no longer running): the finalizer is not called again.
	uStore.runs[0].Status = "succeeded"
	reconcileUpdateRuns(context.Background(), opts)
	if len(fin.calls) != 1 {
		t.Fatalf("finalizer re-called: %v", fin.calls)
	}
}

// TestReconcileUpdateRunsCarriesMigrationEvidence proves a rollback after migrations reaches
// the task as manual recovery, with the updater's evidence persisted on the update_run row.
func TestReconcileUpdateRunsCarriesMigrationEvidence(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	started := now.Add(-2 * time.Minute)
	finished := now.Add(-30 * time.Second)
	const taskID = "66666666-6666-4666-8666-666666666666"

	updSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok", "product": "cendoryx", "busy": false,
			"history": []updater.RunRecord{{
				ID: "upd-async-2", Product: release.ProductCendoryx, FromVersion: "0.2.0", ToVersion: "0.2.0",
				Trigger: "manual", Status: "rolled_back", MigrationsApplied: true,
				BackupFile: "pre-update-20261215T100000Z.dump", ErrorMessage: "health check failed",
				StartedAt: started, FinishedAt: &finished,
			}},
		})
	}))
	defer updSrv.Close()

	uStore := &memUpdateStore{runs: []store.UpdateRun{{
		ID: "00000000-0000-0000-0000-0000000000c3", Product: release.ProductCendoryx,
		FromVersion: "0.2.0", Trigger: "manual", Status: "running",
		TriggeredBy: "central:" + taskID, UpdaterRunID: "upd-async-2", StartedAt: started,
	}}}
	fin := &recordingFinalizer{}
	opts := Options{
		TenantID:     "00000000-0000-0000-0000-000000000011",
		UpdaterURL:   updSrv.URL,
		UpdaterToken: "upd-secret-token-123456",
		UpdateStore:  uStore,
		CentralTasks: fin,
		Now:          func() time.Time { return now },
	}
	reconcileUpdateRuns(context.Background(), opts)

	if len(fin.calls) != 1 {
		t.Fatalf("finalizer calls = %v", fin.calls)
	}
	out := fin.calls[0].outcome
	if out.Status != "rolled_back" || !out.DatabaseMigrated || out.DatabaseRestored || out.Reason != "health check failed" || out.BackupRef != "pre-update-20261215T100000Z.dump" {
		t.Fatalf("outcome = %+v, want rolled_back with migrations and the backup", out)
	}
}

type finalizeCall struct {
	taskID, updaterRunID, toVersion string
	outcome                         central.UpdateRunOutcome
}

// recordingFinalizer is a CentralTasks that records finalize calls and does nothing else.
type recordingFinalizer struct {
	fakeCentralTasks
	calls []finalizeCall
}

func (f *recordingFinalizer) FinalizeAsyncUpgrade(_ context.Context, taskID, updaterRunID string, out central.UpdateRunOutcome, toVersion, _ string) (bool, error) {
	f.calls = append(f.calls, finalizeCall{taskID: taskID, updaterRunID: updaterRunID, toVersion: toVersion, outcome: out})
	return true, nil
}

func TestReconcileUpdateRunsAuditsAndNotifiesOnce(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	started := now.Add(-2 * time.Minute)
	finished := now.Add(-30 * time.Second)

	updSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/health" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok", "version": "0.3.0", "product": "cendoryx", "mode": "native", "busy": false,
			"history": []updater.RunRecord{{
				ID:          "upd-run-1",
				Product:     release.ProductCendoryx,
				FromVersion: "0.2.0",
				ToVersion:   "0.3.0",
				Trigger:     "manual",
				Status:      "succeeded",
				BackupFile:  "/var/backups/cendoryx-0.2.0.tar.gz",
				StartedAt:   started,
				FinishedAt:  &finished,
			}},
		})
	}))
	defer updSrv.Close()

	be := &settingsBackend{rows: map[string][]byte{}}
	boxKey, _ := secretbox.NewKey()
	box, _ := secretbox.New(boxKey)
	svc := settings.New(be, box, settings.Defaults())
	pilotCh := "pilot"
	pct100 := 100
	smtpAddr := "smtp.example:587"
	smtpFrom := "noreply@example.com"
	emailTo := "ops@example.com"
	tgToken := "123:abc"
	tgChat := "-1001"
	if _, err := svc.Apply(context.Background(), settings.Patch{
		AgentUpdateChannel:        &pilotCh,
		AgentUpdateRolloutPercent: &pct100,
		SMTPAddr:                  &smtpAddr,
		SMTPFrom:                  &smtpFrom,
		AlertEmailTo:              &emailTo,
		TelegramBotToken:          &tgToken,
		AlertTelegramChatID:       &tgChat,
	}, "admin", store.SettingsAudit{}); err != nil {
		t.Fatalf("apply settings: %v", err)
	}

	uStore := &memUpdateStore{runs: []store.UpdateRun{{
		ID:           "00000000-0000-0000-0000-0000000000a1",
		Product:      release.ProductCendoryx,
		FromVersion:  "0.2.0",
		ToVersion:    "0.3.0",
		Trigger:      "manual",
		Status:       "running",
		TriggeredBy:  "owner@example.com",
		UpdaterRunID: "upd-run-1",
		StartedAt:    started,
	}}}
	au := &fakeAudit{}
	ns := &fakeNotifySender{}
	apps := &fakeAppStore{releases: []store.APKRelease{{
		ID:          "00000000-0000-0000-0000-0000000000c1",
		Package:     "id.cendoryx.agent",
		VersionCode: 5,
		SHA256:      strings.Repeat("c", 64),
		SizeBytes:   2048,
		Channel:     "pilot",
		CreatedAt:   now.Add(-45 * time.Second),
	}}}

	opts := Options{
		TenantID:         "00000000-0000-0000-0000-000000000011",
		UpdaterURL:       updSrv.URL,
		UpdaterToken:     "upd-secret-token-123456",
		UpdateStore:      uStore,
		Audit:            au,
		Notify:           ns,
		InstanceSettings: svc,
		Apps:             apps,
		AgentPackage:     "id.cendoryx.agent",
		Now:              func() time.Time { return now },
	}

	reconcileUpdateRuns(context.Background(), opts)
	reconcileUpdateRuns(context.Background(), opts)

	if uStore.finishCalls != 1 {
		t.Fatalf("FinishUpdateRun calls = %d, want 1", uStore.finishCalls)
	}
	if uStore.runs[0].Status != "succeeded" || uStore.runs[0].NotifiedAt == nil {
		t.Fatalf("reconciled run = %+v, want succeeded with NotifiedAt", uStore.runs[0])
	}
	if len(au.recorded) != 1 || au.recorded[0] != "instance.update.succeeded" {
		t.Fatalf("audit actions = %v, want [instance.update.succeeded]", au.recorded)
	}
	if len(ns.msgs) != 2 || ns.msgs[0].Channel != "email" || ns.msgs[1].Channel != "telegram" {
		t.Fatalf("notifications = %+v, want 1 email + 1 telegram sent once", ns.msgs)
	}
	if got := svc.Current().AgentUpdateRolloutPercent; got != 0 {
		t.Fatalf("AgentUpdateRolloutPercent = %d, want 0 after pilot APK release", got)
	}
}

// K9: a Docker stack has no updater by design; that is not an update failure.
func TestInstanceUpdatesWithoutUpdaterInDocker(t *testing.T) {
	orig := inContainer
	t.Cleanup(func() { inContainer = orig })
	inContainer = func() bool { return true }
	h, cookie, _ := instanceSettingsServerWith(t, true, nil)
	rr := settingsDo(h, cookie, http.MethodGet, "/v1/instance/updates", "", "")
	var body struct {
		Updater updater.HealthStatus `json:"updater"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("GET updates = %d %s", rr.Code, rr.Body.String())
	}
	if u := body.Updater; u.Configured || u.Error != "" || u.Mode != "docker" {
		t.Fatalf("updater = %+v, want unconfigured docker without an error", u)
	}
}

// ---- Guided updates (0.6.0 K8) ----

func (m *memUpdateStore) FinishUpdateRunWithEvidence(ctx context.Context, id, status, toVersion, backupPath, rollbackReason, errMsg string, finishedAt time.Time, migrationsApplied, dbRestored bool) error {
	err := m.FinishUpdateRun(ctx, id, status, toVersion, backupPath, rollbackReason, errMsg, finishedAt)
	for i := range m.runs {
		if m.runs[i].ID == id {
			m.runs[i].MigrationsApplied = m.runs[i].MigrationsApplied || migrationsApplied
			m.runs[i].DBRestored = m.runs[i].DBRestored || dbRestored
		}
	}
	return err
}

func (m *memUpdateStore) RecordUpdateRunEvidence(_ context.Context, id string, e store.UpdateRunEvidence) error {
	for i := range m.runs {
		if m.runs[i].ID == id {
			m.runs[i].UpdateRunEvidence = e
		}
	}
	return nil
}

func (m *memUpdateStore) MarkUpdateRunReport(_ context.Context, id string, sent bool, at time.Time) error {
	for i := range m.runs {
		if m.runs[i].ID == id {
			m.runs[i].ReportAttempts++
			if sent {
				m.runs[i].ReportSentAt = &at
			}
		}
	}
	return nil
}

// The approval methods keep the two rules of the database: one active row, compare-and-swap.
func (m *memUpdateStore) CreateUpdateApproval(_ context.Context, a store.UpdateApproval) (store.UpdateApproval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.approvals {
		if x.Status == "scheduled" || x.Status == "starting" {
			return x, store.ErrUpdateAlreadyApproved
		}
	}
	a.ID, a.Status = fmt.Sprintf("00000000-0000-0000-0000-%012d", len(m.approvals)+1), "scheduled"
	m.approvals = append(m.approvals, a)
	return a, nil
}

func (m *memUpdateStore) LatestUpdateApproval(context.Context) (*store.UpdateApproval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.approvals) == 0 {
		return nil, nil
	}
	a := m.approvals[len(m.approvals)-1]
	return &a, nil
}

func (m *memUpdateStore) TransitionUpdateApproval(_ context.Context, id, from, to, reason string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.approvals {
		if m.approvals[i].ID == id && m.approvals[i].Status == from {
			m.approvals[i].Status, m.approvals[i].ReasonCode = to, reason
			return true, nil
		}
	}
	return false, nil
}

func (m *memUpdateStore) UpdateAvailability(context.Context) (string, time.Time, error) {
	return "", time.Time{}, nil
}
func (m *memUpdateStore) SyncUpdateReminder(_ context.Context, o store.UpdateOffer, _ time.Time) error {
	m.offers = append(m.offers, o)
	return nil
}
func (m *memUpdateStore) RaiseUpdateNotStarted(_ context.Context, version string, _ time.Time) error {
	m.notStarted = append(m.notStarted, version)
	return nil
}
func (m *memUpdateStore) NoticeLocation(context.Context, string) *time.Location {
	return time.FixedZone("WIB", 7*3600)
}
func (m *memUpdateStore) ListInstanceSettings(context.Context) (map[string][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.settings), nil
}
func (m *memUpdateStore) PutInstanceSettings(_ context.Context, values map[string][]byte, _ string, _ store.SettingsAudit, _ bool, _ time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.settings == nil {
		m.settings = map[string][]byte{}
	}
	maps.Copy(m.settings, values)
	return len(values), nil
}

type guidedUpdater struct {
	mu       sync.Mutex
	srv      *httptest.Server
	calls    int
	applies  int
	down     bool
	busy     bool
	version  string
	history  []updater.RunRecord
	disk     updater.DiskReport
	dumps    updater.OldBackups
	deleted  []string
	refuse   string // reason_code of a refused apply
	hangUp   bool   // the apply is taken, then the connection drops without an answer
	bundle   []byte
	fileName string

	onPreflight func()
}

type guidedLS struct {
	mu         sync.Mutex
	srv        *httptest.Server
	releases   []licenseserver.AvailableReleaseDTO
	listReason string // non-empty: the list answers 401 with it
	yanked     bool
	downloads  int
	reports    []map[string]any

	reportsDown bool
}

type guidedBackups struct {
	runs []store.BackupRun
	ran  int
	fail bool
	dir  string
	now  func() time.Time
}

func (g *guidedBackups) ListBackupRuns(context.Context, int) ([]store.BackupRun, error) {
	return g.runs, nil
}
func (g *guidedBackups) Running() bool                   { return false }
func (g *guidedBackups) DefaultDestination() string      { return g.dir }
func (g *guidedBackups) RestoreInfo() backup.RestoreInfo { return backup.RestoreInfo{} }
func (g *guidedBackups) RunNow(context.Context, string, string) (store.BackupRun, error) {
	g.ran++
	at := g.now()
	run := store.BackupRun{Status: "succeeded", StartedAt: at, FinishedAt: &at}
	if g.fail {
		run.Status = "failed"
	}
	g.runs = append([]store.BackupRun{run}, g.runs...)
	if g.fail {
		return run, errors.New("pg_dump failed")
	}
	return run, nil
}

type guided struct {
	t      *testing.T
	up     *guidedUpdater
	ls     *guidedLS
	st     *memUpdateStore
	bk     *guidedBackups
	audit  *fakeAudit
	now    time.Time
	opts   Options
	h      http.Handler
	cookie *http.Cookie
	signer ed25519.PrivateKey
}

const guidedRelease = "00000000-0000-0000-0000-000000000601"

func newGuided(t *testing.T, instanceAdmin bool, tweak ...func(*Options)) *guided {
	t.Helper()
	g := &guided{t: t, st: &memUpdateStore{}, audit: &fakeAudit{}, now: time.Now().UTC().Truncate(time.Second)}
	g.bk = &guidedBackups{dir: t.TempDir(), now: func() time.Time { return g.now }}
	at := g.now.Add(-time.Hour)
	g.bk.runs = []store.BackupRun{{Status: "succeeded", StartedAt: at, FinishedAt: &at}}

	up := &guidedUpdater{version: "0.5.5", disk: updater.DiskReport{OK: true, FreeBytes: 10 << 30, NeedBytes: 1 << 30, DBSizeBytes: 1234}}
	up.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.mu.Lock()
		defer up.mu.Unlock()
		up.calls++
		if up.down {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		switch r.URL.Path {
		case "/v1/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": up.version, "busy": up.busy, "history": up.history, "mode": "native"})
		case "/v1/preflight":
			if up.onPreflight != nil {
				up.onPreflight()
			}
			_ = json.NewEncoder(w).Encode(up.disk)
		case "/v1/apply":
			up.applies++
			f, hdr, err := r.FormFile("bundle")
			if err == nil {
				up.fileName = hdr.Filename
				up.bundle, _ = io.ReadAll(f)
			}
			if up.hangUp {
				panic(http.ErrAbortHandler)
			}
			if up.refuse != "" {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_ = json.NewEncoder(w).Encode(map[string]any{"reason": "refused", "run": updater.RunRecord{ID: "upd-ref", ReasonCode: up.refuse, Status: "failed"}})
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"run": updater.RunRecord{ID: "upd-1", ToVersion: "0.6.0", Status: "running"}})
		case "/v1/old-backups":
			_ = json.NewEncoder(w).Encode(up.dumps)
		case "/v1/old-backups/delete":
			var req struct{ Names []string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			up.deleted = append(up.deleted, req.Names...)
			var res []backup.DeleteResult
			for _, n := range req.Names {
				res = append(res, backup.DeleteResult{Name: n, Deleted: true})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": res})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(up.srv.Close)
	g.up = up

	ls := &guidedLS{releases: []licenseserver.AvailableReleaseDTO{{
		ID: guidedRelease, Product: release.ProductCendoryx, Version: "0.6.0", Channel: "stable", ReleasedAt: g.now.Add(-time.Hour), Eligible: true,
		ReleaseNotes: "[security]\n[id]\nAman | Perbaikan\n[en]\nSafe | A fix",
		Artifacts:    []release.ArtifactSpec{{OS: runtime.GOOS, Arch: runtime.GOARCH, Kind: "zip", Filename: "s.zip", SizeBytes: 4096}},
	}}}
	ls.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ls.mu.Lock()
		defer ls.mu.Unlock()
		switch {
		case r.URL.Path == "/v1/installations/releases":
			if ls.listReason != "" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "unauthenticated", "reason": ls.listReason})
				return
			}
			_ = json.NewEncoder(w).Encode(licenseserver.InstallationReleasesResponse{Releases: ls.releases, Support: &licenseserver.SupportContact{Name: "Toko", Phone: "0812"}})
		case strings.HasSuffix(r.URL.Path, "/download"):
			ls.downloads++
			if ls.yanked {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "release_yanked", "reason": "release has been yanked"})
				return
			}
			_, _ = w.Write([]byte("server-bundle"))
		case r.URL.Path == "/v1/installations/update-reports":
			if ls.reportsDown {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			ls.reports = append(ls.reports, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "report_id": body["report_id"]})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ls.srv.Close)
	g.ls = ls

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	holder := &identity.Holder{}
	holder.Set(identity.Identity{ID: "1a2b3c4d-0000-0000-0000-000000000055", PublicKey: pub, PrivateKey: priv, Fingerprint: identity.Fingerprint(pub)})
	relPub, relPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	g.signer = relPriv

	g.h, g.cookie, _ = instanceSettingsServerWith(t, instanceAdmin, func(o *Options) {
		o.BuildInfo = &buildinfo.Info{Version: "0.5.5"}
		o.Identity = holder
		o.CentralURL = ls.srv.URL
		o.UpdaterURL = up.srv.URL
		o.UpdaterToken = "upd-secret-token-123456"
		o.UpdateStore = g.st
		o.BackupStore = g.bk
		o.BackupRunner = g.bk
		o.Audit = g.audit
		o.DataDir = t.TempDir()
		o.ReleaseKeys = license.KeyRing{"r1": relPub}
		for _, f := range tweak {
			f(o)
		}
		o.Now = func() time.Time { return g.now }
		g.opts = *o
	})
	return g
}

func (g *guided) do(method, path, body string) *httptest.ResponseRecorder {
	return settingsDo(g.h, g.cookie, method, path, body, "http://localhost:5173")
}

func (g *guided) approve(when string) *httptest.ResponseRecorder {
	return g.do(http.MethodPost, "/v1/instance/updates/approval",
		`{"version":"0.6.0","release_id":"`+guidedRelease+`","when":"`+when+`","accept":true}`)
}

func (g *guided) mustApprove(when string) {
	g.t.Helper()
	if rr := g.approve(when); rr.Code != http.StatusAccepted {
		g.t.Fatalf("approve = %d %s", rr.Code, rr.Body.String())
	}
}

func (g *guided) tick() {
	runApprovalTick(context.Background(), g.opts, updater.NewClient(g.opts.UpdaterURL, g.opts.UpdaterToken))
}

func (g *guided) wantApproval(status, reason string) {
	g.t.Helper()
	a, _ := g.st.LatestUpdateApproval(context.Background())
	if a == nil || a.Status != status || a.ReasonCode != reason {
		g.t.Fatalf("approval = %+v, want %s/%s", a, status, reason)
	}
}

func (g *guided) wantNothingStarted() {
	g.t.Helper()
	if g.up.applies != 0 {
		g.t.Fatalf("updater apply called %d times, want 0", g.up.applies)
	}
}

func TestApprovedUpdateStartsOnce(t *testing.T) {
	g := newGuided(t, true)
	g.mustApprove("now")
	g.tick()
	g.tick()
	g.wantApproval("started", "")
	if g.up.applies != 1 || string(g.up.bundle) != "server-bundle" {
		t.Fatalf("applies=%d bundle=%q", g.up.applies, g.up.bundle)
	}
	if len(g.st.runs) != 1 || g.st.runs[0].TriggeredBy != "owner@example.com" || g.st.runs[0].ToVersion != "0.6.0" {
		t.Fatalf("runs = %+v", g.st.runs)
	}
	if g.bk.ran != 0 || !slices.Contains(g.audit.recorded, "instance.update.approved") {
		t.Fatalf("backups=%d audit=%v", g.bk.ran, g.audit.recorded)
	}
}

func TestScheduledUpdateMissedWhileServerWasDown(t *testing.T) {
	g := newGuided(t, true)
	g.mustApprove("window")
	a, _ := g.st.LatestUpdateApproval(context.Background())
	if !a.StartAt.After(g.now) || a.Timezone != "Asia/Jakarta" {
		t.Fatalf("window = %+v", a)
	}
	g.tick()
	g.wantApproval("scheduled", "") // not yet due
	g.now = a.DeadlineAt.Add(time.Minute)
	g.tick()
	g.tick()
	g.wantApproval("missed", "")
	g.wantNothingStarted()
	if len(g.st.notStarted) != 1 || !slices.Contains(g.audit.recorded, "instance.update.not_started") {
		t.Fatalf("not started alerts = %v audit = %v", g.st.notStarted, g.audit.recorded)
	}
}

func TestDiskTooSmallWaitsThenBlocks(t *testing.T) {
	g := newGuided(t, true)
	g.mustApprove("now")
	g.up.disk.OK = false
	g.tick()
	g.wantApproval("scheduled", "disk_low")
	g.wantNothingStarted()
	g.now = g.now.Add(31 * time.Minute)
	g.tick()
	g.wantApproval("blocked", "disk_low")
	g.wantNothingStarted()
	if len(g.st.notStarted) != 1 {
		t.Fatalf("alerts = %v", g.st.notStarted)
	}
	// And the screen is refused up front.
	if rr := g.approve("window"); rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "checks_failed") || !strings.Contains(rr.Body.String(), "disk_low") {
		t.Fatalf("approve with a full disk = %d %s", rr.Code, rr.Body.String())
	}
}

func TestWithdrawnReleaseBlocks(t *testing.T) {
	t.Run("gone from the list", func(t *testing.T) {
		g := newGuided(t, true)
		g.mustApprove("now")
		g.ls.releases = nil
		g.tick()
		g.wantApproval("blocked", "release_withdrawn")
		g.wantNothingStarted()
	})
	t.Run("yanked at download", func(t *testing.T) {
		g := newGuided(t, true)
		g.mustApprove("now")
		g.ls.yanked = true
		g.tick()
		g.wantApproval("blocked", "release_withdrawn")
		g.wantNothingStarted()
	})
}

func TestWrongServerClockBlocks(t *testing.T) {
	g := newGuided(t, true)
	g.mustApprove("now")
	g.ls.listReason = "licenseserver: invalid signature: timestamp outside allowed skew"
	g.tick()
	g.wantApproval("scheduled", "clock_wrong")
	rr := g.do(http.MethodGet, "/v1/instance/updates/checks?source=server", "")
	if !strings.Contains(rr.Body.String(), `"reason_code":"clock_wrong"`) {
		t.Fatalf("checks = %s", rr.Body.String())
	}
	g.wantNothingStarted()
}

func TestOrphanedStartingIsNeverRetried(t *testing.T) {
	for name, history := range map[string][]updater.RunRecord{
		"nothing reached the updater": {{ID: "old", ToVersion: "0.6.0", Status: "failed", StartedAt: time.Now().Add(-48 * time.Hour)}},
		"the updater has the run":     {{ID: "upd-9", ToVersion: "0.6.0", Status: "running", StartedAt: time.Now().Add(time.Second)}},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGuided(t, true)
			g.mustApprove("now")
			a, _ := g.st.LatestUpdateApproval(context.Background())
			g.st.TransitionUpdateApproval(context.Background(), a.ID, "scheduled", "starting", "")
			g.st.runs = []store.UpdateRun{{ID: "00000000-0000-0000-0000-0000000000d1", Status: "running", ToVersion: "0.6.0", Trigger: "manual", StartedAt: g.now}}
			g.up.history = history
			g.tick()
			g.tick()
			g.wantNothingStarted()
			if name == "the updater has the run" {
				g.wantApproval("started", "")
				return
			}
			g.wantApproval("blocked", "interrupted")
			if g.st.runs[0].Status != "failed" || len(g.st.notStarted) != 1 {
				t.Fatalf("run = %+v alerts = %v", g.st.runs[0], g.st.notStarted)
			}
		})
	}
}

func TestBackupIsRenewedBeforeStarting(t *testing.T) {
	old := func(g *guided) {
		at := g.now.Add(-48 * time.Hour)
		g.bk.runs = []store.BackupRun{{Status: "succeeded", StartedAt: at, FinishedAt: &at}}
	}
	g := newGuided(t, true)
	old(g)
	g.mustApprove("now")
	g.tick()
	g.wantApproval("started", "")
	if g.bk.ran != 1 {
		t.Fatalf("backups made = %d, want 1", g.bk.ran)
	}

	g = newGuided(t, true)
	old(g)
	g.bk.fail = true
	g.mustApprove("now")
	g.tick()
	g.wantApproval("blocked", "backup_failed")
	g.wantNothingStarted()
}

func TestRefusedApplyBlocksWithItsReason(t *testing.T) {
	g := newGuided(t, true)
	g.up.refuse = "bundle_invalid"
	g.mustApprove("now")
	g.tick()
	g.wantApproval("blocked", "bundle_invalid")
	if r := g.st.runs[0]; r.Status != "failed" || !r.Recovered || r.NotifiedAt == nil {
		t.Fatalf("run = %+v", r)
	}
}

// No answer is not a refusal: the updater may be installing.
func TestBrokenHandOverIsSettledFromHistory(t *testing.T) {
	g := newGuided(t, true)
	g.up.hangUp = true
	g.mustApprove("now")
	g.tick()
	g.wantApproval("starting", "")
	if g.st.runs[0].Status != "running" || len(g.st.notStarted) != 0 {
		t.Fatalf("run = %+v alerts = %v", g.st.runs[0], g.st.notStarted)
	}
	g.up.history = []updater.RunRecord{{ID: "upd-1", ToVersion: "0.6.0", Status: "running", StartedAt: g.now}}
	g.tick()
	g.wantApproval("started", "")
	if g.up.applies != 1 {
		t.Fatalf("applies = %d", g.up.applies)
	}
}

func TestTwoAdminsApprovingMakeOneUpdate(t *testing.T) {
	g := newGuided(t, true)
	const n = 8
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { codes[i] = g.approve("now").Code })
	}
	wg.Wait()
	accepted := 0
	for _, c := range codes {
		if c == http.StatusAccepted {
			accepted++
		} else if c != http.StatusConflict {
			t.Fatalf("codes = %v", codes)
		}
	}
	g.tick()
	g.tick()
	if accepted != 1 || g.up.applies != 1 || len(g.st.approvals) != 1 {
		t.Fatalf("accepted=%d applies=%d approvals=%d", accepted, g.up.applies, len(g.st.approvals))
	}
}

// The second tab's request is still being checked while the first is approved and used up.
func TestApprovalUsedInBetweenIsNotRepeated(t *testing.T) {
	g := newGuided(t, true)
	var once sync.Once
	real := g.ls.srv.Config.Handler
	g.ls.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			a, _ := g.st.CreateUpdateApproval(context.Background(), store.UpdateApproval{Version: "0.6.0", Source: "server"})
			g.st.TransitionUpdateApproval(context.Background(), a.ID, "scheduled", "started", "")
		})
		real.ServeHTTP(w, r)
	})
	rr := g.approve("now")
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "already_approved") || len(g.st.approvals) != 1 {
		t.Fatalf("approve = %d %s approvals=%d", rr.Code, rr.Body.String(), len(g.st.approvals))
	}
}

func TestCancelOnlyWhileScheduled(t *testing.T) {
	g := newGuided(t, true)
	g.mustApprove("window")
	if rr := g.do(http.MethodDelete, "/v1/instance/updates/approval", ""); rr.Code != http.StatusNoContent {
		t.Fatalf("cancel = %d %s", rr.Code, rr.Body.String())
	}
	g.wantApproval("cancelled", "")
	if rr := g.do(http.MethodDelete, "/v1/instance/updates/approval", ""); rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "already_started") {
		t.Fatalf("second cancel = %d %s", rr.Code, rr.Body.String())
	}
}

func (g *guided) bundle(sign ed25519.PrivateKey, version string) []byte {
	g.t.Helper()
	art := []byte("program")
	sum := sha256.Sum256(art)
	m, err := release.SignManifest(release.Manifest{
		FormatVersion: release.FormatVersion, Product: release.ProductCendoryx, Version: version, Channel: "stable",
		ReleasedAt: g.now.Format(time.RFC3339),
		Artifacts:  []release.ArtifactSpec{{OS: runtime.GOOS, Arch: runtime.GOARCH, Kind: "zip", Filename: "s.zip", SizeBytes: int64(len(art)), SHA256: hex.EncodeToString(sum[:])}},
	}, "r1", sign)
	if err != nil {
		g.t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range map[string][]byte{"manifest.json": raw, "s.zip": art} {
		w, _ := zw.Create(name)
		_, _ = w.Write(content)
	}
	_ = zw.Close()
	return buf.Bytes()
}

func (g *guided) upload(content []byte) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("bundle", "update.zip")
	_, _ = fw.Write(content)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/v1/instance/updates/bundle", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", "http://localhost:5173")
	req.AddCookie(g.cookie)
	rr := httptest.NewRecorder()
	g.h.ServeHTTP(rr, req)
	return rr
}

func TestForgedFileNeverReachesTheUpdater(t *testing.T) {
	g := newGuided(t, true)
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	for name, tc := range map[string]struct {
		content []byte
		want    string
	}{
		"junk":      {[]byte("not-a-valid-bundle"), "bundle_damaged"},
		"stranger":  {g.bundle(stranger, "0.6.0"), "bundle_untrusted"},
		"not newer": {g.bundle(g.signer, "0.5.0"), "bundle_not_newer"},
	} {
		rr := g.upload(tc.content)
		if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), tc.want) {
			t.Fatalf("%s = %d %s, want 422 %s", name, rr.Code, rr.Body.String(), tc.want)
		}
	}
	if g.up.calls != 0 || len(g.st.runs) != 0 {
		t.Fatalf("updater calls=%d runs=%+v, want none", g.up.calls, g.st.runs)
	}
	if _, ok := readStaged(g.opts); ok {
		t.Fatal("a refused file was kept")
	}
}

func TestUploadedFileIsInstalledOnlyAfterApproval(t *testing.T) {
	g := newGuided(t, true)
	content := g.bundle(g.signer, "0.6.0")
	sum := sha256.Sum256(content)
	sha := hex.EncodeToString(sum[:])
	approve := func() {
		rr := g.upload(content)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), sha) {
			t.Fatalf("upload = %d %s", rr.Code, rr.Body.String())
		}
		g.wantNothingStarted()
		rr = g.do(http.MethodPost, "/v1/instance/updates/approval", `{"version":"0.6.0","bundle_sha256":"`+sha+`","when":"now","accept":true}`)
		if rr.Code != http.StatusAccepted {
			t.Fatalf("approve = %d %s", rr.Code, rr.Body.String())
		}
	}
	// Same size, other bytes: swapped on disk after approval.
	approve()
	swapped := bytes.Clone(content)
	swapped[len(swapped)-1] ^= 1
	if err := os.WriteFile(stagedPath(g.opts), swapped, 0o600); err != nil {
		t.Fatal(err)
	}
	g.tick()
	g.wantApproval("blocked", "version_changed")
	g.wantNothingStarted()

	approve()
	g.tick()
	g.wantApproval("started", "")
	if g.up.applies != 1 || !bytes.Equal(g.up.bundle, content) || g.up.fileName != "cendoryx-update.zip" || g.st.runs[0].Trigger != "upload" {
		t.Fatalf("applies=%d name=%q runs=%+v", g.up.applies, g.up.fileName, g.st.runs)
	}
	if g.ls.downloads != 0 {
		t.Fatal("a file update downloaded from the License Server")
	}
	if _, ok := readStaged(g.opts); ok {
		t.Fatal("the used file was kept")
	}
}

type oneAlert struct {
	store.AlertStore
	acked int
}

func (o *oneAlert) GetAlert(_ context.Context, tenantID, id string) (store.Alert, error) {
	return store.Alert{ID: id, TenantID: tenantID, Type: "update.available", Status: "open"}, nil
}
func (o *oneAlert) AcknowledgeAlert(ctx context.Context, tenantID, id string, _ time.Time, _ store.AuditActor) (store.Alert, error) {
	o.acked++
	return o.GetAlert(ctx, tenantID, id)
}

func TestGuidedUpdatesAreForTheServerAdminOnly(t *testing.T) {
	alerts := &oneAlert{}
	g := newGuided(t, false, func(o *Options) { o.Alerts = alerts })
	const id = "00000000-0000-0000-0000-0000000000e1"
	for _, c := range [][2]string{
		{"GET", "/v1/instance/updates"}, {"GET", "/v1/instance/updates/checks"},
		{"POST", "/v1/instance/updates/approval"}, {"DELETE", "/v1/instance/updates/approval"},
		{"POST", "/v1/instance/updates/bundle"}, {"DELETE", "/v1/instance/updates/bundle"},
		{"GET", "/v1/instance/updates/reports/" + id}, {"GET", "/v1/instance/updates/old-backups"},
		{"POST", "/v1/instance/updates/old-backups/delete"}, {"POST", "/v1/instance/updates/rollback"},
	} {
		if rr := g.do(c[0], c[1], "{}"); rr.Code != http.StatusForbidden {
			t.Errorf("%s %s = %d %s, want 403", c[0], c[1], rr.Code, rr.Body.String())
		}
	}
	// A server alert does not exist for anyone else.
	for _, c := range [][2]string{{"GET", "/v1/alerts/" + id}, {"POST", "/v1/alerts/" + id + "/acknowledge"}} {
		if rr := g.do(c[0], c[1], ""); rr.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d %s, want 404", c[0], c[1], rr.Code, rr.Body.String())
		}
	}
	if alerts.acked != 0 || g.up.calls != 0 || len(g.st.approvals) != 0 {
		t.Fatalf("acked=%d updater=%d approvals=%d", alerts.acked, g.up.calls, len(g.st.approvals))
	}
	admin := newGuided(t, true, func(o *Options) { o.Alerts = &oneAlert{} })
	if rr := admin.do("GET", "/v1/alerts/"+id, ""); rr.Code != http.StatusOK {
		t.Fatalf("server admin GET alert = %d %s", rr.Code, rr.Body.String())
	}
}

func TestFailureReportHoldsOnlyTheListedColumns(t *testing.T) {
	g := newGuided(t, true)
	finished := g.now.Add(-time.Minute)
	const secret = `duplicate key: serial R58M123ABC belongs to Budi Santoso`
	const runID = "00000000-0000-0000-0000-0000000000f1"
	detail := json.RawMessage(`{"migration":"Budi Santoso.sql","sqlstate":"R58M123ABC","disk_free_bytes":7,"note":"` + secret + `"}`)
	g.st.runs = []store.UpdateRun{{
		ID: runID, Product: "cendoryx", FromVersion: "0.5.5", ToVersion: "0.6.0", Trigger: "manual", Status: "rolled_back",
		BackupPath: "/var/Budi Santoso/pre.dump", ErrorMessage: secret, RollbackReason: secret, TriggeredBy: "budi@example.com",
		StartedAt: g.now.Add(-time.Hour), FinishedAt: &finished,
		UpdateRunEvidence: store.UpdateRunEvidence{Step: secret, ReasonCode: secret, Recovered: true, Detail: detail},
	}}
	rr := g.do(http.MethodGet, "/v1/instance/updates/reports/"+runID, "")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Header().Get("Content-Disposition"), "laporan-pembaruan-0.6.0.txt") {
		t.Fatalf("report = %d %s %v", rr.Code, rr.Body.String(), rr.Header())
	}
	var last time.Time
	sendUpdateReports(context.Background(), g.opts, &last)
	sendUpdateReports(context.Background(), g.opts, &last)
	if len(g.ls.reports) != 1 || g.st.runs[0].ReportSentAt == nil {
		t.Fatalf("sent = %d run = %+v", len(g.ls.reports), g.st.runs[0])
	}
	allowed := strings.Fields("schema report_id instance_id key_fingerprint timestamp from_version to_version updater_version os arch source " +
		"started_at finished_at step kind reason_code migrations_applied db_restored data_unchanged recovered " +
		"disk_free_bytes disk_need_bytes db_size_bytes migration sqlstate installer_code")
	var downloaded map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &downloaded); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]map[string]any{"download": downloaded, "sent": g.ls.reports[0]} {
		for k := range body {
			if k != "signature" && !slices.Contains(allowed, k) {
				t.Errorf("%s has column %q", name, k)
			}
		}
		raw, _ := json.Marshal(body)
		for _, leak := range []string{"R58M123ABC", "Budi", "budi@"} {
			if strings.Contains(string(raw), leak) {
				t.Errorf("%s leaks %q: %s", name, leak, raw)
			}
		}
		if body["reason_code"] != "unknown" || body["disk_free_bytes"] != float64(7) {
			t.Errorf("%s = %s", name, raw)
		}
	}
	// The new fields of the page carry no error text either.
	rr = g.do(http.MethodGet, "/v1/instance/updates", "")
	var page map[string]json.RawMessage
	_ = json.Unmarshal(rr.Body.Bytes(), &page)
	for _, key := range []string{"offer", "approval", "run", "last_result", "window", "support"} {
		if strings.Contains(string(page[key]), "Budi") {
			t.Errorf("%s leaks: %s", key, page[key])
		}
	}
}

func TestGuidedUpdatePage(t *testing.T) {
	g := newGuided(t, true)
	rr := g.do(http.MethodGet, "/v1/instance/updates", "")
	var page struct {
		InstallCode string `json:"install_code"`
		Supported   bool   `json:"supported"`
		Support     *licenseserver.SupportContact
		Offer       *updateOfferDTO
		Releases    []licenseserver.AvailableReleaseDTO
		Current     string `json:"current_version"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	o := page.Offer
	if page.InstallCode != "CDX-1A2B-3C4D" || !page.Supported || page.Current != "0.5.5" || len(page.Releases) != 1 ||
		page.Support == nil || page.Support.Phone != "0812" || o == nil || !o.Security || o.Level != "danger" || o.SizeBytes != 4096 || o.Notes.EN[0].Title != "Safe" {
		t.Fatalf("page = %s", rr.Body.String())
	}
	// The contact stays on screen while the License Server is down.
	g.ls.listReason = "down"
	rr = g.do(http.MethodGet, "/v1/instance/updates", "")
	if !strings.Contains(rr.Body.String(), `"phone":"0812"`) || !strings.Contains(rr.Body.String(), `"offer":null`) {
		t.Fatalf("page with the license server down = %s", rr.Body.String())
	}
}

func TestUpdateReminderFollowsTheReleaseList(t *testing.T) {
	g := newGuided(t, true)
	var last time.Time
	syncUpdateReminder(context.Background(), g.opts, &last)
	syncUpdateReminder(context.Background(), g.opts, &last) // within the hour
	g.now = g.now.Add(2 * time.Hour)
	g.ls.listReason = "down"
	syncUpdateReminder(context.Background(), g.opts, &last)
	want := []store.UpdateOffer{{Installed: "0.5.5", Available: "0.6.0", Security: true}, {Installed: "0.5.5"}}
	if !slices.Equal(g.st.offers, want) {
		t.Fatalf("offers = %+v, want %+v", g.st.offers, want)
	}
}

func TestOldBackupsAreDeletedAllOrNothing(t *testing.T) {
	g := newGuided(t, true)
	for i := range 5 {
		name := filepath.Join(g.bk.dir, fmt.Sprintf("cendoryx-2026010%d.tar.gz", i+1))
		if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := g.now.Add(time.Duration(i-10) * time.Hour)
		if err := os.Chtimes(name, at, at); err != nil {
			t.Fatal(err)
		}
	}
	g.up.dumps = updater.OldBackups{Deletable: []backup.Archive{{Name: "pre-update-20260101T000000Z.dump", Bytes: 1}}, FreeAfterBytes: 100}
	rr := g.do(http.MethodGet, "/v1/instance/updates/old-backups", "")
	if !strings.Contains(rr.Body.String(), "cendoryx-20260101.tar.gz") || !strings.Contains(rr.Body.String(), "pre-update-2026") {
		t.Fatalf("list = %d %s", rr.Code, rr.Body.String())
	}
	old := filepath.Join(g.bk.dir, "cendoryx-20260101.tar.gz")
	for _, bad := range []string{"cendoryx-20260105.tar.gz", "../cendoryx-20260101.tar.gz", "pre-update-other.dump", "server.env"} {
		body, _ := json.Marshal(map[string][]string{"names": {"cendoryx-20260101.tar.gz", "pre-update-20260101T000000Z.dump", bad}})
		if rr := g.do(http.MethodPost, "/v1/instance/updates/old-backups/delete", string(body)); rr.Code != http.StatusConflict {
			t.Fatalf("delete with %q = %d %s", bad, rr.Code, rr.Body.String())
		}
	}
	if _, err := os.Stat(old); err != nil || len(g.up.deleted) != 0 {
		t.Fatalf("a refused request deleted something: %v %v", err, g.up.deleted)
	}
	rr = g.do(http.MethodPost, "/v1/instance/updates/old-backups/delete", `{"names":["cendoryx-20260101.tar.gz","pre-update-20260101T000000Z.dump"]}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rr.Code, rr.Body.String())
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) || len(g.up.deleted) != 1 {
		t.Fatalf("not deleted: %v %v", err, g.up.deleted)
	}
}

func TestNextWindowIsNeverTheOneAlreadyOpen(t *testing.T) {
	wib := time.FixedZone("WIB", 7*3600)
	at := func(d, h, m int) time.Time { return time.Date(2026, 3, d, h, m, 0, 0, wib) }
	for _, c := range []struct {
		now, start, deadline time.Time
		from, to             string
	}{
		{at(10, 0, 59), at(10, 1, 0), at(10, 3, 30), "01:00", "04:00"},
		{at(10, 2, 0), at(11, 1, 0), at(11, 3, 30), "01:00", "04:00"},
		{at(10, 12, 0), at(10, 23, 0), at(11, 1, 30), "23:00", "02:00"},
		{at(10, 12, 0), at(11, 1, 0), at(11, 1, 20), "01:00", "01:20"},
	} {
		start, deadline := nextWindow(c.now, c.from, c.to, wib)
		if !start.Equal(c.start) || !deadline.Equal(c.deadline) {
			t.Errorf("window %s-%s at %v = %v..%v", c.from, c.to, c.now, start.In(wib), deadline.In(wib))
		}
	}
}

// The whole path against the real tables as the runtime role: approve, start, and record what
// the updater says about the failed run.
func TestGuidedUpdateOnPostgres(t *testing.T) {
	appURL, migURL := os.Getenv("CENDORYX_TEST_DATABASE_URL"), os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if appURL == "" || migURL == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL must both be set")
	}
	ctx := context.Background()
	pg, err := store.Open(ctx, appURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	mig, err := pgxpool.New(ctx, migURL)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close()
	clean := func() {
		if _, err := mig.Exec(ctx, `DELETE FROM public.update_approval; DELETE FROM public.update_run; DELETE FROM public.instance_settings WHERE key = 'updates.support'`); err != nil {
			t.Fatal(err)
		}
	}
	clean()
	defer clean()

	g := newGuided(t, true, func(o *Options) { o.UpdateStore = pg })
	const n = 6
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { codes[i] = g.approve("now").Code })
	}
	wg.Wait()
	g.tick()
	a, err := pg.LatestUpdateApproval(ctx)
	if err != nil || a == nil || a.Status != "started" || g.up.applies != 1 {
		t.Fatalf("approval = %+v applies=%d codes=%v err=%v", a, g.up.applies, codes, err)
	}

	finished := g.now.Add(time.Minute)
	g.up.history = []updater.RunRecord{{
		ID: "upd-1", Product: "cendoryx", FromVersion: "0.5.5", ToVersion: "0.6.0", Trigger: "manual", Status: "rolled_back",
		StartedAt: g.now, FinishedAt: &finished, Step: "migrate", ReasonCode: "migration_failed", Recovered: true,
		DBRestored: true, MigrationsApplied: true, ErrorMessage: "serial R58M123ABC",
		Detail: &updater.RunDetail{Migration: "0073_update_approval.sql", SQLState: "23505"},
	}}
	reconcileUpdateRuns(ctx, g.opts)
	rr := g.do(http.MethodGet, "/v1/instance/updates", "")
	var page struct {
		Last    *lastResultDTO `json:"last_result"`
		Support *licenseserver.SupportContact
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Last == nil || page.Last.Kind != "restored" || page.Last.ReasonCode != "migration_failed" || page.Support == nil {
		t.Fatalf("page = %s", rr.Body.String())
	}
	var last time.Time
	sendUpdateReports(ctx, g.opts, &last)
	if len(g.ls.reports) != 1 || g.ls.reports[0]["sqlstate"] != "23505" || g.ls.reports[0]["db_size_bytes"] != float64(1234) {
		t.Fatalf("report = %v", g.ls.reports)
	}
	runs, err := pg.ListUpdateRuns(ctx, 5)
	if err != nil || len(runs) != 1 || runs[0].ReportSentAt == nil || runs[0].NotifiedAt == nil {
		t.Fatalf("runs = %+v err=%v", runs, err)
	}
}

// ---- Guard findings on 0aa14d8 ----

func multipartBundle(content []byte) (string, []byte) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("bundle", "update.zip")
	_, _ = fw.Write(content)
	_ = mw.Close()
	return mw.FormDataContentType(), buf.Bytes()
}

// slowUpload sends half of an upload and returns once the handler has read it.
func (g *guided) slowUpload(content []byte) (finish func() *httptest.ResponseRecorder, cut func() *httptest.ResponseRecorder) {
	ct, body := multipartBundle(content)
	pr, pw := io.Pipe()
	req := httptest.NewRequest(http.MethodPost, "/v1/instance/updates/bundle", pr)
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Origin", "http://localhost:5173")
	req.AddCookie(g.cookie)
	rr, done := httptest.NewRecorder(), make(chan struct{})
	go func() {
		defer close(done)
		g.h.ServeHTTP(rr, req)
		_ = pr.Close()
	}()
	if _, err := pw.Write(body[:len(body)/2]); err != nil {
		g.t.Fatal(err)
	}
	end := func(rest []byte, err error) *httptest.ResponseRecorder {
		_, _ = pw.Write(rest)
		_ = pw.CloseWithError(err)
		<-done
		return rr
	}
	return func() *httptest.ResponseRecorder { return end(body[len(body)/2:], nil) },
		func() *httptest.ResponseRecorder { return end(nil, io.ErrUnexpectedEOF) }
}

func shaOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (g *guided) approveFile(version string, content []byte, when string) *httptest.ResponseRecorder {
	return g.do(http.MethodPost, "/v1/instance/updates/approval",
		`{"version":"`+version+`","bundle_sha256":"`+shaOf(content)+`","when":"`+when+`","accept":true}`)
}

func (g *guided) wantStaged(content []byte) {
	g.t.Helper()
	if s, ok := readStaged(g.opts); !ok || s.SHA256 != shaOf(content) {
		g.t.Fatalf("staged = %v %+v, want %s", ok, s.Version, shaOf(content))
	}
}

func stagingLeftovers(t *testing.T, dataDir string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(dataDir, "update-staging", "staging-*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestUploadIsStagedOutsideTheMsiCache(t *testing.T) {
	g := newGuided(t, true)
	// On Windows the service may not write updater-cache; a file in its place stands for that.
	if err := os.WriteFile(filepath.Join(g.opts.DataDir, "updater-cache"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if rr := g.upload(g.bundle(g.signer, "0.6.0")); rr.Code != http.StatusOK {
		t.Fatalf("upload = %d %s", rr.Code, rr.Body.String())
	}
	if _, err := os.Stat(filepath.Join(g.opts.DataDir, "update-staging", "staged-bundle")); err != nil {
		t.Fatal(err)
	}
}

func TestUploadNeedsRoomOnTheDataVolume(t *testing.T) {
	old := stagingDiskUsage
	defer func() { stagingDiskUsage = old }()
	stagingDiskUsage = func(string) (uint64, uint64, error) { return 10 << 30, 1 << 30, nil }
	g := newGuided(t, true)
	rr := g.upload(g.bundle(g.signer, "0.6.0"))
	if rr.Code != http.StatusInsufficientStorage || !strings.Contains(rr.Body.String(), "disk_low") {
		t.Fatalf("upload = %d %s", rr.Code, rr.Body.String())
	}
	if _, ok := readStaged(g.opts); ok || len(stagingLeftovers(t, g.opts.DataDir)) != 0 {
		t.Fatal("something was staged")
	}
}

func TestOnlyOneUploadAtATime(t *testing.T) {
	g := newGuided(t, true)
	content := g.bundle(g.signer, "0.6.0")
	finish, _ := g.slowUpload(content)
	second := g.upload(content)
	first := finish()
	if second.Code != http.StatusConflict || !strings.Contains(second.Body.String(), "upload_running") {
		t.Fatalf("second upload = %d %s", second.Code, second.Body.String())
	}
	if first.Code != http.StatusOK {
		t.Fatalf("first upload = %d %s", first.Code, first.Body.String())
	}
	// A cut upload leaves nothing and frees the turn.
	_, cut := g.slowUpload(content)
	if rr := cut(); rr.Code == http.StatusOK || len(stagingLeftovers(t, g.opts.DataDir)) != 0 {
		t.Fatalf("cut upload = %d, leftovers %v", rr.Code, stagingLeftovers(t, g.opts.DataDir))
	}
	if rr := g.upload(content); rr.Code != http.StatusOK {
		t.Fatalf("upload after a cut = %d %s", rr.Code, rr.Body.String())
	}
}

func TestServerStartSweepsStagingLeftovers(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"staging-123/upload", "staging-456/files/s.zip", "staged-bundle"} {
		p := filepath.Join(dir, "update-staging", filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	g := newGuided(t, true, func(o *Options) { o.DataDir = dir })
	if left, err := os.ReadDir(filepath.Join(dir, "update-staging")); err != nil || len(left) != 0 {
		t.Fatalf("left after start = %v %v", left, err)
	}
	// A complete, verified file survives a restart.
	content := g.bundle(g.signer, "0.6.0")
	if rr := g.upload(content); rr.Code != http.StatusOK {
		t.Fatalf("upload = %d %s", rr.Code, rr.Body.String())
	}
	New(g.opts)
	g.wantStaged(content)
}

func TestScheduledFileIsNotReplacedOrRemoved(t *testing.T) {
	g := newGuided(t, true)
	a, b := g.bundle(g.signer, "0.6.0"), g.bundle(g.signer, "0.6.1")
	g.upload(a)
	if rr := g.approveFile("0.6.0", a, "window"); rr.Code != http.StatusAccepted {
		t.Fatalf("approve = %d %s", rr.Code, rr.Body.String())
	}
	if rr := g.upload(b); rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "already_approved") {
		t.Fatalf("upload over a scheduled file = %d %s", rr.Code, rr.Body.String())
	}
	if rr := g.do(http.MethodDelete, "/v1/instance/updates/bundle", ""); rr.Code != http.StatusConflict {
		t.Fatalf("delete a scheduled file = %d %s", rr.Code, rr.Body.String())
	}
	g.wantStaged(a)
	g.do(http.MethodDelete, "/v1/instance/updates/approval", "")
	if rr := g.upload(b); rr.Code != http.StatusOK {
		t.Fatalf("upload after cancel = %d %s", rr.Code, rr.Body.String())
	}
}

func TestApprovalMadeDuringAnUploadKeepsItsFile(t *testing.T) {
	g := newGuided(t, true)
	a, b := g.bundle(g.signer, "0.6.0"), g.bundle(g.signer, "0.6.1")
	g.upload(a)
	finish, _ := g.slowUpload(b)
	if rr := g.approveFile("0.6.0", a, "window"); rr.Code != http.StatusAccepted {
		t.Fatalf("approve = %d %s", rr.Code, rr.Body.String())
	}
	if rr := finish(); rr.Code != http.StatusConflict {
		t.Fatalf("upload = %d %s, want 409", rr.Code, rr.Body.String())
	}
	g.wantStaged(a)
	if len(stagingLeftovers(t, g.opts.DataDir)) != 0 {
		t.Fatal("the refused upload was kept")
	}
}

func TestFileReplacedDuringApprovalChecksIsNotApproved(t *testing.T) {
	g := newGuided(t, true)
	a, b := g.bundle(g.signer, "0.6.0"), g.bundle(g.signer, "0.6.1")
	g.upload(a)
	var once sync.Once
	g.up.onPreflight = func() { once.Do(func() { g.upload(b) }) }
	rr := g.approveFile("0.6.0", a, "window")
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "version_changed") || len(g.st.approvals) != 0 {
		t.Fatalf("approve = %d %s approvals=%+v", rr.Code, rr.Body.String(), g.st.approvals)
	}
}

// Run with -race: whatever the order, an approval never points at a file that is gone.
func TestUploadDeleteAndApprovalRace(t *testing.T) {
	g := newGuided(t, true)
	a, b := g.bundle(g.signer, "0.6.0"), g.bundle(g.signer, "0.6.1")
	for range 25 {
		g.do(http.MethodDelete, "/v1/instance/updates/approval", "")
		g.upload(a)
		var wg sync.WaitGroup
		wg.Go(func() { g.upload(b) })
		wg.Go(func() { g.upload(a) })
		wg.Go(func() { g.do(http.MethodDelete, "/v1/instance/updates/bundle", "") })
		wg.Go(func() { g.approveFile("0.6.0", a, "window") })
		wg.Wait()
		if latest, _ := g.st.LatestUpdateApproval(context.Background()); latest != nil && latest.Status == "scheduled" {
			g.wantStaged(a)
		}
	}
}

func TestFileOfAnIncomparableVersionIsRefused(t *testing.T) {
	g := newGuided(t, true, func(o *Options) { o.BuildInfo = &buildinfo.Info{Version: "dev"} })
	rr := g.upload(g.bundle(g.signer, "0.6.0"))
	if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), "bundle_not_newer") {
		t.Fatalf("upload = %d %s", rr.Code, rr.Body.String())
	}
}

// Seen on real Linux: for a few seconds after a successful update the run is still open (the
// server was stopped before it learned the updater's run ID) and the updater is restarting.
func TestOlderResultIsNotShownWhileANewerAttemptIsOpen(t *testing.T) {
	g := newGuided(t, true)
	finished := g.now.Add(-time.Hour)
	failed := store.UpdateRun{
		ID: "00000000-0000-0000-0000-0000000000a1", Product: "cendoryx", FromVersion: "0.5.4", ToVersion: "0.5.5",
		Trigger: "manual", Status: "rolled_back", UpdaterRunID: "upd-old", StartedAt: g.now.Add(-61 * time.Minute), FinishedAt: &finished,
		UpdateRunEvidence: store.UpdateRunEvidence{Step: "check", ReasonCode: "not_healthy", Recovered: true, DataUnchanged: true},
	}
	open := store.UpdateRun{
		ID: "00000000-0000-0000-0000-0000000000a2", Product: "cendoryx", FromVersion: "0.5.4", ToVersion: "0.5.5",
		Trigger: "manual", Status: "running", StartedAt: g.now.Add(-time.Minute),
	}
	page := func() (last *lastResultDTO, run *runProgressDTO) {
		t.Helper()
		var p struct {
			Last *lastResultDTO  `json:"last_result"`
			Run  *runProgressDTO `json:"run"`
		}
		rr := g.do(http.MethodGet, "/v1/instance/updates", "")
		if err := json.Unmarshal(rr.Body.Bytes(), &p); err != nil || rr.Code != http.StatusOK {
			t.Fatalf("GET = %d %s", rr.Code, rr.Body.String())
		}
		return p.Last, p.Run
	}

	g.st.runs = []store.UpdateRun{open, failed}
	g.up.down = true
	last, run := page()
	if last != nil {
		t.Fatalf("while restarting: last_result = %+v, want none", last)
	}
	if run == nil || run.ID != open.ID || run.ToVersion != "0.5.5" || run.Step != "check" {
		t.Fatalf("while restarting: run = %+v, want the open run at its last step", run)
	}

	g.up.down = false
	g.up.history = []updater.RunRecord{{ID: "upd-new", Product: "cendoryx", FromVersion: "0.5.4", ToVersion: "0.5.5",
		Trigger: "manual", Status: "succeeded", StartedAt: open.StartedAt.Add(time.Second), FinishedAt: &g.now}}
	if last, run = page(); last == nil || last.Kind != "ok" || run != nil {
		t.Fatalf("once the updater answers: last_result = %+v run = %+v", last, run)
	}

	// A row nobody will ever finish must not keep the screen on "running".
	g.up.history = nil
	if last, run = page(); last != nil || run != nil {
		t.Fatalf("idle updater without the run: last_result = %+v run = %+v", last, run)
	}
	g.up.down = true
	g.st.runs[0].StartedAt = g.now.Add(-24 * time.Hour)
	g.st.runs[1].StartedAt = g.now.Add(-25 * time.Hour)
	if _, run = page(); run != nil {
		t.Fatalf("a day-old open row: run = %+v, want none", run)
	}
}

func TestOlderResultIsNotShownWhileANewerApprovalIsActive(t *testing.T) {
	g := newGuided(t, true)
	finished := g.now.Add(-time.Hour)
	g.st.runs = []store.UpdateRun{{
		ID: "00000000-0000-0000-0000-0000000000a1", Product: "cendoryx", FromVersion: "0.5.5", ToVersion: "0.6.0",
		Trigger: "manual", Status: "rolled_back", UpdaterRunID: "upd-old", StartedAt: g.now.Add(-61 * time.Minute), FinishedAt: &finished,
	}}
	lastResult := func() string {
		t.Helper()
		var p map[string]json.RawMessage
		rr := g.do(http.MethodGet, "/v1/instance/updates", "")
		if err := json.Unmarshal(rr.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return string(p["last_result"])
	}
	g.mustApprove("window")
	if got := lastResult(); got != "null" {
		t.Fatalf("scheduled: last_result = %s", got)
	}
	a, _ := g.st.LatestUpdateApproval(context.Background())
	g.st.TransitionUpdateApproval(context.Background(), a.ID, "scheduled", "cancelled", "")
	if got := lastResult(); !strings.Contains(got, "0.6.0") {
		t.Fatalf("after cancel: last_result = %s", got)
	}
	// Downloading: no run row yet.
	g.mustApprove("now")
	a, _ = g.st.LatestUpdateApproval(context.Background())
	g.st.TransitionUpdateApproval(context.Background(), a.ID, "scheduled", "starting", "")
	if got := lastResult(); got != "null" {
		t.Fatalf("starting: last_result = %s", got)
	}
	// The approval's own finished run is its result, even before the approval is settled.
	done := g.now.Add(time.Minute)
	g.st.runs = append([]store.UpdateRun{{
		ID: "00000000-0000-0000-0000-0000000000a2", Product: "cendoryx", FromVersion: "0.5.5", ToVersion: "0.6.0",
		Trigger: "manual", Status: "failed", UpdaterRunID: "upd-new", StartedAt: g.now.Add(time.Second), FinishedAt: &done,
	}}, g.st.runs...)
	if got := lastResult(); !strings.Contains(got, "0000000000a2") {
		t.Fatalf("own run finished: last_result = %s", got)
	}
}
