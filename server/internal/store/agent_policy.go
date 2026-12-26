package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/policyrules"
	"github.com/jackc/pgx/v5"
)

// ErrNoPublishedPolicy means the device's group has no policy, or its policy has never been
// published. It is not a failure: the agent endpoint answers an empty policy (ADR 0067), so
// it must only be returned when the group was really read and really has none.
var ErrNoPublishedPolicy = errors.New("the group has no published policy")

// NoPolicyVersion marks "no policy" on the agent wire: an empty policy is served under this
// version because released agents refuse version 0 (ADR 0067). It is stored as 0.
const NoPolicyVersion = 2147483647

// KioskPrerequisiteHydrated is the server-trusted metadata hydrated from tenant apk_release
// rows for GET /v1/agent/policy.
type KioskPrerequisiteHydrated struct {
	ReleaseID         string `json:"release_id"`
	ForType           string `json:"for_type"`
	Package           string `json:"package"`
	Category          string `json:"category"`
	VersionCode       int64  `json:"version_code"`
	SHA256            string `json:"sha256"`
	SizeBytes         int64  `json:"size_bytes"`
	SigningCertSHA256 string `json:"signing_cert_sha256"`
	MinSDK            *int   `json:"min_sdk,omitempty"`
	URL               string `json:"url"`
	Approved          bool   `json:"approved"`
}

// PublishedPolicy is exactly what an agent needs to apply: which policy, which immutable
// version, when it was published, and the rules themselves.
type PublishedPolicy struct {
	PolicyID           string
	Version            int
	PublishedAt        time.Time
	Rules              []byte // a JSON object, verbatim from jsonb
	KioskPrerequisites []KioskPrerequisiteHydrated
}

// AgentPolicyStore is the agent's read-only view of policy. There is deliberately no write
// method: an agent never publishes, edits or acknowledges a policy (ADR 0036).
type AgentPolicyStore interface {
	PublishedPolicyForGroup(ctx context.Context, tenantID, groupID string) (PublishedPolicy, error)
}

// PublishedPolicyForGroup returns the newest published version of the policy attached to
// the group, read under the device's own tenant. tenantID and groupID come from the
// authenticated device row (requireDevice), never from the request body or query string.
func (p *PG) PublishedPolicyForGroup(ctx context.Context, tenantID, groupID string) (PublishedPolicy, error) {
	// An unreadable group must never pass for an empty one: that would lift every restriction.
	if !ids.IsUUID(groupID) {
		return PublishedPolicy{}, fmt.Errorf("read published policy: invalid group id %q", groupID)
	}
	var out PublishedPolicy
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT p.id::text, v.version_number, v.published_at, v.rules
			  FROM policy p
			  JOIN policy_version v ON v.tenant_id = p.tenant_id AND v.policy_id = p.id
			 WHERE p.group_id = $1 AND v.state = 'published'
			 ORDER BY v.version_number DESC
			 LIMIT 1`, ids.Normalize(groupID)).
			Scan(&out.PolicyID, &out.Version, &out.PublishedAt, &out.Rules); err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			var visible bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM device_group WHERE id = $1)", ids.Normalize(groupID)).Scan(&visible); err != nil {
				return err
			}
			if !visible {
				return errors.New("the group is not visible under this tenant")
			}
			return ErrNoPublishedPolicy
		}
		var root struct {
			Kiosk policyrules.KioskConfig `json:"kiosk"`
		}
		if err := json.Unmarshal(out.Rules, &root); err != nil || len(root.Kiosk.Prerequisites) == 0 {
			return nil
		}
		releases, err := loadKioskPrerequisiteReleasesTx(ctx, tx, root.Kiosk.Prerequisites)
		if err != nil {
			return err
		}
		hydrated := make([]KioskPrerequisiteHydrated, 0, len(root.Kiosk.Prerequisites))
		for _, pr := range root.Kiosk.Prerequisites {
			rid := ids.Normalize(pr.ReleaseID)
			rel, ok := releases[rid]
			if !ok {
				hydrated = append(hydrated, KioskPrerequisiteHydrated{
					ReleaseID: rid,
					ForType:   pr.ForType,
					Package:   pr.Package,
					Category:  pr.Category,
					Approved:  false,
				})
				continue
			}
			approved := rel.ApprovedForKiosk && rel.HasLauncherActivity != nil && *rel.HasLauncherActivity &&
				rel.SigningCertSHA256 != nil && *rel.SigningCertSHA256 != "" &&
				!policyrules.IsProtectedPackage(rel.Package)
			item := KioskPrerequisiteHydrated{
				ReleaseID:   rel.ID,
				ForType:     pr.ForType,
				Package:     rel.Package,
				Category:    pr.Category,
				VersionCode: rel.VersionCode,
				SHA256:      rel.SHA256,
				SizeBytes:   rel.SizeBytes,
				MinSDK:      rel.MinSDK,
				Approved:    approved,
			}
			if rel.SigningCertSHA256 != nil {
				item.SigningCertSHA256 = *rel.SigningCertSHA256
			}
			if approved {
				item.URL = "/v1/agent/apps/" + rel.ID + "/apk"
			}
			hydrated = append(hydrated, item)
		}
		out.KioskPrerequisites = hydrated
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrNoPublishedPolicy) {
			return PublishedPolicy{}, ErrNoPublishedPolicy
		}
		return PublishedPolicy{}, fmt.Errorf("read published policy: %w", err)
	}
	return out, nil
}
