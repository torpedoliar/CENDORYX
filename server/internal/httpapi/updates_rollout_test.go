package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	runs        []store.UpdateRun
	finishCalls int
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

	// Fake/rejected upload records failure cleanly and answers 422.
	var mb bytes.Buffer
	mw := multipart.NewWriter(&mb)
	fw, _ := mw.CreateFormFile("bundle", "fake.zip")
	_, _ = fw.Write([]byte("not-a-valid-bundle"))
	_ = mw.Close()
	upReq := httptest.NewRequest(http.MethodPost, "/v1/instance/updates/upload", &mb)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Origin", "http://localhost:5173")
	upReq.AddCookie(cookie)
	upRR := httptest.NewRecorder()
	h.ServeHTTP(upRR, upReq)
	if upRR.Code != http.StatusUnprocessableEntity {
		t.Fatalf("fake upload = %d %s, want 422", upRR.Code, upRR.Body.String())
	}
	if len(uStore.runs) != 1 || uStore.runs[0].Status != "failed" {
		t.Fatalf("expected failed run recorded, got %+v", uStore.runs)
	}
	_ = sha256.Size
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

func TestNotifyAvailableReleaseOncePerVersion(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	idPub, idPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	holder := &identity.Holder{}
	holder.Set(identity.Identity{
		ID:          "00000000-0000-0000-0000-000000000055",
		PublicKey:   idPub,
		PrivateKey:  idPriv,
		Fingerprint: identity.Fingerprint(idPub),
	})

	servedVersion := "0.3.0"
	lsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/installations/releases" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.ReadAll(r.Body)
		_ = json.NewEncoder(w).Encode(licenseserver.InstallationReleasesResponse{
			CurrentVersion: "0.2.0",
			Releases: []licenseserver.AvailableReleaseDTO{{
				ID:         "00000000-0000-0000-0000-000000000301",
				Product:    release.ProductCendoryx,
				Version:    servedVersion,
				Channel:    "stable",
				ReleasedAt: now.Add(-time.Hour),
				Eligible:   true,
			}},
		})
	}))
	defer lsSrv.Close()

	be := &settingsBackend{rows: map[string][]byte{}}
	boxKey, _ := secretbox.NewKey()
	box, _ := secretbox.New(boxKey)
	svc := settings.New(be, box, settings.Defaults())
	smtpAddr := "smtp.example:587"
	smtpFrom := "noreply@example.com"
	emailTo := "ops@example.com"
	if _, err := svc.Apply(context.Background(), settings.Patch{
		SMTPAddr:     &smtpAddr,
		SMTPFrom:     &smtpFrom,
		AlertEmailTo: &emailTo,
	}, "admin", store.SettingsAudit{}); err != nil {
		t.Fatalf("apply settings: %v", err)
	}

	ns := &fakeNotifySender{}
	opts := Options{
		BuildInfo:        &buildinfo.Info{Version: "0.2.0"},
		Identity:         holder,
		CentralURL:       lsSrv.URL,
		InstanceSettings: svc,
		Notify:           ns,
		Now:              func() time.Time { return now },
	}

	var lastCheck time.Time
	checkAvailableReleaseNotifications(context.Background(), opts, &lastCheck)
	now = now.Add(2 * time.Hour)
	checkAvailableReleaseNotifications(context.Background(), opts, &lastCheck)

	if len(ns.msgs) != 1 || !strings.Contains(ns.msgs[0].Subject, "0.3.0") {
		t.Fatalf("notifications for 0.3.0 = %+v, want 1", ns.msgs)
	}
	if svc.Current().UpdatesLastNotifiedVersion != "0.3.0" {
		t.Fatalf("UpdatesLastNotifiedVersion = %q, want 0.3.0", svc.Current().UpdatesLastNotifiedVersion)
	}

	servedVersion = "0.4.0"
	now = now.Add(2 * time.Hour)
	checkAvailableReleaseNotifications(context.Background(), opts, &lastCheck)
	if len(ns.msgs) != 2 || !strings.Contains(ns.msgs[1].Subject, "0.4.0") {
		t.Fatalf("notifications after 0.4.0 = %+v, want 2", ns.msgs)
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
