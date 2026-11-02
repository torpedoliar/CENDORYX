package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// ErrNoPublishedPolicy means the device's group has no policy, or its policy has never been
// published. It is not a failure: the agent endpoint answers 204 (ADR 0036).
var ErrNoPublishedPolicy = errors.New("the group has no published policy")

// PublishedPolicy is exactly what an agent needs to apply: which policy, which immutable
// version, when it was published, and the rules themselves.
type PublishedPolicy struct {
	PolicyID    string
	Version     int
	PublishedAt time.Time
	Rules       []byte // a JSON object, verbatim from jsonb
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
	if !ids.IsUUID(groupID) {
		return PublishedPolicy{}, ErrNoPublishedPolicy
	}
	var out PublishedPolicy
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT p.id::text, v.version_number, v.published_at, v.rules
			  FROM policy p
			  JOIN policy_version v ON v.tenant_id = p.tenant_id AND v.policy_id = p.id
			 WHERE p.group_id = $1 AND v.state = 'published'
			 ORDER BY v.version_number DESC
			 LIMIT 1`, ids.Normalize(groupID)).
			Scan(&out.PolicyID, &out.Version, &out.PublishedAt, &out.Rules)
	})
	if err != nil {
		if errors.Is(err, pgxErrNoRows) {
			return PublishedPolicy{}, ErrNoPublishedPolicy
		}
		return PublishedPolicy{}, fmt.Errorf("read published policy: %w", err)
	}
	return out, nil
}
