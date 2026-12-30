package httpapi

// One approval is one version and one attempt (contract 0.6.0 1.3). This is the only path
// that starts an update: scheduled -> starting -> started, or cancelled, missed, blocked.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/backup"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

const (
	// nowGrace is how long a "now" approval may still start.
	nowGrace = 30 * time.Minute
	// windowMargin: nothing starts in the last half hour of the maintenance window.
	windowMargin = 30 * time.Minute
)

// approvalMu makes "nobody approved since I started checking" and the insert one step, so an
// approval that was made and already used in between cannot be repeated by a second tab. The
// staged file only changes under it too, so an approval never names a file that is gone.
var approvalMu sync.Mutex

// unsettledStart: the hand-over broke without an answer, so the updater may be working. The
// approval stays "starting" and the next tick settles it from the updater's history.
const unsettledStart = "unsettled"

// updateKick starts a "now" approval without waiting for the next tick.
var updateKick = make(chan struct{}, 1)

func newerThan(a, b string) bool {
	c, ok := release.CompareSemver(a, b)
	return ok && c > 0
}

// updateWindow is the next maintenance window that has not begun yet: the configured hours in
// the window's zone when it is switched on, else in the zone of the sites.
func updateWindow(ctx context.Context, opts Options, tenantID string) (start, deadline time.Time, zone string) {
	from, to := "01:00", "04:00"
	var loc *time.Location
	if opts.InstanceSettings != nil {
		snap := opts.InstanceSettings.Current()
		from, to = snap.CentralMaintenanceWindowStart, snap.CentralMaintenanceWindowEnd
		if snap.CentralMaintenanceWindowOn {
			loc, _ = time.LoadLocation(snap.CentralMaintenanceWindowTimezone)
		}
	}
	if loc == nil && opts.UpdateStore != nil {
		loc = opts.UpdateStore.NoticeLocation(ctx, tenantID)
	}
	if loc == nil || loc.String() == "WIB" { // the store's fallback zone has no IANA name
		if l, err := time.LoadLocation("Asia/Jakarta"); err == nil {
			loc = l
		} else {
			loc = time.UTC
		}
	}
	start, deadline = nextWindow(opts.Now(), from, to, loc)
	return start, deadline, loc.String()
}

func nextWindow(now time.Time, from, to string, loc *time.Location) (start, deadline time.Time) {
	clock := func(s, fallback string) (int, int) {
		t, err := time.Parse("15:04", s)
		if err != nil {
			t, _ = time.Parse("15:04", fallback)
		}
		return t.Hour(), t.Minute()
	}
	fromH, fromM := clock(from, "01:00")
	toH, toM := clock(to, "04:00")
	y, m, d := now.In(loc).Date()
	start = time.Date(y, m, d, fromH, fromM, 0, 0, loc)
	if !start.After(now) {
		d++
		start = time.Date(y, m, d, fromH, fromM, 0, 0, loc)
	}
	end := time.Date(y, m, d, toH, toM, 0, 0, loc)
	if !end.After(start) {
		end = time.Date(y, m, d+1, toH, toM, 0, 0, loc)
	}
	deadline = end.Add(-windowMargin)
	if !deadline.After(start) {
		deadline = end
	}
	return start.UTC(), deadline.UTC()
}

func auditUpdate(ctx context.Context, opts Options, email, action string, details map[string]string) {
	if opts.Audit == nil {
		return
	}
	actor := store.AuditActor{Kind: "admin", Identifier: email}
	if err := opts.Audit.RecordAdminAudit(ctx, resolveAuditTenantID(ctx, opts), actor, action, details, opts.Now()); err != nil {
		slog.Warn("record update audit failed", "action", action, "error", err)
	}
}

func approvalActive(a *store.UpdateApproval) bool {
	return a != nil && (a.Status == "scheduled" || a.Status == "starting")
}

// activeRun is the run the updater may still be working on. Only its newest record can be that
// one, and one still open on an idle updater long after any update would have ended is
// abandoned: updates must never stay locked behind it.
func activeRun(health updater.HealthStatus, now time.Time) *updater.RunRecord {
	if len(health.History) == 0 {
		return nil
	}
	r := health.History[0]
	if r.Status != "running" || !health.Busy && now.Sub(r.StartedAt) > openRunMaxAge {
		return nil
	}
	return &r
}

// updateRunning: the updater is at work, or the run it started last is still open.
func updateRunning(ctx context.Context, opts Options) bool {
	health := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken).Health(ctx)
	if !health.Reachable {
		return false // the updater check refuses that by itself
	}
	return health.Busy || activeRun(health, opts.Now()) != nil
}

func writeApprovalConflict(w http.ResponseWriter, status string, extra map[string]any) {
	body := map[string]any{"status": status}
	for k, v := range extra {
		body[k] = v
	}
	writeJSON(w, http.StatusConflict, body)
}

func handleApproveUpdate(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	if opts.UpdateStore == nil {
		writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "unavailable", Reason: "update storage is not configured"})
		return
	}
	var req struct {
		Version      string `json:"version"`
		ReleaseID    string `json:"release_id"`
		BundleSHA256 string `json:"bundle_sha256"`
		When         string `json:"when"`
		Accept       bool   `json:"accept"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "a JSON body is required"})
		return
	}
	if !req.Accept || req.Version == "" || (req.When != "now" && req.When != "window") || (req.ReleaseID == "") == (req.BundleSHA256 == "") {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: `version, accept=true, when="now"|"window" and one of release_id or bundle_sha256 are required`})
		return
	}
	ctx := r.Context()
	prev, err := opts.UpdateStore.LatestUpdateApproval(ctx)
	if err != nil {
		writeStoreError(w, "read update approval", err)
		return
	}
	if approvalActive(prev) {
		writeApprovalConflict(w, "already_approved", map[string]any{"approval": prev})
		return
	}
	if updateRunning(ctx, opts) {
		writeApprovalConflict(w, "update_running", nil)
		return
	}
	source := "server"
	if req.BundleSHA256 != "" {
		source = "file"
	}
	t := resolveUpdateTarget(ctx, opts, s.TenantID, source, req.ReleaseID)
	items := runUpdateChecks(ctx, opts, s.TenantID, t)
	// A list that could not be read proves nothing about the version: say why instead.
	if t.Catalog.Code == "" && (t.version() != req.Version || !newerThan(req.Version, effectiveBuildInfo(opts).Version) ||
		(t.Staged != nil && !strings.EqualFold(t.Staged.SHA256, req.BundleSHA256))) {
		writeApprovalConflict(w, "version_changed", nil)
		return
	}
	// The backup is not refused here: a missing or old one is made right before the update.
	for _, c := range items {
		if c.Status == checkBlocked && c.ID != "backup" {
			writeApprovalConflict(w, "checks_failed", map[string]any{"items": items})
			return
		}
	}

	a := store.UpdateApproval{Version: req.Version, Source: source, ReleaseID: req.ReleaseID,
		BundleSHA256: strings.ToLower(req.BundleSHA256), ApprovedBy: s.Email}
	a.StartAt, a.DeadlineAt, a.Timezone = updateWindow(ctx, opts, s.TenantID)
	if req.When == "now" {
		a.StartAt = opts.Now().UTC()
		a.DeadlineAt = a.StartAt.Add(nowGrace)
	}

	approvalMu.Lock()
	defer approvalMu.Unlock()
	latest, err := opts.UpdateStore.LatestUpdateApproval(ctx)
	if err != nil {
		writeStoreError(w, "read update approval", err)
		return
	}
	if latest != nil && (prev == nil || latest.ID != prev.ID) {
		writeApprovalConflict(w, "already_approved", map[string]any{"approval": latest})
		return
	}
	if source == "file" { // it may have been replaced or removed while the checks ran
		if m, ok := readStaged(opts); !ok || m.SHA256 != a.BundleSHA256 || m.Version != a.Version {
			writeApprovalConflict(w, "version_changed", nil)
			return
		}
	}
	created, err := opts.UpdateStore.CreateUpdateApproval(ctx, a)
	if errors.Is(err, store.ErrUpdateAlreadyApproved) {
		writeApprovalConflict(w, "already_approved", map[string]any{"approval": created})
		return
	}
	if err != nil {
		writeStoreError(w, "approve update", err)
		return
	}
	auditUpdate(ctx, opts, s.Email, "instance.update.approved", map[string]string{
		"version": created.Version, "source": created.Source, "start_at": created.StartAt.UTC().Format(time.RFC3339)})
	if req.When == "now" {
		select {
		case updateKick <- struct{}{}:
		default:
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"approval": created})
}

func handleCancelUpdateApproval(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	if opts.UpdateStore == nil {
		writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "unavailable", Reason: "update storage is not configured"})
		return
	}
	a, err := opts.UpdateStore.LatestUpdateApproval(r.Context())
	if err != nil {
		writeStoreError(w, "read update approval", err)
		return
	}
	won := false
	if a != nil {
		if won, err = opts.UpdateStore.TransitionUpdateApproval(r.Context(), a.ID, "scheduled", "cancelled", ""); err != nil {
			writeStoreError(w, "cancel update approval", err)
			return
		}
	}
	if !won {
		writeApprovalConflict(w, "already_started", nil)
		return
	}
	auditUpdate(r.Context(), opts, s.Email, "instance.update.cancelled", map[string]string{"version": a.Version})
	w.WriteHeader(http.StatusNoContent)
}

// runApprovalTick is the scheduler's whole job for approvals. Only the scheduler goroutine
// calls it, so a "starting" approval found here was left by a process that died.
func runApprovalTick(ctx context.Context, opts Options, uc *updater.Client) {
	if opts.UpdateStore == nil || !uc.Configured() {
		return
	}
	a, err := opts.UpdateStore.LatestUpdateApproval(ctx)
	if err != nil {
		slog.Warn("read update approval", "error", err)
		return
	}
	switch {
	case a == nil:
	case a.Status == "starting":
		settleOrphanedApproval(ctx, opts, uc, *a)
	case a.Status == "scheduled":
		startDueApproval(ctx, opts, uc, *a)
	}
}

func moveApproval(ctx context.Context, opts Options, a store.UpdateApproval, from, to, code string) bool {
	won, err := opts.UpdateStore.TransitionUpdateApproval(ctx, a.ID, from, to, code)
	if err != nil {
		slog.Warn("move update approval", "status", to, "error", err)
	}
	return won
}

// giveUpApproval ends an approval that will not be installed, and says so once. It is never
// tried again or moved to another night.
func giveUpApproval(ctx context.Context, opts Options, a store.UpdateApproval, from, to, code string) {
	if !moveApproval(ctx, opts, a, from, to, code) {
		return
	}
	if err := opts.UpdateStore.RaiseUpdateNotStarted(ctx, a.Version, opts.Now()); err != nil {
		slog.Warn("raise update not started", "error", err)
	}
	auditUpdate(ctx, opts, a.ApprovedBy, "instance.update.not_started", map[string]string{
		"version": a.Version, "status": to, "reason_code": code})
}

func startDueApproval(ctx context.Context, opts Options, uc *updater.Client, a store.UpdateApproval) {
	now := opts.Now()
	if now.Before(a.StartAt) {
		return
	}
	cur := effectiveBuildInfo(opts).Version
	if _, ok := release.CompareSemver(cur, a.Version); ok && !newerThan(a.Version, cur) {
		moveApproval(ctx, opts, a, "scheduled", "blocked", "version_changed") // installed some other way
		return
	}
	if now.After(a.DeadlineAt) {
		to := "missed"
		if a.ReasonCode != "" { // it was tried inside the window and never passed
			to = "blocked"
		}
		giveUpApproval(ctx, opts, a, "scheduled", to, a.ReasonCode)
		return
	}
	t := resolveUpdateTarget(ctx, opts, "", a.Source, a.ReleaseID)
	switch {
	case a.Source == "server" && t.Catalog.Code == "" && t.Release == nil:
		giveUpApproval(ctx, opts, a, "scheduled", "blocked", "release_withdrawn")
		return
	case a.Source == "file" && (t.Staged == nil || t.Staged.SHA256 != a.BundleSHA256 || t.Staged.Version != a.Version):
		giveUpApproval(ctx, opts, a, "scheduled", "blocked", "version_changed")
		return
	}
	code, final := preStartChecks(ctx, opts, a, t)
	if ctx.Err() != nil {
		return
	}
	if final {
		giveUpApproval(ctx, opts, a, "scheduled", "blocked", code)
		return
	}
	if code != "" { // try again until the deadline; the code is what the screen shows meanwhile
		if code != a.ReasonCode {
			moveApproval(ctx, opts, a, "scheduled", "scheduled", code)
		}
		return
	}
	// The claim: a cancel and a start cannot both win.
	if !moveApproval(ctx, opts, a, "scheduled", "starting", "") {
		return
	}
	code = startApprovedUpdate(ctx, opts, uc, a, t)
	switch {
	case ctx.Err() != nil: // shutting down: the next start settles this "starting"
	case code == unsettledStart:
	case code != "":
		giveUpApproval(ctx, opts, a, "starting", "blocked", code)
	default:
		moveApproval(ctx, opts, a, "starting", "started", "")
	}
}

// preStartChecks repeats every check and makes a fresh backup when only the backup is missing.
// final means waiting will not help.
func preStartChecks(ctx context.Context, opts Options, a store.UpdateApproval, t updateTarget) (code string, final bool) {
	needBackup := false
	for _, c := range runUpdateChecks(ctx, opts, "", t) {
		switch {
		case c.Status != checkBlocked:
		case c.ID == "backup":
			needBackup = true
		default:
			return c.ReasonCode, false
		}
	}
	if !needBackup {
		return "", false
	}
	if opts.BackupRunner == nil {
		return "backup_failed", true
	}
	run, err := opts.BackupRunner.RunNow(ctx, "manual", "admin:"+a.ApprovedBy)
	switch {
	case errors.Is(err, backup.ErrAlreadyRunning):
		return "backup_old", false
	case err != nil || run.Status != "succeeded":
		slog.Warn("backup before update failed", "error", err)
		return "backup_failed", true
	}
	// The backup took a while: a full disk or a busy updater must still stop the start.
	for _, c := range runUpdateChecks(ctx, opts, "", t) {
		if c.Status == checkBlocked && c.ID != "backup" {
			return c.ReasonCode, false
		}
	}
	return "", false
}

// startApprovedUpdate fetches or opens the approved file and hands it to the updater. It
// returns "" once the updater has accepted it.
func startApprovedUpdate(ctx context.Context, opts Options, uc *updater.Client, a store.UpdateApproval, t updateTarget) string {
	cur := effectiveBuildInfo(opts).Version
	var f *os.File
	name, trigger := "cendoryx-update.tar.gz", "manual"
	if a.Source == "file" {
		trigger, name = "upload", t.Staged.filename()
		var err error
		if f, err = os.Open(stagedPath(opts)); err != nil {
			return "version_changed"
		}
		defer f.Close()
		// Right before installing: the bytes must still be the ones that were approved.
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil || hex.EncodeToString(h.Sum(nil)) != a.BundleSHA256 {
			return "version_changed"
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return "unknown"
		}
	} else {
		tmp, err := os.CreateTemp("", "cdx-inst-upd-*.tar.gz")
		if err != nil {
			return "disk_low"
		}
		path := tmp.Name()
		_ = tmp.Close()
		defer os.Remove(path)
		if err := licenseserver.DownloadReleaseBundle(ctx, t.Catalog.URL, opts.Identity.Current(), a.ReleaseID, cur, path, opts.Now()); err != nil {
			slog.Warn("download approved update", "version", a.Version, "error", err)
			if errors.Is(err, licenseserver.ErrReleaseYanked) {
				return "release_withdrawn"
			}
			return releaseErrorCode(err)
		}
		if f, err = os.Open(path); err != nil {
			return "unknown"
		}
		defer f.Close()
	}

	run, err := opts.UpdateStore.InsertUpdateRun(ctx, store.UpdateRun{
		Product: release.ProductCendoryx, FromVersion: cur, ToVersion: a.Version, Trigger: trigger,
		Status: "running", TriggeredBy: a.ApprovedBy, StartedAt: opts.Now(),
	})
	if err != nil {
		slog.Warn("record update run", "error", err)
		return "unknown"
	}
	_, lp, _, _ := resolveEffectiveUpdateLicense(ctx, opts, "")
	updRun, applyErr := uc.Apply(ctx, updater.ApplyParams{
		Filename: name, Bundle: f, Trigger: trigger, CurrentVersion: cur, LicensePayload: lp, Async: true,
	})
	if updRun.ID != "" || updRun.ToVersion != "" {
		_ = opts.UpdateStore.SetUpdaterRunID(ctx, run.ID, updRun.ID, updRun.ToVersion)
	}
	if applyErr != nil {
		// A transport error is no refusal: nothing may be called "not started" yet.
		var broken *url.Error
		if errors.As(applyErr, &broken) {
			slog.Warn("updater did not answer the hand-over", "version", a.Version, "error", applyErr)
			return unsettledStart
		}
		code := updRun.ReasonCode
		switch {
		case code != "":
		case strings.Contains(applyErr.Error(), "already running"):
			code = "updater_busy"
		default:
			code = "unknown"
		}
		_ = opts.UpdateStore.FinishUpdateRun(ctx, run.ID, "failed", updRun.ToVersion, "", "", applyErr.Error(), opts.Now())
		e := diskUpdateRun(updRun).UpdateRunEvidence
		// Refused before anything was touched, so nothing needed recovering.
		e.ReasonCode, e.Recovered, e.DataUnchanged = code, true, true
		if e.Step == "" {
			e.Step = "verify"
		}
		_ = opts.UpdateStore.RecordUpdateRunEvidence(ctx, run.ID, e)
		// The "did not start" alert tells the admin; a result message would say it twice.
		_ = opts.UpdateStore.MarkUpdateRunNotified(ctx, run.ID, opts.Now())
		return code
	}
	if a.Source == "file" {
		_ = f.Close()
		dropStaged(opts) // used
	}
	return ""
}

// settleOrphanedApproval matches a "starting" approval against what the updater did. Without
// a matching run it is over: it is never retried.
func settleOrphanedApproval(ctx context.Context, opts Options, uc *updater.Client, a store.UpdateApproval) {
	cur := effectiveBuildInfo(opts).Version
	if c, ok := release.CompareSemver(cur, a.Version); ok && c >= 0 {
		moveApproval(ctx, opts, a, "starting", "started", "")
		return
	}
	health := uc.Health(ctx)
	if !health.Reachable {
		if opts.Now().After(a.DeadlineAt) {
			giveUpApproval(ctx, opts, a, "starting", "blocked", "interrupted")
		}
		return
	}
	for _, h := range health.History {
		if h.ToVersion == a.Version && !h.StartedAt.Before(a.StartAt.Add(-time.Minute)) {
			moveApproval(ctx, opts, a, "starting", "started", "")
			return
		}
	}
	if health.Busy {
		return
	}
	// The run row written just before the hand-over never reached the updater.
	runs, err := opts.UpdateStore.ListUpdateRuns(ctx, 30)
	if err == nil {
		for _, r := range runs {
			if r.Status == "running" && r.UpdaterRunID == "" && r.ToVersion == a.Version {
				_ = opts.UpdateStore.FinishUpdateRun(ctx, r.ID, "failed", "", "", "", "interrupted", opts.Now())
				_ = opts.UpdateStore.RecordUpdateRunEvidence(ctx, r.ID, store.UpdateRunEvidence{Step: "verify", ReasonCode: "interrupted", Recovered: true, DataUnchanged: true})
				_ = opts.UpdateStore.MarkUpdateRunNotified(ctx, r.ID, opts.Now())
			}
		}
	}
	giveUpApproval(ctx, opts, a, "starting", "blocked", "interrupted")
}
