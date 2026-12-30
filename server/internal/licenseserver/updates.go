package licenseserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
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
	mux.HandleFunc("POST /v1/installations/update-reports", func(w http.ResponseWriter, r *http.Request) {
		handleUpdateReport(w, r, opts)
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
	// A v3 server is entitled by its package set, whatever older license records say.
	if inst.LatestSetFormat >= license.SetFormatVersion {
		a := inst.Aggregate
		// No aggregate means the set cannot be read: refuse rather than use an old record.
		if a == nil || a.State != "valid" {
			return nil, "no active license package for this installation"
		}
		term := "annual"
		if a.ExpiresAt == nil {
			term = "perpetual"
		}
		return &license.Payload{
			InstanceID:       inst.ID,
			Seats:            a.SeatsTotal,
			Edition:          a.Edition,
			Term:             term,
			ExpiresAt:        a.ExpiresAt,
			MaintenanceUntil: a.MaintenanceUntil,
		}, ""
	}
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
	if req.Product != release.ProductCendoryx {
		writeError(w, http.StatusForbidden, "product_forbidden", "installations may only access cendoryx releases")
		return SignedInstallationReleasesRequest{}, Installation{}, nil, "", false
	}
	caps, err := VerifyTrustCapsHeaders(
		r.Header.Get(HeaderTrustCaps),
		r.Header.Get(HeaderTrustCapsSig),
		inst.PublicKey,
		req.InstanceID,
		"",
		req.Timestamp,
	)
	if err != nil {
		if errors.Is(err, ErrInvalidSignature) {
			writeError(w, http.StatusUnauthorized, "invalid_signature", err.Error())
		} else {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		}
		return SignedInstallationReleasesRequest{}, Installation{}, nil, "", false
	}
	if caps != nil {
		if err := opts.Store.UpdateInstallationTrustCaps(r.Context(), inst.ID, *caps, now); err != nil {
			slog.Warn("failed to update installation trust capabilities on release request", "instance_id", inst.ID, "error", err)
		} else {
			inst.TrustedKeyIDs = append([]string(nil), caps.TrustedKeyIDs...)
			inst.TrustSource = caps.TrustSource
			t := now.UTC()
			inst.TrustedKeysAt = &t
		}
	}
	if inst.LatestSetFormat >= license.SetFormatVersion {
		latestSet, err := opts.Store.LatestLicenseSet(r.Context(), inst.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load latest license set")
			return SignedInstallationReleasesRequest{}, Installation{}, nil, "", false
		}
		if latestSet != nil && latestSet.FormatVersion >= license.SetFormatVersion {
			s, serr := decodeStoredSet(latestSet.SignedFile)
			if serr != nil {
				writeError(w, http.StatusInternalServerError, "error", "failed to decode latest license set")
				return SignedInstallationReleasesRequest{}, Installation{}, nil, "", false
			}
			agg := license.AggregateSet(s, now)
			if agg.State != license.StateValid {
				return req, inst, nil, "installation license has expired", true
			}
			return req, inst, agg.Payload(s), "", true
		}
	}
	lp, noLicReason := activeInstallationLicensePayload(inst)
	return req, inst, lp, noLicReason, true
}

func checkReleaseRecordEntitlement(rec ReleaseRecord, currentVersion string, lp *license.Payload, noLicReason string, kr license.KeyRing, now time.Time) (release.Manifest, bool, string) {
	if kr.Len() == 0 {
		return release.Manifest{}, false, errMsgReleaseKeyUnconfigured
	}
	var m release.Manifest
	if err := json.Unmarshal(rec.Manifest, &m); err != nil {
		return release.Manifest{}, false, "invalid manifest"
	}
	if err := release.VerifyManifest(m, kr); err != nil {
		return m, false, "untrusted release signature: " + err.Error()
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
		if rec.Product != release.ProductCendoryx || rec.YankedAt != nil {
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
	// The contact is a courtesy: the catalog is answered without it when it cannot be read.
	if c, err := opts.Store.GetCustomer(r.Context(), inst.CustomerID); err != nil {
		slog.Warn("failed to load support contact", "instance_id", inst.ID, "error", err)
	} else if c.SupportName != "" || c.SupportPhone != "" {
		out.Support = &SupportContact{Name: c.SupportName, Phone: c.SupportPhone}
	}
	writeJSON(w, http.StatusOK, out)
}

func handleInstallationReleaseDownload(w http.ResponseWriter, r *http.Request, opts Options) {
	if !checkDownloadIPRateLimit(w, r, opts) {
		return
	}
	id := ids.Normalize(r.PathValue("id"))
	if !ids.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid release id")
		return
	}
	req, inst, lp, noLicReason, ok := verifyInstallationReleaseRequest(w, r, opts)
	if !ok {
		return
	}
	if !checkDownloadInstanceRateLimit(w, opts, req.InstanceID) {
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
	if rec.Product != release.ProductCendoryx {
		writeError(w, http.StatusForbidden, "product_forbidden", "release is not available for installations")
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
	kr, ok := requireReleaseKeyRing(w, opts)
	if !ok {
		return
	}
	m, eligible, reason := checkReleaseRecordEntitlement(rec, req.CurrentVersion, lp, noLicReason, kr, opts.now())
	if !eligible {
		writeError(w, http.StatusForbidden, "entitlement_denied", reason)
		return
	}
	extendTransferDeadlines(w, releaseTransferTimeout)
	// ?target= narrows the bundle to the platform that will install it. Without one, or when the
	// release has nothing for it, every platform is sent, as to an MDM 0.5.0.
	stage := func() (*os.File, error) { return stageReleaseTarGz(r.Context(), opts, rec, m) }
	if target := r.URL.Query().Get("target"); slices.Contains(installationBundleTargets, target) {
		if selected := filterArtifactsForTarget(m.Artifacts, target); len(selected) > 0 {
			m.Artifacts = selected
			stage = func() (*os.File, error) { return stageFilteredReleaseTarGz(r.Context(), opts, rec, m, target) }
		}
	}
	bundleFile, err := stage()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "bundle_error", err.Error())
		return
	}
	defer func() { _ = bundleFile.Close() }()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("%s-%s.tar.gz", rec.Product, rec.Version)))
	http.ServeContent(w, r, fmt.Sprintf("%s-%s.tar.gz", rec.Product, rec.Version), rec.ReleasedAt, bundleFile)
}

const maxConcurrentBundleBuilds = 2

type bundleFlightCall struct {
	done chan struct{}
	path string
	err  error
}

type bundleBuilder struct {
	mu       sync.Mutex
	inFlight map[string]*bundleFlightCall
	sem      chan struct{}
	buildFn  func(ctx context.Context, relDir string, m release.Manifest, rawManifest []byte, w io.Writer) error
}

func newBundleBuilder(maxConcurrent int) *bundleBuilder {
	if maxConcurrent < 1 {
		maxConcurrent = 1
	}
	return &bundleBuilder{
		inFlight: make(map[string]*bundleFlightCall),
		sem:      make(chan struct{}, maxConcurrent),
		buildFn: func(_ context.Context, relDir string, m release.Manifest, rawManifest []byte, w io.Writer) error {
			return updater.BuildReleaseTarGz(relDir, m, rawManifest, w)
		},
	}
}

var defaultBundleBuilder = newBundleBuilder(maxConcurrentBundleBuilds)

type ctxWriter struct {
	ctx context.Context
	w   io.Writer
}

func (cw ctxWriter) Write(p []byte) (int, error) {
	if err := cw.ctx.Err(); err != nil {
		return 0, err
	}
	return cw.w.Write(p)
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
	return stageFilteredReleaseTarGz(ctx, opts, rec, m, "installation")
}

func stageFilteredReleaseTarGz(ctx context.Context, opts Options, rec ReleaseRecord, m release.Manifest, target string) (*os.File, error) {
	storageRoot, err := resolveReleaseStorageDir(ctx, opts)
	if err != nil {
		return nil, err
	}
	return defaultBundleBuilder.ensureCached(ctx, storageRoot, rec, m, target)
}

func (b *bundleBuilder) ensureCached(ctx context.Context, storageRoot string, rec ReleaseRecord, m release.Manifest, target string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cacheDir, ok := releaseBundleCacheDir(storageRoot, rec.Product, rec.Version)
	if !ok {
		return nil, fmt.Errorf("unsafe release product/version %q/%q", rec.Product, rec.Version)
	}
	target = strings.TrimSpace(target)
	if target == "" || target == "." || strings.ContainsAny(target, "/\\") || strings.Contains(target, "..") {
		return nil, fmt.Errorf("unsafe bundle target %q", target)
	}
	rawM := rec.Manifest
	if len(rawM) == 0 {
		var err error
		rawM, err = json.Marshal(m)
		if err != nil {
			return nil, err
		}
	}
	sum := sha256.Sum256(rawM)
	manifestSHA := hex.EncodeToString(sum[:])

	cachePath := filepath.Clean(filepath.Join(cacheDir, fmt.Sprintf("%s-%s.tar.gz", target, manifestSHA)))
	if !strings.HasPrefix(cachePath, cacheDir+string(filepath.Separator)) {
		return nil, errors.New("invalid bundle cache path")
	}

	if info, err := os.Stat(cachePath); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		if f, oerr := os.Open(cachePath); oerr == nil {
			return f, nil
		}
	}

	flightKey := fmt.Sprintf("%s|%s|%s|%s", storageRoot, rec.ID, target, manifestSHA)
	b.mu.Lock()
	if call, ok := b.inFlight[flightKey]; ok {
		b.mu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return nil, call.err
			}
			return os.Open(call.path)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &bundleFlightCall{done: make(chan struct{})}
	b.inFlight[flightKey] = call
	b.mu.Unlock()

	buildPath, buildErr := b.buildLockedCall(ctx, storageRoot, cacheDir, cachePath, rec, m)
	b.mu.Lock()
	call.path = buildPath
	call.err = buildErr
	delete(b.inFlight, flightKey)
	close(call.done)
	b.mu.Unlock()

	if buildErr != nil {
		return nil, buildErr
	}
	return os.Open(buildPath)
}

func (b *bundleBuilder) buildLockedCall(ctx context.Context, storageRoot, cacheDir, cachePath string, rec ReleaseRecord, m release.Manifest) (string, error) {
	select {
	case b.sem <- struct{}{}:
		defer func() { <-b.sem }()
	case <-ctx.Done():
		return "", ctx.Err()
	}

	if info, err := os.Stat(cachePath); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		return cachePath, nil
	}
	if err := os.MkdirAll(cacheDir, 0o750); err != nil {
		return "", err
	}
	tmpFile, err := os.CreateTemp(cacheDir, ".tmp-*.tar.gz")
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	relDir := filepath.Join(storageRoot, filepath.FromSlash(rec.StorageRelDir))
	if err := b.buildFn(ctx, relDir, m, rec.Manifest, ctxWriter{ctx: ctx, w: tmpFile}); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}
	if err := renameWithRetry(tmpPath, cachePath); err != nil {
		return "", err
	}
	cleanup = false
	return cachePath, nil
}

// mergeUpdateRuns shows each run once. A database row and the updater's record of the same run
// are paired by the updater's run ID: their start times differ by however long the bundle took
// to reach the updater.
func mergeUpdateRuns(dbRuns []UpdateRun, diskRuns []updater.RunRecord) []UpdateRun {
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
	out := make([]UpdateRun, 0, len(dbRuns)+len(diskRuns))
	for _, r := range dbRuns {
		// A finished row without an ID is a request the updater never accepted.
		if r.UpdaterRunID != "" || r.Status == "running" {
			if dr, ok := matchSelfUpdateRun(r, diskRuns, byID, claimed); ok {
				shown[dr.ID] = true
				switch {
				// Disk history survives a database restore, so it wins over a stale row.
				case r.Status == "running" || r.Status != "rolled_back" && dr.Status == "rolled_back":
					d := diskUpdateRun(dr)
					d.ID, d.TriggeredBy = r.ID, r.TriggeredBy
					r = d
				case r.Status == dr.Status && dr.ErrorMessage != "":
					// The updater may have learned the cause after the row was finished.
					d := diskUpdateRun(dr)
					r.ErrorMessage, r.RollbackReason = d.ErrorMessage, d.RollbackReason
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

func diskUpdateRun(dr updater.RunRecord) UpdateRun {
	rbReason := ""
	if dr.Status == "rolled_back" {
		rbReason = dr.ErrorMessage
	}
	return UpdateRun{
		ID:             dr.ID,
		Product:        dr.Product,
		FromVersion:    dr.FromVersion,
		ToVersion:      dr.ToVersion,
		Trigger:        dr.Trigger,
		Status:         dr.Status,
		BackupPath:     dr.BackupFile,
		RollbackReason: rbReason,
		ErrorMessage:   dr.ErrorMessage,
		UpdaterRunID:   dr.ID,
		StartedAt:      dr.StartedAt,
		FinishedAt:     dr.FinishedAt,
	}
}

func isTerminalSelfUpdateStatus(status string) bool {
	return status == "succeeded" || status == "rolled_back" || status == "failed"
}

func firstNonEmptyStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func matchSelfUpdateRun(dbRun UpdateRun, history []updater.RunRecord, byID map[string]updater.RunRecord, claimed map[string]bool) (updater.RunRecord, bool) {
	if dbRun.UpdaterRunID != "" {
		hr, ok := byID[dbRun.UpdaterRunID]
		return hr, ok
	}
	if dbRun.ID != "" {
		if hr, ok := byID[dbRun.ID]; ok {
			if hr.ID != "" {
				claimed[hr.ID] = true
			}
			return hr, true
		}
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

// reconcileSelfUpdateRuns matches running rows in license_update_run against updater
// history (via uc.History, falling back to health history when provided) and persists
// terminal status, to_version, backup_path, rollback_reason, and finished_at across restarts.
func reconcileSelfUpdateRuns(ctx context.Context, opts Options, uc *updater.Client, fallbackHistory []updater.RunRecord) {
	if uc == nil || !uc.Configured() || opts.Store == nil {
		return
	}
	dbRuns, err := opts.Store.ListUpdateRuns(ctx, 30)
	if err != nil || len(dbRuns) == 0 {
		return
	}
	hasRunning := false
	for _, r := range dbRuns {
		if r.Status == "running" {
			hasRunning = true
			break
		}
	}
	if !hasRunning {
		return
	}
	history, herr := uc.History(ctx)
	if (herr != nil || len(history) == 0) && len(fallbackHistory) > 0 {
		history = fallbackHistory
	}
	if len(history) == 0 {
		return
	}

	byID := make(map[string]updater.RunRecord, len(history))
	for _, hr := range history {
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

	for _, dbRun := range dbRuns {
		if dbRun.Status != "running" {
			continue
		}
		hr, ok := matchSelfUpdateRun(dbRun, history, byID, claimed)
		if !ok || !isTerminalSelfUpdateStatus(hr.Status) {
			continue
		}
		if dbRun.UpdaterRunID == "" && hr.ID != "" {
			_ = opts.Store.SetUpdaterRunID(ctx, dbRun.ID, hr.ID, hr.ToVersion)
		}
		finishedAt := opts.now()
		if hr.FinishedAt != nil && !hr.FinishedAt.IsZero() {
			finishedAt = *hr.FinishedAt
		}
		toVer := firstNonEmptyStr(hr.ToVersion, dbRun.ToVersion)
		rbReason := ""
		if hr.Status == "rolled_back" {
			rbReason = hr.ErrorMessage
		}
		if err := opts.Store.FinishUpdateRun(ctx, dbRun.ID, hr.Status, toVer, hr.BackupFile, rbReason, hr.ErrorMessage, finishedAt); err != nil {
			slog.Warn("reconcile self update run failed", "run_id", dbRun.ID, "error", err)
		}
	}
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

	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	health := uc.Health(r.Context())
	reconcileSelfUpdateRuns(r.Context(), opts, uc, health.History)
	dbRuns, _ := opts.Store.ListUpdateRuns(r.Context(), 30)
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
	kr := resolveReleaseKeys(opts)
	if kr.Len() == 0 {
		return UpdateRun{}, http.StatusServiceUnavailable, errCodeReleaseKeyUnconfigured, errMsgReleaseKeyUnconfigured
	}
	curVer := buildinfo.Current().Version
	m, eligible, reason := checkReleaseRecordEntitlement(rec, curVer, nil, "", kr, opts.now())
	if !eligible {
		return UpdateRun{}, http.StatusForbidden, "entitlement_denied", reason
	}
	bundleFile, err := stageReleaseTarGz(ctx, opts, rec, m)
	if err != nil {
		return UpdateRun{}, http.StatusInternalServerError, "bundle_error", err.Error()
	}
	defer func() { _ = bundleFile.Close() }()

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
			if updRun.ID != "" {
				_ = opts.Store.SetUpdaterRunID(ctx, run.ID, updRun.ID, updRun.ToVersion)
			}
			_ = opts.Store.FinishUpdateRun(ctx, run.ID, "failed", firstNonEmptyStr(updRun.ToVersion, rec.Version), "", "", applyErr.Error(), opts.now())
		}
		return run, http.StatusUnprocessableEntity, "update_rejected", applyErr.Error()
	}
	if run.ID != "" && (updRun.ID != "" || updRun.ToVersion != "") {
		_ = opts.Store.SetUpdaterRunID(ctx, run.ID, updRun.ID, updRun.ToVersion)
		run.UpdaterRunID = updRun.ID
		run.ToVersion = firstNonEmptyStr(updRun.ToVersion, rec.Version)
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
		ID:           run.ID,
		Product:      release.ProductLicenseServer,
		FromVersion:  curVer,
		ToVersion:    firstNonEmptyStr(updRun.ToVersion, rec.Version),
		Trigger:      trigger,
		Status:       updRun.Status,
		TriggeredBy:  actorLabel,
		UpdaterRunID: updRun.ID,
		StartedAt:    updRun.StartedAt,
	}, 0, "", ""
}

func handleUploadSelfUpdate(w http.ResponseWriter, r *http.Request, opts Options, actor Operator) {
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	if !uc.Configured() {
		writeError(w, http.StatusServiceUnavailable, "updater_unconfigured", ErrUpdaterUnconfigured.Error())
		return
	}
	extendTransferDeadlines(w, releaseTransferTimeout)
	r.Body = http.MaxBytesReader(w, r.Body, 512<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeUploadReadError(w, err, "multipart bundle upload required")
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
			if updRun.ID != "" {
				_ = opts.Store.SetUpdaterRunID(r.Context(), run.ID, updRun.ID, updRun.ToVersion)
			}
			_ = opts.Store.FinishUpdateRun(r.Context(), run.ID, "failed", updRun.ToVersion, "", "", applyErr.Error(), opts.now())
		}
		writeError(w, http.StatusUnprocessableEntity, "update_rejected", applyErr.Error())
		return
	}
	if run.ID != "" && (updRun.ID != "" || updRun.ToVersion != "") {
		_ = opts.Store.SetUpdaterRunID(r.Context(), run.ID, updRun.ID, updRun.ToVersion)
		run.UpdaterRunID = updRun.ID
	}
	_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
		OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
		Action: "self_update.upload", TargetType: "update", TargetID: run.ID,
		Details: mustAuditJSON(map[string]any{"from": curVer, "to": updRun.ToVersion, "filename": hdr.Filename, "updater_run": updRun.ID}),
	})
	run.ToVersion = updRun.ToVersion
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "running", "run": run})
}

// StartUpdateScheduler polls every 30s, reconciles running self-updates with updater history,
// and automatically starts eligible self-updates inside the configured daily maintenance window when enabled.
func StartUpdateScheduler(ctx context.Context, opts Options) {
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	if !uc.Configured() {
		return
	}
	reconcileSelfUpdateRuns(ctx, opts, uc, nil)
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	lastDay := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			reconcileSelfUpdateRuns(ctx, opts, uc, nil)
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
			if kr.Len() == 0 {
				continue
			}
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
