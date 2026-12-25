package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// IdempotencyKeyHeader names the client-chosen key that makes a dispatch safe to retry.
const IdempotencyKeyHeader = "Idempotency-Key"

// maxCommandBody bounds the dispatch body: 500 characters of text is at most 2000 bytes in
// UTF-8, plus a little JSON around it.
const maxCommandBody = 8 << 10

func registerCommandRoutes(mux *http.ServeMux, opts Options) {
	if opts.Commands == nil || opts.Auth == nil {
		return
	}
	const reason = "role cannot send device commands"
	mux.Handle("GET /v1/devices/{id}/commands", requireCap(opts, auth.CapDevicesRead, "role cannot read devices", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleListCommands(w, r, opts, s.TenantID)
	}))
	// The origin guard sits in front of the session so a cross-site request is dropped
	// before any credentialed work happens (ADR 0024).
	mux.Handle("POST /v1/devices/{id}/commands", requireWriteOrigin(requireCap(opts, auth.CapDevicesCommand, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleDispatchCommand(w, r, opts, s)
	}), opts))
	mux.Handle("POST /v1/commands/{id}/cancel", requireWriteOrigin(requireCap(opts, auth.CapDevicesCommand, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleCancelCommand(w, r, opts, s)
	}), opts))
}

type commandDTO struct {
	ID                  string         `json:"id"`
	DeviceID            string         `json:"device_id"`
	Type                string         `json:"type"`
	Payload             map[string]any `json:"payload"`
	Status              string         `json:"status"`
	IdempotencyKey      string         `json:"idempotency_key"`
	CreatedAt           string         `json:"created_at"`
	ExpiresAt           string         `json:"expires_at"`
	SentAt              *string        `json:"sent_at,omitempty"`
	AcknowledgedAt      *string        `json:"acknowledged_at,omitempty"`
	FinishedAt          *string        `json:"finished_at,omitempty"`
	CancelledAt         *string        `json:"cancelled_at,omitempty"`
	FailureReason       *string        `json:"failure_reason,omitempty"`
	CreatedByType       string         `json:"created_by_type"`
	CreatedByIdentifier string         `json:"created_by"`
}

type listCommandsResponse struct {
	Commands      []commandDTO `json:"commands"`
	NextPageToken string       `json:"next_page_token"`
}

type dispatchCommandRequest struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Confirm string `json:"confirm"`
	// ReleaseID names an explicit catalog release (install_app). Package+Channel is the
	// alternative (ADR 0015): the server resolves the newest release of that channel.
	ReleaseID string `json:"release_id"`
	Package   string `json:"package"`
	Channel   string `json:"channel"`
	// PushFile (push_file only): the upload response copied verbatim by the dashboard.
	PushName   string `json:"name"`
	PushSHA256 string `json:"sha256"`
	PushSize   *int64 `json:"size_bytes"`
	PushURL    string `json:"url"`
	// Password (reset_password only): the new screen-lock PIN/password. Write-only.
	Password string `json:"password"`
	// RetireOnWipe (wipe only): automatically retire the device once wipe succeeds.
	RetireOnWipe bool `json:"retire_on_wipe"`
}

func fmtTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

func toCommandDTO(c store.Command) commandDTO {
	payload := c.Payload
	if payload == nil || c.Type == store.CommandResetPassword {
		// The new password is write-only: no admin read ever returns it (ADR 0054).
		payload = map[string]any{}
	}
	return commandDTO{
		ID: c.ID, DeviceID: c.DeviceID, Type: c.Type, Payload: payload, Status: c.Status,
		IdempotencyKey: c.IdempotencyKey,
		CreatedAt:      c.CreatedAt.UTC().Format(time.RFC3339),
		ExpiresAt:      c.ExpiresAt.UTC().Format(time.RFC3339),
		SentAt:         fmtTime(c.SentAt), AcknowledgedAt: fmtTime(c.AcknowledgedAt),
		FinishedAt: fmtTime(c.FinishedAt), CancelledAt: fmtTime(c.CancelledAt),
		FailureReason: c.FailureReason, CreatedByType: c.CreatedByType, CreatedByIdentifier: c.CreatedByIdentifier,
	}
}

func invalid(w http.ResponseWriter, reason string) {
	writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: reason})
}

func deviceNotFound(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "device not found"})
}

// handleDispatchCommand queues one command. 201 for a new command, 200 when the
// Idempotency-Key replays an earlier identical request (the original is returned).
func handleDispatchCommand(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	deviceID := r.PathValue("id")
	if !ids.IsUUID(deviceID) {
		deviceNotFound(w)
		return
	}
	key := r.Header.Get(IdempotencyKeyHeader)
	if key == "" {
		invalid(w, "Idempotency-Key header is required")
		return
	}
	if !store.ValidIdempotencyKey(key) {
		invalid(w, "Idempotency-Key must be 1-128 visible ASCII characters")
		return
	}
	var req dispatchCommandRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, maxCommandBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		invalid(w, "body must be JSON with type and, depending on it, text or confirm")
		return
	}
	if dec.More() {
		invalid(w, "body must be a single JSON object")
		return
	}
	if req.RetireOnWipe && req.Type != store.CommandWipe {
		invalid(w, "retire_on_wipe is only allowed for wipe commands")
		return
	}
	if req.Type == store.CommandWipe {
		role, ok := auth.ParseRole(s.Role)
		if !ok || !role.Can(auth.CapDevicesRetire) {
			writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "role cannot wipe devices"})
			return
		}
	}
	switch req.Type {
	case store.CommandInstallApp:
		if !editionGate(opts, w, r, s, "app_catalog") {
			return
		}
	case store.CommandPushFile:
		if !editionGate(opts, w, r, s, "file_push") {
			return
		}
	}
	in := store.CommandInput{Text: req.Text, Confirm: req.Confirm, RetireOnWipe: req.RetireOnWipe, ReleaseID: req.ReleaseID, Package: req.Package, Password: req.Password}
	if req.Type == store.CommandPushFile {
		if req.PushSize == nil {
			invalid(w, "push_file requires the upload response fields (name, sha256, size_bytes, url)")
			return
		}
		in.PushFile = &store.CommandFilePush{Name: req.PushName, SHA256: req.PushSHA256, SizeBytes: *req.PushSize, URL: req.PushURL}
	}
	// install_app names a catalog release — explicitly by id, or by package+channel (ADR
	// 0015: the newest release of that lane) — and is resolved before validation so the
	// payload the agent receives carries the server-trusted package, hash and size.
	if req.Type == store.CommandInstallApp {
		if opts.Apps == nil {
			writeJSON(w, http.StatusNotImplemented, statusResponse{Status: "not_implemented", Reason: "app catalog is unavailable"})
			return
		}
		var release store.APKRelease
		var rerr error
		switch {
		case req.ReleaseID == "" && req.Package == "":
			invalid(w, "install_app requires release_id, or package together with channel")
			return
		case req.ReleaseID != "" && req.Package != "":
			invalid(w, "install_app takes release_id or package+channel, not both")
			return
		case req.ReleaseID != "":
			if !ids.IsUUID(req.ReleaseID) {
				invalid(w, "install_app requires release_id set to a catalog release UUID")
				return
			}
			release, rerr = opts.Apps.GetAPKRelease(r.Context(), s.TenantID, req.ReleaseID)
		default:
			channel := req.Channel
			if channel == "" {
				channel = "stable"
			}
			if channel != "pilot" && channel != "stable" {
				invalid(w, "channel must be pilot or stable")
				return
			}
			release, rerr = opts.Apps.GetLatestReleaseForChannel(r.Context(), s.TenantID, req.Package, channel)
		}
		if rerr != nil {
			if errors.Is(rerr, store.ErrReleaseNotFound) {
				writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "app release not found"})
				return
			}
			writeStoreError(w, "read app release", rerr)
			return
		}
		in.ReleaseID = release.ID
		in.Release = &store.CommandRelease{Package: release.Package, VersionCode: release.VersionCode,
			SHA256: release.SHA256, SizeBytes: release.SizeBytes}
	}
	if (req.Type == store.CommandUninstallApp || req.Type == store.CommandClearAppData) && req.Package == "" {
		invalid(w, req.Type+" requires package set to an application id")
		return
	}
	if req.Type == store.CommandRemoteSession {
		invalid(w, "use POST /v1/devices/{id}/remote-sessions to start a remote session")
		return
	}
	// Validate before touching the database so a malformed request costs nothing.
	if _, err := store.ValidateCommand(req.Type, in); err != nil {
		var ve *store.CommandValidationError
		if errors.As(err, &ve) {
			invalid(w, ve.Reason)
			return
		}
		writeStoreError(w, "validate command", err)
		return
	}
	// The digest passed validation, so it is safe as a file name. A device would only get
	// 404 for a file that was never uploaded.
	if req.Type == store.CommandPushFile && opts.APKDir != "" {
		st, err := os.Stat(filepath.Join(opts.APKDir, "files", s.TenantID, req.PushSHA256+".bin"))
		if err != nil || st.Size() != *req.PushSize {
			invalid(w, "push_file names a file that was not uploaded; upload it first")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	actor := store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID, Role: s.Role}
	cmd, created, err := opts.Commands.DispatchCommand(ctx, s.TenantID, deviceID, req.Type, in, key, actor, opts.Now())
	if err != nil {
		var ve *store.CommandValidationError
		switch {
		case errors.As(err, &ve):
			invalid(w, ve.Reason)
		case errors.Is(err, store.ErrForbidden):
			writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "role cannot wipe devices"})
		case errors.Is(err, store.ErrDeviceNotFound):
			deviceNotFound(w)
		case errors.Is(err, store.ErrDeviceRetired):
			writeJSON(w, http.StatusConflict, statusResponse{Status: "retired", Reason: "device is retired; enroll it again to command it"})
		case errors.Is(err, store.ErrWipeConfirmMismatch):
			invalid(w, "confirm must equal the device serial number or id")
		case errors.Is(err, store.ErrIdempotencyKeyReused):
			writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "Idempotency-Key was already used for a different command on this device"})
		default:
			writeStoreError(w, "dispatch command", err)
		}
		return
	}
	code := http.StatusCreated
	if !created {
		code = http.StatusOK
	}
	writeJSON(w, code, toCommandDTO(cmd))
}

func handleListCommands(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	deviceID := r.PathValue("id")
	if !ids.IsUUID(deviceID) {
		deviceNotFound(w)
		return
	}
	q := r.URL.Query()
	pageSize, err := parsePageSize(q.Get("page_size"))
	if err != nil {
		invalid(w, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := opts.Commands.ListCommands(ctx, tenantID, deviceID, pageSize, q.Get("page_token"))
	if err != nil {
		if errors.Is(err, store.ErrDeviceNotFound) {
			deviceNotFound(w)
			return
		}
		writeStoreError(w, "list commands", err)
		return
	}
	out := listCommandsResponse{Commands: make([]commandDTO, 0, len(page.Commands)), NextPageToken: page.NextToken}
	for _, c := range page.Commands {
		out.Commands = append(out.Commands, toCommandDTO(c))
	}
	writeJSON(w, http.StatusOK, out)
}

func handleCancelCommand(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !ids.IsUUID(id) {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "command not found"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	cmd, err := opts.Commands.CancelCommand(ctx, s.TenantID, id, store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}, opts.Now())
	if err != nil {
		switch {
		case errors.Is(err, store.ErrCommandNotFound):
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "command not found"})
		case errors.Is(err, store.ErrCommandNotCancellable):
			writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "only a queued command can be cancelled"})
		default:
			writeStoreError(w, "cancel command", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, toCommandDTO(cmd))
}
