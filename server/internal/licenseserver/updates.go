package licenseserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

func registerUpdateRoutes(mux *http.ServeMux, opts Options) {
	// Installation-facing release catalog & bundle download (signed with installation Ed25519 key).
	mux.HandleFunc("POST /v1/installations/releases", func(w http.ResponseWriter, r *http.Request) {
		handleInstallationReleases(w, r, opts)
	})
	mux.HandleFunc("POST /v1/installations/releases/{id}/download", func(w http.ResponseWriter, r *http.Request) {
		handleInstallationReleaseDownload(w, r, opts)
	})
	mux.Handle("PUT /v1/installations/{id}/pin", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		handleSetInstallationPin(w, r, opts, actor)
	})))

	// License Server operator self-update routes (Owner only).
	mux.Handle("GET /v1/self-updates", requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		handleGetSelfUpdates(w, r, opts)
	}))
	mux.Handle("POST /v1/self-updates/apply", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		handleApplySelfUpdate(w, r, opts, actor)
	})))
	mux.Handle("POST /v1/self-updates/upload", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		handleUploadSelfUpdate(w, r, opts, actor)
	})))
}

func activeInstallationLicensePayload(inst Installation) (*license.Payload, string) {
	if inst.LatestLicense == nil {
		return nil, "no active license is issued for this installation"
	}
	if inst.LatestLicense.RevokedAt != nil {
		return nil, "installation license has been revoked"
	}
	var f license.File
	if len(inst.LatestLicense.SignedFile) > 0 && json.Unmarshal(inst.LatestLicense.SignedFile, &f) == nil && f.License.Edition != "" {
		lp := f.License
		return &lp, ""
	}
	return &license.Payload{
		InstanceID:       inst.ID,
		KeyID:            inst.LatestLicense.KeyID,
		FormatVersion:    inst.LatestLicense.FormatVersion,
		Seats:            inst.LatestLicense.Seats,
		Edition:          inst.LatestLicense.Edition,
		Term:             inst.LatestLicense.Term,
		IssuedAt:         inst.LatestLicense.IssuedAt,
		ExpiresAt:        inst.LatestLicense.ExpiresAt,
		MaintenanceUntil: inst.LatestLicense.MaintenanceUntil,
	}, ""
}

func verifyInstallationReleaseRequest(w http.ResponseWriter, r *http.Request, opts Options) (SignedInstallationReleasesRequest, Installation, *license.Payload, string, bool) {
	var req SignedInstallationReleasesRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return SignedInstallationReleasesRequest{}, Installation{}, nil, "", false
	}
	req.InstanceID = ids.Normalize(req.InstanceID)
	if !ids.IsUUID(req.InstanceID) {
		writeError(w, http.StatusBadRequest, "invalid_request", "valid instance_id is required")
		return SignedInstallationReleasesRequest{}, Installation{}, nil, "", false
	}
	if req.Product == "" {
		req.Product = release.ProductCendoryx
	}
	if !release.ValidProduct(req.Product) {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid product")
		return SignedInstallationReleasesRequest{}, Installation{}, nil, "", false
	}
	now := opts.now()
	inst, err := opts.Store.GetInstallation(r.Context(), req.InstanceID, now)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "installation not registered")
		return SignedInstallationReleasesRequest{}, Installation{}, nil, "", false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "failed to load installation")
		return SignedInstallationReleasesRequest{}, Installation{}, nil, "", false
	}
	if err := VerifyInstallationReleasesRequest(req, inst.PublicKey, inst.KeyFingerprint, now); err != nil {
		writeError(w, http.StatusUnauthorized, "unauthenticated", err.Error())
		return SignedInstallationReleasesRequest{}, Installation{}, nil, "", false
	}
	lp, noLicReason := activeInstallationLicensePayload(inst)
	return req, inst, lp, noLicReason, true
}

func checkReleaseRecordEntitlement(rec ReleaseRecord, currentVersion string, lp *license.Payload, noLicReason string, kr license.KeyRing, now time.Time) (release.Manifest, bool, string) {
	var m release.Manifest
	if err := json.Unmarshal(rec.Manifest, &m); err != nil {
		return release.Manifest{}, false, "invalid manifest"
	}
	if kr.Len() > 0 {
		if err := release.VerifyManifest(m, kr); err != nil {
			return m, false, "untrusted release signature: " + err.Error()
		}
	}
	if noLicReason != "" {
		return m, false, noLicReason
	}
	if err := release.CheckEntitlement(m, currentVersion, lp, now); err != nil {
		return m, false, err.Error()
	}
	return m, true, ""
}

func handleSetInstallationPin(w http.ResponseWriter, r *http.Request, opts Options, actor Operator) {
	id := ids.Normalize(r.PathValue("id"))
	if !ids.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation id")
		return
	}
	var req struct {
		Version string `json:"version"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	ver := strings.TrimSpace(req.Version)
	if ver != "" {
		if _, _, _, _, ok := release.ParseSemver(ver); !ok {
			writeError(w, http.StatusBadRequest, "invalid_request", "version must be valid semver (e.g. 1.2.3)")
			return
		}
		ver = strings.TrimPrefix(ver, "v")
	}
	inst, err := opts.Store.SetInstallationPin(r.Context(), id, ver, actor.Email)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "installation not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "failed to update installation pin")
		return
	}
	writeJSON(w, http.StatusOK, inst)
}

func handleInstallationReleases(w http.ResponseWriter, r *http.Request, opts Options) {
	req, inst, lp, noLicReason, ok := verifyInstallationReleaseRequest(w, r, opts)
	if !ok {
		return
	}
	list, err := opts.Store.ListReleases(r.Context(), req.Product)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "failed to list releases")
		return
	}
	kr := resolveReleaseKeys(opts)
	now := opts.now()
	out := InstallationReleasesResponse{
		CurrentVersion: req.CurrentVersion,
		Releases:       make([]AvailableReleaseDTO, 0, len(list)),
	}
	if lp != nil {
		out.MaintenanceUntil = lp.MaintenanceUntil
		out.Term = lp.Term
		out.Edition = lp.Edition
	}
	for _, rec := range list {
		if rec.YankedAt != nil {
			continue
		}
		_, eligible, reason := checkReleaseRecordEntitlement(rec, req.CurrentVersion, lp, noLicReason, kr, now)
		if eligible && inst.PinnedVersion != "" {
			if c, cmpOK := release.CompareSemver(rec.Version, inst.PinnedVersion); cmpOK && c > 0 {
				eligible = false
				reason = "pinned to v" + inst.PinnedVersion
			}
		}
		out.Releases = append(out.Releases, AvailableReleaseDTO{
			ID:                 rec.ID,
			Product:            rec.Product,
			Version:            rec.Version,
			Channel:            rec.effectiveChannel(),
			MinFromVersion:     rec.MinFromVersion,
			ReleaseNotes:       rec.ReleaseNotes,
			ReleasedAt:         rec.ReleasedAt,
			SignerKeyID:        rec.SignerKeyID,
			Eligible:           eligible,
			IneligibleReason:   reason,
			AndroidPackage:     rec.AndroidPackage,
			AndroidVersionCode: rec.AndroidVersionCode,
			AndroidVersionName: rec.AndroidVersionName,
			Artifacts:          rec.Artifacts,
		})
	}
	sort.Slice(out.Releases, func(i, j int) bool {
		if c, ok := release.CompareSemver(out.Releases[i].Version, out.Releases[j].Version); ok && c != 0 {
			return c > 0
		}
		return out.Releases[i].ReleasedAt.After(out.Releases[j].ReleasedAt)
	})
	writeJSON(w, http.StatusOK, out)
}

func handleInstallationReleaseDownload(w http.ResponseWriter, r *http.Request, opts Options) {
	id := ids.Normalize(r.PathValue("id"))
	if !ids.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid release id")
		return
	}
	req, inst, lp, noLicReason, ok := verifyInstallationReleaseRequest(w, r, opts)
	if !ok {
		return
	}
	rec, err := opts.Store.GetRelease(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "release not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "failed to load release")
		return
	}
	if rec.YankedAt != nil {
		writeError(w, http.StatusForbidden, "release_yanked", "release has been yanked")
		return
	}
	if inst.PinnedVersion != "" {
		if c, cmpOK := release.CompareSemver(rec.Version, inst.PinnedVersion); cmpOK && c > 0 {
			writeError(w, http.StatusForbidden, "pinned", "pinned to v"+inst.PinnedVersion)
			return
		}
	}
	kr := resolveReleaseKeys(opts)
	m, eligible, reason := checkReleaseRecordEntitlement(rec, req.CurrentVersion, lp, noLicReason, kr, opts.now())
	if !eligible {
		writeError(w, http.StatusForbidden, "entitlement_denied", reason)
		return
	}
	bundleFile, err := stageReleaseTarGz(r.Context(), opts, rec, m)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "bundle_error", err.Error())
		return
	}
	defer func() {
		name := bundleFile.Name()
		_ = bundleFile.Close()
		_ = os.Remove(name)
	}()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("%s-%s.tar.gz", rec.Product, rec.Version)))
	http.ServeContent(w, r, fmt.Sprintf("%s-%s.tar.gz", rec.Product, rec.Version), rec.ReleasedAt, bundleFile)
}

func stageReleaseTarGz(ctx context.Context, opts Options, rec ReleaseRecord, m release.Manifest) (*os.File, error) {
	filtered := make([]release.ArtifactSpec, 0, len(m.Artifacts))
	for _, a := range m.Artifacts {
		if a.Kind == "docker-archive" {
			continue
		}
		filtered = append(filtered, a)
	}
	m.Artifacts = filtered
	return stageFilteredReleaseTarGz(ctx, opts, rec, m)
}

func stageFilteredReleaseTarGz(ctx context.Context, opts Options, rec ReleaseRecord, m release.Manifest) (*os.File, error) {
	storageRoot, err := resolveReleaseStorageDir(ctx, opts)
	if err != nil {
		return nil, err
	}
	relDir := filepath.Join(storageRoot, filepath.FromSlash(rec.StorageRelDir))
	f, err := os.CreateTemp("", "cdx-bundle-*.tar.gz")
	if err != nil {
		return nil, err
	}
	if err := updater.BuildReleaseTarGz(relDir, m, rec.Manifest, f); err != nil {
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
		return nil, err
	}
	return f, nil
}

func mergeUpdateRuns(dbRuns []UpdateRun, diskRuns []updater.RunRecord) []UpdateRun {
	byKey := make(map[string]UpdateRun, len(dbRuns)+len(diskRuns))
	order := make([]string, 0, len(dbRuns)+len(diskRuns))
	add := func(r UpdateRun) {
		k := fmt.Sprintf("%s|%s|%s|%d", r.Product, r.ToVersion, r.Trigger, r.StartedAt.UTC().Unix())
		if existing, ok := byKey[k]; ok {
			// Disk history survives DB restore rollback, so rolled_back/succeeded from updater wins over stale DB running.
			if existing.Status == "running" || (existing.Status != "rolled_back" && r.Status == "rolled_back") {
				byKey[k] = r
			}
			return
		}
		byKey[k] = r
		order = append(order, k)
	}
	for _, r := range dbRuns {
		add(r)
	}
	for _, dr := range diskRuns {
		rbReason := ""
		if dr.Status == "rolled_back" {
			rbReason = dr.ErrorMessage
		}
		add(UpdateRun{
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
		})
	}
	out := make([]UpdateRun, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	if len(out) > 30 {
		out = out[:30]
	}
	return out
}

func handleGetSelfUpdates(w http.ResponseWriter, r *http.Request, opts Options) {
	curVer := buildinfo.Current().Version
	pubSet, err := readPublicSettings(r.Context(), opts.Store, opts.DataDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "failed to load settings")
		return
	}
	list, err := opts.Store.ListReleases(r.Context(), release.ProductLicenseServer)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "failed to list self-update releases")
		return
	}
	kr := resolveReleaseKeys(opts)
	now := opts.now()
	releases := make([]AvailableReleaseDTO, 0, len(list))
	for _, rec := range list {
		_, eligible, reason := checkReleaseRecordEntitlement(rec, curVer, nil, "", kr, now)
		if rec.YankedAt != nil {
			eligible = false
			reason = "release has been yanked"
		}
		releases = append(releases, AvailableReleaseDTO{
			ID:               rec.ID,
			Product:          rec.Product,
			Version:          rec.Version,
			Channel:          rec.effectiveChannel(),
			MinFromVersion:   rec.MinFromVersion,
			ReleaseNotes:     rec.ReleaseNotes,
			ReleasedAt:       rec.ReleasedAt,
			SignerKeyID:      rec.SignerKeyID,
			Yanked:           rec.YankedAt != nil,
			Eligible:         eligible,
			IneligibleReason: reason,
			Artifacts:        rec.Artifacts,
		})
	}
	sort.Slice(releases, func(i, j int) bool {
		if c, ok := release.CompareSemver(releases[i].Version, releases[j].Version); ok && c != 0 {
			return c > 0
		}
		return releases[i].ReleasedAt.After(releases[j].ReleasedAt)
	})

	dbRuns, _ := opts.Store.ListUpdateRuns(r.Context(), 30)
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	health := uc.Health(r.Context())
	var diskRuns []updater.RunRecord
	if health.Reachable {
		diskRuns = health.History
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"current_version": curVer,
		"updater":         health,
		"releases":        releases,
		"settings": map[string]any{
			"updates_window_enabled": pubSet.UpdatesWindowEnabled,
			"updates_window_time":    pubSet.UpdatesWindowTime,
			"updates_channel":        pubSet.UpdatesChannel,
		},
		"history": mergeUpdateRuns(dbRuns, diskRuns),
	})
}

func handleApplySelfUpdate(w http.ResponseWriter, r *http.Request, opts Options, actor Operator) {
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	if !uc.Configured() {
		writeError(w, http.StatusServiceUnavailable, "updater_unconfigured", ErrUpdaterUnconfigured.Error())
		return
	}
	var req struct {
		ReleaseID string `json:"release_id"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	id := ids.Normalize(req.ReleaseID)
	if !ids.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "invalid_request", "valid release_id is required")
		return
	}
	run, statusCode, errCode, errMsg := triggerSelfUpdateByRelease(r.Context(), opts, uc, id, "manual", actor.Email, actor.ID)
	if errCode != "" {
		writeError(w, statusCode, errCode, errMsg)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "running", "run": run})
}

func triggerSelfUpdateByRelease(ctx context.Context, opts Options, uc *updater.Client, releaseID, trigger, actorLabel, actorID string) (UpdateRun, int, string, string) {
	rec, err := opts.Store.GetRelease(ctx, releaseID)
	if errors.Is(err, ErrNotFound) {
		return UpdateRun{}, http.StatusNotFound, "not_found", "release not found"
	}
	if err != nil {
		return UpdateRun{}, http.StatusInternalServerError, "error", "failed to load release"
	}
	if rec.Product != release.ProductLicenseServer {
		return UpdateRun{}, http.StatusBadRequest, "invalid_request", "release is not for cendoryx-license-server"
	}
	if rec.YankedAt != nil {
		return UpdateRun{}, http.StatusForbidden, "release_yanked", "release has been yanked"
	}
	curVer := buildinfo.Current().Version
	m, eligible, reason := checkReleaseRecordEntitlement(rec, curVer, nil, "", resolveReleaseKeys(opts), opts.now())
	if !eligible {
		return UpdateRun{}, http.StatusForbidden, "entitlement_denied", reason
	}
	bundleFile, err := stageReleaseTarGz(ctx, opts, rec, m)
	if err != nil {
		return UpdateRun{}, http.StatusInternalServerError, "bundle_error", err.Error()
	}
	defer func() {
		name := bundleFile.Name()
		_ = bundleFile.Close()
		_ = os.Remove(name)
	}()

	now := opts.now()
	run, _ := opts.Store.InsertUpdateRun(ctx, UpdateRun{
		Product:     release.ProductLicenseServer,
		FromVersion: curVer,
		ToVersion:   rec.Version,
		Trigger:     trigger,
		Status:      "running",
		TriggeredBy: actorLabel,
		StartedAt:   now,
	})
	updRun, applyErr := uc.Apply(ctx, updater.ApplyParams{
		Filename:       fmt.Sprintf("%s-%s.tar.gz", rec.Product, rec.Version),
		Bundle:         bundleFile,
		Trigger:        trigger,
		CurrentVersion: curVer,
		Async:          true,
	})
	if applyErr != nil {
		if run.ID != "" {
			_ = opts.Store.FinishUpdateRun(ctx, run.ID, "failed", rec.Version, "", "", applyErr.Error(), opts.now())
		}
		return run, http.StatusUnprocessableEntity, "update_rejected", applyErr.Error()
	}
	_ = opts.Store.RecordAudit(ctx, AuditEntry{
		OccurredAt: now, ActorType: "operator", ActorID: actorID, ActorLabel: actorLabel,
		Action: "self_update.start", TargetType: "release", TargetID: rec.ID,
		Details: mustAuditJSON(map[string]any{"from": curVer, "to": rec.Version, "trigger": trigger, "updater_run": updRun.ID}),
	})
	if updRun.StartedAt.IsZero() {
		return run, 0, "", ""
	}
	return UpdateRun{
		ID:          run.ID,
		Product:     release.ProductLicenseServer,
		FromVersion: curVer,
		ToVersion:   rec.Version,
		Trigger:     trigger,
		Status:      updRun.Status,
		TriggeredBy: actorLabel,
		StartedAt:   updRun.StartedAt,
	}, 0, "", ""
}

func handleUploadSelfUpdate(w http.ResponseWriter, r *http.Request, opts Options, actor Operator) {
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	if !uc.Configured() {
		writeError(w, http.StatusServiceUnavailable, "updater_unconfigured", ErrUpdaterUnconfigured.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 512<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "multipart bundle upload required")
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, hdr, err := r.FormFile("bundle")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "bundle file is required")
		return
	}
	defer f.Close()

	curVer := buildinfo.Current().Version
	now := opts.now()
	run, _ := opts.Store.InsertUpdateRun(r.Context(), UpdateRun{
		Product:     release.ProductLicenseServer,
		FromVersion: curVer,
		ToVersion:   "",
		Trigger:     "upload",
		Status:      "running",
		TriggeredBy: actor.Email,
		StartedAt:   now,
	})
	updRun, applyErr := uc.Apply(r.Context(), updater.ApplyParams{
		Filename:       hdr.Filename,
		Bundle:         f,
		Trigger:        "upload",
		CurrentVersion: curVer,
		Async:          true,
	})
	if applyErr != nil {
		if run.ID != "" {
			_ = opts.Store.FinishUpdateRun(r.Context(), run.ID, "failed", updRun.ToVersion, "", "", applyErr.Error(), opts.now())
		}
		writeError(w, http.StatusUnprocessableEntity, "update_rejected", applyErr.Error())
		return
	}
	_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
		OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
		Action: "self_update.upload", TargetType: "update", TargetID: run.ID,
		Details: mustAuditJSON(map[string]any{"from": curVer, "to": updRun.ToVersion, "filename": hdr.Filename}),
	})
	run.ToVersion = updRun.ToVersion
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "running", "run": run})
}

// StartUpdateScheduler polls every 30s and automatically starts eligible self-updates inside
// the configured daily maintenance window when enabled.
func StartUpdateScheduler(ctx context.Context, opts Options) {
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	if !uc.Configured() {
		return
	}
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	lastDay := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pubSet, err := readPublicSettings(ctx, opts.Store, opts.DataDir)
			if err != nil || !pubSet.UpdatesWindowEnabled {
				continue
			}
			nowLocal := opts.now().Local()
			day := nowLocal.Format("2006-01-02")
			if day == lastDay || nowLocal.Format("15:04") != pubSet.UpdatesWindowTime {
				continue
			}
			lastDay = day
			list, err := opts.Store.ListReleases(ctx, release.ProductLicenseServer)
			if err != nil {
				continue
			}
			curVer := buildinfo.Current().Version
			kr := resolveReleaseKeys(opts)
			var best *ReleaseRecord
			for i := range list {
				rec := list[i]
				if rec.YankedAt != nil {
					continue
				}
				if pubSet.UpdatesChannel == "stable" && rec.effectiveChannel() != "stable" {
					continue
				}
				if _, ok, _ := checkReleaseRecordEntitlement(rec, curVer, nil, "", kr, opts.now()); ok {
					if best == nil {
						best = &rec
					} else if c, okCmp := release.CompareSemver(rec.Version, best.Version); okCmp && c > 0 {
						best = &rec
					}
				}
			}
			if best == nil {
				continue
			}
			if _, _, code, msg := triggerSelfUpdateByRelease(ctx, opts, uc, best.ID, "scheduled", "scheduler", ""); code != "" {
				slog.Warn("scheduled license server update skipped/failed", "code", code, "reason", msg)
			}
		}
	}
}
