package store

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PG reads devices with a tenant-scoped transaction. The tenant context is set with
// SET LOCAL so pooled connections never leak one tenant's scope into another request.
type PG struct {
	pool                   *pgxpool.Pool
	managedLicenseVerifier func([]byte) (license.File, error)
	licenseRing            license.KeyRing
	licenseIdentityFn      func() (string, string)
	licensePolicy          license.Policy
	licenseNowFn           func() time.Time
	// delivery is the alert-notification configuration (ADR 0010); empty targets disable
	// their channel. Guarded because SetAlertDelivery may run after Open.
	deliveryMu sync.RWMutex
	delivery   AlertDelivery
}

const (
	defaultMaxConns         = 20
	defaultStatementTimeout = "30000" // ms
	defaultIdleInTxTimeout  = "60000" // ms
)

func Open(ctx context.Context, databaseURL string) (*PG, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	// A fleet heartbeats concurrently and the doorbell listener holds one connection for
	// good, so the old fixed 4 queued every request behind a handful of slow ones. The
	// default is 20; `pool_max_conns` in the URL overrides it (pgx reads it natively).
	if !strings.Contains(databaseURL, "pool_max_conns") {
		cfg.MaxConns = defaultMaxConns
	}
	cfg.ConnConfig.RuntimeParams["application_name"] = "cendoryx-read"
	// A runaway query or a transaction left open must not pin a connection (and its row
	// locks) forever. Both can be overridden as URL parameters, e.g. statement_timeout=60000.
	for name, value := range map[string]string{
		"statement_timeout":                   defaultStatementTimeout,
		"idle_in_transaction_session_timeout": defaultIdleInTxTimeout,
	} {
		if _, set := cfg.ConnConfig.RuntimeParams[name]; !set {
			cfg.ConnConfig.RuntimeParams[name] = value
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return &PG{pool: pool}, nil
}

func (p *PG) Close() { p.pool.Close() }

// MaxConns is the size of the connection pool.
func (p *PG) MaxConns() int { return int(p.pool.Config().MaxConns) }

// Ping proves the database answers a query right now (readiness, not just wiring).
func (p *PG) Ping(ctx context.Context) error {
	var one int
	return p.pool.QueryRow(ctx, "SELECT 1").Scan(&one)
}

// Pinger is the optional readiness probe a store may offer to /readyz.
type Pinger interface {
	Ping(ctx context.Context) error
}

func encodeToken(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(offset)))
}

// maxPageOffset bounds how deep an offset token may reach: the API pages forward one
// page at a time, so a token far beyond the fleet size is malformed or hostile, and an
// unbounded offset would let a client drive ever-larger scans.
const maxPageOffset = 1_000_000

func decodeToken(token string) (int, error) {
	if token == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, ErrInvalidToken
	}
	s := string(raw)
	if len(s) < 3 || s[:2] != "o:" {
		return 0, ErrInvalidToken
	}
	n, err := strconv.Atoi(s[2:])
	if err != nil || n < 0 || n > maxPageOffset {
		return 0, ErrInvalidToken
	}
	return n, nil
}

// pgxErrNoRows keeps the sentinel import local to this package.
var pgxErrNoRows = pgx.ErrNoRows

var listDevicesSQL = `
SELECT d.id::text, d.tenant_id::text, d.site_id::text, d.group_id::text,
       COALESCE(NULLIF(d.serial_number, ''), d.id::text) AS name,
       d.platform,
       CASE WHEN d.last_seen_at IS NULL OR d.last_seen_at < now() - ` + onlineWindowSQL + `
            THEN 'offline' ELSE 'online' END AS connection_state,
       d.last_seen_at, d.serial_number, d.battery_percent, d.agent_version, d.agent_version_code, d.policy_version_seen,
       d.applied_policy_version, d.policy_apply_state, d.policy_apply_detail,
       d.manufacturer, d.model,
       EXISTS (SELECT 1 FROM shift_session s WHERE s.device_id = d.id AND s.ended_at IS NULL) AS holder_present,
       d.imei, d.meid, d.wifi_mac, d.wifi_ssid, d.ip_address, d.carrier, d.signal_dbm, d.control_available,
       d.kiosk_paused_until, d.agent_capabilities, d.retired_at,
       (d.retired_at IS NULL AND EXISTS (
           SELECT 1 FROM command c
            WHERE c.device_id = d.id
              AND c.command_type = 'wipe'
              AND (c.payload ->> 'retire_on_wipe') = 'true'
              AND c.created_at >= d.enrolled_at
              AND ((c.status IN ('queued', 'sent') AND c.expires_at > now()) OR c.status = 'succeeded')
       )) AS retire_on_wipe
  FROM device d
 WHERE CASE WHEN $7 THEN d.retired_at IS NOT NULL AND d.release_requested_at IS NOT NULL AND d.released_at IS NULL
            ELSE d.retired_at IS NULL END
   AND ($1::text = '' OR d.site_id = NULLIF($1, '')::uuid)
   AND ($2::text = '' OR d.group_id = NULLIF($2, '')::uuid)
   AND ($5::text = '' OR d.serial_number ILIKE $5 ESCAPE '\' OR d.model ILIKE $5 ESCAPE '\' OR d.id::text ILIKE $5 ESCAPE '\'
        OR d.wifi_mac ILIKE $5 ESCAPE '\'
        OR ($6 AND (d.imei ILIKE $5 ESCAPE '\' OR d.meid ILIKE $5 ESCAPE '\')))
 ORDER BY d.id
 LIMIT $3 OFFSET $4
`

func (p *PG) ListDevices(ctx context.Context, tenantID string, f Filter, pageSize int, pageToken string) (PageResult, error) {
	offset, err := decodeToken(pageToken)
	if err != nil {
		return PageResult{}, err
	}
	if !ids.IsUUID(tenantID) {
		return PageResult{}, ErrInvalidTenant
	}
	out := PageResult{Devices: make([]Device, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listDevicesSQL, normalizeFilter(f.SiteID), normalizeFilter(f.GroupID), pageSize+1, offset, likePattern(f.Query), f.MatchIdentifiers, f.Releasing)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d Device
			if err := rows.Scan(&d.ID, &d.TenantID, &d.SiteID, &d.GroupID, &d.Name, &d.Platform,
				&d.ConnectionState, &d.LastSeenAt, &d.SerialNumber, &d.BatteryPercent, &d.AgentVersion, &d.AgentVersionCode, &d.PolicyVersionSeen,
				&d.AppliedPolicyVersion, &d.PolicyApplyState, &d.PolicyApplyDetail,
				&d.Manufacturer, &d.Model, &d.HolderPresent,
				&d.IMEI, &d.MEID, &d.WifiMAC, &d.WifiSSID, &d.IPAddress, &d.Carrier, &d.SignalDBM, &d.ControlAvailable,
				&d.KioskPausedUntil, &d.AgentCapabilities, &d.RetiredAt, &d.RetireOnWipe); err != nil {
				return err
			}
			d.ComplianceState = "unspecified"
			d.AttentionReasons = []string{}
			out.Devices = append(out.Devices, d)
		}
		return rows.Err()
	})
	if err != nil {
		return PageResult{}, err
	}
	if len(out.Devices) > pageSize {
		out.Devices = out.Devices[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, nil
}

// likePattern turns a search term into a substring ILIKE pattern with the wildcards the
// user typed escaped, so "50%" searches for "50%" rather than everything starting with 50.
// An empty term disables the filter.
func likePattern(q string) string {
	q = strings.TrimSpace(q)
	if q == "" {
		return ""
	}
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

func normalizeFilter(v string) string {
	if !ids.IsUUID(v) {
		return ""
	}
	return ids.Normalize(v)
}

// GetDevice returns one device from the caller's tenant. A malformed or foreign id reads as
// not found, matching list RLS semantics.
func (p *PG) GetDevice(ctx context.Context, tenantID, deviceID string) (Device, error) {
	if !ids.IsUUID(deviceID) {
		return Device{}, ErrDeviceNotFound
	}
	var out Device
	var shiftStarted *time.Time
	var shiftEmployee, shiftName *string
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		// The holder's identity is the session's snapshot (migration 0023): what was
		// recorded at check-in, not the operator's current record.
		return tx.QueryRow(ctx, `SELECT d.id::text, d.tenant_id::text, d.site_id::text, d.group_id::text,
		       COALESCE(NULLIF(d.serial_number, ''), d.id::text), d.platform,
		       CASE WHEN d.last_seen_at IS NULL OR d.last_seen_at < now() - `+onlineWindowSQL+`
		            THEN 'offline' ELSE 'online' END,
	       d.last_seen_at, d.serial_number, d.battery_percent, d.agent_version, d.agent_version_code, d.policy_version_seen,
	       d.applied_policy_version, d.policy_apply_state, d.policy_apply_detail,
	       d.manufacturer, d.model, d.os_version, d.sdk_int, d.security_patch, d.battery_cycle_count,
	       c.kind, c.not_after, c.key_security_level, c.attestation,
	       s.started_at, s.operator_employee_id, s.operator_name, d.retired_at,
	       CASE WHEN d.release_requested_at IS NULL THEN '' WHEN d.released_at IS NULL THEN 'pending' ELSE 'done' END,
	       CASE WHEN d.release_requested_at IS NOT NULL AND d.released_at IS NULL THEN c.expires_at END,
	       d.imei, d.meid, d.wifi_mac, d.wifi_ssid, d.ip_address, d.carrier, d.signal_dbm, d.control_available,
	       d.kiosk_paused_until, d.agent_capabilities,
	       (d.retired_at IS NULL AND EXISTS (
	           SELECT 1 FROM command c
	            WHERE c.device_id = d.id
	              AND c.command_type = 'wipe'
	              AND (c.payload ->> 'retire_on_wipe') = 'true'
	              AND c.created_at >= d.enrolled_at
	              AND ((c.status IN ('queued', 'sent') AND c.expires_at > now()) OR c.status = 'succeeded')
	       )) AS retire_on_wipe
	  FROM device d
	  LEFT JOIN device_credential c ON c.device_id = d.id AND c.revoked_at IS NULL
	  LEFT JOIN shift_session s ON s.device_id = d.id AND s.ended_at IS NULL
	 WHERE d.id = $1`, ids.Normalize(deviceID)).
			Scan(&out.ID, &out.TenantID, &out.SiteID, &out.GroupID, &out.Name, &out.Platform,
				&out.ConnectionState, &out.LastSeenAt, &out.SerialNumber, &out.BatteryPercent, &out.AgentVersion, &out.AgentVersionCode, &out.PolicyVersionSeen,
				&out.AppliedPolicyVersion, &out.PolicyApplyState, &out.PolicyApplyDetail,
				&out.Manufacturer, &out.Model, &out.OsVersion, &out.SdkInt, &out.SecurityPatch, &out.BatteryCycleCount,
				&out.CredentialKind, &out.CredentialNotAfter, &out.CredentialKeyLevel, &out.CredentialAttestation,
				&shiftStarted, &shiftEmployee, &shiftName, &out.RetiredAt, &out.ReleaseState, &out.ReleaseDeadline,
				&out.IMEI, &out.MEID, &out.WifiMAC, &out.WifiSSID, &out.IPAddress, &out.Carrier, &out.SignalDBM, &out.ControlAvailable,
				&out.KioskPausedUntil, &out.AgentCapabilities, &out.RetireOnWipe)
	})
	if errors.Is(err, pgxErrNoRows) {
		return Device{}, ErrDeviceNotFound
	}
	if err != nil {
		return Device{}, fmt.Errorf("read device: %w", err)
	}
	if shiftStarted != nil && shiftEmployee != nil {
		out.CurrentShift = &ActiveShift{OperatorEmployeeID: *shiftEmployee, OperatorName: derefOr(shiftName, ""), StartedAt: *shiftStarted}
	}
	out.HolderPresent = out.CurrentShift != nil
	out.ComplianceState = "unspecified"
	out.AttentionReasons = []string{}
	return out, nil
}

func derefOr(v *string, fallback string) string {
	if v == nil {
		return fallback
	}
	return *v
}
