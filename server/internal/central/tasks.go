package central

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// This package persists and gates remote tasks proposed from the central console. It never
// executes a real remote action in this phase: action execution is a separate interface, and
// only synthetic in-process executors are wired in tests. Approval is bound to the exact
// action, parameters, target, and time window, and the default is deny.

const (
	ActionRefreshStatus   = "refresh_status"
	ActionSyncLicense     = "sync_license"
	ActionBackupLocal     = "backup_local"
	ActionUpgradeOfficial = "upgrade_official"

	StatusPendingDelivery = "pending_delivery"
	StatusDelivered       = "delivered"
	StatusPendingApproval = "pending_customer_approval"
	StatusApproved        = "approved"
	StatusExecuting       = "executing"
	StatusSucceeded       = "succeeded"
	StatusFailed          = "failed"
	StatusRejected        = "rejected"
	StatusExpired         = "expired"
	StatusCancelled       = "cancelled"
	StatusManualCheck     = "manual_check_required"
	StatusManualRecovery  = "manual_recovery_required"
)

var (
	// ErrTargetMismatch refuses a task addressed to another installation.
	ErrTargetMismatch = errors.New("task targets a different installation")
	// ErrTaskNotFound hides both absence and foreign ownership.
	ErrTaskNotFound = errors.New("remote task not found")
	// ErrTaskExpired refuses work past its deadline or outside its maintenance window.
	ErrTaskExpired = errors.New("remote task expired or outside its maintenance window")
	// ErrApprovalNotAllowed refuses approval for a task that is not awaiting it.
	ErrApprovalNotAllowed = errors.New("task is not awaiting customer approval")
	// ErrWindowRequired refuses auto-approval when no maintenance window is configured.
	ErrWindowRequired = errors.New("auto-approval requires a maintenance window")
	// ErrInvalidAction refuses an action outside the four official ones before storage.
	ErrInvalidAction = errors.New("task action is not one of the official actions")
	// ErrInvalidTaskStatus refuses a start status that could bypass the local state machine.
	ErrInvalidTaskStatus = errors.New("task start status is not an allowed queued status")
	// ErrApprovalActorRequired refuses an approval without a named local actor.
	ErrApprovalActorRequired = errors.New("approval requires a named local admin")
)

// MaxReportAttempts bounds how often one terminal outcome is re-sent to Central. A task that
// exhausts it stops retrying until an operator intervenes; Central can still be reconciled by
// hand from the stored row.
const MaxReportAttempts = 5

// PermanentReportError marks a delivery failure that will not succeed on retry (Central
// rejected the payload). Retrying such a report forever would be noise, so the runner stops
// after the first attempt and keeps the reason on the row.
type PermanentReportError struct{ Reason string }

func (e *PermanentReportError) Error() string {
	if e.Reason == "" {
		return "permanent report error"
	}
	return "permanent report error: " + e.Reason
}

// AsPermanentReportError wraps err as a permanent delivery failure when the reporter decides
// the request will never be accepted (for example a 4xx schema rejection).
func AsPermanentReportError(err error, reason string) error {
	if err == nil {
		return nil
	}
	if reason == "" {
		reason = err.Error()
	}
	return &PermanentReportError{Reason: reason}
}

// reportIsPermanent reports whether err should stop the retry loop for this task.
func reportIsPermanent(err error) bool {
	var permanent *PermanentReportError
	return errors.As(err, &permanent)
}

// Task is the persisted execution record (mirrors public.remote_task_execution). The JSON
// names are what the dashboard reads (ApiCentralTask in web/src/lib/api.ts).
type Task struct {
	TaskID         string          `json:"id"`
	InstallationID string          `json:"installation_id"`
	ActionType     string          `json:"action_type"`
	Params         json.RawMessage `json:"params,omitempty"`
	Status         string          `json:"status"`
	ApprovalMode   string          `json:"approval_mode,omitempty"`
	ApprovedBy     string          `json:"approved_by,omitempty"`
	ApprovedAt     *time.Time      `json:"decided_at,omitempty"`
	ExpiresAt      time.Time       `json:"expires_at"`
	WindowStart    *time.Time      `json:"window_start,omitempty"`
	WindowEnd      *time.Time      `json:"window_end,omitempty"`
	StartedAt      *time.Time      `json:"started_at,omitempty"`
	FinishedAt     *time.Time      `json:"finished_at,omitempty"`
	UpdaterRunID   string          `json:"-"`
	ResultSummary  string          `json:"result_summary,omitempty"`
	ResultMeta     json.RawMessage `json:"result_meta,omitempty"`
	ErrorMessage   string          `json:"error_message,omitempty"`
	// ReportError is the last failure to deliver this terminal outcome to Central, kept on the
	// row so one broken task does not hide its own state.
	ReportError string `json:"-"`
	// ReportAttempts counts delivery attempts; MaxReportAttempts bounds transient retries.
	ReportAttempts int        `json:"-"`
	ReportedAt     *time.Time `json:"-"`
	// BackupRef is the pre-upgrade backup the updater recorded for this task's update run
	// (basename only). It is set when the outcome needs manual recovery, so the runbook can
	// name the restore point without the MDM ever offering an automatic MSI downgrade.
	BackupRef string `json:"-"`
	// CreatedAt is when this server received the proposal (within one poll of it being made).
	CreatedAt time.Time `json:"proposed_at"`
	UpdatedAt time.Time `json:"-"`
}

// Policy is the local approval policy from instance settings. Every flag defaults to false,
// and the maintenance window defaults to disabled: absent configuration means deny.
type Policy struct {
	AutoApproveSyncLicense bool
	AutoApproveBackup      bool
	AutoApproveUpgrade     bool
	WindowEnabled          bool
	WindowStart            string // "HH:MM", interpreted in Timezone
	WindowEnd              string // "HH:MM", interpreted in Timezone
	// Timezone is the IANA name the window is written in (default "UTC"). An empty or unknown
	// name makes the window unusable, so auto-approval stays denied.
	Timezone string
}

// InMaintenanceWindow reports whether now falls inside [start, end), supporting a window that
// crosses midnight. A disabled or malformed window means "no window".
func (p Policy) InMaintenanceWindow(now time.Time) (bool, bool) {
	if !p.WindowEnabled {
		return false, false
	}
	start, ok1 := parseHHMM(p.WindowStart)
	end, ok2 := parseHHMM(p.WindowEnd)
	if !ok1 || !ok2 || start == end {
		return false, false
	}
	loc, err := p.location()
	if err != nil {
		return false, false
	}
	local := now.In(loc)
	minutes := local.Hour()*60 + local.Minute()
	if start < end {
		return minutes >= start && minutes < end, true
	}
	return minutes >= start || minutes < end, true
}

// parseHHMM accepts exactly "HH:MM" with ASCII digits and a real 00:00..23:59 value.
func parseHHMM(v string) (int, bool) {
	if len(v) != 5 || v[2] != ':' {
		return 0, false
	}
	for _, i := range []int{0, 1, 3, 4} {
		if v[i] < '0' || v[i] > '9' {
			return 0, false
		}
	}
	hh := int(v[0]-'0')*10 + int(v[1]-'0')
	mm := int(v[3]-'0')*10 + int(v[4]-'0')
	if hh > 23 || mm > 59 {
		return 0, false
	}
	return hh*60 + mm, true
}

// location resolves the policy timezone. It must be set explicitly: an empty or unknown name
// is an error so the caller denies rather than silently assuming a zone. The settings layer
// always supplies a stored value (default "UTC").
func (p Policy) location() (*time.Location, error) {
	tz := strings.TrimSpace(p.Timezone)
	if tz == "" {
		return nil, errors.New("maintenance window timezone is not set")
	}
	return time.LoadLocation(tz)
}

// Executor performs one approved action. This phase ships no real executor: only synthetic
// no-op/in-process ones are used in tests, so nothing remote can be triggered here.
type Executor interface {
	Execute(ctx context.Context, task Task) (summary string, meta json.RawMessage, err error)
}

// Store is the persistence subset TaskRunner needs. *store.PG implements it against
// public.remote_task_execution; an in-memory implementation backs unit tests.
type Store interface {
	// UpsertPolledTask inserts a task once; an existing row is returned unchanged.
	UpsertPolledTask(ctx context.Context, t Task, now time.Time) (Task, bool, error)
	// GetTask returns a task or ErrTaskNotFound.
	GetTask(ctx context.Context, taskID string) (Task, error)
	// TransitionTask atomically moves a task from one status to another, recording the
	// approval fields when approving. It returns ErrTaskNotFound unless the expected status
	// still holds (compare-and-swap), so two runners cannot both act.
	TransitionTask(ctx context.Context, taskID, from, to string, mutate func(*Task), now time.Time) (Task, error)
	// MarkExecutingOnStartup moves all 'executing' rows without a verifiable updater run to
	// manual_check_required; it never re-runs them.
	MarkExecutingOnStartup(ctx context.Context, now time.Time) (int64, error)
	// MarkReported stamps reported_to_central_at once Central accepted the outcome.
	MarkReported(ctx context.Context, taskID string, now time.Time) error
	// RecordReportFailure keeps the last delivery error and the attempt count on the row.
	RecordReportFailure(ctx context.Context, taskID, message string, attempts int, now time.Time) error
	// ListUnreportedTerminalTasks returns terminal tasks whose outcome never reached Central.
	ListUnreportedTerminalTasks(ctx context.Context, instID string, now time.Time) ([]Task, error)
	// ListExecutingTasks returns the installation's rows still 'executing' (a crash left
	// them), so startup reconciliation can resolve them from the local update history.
	ListExecutingTasks(ctx context.Context, instID string) ([]Task, error)
	// ListTasks returns the installation's stored queue for the local admin UI.
	ListTasks(ctx context.Context, instID string) ([]Task, error)
}

// UpdateRunReader reads the installation's recent update runs. *store.PG implements it.
type UpdateRunReader interface {
	ListUpdateRuns(ctx context.Context, limit int) ([]store.UpdateRun, error)
}

// Reporter sends the outcome to the central console.
type Reporter interface {
	Report(ctx context.Context, task Task) error
}

// TaskRunner polls, gates, and executes tasks for one installation.
type TaskRunner struct {
	InstallationID string
	// CurrentID, when set, replaces InstallationID and is read on each use: a fresh server has
	// no identity until setup finishes.
	CurrentID func() string
	Store     Store
	Policy    func() Policy
	Executor  Executor
	Reporter  Reporter
	Now       func() time.Time
	// Poll fetches the current queue from the license server; Run and manual refresh use it.
	Poll func(context.Context) ([]Task, error)
	// UpdateRuns reads the local update_run history so a restart can resolve an upgrade
	// task from the updater's recorded outcome. Nil leaves an executing upgrade ambiguous.
	UpdateRuns UpdateRunReader
	// Audit records local decisions and outcomes with the real admin actor and approval mode.
	// It never blocks the state machine: a failing audit sink must not undo a decision.
	Audit func(ctx context.Context, outcome string, task Task)
	mu    sync.Mutex
}

// audit records one decision or outcome for the local trail.
func (r *TaskRunner) audit(ctx context.Context, outcome string, task Task) {
	if r.Audit != nil {
		r.Audit(ctx, outcome, task)
	}
}

func NewTaskRunner(instID string, st Store, policy func() Policy, ex Executor, rep Reporter) *TaskRunner {
	return &TaskRunner{InstallationID: instID, Store: st, Policy: policy, Executor: ex, Reporter: rep, Now: time.Now}
}

func (r *TaskRunner) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

// DefaultPollInterval is how often Run asks the license server for new tasks.
const DefaultPollInterval = time.Minute

// ErrNotConnected means this installation has no license server to poll.
var ErrNotConnected = errors.New("this installation is not connected to a license server")

func (r *TaskRunner) instanceID() string {
	if r.CurrentID != nil {
		return r.CurrentID()
	}
	return r.InstallationID
}

// ListTasks returns the stored task queue, newest decisions included, for the local admin UI.
func (r *TaskRunner) ListTasks(ctx context.Context) ([]Task, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Terminal-but-unreported rows are retried by PollOnce; listing stays read-only.
	id := r.instanceID()
	if id == "" {
		return []Task{}, nil
	}
	return r.Store.ListTasks(ctx, id)
}

// PollOnceFromServer fetches the queue through poll and then applies the normal poll rules.
func (r *TaskRunner) PollOnceFromServer(ctx context.Context) error {
	r.mu.Lock()
	poll := r.Poll
	r.mu.Unlock()
	if poll == nil {
		return errors.New("task polling is not wired")
	}
	if r.instanceID() == "" {
		return nil
	}
	tasks, err := poll(ctx)
	if errors.Is(err, ErrNotConnected) {
		return nil
	}
	if err != nil {
		return err
	}
	return r.PollOnce(ctx, tasks)
}

// ReconcileStartup resolves rows left mid-execution by a crash. An 'executing' row is never
// resumed. An upgrade whose update_run can still be read is resolved from it (success, manual
// recovery after a rollback/failure with migrations, or manual check when the outcome is
// unknown); anything else becomes manual_check_required.
func (r *TaskRunner) ReconcileStartup(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	id := r.instanceID()
	if id == "" {
		return nil
	}
	rows, err := r.Store.ListExecutingTasks(ctx, id)
	if err != nil {
		return err
	}
	for _, t := range rows {
		if t.ActionType != ActionUpgradeOfficial {
			continue
		}
		out, oerr := r.updateOutcome(ctx, t)
		if oerr != nil {
			// The updater/history is unreachable: ambiguous, so a human checks. Never re-run.
			if _, err := r.Store.TransitionTask(ctx, t.TaskID, StatusExecuting, StatusManualCheck, func(x *Task) {
				x.ResultSummary = "upgrade outcome could not be determined after restart"
				x.ErrorMessage = "updater outcome unavailable: " + oerr.Error()
				x.FinishedAt = &now
			}, now); err != nil {
				return err
			}
			slog.Warn("central upgrade left ambiguous by restart", "task_id", t.TaskID, "resolution", StatusManualCheck)
			continue
		}
		final, recovery := upgradeOutcome(out)
		if final == StatusSucceeded {
			// A poll replay would otherwise refuse the stored task forever (Central can
			// only hand out queued statuses), so a successful upgrade is reported and
			// marked as delivered by polling again.
			if _, err := r.Store.TransitionTask(ctx, t.TaskID, StatusExecuting, StatusSucceeded, func(x *Task) {
				x.ResultSummary = "official upgrade confirmed after restart"
				x.FinishedAt = &now
			}, now); err != nil {
				return err
			}
			slog.Info("central upgrade confirmed succeeded after restart", "task_id", t.TaskID)
			continue
		}
		if _, err := r.Store.TransitionTask(ctx, t.TaskID, StatusExecuting, final, func(x *Task) {
			switch final {
			case StatusManualRecovery:
				x.ResultSummary = "official upgrade needs manual recovery"
			case StatusManualCheck:
				x.ResultSummary = "official upgrade needs a manual check"
			default:
				x.ResultSummary = "official upgrade failed"
			}
			x.ErrorMessage = upgradeAdvice(out)
			if recovery {
				name := baseName(out.BackupRef)
				x.BackupRef = name
				meta, _ := json.Marshal(map[string]string{"backup_ref": name})
				x.ResultMeta = mergeMeta(x.ResultMeta, meta)
			}
			x.FinishedAt = &now
		}, now); err != nil {
			return err
		}
		slog.Warn("central upgrade resolved after restart", "task_id", t.TaskID, "resolution", final, "backup_ref", baseName(out.BackupRef))
	}
	n, err := r.Store.MarkExecutingOnStartup(ctx, now)
	if err != nil {
		return err
	}
	if n > 0 {
		slog.Warn("remote tasks left executing by a previous run", "count", n, "resolution", StatusManualCheck)
	}
	return nil
}

// updateOutcome reads the update_run recorded for an upgrade task. The task's own meta carries
// update_run_id (written at apply time); the trigger attribution is the fallback.
func (r *TaskRunner) updateOutcome(ctx context.Context, t Task) (UpdateRunOutcome, error) {
	if r.UpdateRuns == nil {
		return UpdateRunOutcome{}, ErrUpgradeOutcomeUnknown
	}
	var meta struct {
		UpdateRunID string `json:"update_run_id"`
	}
	_ = json.Unmarshal(t.ResultMeta, &meta)
	hist, err := r.UpdateRuns.ListUpdateRuns(ctx, 50)
	if err != nil {
		return UpdateRunOutcome{}, err
	}
	for _, run := range hist {
		if meta.UpdateRunID != "" && run.ID != meta.UpdateRunID {
			continue
		}
		if meta.UpdateRunID == "" && run.TriggeredBy != "central:"+t.TaskID {
			continue
		}
		migrated := run.MigrationsApplied
		if run.Status == "running" {
			// A row still running after a restart is ambiguous: the updater may have
			// migrated and died. Treat it as migrated so recovery, not a downgrade, wins.
			migrated = true
		}
		return UpdateRunOutcome{
			Status: run.Status, Trigger: run.Trigger, DatabaseMigrated: migrated, DatabaseRestored: run.DBRestored,
			Reason: run.RollbackReason + " " + run.ErrorMessage, BackupRef: run.BackupPath,
		}, nil
	}
	return UpdateRunOutcome{}, ErrUpgradeOutcomeUnknown
}

// PollOnce ingests one batch of polled tasks. Persistence comes first: each row is stored
// before any decision, and a row that already exists keeps its stored status.
func (r *TaskRunner) PollOnce(ctx context.Context, polled []Task) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var policy Policy
	if r.Policy != nil {
		policy = r.Policy()
	}
	// Retry terminal tasks whose report never reached Central (crash, outage, 5xx). The
	// reported_to_central_at stamp is the only thing that stops the retry.
	if err := r.retryPendingReports(ctx, now); err != nil {
		return err
	}
	for _, p := range polled {
		// Normalize once, then use the normalized id for validation and every later step so
		// the stored row, the gate, and the report cannot disagree about the identity.
		p.InstallationID = strings.ToLower(strings.TrimSpace(p.InstallationID))
		id := r.instanceID()
		if id == "" || p.InstallationID != id {
			return ErrTargetMismatch
		}
		if !ValidAction(p.ActionType) {
			return ErrInvalidAction
		}
		if p.Status == StatusApproved {
			// Central still says "approved" for a task we already hold (approved here, then
			// interrupted). Finish it; an unknown one is refused below, never executed.
			if held, err := r.Store.GetTask(ctx, p.TaskID); err == nil && held.InstallationID == id {
				r.resumeApproved(ctx, held, false, now)
				continue
			}
		}
		if !queuedStartStatus(p.Status) {
			return ErrInvalidTaskStatus
		}
		stored, created, err := r.Store.UpsertPolledTask(ctx, p, now)
		if err != nil {
			return err
		}
		if !created {
			// Idempotent: never re-decide or re-execute a stored task. An approval that Central
			// never received is still waiting here, so send it now.
			r.resumeApproved(ctx, stored, true, now)
			continue
		}
		if err := r.gate(ctx, stored, policy, now); err != nil {
			return err
		}
	}
	return nil
}

// resumeApproved finishes a task that was approved here but stopped before it started,
// typically because Central could not be reached. execute's compare-and-swap from 'approved'
// keeps it to one run. A failure only logs: the next poll tries again and the rest of the
// queue still gets handled.
func (r *TaskRunner) resumeApproved(ctx context.Context, t Task, sendApproval bool, now time.Time) {
	if t.Status != StatusApproved || t.InstallationID != r.instanceID() {
		return
	}
	var err error
	if !now.Before(t.ExpiresAt) || outsideProposalWindow(t, now) {
		_, err = r.Store.TransitionTask(ctx, t.TaskID, StatusApproved, StatusExpired, nil, now)
		err = r.reportBestEffort(ctx, t.TaskID, err)
	} else {
		// A read-only task needs no approval and Central rejects one for it.
		if sendApproval && t.ApprovalMode != "read_only" {
			err = r.report(ctx, t)
		}
		if err == nil {
			err = r.execute(ctx, t.TaskID, now)
		}
	}
	if err != nil {
		slog.Warn("resume approved task failed; will retry", "task_id", t.TaskID, "error", err)
	}
}

// gate decides what a freshly stored task may do. Deny is the default: a task is executed
// only after an explicit local approval or a policy auto-approval inside an approved window.
func (r *TaskRunner) gate(ctx context.Context, task Task, policy Policy, now time.Time) error {
	// An action this build cannot execute never moves forward: no approval, no expiry rewrite,
	// no execution. It stays exactly where Central delivered it so a human sees it and the
	// API can answer with an explicit refusal.
	if !ExecutableAction(task.ActionType) {
		return ErrActionNotExecutable
	}
	if !now.Before(task.ExpiresAt) {
		_, err := r.Store.TransitionTask(ctx, task.TaskID, task.Status, StatusExpired, nil, now)
		return r.reportBestEffort(ctx, task.TaskID, err)
	}
	if outsideProposalWindow(task, now) {
		// Outside the window bound to the proposal: expire rather than run late.
		_, err := r.Store.TransitionTask(ctx, task.TaskID, task.Status, StatusExpired, nil, now)
		return r.reportBestEffort(ctx, task.TaskID, err)
	}
	if autoApprove(policy, task) {
		inWindow, windowed := policy.InMaintenanceWindow(now)
		if !windowed || !inWindow {
			// Auto-approval configured but the window is absent/closed: wait for a human.
			parked, err := r.Store.TransitionTask(ctx, task.TaskID, task.Status, StatusPendingApproval, nil, now)
			if err != nil {
				return err
			}
			return r.report(ctx, parked)
		}
		// Park it in the approval state first so the approval transition is the same
		// compare-and-swap path as a human approval, then run it.
		parked, err := r.Store.TransitionTask(ctx, task.TaskID, task.Status, StatusPendingApproval, nil, now)
		if err != nil {
			return err
		}
		if err := r.report(ctx, parked); err != nil {
			return err
		}
		return r.approveAndExecute(ctx, task.TaskID, "policy:maintenance-window", now)
	}
	if task.ActionType == ActionRefreshStatus {
		// Read-only: no state change on the MDM, so no approval is needed.
		_, err := r.Store.TransitionTask(ctx, task.TaskID, task.Status, StatusApproved, func(t *Task) {
			t.ApprovalMode = "read_only"
		}, now)
		if err != nil {
			return err
		}
		return r.execute(ctx, task.TaskID, now)
	}
	parked, err := r.Store.TransitionTask(ctx, task.TaskID, task.Status, StatusPendingApproval, nil, now)
	if err != nil {
		return err
	}
	return r.report(ctx, parked)
}

// ExecutableAction reports whether this build can actually run the action in-process.
// refresh_status, sync_license, backup_local and upgrade_official are executable; anything
// else is never executed.
func ExecutableAction(action string) bool {
	switch action {
	case ActionRefreshStatus, ActionSyncLicense, ActionBackupLocal, ActionUpgradeOfficial:
		return true
	}
	return false
}

// ValidAction reports whether action is one of the four official actions.
func ValidAction(action string) bool {
	switch action {
	case ActionRefreshStatus, ActionSyncLicense, ActionBackupLocal, ActionUpgradeOfficial:
		return true
	}
	return false
}

// queuedStartStatus limits a polled task to the statuses Central can hand out. Terminal or
// unknown statuses are refused so a replay cannot re-insert finished work.
func queuedStartStatus(status string) bool {
	switch status {
	case "", StatusPendingDelivery, StatusDelivered, StatusPendingApproval:
		return true
	}
	return false
}

// outsideProposalWindow reports whether now is outside the window bound to a proposal. Each
// boundary is evaluated on its own: a start-only window refuses "too early", an end-only
// window refuses "too late".
func outsideProposalWindow(task Task, now time.Time) bool {
	if task.WindowStart != nil && now.Before(*task.WindowStart) {
		return true
	}
	if task.WindowEnd != nil && !now.Before(*task.WindowEnd) {
		return true
	}
	return false
}

func autoApprove(p Policy, task Task) bool {
	switch task.ActionType {
	case ActionSyncLicense:
		return p.AutoApproveSyncLicense
	case ActionBackupLocal:
		return p.AutoApproveBackup
	case ActionUpgradeOfficial:
		return p.AutoApproveUpgrade
	}
	return false
}

// ApproveAndExecute is the local admin approval. The approval is recorded with the actor and
// time, and only a task still awaiting approval can be approved.
func (r *TaskRunner) ApproveAndExecute(ctx context.Context, taskID, actorEmail string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	task, err := r.Store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if task.InstallationID != r.instanceID() {
		return ErrTargetMismatch
	}
	if task.Status != StatusPendingApproval {
		return ErrApprovalNotAllowed
	}
	if strings.TrimSpace(actorEmail) == "" {
		// An approval must name a local admin; the runtime session supplies it, and an empty
		// actor would leave the audit trail without a responsible person.
		return ErrApprovalActorRequired
	}
	if !ExecutableAction(task.ActionType) {
		// Refused before any transition: the task stays pending_customer_approval so the
		// operator can see exactly what arrived and why it is not runnable yet.
		return ErrActionNotExecutable
	}
	if !now.Before(task.ExpiresAt) || outsideProposalWindow(task, now) {
		// Past a boundary: expire, persist, and report to Central instead of silently failing.
		if _, err := r.Store.TransitionTask(ctx, taskID, StatusPendingApproval, StatusExpired, nil, now); err != nil {
			return err
		}
		return errors.Join(ErrTaskExpired, r.reportBestEffort(ctx, taskID, nil))
	}
	return r.approveAndExecute(ctx, taskID, "admin:"+actorEmail, now)
}

func (r *TaskRunner) approveAndExecute(ctx context.Context, taskID, approvedBy string, now time.Time) error {
	approved, err := r.Store.TransitionTask(ctx, taskID, StatusPendingApproval, StatusApproved, func(t *Task) {
		t.ApprovedBy = approvedBy
		t.ApprovedAt = &now
		t.ApprovalMode = approvalModeOf(approvedBy)
	}, now)
	if err != nil {
		return err
	}
	r.audit(ctx, "approved", approved)
	// Central's state machine only accepts approved after it saw the pending report, so the
	// approval is reported before execution starts.
	if err := r.report(ctx, approved); err != nil {
		return err
	}
	return r.execute(ctx, taskID, now)
}

// approvalModeOf separates a human approval from a policy auto-approval for the audit trail.
func approvalModeOf(approvedBy string) string {
	if strings.HasPrefix(approvedBy, "policy:") {
		return "policy"
	}
	if approvedBy == "read_only" {
		return "read_only"
	}
	return "admin"
}

// Reject records a refusal and reports it; nothing executes.
func (r *TaskRunner) Reject(ctx context.Context, taskID, actorEmail, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	task, err := r.Store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if task.InstallationID != r.instanceID() {
		return ErrTargetMismatch
	}
	if task.Status != StatusPendingApproval {
		return ErrApprovalNotAllowed
	}
	if strings.TrimSpace(actorEmail) == "" {
		return ErrApprovalActorRequired
	}
	updated, err := r.Store.TransitionTask(ctx, taskID, StatusPendingApproval, StatusRejected, func(t *Task) {
		t.ApprovedBy = "admin:" + actorEmail
		t.ApprovedAt = &now
		t.ApprovalMode = "admin"
		t.ResultSummary = reason
	}, now)
	if err != nil {
		return err
	}
	r.audit(ctx, "rejected", updated)
	return r.report(ctx, updated)
}

// execute runs an approved task exactly once. The transition to 'executing' is a
// compare-and-swap from 'approved', so a duplicate or concurrent call does nothing.
func (r *TaskRunner) execute(ctx context.Context, taskID string, now time.Time) error {
	// Last line of defence before a status changes: never start an unsupported action, and
	// never report it failed either — it simply stays pending/approved with an explicit error.
	if pre, gerr := r.Store.GetTask(ctx, taskID); gerr == nil && !ExecutableAction(pre.ActionType) {
		return ErrActionNotExecutable
	}
	executing, err := r.Store.TransitionTask(ctx, taskID, StatusApproved, StatusExecuting, func(t *Task) {
		t.StartedAt = &now
	}, now)
	if errors.Is(err, ErrTaskNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// Report 'executing' before running: Central rejects a terminal report that arrives from
	// a task it still believes is approved, and a crash mid-run then leaves it executing.
	if err := r.report(ctx, executing); err != nil {
		// Nothing has run yet, so hand it back to 'approved' for the next poll to retry.
		_, terr := r.Store.TransitionTask(ctx, taskID, StatusExecuting, StatusApproved, func(t *Task) {
			t.StartedAt = nil
		}, now)
		return errors.Join(err, terr)
	}
	if r.Executor == nil {
		_, err = r.Store.TransitionTask(ctx, taskID, StatusExecuting, StatusManualCheck, func(t *Task) {
			t.ResultSummary = "no executor configured"
		}, now)
		return err
	}
	summary, meta, execErr := r.Executor.Execute(ctx, executing)
	if pending, ok := errors.AsType[*UpgradePending](execErr); ok {
		// The updater accepted the bundle but has not finished. The task stays 'executing'
		// with the updater run id recorded, so startup reconciliation (which must not resume
		// it blindly) can match the updater's own terminal record later. Reporting success
		// here would claim an upgrade that has not been applied.
		_, err := r.Store.TransitionTask(ctx, taskID, StatusExecuting, StatusExecuting, func(t *Task) {
			t.UpdaterRunID = pending.UpdaterRunID
			t.ResultMeta = meta
			t.ResultSummary = "upgrade accepted; waiting for updater"
		}, now)
		return err
	}
	final := StatusSucceeded
	errorMessage := ""
	if execErr != nil {
		final = StatusFailed
		errorMessage = execErr.Error()
	}
	done, err := r.Store.TransitionTask(ctx, taskID, StatusExecuting, final, func(t *Task) {
		t.ResultSummary = summary
		t.ResultMeta = meta
		t.ErrorMessage = errorMessage
		t.FinishedAt = &now
	}, now)
	if err != nil {
		return err
	}
	switch final {
	case StatusSucceeded:
		r.audit(ctx, "executed", done)
	case StatusFailed:
		r.audit(ctx, "execution_failed", done)
	}
	return r.report(ctx, done)
}

// UpdateRunOutcome is what the local update_run history says about an upgrade task's run.
type UpdateRunOutcome struct {
	// Status is the update_run status: running, succeeded, rolled_back or failed.
	Status string
	// Trigger is what started the run; a rolled back "rollback" never left its version.
	Trigger string
	// DatabaseMigrated reports that the run applied migrations (or the row was left ambiguous).
	// A false flag is unknown, not "no": old history, old updaters and the Windows installer
	// record neither this nor DatabaseRestored.
	DatabaseMigrated bool
	// DatabaseRestored reports that the updater put the pre-update database back.
	DatabaseRestored bool
	// Reason is the run's own failure text.
	Reason string
	// BackupRef is the basename of the pre-upgrade backup, if the updater recorded one.
	BackupRef string
	// Recorded by native updates since 0.6.0. A run with none of the four is an old record.
	Step       string
	ReasonCode string
	// Recovered: the previous version answered ready again after the failure.
	Recovered bool
	// DataUnchanged: the applied migrations are the same and none started.
	DataUnchanged bool
}

// ErrUpgradeOutcomeUnknown means no update_run row could be found for a task, so nothing can
// be concluded about whether the upgrade ran.
var ErrUpgradeOutcomeUnknown = errors.New("no update run is recorded for this upgrade task")

// adviceRestored and adviceRollbackCancelled are the two meanings that are not task statuses.
const (
	adviceRestored          = "restored"
	adviceRollbackCancelled = "rollback_cancelled"
)

// stoppedBeforeMigrating matches the updater steps that run before the database is touched.
var stoppedBeforeMigrating = regexp.MustCompile(`^(backup migrations|install migrations): `)

// UpdateKind names the same verdict for the screens: ok, not_started, restored, check or help.
func UpdateKind(o UpdateRunOutcome) string {
	if o.Status == "succeeded" {
		return "ok"
	}
	switch updateAdvice(o) {
	case "", adviceRollbackCancelled:
		return "not_started"
	case adviceRestored:
		return "restored"
	case StatusManualRecovery:
		return "help"
	}
	return "check"
}

// updateAdvice is what a run that did not succeed leaves for the admin to do. It mirrors ownAdvice
// in web/src/lib/updateAdvice.ts; web/dev/update-advice-cases.json pins both.
func updateAdvice(o UpdateRunOutcome) string {
	// "running" included: the updater may have migrated and died before it finished the row.
	if o.Status != "rolled_back" && o.Status != "failed" {
		return StatusManualCheck
	}
	reason := strings.TrimSpace(o.Reason)
	lower := strings.ToLower(reason)
	backupFailed := strings.Contains(lower, "pre-update backup failed")
	recorded := o.Step != "" || o.ReasonCode != "" || o.Recovered || o.DataUnchanged
	// A manual rollback is judged as before: it has no steps.
	if recorded && o.Trigger != "rollback" {
		restoreFailed := !o.DatabaseRestored && (o.DatabaseMigrated || strings.Contains(lower, "db restore failed"))
		switch {
		case !o.Recovered || restoreFailed:
			return StatusManualRecovery
		case o.Step == "verify" || o.Step == "backup" || backupFailed:
			return "" // nothing was replaced
		case o.DatabaseRestored || o.DataUnchanged:
			return adviceRestored
		}
		return StatusManualCheck
	}
	switch {
	case backupFailed:
		return "" // nothing was replaced
	case !o.DatabaseRestored && (o.DatabaseMigrated || strings.Contains(lower, "db restore failed")):
		return StatusManualRecovery
	case o.Status == "failed":
		// The Windows installer migrates by itself and leaves no flags.
		if o.DatabaseRestored || strings.Contains(lower, "msi installation failed") ||
			strings.Contains(lower, "update verification failed") || strings.Contains(lower, "rolled back to ") {
			return StatusManualCheck
		}
		return ""
	case o.Trigger == "rollback":
		return adviceRollbackCancelled
	case o.DatabaseRestored || stoppedBeforeMigrating.MatchString(reason):
		return adviceRestored
	}
	return StatusManualCheck
}

// upgradeOutcome classifies one update_run row into a task status.
func upgradeOutcome(o UpdateRunOutcome) (status string, recovery bool) {
	if o.Status == "succeeded" {
		return StatusSucceeded, false
	}
	switch updateAdvice(o) {
	case StatusManualRecovery:
		return StatusManualRecovery, true
	case StatusManualCheck:
		return StatusManualCheck, false
	}
	return StatusFailed, false
}

// upgradeAdvice is what the task's error message tells the admin to do.
func upgradeAdvice(o UpdateRunOutcome) string {
	if o.Status == "succeeded" {
		return ""
	}
	switch updateAdvice(o) {
	case StatusManualRecovery:
		return "update did not complete cleanly after migrations ran; check the data, then restore from the pre-upgrade backup with the runbook"
	case StatusManualCheck:
		return "check the update history and the data before restoring anything"
	case adviceRestored:
		return "program and data are back on the previous version; no action needed"
	case adviceRollbackCancelled:
		return "the rollback did not happen; the server stays on its current version; do not restore a backup"
	}
	return ""
}

// FinalizeAsyncUpgrade resolves a task left 'executing' for an async upgrade once the updater
// reports a terminal status for its run. It is a compare-and-swap from executing, so a task
// that a restart already resolved is never rewritten, and it only acts when the stored updater
// run id matches the terminal record.
func (r *TaskRunner) FinalizeAsyncUpgrade(ctx context.Context, taskID, updaterRunID string, out UpdateRunOutcome, toVersion, errMessage string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if updaterRunID == "" {
		return false, errors.New("updater run id is required")
	}
	now := r.now()
	stored, err := r.Store.GetTask(ctx, taskID)
	if err != nil {
		return false, err
	}
	if stored.Status != StatusExecuting || stored.UpdaterRunID == "" || stored.UpdaterRunID != updaterRunID {
		return false, nil
	}
	final, recovery := upgradeOutcome(out)
	summary := "official upgrade applied"
	switch final {
	case StatusManualRecovery:
		summary = "official upgrade needs manual recovery"
	case StatusManualCheck:
		summary = "official upgrade needs a manual check"
	case StatusFailed:
		summary = "official upgrade failed"
	}
	done, err := r.Store.TransitionTask(ctx, taskID, StatusExecuting, final, func(t *Task) {
		t.ResultSummary = summary
		t.ErrorMessage = errMessage
		if advice := upgradeAdvice(out); advice != "" {
			t.ErrorMessage = strings.TrimPrefix(errMessage+"; "+advice, "; ")
		}
		t.FinishedAt = &now
		// The stored meta already carries update_run_id from the apply step; only add what
		// the updater's terminal record contributes, never overwrite the recorded run id.
		meta, _ := json.Marshal(map[string]string{"updater_run_id": updaterRunID, "to_version": toVersion})
		t.ResultMeta = mergeMeta(t.ResultMeta, meta)
		if recovery {
			// The runbook needs the restore point; the row keeps only its basename, and the
			// same value goes to Central inside the validated report meta.
			name := baseName(out.BackupRef)
			t.BackupRef = name
			meta, _ := json.Marshal(map[string]string{"backup_ref": name})
			t.ResultMeta = mergeMeta(t.ResultMeta, meta)
		}
	}, now)
	if err != nil {
		return false, err
	}
	switch final {
	case StatusSucceeded:
		r.audit(ctx, "executed", done)
	case StatusManualRecovery, StatusManualCheck, StatusFailed:
		r.audit(ctx, "execution_failed", done)
	}
	return true, r.report(ctx, done)
}

// mergeMeta overlays extra onto base, keeping base's other keys.
func mergeMeta(base, extra json.RawMessage) json.RawMessage {
	out := map[string]json.RawMessage{}
	_ = json.Unmarshal(base, &out)
	var more map[string]json.RawMessage
	_ = json.Unmarshal(extra, &more)
	maps.Copy(out, more)
	b, _ := json.Marshal(out)
	return b
}

// terminalStatus reports whether a task status ends the task's life.
func terminalStatus(status string) bool {
	switch status {
	case StatusSucceeded, StatusFailed, StatusRejected, StatusExpired, StatusCancelled,
		StatusManualCheck, StatusManualRecovery:
		return true
	}
	return false
}

func (r *TaskRunner) report(ctx context.Context, t Task) error {
	if r.Reporter == nil {
		return nil
	}
	if err := r.Reporter.Report(ctx, t); err != nil {
		return fmt.Errorf("report task %s: %w", t.TaskID, err)
	}
	if t.ReportedAt != nil || !terminalStatus(t.Status) {
		// Only a terminal outcome is stamped: an intermediate report (executing) must not
		// make the later terminal report look already delivered.
		return nil
	}
	// Stamp the report so the next poll does not send it again.
	reported := r.now()
	if err := r.Store.MarkReported(ctx, t.TaskID, reported); err != nil {
		return fmt.Errorf("mark task %s reported: %w", t.TaskID, err)
	}
	return nil
}

// retryPendingReports re-sends terminal tasks whose outcome never reached Central.
func (r *TaskRunner) retryPendingReports(ctx context.Context, now time.Time) error {
	if r.Reporter == nil {
		return nil
	}
	pending, err := r.Store.ListUnreportedTerminalTasks(ctx, r.instanceID(), now)
	if err != nil {
		return err
	}
	for _, t := range pending {
		if t.ReportAttempts >= MaxReportAttempts {
			// Exhausted: stop calling Central, keep the last reason on the row.
			continue
		}
		if err := r.report(ctx, t); err != nil {
			// Record the failure per task and keep going: one broken report must never stop
			// the rest of the poll or the other tasks' retries. A permanent rejection jumps
			// straight to the attempt ceiling so it is never retried again.
			attempts := t.ReportAttempts + 1
			if reportIsPermanent(err) {
				attempts = MaxReportAttempts
			}
			if rerr := r.Store.RecordReportFailure(ctx, t.TaskID, err.Error(), attempts, now); rerr != nil {
				slog.Warn("record report failure failed", "task_id", t.TaskID, "error", rerr)
			}
			if !reportIsPermanent(err) {
				slog.Warn("remote task report failed; will retry", "task_id", t.TaskID, "error", err, "attempt", t.ReportAttempts+1)
			}
			continue
		}
	}
	return nil
}

func (r *TaskRunner) reportBestEffort(ctx context.Context, taskID string, gateErr error) error {
	if gateErr != nil {
		return gateErr
	}
	if t, err := r.Store.GetTask(ctx, taskID); err == nil {
		return r.report(ctx, t)
	}
	return nil
}

// Run polls on a fixed interval until the context ends.
func (r *TaskRunner) Run(ctx context.Context, poll func(context.Context) ([]Task, error), every time.Duration) {
	if every <= 0 {
		every = time.Minute
	}
	// Manual refresh polls through the same source.
	r.mu.Lock()
	r.Poll = poll
	r.mu.Unlock()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		if poll != nil {
			if tasks, err := poll(ctx); err == nil {
				if err := r.PollOnce(ctx, tasks); err != nil && ctx.Err() == nil {
					slog.Warn("remote task poll failed", "error", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
