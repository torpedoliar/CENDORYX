package store

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

var ErrPilotResetInput = errors.New("invalid pilot reset input")

type PilotResetIncident struct {
	ID             string    `json:"id"`
	DeviceID       string    `json:"device_id"`
	OccurredAt     time.Time `json:"occurred_at"`
	Classification string    `json:"classification"`
	TicketRef      string    `json:"ticket_ref"`
}

type PilotResetStore interface {
	ListPilotResets(context.Context, string, time.Time, time.Time) ([]PilotResetIncident, error)
	SavePilotReset(context.Context, string, PilotResetIncident, AuditActor, time.Time) (PilotResetIncident, error)
	ReviewPilotResets(context.Context, string, time.Time, time.Time, AuditActor, time.Time) error
}

const pilotResetWindow = `occurred_at >= ($1::date)::timestamp AT TIME ZONE $3 AND occurred_at < (($2::date)+1)::timestamp AT TIME ZONE $3`

func (p *PG) ListPilotResets(ctx context.Context, tenantID string, from, to time.Time) ([]PilotResetIncident, error) {
	out := []PilotResetIncident{}
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		zone, err := usageZone(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id, device_id, occurred_at, classification, ticket_ref FROM pilot_reset_incident WHERE `+pilotResetWindow+` ORDER BY occurred_at DESC, id`, from.Format(time.DateOnly), to.Format(time.DateOnly), zone)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item PilotResetIncident
			if err := rows.Scan(&item.ID, &item.DeviceID, &item.OccurredAt, &item.Classification, &item.TicketRef); err != nil {
				return err
			}
			out = append(out, item)
		}
		return rows.Err()
	})
	return out, err
}

func lockPilotResets(ctx context.Context, tx pgx.Tx, tenantID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('pilot-reset:' || $1::text, 0))`, ids.Normalize(tenantID))
	return err
}

func (p *PG) SavePilotReset(ctx context.Context, tenantID string, in PilotResetIncident, actor AuditActor, now time.Time) (PilotResetIncident, error) {
	in.TicketRef = strings.TrimSpace(in.TicketRef)
	switch in.Classification {
	case "agent_bug", "not_agent_bug", "unclassified":
	default:
		return PilotResetIncident{}, ErrPilotResetInput
	}
	if !ids.IsUUID(in.ID) || !ids.IsUUID(in.DeviceID) || in.OccurredAt.IsZero() || in.OccurredAt.After(now) || utf8.RuneCountInString(in.TicketRef) > 128 {
		return PilotResetIncident{}, ErrPilotResetInput
	}
	in.ID, in.DeviceID = ids.Normalize(in.ID), ids.Normalize(in.DeviceID)
	in.OccurredAt = in.OccurredAt.UTC().Truncate(time.Microsecond)
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		if err := lockPilotResets(ctx, tx, tenantID); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM device WHERE tenant_id=$1 AND id=$2)`, tenantID, in.DeviceID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrDeviceNotFound
		}
		var previous time.Time
		err := tx.QueryRow(ctx, `SELECT occurred_at FROM pilot_reset_incident WHERE tenant_id=$1 AND id=$2`, tenantID, in.ID).Scan(&previous)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if previous.IsZero() {
			previous = in.OccurredAt
		}
		tag, err := tx.Exec(ctx, `INSERT INTO pilot_reset_incident (tenant_id,id,device_id,occurred_at,classification,ticket_ref) VALUES ($1,$2,$3,$4,$5,$6)
   ON CONFLICT (tenant_id,id) DO UPDATE SET device_id=excluded.device_id, occurred_at=excluded.occurred_at, classification=excluded.classification, ticket_ref=excluded.ticket_ref
   WHERE (pilot_reset_incident.device_id,pilot_reset_incident.occurred_at,pilot_reset_incident.classification,pilot_reset_incident.ticket_ref) IS DISTINCT FROM (excluded.device_id,excluded.occurred_at,excluded.classification,excluded.ticket_ref)`, tenantID, in.ID, in.DeviceID, in.OccurredAt, in.Classification, in.TicketRef)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pilot_reset_review WHERE tenant_id=$1 AND (($2::timestamptz AT TIME ZONE time_zone)::date BETWEEN from_day AND to_day OR ($3::timestamptz AT TIME ZONE time_zone)::date BETWEEN from_day AND to_day)`, tenantID, previous, in.OccurredAt); err != nil {
			return err
		}
		return recordAudit(ctx, tx, tenantID, &in.DeviceID, actor, "pilot.reset.save", map[string]string{"incident_id": in.ID, "classification": in.Classification})
	})
	return in, err
}

func (p *PG) ReviewPilotResets(ctx context.Context, tenantID string, from, to time.Time, actor AuditActor, now time.Time) error {
	start, end := from.Format(time.DateOnly), to.Format(time.DateOnly)
	return p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		if err := lockPilotResets(ctx, tx, tenantID); err != nil {
			return err
		}
		zone, err := usageZone(ctx, tx)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO pilot_reset_review (tenant_id,from_day,to_day,time_zone,reviewed_at,reviewer)
   SELECT $1,$2::date,$3::date,$4,$5,$6 WHERE $3::date <= ($5::timestamptz AT TIME ZONE $4)::date
   ON CONFLICT (tenant_id,from_day,to_day,time_zone) DO UPDATE SET reviewed_at=excluded.reviewed_at,reviewer=excluded.reviewer`, tenantID, start, end, zone, now, actor.Identifier)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrPilotResetInput
		}
		return recordAudit(ctx, tx, tenantID, nil, actor, "pilot.reset.review", map[string]string{"from": start, "to": end, "time_zone": zone})
	})
}
