package licenseserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

// Remote task routes (Item 258, Task 8). Operators propose, list, and cancel; installations
// poll and report over signed requests. Nothing here executes a task: the MDM owns execution
// after its own admin approves, which is a later phase.
func registerTaskRoutes(mux *http.ServeMux, opts Options) {
	mux.Handle("POST /v1/installations/{id}/tasks", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		instID := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(instID) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation id")
			return
		}
		var req struct {
			ActionType       string          `json:"action_type"`
			Params           json.RawMessage `json:"params"`
			RequiresApproval *bool           `json:"requires_approval"`
			ExpiresInMinutes int             `json:"expires_in_minutes"`
			Window           *struct {
				Start string `json:"start"`
				End   string `json:"end"`
			} `json:"window"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if !TaskActionAllowed(req.ActionType) {
			writeError(w, http.StatusBadRequest, "invalid_request", "action_type must be one of refresh_status, sync_license, backup_local, upgrade_official")
			return
		}
		now := opts.now()
		minutes := req.ExpiresInMinutes
		if minutes == 0 {
			minutes = 30
		}
		if minutes < 1 || minutes > 1440 {
			writeError(w, http.StatusBadRequest, "invalid_request", "expires_in_minutes must be between 1 and 1440")
			return
		}
		params, err := validateTaskParams(req.ActionType, req.Params)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		windowStart, windowEnd, err := parseTaskWindow(req.Window)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		requiresApproval := TaskActionMutates(req.ActionType)
		if !requiresApproval && req.RequiresApproval != nil && *req.RequiresApproval {
			// A read-only action never needs approval; asking for it is a schema mismatch.
			writeError(w, http.StatusBadRequest, "invalid_request", "refresh_status cannot require approval")
			return
		}
		inst, err := opts.Store.GetInstallation(r.Context(), instID, now)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "installation not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load installation")
			return
		}
		if req.ActionType == TaskActionSyncLicense && inst.LatestSetFormat >= license.SetFormatVersion {
			writeError(w, http.StatusConflict, "license_is_packaged", "this server is licensed by packages, which reach it at check-in; there is nothing to sync")
			return
		}
		if req.ActionType == TaskActionUpgradeOfficial {
			// Validate against a real, signed, eligible release before any task exists: an
			// upgrade task that could never be delivered is worse than an immediate refusal.
			if reason := validateUpgradeProposal(r.Context(), opts, inst, params, now); reason != "" {
				writeError(w, http.StatusBadRequest, "invalid_request", reason)
				return
			}
			if windowStart == nil || windowEnd == nil {
				writeError(w, http.StatusBadRequest, "invalid_request", "upgrade_official requires a maintenance window (window.start and window.end)")
				return
			}
		}
		task, err := opts.Store.CreateRemoteTask(r.Context(), RemoteTask{
			InstallationID:   inst.ID,
			CustomerID:       inst.CustomerID,
			ActionType:       req.ActionType,
			Params:           params,
			RequiresApproval: requiresApproval,
			ProposedBy:       actor.ID,
			ProposedByLabel:  actor.Email,
			ExpiresAt:        now.Add(time.Duration(minutes) * time.Minute),
			WindowStart:      windowStart,
			WindowEnd:        windowEnd,
		}, map[string]any{"customer_id": inst.CustomerID}, now)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "installation not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to create task")
			return
		}
		writeJSON(w, http.StatusCreated, task)
	})))
	mux.Handle("GET /v1/installations/{id}/tasks", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		instID := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(instID) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation id")
			return
		}
		if _, err := opts.Store.GetInstallation(r.Context(), instID, opts.now()); errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "installation not found")
			return
		}
		tasks, err := opts.Store.ListRemoteTasks(r.Context(), instID, opts.now())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list tasks")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
	}))
	mux.Handle("POST /v1/installations/{id}/tasks/{taskId}/cancel", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		instID := ids.Normalize(r.PathValue("id"))
		taskID := ids.Normalize(r.PathValue("taskId"))
		if !ids.IsUUID(instID) || !ids.IsUUID(taskID) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation or task id")
			return
		}
		task, err := opts.Store.CancelRemoteTask(r.Context(), instID, taskID, actor.ID, actor.Email, opts.now())
		switch {
		case errors.Is(err, ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "task not found")
		case errors.Is(err, ErrTaskTerminal):
			writeError(w, http.StatusConflict, "task_terminal", "task already finished and cannot be cancelled")
		case err != nil:
			writeError(w, http.StatusInternalServerError, "error", "failed to cancel task")
		default:
			writeJSON(w, http.StatusOK, task)
		}
	})))

	// Installation-facing signed endpoints (no operator session).
	mux.HandleFunc("POST /v1/installations/tasks/poll", func(w http.ResponseWriter, r *http.Request) {
		handleInstallationTaskPoll(w, r, opts)
	})
	mux.HandleFunc("POST /v1/installations/tasks/{taskId}/report", func(w http.ResponseWriter, r *http.Request) {
		handleInstallationTaskReport(w, r, opts)
	})
}

// validateTaskParams enforces a closed parameter schema per action. Unknown or oversized
// parameters are refused; backup_local takes no free-form input at all.
func validateTaskParams(action string, raw json.RawMessage) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		raw = []byte("{}")
	}
	if len(raw) > 4096 {
		return nil, errors.New("params must be <= 4096 bytes")
	}
	switch action {
	case TaskActionRefreshStatus, TaskActionBackupLocal:
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(raw, &probe); err != nil {
			return nil, errors.New("params must be a JSON object")
		}
		if len(probe) > 0 {
			return nil, errors.New(action + " takes no parameters")
		}
		return []byte("{}"), nil
	case TaskActionSyncLicense:
		var p TaskSyncLicenseParams
		if err := strictUnmarshal(raw, &p); err != nil {
			return nil, errors.New("sync_license params must be {seats, edition, term, months}")
		}
		p.Edition = strings.TrimSpace(p.Edition)
		p.Term = strings.TrimSpace(p.Term)
		if p.Seats < 1 || p.Seats > 1_000_000 {
			return nil, errors.New("sync_license seats must be 1..1000000")
		}
		if !license.Editions[p.Edition] || !license.Terms[p.Term] {
			return nil, errors.New("sync_license edition and term must be official values")
		}
		if p.Months <= 0 || p.Months > 120 {
			return nil, errors.New("sync_license months must be 1..120")
		}
		out, _ := json.Marshal(p)
		return out, nil
	case TaskActionUpgradeOfficial:
		var p struct {
			ReleaseID string `json:"release_id"`
		}
		if err := strictUnmarshal(raw, &p); err != nil {
			return nil, errors.New("upgrade_official params must be {release_id}")
		}
		if !ids.IsUUID(ids.Normalize(p.ReleaseID)) {
			return nil, errors.New("upgrade_official release_id must be a UUID")
		}
		out, _ := json.Marshal(map[string]string{"release_id": ids.Normalize(p.ReleaseID)})
		return out, nil
	default:
		return nil, errors.New("action_type must be one of the official actions")
	}
}

// validateUpgradeProposal returns "" when the release may be proposed, or the refusal reason.
// It reuses the exact delivery rules (product, yank, pin, signed manifest, entitlement) so a
// proposal can never name a release the installation would not be allowed to download.
func validateUpgradeProposal(ctx context.Context, opts Options, inst Installation, params json.RawMessage, now time.Time) string {
	var p struct {
		ReleaseID string `json:"release_id"`
	}
	if err := json.Unmarshal(params, &p); err != nil || !ids.IsUUID(ids.Normalize(p.ReleaseID)) {
		return "upgrade_official release_id must be a UUID"
	}
	rec, err := opts.Store.GetRelease(ctx, ids.Normalize(p.ReleaseID))
	if errors.Is(err, ErrNotFound) {
		return "release not found"
	}
	if err != nil {
		return "release could not be loaded"
	}
	if rec.Product != release.ProductCendoryx {
		return "release is not an official cendoryx release"
	}
	if rec.YankedAt != nil {
		return "release has been yanked"
	}
	if inst.PinnedVersion != "" {
		if c, ok := release.CompareSemver(rec.Version, inst.PinnedVersion); ok && c > 0 {
			return "release is above the installation's pinned version v" + inst.PinnedVersion
		}
	}
	kr := resolveReleaseKeys(opts)
	if kr.Len() == 0 {
		return "release verification keys are not configured"
	}
	lp, noLicReason := activeInstallationLicensePayload(inst)
	_, eligible, reason := checkReleaseRecordEntitlement(rec, inst.ServerVersion, lp, noLicReason, kr, now)
	if !eligible {
		return "release is not eligible: " + reason
	}
	return ""
}

// parseTaskWindow validates an optional maintenance window: both sides must be RFC3339 and
// the end must be after the start. A half-filled or inverted window is refused, never stored.
func parseTaskWindow(w *struct {
	Start string `json:"start"`
	End   string `json:"end"`
}) (start, end *time.Time, err error) {
	if w == nil {
		return nil, nil, nil
	}
	parse := func(raw, name string) (time.Time, error) {
		ts, perr := time.Parse(time.RFC3339, strings.TrimSpace(raw))
		if perr != nil {
			return time.Time{}, errors.New("window." + name + " must be RFC3339")
		}
		return ts.UTC(), nil
	}
	st, err := parse(w.Start, "start")
	if err != nil {
		return nil, nil, err
	}
	en, err := parse(w.End, "end")
	if err != nil {
		return nil, nil, err
	}
	if !en.After(st) {
		return nil, nil, errors.New("window.end must be after window.start")
	}
	return &st, &en, nil
}

// strictUnmarshal refuses unknown fields so params cannot smuggle extra instructions.
func strictUnmarshal(raw []byte, dst any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

// verifiedInstallation loads the installation for a signed request and proves key ownership.
func verifiedInstallation(w http.ResponseWriter, r *http.Request, opts Options, requestInstanceID, requestFingerprint string) (Installation, bool) {
	instID := ids.Normalize(requestInstanceID)
	inst, err := opts.Store.GetInstallation(r.Context(), instID, opts.now())
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "unknown installation")
		return Installation{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "installation lookup failed")
		return Installation{}, false
	}
	if !strings.EqualFold(requestFingerprint, inst.KeyFingerprint) {
		writeError(w, http.StatusUnauthorized, "invalid_signature", "installation public key fingerprint does not match registered identity")
		return Installation{}, false
	}
	return inst, true
}

func handleInstallationTaskPoll(w http.ResponseWriter, r *http.Request, opts Options) {
	var req TaskPollRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	req.InstanceID = ids.Normalize(req.InstanceID)
	req.KeyFingerprint = strings.ToLower(strings.TrimSpace(req.KeyFingerprint))
	inst, ok := verifiedInstallation(w, r, opts, req.InstanceID, req.KeyFingerprint)
	if !ok {
		return
	}
	now := opts.now()
	if err := VerifyTaskPoll(req, inst.PublicKey, now); err != nil {
		writeError(w, http.StatusUnauthorized, "invalid_signature", err.Error())
		return
	}
	tasks, err := opts.Store.PollRemoteTasks(r.Context(), inst.ID, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "failed to poll tasks")
		return
	}
	resp := TaskPollResponse{Tasks: tasks, PolledAt: now}
	if err := opts.Authority.SignTaskPollResponse(req, &resp); err != nil {
		writeError(w, http.StatusInternalServerError, "error", "could not sign task poll response")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func handleInstallationTaskReport(w http.ResponseWriter, r *http.Request, opts Options) {
	taskID := ids.Normalize(r.PathValue("taskId"))
	if !ids.IsUUID(taskID) {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid task id")
		return
	}
	var req TaskReportRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	req.InstanceID = ids.Normalize(req.InstanceID)
	req.TaskID = taskID
	req.KeyFingerprint = strings.ToLower(strings.TrimSpace(req.KeyFingerprint))
	inst, ok := verifiedInstallation(w, r, opts, req.InstanceID, req.KeyFingerprint)
	if !ok {
		return
	}
	now := opts.now()
	if err := VerifyTaskReport(req, inst.PublicKey, now); err != nil {
		writeError(w, http.StatusUnauthorized, "invalid_signature", err.Error())
		return
	}
	if !reportStatusAllowed(req.Status) {
		writeError(w, http.StatusBadRequest, "invalid_request", "status is not a reportable task status")
		return
	}
	if len(req.Summary) > 500 || len(req.Error) > 500 || len(req.Meta) > 4096 {
		writeError(w, http.StatusBadRequest, "invalid_request", "summary/error must be <= 500 chars and meta <= 4096 bytes")
		return
	}
	// Report metadata is a narrow allowlist: a backup result may name its status, size,
	// checksum and time, never the archive path or its contents. Anything outside the list is
	// refused outright rather than silently stripped, so a probing client learns the rule.
	if err := validateReportMeta(req.Meta); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	task, issued, err := opts.Store.ReportRemoteTask(r.Context(), req, now, opts.taskLicenseIssuer())
	switch {
	case errors.Is(err, ErrNotFound):
		// A task belonging to another installation also lands here: never confirm existence.
		writeError(w, http.StatusNotFound, "not_found", "task not found for this installation")
		return
	case errors.Is(err, ErrTaskExpired):
		writeError(w, http.StatusConflict, "task_expired", "task expired before this report and was not applied")
		return
	case errors.Is(err, ErrTaskTerminal), errors.Is(err, ErrTaskInvalidTransition):
		writeError(w, http.StatusConflict, "invalid_transition", err.Error())
		return
	case err != nil:
		slog.Error("record task report failed", "error", err)
		writeError(w, http.StatusInternalServerError, "error", "failed to record task report")
		return
	}
	// Installation authentication proves the server's key, not that a human approved
	// anything: the response only reflects the stored decision, and the MDM must still verify
	// the license against its own keyring and only act after its local admin approval controls
	// (Tasks 9-10) are in place. This endpoint never triggers execution or rollout.
	resp := TaskReportResponse{Task: task, ReportedAt: now}
	if issued != nil {
		resp.License = issued.SignedFile
	}
	if err := opts.Authority.SignTaskReportResponse(req, &resp); err != nil {
		writeError(w, http.StatusInternalServerError, "error", "could not sign task report response")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// taskLicenseIssuer signs a bound v2 license when a sync_license approval is accepted. The
// MDM verifies the returned file against its own keyring before applying it.
func (o Options) taskLicenseIssuer() TaskLicenseIssuer {
	if o.Authority == nil {
		return nil
	}
	return func(task RemoteTask, inst Installation) (IssuedLicense, error) {
		var p TaskSyncLicenseParams
		if len(task.Params) == 0 || json.Unmarshal(task.Params, &p) != nil {
			return IssuedLicense{}, errors.New("sync_license task has no valid parameters")
		}
		lf, raw, keyID, err := o.Authority.SignLicenseV2(inst.ID, inst.KeyFingerprint, p.Seats, p.Edition, p.Term, p.Months, 0, time.Now().UTC())
		if err != nil {
			return IssuedLicense{}, err
		}
		return IssuedLicense{
			InstallationID: inst.ID, KeyID: keyID, FormatVersion: 2, Seats: lf.License.Seats,
			Edition: lf.License.Edition, Term: lf.License.Term, IssuedAt: lf.License.IssuedAt,
			ExpiresAt: lf.License.ExpiresAt, MaintenanceUntil: lf.License.MaintenanceUntil, SignedFile: raw,
		}, nil
	}
}

// reportMetaAllowed is the closed allowlist of report metadata keys: backup result metadata
// and the narrow upgrade correlation (which update_run row, which updater run, which version).
var reportMetaAllowed = map[string]bool{
	"backup_run_id":  true,
	"status":         true,
	"file_name":      true,
	"size_bytes":     true,
	"sha256":         true,
	"finished_at":    true,
	"update_run_id":  true,
	"updater_run_id": true,
	"to_version":     true,
	"backup_ref":     true,
}

// backupReportStatuses are the only statuses a backup result may report.
var backupReportStatuses = map[string]bool{"running": true, "succeeded": true, "failed": true}

// validateReportMeta refuses any metadata key outside the allowlist and checks every allowed
// value's type and shape. Path-like file names, nested objects/arrays, wrong scalars and
// malformed hashes/timestamps are rejected outright rather than sanitized, so a probing client
// learns the rule and nothing internal (paths, archive contents, raw errors) reaches the
// console through a report.
func validateReportMeta(raw json.RawMessage) error {
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return nil
	}
	var meta map[string]json.RawMessage
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if err := dec.Decode(&meta); err != nil {
		return errors.New("meta must be a JSON object")
	}
	for key, value := range meta {
		if !reportMetaAllowed[key] {
			return errors.New("meta field is not permitted: " + key)
		}
		if err := validateReportMetaValue(key, value); err != nil {
			return err
		}
	}
	return nil
}

// scalarString decodes a JSON string and rejects objects/arrays/numbers/null.
func scalarString(value json.RawMessage) (string, bool) {
	var s string
	if len(value) == 0 || value[0] != '"' || json.Unmarshal(value, &s) != nil {
		return "", false
	}
	return s, true
}

// scalarInt decodes a JSON integer (no fraction, no quotes, no nested object).
func scalarInt(value json.RawMessage) (int64, bool) {
	var n json.Number
	if len(value) == 0 || json.Unmarshal(value, &n) != nil || strings.ContainsAny(string(value), `".{[]`) {
		return 0, false
	}
	i, err := n.Int64()
	if err != nil {
		return 0, false
	}
	return i, true
}

func validateReportMetaValue(key string, value json.RawMessage) error {
	bad := errors.New("meta field has an invalid type or shape: " + key)
	switch key {
	case "status":
		s, ok := scalarString(value)
		if !ok || !backupReportStatuses[s] {
			return bad
		}
	case "backup_run_id":
		s, ok := scalarString(value)
		if !ok || !ids.IsUUID(ids.Normalize(s)) {
			return bad
		}
	case "file_name":
		s, ok := scalarString(value)
		if !ok {
			return bad
		}
		// A bare basename only: no separators, no "." / "..", bounded length.
		if strings.ContainsAny(s, `/\`) || s == "." || s == ".." || len(s) > 128 {
			return bad
		}
	case "sha256":
		s, ok := scalarString(value)
		if !ok {
			return bad
		}
		if s != "" {
			if len(s) != 64 || !isLowerHex(strings.ToLower(s)) {
				return bad
			}
		}
	case "size_bytes":
		n, ok := scalarInt(value)
		if !ok || n < 0 {
			return bad
		}
	case "finished_at":
		s, ok := scalarString(value)
		if !ok {
			return bad
		}
		if s != "" {
			if _, err := time.Parse(time.RFC3339, s); err != nil {
				return bad
			}
		}
	case "update_run_id":
		// The local public.update_run id is a UUID; anything else cannot be a real run.
		s, ok := scalarString(value)
		if !ok || !ids.IsUUID(ids.Normalize(s)) {
			return bad
		}
	case "updater_run_id":
		// The updater daemon's own id: opaque but bounded, single token, no path.
		s, ok := scalarString(value)
		if !ok || len(s) > 128 || strings.ContainsAny(s, `/\`) {
			return bad
		}
	case "backup_ref":
		// The pre-upgrade dump's basename, never a path: same rule as file_name.
		s, ok := scalarString(value)
		if !ok || strings.ContainsAny(s, `/\`) || s == "." || s == ".." || len(s) > 128 {
			return bad
		}
	case "to_version":
		// A version string, never a path or free text: bounded printable token.
		s, ok := scalarString(value)
		if !ok || len(s) > 64 || strings.ContainsAny(s, `/\ `) {
			return bad
		}
		for _, c := range s {
			if !(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && c != '.' && c != '-' && c != '+' {
				return bad
			}
		}
	}
	return nil
}

// reportStatusAllowed lists the statuses an installation may report. Central sets approved and
// terminal states itself through its own transitions.
func reportStatusAllowed(status string) bool {
	switch status {
	case TaskStatusDelivered, TaskStatusPendingCustomerApprove, TaskStatusApproved,
		TaskStatusExecuting, TaskStatusSucceeded, TaskStatusFailed, TaskStatusRejected,
		TaskStatusExpired, TaskStatusManualCheckRequired, TaskStatusManualRecoveryRequired:
		return true
	}
	return false
}

var _ = strconv.Atoi
