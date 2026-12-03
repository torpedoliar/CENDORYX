package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/policyrules"
	"github.com/jackc/pgx/v5"
)

// KioskProfile summarizes one device group's active kiosk policy state (allowlist + layout)
// for the dashboard Kiosk Builder without creating a separate profile table.
type KioskProfile struct {
	GroupID          string                           `json:"group_id"`
	GroupName        string                           `json:"group_name"`
	SiteID           string                           `json:"site_id,omitempty"`
	DeviceCount      int64                            `json:"device_count"`
	PolicyID         string                           `json:"policy_id"`
	PolicyName       string                           `json:"policy_name,omitempty"`
	Revision         int64                            `json:"revision"`
	PublishedVersion *int                             `json:"published_version"`
	HasDraft         bool                             `json:"has_draft"`
	Allowlist        []string                         `json:"allowlist"`
	Items            []policyrules.KioskItem          `json:"items,omitempty"`
	ModelOverrides   []policyrules.KioskModelOverride `json:"model_overrides,omitempty"`
	Prerequisites    []policyrules.KioskPrerequisite  `json:"prerequisites,omitempty"`
	Layout           json.RawMessage                  `json:"layout,omitempty"`
	UpdatedAt        time.Time                        `json:"updated_at"`
}

// KioskProfileReader reads group-scoped kiosk rules for the builder.
type KioskProfileReader interface {
	ListKioskProfiles(ctx context.Context, tenantID, groupID string) ([]KioskProfile, error)
}

const kioskProfilesSQL = `
SELECT g.id::text, g.name, g.site_id::text,
       (SELECT count(*) FROM device d WHERE d.tenant_id = g.tenant_id AND d.group_id = g.id AND d.retired_at IS NULL),
       p.id::text, p.name, p.revision,
       (SELECT max(v.version_number) FROM policy_version v
         WHERE v.tenant_id = p.tenant_id AND v.policy_id = p.id AND v.state = 'published'),
       EXISTS (SELECT 1 FROM policy_version v
         WHERE v.tenant_id = p.tenant_id AND v.policy_id = p.id AND v.state = 'draft'),
       COALESCE(
         (SELECT v.rules->'kiosk' FROM policy_version v
           WHERE v.tenant_id = p.tenant_id AND v.policy_id = p.id
           ORDER BY (v.state = 'draft') DESC, v.version_number DESC LIMIT 1),
         '{}'::jsonb
       ),
       p.updated_at
  FROM device_group g
  JOIN policy p ON p.tenant_id = g.tenant_id AND p.group_id = g.id
 WHERE ($1::text = '' OR g.id = NULLIF($1, '')::uuid)
 ORDER BY g.name, g.id`

// ListKioskProfiles returns one entry per group (or the requested groupID) pinned to tenantID via RLS.
func (p *PG) ListKioskProfiles(ctx context.Context, tenantID, groupID string) ([]KioskProfile, error) {
	if !ids.IsUUID(tenantID) {
		return nil, ErrInvalidTenant
	}
	filterGroup := ""
	if groupID != "" {
		if !ids.IsUUID(groupID) {
			return nil, ErrGroupNotFound
		}
		filterGroup = ids.Normalize(groupID)
	}
	out := make([]KioskProfile, 0, 8)
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, kioskProfilesSQL, filterGroup)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item KioskProfile
			var rawKiosk []byte
			if err := rows.Scan(
				&item.GroupID, &item.GroupName, &item.SiteID, &item.DeviceCount,
				&item.PolicyID, &item.PolicyName, &item.Revision, &item.PublishedVersion,
				&item.HasDraft, &rawKiosk, &item.UpdatedAt,
			); err != nil {
				return err
			}
			var parsed struct {
				Allowlist      []string                         `json:"allowlist"`
				Items          []policyrules.KioskItem          `json:"items"`
				ModelOverrides []policyrules.KioskModelOverride `json:"model_overrides"`
				Prerequisites  []policyrules.KioskPrerequisite  `json:"prerequisites"`
				Layout         json.RawMessage                  `json:"layout"`
			}
			_ = json.Unmarshal(rawKiosk, &parsed)
			if parsed.Allowlist == nil {
				item.Allowlist = []string{}
			} else {
				item.Allowlist = parsed.Allowlist
			}
			if len(parsed.Items) > 0 {
				item.Items = parsed.Items
			}
			if len(parsed.ModelOverrides) > 0 {
				item.ModelOverrides = parsed.ModelOverrides
			}
			if len(parsed.Prerequisites) > 0 {
				item.Prerequisites = parsed.Prerequisites
			}
			if len(parsed.Layout) > 0 && string(parsed.Layout) != "null" {
				item.Layout = parsed.Layout
			}
			out = append(out, item)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("list kiosk profiles: %w", err)
	}
	if filterGroup != "" && len(out) == 0 {
		return nil, ErrGroupNotFound
	}
	return out, nil
}
