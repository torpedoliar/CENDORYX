package licenseserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/jackc/pgx/v5"
)

// This file implements the customer-scoped remote task queue (Item 258, Task 8). Every read
// and write is keyed by installation id, so a task can only ever be delivered to, reported by,
// or cancelled for its own installation. Execution stays on the MDM; nothing here runs a task.

const remoteTaskColumns = `id::text, installation_id::text, customer_id::text, action_type, params_json,
	requires_approval, status, COALESCE(proposed_by::text, ''), proposed_by_label, proposed_at,
	expires_at, delivered_at, window_start, window_end, decided_by_label, decided_at, started_at, finished_at,
	result_summary, result_meta, error_message, COALESCE(license_id::text, '')`

type remoteTaskScanner interface {
	Scan(dest ...any) error
}

func scanRemoteTask(sc remoteTaskScanner) (RemoteTask, error) {
	var t RemoteTask
	err := sc.Scan(&t.ID, &t.InstallationID, &t.CustomerID, &t.ActionType, &t.Params,
		&t.RequiresApproval, &t.Status, &t.ProposedBy, &t.ProposedByLabel, &t.ProposedAt,
		&t.ExpiresAt, &t.DeliveredAt, &t.WindowStart, &t.WindowEnd, &t.DecidedByLabel, &t.DecidedAt, &t.StartedAt, &t.FinishedAt,
		&t.ResultSummary, &t.ResultMeta, &t.ErrorMessage, &t.LicenseID)
	return t, err
}

func (s *PGStore) CreateRemoteTask(ctx context.Context, task RemoteTask, auditDetails map[string]any, now time.Time) (RemoteTask, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RemoteTask{}, err
	}
	defer tx.Rollback(ctx)
	list, err := s.createRemoteTaskTx(ctx, tx, task, auditDetails, now)
	if err != nil {
		return RemoteTask{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RemoteTask{}, err
	}
	return list, nil
}

// createRemoteTaskTx reuses createTaskTx so MemStore and PGStore stay in lockstep with tests.
func (s *PGStore) createRemoteTaskTx(ctx context.Context, tx pgx.Tx, task RemoteTask, auditDetails map[string]any, now time.Time) (RemoteTask, error) {
	var customerID, keyFP string
	if err := tx.QueryRow(ctx, `SELECT customer_id::text, key_fingerprint FROM license_installation WHERE id = $1::uuid`, task.InstallationID).
		Scan(&customerID, &keyFP); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RemoteTask{}, ErrNotFound
		}
		return RemoteTask{}, mapPGErr(err)
	}
	if task.CustomerID != "" && customerID != task.CustomerID {
		return RemoteTask{}, ErrCustomerMismatch
	}
	task.CustomerID = customerID
	task.ID = newUUIDString()
	task.ProposedAt = now.UTC()
	task.Status = TaskStatusPendingDelivery
	if _, err := tx.Exec(ctx, `INSERT INTO license_remote_task
		(id, installation_id, customer_id, action_type, params_json, requires_approval, status,
		 proposed_by, proposed_by_label, proposed_at, expires_at, window_start, window_end, updated_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::jsonb, $6, $7, NULLIF($8, '')::uuid, $9, $10, $11, $12, $13, $10)`,
		task.ID, task.InstallationID, task.CustomerID, task.ActionType, string(task.Params), task.RequiresApproval,
		task.Status, task.ProposedBy, task.ProposedByLabel, now, task.ExpiresAt, task.WindowStart, task.WindowEnd); err != nil {
		return RemoteTask{}, mapPGErr(err)
	}
	details := map[string]any{}
	for k, v := range auditDetails {
		details[k] = v
	}
	details["action_type"] = task.ActionType
	details["requires_approval"] = task.RequiresApproval
	details["expires_at"] = task.ExpiresAt
	if err := insertAuditTx(ctx, tx, now, "operator", task.ProposedBy, task.ProposedByLabel, "task.propose", "remote_task", task.ID, details); err != nil {
		return RemoteTask{}, err
	}
	// Operator-facing activity row; the MDM-facing trail stays separate.
	if _, err := tx.Exec(ctx, `INSERT INTO license_installation_activity
		(installation_id, customer_id, occurred_at, kind, summary, old_state, new_state, task_id)
		VALUES ($1::uuid, $2::uuid, $3, 'task', $4, '{}'::jsonb, $5::jsonb, $6::uuid)`,
		task.InstallationID, task.CustomerID, now, "Task "+task.ActionType+" proposed",
		string(mustJSON(map[string]any{"action_type": task.ActionType, "status": task.Status})), task.ID); err != nil {
		return RemoteTask{}, err
	}
	return task, nil
}

func (s *PGStore) ListRemoteTasks(ctx context.Context, instID string, now time.Time) ([]RemoteTask, error) {
	if err := s.expireRemoteTasks(ctx, instID, now); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+remoteTaskColumns+`
		FROM license_remote_task WHERE installation_id = $1::uuid
		ORDER BY proposed_at DESC, id DESC`, instID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RemoteTask{}
	for rows.Next() {
		t, err := scanRemoteTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// taskEndedUnsuccessfully reports the outcomes after which a license issued for the task must
// not stay behind. manual_check/manual_recovery are excluded: their outcome is unknown.
func taskEndedUnsuccessfully(status string) bool {
	switch status {
	case TaskStatusFailed, TaskStatusRejected, TaskStatusExpired, TaskStatusCancelled:
		return true
	}
	return false
}

// lockInstallationTx takes the installation row before any task or license row, the order
// check-in and the license changes use: what is read next cannot change underneath, and these
// paths cannot deadlock each other.
func lockInstallationTx(ctx context.Context, tx pgx.Tx, instID string) error {
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM license_installation WHERE id = $1::uuid FOR UPDATE`, instID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return mapPGErr(err)
}

// latestSetFormatTx is the format of the installation's newest license set, 0 without one.
func latestSetFormatTx(ctx context.Context, tx pgx.Tx, instID string) (format int, err error) {
	err = tx.QueryRow(ctx, `SELECT COALESCE((SELECT format_version FROM license_license_set
		WHERE installation_id = $1::uuid ORDER BY sequence DESC LIMIT 1), 0)`, instID).Scan(&format)
	return format, mapPGErr(err)
}

// discardTaskLicense removes the license a sync_license task issued when that task ended
// without success and the MDM never reported installing it. Left in place, a v2 server would
// still receive it at its next check-in. The caller holds lockInstallationTx, so a check-in
// cannot record the license as installed between the test and the delete.
func discardTaskLicense(ctx context.Context, tx pgx.Tx, taskID string, now time.Time) (discarded bool, err error) {
	var licenseID, instID string
	err = tx.QueryRow(ctx, `DELETE FROM license_issued l USING license_remote_task t, license_installation i
		WHERE t.id = $1::uuid AND l.id = t.license_id AND i.id = l.installation_id AND l.revoked_at IS NULL
			AND (i.installed_issued_at IS NULL OR i.installed_issued_at < l.issued_at)
		RETURNING l.id::text, l.installation_id::text`, taskID).Scan(&licenseID, &instID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, mapPGErr(err)
	}
	setFormat, err := latestSetFormatTx(ctx, tx, instID)
	if err != nil {
		return false, err
	}
	var latest *IssuedLicense
	var l IssuedLicense
	err = tx.QueryRow(ctx, `SELECT term, expires_at, revoked_at FROM license_issued WHERE installation_id = $1::uuid
		ORDER BY issued_at DESC, created_at DESC, (revoked_at IS NULL) DESC, id DESC LIMIT 1`, instID).Scan(&l.Term, &l.ExpiresAt, &l.RevokedAt)
	if err == nil {
		latest = &l
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return false, mapPGErr(err)
	}
	// A package server's state comes from its set, not from leftover license records.
	if setFormat < license.SetFormatVersion {
		if _, err := tx.Exec(ctx, `UPDATE license_installation SET license_state = $2, updated_at = $3 WHERE id = $1::uuid`,
			instID, computeAuthoritativeLicenseState(latest, now), now); err != nil {
			return false, mapPGErr(err)
		}
	}
	return true, insertAuditTx(ctx, tx, now, "system", "", "central", "license.discard", "license", licenseID, map[string]any{
		"installation_id": instID, "task_id": taskID,
	})
}

// expireRemoteTasks marks undelivered/unfinished proposals past their deadline as expired. It
// never touches a task that already reached a terminal state.
func (s *PGStore) expireRemoteTasks(ctx context.Context, instID string, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockInstallationTx(ctx, tx, instID); errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `UPDATE license_remote_task
		SET status = 'expired', updated_at = $2
		WHERE installation_id = $1::uuid AND expires_at <= $2
			AND status NOT IN ('succeeded', 'failed', 'rejected', 'expired', 'cancelled',
				'manual_check_required', 'manual_recovery_required')
		RETURNING id::text`, instID, now)
	if err != nil {
		return mapPGErr(err)
	}
	expired, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return mapPGErr(err)
	}
	for _, id := range expired {
		if _, err := discardTaskLicense(ctx, tx, id, now); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if len(expired) > 0 {
		if err := s.RecordAudit(ctx, AuditEntry{
			OccurredAt: now, ActorType: "system", ActorID: "", ActorLabel: "central",
			Action: "task.expired", TargetType: "installation", TargetID: instID,
			Details: mustJSON(map[string]any{"count": len(expired)}),
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *PGStore) CancelRemoteTask(ctx context.Context, instID, taskID, actorID, actorLabel string, now time.Time) (RemoteTask, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RemoteTask{}, err
	}
	defer tx.Rollback(ctx)
	if err := lockInstallationTx(ctx, tx, instID); err != nil {
		return RemoteTask{}, err
	}
	var t RemoteTask
	t, err = scanRemoteTask(tx.QueryRow(ctx, `SELECT `+remoteTaskColumns+`
		FROM license_remote_task WHERE id = $1::uuid AND installation_id = $2::uuid FOR UPDATE`, taskID, instID))
	if errors.Is(err, pgx.ErrNoRows) {
		return RemoteTask{}, ErrNotFound
	}
	if err != nil {
		return RemoteTask{}, mapPGErr(err)
	}
	if taskStatusTerminal(t.Status) {
		return RemoteTask{}, ErrTaskTerminal
	}
	if _, err := tx.Exec(ctx, `UPDATE license_remote_task SET status = 'cancelled', updated_at = $3
		WHERE id = $1::uuid AND installation_id = $2::uuid`, taskID, instID, now); err != nil {
		return RemoteTask{}, err
	}
	discarded, err := discardTaskLicense(ctx, tx, taskID, now)
	if err != nil {
		return RemoteTask{}, err
	}
	if discarded {
		t.LicenseID = ""
	}
	if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "task.cancel", "remote_task", taskID, map[string]any{
		"previous_status": t.Status, "installation_id": instID,
	}); err != nil {
		return RemoteTask{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RemoteTask{}, err
	}
	t.Status = TaskStatusCancelled
	return t, nil
}

// PollRemoteTasks returns the installation's own active tasks and marks delivered ones. Rows
// proposed for any other installation are not visible to this caller by construction.
func (s *PGStore) PollRemoteTasks(ctx context.Context, instID string, now time.Time) ([]RemoteTask, error) {
	if err := s.expireRemoteTasks(ctx, instID, now); err != nil {
		return nil, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT `+remoteTaskColumns+`
		FROM license_remote_task
		WHERE installation_id = $1::uuid AND expires_at > $2
			AND status IN ('pending_delivery', 'delivered', 'pending_customer_approval', 'approved')
		ORDER BY proposed_at ASC, id ASC
		FOR UPDATE`, instID, now)
	if err != nil {
		return nil, err
	}
	out := []RemoteTask{}
	for rows.Next() {
		t, err := scanRemoteTask(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE license_remote_task SET status = 'delivered', delivered_at = $2, updated_at = $2
		WHERE installation_id = $1::uuid AND status = 'pending_delivery' AND expires_at > $2`, instID, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Status == TaskStatusPendingDelivery {
			t := now
			out[i].Status = TaskStatusDelivered
			out[i].DeliveredAt = &t
		}
	}
	return out, nil
}

// TaskLicenseIssuer signs a bound v2 license for an approved sync_license task. Central passes
// its authority; the MDM verifies the result against its own keyring.
type TaskLicenseIssuer func(task RemoteTask, inst Installation) (IssuedLicense, error)

// ReportRemoteTask applies an installation report idempotently. A terminal task keeps its
// state; a repeated identical report is acknowledged without rewriting history. When a
// sync_license approval is first accepted, the license is issued in the same transaction and
// returned so the MDM can verify and apply it.
func (s *PGStore) ReportRemoteTask(ctx context.Context, report TaskReportRequest, now time.Time, issue TaskLicenseIssuer) (RemoteTask, *IssuedLicense, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RemoteTask{}, nil, err
	}
	defer tx.Rollback(ctx)
	if err := lockInstallationTx(ctx, tx, report.InstanceID); err != nil {
		return RemoteTask{}, nil, err
	}
	var t RemoteTask
	t, err = scanRemoteTask(tx.QueryRow(ctx, `SELECT `+remoteTaskColumns+`
		FROM license_remote_task WHERE id = $1::uuid AND installation_id = $2::uuid FOR UPDATE`,
		report.TaskID, report.InstanceID))
	if errors.Is(err, pgx.ErrNoRows) {
		return RemoteTask{}, nil, ErrNotFound
	}
	if err != nil {
		return RemoteTask{}, nil, mapPGErr(err)
	}
	if taskStatusTerminal(t.Status) {
		// Idempotent replay: the same terminal status is acknowledged (with the already-issued
		// license, if any) and never issues a second one. A different status is refused so a
		// stale or forged report cannot rewrite a finished task.
		if t.Status == report.Status {
			lic, lerr := s.issuedLicenseForTask(ctx, tx, report.TaskID, report.InstanceID)
			if lerr != nil {
				return RemoteTask{}, nil, lerr
			}
			return t, lic, nil
		}
		return RemoteTask{}, nil, ErrTaskTerminal
	}
	// Expiry is judged on the locked row before the same-status shortcut and before any
	// approval or execution transition, so a non-terminal task that ran past its deadline is
	// expired even by an idempotent-looking repeat instead of being acknowledged.
	if !now.Before(t.ExpiresAt) && report.Status != TaskStatusExpired {
		if err := expireTaskTx(ctx, tx, t, now); err != nil {
			return RemoteTask{}, nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return RemoteTask{}, nil, err
		}
		return RemoteTask{}, nil, ErrTaskExpired
	}
	// A repeat of the current status is an idempotent acknowledgement (the MDM retried after
	// a lost response). It changes nothing and returns any license already issued. The MDM
	// also repeats "approved" while executing, which is how it fetches that license.
	fetch := t.ActionType == TaskActionSyncLicense && t.Status == TaskStatusExecuting && report.Status == TaskStatusApproved
	if t.Status == report.Status || fetch {
		lic, lerr := s.issuedLicenseForTask(ctx, tx, report.TaskID, report.InstanceID)
		if lerr != nil {
			return RemoteTask{}, nil, lerr
		}
		if lic != nil && lic.RevokedAt != nil {
			lic = nil
		}
		return t, lic, nil
	}
	status, ok := taskTransitions(t.Status, report.Status, t.RequiresApproval)
	if !ok {
		return RemoteTask{}, nil, ErrTaskInvalidTransition
	}
	meta := sanitizeReportMeta(report.Meta)
	if _, err := tx.Exec(ctx, `UPDATE license_remote_task SET status = $3,
			result_summary = COALESCE(NULLIF($4, ''), result_summary), result_meta = $5::jsonb,
			error_message = COALESCE(NULLIF($6, ''), error_message),
			decided_by_label = CASE WHEN $3 IN ('approved', 'rejected') THEN $7 ELSE decided_by_label END,
			decided_at = CASE WHEN $3 IN ('approved', 'rejected') THEN $8 ELSE decided_at END,
			started_at = CASE WHEN $3 = 'executing' THEN COALESCE(started_at, $8) ELSE started_at END,
			finished_at = CASE WHEN $3 IN ('succeeded', 'failed', 'rejected', 'expired', 'cancelled',
				'manual_check_required', 'manual_recovery_required') THEN $8 ELSE finished_at END,
			updated_at = $8
		WHERE id = $1::uuid AND installation_id = $2::uuid`,
		report.TaskID, report.InstanceID, status, strings.TrimSpace(report.Summary), string(meta),
		strings.TrimSpace(report.Error), strings.TrimSpace(t.DecidedByLabel), now); err != nil {
		return RemoteTask{}, nil, err
	}
	prevStatus := t.Status
	t.Status = status
	t.ResultSummary = strings.TrimSpace(report.Summary)
	t.ResultMeta = meta
	t.ErrorMessage = strings.TrimSpace(report.Error)
	if action, ok := taskReportAudit[status]; ok {
		if err := insertAuditTx(ctx, tx, now, "installation", report.InstanceID, report.InstanceID, action, "remote_task", report.TaskID, map[string]any{
			"installation_id": report.InstanceID, "status": status, "action_type": t.ActionType,
		}); err != nil {
			return RemoteTask{}, nil, err
		}
	}

	// The first approved report of a sync_license task issues the license in this same
	// transaction: a crash or replay can never produce a second row, and the MDM receives the
	// signed file to verify against its keyring.
	var issued *IssuedLicense
	if status == TaskStatusApproved && t.ActionType == TaskActionSyncLicense {
		existing, lerr := s.issuedLicenseForTask(ctx, tx, t.ID, t.InstallationID)
		if lerr != nil {
			return RemoteTask{}, nil, lerr
		}
		setFormat, ferr := latestSetFormatTx(ctx, tx, t.InstallationID)
		if ferr != nil {
			return RemoteTask{}, nil, ferr
		}
		if existing != nil {
			issued = existing
		} else if setFormat < license.SetFormatVersion {
			// A v2 license on a package server would cover its packages, so none is issued.
			if issue == nil {
				return RemoteTask{}, nil, errors.New("sync_license approval requires a license issuer")
			}
			inst, ierr := s.installationTx(ctx, tx, t.InstallationID)
			if ierr != nil {
				return RemoteTask{}, nil, ierr
			}
			lic, ierr := issue(t, inst)
			if ierr != nil {
				return RemoteTask{}, nil, ierr
			}
			lic.ID = newUUIDString()
			lic.InstallationID = inst.ID
			lic.CreatedAt = now
			if _, err := tx.Exec(ctx, `INSERT INTO license_issued
				(id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, maintenance_until, signed_file, created_at)
				VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12)`,
				lic.ID, lic.InstallationID, lic.KeyID, lic.FormatVersion, lic.Seats, lic.Edition, lic.Term,
				lic.IssuedAt, lic.ExpiresAt, lic.MaintenanceUntil, string(lic.SignedFile), now); err != nil {
				return RemoteTask{}, nil, mapPGErr(err)
			}
			authState := computeAuthoritativeLicenseState(&lic, now)
			if _, err := tx.Exec(ctx, `UPDATE license_installation SET license_state = $2, updated_at = $3 WHERE id = $1::uuid`, inst.ID, authState, now); err != nil {
				return RemoteTask{}, nil, err
			}
			// The reference is a server-side column, never a field the MDM can write.
			if _, err := tx.Exec(ctx, `UPDATE license_remote_task SET license_id = $2::uuid, updated_at = $3
				WHERE id = $1::uuid`, t.ID, lic.ID, now); err != nil {
				return RemoteTask{}, nil, err
			}
			t.LicenseID = lic.ID
			issued = &lic
		}
	}

	if taskEndedUnsuccessfully(status) {
		discarded, derr := discardTaskLicense(ctx, tx, t.ID, now)
		if derr != nil {
			return RemoteTask{}, nil, derr
		}
		if discarded {
			t.LicenseID, issued = "", nil
		}
	}

	// Terminal transitions are mirrored into the customer-facing activity trail.
	if taskStatusTerminal(status) {
		oldRaw, _ := json.Marshal(map[string]string{"status": prevStatus})
		newRaw, _ := json.Marshal(map[string]string{"status": status})
		if _, err := tx.Exec(ctx, `INSERT INTO license_installation_activity
			(installation_id, customer_id, occurred_at, kind, summary, old_state, new_state, task_id)
			VALUES ($1::uuid, $2::uuid, $3, 'task', $4, $5::jsonb, $6::jsonb, $7::uuid)`,
			t.InstallationID, t.CustomerID, now, "Task "+t.ActionType+" "+status, string(oldRaw), string(newRaw), t.ID); err != nil {
			return RemoteTask{}, nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return RemoteTask{}, nil, err
	}
	return t, issued, nil
}

// sanitizeReportMeta keeps the installation's own report metadata but removes the
// server-internal license reference: an installation can never point a task at a license.
func sanitizeReportMeta(raw []byte) []byte {
	if len(raw) == 0 {
		return []byte("{}")
	}
	var meta map[string]json.RawMessage
	if json.Unmarshal(raw, &meta) != nil {
		return []byte("{}")
	}
	delete(meta, "license_id")
	out, err := json.Marshal(meta)
	if err != nil {
		return []byte("{}")
	}
	return out
}

// installationTx loads one installation inside a transaction.
func (s *PGStore) installationTx(ctx context.Context, tx pgx.Tx, instID string) (Installation, error) {
	var inst Installation
	err := tx.QueryRow(ctx, `SELECT id::text, customer_id::text, public_key, key_fingerprint FROM license_installation WHERE id = $1::uuid`, instID).
		Scan(&inst.ID, &inst.CustomerID, &inst.PublicKey, &inst.KeyFingerprint)
	if errors.Is(err, pgx.ErrNoRows) {
		return Installation{}, ErrNotFound
	}
	return inst, err
}

// querier is the read subset shared by pgxpool.Pool and pgx.Tx, so the license lookup is
// testable outside a transaction.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// issuedLicenseForTask returns the license previously issued for a task, read from the
// server-side reference. The lookup is restricted to the task's owning installation, so a
// caller that presents a foreign instance id gets nothing even with the right task id.
func (s *PGStore) issuedLicenseForTask(ctx context.Context, q querier, taskID, instID string) (*IssuedLicense, error) {
	var licenseID string
	if err := q.QueryRow(ctx, `SELECT COALESCE(t.license_id::text, '') FROM license_remote_task t
		WHERE t.id = $1::uuid AND t.installation_id = $2::uuid`, taskID, instID).Scan(&licenseID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, mapPGErr(err)
	}
	if licenseID == "" {
		return nil, nil
	}
	var lic IssuedLicense
	err := q.QueryRow(ctx, `SELECT l.id::text, l.installation_id::text, l.key_id, l.format_version, l.seats, l.edition, l.term, l.issued_at, l.expires_at,
			l.maintenance_until, l.signed_file, l.revoked_at, l.revoked_reason, l.created_at
		FROM license_issued l JOIN license_remote_task t ON t.installation_id = l.installation_id
		WHERE l.id = $1::uuid AND t.id = $2::uuid AND t.installation_id = $3::uuid`, licenseID, taskID, instID).
		Scan(&lic.ID, &lic.InstallationID, &lic.KeyID, &lic.FormatVersion, &lic.Seats, &lic.Edition, &lic.Term, &lic.IssuedAt, &lic.ExpiresAt,
			&lic.MaintenanceUntil, &lic.SignedFile, &lic.RevokedAt, &lic.RevokedReason, &lic.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &lic, err
}

// expireTaskTx marks one locked task expired, audits it, and records the activity row.
func expireTaskTx(ctx context.Context, tx pgx.Tx, t RemoteTask, now time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE license_remote_task SET status = 'expired', finished_at = $2, updated_at = $2
		WHERE id = $1::uuid`, t.ID, now); err != nil {
		return err
	}
	if err := insertAuditTx(ctx, tx, now, "system", "", "central", "task.expired", "remote_task", t.ID, map[string]any{
		"installation_id": t.InstallationID, "previous_status": t.Status, "action_type": t.ActionType,
	}); err != nil {
		return err
	}
	oldRaw, _ := json.Marshal(map[string]string{"status": t.Status})
	newRaw, _ := json.Marshal(map[string]string{"status": TaskStatusExpired})
	_, err := tx.Exec(ctx, `INSERT INTO license_installation_activity
		(installation_id, customer_id, occurred_at, kind, summary, old_state, new_state, task_id)
		VALUES ($1::uuid, $2::uuid, $3, 'task', $4, $5::jsonb, $6::jsonb, $7::uuid)`,
		t.InstallationID, t.CustomerID, now, "Task "+t.ActionType+" expired", string(oldRaw), string(newRaw), t.ID)
	if err != nil {
		return err
	}
	_, err = discardTaskLicense(ctx, tx, t.ID, now)
	return err
}

// taskReportTransitions is the closed state machine for installation reports. Only forward
// moves are accepted; nothing may revive a cancelled or expired task.
var taskReportTransitions = map[string]map[string]string{
	TaskStatusPendingDelivery: {TaskStatusDelivered: TaskStatusDelivered},
	TaskStatusDelivered: {TaskStatusPendingCustomerApprove: TaskStatusPendingCustomerApprove, TaskStatusRejected: TaskStatusRejected,
		TaskStatusExecuting: TaskStatusExecuting, TaskStatusExpired: TaskStatusExpired},
	TaskStatusPendingCustomerApprove: {TaskStatusApproved: TaskStatusApproved, TaskStatusRejected: TaskStatusRejected, TaskStatusExpired: TaskStatusExpired},
	TaskStatusApproved:               {TaskStatusExecuting: TaskStatusExecuting, TaskStatusRejected: TaskStatusRejected},
	TaskStatusExecuting: {TaskStatusSucceeded: TaskStatusSucceeded, TaskStatusFailed: TaskStatusFailed,
		TaskStatusManualCheckRequired: TaskStatusManualCheckRequired, TaskStatusManualRecoveryRequired: TaskStatusManualRecoveryRequired,
		TaskStatusExpired: TaskStatusExpired},
}

// taskTransitions applies the closure rules on top of the base table: a read-only action runs
// delivered -> executing without any approval state, while a mutating action must pass
// pending_customer_approval -> approved first.
func taskTransitions(current, reported string, requiresApproval bool) (string, bool) {
	next, ok := taskReportTransitions[current][reported]
	if !ok {
		return "", false
	}
	if !requiresApproval {
		switch next {
		case TaskStatusPendingCustomerApprove, TaskStatusApproved, TaskStatusRejected:
			return "", false
		}
		return next, true
	}
	if current == TaskStatusDelivered && next == TaskStatusExecuting {
		return "", false
	}
	return next, true
}

var taskReportAudit = map[string]string{
	TaskStatusPendingCustomerApprove: "task.pending_customer_approval",
	TaskStatusApproved:               "task.customer_approved",
	TaskStatusRejected:               "task.customer_rejected",
	TaskStatusSucceeded:              "task.succeeded",
	TaskStatusFailed:                 "task.failed",
	TaskStatusManualCheckRequired:    "task.manual_check_required",
	TaskStatusManualRecoveryRequired: "task.manual_recovery_required",
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}
