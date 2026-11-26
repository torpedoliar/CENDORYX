package store

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

const (
	RemoteStatusPending = "pending"
	RemoteStatusActive  = "active"
	RemoteStatusEnded   = "ended"

	DefaultRemoteIdleSeconds = 300
)

var (
	ErrRemoteSessionNotFound = errors.New("remote session not found")
	ErrRemoteSessionConflict = errors.New("remote session already active on this device")
)

type RemoteSession struct {
	ID               string
	TenantID         string
	DeviceID         string
	CommandID        string
	StartedByAdminID *string
	StartedByEmail   string
	Status           string
	Codec            string
	EndReason        string
	CreatedAt        time.Time
	ConnectedAt      *time.Time
	EndedAt          *time.Time
}

type RemoteSessionStore interface {
	CreateRemoteSession(ctx context.Context, tenantID, deviceID string, maxIdleSeconds int, actor AuditActor, now time.Time) (RemoteSession, Command, error)
	GetRemoteSession(ctx context.Context, tenantID, sessionID string) (RemoteSession, error)
	MarkRemoteSessionActive(ctx context.Context, tenantID, sessionID, codec string, now time.Time) error
	FinishRemoteSession(ctx context.Context, tenantID, sessionID, reason string, actor AuditActor, now time.Time) (bool, error)
}

func newUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// CreateRemoteSession validates tenancy and device liveness, inserts a remote_session row
// and a queued remote_session command, writes the device.remote.start audit event and rings
// the agent doorbell inside one transaction.
func (p *PG) CreateRemoteSession(ctx context.Context, tenantID, deviceID string, maxIdleSeconds int, actor AuditActor, now time.Time) (RemoteSession, Command, error) {
	if !ids.IsUUID(tenantID) {
		return RemoteSession{}, Command{}, ErrInvalidTenant
	}
	if !ids.IsUUID(deviceID) {
		return RemoteSession{}, Command{}, ErrDeviceNotFound
	}
	if strings.TrimSpace(actor.Kind) == "" || strings.TrimSpace(actor.Identifier) == "" {
		return RemoteSession{}, Command{}, errors.New("remote session requires an actor")
	}
	if maxIdleSeconds == 0 {
		maxIdleSeconds = DefaultRemoteIdleSeconds
	}
	sid, err := newUUIDv4()
	if err != nil {
		return RemoteSession{}, Command{}, fmt.Errorf("generate session id: %w", err)
	}
	payload, err := ValidateCommand(CommandRemoteSession, CommandInput{
		RemoteSession: &CommandRemoteSessionPayload{SessionID: sid, MaxIdleSeconds: maxIdleSeconds},
	})
	if err != nil {
		return RemoteSession{}, Command{}, err
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return RemoteSession{}, Command{}, fmt.Errorf("marshal payload: %w", err)
	}
	tn, dn := ids.Normalize(tenantID), ids.Normalize(deviceID)
	var actorAdminID *string
	if ids.IsUUID(actor.ID) {
		v := ids.Normalize(actor.ID)
		actorAdminID = &v
	}

	tx, err := p.beginTenantWrite(ctx, tn)
	if err != nil {
		return RemoteSession{}, Command{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var retiredAt *time.Time
	if err := tx.QueryRow(ctx, "SELECT retired_at FROM device WHERE id = $1", dn).Scan(&retiredAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RemoteSession{}, Command{}, ErrDeviceNotFound
		}
		return RemoteSession{}, Command{}, fmt.Errorf("read device: %w", err)
	}
	if retiredAt != nil {
		return RemoteSession{}, Command{}, ErrDeviceRetired
	}

	now = now.UTC()
	idemKey := "remote-" + sid
	cmd, err := scanCommand(tx.QueryRow(ctx,
		"INSERT INTO command (id, tenant_id, device_id, idempotency_key, command_type, payload, status, created_at, expires_at, created_by_type, created_by_identifier, created_by_admin_id) "+
			"VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5::jsonb, 'queued', $6, $7, $8, $9, $10::uuid) RETURNING "+commandColumns,
		tn, dn, idemKey, CommandRemoteSession, string(rawPayload), now, now.Add(time.Duration(maxIdleSeconds)*time.Second), actor.Kind, actor.Identifier, actorAdminID))
	if err != nil {
		return RemoteSession{}, Command{}, fmt.Errorf("insert remote_session command: %w", err)
	}

	var sess RemoteSession
	err = tx.QueryRow(ctx, `
		INSERT INTO remote_session (id, tenant_id, device_id, command_id, started_by_admin_id, started_by_email, status, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7, $8)
		RETURNING id::text, tenant_id::text, device_id::text, COALESCE(command_id::text,''), started_by_admin_id::text, started_by_email, status, codec, end_reason, created_at, connected_at, ended_at`,
		sid, tn, dn, cmd.ID, actorAdminID, actor.Identifier, RemoteStatusPending, now).
		Scan(&sess.ID, &sess.TenantID, &sess.DeviceID, &sess.CommandID, &sess.StartedByAdminID, &sess.StartedByEmail, &sess.Status, &sess.Codec, &sess.EndReason, &sess.CreatedAt, &sess.ConnectedAt, &sess.EndedAt)
	if err != nil {
		return RemoteSession{}, Command{}, fmt.Errorf("insert remote_session: %w", err)
	}
	if err := recordAudit(ctx, tx, tn, &dn, actor, "device.remote.start", map[string]string{
		"session_id": sid,
		"command_id": cmd.ID,
	}); err != nil {
		return RemoteSession{}, Command{}, fmt.Errorf("record start audit: %w", err)
	}
	NotifySignal(tx, tn, dn, "command")
	if err := tx.Commit(ctx); err != nil {
		return RemoteSession{}, Command{}, err
	}
	return sess, cmd, nil
}

func (p *PG) GetRemoteSession(ctx context.Context, tenantID, sessionID string) (RemoteSession, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(sessionID) {
		return RemoteSession{}, ErrRemoteSessionNotFound
	}
	tn, sn := ids.Normalize(tenantID), ids.Normalize(sessionID)
	var sess RemoteSession
	err := p.withTenant(ctx, tn, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id::text, tenant_id::text, device_id::text, COALESCE(command_id::text,''), started_by_admin_id::text, started_by_email, status, codec, end_reason, created_at, connected_at, ended_at
			  FROM remote_session WHERE id = $1::uuid`, sn).
			Scan(&sess.ID, &sess.TenantID, &sess.DeviceID, &sess.CommandID, &sess.StartedByAdminID, &sess.StartedByEmail, &sess.Status, &sess.Codec, &sess.EndReason, &sess.CreatedAt, &sess.ConnectedAt, &sess.EndedAt)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RemoteSession{}, ErrRemoteSessionNotFound
		}
		return RemoteSession{}, err
	}
	return sess, nil
}

func (p *PG) MarkRemoteSessionActive(ctx context.Context, tenantID, sessionID, codec string, now time.Time) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(sessionID) {
		return ErrRemoteSessionNotFound
	}
	tn, sn := ids.Normalize(tenantID), ids.Normalize(sessionID)
	codec = strings.TrimSpace(codec)
	if len(codec) > 32 {
		codec = codec[:32]
	}
	return p.withTenantWrite(ctx, tn, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE remote_session
			   SET status = 'active',
			       codec = CASE WHEN $2 <> '' THEN $2 ELSE codec END,
			       connected_at = COALESCE(connected_at, $3)
			 WHERE id = $1::uuid AND status <> 'ended'`,
			sn, codec, now.UTC())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrRemoteSessionNotFound
		}
		return nil
	})
}

// FinishRemoteSession marks the session ended and writes device.remote.stop once. Returns
// true when this call performed the transition to ended.
func (p *PG) FinishRemoteSession(ctx context.Context, tenantID, sessionID, reason string, actor AuditActor, now time.Time) (bool, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(sessionID) {
		return false, ErrRemoteSessionNotFound
	}
	if strings.TrimSpace(actor.Kind) == "" {
		actor.Kind = "system"
	}
	if strings.TrimSpace(actor.Identifier) == "" {
		actor.Identifier = "system:remote-relay"
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > 120 {
		reason = reason[:120]
	}
	tn, sn := ids.Normalize(tenantID), ids.Normalize(sessionID)
	var finished bool
	err := p.withTenantWrite(ctx, tn, func(tx pgx.Tx) error {
		var deviceID string
		err := tx.QueryRow(ctx, `
			UPDATE remote_session
			   SET status = 'ended',
			       end_reason = $2,
			       ended_at = $3
			 WHERE id = $1::uuid AND status <> 'ended'
			 RETURNING device_id::text`,
			sn, reason, now.UTC()).Scan(&deviceID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		finished = true
		if err := recordAudit(ctx, tx, tn, &deviceID, actor, "device.remote.stop", map[string]string{
			"session_id": sn,
			"reason":     reason,
		}); err != nil {
			return fmt.Errorf("record stop audit: %w", err)
		}
		return nil
	})
	return finished, err
}
