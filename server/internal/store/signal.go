package store

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// Doorbell cursor and staleness checks (ADR 0031 doorbell, agent-v1 §5). The cursor is
// opaque to the agent: the server encodes the highest command signal sequence it showed,
// the policy version it advertised, and the device's group, and answers WaitForSignal
// immediately whenever any of those moved.
const (
	// MaxSignalHold caps one hold below common intermediary idle timeouts (agent-v1 §5).
	MaxSignalHold = 270 * time.Second
	// NotifyChannel is the PostgreSQL channel fan-out mechanism (ADR 0031: LISTEN/NOTIFY,
	// payload ≤ 8000 bytes, best-effort; the cursor + hold timeout cover lost notes).
	NotifyChannel = "agent_signal"
)

// Signal reasons as the agent sees them. They are advisory: the agent reacts by running a
// normal sync, never by trusting the note's content.
const (
	ReasonNewCommands   = "new_commands"
	ReasonPolicyChanged = "policy_changed"
	ReasonStateChanged  = "state_changed"
)

// SignalSnapshot is the per-device state a cursor is checked against.
type SignalSnapshot struct {
	SignalSeq     int64
	PolicyVersion int64
	GroupID       string
}

// Cursor is the decoded form of the opaque doorbell cursor.
type Cursor struct {
	SignalSeq     int64
	PolicyVersion int64
	GroupID       string
}

// EncodeCursor makes the cursor opaque but stable across restarts of the agent only; the
// server treats an unreadable cursor as "no cursor" and answers immediately.
func EncodeCursor(c Cursor) string {
	raw := fmt.Sprintf("v1|%d|%d|%s", c.SignalSeq, c.PolicyVersion, c.GroupID)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// DecodeCursor inverts EncodeCursor; an empty string decodes to the zero cursor.
func DecodeCursor(token string) (Cursor, error) {
	if strings.TrimSpace(token) == "" {
		return Cursor{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return Cursor{}, ErrInvalidCursor
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 4 || parts[0] != "v1" {
		return Cursor{}, ErrInvalidCursor
	}
	seq, err1 := strconv.ParseInt(parts[1], 10, 64)
	pol, err2 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil || seq < 0 || pol < 0 {
		return Cursor{}, ErrInvalidCursor
	}
	return Cursor{SignalSeq: seq, PolicyVersion: pol, GroupID: parts[3]}, nil
}

// ErrInvalidCursor marks a cursor the server cannot parse; the caller answers immediately
// rather than holding on a value it does not understand.
var ErrInvalidCursor = errors.New("invalid doorbell cursor")

// SignalReasons returns why the agent should sync now (empty list = nothing moved), plus
// the snapshot the agent should carry back as its next cursor. A malformed cursor reads as
// the zero cursor: the very first long-poll of a device answers immediately, which is what
// makes a lost doorbell harmless.
func (p *PG) SignalReasons(ctx context.Context, tenantID, deviceID string, cur Cursor) ([]string, Cursor, error) {
	snap, err := p.SignalSnapshot(ctx, tenantID, deviceID)
	if err != nil {
		return nil, Cursor{}, err
	}
	p.touchLastSeen(ctx, tenantID, deviceID, time.Now().UTC())
	var reasons []string
	if snap.SignalSeq > cur.SignalSeq {
		reasons = append(reasons, ReasonNewCommands)
	}
	if snap.PolicyVersion != cur.PolicyVersion {
		reasons = append(reasons, ReasonPolicyChanged)
	}
	if snap.GroupID != cur.GroupID {
		reasons = append(reasons, ReasonStateChanged)
	}
	return reasons, Cursor{SignalSeq: snap.SignalSeq, PolicyVersion: snap.PolicyVersion, GroupID: snap.GroupID}, nil
}

// touchLastSeen lets the doorbell keep a device online between heartbeats, writing at most
// once a minute. Best effort: a failed write must not cost the device its doorbell.
func (p *PG) touchLastSeen(ctx context.Context, tenantID, deviceID string, now time.Time) {
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE device SET last_seen_at = $2 WHERE id = $1 AND (last_seen_at IS NULL OR last_seen_at < $3)",
			ids.Normalize(deviceID), now, now.Add(-time.Minute))
		return err
	})
	if err != nil {
		slog.Warn("could not record the doorbell as a sign of life", "error", err)
	}
}

// SignalSnapshot reads the three values the cursor summarises in one tenant-scoped query.
// A device without a published policy reports version 0, which is also what an agent that
// has never seen a policy holds in its cursor.
func (p *PG) SignalSnapshot(ctx context.Context, tenantID, deviceID string) (SignalSnapshot, error) {
	if !ids.IsUUID(deviceID) {
		return SignalSnapshot{}, ErrDeviceNotFound
	}
	var out SignalSnapshot
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT
		       COALESCE((SELECT max(c.signal_seq) FROM command c WHERE c.device_id = $1), 0),
		       CASE WHEN EXISTS (SELECT 1 FROM device WHERE id = $1 AND retired_at IS NOT NULL) THEN 0 ELSE
		       COALESCE((SELECT max(v.version_number) FROM policy_version v
		                 JOIN policy p ON p.id = v.policy_id
		                WHERE v.state = 'published'
		                  AND p.group_id = (SELECT group_id FROM device WHERE id = $1)), 0) END,
		       (SELECT group_id::text FROM device WHERE id = $1)`, ids.Normalize(deviceID)).
			Scan(&out.SignalSeq, &out.PolicyVersion, &out.GroupID)
	})
	if errors.Is(err, pgxErrNoRows) {
		return SignalSnapshot{}, ErrDeviceNotFound
	}
	if err != nil {
		return SignalSnapshot{}, fmt.Errorf("read signal snapshot: %w", err)
	}
	return out, nil
}

// NotifySignal queues a doorbell note inside the caller's transaction; PostgreSQL delivers
// it on commit and drops it if the change rolls back, so a signal never lies about a change
// that did not happen. Payloads stay far below the 8000-byte NOTIFY limit.
func NotifySignal(tx pgx.Tx, tenantID, deviceID, reason string) {
	payload := fmt.Sprintf(`{"tenant":%q,"device":%q,"reason":%q}`, tenantID, deviceID, reason)
	// A failed NOTIFY must not fail the business change it accompanies: the doorbell is
	// allowed to be lost (ADR 0031), the cursor covers it.
	_, _ = tx.Exec(context.Background(), "SELECT pg_notify($1, $2)", NotifyChannel, payload)
}

// NotifyGroupSignal wakes every long-poll of the devices in one group with a single note.
func NotifyGroupSignal(tx pgx.Tx, tenantID, groupID, reason string) {
	payload := fmt.Sprintf(`{"tenant":%q,"group":%q,"reason":%q}`, tenantID, groupID, reason)
	_, _ = tx.Exec(context.Background(), "SELECT pg_notify($1, $2)", NotifyChannel, payload)
}
