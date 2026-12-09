package licenseserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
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
}

type Connection struct {
	URL         string     `json:"url"`
	LastCheckIn *time.Time `json:"last_check_in,omitempty"`
	Unreachable bool       `json:"unreachable"`
	Revoked     bool       `json:"revoked"`
	Warned      bool       `json:"warned"`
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
	mu              sync.Mutex
}

func (l *Lifecycle) Verify(raw []byte) (license.File, error) {
	id := l.Identity.Current()
	return license.VerifyManagedFile(raw, l.Ring, id.ID, id.Fingerprint)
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

func (l *Lifecycle) Apply(ctx context.Context, action, server, code string, raw []byte, audit store.SettingsAudit, now time.Time) error {
	return l.ApplyWithOptions(ctx, action, server, code, raw, audit, now, ApplyOptions{})
}

func (l *Lifecycle) ApplyWithOptions(ctx context.Context, action, server, code string, raw []byte, audit store.SettingsAudit, now time.Time, opts ApplyOptions) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, err := l.Status(ctx)
	if err != nil {
		return err
	}
	switch action {
	case "activate":
		server, err = ServerURL(server)
		if err != nil {
			return err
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
		return l.save(ctx, Connection{URL: server}, &f, audit, now)
	case "import":
		f, err := l.Verify(raw)
		if err != nil {
			return err
		}
		if f.License.EffectiveFormatVersion() < 2 {
			return license.ErrLegacyV1NotAccepted
		}
		floor, err := l.DB.GetLicenseReplacementFloor(ctx)
		if err != nil {
			return err
		}
		if err := CheckReplacementFloor(f.License, floor, s, false); err != nil {
			return err
		}
		if s.URL != "" {
			if !opts.ConfirmOffline {
				return ErrOfflineSwitchConfirmRequired
			}
			if err := CheckReplacementFloor(f.License, floor, s, true); err != nil {
				return err
			}
			audit.Action = "license.mode_offline"
			audit.Details = map[string]string{
				"previous_url": s.URL,
				"key_id":       f.License.KeyID,
			}
		}
		return l.save(ctx, Connection{}, &f, audit, now)
	case "switch":
		server, err = ServerURL(server)
		if err != nil {
			return err
		}
		s.URL = server
		return l.check(ctx, s, audit, now)
	default:
		return errors.New("unknown license action")
	}
}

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

func (l *Lifecycle) check(ctx context.Context, s Connection, audit store.SettingsAudit, now time.Time) error {
	count, state, err := l.DB.InstallationTelemetry(ctx)
	if err != nil {
		return err
	}
	payload := CheckInPayload{
		ServerVersion: l.Version,
		DeviceCount:   count,
		SeatsUsed:     count,
		LicenseState:  state,
		Timestamp:     now.UTC().Format(time.RFC3339),
	}
	if l.LastUpdateFunc != nil {
		st, ver, at := l.LastUpdateFunc(ctx)
		payload.LastUpdateStatus = strings.TrimSpace(st)
		payload.LastUpdateVersion = strings.TrimSpace(ver)
		if at != nil && !at.IsZero() {
			payload.LastUpdateAt = at.UTC().Format(time.RFC3339)
		}
	}
	out, err := CheckInWithTrustCaps(ctx, s.URL, l.Identity.Current(), payload, l.Ring, TrustCapsSpec{
		Ring:            l.Ring,
		Source:          l.TrustSource,
		OverrideIgnored: l.OverrideIgnored,
	})
	if err != nil {
		return err
	}
	if !out.Revoked && len(out.License) == 0 {
		return errors.New("license server did not return a license")
	}
	var f *license.File
	if !out.Revoked {
		incoming, err := l.Verify(out.License)
		if err != nil {
			return err
		}
		if incoming.License.EffectiveFormatVersion() < 2 {
			return license.ErrLegacyV1NotAccepted
		}
		if err := l.rejectOlder(ctx, incoming, s); err != nil {
			return err
		}
		f = &incoming
	}
	s.LastCheckIn = &now
	s.Revoked = out.Revoked
	s.Unreachable = false
	s.Warned = false
	return l.save(ctx, s, f, audit, now)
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
	if err := l.check(ctx, s, store.SettingsAudit{}, time.Now().UTC()); err != nil {
		slog.Warn("triggered license check-in failed", "error", err)
		return err
	}
	return nil
}

func (l *Lifecycle) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		l.tick(ctx, time.Now().UTC())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (l *Lifecycle) tick(ctx context.Context, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advanceHighWater(ctx, now)
	s, err := l.Status(ctx)
	if err == nil && s.URL != "" && (s.LastCheckIn == nil || now.Sub(*s.LastCheckIn) >= 24*time.Hour) {
		err = l.check(ctx, s, store.SettingsAudit{}, now)
		if err != nil && ctx.Err() == nil {
			slog.Warn("license check-in failed", "error", err)
			s.Unreachable = true
			if rec, e := l.DB.GetInstanceLicense(ctx); e == nil && rec != nil && rec.ExpiresAt != nil && !s.Warned && !rec.ExpiresAt.After(now.Add(ExpiringSoonWindow)) {
				if e := l.DB.RaiseLicenseOfflineAlert(ctx, now); e == nil {
					s.Warned = true
				} else {
					slog.Warn("license warning not queued", "error", e)
				}
			}
			if e := l.save(ctx, s, nil, store.SettingsAudit{}, now); e != nil {
				slog.Warn("license status not saved", "error", e)
			}
		}
	}
}
