package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/central"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/notify"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

// UpdateStore persists installation update history in public.update_run (Task 16).
type UpdateStore interface {
	InsertUpdateRun(ctx context.Context, run store.UpdateRun) (store.UpdateRun, error)
	FinishUpdateRun(ctx context.Context, id, status, toVersion, backupPath, rollbackReason, errMsg string, finishedAt time.Time) error
	SetUpdaterRunID(ctx context.Context, id, updaterRunID, toVersion string) error
	MarkUpdateRunNotified(ctx context.Context, id string, notifiedAt time.Time) error
	ListUpdateRuns(ctx context.Context, limit int) ([]store.UpdateRun, error)
}

// updateRunEvidenceStore is implemented by *store.PG: finishing a reconciled run also records
// whether the updater migrated the database or restored it, which a post-restart upgrade task
// needs to decide between a plain failure and manual recovery.
type updateRunEvidenceStore interface {
	FinishUpdateRunWithEvidence(ctx context.Context, id, status, toVersion, backupPath, rollbackReason, errMsg string, finishedAt time.Time, migrationsApplied, dbRestored bool) error
}

func registerUpdatesRoutes(mux *http.ServeMux, opts Options) {
	if opts.Auth == nil {
		return
	}
	mux.Handle("GET /v1/instance/updates", requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleGetInstanceUpdates(w, r, opts, s)
	}))
	mux.Handle("POST /v1/instance/updates/apply", requireWriteOrigin(requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleApplyInstanceUpdate(w, r, opts, s)
	}), opts))
	mux.Handle("POST /v1/instance/updates/upload", requireWriteOrigin(requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleUploadInstanceUpdate(w, r, opts, s)
	}), opts))
	mux.Handle("POST /v1/instance/updates/rollback", requireWriteOrigin(requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleRollbackInstanceUpdate(w, r, opts, s)
	}), opts))
}

func resolveLicenseServerURL(ctx context.Context, opts Options) string {
	if opts.LicenseLifecycle != nil {
		if st, err := opts.LicenseLifecycle.Status(ctx); err == nil && strings.TrimSpace(st.URL) != "" {
			return strings.TrimSpace(st.URL)
		}
	}
	return strings.TrimSpace(opts.CentralURL)
}

func licenseBlocksInstanceUpdates(eff store.EffectiveLicense) string {
	switch eff.Status {
	case store.LicenseStatusRevoked, store.LicenseStatusInvalid, store.LicenseStatusExpired, store.LicenseStatusUnavailable:
		return "license is " + string(eff.Status)
	case store.LicenseStatusUnlicensed:
		if eff.StrictUnlicensed {
			return "license is required"
		}
	}
	return ""
}

func resolveEffectiveUpdateLicense(ctx context.Context, opts Options, tenantID string) (store.EffectiveLicense, *license.Payload, time.Time, string) {
	eff := resolveEffectiveLicense(ctx, opts, tenantID)
	if block := licenseBlocksInstanceUpdates(eff); block != "" {
		return eff, nil, eff.EffectiveNow, block
	}
	return eff, eff.Payload, eff.EffectiveNow, ""
}

// mergeMDMUpdateRuns shows each run once. A database row and the updater's record of the same
// run are paired by the updater's run ID: their start times differ by however long the bundle
// took to reach the updater.
func mergeMDMUpdateRuns(dbRuns []store.UpdateRun, diskRuns []updater.RunRecord) []store.UpdateRun {
	byID := make(map[string]updater.RunRecord, len(diskRuns))
	for _, dr := range diskRuns {
		byID[dr.ID] = dr
	}
	claimed := make(map[string]bool, len(dbRuns))
	for _, r := range dbRuns {
		if r.UpdaterRunID != "" {
			claimed[r.UpdaterRunID] = true
		}
	}

	shown := make(map[string]bool, len(dbRuns))
	out := make([]store.UpdateRun, 0, len(dbRuns)+len(diskRuns))
	for _, r := range dbRuns {
		// A finished row without an ID is a request the updater never accepted.
		if r.UpdaterRunID != "" || r.Status == "running" {
			if dr, ok := matchUpdaterRun(r, diskRuns, byID, claimed); ok {
				shown[dr.ID] = true
				switch {
				case r.Status == "running" || r.Status != "rolled_back" && dr.Status == "rolled_back":
					r = diskUpdateRun(dr)
				case r.Status == dr.Status && dr.ErrorMessage != "":
					// The updater may have learned the cause after the row was finished.
					d := diskUpdateRun(dr)
					r.ErrorMessage, r.RollbackReason = d.ErrorMessage, d.RollbackReason
					r.MigrationsApplied = r.MigrationsApplied || d.MigrationsApplied
					r.DBRestored = r.DBRestored || d.DBRestored
				}
			}
		}
		out = append(out, r)
	}
	for _, dr := range diskRuns {
		if !shown[dr.ID] {
			out = append(out, diskUpdateRun(dr))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	if len(out) > 30 {
		out = out[:30]
	}
	return out
}

func diskUpdateRun(dr updater.RunRecord) store.UpdateRun {
	rbReason := ""
	if dr.Status == "rolled_back" {
		rbReason = dr.ErrorMessage
	}
	return store.UpdateRun{
		ID:             dr.ID,
		Product:        dr.Product,
		FromVersion:    dr.FromVersion,
		ToVersion:      dr.ToVersion,
		Trigger:        dr.Trigger,
		Status:         dr.Status,
		BackupPath:     dr.BackupFile,
		RollbackReason: rbReason,
		ErrorMessage:   dr.ErrorMessage,
		StartedAt:      dr.StartedAt,
		FinishedAt:     dr.FinishedAt,

		MigrationsApplied: dr.MigrationsApplied,
		DBRestored:        dr.DBRestored,
	}
}

func filterReleasesWithEffectiveLicense(rels []licenseserver.AvailableReleaseDTO, curVer string, lp *license.Payload, now time.Time, blockReason string) []licenseserver.AvailableReleaseDTO {
	if blockReason == "" && lp == nil {
		return rels
	}
	out := make([]licenseserver.AvailableReleaseDTO, 0, len(rels))
	for _, rel := range rels {
		if rel.Eligible {
			if blockReason != "" {
				rel.Eligible = false
				rel.IneligibleReason = blockReason
			} else {
				m := release.Manifest{
					FormatVersion:  release.FormatVersion,
					Product:        rel.Product,
					Version:        rel.Version,
					Channel:        rel.Channel,
					MinFromVersion: rel.MinFromVersion,
					ReleasedAt:     rel.ReleasedAt.UTC().Format(time.RFC3339),
				}
				if err := release.CheckEntitlement(m, curVer, lp, now); err != nil {
					rel.Eligible = false
					rel.IneligibleReason = err.Error()
				}
			}
		}
		out = append(out, rel)
	}
	return out
}

func handleGetInstanceUpdates(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	curVer := effectiveBuildInfo(opts).Version
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	health := uc.Health(r.Context())
	// No updater is a normal state (Docker ships none), not a failure to report.
	if !health.Configured {
		health.Error = ""
		if inContainer() {
			health.Mode = "docker"
		}
	}

	var diskRuns []updater.RunRecord
	if health.Reachable {
		diskRuns = health.History
	}
	var dbRuns []store.UpdateRun
	if opts.UpdateStore != nil {
		dbRuns, _ = opts.UpdateStore.ListUpdateRuns(r.Context(), 30)
	}

	serverURL := resolveLicenseServerURL(r.Context(), opts)
	_, lp, effNow, blockReason := resolveEffectiveUpdateLicense(r.Context(), opts, s.TenantID)
	var releases []licenseserver.AvailableReleaseDTO
	var licenseServerError string
	if serverURL != "" && opts.Identity != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		resp, err := licenseserver.FetchAvailableReleasesWithTrustCaps(ctx, serverURL, opts.Identity.Current(), release.ProductCendoryx, curVer, opts.Now(), licenseserver.TrustCapsSpec{
			Ring:            opts.LicenseKeys,
			Source:          opts.LicenseTrustSource,
			OverrideIgnored: opts.LicenseOverrideIgnored,
		})
		cancel()
		if err != nil {
			licenseServerError = err.Error()
		} else {
			releases = filterReleasesWithEffectiveLicense(resp.Releases, curVer, lp, effNow, blockReason)
		}
	}

	var maintUntil *time.Time
	var term, edition string
	if lp != nil {
		maintUntil = lp.MaintenanceUntil
		term = lp.Term
		edition = lp.Edition
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"current_version":      curVer,
		"license_server_url":   serverURL,
		"license_server_error": licenseServerError,
		"maintenance_until":    maintUntil,
		"license_term":         term,
		"license_edition":      edition,
		"updater":              health,
		"releases":             releases,
		"history":              mergeMDMUpdateRuns(dbRuns, diskRuns),
	})
}

func handleApplyInstanceUpdate(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	if rc := http.NewResponseController(w); rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(11 * time.Minute))
	}
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	if !uc.Configured() {
		writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "updater_unconfigured", Reason: "updater service is not configured"})
		return
	}
	serverURL := resolveLicenseServerURL(r.Context(), opts)
	if serverURL == "" || opts.Identity == nil {
		writeJSON(w, http.StatusConflict, statusResponse{Status: "license_server_unavailable", Reason: "license server connection and installation identity are required"})
		return
	}
	var req struct {
		ReleaseID string `json:"release_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "release_id is required"})
		return
	}
	relID := ids.Normalize(req.ReleaseID)
	if !ids.IsUUID(relID) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "valid release_id is required"})
		return
	}
	_, lp, _, blockReason := resolveEffectiveUpdateLicense(r.Context(), opts, s.TenantID)
	if blockReason != "" {
		writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: blockReason})
		return
	}
	run, code, status, reason := triggerInstanceUpdateFromRelease(r.Context(), opts, uc, serverURL, relID, "manual", s.Email, lp)
	if status != "" {
		writeJSON(w, code, statusResponse{Status: status, Reason: reason})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "running", "run": run})
}

func triggerInstanceUpdateFromRelease(ctx context.Context, opts Options, uc *updater.Client, serverURL, relID, trigger, actorEmail string, lp *license.Payload) (store.UpdateRun, int, string, string) {
	tmpFile, err := os.CreateTemp("", "cdx-inst-upd-*.tar.gz")
	if err != nil {
		return store.UpdateRun{}, http.StatusInternalServerError, "storage_error", "cannot allocate bundle staging file"
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpPath)

	curVer := effectiveBuildInfo(opts).Version
	now := opts.Now()
	if err := licenseserver.DownloadReleaseBundle(ctx, serverURL, opts.Identity.Current(), relID, curVer, tmpPath, now); err != nil {
		return store.UpdateRun{}, http.StatusForbidden, "download_denied", err.Error()
	}

	f, err := os.Open(tmpPath)
	if err != nil {
		return store.UpdateRun{}, http.StatusInternalServerError, "storage_error", "cannot open staged bundle"
	}
	defer f.Close()

	var run store.UpdateRun
	if opts.UpdateStore != nil {
		run, _ = opts.UpdateStore.InsertUpdateRun(ctx, store.UpdateRun{
			Product:     release.ProductCendoryx,
			FromVersion: curVer,
			ToVersion:   "",
			Trigger:     trigger,
			Status:      "running",
			TriggeredBy: actorEmail,
			StartedAt:   now,
		})
	}

	updRun, applyErr := uc.Apply(ctx, updater.ApplyParams{
		Filename:       "cendoryx-update.tar.gz",
		Bundle:         f,
		Trigger:        trigger,
		CurrentVersion: curVer,
		LicensePayload: lp,
		Async:          true,
	})
	if applyErr != nil {
		if opts.UpdateStore != nil && run.ID != "" {
			if updRun.ID != "" || updRun.ToVersion != "" {
				_ = opts.UpdateStore.SetUpdaterRunID(ctx, run.ID, updRun.ID, updRun.ToVersion)
			}
			_ = opts.UpdateStore.FinishUpdateRun(ctx, run.ID, "failed", updRun.ToVersion, "", "", applyErr.Error(), opts.Now())
		}
		return run, http.StatusUnprocessableEntity, "update_rejected", applyErr.Error()
	}
	run.UpdaterRunID = updRun.ID
	if updRun.ToVersion != "" {
		run.ToVersion = updRun.ToVersion
	}
	if opts.UpdateStore != nil && run.ID != "" && (updRun.ID != "" || updRun.ToVersion != "") {
		_ = opts.UpdateStore.SetUpdaterRunID(ctx, run.ID, updRun.ID, updRun.ToVersion)
	}
	return run, 0, "", ""
}

func handleUploadInstanceUpdate(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	if rc := http.NewResponseController(w); rc != nil {
		_ = rc.SetReadDeadline(time.Now().Add(10 * time.Minute))
		_ = rc.SetWriteDeadline(time.Now().Add(11 * time.Minute))
	}
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	if !uc.Configured() {
		writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "updater_unconfigured", Reason: "updater service is not configured"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "multipart bundle upload required"})
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, hdr, err := r.FormFile("bundle")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "bundle file field is required"})
		return
	}
	defer f.Close()

	curVer := effectiveBuildInfo(opts).Version
	now := opts.Now()
	_, lp, _, blockReason := resolveEffectiveUpdateLicense(r.Context(), opts, s.TenantID)
	if blockReason != "" {
		writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: blockReason})
		return
	}

	var run store.UpdateRun
	if opts.UpdateStore != nil {
		run, _ = opts.UpdateStore.InsertUpdateRun(r.Context(), store.UpdateRun{
			Product:     release.ProductCendoryx,
			FromVersion: curVer,
			ToVersion:   "",
			Trigger:     "upload",
			Status:      "running",
			TriggeredBy: s.Email,
			StartedAt:   now,
		})
	}
	updRun, applyErr := uc.Apply(r.Context(), updater.ApplyParams{
		Filename:       hdr.Filename,
		Bundle:         f,
		Trigger:        "upload",
		CurrentVersion: curVer,
		LicensePayload: lp,
		Async:          true,
	})
	if applyErr != nil {
		if opts.UpdateStore != nil && run.ID != "" {
			if updRun.ID != "" || updRun.ToVersion != "" {
				_ = opts.UpdateStore.SetUpdaterRunID(r.Context(), run.ID, updRun.ID, updRun.ToVersion)
			}
			_ = opts.UpdateStore.FinishUpdateRun(r.Context(), run.ID, "failed", updRun.ToVersion, "", "", applyErr.Error(), opts.Now())
		}
		writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "update_rejected", Reason: applyErr.Error()})
		return
	}
	run.UpdaterRunID = updRun.ID
	if updRun.ToVersion != "" {
		run.ToVersion = updRun.ToVersion
	}
	if opts.UpdateStore != nil && run.ID != "" && (updRun.ID != "" || updRun.ToVersion != "") {
		_ = opts.UpdateStore.SetUpdaterRunID(r.Context(), run.ID, updRun.ID, updRun.ToVersion)
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "running", "run": run})
}

func handleRollbackInstanceUpdate(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	if !uc.Configured() {
		writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "updater_unconfigured", Reason: "updater service is not configured"})
		return
	}

	curVer := effectiveBuildInfo(opts).Version
	now := opts.Now()
	var run store.UpdateRun
	if opts.UpdateStore != nil {
		run, _ = opts.UpdateStore.InsertUpdateRun(r.Context(), store.UpdateRun{
			Product:     release.ProductCendoryx,
			FromVersion: curVer,
			ToVersion:   "",
			Trigger:     "rollback",
			Status:      "running",
			TriggeredBy: s.Email,
			StartedAt:   now,
		})
	}

	updRun, rbErr := uc.Rollback(r.Context(), "rollback", true)
	if rbErr != nil {
		if opts.UpdateStore != nil && run.ID != "" {
			if updRun.ID != "" || updRun.ToVersion != "" {
				_ = opts.UpdateStore.SetUpdaterRunID(r.Context(), run.ID, updRun.ID, updRun.ToVersion)
			}
			_ = opts.UpdateStore.FinishUpdateRun(r.Context(), run.ID, "failed", updRun.ToVersion, "", "", rbErr.Error(), opts.Now())
		}
		writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "rollback_rejected", Reason: rbErr.Error()})
		return
	}
	run.UpdaterRunID = updRun.ID
	if updRun.ToVersion != "" {
		run.ToVersion = updRun.ToVersion
	}
	if opts.UpdateStore != nil && run.ID != "" && (updRun.ID != "" || updRun.ToVersion != "") {
		_ = opts.UpdateStore.SetUpdaterRunID(r.Context(), run.ID, updRun.ID, updRun.ToVersion)
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "running", "run": run})
}

// StartUpdateScheduler polls every 30s to reconcile completed updater runs, notify about
// new eligible releases, and apply updates during the configured maintenance window.
func StartUpdateScheduler(ctx context.Context, opts Options) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	if !uc.Configured() {
		return
	}
	reconcileUpdateRuns(ctx, opts)
	var lastReleaseCheck time.Time
	checkAvailableReleaseNotifications(ctx, opts, &lastReleaseCheck)

	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	lastDay := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			reconcileUpdateRuns(ctx, opts)
			if opts.InstanceSettings == nil || opts.Identity == nil {
				continue
			}
			checkAvailableReleaseNotifications(ctx, opts, &lastReleaseCheck)
			runScheduledUpdateTick(ctx, opts, uc, &lastDay)
		}
	}
}

func runScheduledUpdateTick(ctx context.Context, opts Options, uc *updater.Client, lastDay *string) {
	snap := opts.InstanceSettings.Current()
	if !snap.UpdatesWindowEnabled {
		return
	}
	nowLocal := opts.Now().Local()
	day := nowLocal.Format("2006-01-02")
	if day == *lastDay || nowLocal.Format("15:04") != snap.UpdatesWindowTime {
		return
	}
	*lastDay = day
	serverURL := resolveLicenseServerURL(ctx, opts)
	if serverURL == "" {
		return
	}
	curVer := effectiveBuildInfo(opts).Version
	resp, err := licenseserver.FetchAvailableReleasesWithTrustCaps(ctx, serverURL, opts.Identity.Current(), release.ProductCendoryx, curVer, opts.Now(), licenseserver.TrustCapsSpec{
		Ring:            opts.LicenseKeys,
		Source:          opts.LicenseTrustSource,
		OverrideIgnored: opts.LicenseOverrideIgnored,
	})
	if err != nil {
		return
	}
	_, lp, effNow, blockReason := resolveEffectiveUpdateLicense(ctx, opts, "")
	if blockReason != "" {
		slog.Warn("scheduled cendoryx update skipped due to license state", "reason", blockReason)
		return
	}
	rels := filterReleasesWithEffectiveLicense(resp.Releases, curVer, lp, effNow, "")
	best := pickBestEligibleRelease(rels, snap.UpdatesChannel, "")
	if best == nil {
		return
	}
	if _, _, code, msg := triggerInstanceUpdateFromRelease(ctx, opts, uc, serverURL, best.ID, "scheduled", "scheduler", lp); code != "" {
		slog.Warn("scheduled cendoryx update skipped/failed", "code", code, "reason", msg)
	}
}

func pickBestEligibleRelease(rels []licenseserver.AvailableReleaseDTO, channel, minExclusiveVersion string) *licenseserver.AvailableReleaseDTO {
	var best *licenseserver.AvailableReleaseDTO
	for i := range rels {
		rel := rels[i]
		if !rel.Eligible {
			continue
		}
		if channel == "stable" && rel.Channel != "stable" {
			continue
		}
		if minExclusiveVersion != "" {
			if c, okCmp := release.CompareSemver(rel.Version, minExclusiveVersion); okCmp {
				if c <= 0 {
					continue
				}
			} else if rel.Version == minExclusiveVersion {
				continue
			}
		}
		if best == nil {
			best = &rel
		} else if c, okCmp := release.CompareSemver(rel.Version, best.Version); okCmp && c > 0 {
			best = &rel
		}
	}
	return best
}

func checkAvailableReleaseNotifications(ctx context.Context, opts Options, lastCheck *time.Time) {
	if opts.InstanceSettings == nil || opts.Identity == nil {
		return
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	now := opts.Now()
	if lastCheck != nil && !lastCheck.IsZero() && now.Sub(*lastCheck) < time.Hour {
		return
	}
	serverURL := resolveLicenseServerURL(ctx, opts)
	if serverURL == "" {
		return
	}
	if lastCheck != nil {
		*lastCheck = now
	}
	curVer := effectiveBuildInfo(opts).Version
	fetchCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	resp, err := licenseserver.FetchAvailableReleasesWithTrustCaps(fetchCtx, serverURL, opts.Identity.Current(), release.ProductCendoryx, curVer, now, licenseserver.TrustCapsSpec{
		Ring:            opts.LicenseKeys,
		Source:          opts.LicenseTrustSource,
		OverrideIgnored: opts.LicenseOverrideIgnored,
	})
	cancel()
	if err != nil {
		return
	}
	_, lp, effNow, blockReason := resolveEffectiveUpdateLicense(ctx, opts, "")
	if blockReason != "" {
		return
	}
	rels := filterReleasesWithEffectiveLicense(resp.Releases, curVer, lp, effNow, "")
	snap := opts.InstanceSettings.Current()
	best := pickBestEligibleRelease(rels, snap.UpdatesChannel, curVer)
	if best == nil {
		return
	}
	if snap.UpdatesLastNotifiedVersion != "" {
		if c, okCmp := release.CompareSemver(best.Version, snap.UpdatesLastNotifiedVersion); okCmp {
			if c <= 0 {
				return
			}
		} else if best.Version == snap.UpdatesLastNotifiedVersion {
			return
		}
	}
	subject := fmt.Sprintf("[Cendoryx] Update available: %s", best.Version)
	body := fmt.Sprintf("A new Cendoryx update (%s, channel %s) is available. Current version: %s.", best.Version, best.Channel, curVer)
	if sendUpdateNotification(ctx, opts, snap, subject, body) {
		ver := best.Version
		if _, err := opts.InstanceSettings.Apply(ctx, settings.Patch{UpdatesLastNotifiedVersion: &ver}, "system:update-notifier", store.SettingsAudit{}); err != nil {
			slog.Warn("save last notified release version failed", "version", ver, "error", err)
		}
	}
}

// centralUpgradeFinalizer is implemented by the central task API: it resolves a task left
// executing for an async upgrade once the updater's run has a terminal record.
type centralUpgradeFinalizer interface {
	FinalizeAsyncUpgrade(ctx context.Context, taskID, updaterRunID string, out central.UpdateRunOutcome, toVersion, errMessage string) (bool, error)
}

// finalizeCentralUpgrade links an updater record back to the central task that started it. The
// task id is carried in update_run.triggered_by as "central:<task id>", and the method itself
// is a compare-and-swap that ignores a task no longer executing or bound to another run.
func finalizeCentralUpgrade(ctx context.Context, opts Options, dbRun store.UpdateRun, hr updater.RunRecord) {
	fin, ok := opts.CentralTasks.(centralUpgradeFinalizer)
	if !ok {
		return
	}
	taskID, found := strings.CutPrefix(dbRun.TriggeredBy, "central:")
	if !found || !ids.IsUUID(ids.Normalize(taskID)) {
		return
	}
	updaterRunID := firstNonEmpty(hr.ID, dbRun.UpdaterRunID)
	if updaterRunID == "" {
		return
	}
	out := central.UpdateRunOutcome{
		Status:           hr.Status,
		Trigger:          firstNonEmpty(hr.Trigger, dbRun.Trigger),
		DatabaseMigrated: hr.MigrationsApplied || dbRun.MigrationsApplied,
		DatabaseRestored: hr.DBRestored || dbRun.DBRestored,
		Reason:           hr.ErrorMessage,
		BackupRef:        firstNonEmpty(hr.BackupFile, dbRun.BackupPath),
	}
	if _, err := fin.FinalizeAsyncUpgrade(ctx, ids.Normalize(taskID), updaterRunID, out, hr.ToVersion, hr.ErrorMessage); err != nil {
		slog.Warn("finalize central upgrade task failed", "task_id", taskID, "error", err)
	}
}

func reconcileUpdateRuns(ctx context.Context, opts Options) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	if !uc.Configured() || opts.UpdateStore == nil {
		return
	}
	dbRuns, err := opts.UpdateStore.ListUpdateRuns(ctx, 30)
	if err != nil || len(dbRuns) == 0 {
		return
	}
	health := uc.Health(ctx)
	if !health.Reachable || len(health.History) == 0 {
		return
	}

	byID := make(map[string]updater.RunRecord, len(health.History))
	for _, hr := range health.History {
		if hr.ID != "" {
			byID[hr.ID] = hr
		}
	}
	claimed := make(map[string]bool, len(dbRuns))
	for _, r := range dbRuns {
		if r.UpdaterRunID != "" {
			claimed[r.UpdaterRunID] = true
		}
	}

	tenantID := resolveAuditTenantID(ctx, opts)

	for _, dbRun := range dbRuns {
		if dbRun.Status != "running" && dbRun.NotifiedAt != nil {
			continue
		}
		hr, ok := matchUpdaterRun(dbRun, health.History, byID, claimed)
		if !ok || !isTerminalUpdateStatus(hr.Status) {
			continue
		}
		if dbRun.UpdaterRunID == "" && hr.ID != "" {
			_ = opts.UpdateStore.SetUpdaterRunID(ctx, dbRun.ID, hr.ID, hr.ToVersion)
		}

		finishedAt := opts.Now()
		if hr.FinishedAt != nil && !hr.FinishedAt.IsZero() {
			finishedAt = *hr.FinishedAt
		}
		fromVer := firstNonEmpty(hr.FromVersion, dbRun.FromVersion)
		toVer := firstNonEmpty(hr.ToVersion, dbRun.ToVersion)
		trigger := firstNonEmpty(hr.Trigger, dbRun.Trigger)
		product := firstNonEmpty(hr.Product, dbRun.Product)
		rbReason := ""
		if hr.Status == "rolled_back" {
			rbReason = hr.ErrorMessage
		}

		if dbRun.Status == "running" {
			finished := false
			if ev, ok := opts.UpdateStore.(updateRunEvidenceStore); ok {
				// Persist what the updater actually did first: the task resolution below
				// reads it back to tell a plain failure from manual recovery.
				if err := ev.FinishUpdateRunWithEvidence(ctx, dbRun.ID, hr.Status, toVer, hr.BackupFile, rbReason, hr.ErrorMessage, finishedAt, hr.MigrationsApplied, hr.DBRestored); err != nil {
					slog.Warn("reconcile finish update run failed", "run_id", dbRun.ID, "error", err)
				} else {
					finished = true
					dbRun.MigrationsApplied = dbRun.MigrationsApplied || hr.MigrationsApplied
					dbRun.DBRestored = dbRun.DBRestored || hr.DBRestored
				}
			} else if err := opts.UpdateStore.FinishUpdateRun(ctx, dbRun.ID, hr.Status, toVer, hr.BackupFile, rbReason, hr.ErrorMessage, finishedAt); err != nil {
				slog.Warn("reconcile finish update run failed", "run_id", dbRun.ID, "error", err)
			} else {
				finished = true
			}
			if !finished {
				continue
			}
			// A central upgrade task stays 'executing' until this point: the updater's
			// terminal record is what proves the swap finished, so finalize the task now
			// instead of leaving it executing forever.
			finalizeCentralUpgrade(ctx, opts, dbRun, hr)
		}

		if dbRun.NotifiedAt != nil {
			continue
		}

		if opts.Audit != nil {
			details := map[string]string{
				"run_id":       dbRun.ID,
				"product":      product,
				"from_version": fromVer,
				"to_version":   toVer,
				"trigger":      trigger,
				"status":       hr.Status,
			}
			if hr.ErrorMessage != "" {
				details["error"] = hr.ErrorMessage
			}
			if err := opts.Audit.RecordAdminAudit(ctx, tenantID, actorForUpdateRun(dbRun), "instance.update."+hr.Status, details, finishedAt); err != nil {
				slog.Warn("record update audit failed", "run_id", dbRun.ID, "error", err)
			}
		}

		if hr.Status == "succeeded" && opts.InstanceSettings != nil {
			_ = opts.InstanceSettings.Load(ctx)
			if opts.InstanceSettings.Current().AgentUpdateRolloutPercent != 0 &&
				opts.Apps != nil && opts.AgentPackage != "" && tenantID != "" {
				if rel, err := opts.Apps.GetLatestReleaseForChannel(ctx, tenantID, opts.AgentPackage, "pilot"); err == nil && !rel.CreatedAt.Before(dbRun.StartedAt) {
					zero := 0
					if _, err := opts.InstanceSettings.Apply(ctx, settings.Patch{AgentUpdateRolloutPercent: &zero}, "system:update-reconcile", store.SettingsAudit{}); err != nil {
						slog.Warn("reset agent rollout percent failed", "error", err)
					}
				}
			}
		}

		if opts.InstanceSettings != nil && opts.Notify != nil {
			snap := opts.InstanceSettings.Current()
			subject, body := formatUpdateRunNotification(product, fromVer, toVer, trigger, hr.Status, hr.ErrorMessage)
			sendUpdateNotification(ctx, opts, snap, subject, body)
		}

		_ = opts.UpdateStore.MarkUpdateRunNotified(ctx, dbRun.ID, opts.Now())

		if opts.LicenseLifecycle != nil {
			_ = opts.LicenseLifecycle.TriggerCheckIn(ctx)
		}
	}
}

func isTerminalUpdateStatus(status string) bool {
	return status == "succeeded" || status == "rolled_back" || status == "failed"
}

func matchUpdaterRun(dbRun store.UpdateRun, history []updater.RunRecord, byID map[string]updater.RunRecord, claimed map[string]bool) (updater.RunRecord, bool) {
	if dbRun.UpdaterRunID != "" {
		hr, ok := byID[dbRun.UpdaterRunID]
		return hr, ok
	}
	var best updater.RunRecord
	var bestDiff time.Duration
	found := false
	for _, hr := range history {
		if hr.ID != "" && claimed[hr.ID] {
			continue
		}
		if hr.Product != dbRun.Product || hr.Trigger != dbRun.Trigger {
			continue
		}
		if dbRun.ToVersion != "" && hr.ToVersion != "" && hr.ToVersion != dbRun.ToVersion {
			continue
		}
		diff := hr.StartedAt.Sub(dbRun.StartedAt)
		if diff < 0 {
			diff = -diff
		}
		if diff > 5*time.Minute {
			continue
		}
		if !found || diff < bestDiff {
			best = hr
			bestDiff = diff
			found = true
		}
	}
	if found && best.ID != "" {
		claimed[best.ID] = true
	}
	return best, found
}

func resolveAuditTenantID(ctx context.Context, opts Options) string {
	if strings.TrimSpace(opts.TenantID) != "" {
		return opts.TenantID
	}
	if resolver, ok := opts.Audit.(interface {
		InstanceAuditTenantID(context.Context) (string, error)
	}); ok && resolver != nil {
		if tid, err := resolver.InstanceAuditTenantID(ctx); err == nil {
			return tid
		}
	}
	if resolver, ok := opts.UpdateStore.(interface {
		InstanceAuditTenantID(context.Context) (string, error)
	}); ok && resolver != nil {
		if tid, err := resolver.InstanceAuditTenantID(ctx); err == nil {
			return tid
		}
	}
	return ""
}

func actorForUpdateRun(dbRun store.UpdateRun) store.AuditActor {
	switch dbRun.TriggeredBy {
	case "":
		return store.AuditActor{Kind: "system", Identifier: "system:updater"}
	case "scheduler":
		return store.AuditActor{Kind: "system", Identifier: "system:scheduler"}
	default:
		return store.AuditActor{Kind: "admin", Identifier: dbRun.TriggeredBy}
	}
}

func formatUpdateRunNotification(product, fromVer, toVer, trigger, status, errMsg string) (string, string) {
	if product == "" {
		product = release.ProductCendoryx
	}
	verSpan := strings.TrimSpace(fromVer) + " -> " + strings.TrimSpace(toVer)
	subject := fmt.Sprintf("[Cendoryx] Update %s (%s)", status, verSpan)
	body := fmt.Sprintf("Product: %s\nStatus: %s\nVersion: %s\nTrigger: %s", product, status, verSpan, trigger)
	if strings.TrimSpace(errMsg) != "" {
		body += "\nDetails: " + strings.TrimSpace(errMsg)
	}
	return subject, body
}

func sendUpdateNotification(ctx context.Context, opts Options, snap settings.Snapshot, subject, body string) bool {
	if opts.Notify == nil {
		return false
	}
	sent := false
	if snap.EmailReady() && strings.TrimSpace(snap.AlertEmailTo) != "" {
		if err := opts.Notify.Send(ctx, notify.Message{
			Channel:     "email",
			Destination: strings.TrimSpace(snap.AlertEmailTo),
			Subject:     subject,
			Body:        body,
		}); err != nil {
			slog.Warn("update email notification failed", "error", err)
		} else {
			sent = true
		}
	}
	if snap.TelegramReady() && strings.TrimSpace(snap.AlertTelegramChatID) != "" {
		if err := opts.Notify.Send(ctx, notify.Message{
			Channel:     "telegram",
			Destination: strings.TrimSpace(snap.AlertTelegramChatID),
			Subject:     subject,
			Body:        body,
		}); err != nil {
			slog.Warn("update telegram notification failed", "error", err)
		} else {
			sent = true
		}
	}
	return sent
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
