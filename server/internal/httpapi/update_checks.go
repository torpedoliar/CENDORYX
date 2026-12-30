package httpapi

// The checks of contract 0.6.0 1.2, and the old backups of 1.7. The checks advise the screen;
// the same function runs again right before an approved update starts, and the updater
// enforces disk, database and signature by itself.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/backup"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

const (
	checkReady     = "ready"
	checkBlocked   = "blocked"
	checkNotNeeded = "not_needed"

	// backupMaxAge is how old the last backup may be when an update starts.
	backupMaxAge = 24 * time.Hour
)

type updateCheck struct {
	ID         string         `json:"id"`
	Status     string         `json:"status"` // ready | blocked | not_needed
	ReasonCode string         `json:"reason_code"`
	Values     map[string]any `json:"values"`
}

// updateTarget is what would be installed. Release is set for the server source, Staged for
// the file source; both nil means there is nothing to install.
type updateTarget struct {
	Source  string // server | file
	Catalog releaseCatalog
	Release *licenseserver.AvailableReleaseDTO
	Staged  *stagedBundle
}

func (t updateTarget) version() string {
	switch {
	case t.Release != nil:
		return t.Release.Version
	case t.Staged != nil:
		return t.Staged.Version
	}
	return ""
}

func (t updateTarget) size() int64 {
	switch {
	case t.Release != nil:
		return platformBytes(t.Release.Artifacts)
	case t.Staged != nil:
		return t.Staged.SizeBytes
	}
	return 0
}

// resolveUpdateTarget finds releaseID in the list, or the offered release when it is empty.
func resolveUpdateTarget(ctx context.Context, opts Options, tenantID, source, releaseID string) updateTarget {
	t := updateTarget{Source: source}
	if source == "file" {
		if m, ok := readStaged(opts); ok {
			t.Staged = &m
		}
		return t
	}
	t.Catalog = fetchReleaseCatalog(ctx, opts, tenantID)
	if releaseID == "" {
		t.Release = pickOffer(t.Catalog.Releases, updatesChannel(opts), effectiveBuildInfo(opts).Version)
		return t
	}
	for i := range t.Catalog.Releases {
		if strings.EqualFold(t.Catalog.Releases[i].ID, releaseID) {
			t.Release = &t.Catalog.Releases[i]
		}
	}
	return t
}

// platformArtifacts are the files of a release this host installs, mirroring the updater's
// choice; the Android app travels with them.
func platformArtifacts(all []release.ArtifactSpec) (installers, apps []release.ArtifactSpec) {
	for _, a := range all {
		switch {
		case a.Kind == "apk":
			apps = append(apps, a)
		case a.Kind == "docker" || a.Kind == "docker-archive":
		case a.OS == runtime.GOOS && (runtime.GOOS != "linux" || a.Arch == runtime.GOARCH):
			installers = append(installers, a)
		}
	}
	return installers, apps
}

func platformBytes(all []release.ArtifactSpec) int64 {
	installers, apps := platformArtifacts(all)
	var n int64
	for _, a := range slices.Concat(installers, apps) {
		n += a.SizeBytes
	}
	return n
}

// ineligibleCode turns a refusal of the license rules into a code of contract 1.2.
func ineligibleCode(reason string) string {
	switch {
	case strings.Contains(reason, "maintenance"):
		return "maintenance_ended"
	case strings.Contains(reason, "pinned to"):
		return "version_pinned"
	case strings.Contains(reason, "expired"), strings.Contains(reason, "revoked"), strings.Contains(reason, "invalid"), strings.Contains(reason, "unavailable"):
		return "license_expired"
	}
	return "license_missing"
}

func licenseCheck(ctx context.Context, opts Options, tenantID string, t updateTarget) updateCheck {
	c := updateCheck{ID: "license", Status: checkReady, Values: map[string]any{}}
	eff, lp, effNow, blocked := resolveEffectiveUpdateLicense(ctx, opts, tenantID)
	switch {
	case blocked != "":
		c.ReasonCode = "license_expired"
		if eff.Status == store.LicenseStatusUnlicensed {
			c.ReasonCode = "license_missing"
		}
	case t.Release != nil && !t.Release.Eligible:
		c.ReasonCode = ineligibleCode(t.Release.IneligibleReason)
	case t.Staged != nil:
		err := release.CheckEntitlement(t.Staged.Manifest, effectiveBuildInfo(opts).Version, lp, effNow)
		switch {
		case err == nil, errors.Is(err, release.ErrNotNewer):
		case lp != nil && (lp.Evaluate(effNow, true) == license.StateExpired || lp.Evaluate(effNow, true) == license.StateNone):
			c.ReasonCode = "license_expired"
		case errors.Is(err, release.ErrMaintenanceExpired):
			c.ReasonCode = "maintenance_ended"
		default:
			c.ReasonCode = "license_missing"
		}
	}
	if c.ReasonCode != "" {
		c.Status = checkBlocked
		if c.ReasonCode == "maintenance_ended" && lp != nil && lp.MaintenanceUntil != nil {
			c.Values["until"] = lp.MaintenanceUntil.UTC().Format(time.RFC3339)
		}
	}
	return c
}

func backupCheck(ctx context.Context, opts Options) updateCheck {
	c := updateCheck{ID: "backup", Status: checkBlocked, ReasonCode: "backup_none", Values: map[string]any{}}
	if opts.BackupStore == nil {
		return c
	}
	runs, err := opts.BackupStore.ListBackupRuns(ctx, 30)
	if err != nil {
		slog.Warn("list backups for update check", "error", err)
		return c
	}
	for _, r := range runs { // newest first
		if r.Status == "running" {
			continue
		}
		if r.Status != "succeeded" {
			c.ReasonCode = "backup_failed"
			return c
		}
		at := r.StartedAt
		if r.FinishedAt != nil {
			at = *r.FinishedAt
		}
		c.Values["at"] = at.UTC().Format(time.RFC3339)
		if opts.Now().Sub(at) > backupMaxAge {
			c.ReasonCode = "backup_old"
			return c
		}
		c.Status, c.ReasonCode = checkReady, ""
		return c
	}
	return c
}

// runUpdateChecks answers in the fixed order disk, backup, license, connection, updater.
func runUpdateChecks(ctx context.Context, opts Options, tenantID string, t updateTarget) []updateCheck {
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	health := uc.Health(ctx)

	disk := updateCheck{ID: "disk", Status: checkNotNeeded, Values: map[string]any{}}
	outdated := false
	if size := t.size(); size > 0 && health.Reachable {
		rep, err := uc.Preflight(ctx, size)
		switch {
		case errors.Is(err, updater.ErrUpdaterOutdated):
			outdated = true
		case err != nil:
			slog.Warn("update disk check", "error", err)
		default:
			disk.Status = checkReady
			disk.Values = map[string]any{"free_bytes": rep.FreeBytes, "need_bytes": rep.NeedBytes}
			if rep.Folder != "" {
				disk.Values["folder"] = rep.Folder // data | program | temp
			}
			if !rep.OK {
				disk.Status, disk.ReasonCode = checkBlocked, "disk_low"
			}
		}
	}

	connection := updateCheck{ID: "connection", Status: checkNotNeeded, Values: map[string]any{}}
	if t.Source != "file" {
		connection.Status = checkReady
		if t.Catalog.Code != "" {
			connection.Status, connection.ReasonCode = checkBlocked, t.Catalog.Code
		}
	}

	up := updateCheck{ID: "updater", Status: checkBlocked, Values: map[string]any{}}
	older := false
	if c, ok := release.CompareSemver(health.Version, effectiveBuildInfo(opts).Version); ok && c < 0 {
		older = true
	}
	switch {
	case !health.Configured:
		up.ReasonCode = "updater_missing"
	case !health.Reachable:
		up.ReasonCode = "updater_down"
	case health.Busy:
		up.ReasonCode = "updater_busy"
	case outdated || older:
		up.ReasonCode = "updater_outdated"
	default:
		up.Status = checkReady
	}

	return []updateCheck{disk, backupCheck(ctx, opts), licenseCheck(ctx, opts, tenantID, t), connection, up}
}

func handleUpdateChecks(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	source := r.URL.Query().Get("source")
	if source == "" {
		source = "server"
	}
	if source != "server" && source != "file" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "source must be server or file"})
		return
	}
	t := resolveUpdateTarget(r.Context(), opts, s.TenantID, source, "")
	writeJSON(w, http.StatusOK, map[string]any{"items": runUpdateChecks(r.Context(), opts, s.TenantID, t)})
}

// serverBackupDir is where this server writes its own backups.
func serverBackupDir(opts Options) string {
	if opts.InstanceSettings != nil {
		if dir := strings.TrimSpace(opts.InstanceSettings.Current().BackupDir); dir != "" {
			return dir
		}
	}
	if opts.BackupRunner != nil {
		return opts.BackupRunner.DefaultDestination()
	}
	return ""
}

// oldBackups merges the server's archives with the updater's dumps. An updater that is absent
// or too old contributes nothing.
func oldBackups(ctx context.Context, opts Options) (server []backup.Archive, dumps updater.OldBackups, kept []backup.Archive, err error) {
	if dir := serverBackupDir(opts); dir != "" {
		if server, kept, err = backup.OldBackups(dir); err != nil {
			return nil, dumps, nil, err
		}
	}
	if uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken); uc.Configured() {
		dumps, err = uc.OldBackups(ctx)
		if errors.Is(err, updater.ErrUpdaterOutdated) {
			dumps, err = updater.OldBackups{}, nil
		}
		if err != nil {
			return nil, updater.OldBackups{}, nil, err
		}
	}
	return server, dumps, append(kept, dumps.Kept...), nil
}

func handleListOldBackups(w http.ResponseWriter, r *http.Request, opts Options, _ store.Session) {
	server, dumps, kept, err := oldBackups(r.Context(), opts)
	if err != nil {
		slog.Warn("list old backups", "error", err)
		writeJSON(w, http.StatusBadGateway, statusResponse{Status: "unavailable", Reason: "cannot list the old backups"})
		return
	}
	// shortcut: adds the server's archives to the data volume's figure even when the backup
	// folder is on another drive; ask the updater per volume if that number is ever disputed.
	free := dumps.FreeAfterBytes
	if dir := serverBackupDir(opts); free == 0 && dir != "" { // no updater to ask
		if _, now, err := backup.DiskUsage(dir); err == nil {
			free = now
		}
	}
	for _, a := range server {
		free += uint64(a.Bytes)
	}
	deletable := slices.Concat(server, dumps.Deletable)
	if deletable == nil {
		deletable = []backup.Archive{}
	}
	if kept == nil {
		kept = []backup.Archive{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"deletable": deletable, "kept": kept, "free_after_bytes": free})
}

// handleDeleteOldBackups removes the named backups, or nothing when any name is not in the
// list as recounted now.
func handleDeleteOldBackups(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var req struct {
		Names []string `json:"names"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil || len(req.Names) == 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "names is required"})
		return
	}
	server, dumps, _, err := oldBackups(r.Context(), opts)
	if err != nil {
		slog.Warn("list old backups", "error", err)
		writeJSON(w, http.StatusBadGateway, statusResponse{Status: "unavailable", Reason: "cannot list the old backups"})
		return
	}
	named := func(list []backup.Archive, name string) bool {
		return slices.ContainsFunc(list, func(a backup.Archive) bool { return a.Name == name })
	}
	var mine, theirs []string
	for _, n := range req.Names {
		switch {
		case n != filepath.Base(n):
		case strings.HasPrefix(n, "cendoryx-") && named(server, n):
			mine = append(mine, n)
			continue
		case strings.HasPrefix(n, "pre-update-") && named(dumps.Deletable, n):
			theirs = append(theirs, n)
			continue
		}
		writeJSON(w, http.StatusConflict, statusResponse{Status: "not_deletable", Reason: "a named backup may not be removed; nothing was deleted"})
		return
	}
	var results []backup.DeleteResult
	// The updater goes first: it can still refuse, and then nothing of ours is gone either.
	if len(theirs) > 0 {
		results, err = updater.NewClient(opts.UpdaterURL, opts.UpdaterToken).DeleteOldBackups(r.Context(), theirs)
	}
	if err == nil && len(mine) > 0 {
		var res []backup.DeleteResult
		res, err = backup.DeleteOldBackups(serverBackupDir(opts), mine)
		results = append(results, res...)
	}
	if opts.Audit != nil && len(results) > 0 {
		var deleted []string
		for _, res := range results {
			if res.Deleted {
				deleted = append(deleted, res.Name)
			}
		}
		auditUpdate(r.Context(), opts, s.Email, "instance.update.backups_deleted", map[string]string{"names": strings.Join(deleted, ",")})
	}
	switch {
	case errors.Is(err, backup.ErrNotDeletable):
		writeJSON(w, http.StatusConflict, statusResponse{Status: "not_deletable", Reason: "the list of old backups changed; reload it"})
	case err != nil && !errors.Is(err, os.ErrNotExist):
		slog.Warn("delete old backups", "error", err)
		writeJSON(w, http.StatusBadGateway, statusResponse{Status: "unavailable", Reason: "could not delete every backup; reload the list"})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
	}
}
