package httpapi

// The failure report of contract 0.6.0 1.8. It is built from typed values and checked codes
// only: an updater or PostgreSQL error can quote phone serials or employee numbers, so no
// error text, name, address or count ever enters it.

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/central"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

// reportRetryFor is how long an unsent report is retried, once an hour.
const reportRetryFor = 7 * 24 * time.Hour

var (
	reportVersion   = regexp.MustCompile(`^[0-9A-Za-z.+_-]{0,64}$`)
	reportMigration = regexp.MustCompile(`^[0-9]{4}_[a-z0-9_]{1,100}\.sql$`)
	reportSQLState  = regexp.MustCompile(`^[0-9A-Z]{5}$`)
	reportSteps     = []string{"verify", "backup", "install", "migrate", "check"}
	reportReasons   = []string{"disk_low", "backup_failed", "bundle_invalid", "license_denied",
		"service_stop_failed", "install_failed", "migration_failed", "not_healthy", "interrupted", "unknown"}
)

type reportState struct {
	Status string     `json:"status"` // sent | pending | stopped
	SentAt *time.Time `json:"sent_at"`
}

func reportStateOf(r store.UpdateRun, now time.Time) *reportState {
	s := &reportState{Status: "pending", SentAt: r.ReportSentAt}
	switch {
	case r.ReportSentAt != nil:
		s.Status = "sent"
	case r.FinishedAt != nil && now.Sub(*r.FinishedAt) > reportRetryFor:
		s.Status = "stopped"
	}
	return s
}

// knownStep and knownReason let only listed codes out: whatever else the fields hold stays in.
func knownStep(s string) string {
	if slices.Contains(reportSteps, s) {
		return s
	}
	return ""
}

func knownReason(s string) string {
	if s == "" || slices.Contains(reportReasons, s) {
		return s
	}
	return "unknown"
}

// reportable: a finished update, not a rollback, that did not succeed and was not merely closed
// because a later attempt had replaced it.
func reportable(r store.UpdateRun) bool {
	return r.Trigger != "rollback" && isTerminalUpdateStatus(r.Status) && central.UpdateKind(runOutcome(r)) != "ok" &&
		!runDetail(r).Superseded
}

func buildUpdateReport(r store.UpdateRun, updaterVersion string) licenseserver.UpdateReportPayload {
	var d struct {
		DiskFreeBytes int64  `json:"disk_free_bytes"`
		DiskNeedBytes int64  `json:"disk_need_bytes"`
		DBSizeBytes   int64  `json:"db_size_bytes"`
		Migration     string `json:"migration"`
		SQLState      string `json:"sqlstate"`
		InstallerCode int    `json:"installer_code"`
	}
	_ = json.Unmarshal(r.Detail, &d)
	version := func(v string) string {
		if _, _, _, _, ok := release.ParseSemver(v); ok && reportVersion.MatchString(v) {
			return v
		}
		return ""
	}
	matching := func(re *regexp.Regexp, v string) string {
		if re.MatchString(v) {
			return v
		}
		return ""
	}
	p := licenseserver.UpdateReportPayload{
		Schema: 1, ReportID: r.ID,
		FromVersion: version(r.FromVersion), ToVersion: version(r.ToVersion), UpdaterVersion: version(updaterVersion),
		OS: runtime.GOOS, Arch: runtime.GOARCH, Source: "server",
		Kind:              central.UpdateKind(runOutcome(r)),
		MigrationsApplied: r.MigrationsApplied, DBRestored: r.DBRestored, DataUnchanged: r.DataUnchanged, Recovered: r.Recovered,
		DiskFreeBytes: max(d.DiskFreeBytes, 0), DiskNeedBytes: max(d.DiskNeedBytes, 0), DBSizeBytes: max(d.DBSizeBytes, 0),
		Migration: matching(reportMigration, d.Migration), SQLState: matching(reportSQLState, d.SQLState), InstallerCode: d.InstallerCode,
	}
	if r.Trigger == "upload" {
		p.Source = "file"
	}
	p.Step, p.ReasonCode = knownStep(r.Step), knownReason(r.ReasonCode)
	if !r.StartedAt.IsZero() {
		p.StartedAt = r.StartedAt.UTC().Format(time.RFC3339)
	}
	if r.FinishedAt != nil {
		p.FinishedAt = r.FinishedAt.UTC().Format(time.RFC3339)
	}
	return p
}

// sendUpdateReports sends what is still unsent. A run that has just finished is tried at the
// next tick; after a try that did not get through, what finished before it waits an hour.
func sendUpdateReports(ctx context.Context, opts Options, failed *time.Time) {
	if opts.UpdateStore == nil || opts.Identity == nil {
		return
	}
	now := opts.Now()
	since := *failed
	paused := !since.IsZero() && now.Sub(since) < time.Hour && !now.Before(since)
	server := resolveLicenseServerURL(ctx, opts)
	if server == "" {
		return
	}
	runs, err := opts.UpdateStore.ListUpdateRuns(ctx, 30)
	if err != nil {
		return
	}
	var updaterVersion string
	asked := false
	for _, r := range runs {
		if r.ReportSentAt != nil || r.FinishedAt == nil || now.Sub(*r.FinishedAt) > reportRetryFor || !reportable(r) ||
			paused && !r.FinishedAt.After(since) {
			continue
		}
		if !asked {
			asked = true
			updaterVersion = updater.NewClient(opts.UpdaterURL, opts.UpdaterToken).Health(ctx).Version
		}
		p := buildUpdateReport(r, updaterVersion)
		if p.ToVersion == "" {
			continue // the License Server takes no report without a target version
		}
		sendCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		err := licenseserver.SendUpdateReport(sendCtx, server, opts.Identity.Current(), p, now)
		cancel()
		if err != nil {
			*failed = now
			slog.Info("update report not sent yet", "run_id", r.ID, "error", err)
		}
		if err := opts.UpdateStore.MarkUpdateRunReport(ctx, r.ID, err == nil, now); err != nil {
			slog.Warn("mark update report", "run_id", r.ID, "error", err)
		}
	}
}

// handleDownloadUpdateReport answers the same content the License Server would get.
func handleDownloadUpdateReport(w http.ResponseWriter, r *http.Request, opts Options, _ store.Session) {
	id := r.PathValue("run_id")
	health := updater.NewClient(opts.UpdaterURL, opts.UpdaterToken).Health(r.Context())
	var dbRuns []store.UpdateRun
	if opts.UpdateStore != nil {
		var err error
		if dbRuns, err = opts.UpdateStore.ListUpdateRuns(r.Context(), 30); err != nil {
			writeStoreError(w, "read update runs", err)
			return
		}
	}
	for _, run := range mergeMDMUpdateRuns(dbRuns, health.History) {
		if run.ID != id || !reportable(run) {
			continue
		}
		p := buildUpdateReport(run, health.Version)
		if opts.Identity != nil {
			p.InstanceID, p.KeyFingerprint = opts.Identity.Current().ID, opts.Identity.Current().Fingerprint
		}
		p.Timestamp = opts.Now().UTC().Format(time.RFC3339)
		body, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			writeStoreError(w, "write update report", err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="laporan-pembaruan-`+p.ToVersion+`.txt"`)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(append(body, '\n'))
		return
	}
	writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "no failure report for this run"})
}
