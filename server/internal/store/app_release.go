package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ErrReleaseExists means the same package+version_code was already uploaded for the tenant;
// an APK build is immutable, so the upload is refused instead of overwritten.
var ErrReleaseExists = errors.New("an APK with this package and version code already exists")

// ErrReleaseNotFound covers a missing or foreign release.
var ErrReleaseNotFound = errors.New("apk release not found")

// APKReleaseMetadata holds immutable compatibility & signing metadata parsed from the APK bytes.
type APKReleaseMetadata struct {
	MinSDK              *int
	TargetSDK           *int
	SupportedABIs       []string
	SigningCertSHA256   string
	SignatureScheme     int
	HasLauncherActivity bool
}

// APKRelease is one catalog entry. The bytes live on disk under the configured APK
// directory; StoredName is server-generated and never comes from a client.
type APKRelease struct {
	ID          string
	TenantID    string
	Package     string
	VersionName string
	VersionCode int64
	SHA256      string
	SizeBytes   int64
	StoredName  string
	// Channel is the rollout lane (ADR 0015): pilot gets risky builds first, stable is
	// what the fleet installs. Existing rows are stable (migration 0029 default).
	Channel             string
	MinSDK              *int
	TargetSDK           *int
	SupportedABIs       []string
	SigningCertSHA256   *string
	SignatureScheme     *int
	HasLauncherActivity *bool
	ApprovedForKiosk    bool
	ApprovedByAdminID   *string
	ApprovedAt          *time.Time
	CreatedAt           time.Time
}

// APKReleasePage carries one page of the catalog.
type APKReleasePage struct {
	Releases  []APKRelease
	NextToken string
}

// AppReleaseStore is the catalog: the dashboard uploads and lists, the agent downloads.
type AppReleaseStore interface {
	ListAPKReleases(ctx context.Context, tenantID string, pageSize int, pageToken string) (APKReleasePage, error)
	CreateAPKRelease(ctx context.Context, release APKRelease, actor AuditActor, now time.Time) (APKRelease, error)
	GetAPKRelease(ctx context.Context, tenantID, releaseID string) (APKRelease, error)
	GetLatestReleaseForChannel(ctx context.Context, tenantID, pkg, channel string) (APKRelease, error)
	UpdateAPKReleaseKioskApproval(ctx context.Context, tenantID, releaseID string, approved bool, backfill *APKReleaseMetadata, actor AuditActor, now time.Time) (APKRelease, error)
}

const apkReleaseColumns = `id::text, tenant_id::text, package, version_name, version_code, sha256, size_bytes, stored_name, channel,
	min_sdk, target_sdk, supported_abis, signing_cert_sha256, signature_scheme, has_launcher_activity,
	approved_for_kiosk, approved_by_admin_id::text, approved_at, created_at`

func scanAPKRelease(row pgx.Row) (APKRelease, error) {
	var r APKRelease
	if err := row.Scan(
		&r.ID, &r.TenantID, &r.Package, &r.VersionName, &r.VersionCode,
		&r.SHA256, &r.SizeBytes, &r.StoredName, &r.Channel,
		&r.MinSDK, &r.TargetSDK, &r.SupportedABIs, &r.SigningCertSHA256,
		&r.SignatureScheme, &r.HasLauncherActivity,
		&r.ApprovedForKiosk, &r.ApprovedByAdminID, &r.ApprovedAt, &r.CreatedAt,
	); err != nil {
		return APKRelease{}, err
	}
	if r.SupportedABIs == nil {
		r.SupportedABIs = []string{}
	}
	return r, nil
}

// ListAPKReleases returns the newest uploads first, paged with the shared offset token.
func (p *PG) ListAPKReleases(ctx context.Context, tenantID string, pageSize int, pageToken string) (APKReleasePage, error) {
	offset, err := decodeToken(pageToken)
	if err != nil {
		return APKReleasePage{}, err
	}
	if !ids.IsUUID(tenantID) {
		return APKReleasePage{}, ErrInvalidTenant
	}
	out := APKReleasePage{Releases: make([]APKRelease, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+apkReleaseColumns+`
			  FROM apk_release ORDER BY created_at DESC, id DESC LIMIT $1 OFFSET $2`, pageSize+1, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanAPKRelease(rows)
			if err != nil {
				return err
			}
			out.Releases = append(out.Releases, r)
		}
		return rows.Err()
	})
	if err != nil {
		return APKReleasePage{}, err
	}
	if len(out.Releases) > pageSize {
		out.Releases = out.Releases[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, nil
}

// CreateAPKRelease records one uploaded build, audited in the same transaction. The caller
// has already written the bytes; a duplicate build (same package+version_code) answers
// ErrReleaseExists and leaves the caller to remove the file.
func (p *PG) CreateAPKRelease(ctx context.Context, release APKRelease, actor AuditActor, now time.Time) (APKRelease, error) {
	if !ids.IsUUID(release.TenantID) {
		return APKRelease{}, ErrInvalidTenant
	}
	tn := ids.Normalize(release.TenantID)
	var out APKRelease
	err := p.withTenantWrite(ctx, release.TenantID, func(tx pgx.Tx) error {
		channel := release.Channel
		if channel == "" {
			channel = "stable"
		}
		if channel != "pilot" && channel != "stable" {
			return fmt.Errorf("channel must be pilot or stable")
		}
		abis := release.SupportedABIs
		if abis == nil {
			abis = []string{}
		}
		row := tx.QueryRow(ctx, `INSERT INTO apk_release
				(id, tenant_id, package, version_name, version_code, sha256, size_bytes, stored_name, channel,
				 min_sdk, target_sdk, supported_abis, signing_cert_sha256, signature_scheme, has_launcher_activity,
				 created_by_type, created_by_identifier)
				VALUES (gen_random_uuid(), $1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
				RETURNING `+apkReleaseColumns,
			tn, release.Package, release.VersionName, release.VersionCode, release.SHA256, release.SizeBytes, release.StoredName, channel,
			release.MinSDK, release.TargetSDK, abis, release.SigningCertSHA256, release.SignatureScheme, release.HasLauncherActivity,
			actor.Kind, actor.Identifier)
		var scanErr error
		out, scanErr = scanAPKRelease(row)
		if scanErr != nil {
			var pgErr *pgconn.PgError
			if errors.As(scanErr, &pgErr) && pgErr.Code == "23505" {
				return ErrReleaseExists
			}
			return fmt.Errorf("create apk release: %w", scanErr)
		}
		if err := recordAudit(ctx, tx, tn, nil, actor, "app.upload", map[string]string{
			"release_id": out.ID, "package": out.Package, "version_code": fmt.Sprint(out.VersionCode), "sha256": out.SHA256,
		}); err != nil {
			return fmt.Errorf("record audit: %w", err)
		}
		return nil
	})
	if err != nil {
		return APKRelease{}, err
	}
	return out, nil
}

// GetLatestReleaseForChannel resolves the newest release of one package on one channel
// (ADR 0015): the fleet installs "the stable build of the WMS app", not an id.
func (p *PG) GetLatestReleaseForChannel(ctx context.Context, tenantID, pkg, channel string) (APKRelease, error) {
	if !ids.IsUUID(tenantID) {
		return APKRelease{}, ErrInvalidTenant
	}
	var out APKRelease
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		var scanErr error
		out, scanErr = scanAPKRelease(tx.QueryRow(ctx, `SELECT `+apkReleaseColumns+`
			  FROM apk_release
			 WHERE tenant_id = $1::uuid AND package = $2 AND channel = $3
			 ORDER BY version_code DESC, created_at DESC LIMIT 1`,
			ids.Normalize(tenantID), pkg, channel))
		return scanErr
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return APKRelease{}, ErrReleaseNotFound
	}
	if err != nil {
		return APKRelease{}, fmt.Errorf("read latest release: %w", err)
	}
	return out, nil
}

// GetAPKRelease resolves one release inside the tenant scope.
func (p *PG) GetAPKRelease(ctx context.Context, tenantID, releaseID string) (APKRelease, error) {
	if !ids.IsUUID(tenantID) {
		return APKRelease{}, ErrInvalidTenant
	}
	if !ids.IsUUID(releaseID) {
		return APKRelease{}, ErrReleaseNotFound
	}
	var out APKRelease
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		var scanErr error
		out, scanErr = scanAPKRelease(tx.QueryRow(ctx, `SELECT `+apkReleaseColumns+` FROM apk_release WHERE id = $1::uuid`,
			ids.Normalize(releaseID)))
		return scanErr
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return APKRelease{}, ErrReleaseNotFound
	}
	if err != nil {
		return APKRelease{}, fmt.Errorf("read apk release: %w", err)
	}
	return out, nil
}

// UpdateAPKReleaseKioskApproval approves or revokes a tenant release for kiosk prerequisite
// installation, optionally backfilling missing compatibility metadata on legacy rows.
func (p *PG) UpdateAPKReleaseKioskApproval(
	ctx context.Context,
	tenantID, releaseID string,
	approved bool,
	backfill *APKReleaseMetadata,
	actor AuditActor,
	now time.Time,
) (APKRelease, error) {
	if !ids.IsUUID(tenantID) {
		return APKRelease{}, ErrInvalidTenant
	}
	if !ids.IsUUID(releaseID) {
		return APKRelease{}, ErrReleaseNotFound
	}
	tn, rid := ids.Normalize(tenantID), ids.Normalize(releaseID)
	var out APKRelease
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := scanAPKRelease(tx.QueryRow(ctx, `SELECT `+apkReleaseColumns+` FROM apk_release WHERE id = $1::uuid FOR UPDATE`, rid))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrReleaseNotFound
		}
		if err != nil {
			return fmt.Errorf("lock apk release: %w", err)
		}
		if approved {
			var adminID *string
			if ids.IsUUID(actor.ID) {
				norm := ids.Normalize(actor.ID)
				adminID = &norm
			}
			needsBackfill := backfill != nil && (cur.SigningCertSHA256 == nil || cur.HasLauncherActivity == nil)
			if needsBackfill {
				abis := backfill.SupportedABIs
				if abis == nil {
					abis = []string{}
				}
				out, err = scanAPKRelease(tx.QueryRow(ctx, `UPDATE apk_release
					SET min_sdk = $2,
					    target_sdk = $3,
					    supported_abis = $4,
					    signing_cert_sha256 = $5,
					    signature_scheme = $6,
					    has_launcher_activity = $7,
					    approved_for_kiosk = true,
					    approved_by_admin_id = $8::uuid,
					    approved_at = $9
					WHERE id = $1::uuid
					RETURNING `+apkReleaseColumns,
					rid, backfill.MinSDK, backfill.TargetSDK, abis, backfill.SigningCertSHA256,
					backfill.SignatureScheme, backfill.HasLauncherActivity, adminID, now.UTC()))
			} else {
				out, err = scanAPKRelease(tx.QueryRow(ctx, `UPDATE apk_release
					SET approved_for_kiosk = true,
					    approved_by_admin_id = $2::uuid,
					    approved_at = $3
					WHERE id = $1::uuid
					RETURNING `+apkReleaseColumns,
					rid, adminID, now.UTC()))
			}
		} else {
			out, err = scanAPKRelease(tx.QueryRow(ctx, `UPDATE apk_release
				SET approved_for_kiosk = false,
				    approved_by_admin_id = NULL,
				    approved_at = NULL
				WHERE id = $1::uuid
				RETURNING `+apkReleaseColumns, rid))
		}
		if err != nil {
			return fmt.Errorf("update apk release approval: %w", err)
		}
		action := "app.kiosk_revoke"
		if approved {
			action = "app.kiosk_approve"
		}
		if err := recordAudit(ctx, tx, tn, nil, actor, action, map[string]string{
			"release_id":   out.ID,
			"package":      out.Package,
			"version_code": fmt.Sprint(out.VersionCode),
			"sha256":       out.SHA256,
		}); err != nil {
			return fmt.Errorf("record audit: %w", err)
		}
		return nil
	})
	if err != nil {
		return APKRelease{}, err
	}
	return out, nil
}
