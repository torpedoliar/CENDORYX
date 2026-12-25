package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// Device command lifecycle (ADR 0028, migrations/0006_device_command.sql).
//
//	queued -> sent -> acknowledged -> succeeded | failed
//	queued -> cancelled            (admin, this package)
//	queued | sent | acknowledged -> expired (delivery pipeline, not built yet)
//
// Dispatch (-> queued) and cancel (queued -> cancelled) are the admin half and live here; the
// agent half (claim -> sent, ack -> succeeded/failed) lives in agent.go (ADR 0034).

// Command types accepted by the MVP.
const (
	CommandLock          = "lock"
	CommandReboot        = "reboot"
	CommandMessage       = "message"
	CommandWipe          = "wipe"
	CommandInstallApp    = "install_app"
	CommandUninstallApp  = "uninstall_app"
	CommandClearAppData  = "clear_app_data"
	CommandPushFile      = "push_file"
	CommandRemoteSession = "remote_session"
	// CommandRing sounds the device alarm at full volume for a short, fixed time so a
	// misplaced handset can be found on the floor (vision §5 "bunyikan alarm").
	CommandRing = "ring"
	// CommandResetPassword sets a new screen-lock PIN/password with the reset token the agent
	// armed at enrollment (ADR 0054). The password is scrubbed once the command finishes.
	CommandResetPassword = "reset_password"
	// CommandResumeKiosk clears an active admin-PIN pause and returns the device to kiosk.
	CommandResumeKiosk = "resume_kiosk"
)

// Bounds of a reset_password value: at least 4 characters (a PIN), at most 64.
const (
	MinResetPasswordLength = 4
	MaxResetPasswordLength = 64
)

// MaxCommandPackageLength bounds the package name of an app command, counted in characters.
const MaxCommandPackageLength = 200

// MaxCommandMessageLength bounds the text of a message command, counted in characters.
const MaxCommandMessageLength = 500

// MaxIdempotencyKeyLength bounds the client-chosen idempotency key.
const MaxIdempotencyKeyLength = 128

// CommandTTL is how long a queued command stays deliverable before it is due to expire.
const CommandTTL = 24 * time.Hour

var (
	ErrDeviceNotFound  = errors.New("device not found")
	ErrCommandNotFound = errors.New("command not found")
	// ErrCommandNotCancellable is returned when the command has left the queued state (or its
	// expiry has passed); cancelling then would race the agent, so it is refused.
	ErrCommandNotCancellable = errors.New("command is no longer queued")
	// ErrWipeConfirmMismatch means the confirm field named neither the serial nor the id of
	// the target device. It is checked here, against the database row, not only in the UI.
	ErrWipeConfirmMismatch = errors.New("wipe confirmation does not match the device")
	// ErrIdempotencyKeyReused means the key was already used for this device with a different
	// type or payload. Replaying it must not silently return a command the caller did not ask for.
	ErrIdempotencyKeyReused = errors.New("idempotency key was already used for a different command")
)

// CommandValidationError reports a malformed dispatch request (HTTP 400).
type CommandValidationError struct{ Reason string }

func (e *CommandValidationError) Error() string { return "invalid command: " + e.Reason }

func invalidCommand(reason string) error { return &CommandValidationError{Reason: reason} }

// CommandRelease is the trusted catalog metadata an install_app payload carries to the
// agent: the handler resolves it from the release id, so the agent never has to trust a
// client-supplied package or hash.
// CommandFilePush is the trusted file-push metadata: the admin copies it from the upload
// response; the agent re-verifies the SHA-256 while downloading.
type CommandFilePush struct {
	Name      string
	SHA256    string
	SizeBytes int64
	URL       string
}

const (
	MinRemoteIdleSeconds = 30
	MaxRemoteIdleSeconds = 1800
)

type CommandRemoteSessionPayload struct {
	SessionID      string
	MaxIdleSeconds int
}

type CommandRelease struct {
	Package     string
	VersionCode int64
	SHA256      string
	SizeBytes   int64
}

// CommandInput is what an admin asks for. Confirm is only meaningful for wipe and is never
// stored: it proves intent at dispatch time, it is not part of what the agent executes.
type CommandInput struct {
	// ReleaseID (install_app only): the catalog release the handler resolves into Release.
	ReleaseID string
	Release   *CommandRelease
	// Package (uninstall_app and clear_app_data only) names the target application id.
	Package string
	// PushFile (push_file only) names the file, its digest, size and its agent URL; the
	// dispatcher passes through the upload response, the DB shape check pins the shape.
	PushFile *CommandFilePush
	// RemoteSession (remote_session only) names the relay session id and idle timeout.
	RemoteSession *CommandRemoteSessionPayload

	Text         string // message only
	Confirm      string // wipe only: the device serial number or id
	RetireOnWipe bool   // wipe only: auto-retire device when wipe acks succeeded
	// Password (reset_password only): the new screen-lock PIN/password. It lives in the
	// command row only until the command finishes, never in the audit trail or API reads.
	Password string
}

// Command is the stored command as the dashboard reads it.
type Command struct {
	ID                  string
	TenantID            string
	DeviceID            string
	Type                string
	Payload             map[string]any
	Status              string
	IdempotencyKey      string
	CreatedAt           time.Time
	ExpiresAt           time.Time
	SentAt              *time.Time
	AcknowledgedAt      *time.Time
	FinishedAt          *time.Time
	CancelledAt         *time.Time
	FailureReason       *string
	CreatedByType       string
	CreatedByIdentifier string
	CreatedByAdminID    *string
}

// CommandPage carries one page plus an opaque next token.
type CommandPage struct {
	Commands  []Command
	NextToken string
}

// CommandStore is the narrow interface the HTTP layer needs for device commands.
type CommandStore interface {
	// DispatchCommand queues a command. created is false when the idempotency key was
	// already used for the same request; the original command is then returned unchanged
	// and no second audit row is written.
	DispatchCommand(ctx context.Context, tenantID, deviceID, commandType string, in CommandInput, idempotencyKey string, actor AuditActor, now time.Time) (cmd Command, created bool, err error)
	ListCommands(ctx context.Context, tenantID, deviceID string, pageSize int, pageToken string) (CommandPage, error)
	CancelCommand(ctx context.Context, tenantID, commandID string, actor AuditActor, now time.Time) (Command, error)
}

// ValidIdempotencyKey accepts 1..128 visible ASCII characters (no spaces or controls).
func ValidIdempotencyKey(key string) bool {
	if len(key) == 0 || len(key) > MaxIdempotencyKeyLength {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

var pushSHARe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ValidateCommand checks the request shape and returns the payload that will be stored.
// The wipe confirmation can only be compared with the device once the row is read, so here
// it must merely be present.
func ValidateCommand(commandType string, in CommandInput) (map[string]any, error) {
	if in.Password != "" && commandType != CommandResetPassword {
		return nil, invalidCommand("password is only allowed for reset_password commands")
	}
	if in.RetireOnWipe && commandType != CommandWipe {
		return nil, invalidCommand("retire_on_wipe is only allowed for wipe commands")
	}
	switch commandType {
	case CommandLock, CommandReboot, CommandRing, CommandResumeKiosk:
		if in.Text != "" {
			return nil, invalidCommand("text is only allowed for message commands")
		}
		if in.Confirm != "" {
			return nil, invalidCommand("confirm is only allowed for wipe commands")
		}
		return map[string]any{}, nil
	case CommandResetPassword:
		if in.Text != "" || in.Confirm != "" {
			return nil, invalidCommand("text and confirm are not allowed for reset_password")
		}
		n := utf8.RuneCountInString(in.Password)
		if !utf8.ValidString(in.Password) || n < MinResetPasswordLength || n > MaxResetPasswordLength ||
			strings.TrimSpace(in.Password) != in.Password || strings.ContainsRune(in.Password, 0) {
			return nil, invalidCommand(fmt.Sprintf("reset_password requires password of %d to %d characters without surrounding spaces", MinResetPasswordLength, MaxResetPasswordLength))
		}
		return map[string]any{"password": in.Password}, nil
	case CommandMessage:
		if in.Confirm != "" {
			return nil, invalidCommand("confirm is only allowed for wipe commands")
		}
		if strings.TrimSpace(in.Text) == "" {
			return nil, invalidCommand("message text is required")
		}
		if !utf8.ValidString(in.Text) {
			return nil, invalidCommand("message text must be valid UTF-8")
		}
		if utf8.RuneCountInString(in.Text) > MaxCommandMessageLength {
			return nil, invalidCommand(fmt.Sprintf("message text must be at most %d characters", MaxCommandMessageLength))
		}
		if strings.ContainsRune(in.Text, 0) {
			return nil, invalidCommand("message text must not contain NUL")
		}
		return map[string]any{"text": in.Text}, nil
	case CommandWipe:
		if in.Text != "" {
			return nil, invalidCommand("text is only allowed for message commands")
		}
		if strings.TrimSpace(in.Confirm) == "" {
			return nil, invalidCommand("wipe requires confirm set to the device serial number or id")
		}
		if in.RetireOnWipe {
			return map[string]any{"retire_on_wipe": true}, nil
		}
		return map[string]any{}, nil
	case CommandInstallApp:
		if in.Text != "" || in.Confirm != "" {
			return nil, invalidCommand("text and confirm are not allowed for install_app")
		}
		if !ids.IsUUID(in.ReleaseID) {
			return nil, invalidCommand("install_app requires release_id set to a catalog release UUID")
		}
		if in.Release == nil {
			return nil, invalidCommand("install_app release could not be resolved")
		}
		// The agent gets everything it needs to fetch and verify the build in one payload.
		return map[string]any{
			"release_id":   ids.Normalize(in.ReleaseID),
			"package":      in.Release.Package,
			"version_code": in.Release.VersionCode,
			"sha256":       in.Release.SHA256,
			"size_bytes":   in.Release.SizeBytes,
			"url":          "/v1/agent/apps/" + ids.Normalize(in.ReleaseID) + "/apk",
		}, nil
	case CommandUninstallApp, CommandClearAppData:
		if in.Text != "" || in.Confirm != "" {
			return nil, invalidCommand("text and confirm are not allowed for " + commandType)
		}
		pkg := strings.TrimSpace(in.Package)
		if len(pkg) < 1 || len(pkg) > MaxCommandPackageLength {
			return nil, invalidCommand(commandType + " requires package set to an application id (1..200 characters)")
		}
		if commandType == CommandClearAppData && strings.EqualFold(pkg, "id.cendoryx.agent") {
			return nil, invalidCommand("clear_app_data cannot target id.cendoryx.agent")
		}
		return map[string]any{"package": pkg}, nil
	case CommandPushFile:
		if in.Text != "" || in.Confirm != "" || in.PushFile == nil {
			return nil, invalidCommand("push_file requires the upload response fields (name, sha256, size_bytes, url)")
		}
		f := in.PushFile
		name := strings.TrimSpace(f.Name)
		if len(name) < 1 || len(name) > MaxCommandPackageLength || !utf8.ValidString(name) || strings.ContainsAny(name, "/\\\x00") {
			return nil, invalidCommand("push_file name must be 1..200 characters without path separators")
		}
		// The same shape command_payload_shape_check enforces, and the url must be the file's own.
		if !pushSHARe.MatchString(f.SHA256) || f.SizeBytes <= 0 || f.URL != "/v1/agent/files/"+f.SHA256 {
			return nil, invalidCommand("push_file requires the upload response fields (name, sha256, size_bytes, url)")
		}
		return map[string]any{"name": name, "sha256": f.SHA256, "size_bytes": f.SizeBytes, "url": f.URL}, nil
	case CommandRemoteSession:
		if in.Text != "" || in.Confirm != "" || in.RemoteSession == nil {
			return nil, invalidCommand("remote_session requires session_id and max_idle_seconds")
		}
		sid := strings.TrimSpace(in.RemoteSession.SessionID)
		if !ids.IsUUID(sid) {
			return nil, invalidCommand("remote_session session_id must be a UUID")
		}
		idle := in.RemoteSession.MaxIdleSeconds
		if idle < MinRemoteIdleSeconds || idle > MaxRemoteIdleSeconds {
			return nil, invalidCommand(fmt.Sprintf("remote_session max_idle_seconds must be between %d and %d", MinRemoteIdleSeconds, MaxRemoteIdleSeconds))
		}
		return map[string]any{"session_id": ids.Normalize(sid), "max_idle_seconds": idle}, nil
	case "":
		return nil, invalidCommand("type is required")
	default:
		return nil, invalidCommand("type must be lock, reboot, ring, resume_kiosk, message, wipe, reset_password, install_app, uninstall_app, clear_app_data, push_file or remote_session")
	}
}

// wipeConfirmed compares the confirmation with the device: its exact serial number, or its
// id (UUIDs compare case-insensitively).
func wipeConfirmed(confirm, deviceID string, serial *string) bool {
	c := strings.TrimSpace(confirm)
	if serial != nil && c == *serial {
		return true
	}
	return ids.IsUUID(c) && ids.Normalize(c) == deviceID
}

const commandColumns = "id::text, tenant_id::text, device_id::text, command_type, payload, status, idempotency_key, " +
	"created_at, expires_at, sent_at, acknowledged_at, finished_at, cancelled_at, failure_reason, " +
	"created_by_type, created_by_identifier, created_by_admin_id::text"

func scanCommand(row pgx.Row) (Command, error) {
	var c Command
	var raw []byte
	err := row.Scan(&c.ID, &c.TenantID, &c.DeviceID, &c.Type, &raw, &c.Status, &c.IdempotencyKey,
		&c.CreatedAt, &c.ExpiresAt, &c.SentAt, &c.AcknowledgedAt, &c.FinishedAt, &c.CancelledAt, &c.FailureReason,
		&c.CreatedByType, &c.CreatedByIdentifier, &c.CreatedByAdminID)
	if err != nil {
		if errors.Is(err, pgxErrNoRows) {
			return Command{}, ErrCommandNotFound
		}
		return Command{}, err
	}
	c.Payload = map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &c.Payload); err != nil {
			return Command{}, fmt.Errorf("decode command payload: %w", err)
		}
	}
	return c, nil
}

// beginTenantWrite opens a read-write transaction pinned to the tenant. The caller commits;
// the returned rollback is safe to defer.
func (p *PG) beginTenantWrite(ctx context.Context, tenantID string) (pgx.Tx, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", ids.Normalize(tenantID)); err != nil {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("set tenant context: %w", err)
	}
	return tx, nil
}

func samePayload(a, b map[string]any) bool {
	ra, err1 := json.Marshal(a)
	rb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ra) == string(rb)
}

// endEnrollmentCommands closes pending work while the caller holds the device row lock.
func endEnrollmentCommands(ctx context.Context, tx pgx.Tx, deviceID string, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE command SET status = 'cancelled',
		cancelled_at = GREATEST($2::timestamptz, created_at, sent_at, acknowledged_at),
		payload = CASE WHEN command_type = 'reset_password' THEN '{}'::jsonb ELSE payload END
		WHERE device_id = $1 AND status IN ('queued', 'sent', 'acknowledged')`, deviceID, now)
	return tag.RowsAffected(), err
}

func actorCanRetire(actor AuditActor) bool {
	if actor.Kind == "cli" {
		return true
	}
	if actor.Kind != "admin" {
		return false
	}
	role, ok := auth.ParseRole(actor.Role)
	return ok && role.Can(auth.CapDevicesRetire)
}

// DispatchCommand queues a command and its audit record in one transaction.
// Replaying the same idempotency key and request returns the first command unchanged.
func (p *PG) DispatchCommand(ctx context.Context, tenantID, deviceID, commandType string, in CommandInput, idempotencyKey string, actor AuditActor, now time.Time) (Command, bool, error) {
	if !ids.IsUUID(tenantID) {
		return Command{}, false, ErrInvalidTenant
	}
	if !ids.IsUUID(deviceID) {
		return Command{}, false, ErrDeviceNotFound
	}
	if !ValidIdempotencyKey(idempotencyKey) {
		return Command{}, false, invalidCommand("idempotency key must be 1-128 visible ASCII characters")
	}
	payload, err := ValidateCommand(commandType, in)
	if err != nil {
		return Command{}, false, err
	}
	if strings.TrimSpace(actor.Kind) == "" || strings.TrimSpace(actor.Identifier) == "" {
		return Command{}, false, errors.New("dispatch requires an actor")
	}
	// Wiping destroys the handset's data: owner and admin only, with or without retiring.
	if commandType == CommandWipe && !actorCanRetire(actor) {
		return Command{}, false, ErrForbidden
	}
	var actorAdminID *string
	if ids.IsUUID(actor.ID) {
		v := ids.Normalize(actor.ID)
		actorAdminID = &v
	}
	tn, dn := ids.Normalize(tenantID), ids.Normalize(deviceID)

	tx, err := p.beginTenantWrite(ctx, tn)
	if err != nil {
		return Command{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// RLS hides another tenant's device, so foreign and unknown read the same: not found.
	var serial *string
	var retiredAt *time.Time
	var platform string
	if err := tx.QueryRow(ctx, "SELECT serial_number, retired_at, platform FROM device WHERE id = $1 FOR UPDATE", dn).Scan(&serial, &retiredAt, &platform); err != nil {
		if errors.Is(err, pgxErrNoRows) {
			return Command{}, false, ErrDeviceNotFound
		}
		return Command{}, false, fmt.Errorf("read device: %w", err)
	}
	if retiredAt != nil {
		return Command{}, false, ErrDeviceRetired
	}
	// APK commands mean nothing to the Windows agent.
	if platform == "windows" && (commandType == CommandInstallApp || commandType == CommandUninstallApp || commandType == CommandClearAppData) {
		return Command{}, false, invalidCommand(commandType + " is only available for Android devices")
	}
	if commandType == CommandWipe && !wipeConfirmed(in.Confirm, dn, serial) {
		return Command{}, false, ErrWipeConfirmMismatch
	}

	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return Command{}, false, fmt.Errorf("marshal payload: %w", err)
	}
	now = now.UTC()
	// ON CONFLICT DO NOTHING makes a concurrent replay wait for the first insert, then fall
	// through to the re-read below instead of failing on the unique key.
	cmd, insErr := scanCommand(tx.QueryRow(ctx, "INSERT INTO command (id, tenant_id, device_id, idempotency_key, command_type, payload, status, "+
		"created_at, expires_at, created_by_type, created_by_identifier, created_by_admin_id) "+
		"VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5::jsonb, 'queued', $6, $7, $8, $9, $10::uuid) "+
		"ON CONFLICT (tenant_id, device_id, idempotency_key) DO NOTHING RETURNING "+commandColumns,
		tn, dn, idempotencyKey, commandType, string(rawPayload), now, now.Add(CommandTTL), actor.Kind, actor.Identifier, actorAdminID))
	if insErr == nil {
		details := map[string]string{"command_id": cmd.ID, "command_type": cmd.Type, "idempotency_key": idempotencyKey}
		if commandType == CommandMessage {
			// The text itself stays in the command row; the trail records only its size.
			details["text_length"] = fmt.Sprint(utf8.RuneCountInString(in.Text))
		}
		if commandType == CommandWipe && in.RetireOnWipe {
			details["retire_on_wipe"] = "true"
		}
		if err := recordAudit(ctx, tx, tn, &dn, actor, "device.command.dispatch", details); err != nil {
			return Command{}, false, fmt.Errorf("record audit: %w", err)
		}
		// Ring the doorbell inside the same transaction: pg_notify only delivers on commit,
		// so a rolled-back dispatch never rings, and a held long-poll wakes at once.
		NotifySignal(tx, tn, dn, "command")
		if err := tx.Commit(ctx); err != nil {
			return Command{}, false, err
		}
		return cmd, true, nil
	}
	if !errors.Is(insErr, ErrCommandNotFound) {
		return Command{}, false, fmt.Errorf("insert command: %w", insErr)
	}

	existing, err := scanCommand(tx.QueryRow(ctx, "SELECT "+commandColumns+" FROM command WHERE device_id = $1 AND idempotency_key = $2", dn, idempotencyKey))
	if err != nil {
		return Command{}, false, fmt.Errorf("read replayed command: %w", err)
	}
	// A finished reset_password has had its password scrubbed; the replay is still the same
	// request, so the scrubbed row counts as a match rather than a reused key.
	scrubbed := existing.Type == CommandResetPassword && len(existing.Payload) == 0
	if existing.Type != commandType || (!scrubbed && !samePayload(existing.Payload, payload)) {
		return Command{}, false, ErrIdempotencyKeyReused
	}
	_ = tx.Commit(ctx) // nothing changed; nothing to audit
	return existing, false, nil
}

// ListCommands pages one device's commands, newest first. An unknown or foreign device is
// ErrDeviceNotFound rather than an empty page, so the API can answer 404 consistently.
func (p *PG) ListCommands(ctx context.Context, tenantID, deviceID string, pageSize int, pageToken string) (CommandPage, error) {
	offset, err := decodeToken(pageToken)
	if err != nil {
		return CommandPage{}, err
	}
	if !ids.IsUUID(tenantID) {
		return CommandPage{}, ErrInvalidTenant
	}
	if !ids.IsUUID(deviceID) {
		return CommandPage{}, ErrDeviceNotFound
	}
	dn := ids.Normalize(deviceID)
	out := CommandPage{Commands: make([]Command, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		var one int
		if err := tx.QueryRow(ctx, "SELECT 1 FROM device WHERE id = $1", dn).Scan(&one); err != nil {
			if errors.Is(err, pgxErrNoRows) {
				return ErrDeviceNotFound
			}
			return err
		}
		rows, err := tx.Query(ctx, "SELECT "+commandColumns+" FROM command WHERE device_id = $1 "+
			"ORDER BY created_at DESC, id DESC LIMIT $2 OFFSET $3", dn, pageSize+1, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCommand(rows)
			if err != nil {
				return err
			}
			out.Commands = append(out.Commands, c)
		}
		return rows.Err()
	})
	if err != nil {
		return CommandPage{}, err
	}
	if len(out.Commands) > pageSize {
		out.Commands = out.Commands[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, nil
}

// CancelCommand moves a queued, unexpired command to cancelled and audits the transition in
// the same transaction. Anything else that exists is ErrCommandNotCancellable; a command of
// another tenant reads as not found.
func (p *PG) CancelCommand(ctx context.Context, tenantID, commandID string, actor AuditActor, now time.Time) (Command, error) {
	if !ids.IsUUID(tenantID) {
		return Command{}, ErrInvalidTenant
	}
	if !ids.IsUUID(commandID) {
		return Command{}, ErrCommandNotFound
	}
	tn, cn := ids.Normalize(tenantID), ids.Normalize(commandID)
	tx, err := p.beginTenantWrite(ctx, tn)
	if err != nil {
		return Command{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	now = now.UTC()
	// The WHERE re-evaluates after a concurrent winner commits, so two cancels (or a cancel
	// racing a future delivery) produce exactly one transition and one audit row.
	// A cancelled reset_password also drops its password (ADR 0054).
	cmd, upErr := scanCommand(tx.QueryRow(ctx, "UPDATE command SET status = 'cancelled', cancelled_at = GREATEST($2::timestamptz, created_at), "+
		"payload = CASE WHEN command_type = 'reset_password' THEN '{}'::jsonb ELSE payload END "+
		"WHERE id = $1 AND status = 'queued' AND expires_at > $2 RETURNING "+commandColumns, cn, now))
	if upErr == nil {
		details := map[string]string{"command_id": cmd.ID, "command_type": cmd.Type}
		dev := cmd.DeviceID
		if err := recordAudit(ctx, tx, tn, &dev, actor, "device.command.cancel", details); err != nil {
			return Command{}, fmt.Errorf("record audit: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return Command{}, err
		}
		return cmd, nil
	}
	if !errors.Is(upErr, ErrCommandNotFound) {
		return Command{}, fmt.Errorf("cancel command: %w", upErr)
	}
	if _, err := scanCommand(tx.QueryRow(ctx, "SELECT "+commandColumns+" FROM command WHERE id = $1", cn)); err != nil {
		if errors.Is(err, ErrCommandNotFound) {
			return Command{}, ErrCommandNotFound
		}
		return Command{}, fmt.Errorf("read command: %w", err)
	}
	return Command{}, ErrCommandNotCancellable
}
