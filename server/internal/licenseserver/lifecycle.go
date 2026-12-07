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

type Lifecycle struct {
	DB             *store.PG
	Identity       *identity.Holder
	Ring           license.KeyRing
	Version        string
	LastUpdateFunc func(context.Context) (status, version string, at *time.Time)
	mu             sync.Mutex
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
		if err := l.rejectOlder(ctx, f, s.Revoked); err != nil {
			return err
		}
		return l.save(ctx, Connection{URL: server}, &f, audit, now)
	case "import":
		f, err := l.Verify(raw)
		if err != nil {
			return err
		}
		if err := l.rejectOlder(ctx, f, s.Revoked); err != nil {
			return err
		}
		if s.URL != "" {
			if !opts.ConfirmOffline {
				return ErrOfflineSwitchConfirmRequired
			}
			old, err := l.DB.GetInstanceLicense(ctx)
			if err != nil {
				return err
			}
			if old != nil && !old.IssuedAt.IsZero() && !f.License.IssuedAt.After(old.IssuedAt) {
				return errors.New("a newly issued offline license is required to disconnect from the license server")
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

func (l *Lifecycle) rejectOlder(ctx context.Context, f license.File, revoked bool) error {
	old, err := l.DB.GetInstanceLicense(ctx)
	if err != nil {
		return err
	}
	if old == nil {
		return nil
	}
	if old.FormatVersion == 2 && f.License.FormatVersion != 2 {
		return errors.New("older license format cannot replace v2 license")
	}
	if revoked {
		if !f.License.IssuedAt.After(old.IssuedAt) {
			return errors.New("a newly issued license is required after revocation")
		}
		return nil
	}
	if f.License.IssuedAt.Before(old.IssuedAt) {
		return errors.New("older license cannot replace the installed license")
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
	out, err := CheckIn(ctx, s.URL, l.Identity.Current(), payload, l.Ring)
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
		if err := l.rejectOlder(ctx, incoming, s.Revoked); err != nil {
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
