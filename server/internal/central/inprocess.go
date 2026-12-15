package central

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// ErrActionNotExecutable is returned for official actions this phase deliberately does not
// execute. backup_local and upgrade_official arrive in Task 12+; until then an approved task
// ends in manual_check_required instead of pretending to run.
var ErrActionNotExecutable = errors.New("action is not executable in this release")

// LicenseSync delivers a signed v2 license for an approved sync_license task. Central returns
// it in the report acknowledgement; the MDM verifies it with its own keyring before applying.
type LicenseSync interface {
	// RequestApprovedLicense reports the approval to Central and returns the signed file.
	RequestApprovedLicense(ctx context.Context, task Task) (json.RawMessage, error)
	// ApplySignedLicense verifies and stores the file, returning an error when the trust or
	// replacement checks refuse it.
	ApplySignedLicense(ctx context.Context, raw []byte) error
}

// BackupTriggeredBy returns the attribution written into backup_run for a central task. The
// existing runner only accepts trigger "manual", so the task id travels in triggered_by
// instead of widening the backup_run CHECK constraint (ponytail: no migration for one value).
func BackupTriggeredBy(taskID string) string { return "central:" + taskID }

// BackupRunResult is the narrow result the executor needs from a backup run. *backup.Runner
// satisfies it through backup.RunnerAdapter.
type BackupRunResult struct {
	ID         string
	Status     string
	FileName   string
	SizeBytes  int64
	SHA256     string
	FinishedAt *time.Time
}

// ErrBackupNotWired is returned when backup_local is exercised without a runner.
var errBackupNotWired = errors.New("backup runner is not wired on this installation")

// Backup runs one local backup and returns its result. The archive stays on this installation;
// only the metadata below ever leaves.
type Backup interface {
	RunNow(ctx context.Context, trigger, triggeredBy string) (BackupRunResult, error)
}

// UpgradeRun is the updater's answer for one accepted bundle.
type UpgradeRun struct {
	ID        string
	ToVersion string
	// Applied is true only when the updater has already completed the swap (synchronous
	// mode). An async run is accepted but still in progress, so the task must not end.
	Applied bool
}

// Upgrader applies a downloaded, verified official bundle and records the run. Implementations
// must persist the update run BEFORE handing the bundle to the updater, so a crash leaves a
// recoverable record instead of an untracked upgrade.
type Upgrader interface {
	// RecordRun inserts the update run and returns its id.
	RecordRun(ctx context.Context, task Task, fromVersion string) (string, error)
	// Apply hands the bundle to the updater and links its run id to the recorded row.
	Apply(ctx context.Context, task Task, runID string) (UpgradeRun, error)
	// FailRun marks the recorded run failed (used when the bundle is refused before apply).
	FailRun(ctx context.Context, runID, reason string) error
}

// UpgradePending is returned by an executor when an async action was accepted by the updater
// but has not finished. The runner keeps the task non-terminal (executing) and never reports
// success for it; a later reconciliation matches the updater run and finalizes it.
type UpgradePending struct {
	// UpdateRunID is the local public.update_run row.
	UpdateRunID string
	// UpdaterRunID is the updater daemon's own run id, used for the reconciliation match.
	UpdaterRunID string
	ToVersion    string
}

func (e *UpgradePending) Error() string { return "upgrade accepted and still running" }

// TaskExecutor is the in-process executor for the actions this phase supports. It holds no
// shell, no network client of its own, and only calls the interfaces it is given.
type TaskExecutor struct {
	// Lifecycle performs refresh_status (a signed check-in) when set.
	Lifecycle *licenseserver.Lifecycle
	// License handles sync_license through the task channel.
	License LicenseSync
	// Backup performs backup_local with the real local runner.
	Backup Backup
	// Upgrade performs upgrade_official through the verified download + updater path.
	Upgrade Upgrader
	// Audit records the outcome in the MDM audit log with the approving actor and mode, so the
	// trail answers who approved the action, not just that something ran. Nil is allowed in
	// tests.
	Audit func(ctx context.Context, action, taskID, outcome, actor, mode string)
}

// Execute runs one approved task. Only refresh_status and sync_license have a real path; every
// other action is refused so an approved-but-unimplemented task never looks executed.
func (e *TaskExecutor) Execute(ctx context.Context, task Task) (string, json.RawMessage, error) {
	switch task.ActionType {
	case ActionRefreshStatus:
		if e.Lifecycle == nil {
			return "", nil, errors.New("refresh_status is not wired on this installation")
		}
		if err := e.Lifecycle.TriggerCheckIn(ctx); err != nil {
			return "", nil, fmt.Errorf("refresh status: %w", err)
		}
		return "status refreshed", json.RawMessage(`{}`), nil
	case ActionSyncLicense:
		if e.License == nil {
			return "", nil, errors.New("sync_license is not wired on this installation")
		}
		raw, err := e.License.RequestApprovedLicense(ctx, task)
		if err != nil {
			return "", nil, fmt.Errorf("request approved license: %w", err)
		}
		if len(raw) == 0 {
			return "", nil, errors.New("central returned no signed license")
		}
		if err := e.License.ApplySignedLicense(ctx, raw); err != nil {
			return "", nil, fmt.Errorf("apply signed license: %w", err)
		}
		return "license applied", json.RawMessage(`{"license":"applied"}`), nil
	case ActionBackupLocal:
		if e.Backup == nil {
			return "", nil, errors.New("backup_local is not wired on this installation")
		}
		// Defence in depth: the runner gated this task, but the executor refuses to run a
		// state-changing backup unless the stored row proves a real admin approval.
		if !approvedLocally(task) {
			return "", nil, errors.New("backup_local requires a recorded admin approval")
		}
		run, err := e.Backup.RunNow(ctx, "manual", BackupTriggeredBy(task.TaskID))
		if err != nil {
			return "", nil, fmt.Errorf("local backup: %w", err)
		}
		meta := BackupResultMeta(run)
		return "local backup " + run.Status, meta, nil
	case ActionUpgradeOfficial:
		if e.Upgrade == nil {
			return "", nil, errors.New("upgrade_official is not wired on this installation")
		}
		if !approvedLocally(task) {
			return "", nil, errors.New("upgrade_official requires a recorded admin approval")
		}
		// The recorded run comes first: if the process dies during apply, the row still
		// exists and the startup reconciliation can resolve it.
		runID, err := e.Upgrade.RecordRun(ctx, task, "")
		if err != nil {
			return "", nil, fmt.Errorf("record update run: %w", err)
		}
		upd, err := e.Upgrade.Apply(ctx, task, runID)
		if err != nil {
			_ = e.Upgrade.FailRun(ctx, runID, err.Error())
			return "", nil, fmt.Errorf("apply official upgrade: %w", err)
		}
		meta, _ := json.Marshal(map[string]string{"update_run_id": runID, "updater_run_id": upd.ID, "to_version": upd.ToVersion})
		if !upd.Applied {
			// The updater accepted the bundle asynchronously. The swap has not happened yet,
			// so this is neither success nor failure: keep the task executing until the
			// reconciliation matches the updater run and finalizes it.
			return "", meta, &UpgradePending{UpdateRunID: runID, UpdaterRunID: upd.ID, ToVersion: upd.ToVersion}
		}
		return "official package applied", meta, nil
	default:
		// Anything unknown: refused, never run.
		return "", nil, fmt.Errorf("%w: %s", ErrActionNotExecutable, task.ActionType)
	}
}

// approvedLocally reports whether the persisted row carries a real approval decision.
func approvedLocally(task Task) bool {
	if strings.TrimSpace(task.ApprovedBy) == "" {
		return false
	}
	return task.ApprovalMode == "admin" || task.ApprovalMode == "policy"
}

// BackupResultMeta reduces a backup run to the metadata Central may see: identity, status,
// size, checksum and finish time. The directory, the archive contents and any raw error are
// deliberately excluded; the file name is reduced to a bare basename.
func BackupResultMeta(run BackupRunResult) json.RawMessage {
	finished := ""
	if run.FinishedAt != nil && !run.FinishedAt.IsZero() {
		finished = run.FinishedAt.UTC().Format(time.RFC3339)
	}
	meta, _ := json.Marshal(map[string]any{
		"backup_run_id": run.ID,
		"status":        run.Status,
		"file_name":     baseName(run.FileName),
		"size_bytes":    run.SizeBytes,
		"sha256":        strings.ToLower(strings.TrimSpace(run.SHA256)),
		"finished_at":   finished,
	})
	return meta
}

// baseName returns the final path component after normalizing both separators, or "" when the
// input names no file. filepath.Base is not enough: on a path that ends with a separator it
// returns the directory ("backups"), and on empty input it returns ".".
func baseName(p string) string {
	p = strings.TrimSpace(p)
	// A path ending in a separator names a directory, not a file: there is no basename.
	if p == "" || strings.ContainsAny(p[len(p)-1:], "/\\") {
		return ""
	}
	if i := strings.LastIndexAny(p, "/\\"); i >= 0 {
		p = p[i+1:]
	}
	if p == "." || p == ".." {
		return ""
	}
	return p
}

// reportMetaKeys is the Central allowlist for metadata an installation may report: backup
// result fields and the narrow upgrade correlation.
var reportMetaKeys = []string{
	"backup_run_id", "status", "file_name", "size_bytes", "sha256", "finished_at",
	"update_run_id", "updater_run_id", "to_version", "backup_ref",
}

// sanitizeReportMeta keeps only the Central allowlist keys, so a caller that hands over a
// richer map (or a stray path field) still reports the narrow set.
func sanitizeReportMeta(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var in map[string]json.RawMessage
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	out := map[string]json.RawMessage{}
	for _, key := range reportMetaKeys {
		if v, ok := in[key]; ok {
			out[key] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil
	}
	return b
}

// safeSummary returns the stored summary, reduced to one line, and never an error message.
func safeSummary(t Task) string {
	s := strings.TrimSpace(t.ResultSummary)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// LifecycleLicenseSync adapts the MDM's license lifecycle to the executor: it reports the
// approval to Central through the signed task channel, then applies the returned license with
// the same verification as any other managed license.
type LifecycleLicenseSync struct {
	Lifecycle *licenseserver.Lifecycle
	// ReportApproved sends status "approved" and returns the response's license bytes.
	ReportApproved func(ctx context.Context, task Task) (json.RawMessage, error)
}

func (s *LifecycleLicenseSync) RequestApprovedLicense(ctx context.Context, task Task) (json.RawMessage, error) {
	if s.ReportApproved == nil {
		return nil, errors.New("approved-license reporting is not wired")
	}
	return s.ReportApproved(ctx, task)
}

// ApplySignedLicense verifies and stores the file. The lifecycle applies the same trust and
// replacement checks as any other managed license before writing instance_settings.
func (s *LifecycleLicenseSync) ApplySignedLicense(ctx context.Context, raw []byte) error {
	if s.Lifecycle == nil {
		return errors.New("license lifecycle is not wired")
	}
	_, err := s.Lifecycle.ApplySignedLicense(ctx, raw, store.SettingsAudit{
		Actor: store.AuditActor{Kind: "system", Identifier: "central:sync-license"},
	}, time.Now().UTC())
	return err
}
