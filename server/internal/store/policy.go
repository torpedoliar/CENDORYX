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

// Policy errors. A stale revision is an error rather than a silent overwrite: two admins
// editing the same draft must never lose each other's work without noticing (ADR 0029).
var (
	ErrPolicyNotFound         = errors.New("policy not found")
	ErrPolicyRevisionConflict = errors.New("policy revision is stale")
	ErrPolicyNoDraft          = errors.New("policy has no draft to publish")
)

// PolicyRulesError says a draft's rules do not match the supported schema (ADR 0041).
// Publish refuses such a draft: a published version is immutable and the agent enforces
// against it, so junk must not become permanent. The HTTP layer answers 400 with Reason.
type PolicyRulesError struct{ Reason string }

func (e *PolicyRulesError) Error() string { return "policy rules: " + e.Reason }

// Policy is the summary of one group's policy. Revision is the optimistic-concurrency
// token: every draft save and every publish increments it.
type Policy struct {
	ID               string
	TenantID         string
	GroupID          string
	Name             string
	Revision         int64
	CreatedAt        time.Time
	UpdatedAt        time.Time
	PublishedVersion *int // newest published version number, nil when never published
	HasDraft         bool
}

// PolicyVersion is one row of a policy's history. A published version is immutable
// (enforced by a trigger in migration 0007); at most one draft exists at a time.
type PolicyVersion struct {
	ID            string
	VersionNumber int
	State         string // "draft" or "published"
	Rules         []byte // a JSON object, verbatim from jsonb
	PublishedAt   *time.Time
	CreatedAt     time.Time
}

// PolicyDetail is a policy with its versions, newest first.
type PolicyDetail struct {
	Policy   Policy
	Versions []PolicyVersion
}

// PolicyPage carries one page plus an opaque next token.
type PolicyPage struct {
	Policies  []Policy
	NextToken string
}

// PolicyStore reads policies, saves the draft and publishes it. Every write takes the
// revision the caller last read, and records its audit row in the same transaction.
type PolicyStore interface {
	ListPolicies(ctx context.Context, tenantID string, pageSize int, pageToken string) (PolicyPage, error)
	GetPolicy(ctx context.Context, tenantID, policyID string) (PolicyDetail, error)
	SaveDraft(ctx context.Context, tenantID, policyID string, revision int64, rules []byte, now time.Time, actor AuditActor) (PolicyDetail, error)
	PublishPolicy(ctx context.Context, tenantID, policyID string, revision int64, now time.Time, actor AuditActor) (PolicyDetail, error)
	PreflightKiosk(ctx context.Context, tenantID, policyID string, rules []byte, now time.Time) (KioskPreflightReport, error)
}

// maxPolicyVersionsReturned bounds the history in one detail response.
const maxPolicyVersionsReturned = 100

const policyColumns = `p.id::text, p.tenant_id::text, p.group_id::text, p.name, p.revision, p.created_at, p.updated_at,
       (SELECT max(v.version_number) FROM policy_version v
         WHERE v.tenant_id = p.tenant_id AND v.policy_id = p.id AND v.state = 'published'),
       EXISTS (SELECT 1 FROM policy_version v
         WHERE v.tenant_id = p.tenant_id AND v.policy_id = p.id AND v.state = 'draft')`

func scanPolicy(row pgx.Row) (Policy, error) {
	var p Policy
	err := row.Scan(&p.ID, &p.TenantID, &p.GroupID, &p.Name, &p.Revision, &p.CreatedAt, &p.UpdatedAt, &p.PublishedVersion, &p.HasDraft)
	if errors.Is(err, pgxErrNoRows) {
		return Policy{}, ErrPolicyNotFound
	}
	return p, err
}

// withPolicyTenantTx runs fn in a read-write transaction pinned to the session tenant.
// Policy and enrollment writes share it; fn's error rolls everything back, audit included.
func (p *PG) withPolicyTenantTx(ctx context.Context, tenantID string, fn func(pgx.Tx) error) error {
	if !ids.IsUUID(tenantID) {
		return ErrInvalidTenant
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", ids.Normalize(tenantID)); err != nil {
		return fmt.Errorf("set tenant context: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *PG) ListPolicies(ctx context.Context, tenantID string, pageSize int, pageToken string) (PolicyPage, error) {
	offset, err := decodeToken(pageToken)
	if err != nil {
		return PolicyPage{}, err
	}
	out := PolicyPage{Policies: make([]Policy, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT "+policyColumns+" FROM policy p ORDER BY p.name, p.id LIMIT $1 OFFSET $2", pageSize+1, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			pol, err := scanPolicy(rows)
			if err != nil {
				return err
			}
			out.Policies = append(out.Policies, pol)
		}
		return rows.Err()
	})
	if err != nil {
		return PolicyPage{}, err
	}
	if len(out.Policies) > pageSize {
		out.Policies = out.Policies[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, nil
}

// readPolicyDetail reads a policy and its newest versions inside an existing transaction,
// so a write can answer with exactly the state it committed.
func readPolicyDetail(ctx context.Context, tx pgx.Tx, policyID string) (PolicyDetail, error) {
	pol, err := scanPolicy(tx.QueryRow(ctx, "SELECT "+policyColumns+" FROM policy p WHERE p.id = $1", policyID))
	if err != nil {
		return PolicyDetail{}, err
	}
	rows, err := tx.Query(ctx, `SELECT id::text, version_number, state, rules, published_at, created_at
	  FROM policy_version WHERE policy_id = $1
	 ORDER BY version_number DESC LIMIT $2`, policyID, maxPolicyVersionsReturned)
	if err != nil {
		return PolicyDetail{}, err
	}
	defer rows.Close()
	d := PolicyDetail{Policy: pol, Versions: []PolicyVersion{}}
	for rows.Next() {
		var v PolicyVersion
		if err := rows.Scan(&v.ID, &v.VersionNumber, &v.State, &v.Rules, &v.PublishedAt, &v.CreatedAt); err != nil {
			return PolicyDetail{}, err
		}
		d.Versions = append(d.Versions, v)
	}
	return d, rows.Err()
}

func (p *PG) GetPolicy(ctx context.Context, tenantID, policyID string) (PolicyDetail, error) {
	if !ids.IsUUID(policyID) {
		return PolicyDetail{}, ErrPolicyNotFound
	}
	var d PolicyDetail
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		d, err = readPolicyDetail(ctx, tx, ids.Normalize(policyID))
		return err
	})
	if err != nil {
		if errors.Is(err, ErrPolicyNotFound) || errors.Is(err, ErrInvalidTenant) {
			return PolicyDetail{}, err
		}
		return PolicyDetail{}, fmt.Errorf("read policy: %w", err)
	}
	return d, nil
}

// bumpPolicyRevision is the concurrency gate of every policy write. The UPDATE both
// checks the presented revision and takes the row lock, so two writers holding the same
// revision serialise: the second re-evaluates the WHERE after the first commits, finds
// the revision moved and is told so. A row it cannot see (absent, or another tenant's)
// reads as not found.
func bumpPolicyRevision(ctx context.Context, tx pgx.Tx, policyID string, revision int64, now time.Time) (int64, error) {
	var next int64
	err := tx.QueryRow(ctx, "UPDATE policy SET revision = revision + 1, updated_at = $3 WHERE id = $1 AND revision = $2 RETURNING revision",
		policyID, revision, now).Scan(&next)
	if err == nil {
		return next, nil
	}
	if !errors.Is(err, pgxErrNoRows) {
		return 0, err
	}
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM policy WHERE id = $1)", policyID).Scan(&exists); err != nil {
		return 0, err
	}
	if !exists {
		return 0, ErrPolicyNotFound
	}
	return 0, ErrPolicyRevisionConflict
}

// SaveDraft replaces the draft's rules, creating the draft (as the next version number)
// when none exists. It is a transition every time, so every save is audited. The rules
// are validated here as well as in the HTTP layer: the store is the single write path,
// so no caller can plant a rule the schema does not define (ADR 0041).
func (p *PG) SaveDraft(ctx context.Context, tenantID, policyID string, revision int64, rules []byte, now time.Time, actor AuditActor) (PolicyDetail, error) {
	if !ids.IsUUID(policyID) {
		return PolicyDetail{}, ErrPolicyNotFound
	}
	if err := policyrules.Validate(rules); err != nil {
		return PolicyDetail{}, &PolicyRulesError{Reason: err.Error()}
	}
	pid, tn := ids.Normalize(policyID), ids.Normalize(tenantID)
	var d PolicyDetail
	err := p.withPolicyTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		next, err := bumpPolicyRevision(ctx, tx, pid, revision, now)
		if err != nil {
			return err
		}
		if err := validateManagedConfigPolicy(ctx, tx, pid, rules); err != nil {
			return err
		}
		if _, err := validateKioskPrerequisitesTx(ctx, tx, rules, true); err != nil {
			return err
		}
		var versionNumber int
		err = tx.QueryRow(ctx, "UPDATE policy_version SET rules = $2::jsonb WHERE policy_id = $1 AND state = 'draft' RETURNING version_number",
			pid, string(rules)).Scan(&versionNumber)
		if errors.Is(err, pgxErrNoRows) {
			// The policy row lock taken above makes max()+1 safe against a concurrent writer.
			err = tx.QueryRow(ctx, `INSERT INTO policy_version (id, tenant_id, policy_id, version_number, state, rules, created_at)
			SELECT gen_random_uuid(), $1::uuid, $2::uuid, COALESCE(max(version_number), 0) + 1, 'draft', $3::jsonb, $4
			  FROM policy_version WHERE policy_id = $2::uuid
			RETURNING version_number`, tn, pid, string(rules), now).Scan(&versionNumber)
		}
		if err != nil {
			return fmt.Errorf("save draft: %w", err)
		}
		details := map[string]string{"policy_id": pid, "version_number": fmt.Sprint(versionNumber), "revision": fmt.Sprint(next)}
		if err := recordAudit(ctx, tx, tn, nil, actor, "policy.draft_save", details); err != nil {
			return fmt.Errorf("record audit: %w", err)
		}
		d, err = readPolicyDetail(ctx, tx, pid)
		return err
	})
	if err != nil {
		return PolicyDetail{}, err
	}
	return d, nil
}

// PublishPolicy turns the current draft into an immutable published version. Without a
// draft there is nothing to publish; the revision bump is rolled back with the refusal.
func (p *PG) PublishPolicy(ctx context.Context, tenantID, policyID string, revision int64, now time.Time, actor AuditActor) (PolicyDetail, error) {
	if !ids.IsUUID(policyID) {
		return PolicyDetail{}, ErrPolicyNotFound
	}
	pid, tn := ids.Normalize(policyID), ids.Normalize(tenantID)
	var d PolicyDetail
	err := p.withPolicyTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		next, err := bumpPolicyRevision(ctx, tx, pid, revision, now)
		if err != nil {
			return err
		}
		// Re-validate the draft at publish time. Draft saves validate too, but a draft
		// written before the schema existed (or by any other path) must not become an
		// immutable version. The policy row lock taken above serialises this read against
		// concurrent draft saves.
		var rules []byte
		if err := tx.QueryRow(ctx, "SELECT rules FROM policy_version WHERE policy_id = $1 AND state = 'draft'", pid).Scan(&rules); err != nil {
			if errors.Is(err, pgxErrNoRows) {
				return ErrPolicyNoDraft
			}
			return fmt.Errorf("read draft: %w", err)
		}
		if err := policyrules.Validate(rules); err != nil {
			return &PolicyRulesError{Reason: err.Error()}
		}
		if err := validateManagedConfigPolicy(ctx, tx, pid, rules); err != nil {
			return err
		}
		prereqReleases, err := validateKioskPrerequisitesTx(ctx, tx, rules, false)
		if err != nil {
			return err
		}
		report, err := checkKioskReadinessTx(ctx, tx, pid, rules, now)
		if err != nil {
			return err
		}
		if !report.Ready {
			return &KioskPreflightError{Report: report}
		}
		var versionID string
		var versionNumber int
		err = tx.QueryRow(ctx, `UPDATE policy_version SET state = 'published', published_at = $2
			 WHERE policy_id = $1 AND state = 'draft' RETURNING id::text, version_number`, pid, now).Scan(&versionID, &versionNumber)
		if errors.Is(err, pgxErrNoRows) {
			return ErrPolicyNoDraft
		}
		if err != nil {
			return fmt.Errorf("publish: %w", err)
		}
		details := map[string]string{"policy_id": pid, "version_id": versionID, "version_number": fmt.Sprint(versionNumber), "revision": fmt.Sprint(next)}
		if len(prereqReleases) > 0 {
			var root struct {
				Kiosk policyrules.KioskConfig `json:"kiosk"`
			}
			_ = json.Unmarshal(rules, &root)
			type auditPrereq struct {
				ReleaseID   string `json:"release_id"`
				Package     string `json:"package"`
				VersionCode int64  `json:"version_code"`
				SHA256      string `json:"sha256"`
			}
			summary := make([]auditPrereq, 0, len(root.Kiosk.Prerequisites))
			for _, pr := range root.Kiosk.Prerequisites {
				if rel, ok := prereqReleases[ids.Normalize(pr.ReleaseID)]; ok {
					summary = append(summary, auditPrereq{
						ReleaseID:   rel.ID,
						Package:     rel.Package,
						VersionCode: rel.VersionCode,
						SHA256:      rel.SHA256,
					})
				}
			}
			if raw, merr := json.Marshal(summary); merr == nil {
				details["prerequisites"] = string(raw)
			}
			if len(summary) == 1 {
				details["release_id"] = summary[0].ReleaseID
				details["package"] = summary[0].Package
				details["version_code"] = fmt.Sprint(summary[0].VersionCode)
				details["sha256"] = summary[0].SHA256
			}
		}
		if err := recordAudit(ctx, tx, tn, nil, actor, "policy.publish", details); err != nil {
			return fmt.Errorf("record audit: %w", err)
		}
		d, err = readPolicyDetail(ctx, tx, pid)
		if err != nil {
			return err
		}
		// One group-level note wakes every long-poll of the group's devices (ADR 0031);
		// pg_notify is transactional, so a rolled-back publish never rings.
		if d.Policy.GroupID != "" {
			NotifyGroupSignal(tx, tn, d.Policy.GroupID, "policy")
		}
		return nil
	})
	if err != nil {
		return PolicyDetail{}, err
	}
	return d, nil
}
