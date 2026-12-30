package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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

// UpdateStore persists the installation's update history, approvals and reminders.
type UpdateStore interface {
	InsertUpdateRun(ctx context.Context, run store.UpdateRun) (store.UpdateRun, error)
	FinishUpdateRun(ctx context.Context, id, status, toVersion, backupPath, rollbackReason, errMsg string, finishedAt time.Time) error
	FinishUpdateRunWithEvidence(ctx context.Context, id, status, toVersion, backupPath, rollbackReason, errMsg string, finishedAt time.Time, migrationsApplied, dbRestored bool) error
	RecordUpdateRunEvidence(ctx context.Context, id string, e store.UpdateRunEvidence) error
	MarkUpdateRunReport(ctx context.Context, id string, sent bool, at time.Time) error
	SetUpdaterRunID(ctx context.Context, id, updaterRunID, toVersion string) error
	MarkUpdateRunNotified(ctx context.Context, id string, notifiedAt time.Time) error
	ListUpdateRuns(ctx context.Context, limit int) ([]store.UpdateRun, error)

	CreateUpdateApproval(ctx context.Context, a store.UpdateApproval) (store.UpdateApproval, error)
	LatestUpdateApproval(ctx context.Context) (*store.UpdateApproval, error)
	TransitionUpdateApproval(ctx context.Context, id, from, to, reasonCode string) (bool, error)

	UpdateAvailability(ctx context.Context) (string, time.Time, error)
	SyncUpdateReminder(ctx context.Context, o store.UpdateOffer, now time.Time) error
	RaiseUpdateNotStarted(ctx context.Context, version string, now time.Time) error
	NoticeLocation(ctx context.Context, tenantID string) *time.Location

	ListInstanceSettings(ctx context.Context) (map[string][]byte, error)
	PutInstanceSettings(ctx context.Context, values map[string][]byte, updatedBy string, audit store.SettingsAudit, onlyIfAbsent bool, now time.Time) (int, error)
}

// registerUpdatesRoutes: every route is for the server admin only, and every write is
// origin-checked. Approval is the only way an update starts (contract 0.6.0 2).
func registerUpdatesRoutes(mux *http.ServeMux, opts Options) {
	if opts.Auth == nil {
		return
	}
	sweepStaging(opts)
	type handler func(http.ResponseWriter, *http.Request, Options, store.Session)
	route := func(pattern string, h handler) {
		var next http.Handler = requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			h(w, r, opts, s)
		})
		if !strings.HasPrefix(pattern, "GET ") {
			next = requireWriteOrigin(next, opts)
		}
		mux.Handle(pattern, next)
	}
	route("GET /v1/instance/updates", handleGetInstanceUpdates)
	route("GET /v1/instance/updates/checks", handleUpdateChecks)
	route("POST /v1/instance/updates/approval", handleApproveUpdate)
	route("DELETE /v1/instance/updates/approval", handleCancelUpdateApproval)
	route("POST /v1/instance/updates/bundle", handleStageUpdateBundle)
	route("DELETE /v1/instance/updates/bundle", handleDropUpdateBundle)
	route("GET /v1/instance/updates/reports/{run_id}", handleDownloadUpdateReport)
	route("GET /v1/instance/updates/old-backups", handleListOldBackups)
	route("POST /v1/instance/updates/old-backups/delete", handleDeleteOldBackups)
	route("POST /v1/instance/updates/rollback", handleRollbackInstanceUpdate)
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

// runDetail reads the updater's facts of a run; a record without them answers zero values.
func runDetail(r store.UpdateRun) updater.RunDetail {
	var d updater.RunDetail
	_ = json.Unmarshal(r.Detail, &d)
	return d
}

func diskUpdateRun(dr updater.RunRecord) store.UpdateRun {
	rbReason := ""
	if dr.Status == "rolled_back" {
		rbReason = dr.ErrorMessage
	}
	var detail json.RawMessage
	if dr.Detail != nil {
		detail, _ = json.Marshal(dr.Detail)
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
		UpdateRunEvidence: store.UpdateRunEvidence{
			Step:          dr.Step,
			ReasonCode:    dr.ReasonCode,
			Detail:        detail,
			Recovered:     dr.Recovered,
			DataUnchanged: dr.DataUnchanged,
		},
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

type updateOfferDTO struct {
	ReleaseID  string        `json:"release_id"`
	Version    string        `json:"version"`
	Security   bool          `json:"security"`
	Notes      release.Notes `json:"notes"`
	SizeBytes  int64         `json:"size_bytes"`
	Since      *time.Time    `json:"since"`
	Days       int           `json:"days"`
	Level      string        `json:"level"` // info | warn | danger
	Eligible   bool          `json:"eligible"`
	ReasonCode string        `json:"reason_code"`
}

type runProgressDTO struct {
	ID        string     `json:"id"`
	ToVersion string     `json:"to_version"`
	Step      string     `json:"step"`
	StepAt    *time.Time `json:"step_at"`
	StartedAt time.Time  `json:"started_at"`
}

// lastResultDTO is the newest finished attempt. Nothing in it is error text, a path or a secret.
type lastResultDTO struct {
	RunID       string       `json:"run_id"`
	Kind        string       `json:"kind"` // ok | not_started | restored | check | help
	FromVersion string       `json:"from_version"`
	ToVersion   string       `json:"to_version"`
	FinishedAt  *time.Time   `json:"finished_at"`
	ReasonCode  string       `json:"reason_code"`
	Facts       resultFacts  `json:"facts"`
	Report      *reportState `json:"report"`
}

type resultFacts struct {
	Step              string     `json:"step"`
	MigrationsApplied bool       `json:"migrations_applied"`
	DBRestored        bool       `json:"db_restored"`
	DataUnchanged     bool       `json:"data_unchanged"`
	Recovered         bool       `json:"recovered"`
	BackupAt          *time.Time `json:"backup_at"`
	// DiskFolder says where the disk was full: data, program, temp or database.
	DiskFolder string `json:"disk_folder,omitempty"`
}

// releaseCatalog is the License Server's release list as this installation may use it.
type releaseCatalog struct {
	URL      string
	Releases []licenseserver.AvailableReleaseDTO
	Err      string // the old license_server_error field
	Code     string // "" | unreachable | clock_wrong
}

const settingUpdateSupport = "updates.support"

// clockSkewReason is what a License Server answers when this server's clock is off.
const clockSkewReason = "timestamp outside allowed skew"

func releaseErrorCode(err error) string {
	var he *licenseserver.ServerHTTPError
	if errors.As(err, &he) && strings.Contains(he.Reason, clockSkewReason) || strings.Contains(err.Error(), clockSkewReason) {
		return "clock_wrong"
	}
	return "unreachable"
}

// fetchReleaseCatalog reads the list within 12 seconds, applies the local license, and keeps
// the vendor's contact so it can still be shown when the License Server is down.
func fetchReleaseCatalog(ctx context.Context, opts Options, tenantID string) releaseCatalog {
	cat := releaseCatalog{URL: resolveLicenseServerURL(ctx, opts)}
	if cat.URL == "" || opts.Identity == nil {
		cat.Code = "unreachable"
		return cat
	}
	curVer := effectiveBuildInfo(opts).Version
	fetchCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	resp, err := licenseserver.FetchAvailableReleasesWithTrustCaps(fetchCtx, cat.URL, opts.Identity.Current(), release.ProductCendoryx, curVer, opts.Now(), licenseserver.TrustCapsSpec{
		Ring:            opts.LicenseKeys,
		Source:          opts.LicenseTrustSource,
		OverrideIgnored: opts.LicenseOverrideIgnored,
	})
	if err != nil {
		cat.Err, cat.Code = err.Error(), releaseErrorCode(err)
		return cat
	}
	_, lp, effNow, blockReason := resolveEffectiveUpdateLicense(ctx, opts, tenantID)
	cat.Releases = filterReleasesWithEffectiveLicense(resp.Releases, curVer, lp, effNow, blockReason)
	saveSupportContact(ctx, opts, resp.Support)
	return cat
}

func loadSupportContact(ctx context.Context, opts Options) *licenseserver.SupportContact {
	if opts.UpdateStore == nil {
		return nil
	}
	rows, err := opts.UpdateStore.ListInstanceSettings(ctx)
	if err != nil {
		return nil
	}
	var c licenseserver.SupportContact
	if json.Unmarshal(rows[settingUpdateSupport], &c) != nil || c == (licenseserver.SupportContact{}) {
		return nil
	}
	return &c
}

func saveSupportContact(ctx context.Context, opts Options, c *licenseserver.SupportContact) {
	if opts.UpdateStore == nil {
		return
	}
	var next licenseserver.SupportContact
	if c != nil {
		next = *c
	}
	var cur licenseserver.SupportContact
	if p := loadSupportContact(ctx, opts); p != nil {
		cur = *p
	}
	if next == cur {
		return
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return
	}
	if _, err := opts.UpdateStore.PutInstanceSettings(ctx, map[string][]byte{settingUpdateSupport: raw}, "system:update-check", store.SettingsAudit{}, false, opts.Now()); err != nil {
		slog.Warn("save support contact failed", "error", err)
	}
}

// installCode is what a customer reads out on the phone; the License Server searches it.
func installCode(opts Options) string {
	if opts.Identity == nil {
		return ""
	}
	id := strings.ToUpper(ids.Normalize(opts.Identity.Current().ID))
	if len(id) < 8 {
		return ""
	}
	return "CDX-" + id[:4] + "-" + id[4:8]
}

func updatesChannel(opts Options) string {
	if opts.InstanceSettings == nil {
		return "stable"
	}
	return opts.InstanceSettings.Current().UpdatesChannel
}

// installable lists the releases that are newer than cur on this channel and can be applied to it.
func installable(rels []licenseserver.AvailableReleaseDTO, channel, cur string) []licenseserver.AvailableReleaseDTO {
	var out []licenseserver.AvailableReleaseDTO
	for _, rel := range rels {
		if channel == "stable" && rel.Channel != "stable" {
			continue
		}
		if c, ok := release.CompareSemver(rel.Version, cur); ok && c <= 0 || !ok && rel.Version == cur {
			continue
		}
		if c, ok := release.CompareSemver(cur, rel.MinFromVersion); ok && c < 0 {
			continue
		}
		out = append(out, rel)
	}
	return out
}

// pickOffer is the newest release the license allows, or else the newest one it refuses, so
// the screen can say why.
func pickOffer(rels []licenseserver.AvailableReleaseDTO, channel, cur string) *licenseserver.AvailableReleaseDTO {
	list := installable(rels, channel, cur)
	if best := pickBestEligibleRelease(list, channel, cur); best != nil {
		return best
	}
	var best *licenseserver.AvailableReleaseDTO
	for i := range list {
		if best == nil {
			best = &list[i]
		} else if c, ok := release.CompareSemver(list[i].Version, best.Version); ok && c > 0 {
			best = &list[i]
		}
	}
	return best
}

// versionSupported: the installed major.minor is one of the two newest stable lines. A list
// that cannot tell counts as supported.
func versionSupported(rels []licenseserver.AvailableReleaseDTO, cur string) bool {
	curMajor, curMinor, _, _, ok := release.ParseSemver(cur)
	if !ok {
		return true
	}
	var lines [][2]int
	for _, rel := range rels {
		major, minor, _, _, ok := release.ParseSemver(rel.Version)
		if ok && rel.Channel == "stable" && !slices.Contains(lines, [2]int{major, minor}) {
			lines = append(lines, [2]int{major, minor})
		}
	}
	if len(lines) < 2 {
		return true
	}
	slices.SortFunc(lines, func(a, b [2]int) int { return slices.Compare(b[:], a[:]) })
	return slices.Compare([]int{curMajor, curMinor}, lines[1][:]) >= 0
}

func releaseNotes(raw string) release.Notes {
	n, err := release.ParseNotes(raw)
	if err != nil {
		item := release.NoteItem{Text: raw}
		return release.Notes{ID: []release.NoteItem{item}, EN: []release.NoteItem{item}}
	}
	return n
}

// securityPending: any release still to be installed is tagged as a security fix, so skipping
// past one does not lose the urgency.
func securityPending(rels []licenseserver.AvailableReleaseDTO, channel, cur string) bool {
	return slices.ContainsFunc(installable(rels, channel, cur), func(r licenseserver.AvailableReleaseDTO) bool {
		return releaseNotes(r.ReleaseNotes).Security
	})
}

func buildUpdateOffer(ctx context.Context, opts Options, cat releaseCatalog) *updateOfferDTO {
	curVer := effectiveBuildInfo(opts).Version
	channel := updatesChannel(opts)
	rel := pickOffer(cat.Releases, channel, curVer)
	if rel == nil {
		return nil
	}
	o := &updateOfferDTO{
		ReleaseID: rel.ID, Version: rel.Version, Notes: releaseNotes(rel.ReleaseNotes),
		SizeBytes: platformBytes(rel.Artifacts), Eligible: rel.Eligible,
		Security: securityPending(cat.Releases, channel, curVer),
	}
	if !rel.Eligible {
		o.ReasonCode = ineligibleCode(rel.IneligibleReason)
	}
	if opts.UpdateStore != nil {
		if _, since, err := opts.UpdateStore.UpdateAvailability(ctx); err == nil && !since.IsZero() {
			o.Since, o.Days = &since, int(opts.Now().Sub(since).Hours()/24)
		}
	}
	switch {
	case o.Security || !versionSupported(cat.Releases, curVer) || o.Days >= 60:
		o.Level = "danger"
	case o.Days >= 30:
		o.Level = "warn"
	default:
		o.Level = "info"
	}
	return o
}

func runOutcome(r store.UpdateRun) central.UpdateRunOutcome {
	return central.UpdateRunOutcome{
		Status:           r.Status,
		Trigger:          r.Trigger,
		DatabaseMigrated: r.MigrationsApplied,
		DatabaseRestored: r.DBRestored,
		Reason:           firstNonEmpty(r.ErrorMessage, r.RollbackReason),
		BackupRef:        r.BackupPath,
		Step:             r.Step,
		ReasonCode:       r.ReasonCode,
		Recovered:        r.Recovered,
		DataUnchanged:    r.DataUnchanged,
	}
}

// backupTakenAt is when the backup of a run was written, or nil when the file is not there:
// the screen must not promise a backup that is gone.
func backupTakenAt(opts Options, path string) *time.Time {
	name := filepath.Base(path)
	if path == "" || name == "." || name == ".." {
		return nil
	}
	dirs := []string{serverBackupDir(opts)}
	if opts.DataDir != "" {
		dirs = append(dirs, filepath.Join(opts.DataDir, "updater-backups"))
	}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if st, err := os.Lstat(filepath.Join(dir, name)); err == nil && st.Mode().IsRegular() {
			at := st.ModTime().UTC()
			return &at
		}
	}
	return nil
}

// openRunMaxAge outlasts the longest update (an hour each to save and restore the database,
// ten minutes for the rest); an open row older than this is not shown as running.
const openRunMaxAge = 3 * time.Hour

// openRunProgress stands in for the updater while it restarts, or is busy before it has
// written its record: without it the screen would think nothing is going on. An idle updater
// that does not know the run means the row is stale.
func openRunProgress(opts Options, health updater.HealthStatus, runs []store.UpdateRun) *runProgressDTO {
	if len(runs) == 0 || runs[0].Status != "running" || !health.Configured || (health.Reachable && !health.Busy) {
		return nil
	}
	r := runs[0]
	if opts.Now().Sub(r.StartedAt) > openRunMaxAge {
		return nil
	}
	step := r.Step
	// This server already answers as the new version: only the updater's check is left.
	if step == "" && r.ToVersion == effectiveBuildInfo(opts).Version {
		step = "check"
	}
	return &runProgressDTO{ID: r.ID, ToVersion: r.ToVersion, Step: step, StartedAt: r.StartedAt}
}

// lastUpdateResult takes runs newest first and the approval that is still waiting or starting,
// if any. An older outcome is never given while a newer attempt or approval is unfinished: the
// screen would read it as the newer one's.
func lastUpdateResult(opts Options, runs []store.UpdateRun, approval *store.UpdateApproval) *lastResultDTO {
	for _, r := range runs {
		if !isTerminalUpdateStatus(r.Status) || approvalActive(approval) && r.StartedAt.Before(approval.StartAt) {
			return nil
		}
		out := &lastResultDTO{
			RunID: r.ID, Kind: central.UpdateKind(runOutcome(r)), FromVersion: r.FromVersion, ToVersion: r.ToVersion,
			FinishedAt: r.FinishedAt, ReasonCode: knownReason(r.ReasonCode),
			Facts: resultFacts{
				Step: knownStep(r.Step), MigrationsApplied: r.MigrationsApplied, DBRestored: r.DBRestored,
				DataUnchanged: r.DataUnchanged, Recovered: r.Recovered, BackupAt: backupTakenAt(opts, r.BackupPath),
				DiskFolder: runDetail(r).DiskFolder,
			},
		}
		if reportable(r) {
			out.Report = reportStateOf(r, opts.Now())
		}
		return out
	}
	return nil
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
	history := mergeMDMUpdateRuns(dbRuns, diskRuns)

	cat := fetchReleaseCatalog(r.Context(), opts, s.TenantID)
	_, lp, _, _ := resolveEffectiveUpdateLicense(r.Context(), opts, s.TenantID)
	var maintUntil *time.Time
	var term, edition string
	if lp != nil {
		maintUntil = lp.MaintenanceUntil
		term = lp.Term
		edition = lp.Edition
	}

	var approval *store.UpdateApproval
	if opts.UpdateStore != nil {
		a, err := opts.UpdateStore.LatestUpdateApproval(r.Context())
		if err != nil {
			writeStoreError(w, "read update approval", err)
			return
		}
		// A consent to a version that is installed by now has nothing left to say.
		if a != nil && (a.Status == "scheduled" || a.Status == "starting" || newerThan(a.Version, curVer)) {
			approval = a
		}
	}

	var run *runProgressDTO
	if h := activeRun(health, opts.Now()); h != nil && health.Reachable {
		run = &runProgressDTO{ID: h.ID, ToVersion: h.ToVersion, Step: h.Step, StepAt: h.StepAt, StartedAt: h.StartedAt}
	}

	if run == nil {
		run = openRunProgress(opts, health, history)
	}

	start, deadline, zone := updateWindow(r.Context(), opts, s.TenantID)

	writeJSON(w, http.StatusOK, map[string]any{
		"current_version":      curVer,
		"license_server_url":   cat.URL,
		"license_server_error": cat.Err,
		"maintenance_until":    maintUntil,
		"license_term":         term,
		"license_edition":      edition,
		"updater":              health,
		"releases":             cat.Releases,
		"history":              history,

		"server_time":  opts.Now().UTC().Format(time.RFC3339),
		"install_code": installCode(opts),
		"support":      loadSupportContact(r.Context(), opts),
		"offer":        buildUpdateOffer(r.Context(), opts, cat),
		"supported":    versionSupported(cat.Releases, curVer),
		"approval":     approval,
		"window":       map[string]any{"start_at": start, "deadline_at": deadline, "timezone": zone},
		"run":          run,
		"last_result":  lastUpdateResult(opts, history, approval),
	})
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

// StartUpdateScheduler runs every 30s: it records finished updater runs, starts the approved
// update when its time comes, keeps the one update reminder current and sends failure reports.
// Without an updater (Docker) only the reminder does anything.
func StartUpdateScheduler(ctx context.Context, opts Options) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	uc := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken)
	var lastReminder, lastReport time.Time
	tick := func() {
		reconcileUpdateRuns(ctx, opts)
		runApprovalTick(ctx, opts, uc)
		syncUpdateReminder(ctx, opts, &lastReminder)
		sendUpdateReports(ctx, opts, &lastReport)
	}
	tick()
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tick()
		case <-updateKick:
			runApprovalTick(ctx, opts, uc)
		}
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

// syncUpdateReminder hands the store what the release list says now, at most once an hour.
// The store raises, escalates and closes the one reminder, which the alert module delivers.
func syncUpdateReminder(ctx context.Context, opts Options, lastCheck *time.Time) {
	if opts.UpdateStore == nil || opts.Identity == nil {
		return
	}
	now := opts.Now()
	if !lastCheck.IsZero() && now.Sub(*lastCheck) < time.Hour && !now.Before(*lastCheck) {
		return
	}
	*lastCheck = now
	curVer := effectiveBuildInfo(opts).Version
	offer := store.UpdateOffer{Installed: curVer}
	cat := fetchReleaseCatalog(ctx, opts, "")
	// A blocked license says nothing about what is newer: leave the offer as it was last seen.
	if _, _, _, blocked := resolveEffectiveUpdateLicense(ctx, opts, ""); cat.Code == "" && blocked == "" {
		channel := updatesChannel(opts)
		offer.Available = curVer
		if best := pickBestEligibleRelease(installable(cat.Releases, channel, curVer), channel, curVer); best != nil {
			offer.Available = best.Version
			offer.Security = securityPending(cat.Releases, channel, curVer)
			offer.Unsupported = !versionSupported(cat.Releases, curVer)
		}
	}
	if err := opts.UpdateStore.SyncUpdateReminder(ctx, offer, now); err != nil {
		slog.Warn("update reminder failed", "error", err)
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
		Step:             firstNonEmpty(hr.Step, dbRun.Step),
		ReasonCode:       firstNonEmpty(hr.ReasonCode, dbRun.ReasonCode),
		Recovered:        hr.Recovered || dbRun.Recovered,
		DataUnchanged:    hr.DataUnchanged || dbRun.DataUnchanged,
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
			// Persist what the updater actually did first: the task resolution below reads it
			// back to tell a plain failure from manual recovery.
			if err := opts.UpdateStore.FinishUpdateRunWithEvidence(ctx, dbRun.ID, hr.Status, toVer, hr.BackupFile, rbReason, hr.ErrorMessage, finishedAt, hr.MigrationsApplied, hr.DBRestored); err != nil {
				slog.Warn("reconcile finish update run failed", "run_id", dbRun.ID, "error", err)
				continue
			}
			recordRunEvidence(ctx, opts, uc, dbRun.ID, hr)
			dbRun.MigrationsApplied = dbRun.MigrationsApplied || hr.MigrationsApplied
			dbRun.DBRestored = dbRun.DBRestored || hr.DBRestored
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
			// A code, never the error text: PostgreSQL errors can quote phone serials.
			if hr.ReasonCode != "" {
				details["reason_code"] = hr.ReasonCode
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

		// A record closed only because a later attempt replaced it is no news.
		quiet := hr.Detail != nil && hr.Detail.Superseded
		if opts.InstanceSettings != nil && opts.Notify != nil && !quiet {
			snap := opts.InstanceSettings.Current()
			subject, body := formatRollbackNotification(product, fromVer, toVer, hr.Status)
			if trigger != "rollback" {
				done := dbRun
				done.Status, done.Trigger, done.ErrorMessage = hr.Status, trigger, hr.ErrorMessage
				done.Step, done.ReasonCode, done.Recovered, done.DataUnchanged = hr.Step, hr.ReasonCode, hr.Recovered, hr.DataUnchanged
				var loc *time.Location
				if opts.UpdateStore != nil {
					loc = opts.UpdateStore.NoticeLocation(ctx, tenantID)
				}
				subject, body = store.UpdateResultMessage(central.UpdateKind(runOutcome(done)), fromVer, toVer, finishedAt, loc)
			}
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

// recordRunEvidence keeps the updater's account of a run, plus the database size for a report.
func recordRunEvidence(ctx context.Context, opts Options, uc *updater.Client, id string, hr updater.RunRecord) {
	e := diskUpdateRun(hr).UpdateRunEvidence
	if hr.Status != "succeeded" && uc != nil {
		if rep, err := uc.Preflight(ctx, 1); err == nil && rep.DBSizeBytes > 0 {
			var d map[string]any
			if json.Unmarshal(e.Detail, &d) != nil {
				d = map[string]any{}
			}
			d["db_size_bytes"] = rep.DBSizeBytes
			e.Detail, _ = json.Marshal(d)
		}
	}
	if err := opts.UpdateStore.RecordUpdateRunEvidence(ctx, id, e); err != nil {
		slog.Warn("record update run evidence failed", "run_id", id, "error", err)
	}
}

// formatRollbackNotification words a manual rollback, without the updater's error text.
func formatRollbackNotification(product, fromVer, toVer, status string) (string, string) {
	if product == "" {
		product = release.ProductCendoryx
	}
	verSpan := strings.TrimSpace(fromVer) + " -> " + strings.TrimSpace(toVer)
	subject := fmt.Sprintf("[Cendoryx] Rollback %s (%s)", status, verSpan)
	body := fmt.Sprintf("Product: %s\nStatus: %s\nVersion: %s", product, status, verSpan)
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
