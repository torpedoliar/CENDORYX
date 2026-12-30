package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// UpdateApproval is one admin's consent to install one version, once. Status moves
// scheduled -> starting -> started, or ends as cancelled, missed or blocked.
type UpdateApproval struct {
	ID           string    `json:"id"`
	Version      string    `json:"version"`
	Source       string    `json:"source"` // server | file
	ReleaseID    string    `json:"-"`
	BundleSHA256 string    `json:"-"`
	Status       string    `json:"status"`
	StartAt      time.Time `json:"start_at"`
	DeadlineAt   time.Time `json:"deadline_at"`
	Timezone     string    `json:"timezone"`
	ApprovedBy   string    `json:"approved_by"`
	ReasonCode   string    `json:"reason_code"`
}

// ErrUpdateAlreadyApproved means another approval is still scheduled or starting.
var ErrUpdateAlreadyApproved = errors.New("an update is already approved")

const updateApprovalColumns = `id::text, version, source, release_id, bundle_sha256, status, start_at, deadline_at, timezone, approved_by, reason_code`

func scanUpdateApproval(row pgx.Row) (UpdateApproval, error) {
	var a UpdateApproval
	err := row.Scan(&a.ID, &a.Version, &a.Source, &a.ReleaseID, &a.BundleSHA256, &a.Status, &a.StartAt, &a.DeadlineAt, &a.Timezone, &a.ApprovedBy, &a.ReasonCode)
	return a, err
}

// CreateUpdateApproval schedules one approval. While another is active it returns that one
// together with ErrUpdateAlreadyApproved.
func (p *PG) CreateUpdateApproval(ctx context.Context, a UpdateApproval) (UpdateApproval, error) {
	// Twice: the active approval can finish between the refused insert and the read.
	for range 2 {
		created, err := scanUpdateApproval(p.pool.QueryRow(ctx, `INSERT INTO public.update_approval
			(version, source, release_id, bundle_sha256, start_at, deadline_at, timezone, approved_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT DO NOTHING
			RETURNING `+updateApprovalColumns,
			a.Version, a.Source, a.ReleaseID, a.BundleSHA256, a.StartAt.UTC(), a.DeadlineAt.UTC(), a.Timezone, a.ApprovedBy))
		if err == nil {
			return created, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return UpdateApproval{}, fmt.Errorf("insert update approval: %w", err)
		}
		active, err := scanUpdateApproval(p.pool.QueryRow(ctx, `SELECT `+updateApprovalColumns+`
			FROM public.update_approval WHERE status IN ('scheduled', 'starting')`))
		if err == nil {
			return active, ErrUpdateAlreadyApproved
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return UpdateApproval{}, fmt.Errorf("read active update approval: %w", err)
		}
	}
	return UpdateApproval{}, ErrUpdateAlreadyApproved
}

// LatestUpdateApproval returns the newest approval (the active one, when there is one), or nil.
func (p *PG) LatestUpdateApproval(ctx context.Context) (*UpdateApproval, error) {
	a, err := scanUpdateApproval(p.pool.QueryRow(ctx, `SELECT `+updateApprovalColumns+`
		FROM public.update_approval ORDER BY created_at DESC, id DESC LIMIT 1`))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read update approval: %w", err)
	}
	return &a, nil
}

// TransitionUpdateApproval moves an approval only if it is still in status from, so claiming
// and cancelling cannot both win. False means somebody else moved it first.
func (p *PG) TransitionUpdateApproval(ctx context.Context, id, from, to, reasonCode string) (bool, error) {
	if !ids.IsUUID(id) {
		return false, errors.New("update approval id must be a UUID")
	}
	tag, err := p.pool.Exec(ctx, `UPDATE public.update_approval SET status = $3, reason_code = $4
		WHERE id = $1::uuid AND status = $2`, ids.Normalize(id), from, to, reasonCode)
	if err != nil {
		return false, fmt.Errorf("move update approval: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
