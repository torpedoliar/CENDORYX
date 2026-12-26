package licenseserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

const statusKey = "license.connection"
const signedFileKey = "license.signed_file"
const highWaterAtKey = "license.high_water_at"

// ErrOfflineSwitchConfirmRequired is returned when importing an offline license while
// connected to a License Server without explicit confirmation.
var ErrOfflineSwitchConfirmRequired = errors.New("switching from online license server to offline mode requires explicit confirmation")

// ApplyOptions configures optional safeguards for Lifecycle transitions.
type ApplyOptions struct {
	ConfirmOffline bool
	// ExpectedAuthorityFingerprint is the SHA-256 keyring fingerprint an MDM admin read from
	// the central console through a trusted channel. Registration (and an explicit activate)
	// refuses to proceed unless the server proves the same fingerprint.
	ExpectedAuthorityFingerprint string
}

type Connection struct {
	URL string `json:"url"`
	// LastCheckIn is the last authenticated answer from the License Server (license, pending
	// or revoked). LastAttemptAt/LastResult describe the most recent attempt of any outcome.
	LastCheckIn   *time.Time `json:"last_check_in,omitempty"`
	LastAttemptAt *time.Time `json:"last_attempt_at,omitempty"`
	LastResult    string     `json:"last_result,omitempty"`
	Unreachable   bool       `json:"unreachable"`
	Revoked       bool       `json:"revoked"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	RevokedReason string     `json:"revoked_reason,omitempty"`
	Warned        bool       `json:"warned"`
}

// LifecycleDB is the store subset needed by Lifecycle. *store.PG implements it.
type LifecycleDB interface {
	ListInstanceSettings(ctx context.Context) (map[string][]byte, error)
	PutInstanceSettings(ctx context.Context, values map[string][]byte, updatedBy string, audit store.SettingsAudit, onlyIfAbsent bool, now time.Time) (int, error)
	GetLicenseReplacementFloor(ctx context.Context) (*store.LicenseReplacementFloor, error)
	GetInstanceLicense(ctx context.Context) (*store.LicenseRecord, error)
	InstallationTelemetry(ctx context.Context) (int, string, error)
	RaiseLicenseOfflineAlert(ctx context.Context, now time.Time) error
}

type Lifecycle struct {
	DB              LifecycleDB
	Identity        *identity.Holder
	Ring            license.KeyRing
	TrustSource     string
	OverrideIgnored bool
	Version         string
	LastUpdateFunc  func(context.Context) (status, version string, at *time.Time)
	// LastHealthFunc supplies the metadata-only health report sent with each check-in. It
	// must return only allowlisted fields and respect context cancellation; a nil return
	// simply omits health (legacy check-in).
	LastHealthFunc func(context.Context) *ReportedHealth
	// HealthTimeout bounds local health collection (database + updater reads). Zero uses
	// HealthCollectionTimeout. It never bounds or cancels the network check-in itself.
	HealthTimeout time.Duration
	mu            sync.Mutex

	reqMu       sync.Mutex // guards the debounce fields below
	lastRequest time.Time
	lastManual  time.Time

	noAutoCheckIn bool // tests that drive a fake clock turn the background trigger off
}

// ErrLicensePending: the License Server answered but has not issued a license yet. It is a
// normal waiting state, not a network failure.
var ErrLicensePending = errors.New("license server did not return a license")

// ErrNotConnected is returned by CheckNow when no License Server is configured (offline mode).
var ErrNotConnected = errors.New("no license server configured")

// ErrCheckInThrottled is returned by CheckNow when a manual check-in ran moments ago.
var ErrCheckInThrottled = errors.New("check-in requested too soon")

// Check-in results recorded in Connection.LastResult.
const (
	ResultOK          = "ok"
	ResultPending     = "pending_license"
	ResultRevoked     = "revoked"
	ResultRejected    = "rejected"
	ResultUnreachable = "unreachable"
)

const (
	pendingRetryInterval     = 15 * time.Minute // waiting for the vendor to issue a license
	failureRetryInterval     = time.Hour        // network/rejected errors: the old hourly retry
	regularCheckInInterval   = 24 * time.Hour
	checkInRequestDebounce   = 20 * time.Second // automatic triggers (register/activate/status page)
	manualCheckInMinInterval = 10 * time.Second
	manualCheckInTimeout     = 25 * time.Second
	failedStatusRetrigger    = time.Minute // status endpoint re-triggers a stale failed/pending check-in
)

// CheckOutcome is the safe, UI-facing result of one check-in attempt: no URLs, no error text.
type CheckOutcome struct {
	Result  string    `json:"result"`
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}

func outcomeMessage(result string) string {
	switch result {
	case ResultOK:
		return "Check-in berhasil; lisensi terbaru dari License Server sudah terpasang."
	case ResultPending:
		return "License Server belum menerbitkan lisensi untuk instalasi ini. MDM mengecek ulang tiap 15 menit."
	case ResultRevoked:
		return "License Server melaporkan lisensi ini dicabut."
	case ResultRejected:
		return "License Server atau lisensi yang diterima ditolak. Hubungi penerbit lisensi."
	default:
		return "License Server tidak terjangkau. MDM akan mencoba lagi otomatis."
	}
}

// classifyCheckErr maps a check-in error to a Result. Anything that is not a clear network or
// server-side failure (HTTP 4xx, bad signature, bad license) counts as rejected.
func classifyCheckErr(err error) string {
	var he *ServerHTTPError
	var ne net.Error
	var ue *url.Error
	switch {
	case errors.Is(err, ErrLicensePending):
		return ResultPending
	case errors.As(err, &he):
		if he.Code >= 500 || he.Code == http.StatusTooManyRequests || he.Code == http.StatusRequestTimeout {
			return ResultUnreachable
		}
		return ResultRejected
	case errors.As(err, &ne), errors.As(err, &ue), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return ResultUnreachable
	}
	return ResultRejected
}

// HealthCollectionTimeout is the default budget for collecting local health before a check-in.
const HealthCollectionTimeout = 3 * time.Second

func (l *Lifecycle) Verify(raw []byte) (license.File, error) {
	id := l.Identity.Current()
	fmtVer, _, v3Set, err := license.VerifyAnySet(raw, l.Ring, id.ID, id.Fingerprint, time.Time{})
	if err != nil {
		return license.File{}, err
	}
	if fmtVer >= license.SetFormatVersion {
		agg := license.AggregateSet(v3Set, time.Now().UTC())
		syn := agg.Payload(v3Set)
		var sf license.SetFile
		_ = json.Unmarshal(raw, &sf)
		return license.File{License: *syn, Signature: sf.Signature}, nil
	}
	return license.VerifyManagedFile(raw, l.Ring, id.ID, id.Fingerprint)
}

func (l *Lifecycle) VerifyAny(raw []byte, now time.Time) (int, license.Payload, license.Set, error) {
	id := l.Identity.Current()
	return license.VerifyAnySet(raw, l.Ring, id.ID, id.Fingerprint, now)
}

func (l *Lifecycle) Status(ctx context.Context) (Connection, error) {
	rows, err := l.DB.ListInstanceSettings(ctx)
	var s Connection
	if err == nil && rows[statusKey] != nil {
		err = json.Unmarshal(rows[statusKey], &s)
	}
	return s, err
}

func parseHighWaterAt(raw []byte) time.Time {
	if len(raw) == 0 {
		return time.Time{}
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func (l *Lifecycle) withMonotonicHighWater(ctx context.Context, kv map[string][]byte, now time.Time) {
	nowUTC := now.UTC()
	if nowUTC.IsZero() {
		return
	}
	rows, err := l.DB.ListInstanceSettings(ctx)
	if err != nil {
		return
	}
	if stored := parseHighWaterAt(rows[highWaterAtKey]); !nowUTC.After(stored) {
		return
	}
	if raw, err := json.Marshal(nowUTC.Format(time.RFC3339)); err == nil {
		kv[highWaterAtKey] = raw
	}
}

func (l *Lifecycle) advanceHighWater(ctx context.Context, now time.Time) {
	kv := map[string][]byte{}
	l.withMonotonicHighWater(ctx, kv, now)
	if len(kv) == 0 {
		return
	}
	if _, err := l.DB.PutInstanceSettings(ctx, kv, "license:lifecycle", store.SettingsAudit{}, false, now.UTC()); err != nil && ctx.Err() == nil {
		slog.Warn("license high-water mark not saved", "error", err)
	}
}

func (l *Lifecycle) save(ctx context.Context, s Connection, f *license.File, audit store.SettingsAudit, now time.Time) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	kv := map[string][]byte{statusKey: raw}
	if f != nil {
		raw, err = json.Marshal(f)
		if err != nil {
			return err
		}
		kv[signedFileKey] = raw
	}
	l.withMonotonicHighWater(ctx, kv, now)
	_, err = l.DB.PutInstanceSettings(ctx, kv, "license:lifecycle", audit, false, now)
	return err
}

// ApplySignedLicense installs a v2 or v3 license delivered through the central task
// queue. It runs the same trust, anti-replay, and idempotency checks as check-in / import.
func (l *Lifecycle) ApplySignedLicense(ctx context.Context, raw []byte, audit store.SettingsAudit, now time.Time) (license.File, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, err := l.Status(ctx)
	if err != nil {
		return license.File{}, err
	}
	next, _, lf, err := l.applySignedArtifactLocked(ctx, s, s, raw, nil, false, false, audit, now)
	if err != nil {
		return license.File{}, err
	}
	_ = next
	if lf != nil {
		return *lf, nil
	}
	return license.File{}, nil
}

func (l *Lifecycle) Apply(ctx context.Context, action, server, code string, raw []byte, audit store.SettingsAudit, now time.Time) error {
	return l.ApplyWithOptions(ctx, action, server, code, raw, audit, now, ApplyOptions{})
}

func (l *Lifecycle) ApplyWithOptions(ctx context.Context, action, server, code string, raw []byte, audit store.SettingsAudit, now time.Time, opts ApplyOptions) error {
	err := l.applyLocked(ctx, action, server, code, raw, audit, now, opts)
	if err == nil && (action == "register" || action == "activate") {
		// Explicit admin recovery actions bypass the passive 20s debounce so a stale
		// RequestCheckInIfStale trigger does not suppress immediate license pickup.
		l.requestCheckInNow()
	}
	return err
}

func (l *Lifecycle) applyLocked(ctx context.Context, action, server, code string, raw []byte, audit store.SettingsAudit, now time.Time, opts ApplyOptions) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, err := l.Status(ctx)
	if err != nil {
		return err
	}
	switch action {
	case "register":
		// A registration link is a trust decision, so it needs a confirmed fingerprint and the
		// authority's signed proof even though it grants no license and touches no license file.
		server, err = ServerURL(server)
		if err != nil {
			return err
		}
		if _, err := Register(ctx, server, code, opts.ExpectedAuthorityFingerprint, l.Identity.Current(), l.Version, now, l.Ring); err != nil {
			return err
		}
		next := Connection{URL: server}
		if s.Revoked {
			// Keep the revocation state intact until an authenticated check-in fetches a
			// newer non-revoked license; avoids temporarily unlocking a revoked license.
			next.Revoked = true
			next.RevokedAt = s.RevokedAt
			next.RevokedReason = s.RevokedReason
			next.LastCheckIn = s.LastCheckIn
			next.LastAttemptAt = s.LastAttemptAt
			next.LastResult = s.LastResult
		}
		return l.save(ctx, next, nil, audit, now)
	case "activate":
		server, err = ServerURL(server)
		if err != nil {
			return err
		}
		if fp := strings.TrimSpace(opts.ExpectedAuthorityFingerprint); fp != "" {
			if err := verifyAuthorityFingerprint(ctx, server, fp, l.Ring); err != nil {
				return err
			}
		}
		// Activation codes only issue v2, which cannot replace an installed v3 set. Refuse before
		// the one-time code is spent.
		if setDB, ok := l.DB.(LifecycleSetDB); ok {
			cur, err := setDB.GetInstalledLicenseSet(ctx)
			if err != nil {
				return err
			}
			if cur != nil && cur.FormatVersion >= license.SetFormatVersion {
				return fmt.Errorf("activation codes only issue v2 licenses: %w", license.ErrDowngradeV2)
			}
		}
		f, err := Activate(ctx, server, code, l.Identity.Current(), l.Version, now, l.Ring)
		if err != nil {
			return err
		}
		if f.License.EffectiveFormatVersion() < 2 {
			return license.ErrLegacyV1NotAccepted
		}
		if err := l.rejectOlder(ctx, f, s); err != nil {
			return err
		}
		at := now.UTC()
		return l.save(ctx, Connection{URL: server, LastCheckIn: &at, LastAttemptAt: &at, LastResult: ResultOK}, &f, audit, now)
	case "import":
		fmtVer, v2LP, v3Set, err := l.VerifyAny(raw, now)
		if err != nil {
			return err
		}
		if fmtVer < license.SetFormatVersion {
			if v2LP.EffectiveFormatVersion() < 2 {
				return license.ErrLegacyV1NotAccepted
			}
			floor, err := l.DB.GetLicenseReplacementFloor(ctx)
			if err != nil {
				return err
			}
			if err := CheckReplacementFloor(v2LP, floor, s, false); err != nil {
				return err
			}
			if s.URL != "" {
				if !opts.ConfirmOffline {
					return ErrOfflineSwitchConfirmRequired
				}
				if err := CheckReplacementFloor(v2LP, floor, s, true); err != nil {
					return err
				}
				audit.Action = "license.mode_offline"
				audit.Details = map[string]string{
					"previous_url": s.URL,
					"key_id":       v2LP.KeyID,
				}
			}
		} else {
			if setDB, ok := l.DB.(LifecycleSetDB); ok {
				if cur, cerr := setDB.GetInstalledLicenseSet(ctx); cerr == nil && cur != nil {
					switch license.CheckSetOrder(cur.InstalledState(), v3Set) {
					case license.SetVerdictStale:
						return license.ErrStaleSet
					case license.SetVerdictConflict:
						return license.ErrSetConflict
					}
				}
			}
			if s.URL != "" {
				if !opts.ConfirmOffline {
					return ErrOfflineSwitchConfirmRequired
				}
				audit.Action = "license.mode_offline"
				audit.Details = map[string]string{
					"previous_url": s.URL,
					"key_id":       v3Set.KeyID,
				}
			}
		}
		_, _, _, err = l.applySignedArtifactLocked(ctx, Connection{}, s, raw, nil, s.URL != "", s.URL != "", audit, now)
		return err
	case "switch":
		server, err = ServerURL(server)
		if err != nil {
			return err
		}
		if fp := strings.TrimSpace(opts.ExpectedAuthorityFingerprint); fp != "" {
			if err := verifyAuthorityFingerprint(ctx, server, fp, l.Ring); err != nil {
				return err
			}
		} else if l.Ring.Len() > 0 {
			if info, infoErr := FetchAuthorityInfo(ctx, server); infoErr == nil {
				if err := TrustAuthorityInfoRing(info, l.Ring); err != nil {
					return err
				}
			}
		}
		s.URL = server
		_, err = l.check(ctx, s, audit, now)
		if errors.Is(err, ErrLicensePending) {
			if !s.Revoked {
				s.LastResult = ResultPending
			}
			s.LastAttemptAt = &now
			s.LastCheckIn = &now
			s.Unreachable = false
			return l.save(ctx, s, nil, audit, now)
		}
		return err
	default:
		return errors.New("unknown license action")
	}
}

// collectHealth gathers local health under its own short deadline. The collection call is
// synchronous: the contract is that LastHealthFunc returns once its context is done, so no
// goroutine is left behind for an operation that cannot be cancelled. If the deadline fires,
// no health is sent at all — partial values would be invented metrics — and the check-in
// itself continues on the caller's context.
func (l *Lifecycle) collectHealth(ctx context.Context) *ReportedHealth {
	budget := l.HealthTimeout
	if budget <= 0 {
		budget = HealthCollectionTimeout
	}
	hctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	report := l.LastHealthFunc(hctx)
	if hctx.Err() != nil {
		return nil
	}
	return sanitizeReportedHealth(report)
}

// HealthReportFromLocalMetrics builds the allowlisted check-in health from local MDM facts.
// It is the only place local data becomes a ReportedHealth, so nothing outside the allowlist
// (backup paths, file names, error text, device or user data) can reach the central console.
// The caller supplies an already-aggregated backup row; the file name is deliberately ignored.
func HealthReportFromLocalMetrics(databaseOK bool, diskFreeBytes int64, certificatesOK, updaterReachable bool, lastBackup *store.BackupRun) *ReportedHealth {
	report := &ReportedHealth{
		DatabaseOK:       databaseOK,
		DiskFreeBytes:    diskFreeBytes,
		CertificatesOK:   certificatesOK,
		UpdaterReachable: updaterReachable,
	}
	if lastBackup != nil {
		report.LastBackupStatus = strings.ToLower(strings.TrimSpace(lastBackup.Status))
		report.LastBackupSizeByte = lastBackup.SizeBytes
		report.LastBackupSHA256 = lastBackup.SHA256
		at := lastBackup.StartedAt
		if lastBackup.FinishedAt != nil && !lastBackup.FinishedAt.IsZero() {
			at = *lastBackup.FinishedAt
		}
		if !at.IsZero() {
			report.LastBackupAt = at.UTC().Format(time.RFC3339)
		}
	}
	return sanitizeReportedHealth(report)
}

// sanitizeReportedHealth re-applies the allowlist before anything leaves the installation.
// Non-backup metrics are always preserved. The backup block is validated field-by-field: an
// unrecognized status blanks the whole backup block (its other fields are meaningless without
// it), while a malformed checksum or timestamp drops only that field so a valid sibling, the
// status, and every health metric survive. It never adds fields.
func sanitizeReportedHealth(h *ReportedHealth) *ReportedHealth {
	if h == nil {
		return nil
	}
	out := ReportedHealth{
		DatabaseOK:       h.DatabaseOK,
		CertificatesOK:   h.CertificatesOK,
		UpdaterReachable: h.UpdaterReachable,
	}
	if h.DiskFreeBytes > 0 {
		out.DiskFreeBytes = h.DiskFreeBytes
	}
	status := strings.ToLower(strings.TrimSpace(h.LastBackupStatus))
	switch status {
	case "", "running", "succeeded", "failed":
		out.LastBackupStatus = status
	default:
		// Unknown status: report no backup information rather than an invented one.
		return &out
	}
	if status == "" {
		return &out
	}
	if h.LastBackupSizeByte > 0 {
		out.LastBackupSizeByte = h.LastBackupSizeByte
	}
	if sha := strings.ToLower(strings.TrimSpace(h.LastBackupSHA256)); len(sha) == 64 && isLowerHex(sha) {
		out.LastBackupSHA256 = sha
	}
	if at := strings.TrimSpace(h.LastBackupAt); at != "" {
		if _, err := time.Parse(time.RFC3339, at); err == nil {
			out.LastBackupAt = at
		}
	}
	return &out
}

// verifyAuthorityFingerprint applies the same proof rules as Register but stops short of
// sending a code: the server's claimed fingerprint must equal the confirmed one, and the
// advertised active key must already be trusted by the ring.
func verifyAuthorityFingerprint(ctx context.Context, server, expectedFP string, ring license.KeyRing) error {
	info, err := FetchAuthorityInfo(ctx, server)
	if err != nil {
		return err
	}
	return TrustAuthorityInfo(info, expectedFP, ring)
}

// rejectOlder enforces v2 non-downgrade and replacement-floor rules.
func (l *Lifecycle) rejectOlder(ctx context.Context, f license.File, s Connection) error {
	floor, err := l.DB.GetLicenseReplacementFloor(ctx)
	if err != nil {
		return err
	}
	return CheckReplacementFloor(f.License, floor, s, false)
}

// CheckReplacementFloor enforces v2 non-downgrade, IssuedAt monotonicity, and post-revocation
// / online-disconnect freshness against the non-entitlement replacement floor.
func CheckReplacementFloor(lp license.Payload, floor *store.LicenseReplacementFloor, s Connection, requireStrictlyNewerWhenOnline bool) error {
	if floor == nil {
		if s.Revoked {
			if s.LastCheckIn == nil || s.LastCheckIn.IsZero() || !lp.IssuedAt.After(*s.LastCheckIn) {
				return errors.New("a newly issued license is required after revocation")
			}
		}
		return nil
	}
	if floor.Parseable {
		if floor.FormatVersion == 2 && lp.FormatVersion != 2 {
			return errors.New("older license format cannot replace v2 license")
		}
		if s.Revoked {
			if !lp.IssuedAt.After(floor.IssuedAt) {
				return errors.New("a newly issued license is required after revocation")
			}
			return nil
		}
		if requireStrictlyNewerWhenOnline && s.URL != "" && !floor.IssuedAt.IsZero() {
			if !lp.IssuedAt.After(floor.IssuedAt) {
				return errors.New("a newly issued offline license is required to disconnect from the license server")
			}
			return nil
		}
		if lp.IssuedAt.Before(floor.IssuedAt) {
			return errors.New("older license cannot replace the installed license")
		}
		return nil
	}
	// Corrupt/unparseable managed license with no instance_license fallback: enforce
	// post-revocation / online-disconnect freshness against LastCheckIn; otherwise allow
	// replacement since lp has already verified against embedded keys and identity.
	if s.Revoked {
		if s.LastCheckIn == nil || s.LastCheckIn.IsZero() || !lp.IssuedAt.After(*s.LastCheckIn) {
			return errors.New("a newly issued license is required after revocation")
		}
		return nil
	}
	if requireStrictlyNewerWhenOnline && s.URL != "" && s.LastCheckIn != nil && !s.LastCheckIn.IsZero() {
		if !lp.IssuedAt.After(*s.LastCheckIn) {
			return errors.New("a newly issued offline license is required to disconnect from the license server")
		}
	}
	return nil
}

// installedIssuedAt is the issued_at of the license currently installed, or "" when none.
func (l *Lifecycle) installedIssuedAt(ctx context.Context) string {
	if rec, err := l.DB.GetInstanceLicense(ctx); err == nil && rec != nil && !rec.IssuedAt.IsZero() {
		return rec.IssuedAt.UTC().Format(time.RFC3339Nano)
	}
	return ""
}

// installedArtifactFingerprint captures sequence + issued_at so runCheck detects new installs.
func (l *Lifecycle) installedArtifactFingerprint(ctx context.Context) (int64, string) {
	var seq int64
	if setDB, ok := l.DB.(LifecycleSetDB); ok {
		if cur, err := setDB.GetInstalledLicenseSet(ctx); err == nil && cur != nil {
			seq = cur.Sequence
		}
	}
	return seq, l.installedIssuedAt(ctx)
}

func (l *Lifecycle) effectiveNowLocked(ctx context.Context, s Connection, now time.Time) time.Time {
	var hwm time.Time
	if rows, err := l.DB.ListInstanceSettings(ctx); err == nil {
		hwm = parseHighWaterAt(rows[highWaterAtKey])
	}
	return license.EffectiveTime(now.UTC(), hwm, time.Time{}, s.LastCheckIn)
}

func (l *Lifecycle) previousV2ForConversionLocked(ctx context.Context, cur *store.InstalledLicenseSet) *license.Payload {
	if cur != nil && cur.FormatVersion == 2 && len(cur.SignedFile) > 0 {
		var f license.File
		if json.Unmarshal(cur.SignedFile, &f) == nil && f.License.EffectiveFormatVersion() == 2 {
			return &f.License
		}
	}
	if rows, err := l.DB.ListInstanceSettings(ctx); err == nil {
		if raw := rows[signedFileKey]; len(raw) > 0 {
			var f license.File
			if json.Unmarshal(raw, &f) == nil && f.License.EffectiveFormatVersion() == 2 {
				return &f.License
			}
		}
	}
	if rec, err := l.DB.GetInstanceLicense(ctx); err == nil && rec != nil && len(rec.Payload) > 0 {
		var lp license.Payload
		if json.Unmarshal(rec.Payload, &lp) == nil && lp.EffectiveFormatVersion() == 2 {
			return &lp
		}
	}
	return nil
}

// applySignedArtifactLocked verifies raw (v2 or v3), enforces anti-replay / anti-downgrade,
// persists projection & signed_file, and immediately triggers v3 package/conversion alerts.
func (l *Lifecycle) applySignedArtifactLocked(
	ctx context.Context,
	s Connection,
	prevConn Connection,
	raw []byte,
	expectedSeq *int64,
	requireStrictlyNewerWhenOnline bool,
	saveConn bool,
	audit store.SettingsAudit,
	now time.Time,
) (Connection, bool, *license.File, error) {
	now = now.UTC()
	fmtVer, v2LP, v3Set, err := l.VerifyAny(raw, now)
	if err != nil {
		return s, false, nil, err
	}
	setDB, hasSetDB := l.DB.(LifecycleSetDB)
	var curSet *store.InstalledLicenseSet
	var prevPkgs []license.Package
	if hasSetDB {
		curSet, err = setDB.GetInstalledLicenseSet(ctx)
		if err != nil {
			return s, false, nil, err
		}
		if curSet != nil && curSet.FormatVersion >= license.SetFormatVersion {
			if prevPkgs, err = setDB.ListInstalledLicensePackages(ctx); err != nil {
				return s, false, nil, err
			}
		}
	}

	if fmtVer >= license.SetFormatVersion {
		if expectedSeq != nil && *expectedSeq != v3Set.Sequence {
			return s, false, nil, license.ErrStaleSet
		}
		effNow := l.effectiveNowLocked(ctx, s, now)
		if v3Set.IssuedAt.UTC().After(effNow) {
			effNow = v3Set.IssuedAt.UTC()
		}
		convertedFromV2 := false
		var graceForfeit *time.Time
		if curSet == nil || curSet.FormatVersion < license.SetFormatVersion {
			if prevV2 := l.previousV2ForConversionLocked(ctx, curSet); prevV2 != nil {
				convertedFromV2 = true
				graceForfeit = license.LegacyGraceForfeitedUntil(*prevV2, effNow)
			}
		}
		if hasSetDB {
			verdict, ierr := setDB.InstallLicenseSet(ctx, raw, v3Set, convertedFromV2, graceForfeit, now)
			if ierr != nil {
				return s, false, nil, ierr
			}
			switch verdict {
			case license.SetVerdictIdempotent:
				if saveConn {
					if err := l.save(ctx, s, nil, audit, now); err != nil {
						return s, false, nil, err
					}
				}
				syn := license.AggregateSet(v3Set, effNow).Payload(v3Set)
				return s, false, &license.File{License: *syn}, nil
			case license.SetVerdictStale:
				return s, false, nil, license.ErrStaleSet
			case license.SetVerdictConflict:
				summary := fmt.Sprintf("Set lisensi #%d ditolak karena sha256 berbeda dari set #%d yang sudah terpasang.", v3Set.Sequence, curSet.Sequence)
				_ = setDB.RaiseLicenseAlert(ctx, "license.set_conflict", "critical", summary, now)
				return s, false, nil, license.ErrSetConflict
			}
			EvaluateLicenseSetReminders(ctx, setDB, prevPkgs, &v3Set, graceForfeit, effNow)
		}
		// Persist connection metadata (and signedFileKey when running without LifecycleSetDB).
		connKV := map[string][]byte{}
		if rawConn, merr := json.Marshal(s); merr == nil {
			connKV[statusKey] = rawConn
		}
		if !hasSetDB {
			connKV[signedFileKey] = raw
		}
		l.withMonotonicHighWater(ctx, connKV, now)
		if _, err := l.DB.PutInstanceSettings(ctx, connKV, "license:lifecycle", audit, false, now); err != nil {
			return s, false, nil, err
		}
		syn := license.AggregateSet(v3Set, effNow).Payload(v3Set)
		return s, true, &license.File{License: *syn}, nil
	}

	if v2LP.EffectiveFormatVersion() < 2 {
		return s, false, nil, license.ErrLegacyV1NotAccepted
	}
	if curSet != nil && curSet.FormatVersion >= license.SetFormatVersion {
		return s, false, nil, license.ErrDowngradeV2
	}
	floor, err := l.DB.GetLicenseReplacementFloor(ctx)
	if err != nil {
		return s, false, nil, err
	}
	if err := CheckReplacementFloor(v2LP, floor, prevConn, requireStrictlyNewerWhenOnline); err != nil {
		return s, false, nil, err
	}
	var lf license.File
	if uerr := json.Unmarshal(raw, &lf); uerr != nil {
		lf = license.File{License: v2LP}
	}
	if hasSetDB {
		if rerr := setDB.RecordLegacyV2LicenseSet(ctx, raw, v2LP, now); rerr != nil {
			return s, false, nil, rerr
		}
	}
	if err := l.save(ctx, s, &lf, audit, now); err != nil {
		return s, false, nil, err
	}
	return s, true, &lf, nil
}

// check sends one signed check-in and, on success, persists the connection state (and the
// license, if one came back). ErrLicensePending and other errors persist nothing: runCheck
// records those. The caller holds l.mu.
func (l *Lifecycle) check(ctx context.Context, s Connection, audit store.SettingsAudit, now time.Time) (string, error) {
	count, state, err := l.DB.InstallationTelemetry(ctx)
	if err != nil {
		return "", err
	}
	payload := CheckInPayload{
		ServerVersion: l.Version,
		DeviceCount:   count,
		SeatsUsed:     count,
		LicenseState:  state,
		Timestamp:     now.UTC().Format(time.RFC3339),
	}
	payload.InstalledIssuedAt = l.installedIssuedAt(ctx)
	if l.LastUpdateFunc != nil {
		st, ver, at := l.LastUpdateFunc(ctx)
		payload.LastUpdateStatus = strings.TrimSpace(st)
		payload.LastUpdateVersion = strings.TrimSpace(ver)
		if at != nil && !at.IsZero() {
			payload.LastUpdateAt = at.UTC().Format(time.RFC3339)
		}
	}
	if l.LastHealthFunc != nil {
		payload.Health = l.collectHealth(ctx)
	}
	var licSpec *LicenseCapsSpec
	if setDB, ok := l.DB.(LifecycleSetDB); ok {
		licSpec = &LicenseCapsSpec{Formats: []int{license.SetFormatVersion}}
		if cur, cerr := setDB.GetInstalledLicenseSet(ctx); cerr == nil && cur != nil {
			licSpec.InstalledSequence = cur.Sequence
			if cur.FormatVersion >= license.SetFormatVersion {
				licSpec.InstalledSHA256 = cur.CanonicalSHA256
			}
		}
	}
	out, err := CheckInWithCaps(ctx, s.URL, l.Identity.Current(), payload, l.Ring, TrustCapsSpec{
		Ring:            l.Ring,
		Source:          l.TrustSource,
		OverrideIgnored: l.OverrideIgnored,
	}, licSpec)
	if err != nil {
		var he *ServerHTTPError
		if errors.As(err, &he) && he.Code == http.StatusNotFound && l.Ring.Len() > 0 {
			if info, infoErr := FetchAuthorityInfo(ctx, s.URL); infoErr == nil {
				if terr := TrustAuthorityInfoRing(info, l.Ring); terr != nil {
					return "", terr
				}
			}
		}
		return "", err
	}
	if !out.Revoked && len(out.License) == 0 {
		return "", ErrLicensePending
	}
	nextConn := s
	nextConn.LastCheckIn, nextConn.LastAttemptAt = &now, &now
	nextConn.Revoked = out.Revoked
	nextConn.Unreachable = false
	nextConn.Warned = false
	if out.Revoked {
		nextConn.LastResult = ResultRevoked
		nextConn.RevokedAt = out.RevokedAt
		nextConn.RevokedReason = strings.TrimSpace(out.RevokedReason)
		return ResultRevoked, l.save(ctx, nextConn, nil, audit, now)
	}
	nextConn.LastResult = ResultOK
	nextConn.RevokedAt = nil
	nextConn.RevokedReason = ""
	_, _, _, err = l.applySignedArtifactLocked(ctx, nextConn, s, out.License, out.LicenseSequence, false, true, audit, now)
	if err != nil {
		return "", err
	}
	return ResultOK, nil
}

// runCheck is check plus bookkeeping for the failure outcomes, shared by the periodic tick,
// triggers and CheckNow. Pending is a waiting state (the server answered); every other error
// marks the connection unreachable as before. A cancelled context (shutdown) records nothing.
// The caller holds l.mu.
func (l *Lifecycle) runCheck(ctx context.Context, s Connection, now time.Time) (string, error) {
	prevSeq, prevIssued := l.installedArtifactFingerprint(ctx)
	result, err := l.check(ctx, s, store.SettingsAudit{}, now)
	if err == nil {
		curSeq, curIssued := l.installedArtifactFingerprint(ctx)
		if (curSeq > prevSeq) || (curIssued != "" && curIssued != prevIssued) {
			// A new license was just installed: tell the License Server right away so its
			// mdm_installed_sequence / delivery_state flips immediately.
			if s2, e := l.Status(ctx); e == nil {
				_, _ = l.check(ctx, s2, store.SettingsAudit{}, now)
			}
		}
		return result, nil
	}
	if errors.Is(err, context.Canceled) {
		return ResultUnreachable, err
	}
	result = classifyCheckErr(err)
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	s.LastAttemptAt, s.LastResult = &now, result
	if result == ResultPending {
		s.LastCheckIn, s.Unreachable, s.Warned = &now, false, false
	} else {
		s.Unreachable = true
		if rec, e := l.DB.GetInstanceLicense(sctx); e == nil && rec != nil && rec.ExpiresAt != nil && !s.Warned && !rec.ExpiresAt.After(now.Add(ExpiringSoonWindow)) {
			if e := l.DB.RaiseLicenseOfflineAlert(sctx, now); e == nil {
				s.Warned = true
			} else {
				slog.Warn("license warning not queued", "error", e)
			}
		}
	}
	if e := l.save(sctx, s, nil, store.SettingsAudit{}, now); e != nil {
		slog.Warn("license status not saved", "error", e)
	}
	return result, err
}

// TriggerCheckIn sends an immediate check-in when connected to a License Server
// so recent update outcomes appear without waiting for the 24h periodic tick.
func (l *Lifecycle) TriggerCheckIn(ctx context.Context) error {
	if l == nil || l.DB == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	s, err := l.Status(ctx)
	if err != nil || s.URL == "" {
		return err
	}
	if _, err := l.runCheck(ctx, s, time.Now().UTC()); err != nil {
		slog.Warn("triggered license check-in failed", "error", err)
		return err
	}
	return nil
}

// RequestCheckIn starts a check-in in the background and returns immediately. Requests that
// arrive within checkInRequestDebounce of the previous one are dropped, so register/activate
// bursts and a polled status page cannot flood the License Server.
func (l *Lifecycle) RequestCheckIn() {
	if l == nil || l.DB == nil || l.noAutoCheckIn {
		return
	}
	l.reqMu.Lock()
	now := time.Now()
	if now.Sub(l.lastRequest) < checkInRequestDebounce {
		l.reqMu.Unlock()
		return
	}
	l.lastRequest = now
	l.reqMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), manualCheckInTimeout)
		defer cancel()
		_ = l.TriggerCheckIn(ctx)
	}()
}

func (l *Lifecycle) requestCheckInNow() {
	if l == nil || l.DB == nil || l.noAutoCheckIn {
		return
	}
	l.reqMu.Lock()
	l.lastRequest = time.Now()
	l.reqMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), manualCheckInTimeout)
		defer cancel()
		_ = l.TriggerCheckIn(ctx)
	}()
}

// RequestCheckInIfStale is for the status endpoint: when the last attempt failed, is revoked,
// or is still waiting for a license, kick a (debounced, background) check-in so the page heals itself.
func (l *Lifecycle) RequestCheckInIfStale(s Connection) {
	if s.URL == "" || s.LastResult == ResultOK {
		return
	}
	if s.LastAttemptAt != nil && time.Since(*s.LastAttemptAt) < failedStatusRetrigger {
		return
	}
	l.RequestCheckIn()
}

// CheckNow is the admin "check now" action: a synchronous, time-boxed check-in whose result is
// returned in a form safe to show. It is throttled to one call per manualCheckInMinInterval.
func (l *Lifecycle) CheckNow(ctx context.Context) (CheckOutcome, error) {
	l.reqMu.Lock()
	if time.Since(l.lastManual) < manualCheckInMinInterval {
		l.reqMu.Unlock()
		return CheckOutcome{}, ErrCheckInThrottled
	}
	l.lastManual = time.Now()
	l.reqMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, manualCheckInTimeout)
	defer cancel()
	l.mu.Lock()
	defer l.mu.Unlock()
	s, err := l.Status(ctx)
	if err != nil {
		return CheckOutcome{}, err
	}
	if s.URL == "" {
		return CheckOutcome{}, ErrNotConnected
	}
	now := time.Now().UTC()
	result, err := l.runCheck(ctx, s, now)
	if err != nil {
		slog.Warn("manual license check-in failed", "result", result, "error", err)
	}
	return CheckOutcome{Result: result, At: now, Message: outcomeMessage(result)}, nil
}

func (l *Lifecycle) Run(ctx context.Context) {
	hourly := time.NewTicker(time.Hour)
	retry := time.NewTicker(time.Minute)
	defer hourly.Stop()
	defer retry.Stop()
	for {
		l.tick(ctx, time.Now().UTC())
		for waiting := true; waiting; {
			select {
			case <-ctx.Done():
				return
			case <-hourly.C:
				waiting = false
			case <-retry.C:
				l.checkDue(ctx, time.Now().UTC())
			}
		}
	}
}

// CheckInInterval returns the active background check-in interval for the current connection.
func CheckInInterval(s Connection) time.Duration {
	if s.URL == "" {
		return 0
	}
	switch s.LastResult {
	case ResultPending, ResultRevoked:
		return pendingRetryInterval
	case ResultUnreachable, ResultRejected:
		return failureRetryInterval
	default:
		return regularCheckInInterval
	}
}

// checkInDue says whether the periodic loop should check in now: every 24h normally, every
// 15 minutes while waiting for a license or after revocation, hourly after a failure.
func checkInDue(s Connection, now time.Time) bool {
	if s.URL == "" {
		return false
	}
	since := func(t *time.Time, every time.Duration) bool { return t == nil || now.Sub(*t) >= every }
	switch s.LastResult {
	case ResultPending, ResultRevoked:
		return since(s.LastAttemptAt, pendingRetryInterval)
	case ResultUnreachable, ResultRejected:
		return since(s.LastAttemptAt, failureRetryInterval)
	}
	return since(s.LastCheckIn, regularCheckInInterval)
}

func (l *Lifecycle) tick(ctx context.Context, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advanceHighWater(ctx, now)
	l.checkDueLocked(ctx, now)
	l.evaluateRemindersLocked(ctx, now)
}

func (l *Lifecycle) evaluateRemindersLocked(ctx context.Context, now time.Time) {
	setDB, ok := l.DB.(LifecycleSetDB)
	if !ok {
		return
	}
	rows, err := l.DB.ListInstanceSettings(ctx)
	if err != nil {
		return
	}
	raw := rows[signedFileKey]
	if len(raw) == 0 {
		if cur, cerr := setDB.GetInstalledLicenseSet(ctx); cerr == nil && cur != nil {
			raw = cur.SignedFile
		}
	}
	if len(raw) == 0 {
		return
	}
	fmtVer, _, v3Set, verr := l.VerifyAny(raw, time.Time{})
	if verr != nil || fmtVer < license.SetFormatVersion {
		return
	}
	var s Connection
	if rows[statusKey] != nil {
		_ = json.Unmarshal(rows[statusKey], &s)
	}
	effNow := license.EffectiveTime(now.UTC(), parseHighWaterAt(rows[highWaterAtKey]), v3Set.IssuedAt, s.LastCheckIn)
	EvaluateLicenseSetReminders(ctx, setDB, nil, &v3Set, nil, effNow)
}

func (l *Lifecycle) checkDue(ctx context.Context, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.checkDueLocked(ctx, now)
}

func (l *Lifecycle) checkDueLocked(ctx context.Context, now time.Time) {
	s, err := l.Status(ctx)
	if err != nil || !checkInDue(s, now) {
		return
	}
	if _, err := l.runCheck(ctx, s, now); err != nil && ctx.Err() == nil {
		slog.Warn("license check-in failed", "error", err)
	}
}
