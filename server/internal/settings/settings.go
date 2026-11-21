// Package settings is the installation's live configuration (pilot plan Task 1). Values
// that used to be environment variables (SMTP, Telegram, session length, sign-in
// throttling, custody retention) are stored in instance_settings, edited from the
// dashboard, and applied without a restart: every write NOTIFYs, every API process
// reloads, and subscribers (the notification sender, the sign-in limiter) see the new
// snapshot.
//
// Secrets are sealed with the installation master key (secretbox) and never leave this
// package in plaintext through Public(); only Current() — used in-process by the senders —
// carries them.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Setting keys. They are the stable storage names; the dashboard API maps onto them.
const (
	KeySMTPAddr           = "smtp.addr"
	KeySMTPFrom           = "smtp.from"
	KeySMTPUser           = "smtp.user"
	KeySMTPPassword       = "smtp.password"      // secret
	KeyTelegramBotToken   = "telegram.bot_token" // secret
	KeyAlertEmailTo       = "alerts.email_to"
	KeyAlertTelegramChat  = "alerts.telegram_chat_id"
	KeySessionHours       = "security.session_hours"
	KeyLoginMaxAttempts   = "security.login_max_attempts"
	KeyLoginLockSeconds   = "security.login_lock_seconds"
	KeyLoginLockMaxSecs   = "security.login_lock_max_seconds"
	KeyLoginIPBurst       = "security.login_ip_burst"
	KeyLoginIPPerMinute   = "security.login_ip_per_minute"
	KeyCustodyRetentionDy = "retention.custody_days"
)

var secretKeys = map[string]bool{KeySMTPPassword: true, KeyTelegramBotToken: true}

var stringKeys = map[string]bool{KeySMTPAddr: true, KeySMTPFrom: true, KeySMTPUser: true,
	KeyAlertEmailTo: true, KeyAlertTelegramChat: true}

// ErrNoMasterKey means a secret was written but this installation has no master key to
// seal it with (dev without CENDORYX_MASTER_KEY; installers always write one).
var ErrNoMasterKey = errors.New("no master key is configured; secrets cannot be stored")

// ValidationError is a rejected value; the API answers 400 with Reason.
type ValidationError struct{ Reason string }

func (e *ValidationError) Error() string { return "invalid settings: " + e.Reason }

func invalid(format string, a ...any) error {
	return &ValidationError{Reason: fmt.Sprintf(format, a...)}
}

// Snapshot is one consistent view of every setting.
type Snapshot struct {
	SMTPAddr, SMTPFrom, SMTPUser, SMTPPassword string
	TelegramBotToken                           string
	AlertEmailTo, AlertTelegramChatID          string
	SessionHours                               int
	LoginMaxAttempts                           int
	LoginLockSeconds, LoginLockMaxSeconds      int
	LoginIPBurst, LoginIPPerMinute             int
	CustodyRetentionDays                       int
}

// Defaults are the built-in values (ADR 0020 throttling, ADR 0010 retention).
func Defaults() Snapshot {
	return Snapshot{
		SessionHours: 8, LoginMaxAttempts: 5, LoginLockSeconds: 60, LoginLockMaxSeconds: 900,
		LoginIPBurst: 10, LoginIPPerMinute: 20, CustodyRetentionDays: 1825,
	}
}

// EmailReady reports whether the SMTP transport can send.
func (s Snapshot) EmailReady() bool { return s.SMTPAddr != "" && s.SMTPFrom != "" }

// TelegramReady reports whether the Telegram transport can send.
func (s Snapshot) TelegramReady() bool { return s.TelegramBotToken != "" }

// Validate checks every value against the same bounds the environment loader used.
func (s Snapshot) Validate() error {
	if s.SMTPAddr != "" && !strings.Contains(s.SMTPAddr, ":") {
		return invalid("smtp address must be host:port")
	}
	if s.SMTPFrom != "" {
		if _, err := mail.ParseAddress(s.SMTPFrom); err != nil {
			return invalid("smtp from must be an email address")
		}
	}
	if s.AlertEmailTo != "" {
		if _, err := mail.ParseAddress(s.AlertEmailTo); err != nil {
			return invalid("alert email recipient must be an email address")
		}
	}
	for _, v := range []struct {
		name     string
		val      int
		min, max int
	}{
		{"session hours", s.SessionHours, 1, 72},
		{"login max attempts", s.LoginMaxAttempts, 1, 20},
		{"login lock seconds", s.LoginLockSeconds, 1, 3600},
		{"login lock max seconds", s.LoginLockMaxSeconds, 1, 86400},
		{"login ip burst", s.LoginIPBurst, 1, 10000},
		{"login ip per minute", s.LoginIPPerMinute, 1, 100000},
		{"custody retention days", s.CustodyRetentionDays, 30, 36500},
	} {
		if v.val < v.min || v.val > v.max {
			return invalid("%s must be %d..%d", v.name, v.min, v.max)
		}
	}
	if s.LoginLockMaxSeconds < s.LoginLockSeconds {
		return invalid("login lock max seconds must be at least login lock seconds")
	}
	return nil
}

// Patch changes only the fields that are set. A secret set to "" clears it.
type Patch struct {
	SMTPAddr, SMTPFrom, SMTPUser, SMTPPassword *string
	TelegramBotToken                           *string
	AlertEmailTo, AlertTelegramChatID          *string
	SessionHours                               *int
	LoginMaxAttempts                           *int
	LoginLockSeconds, LoginLockMaxSeconds      *int
	LoginIPBurst, LoginIPPerMinute             *int
	CustodyRetentionDays                       *int
}

// Public is what the dashboard may see: every value except secrets, which are reduced to
// whether they are set.
type Public struct {
	SMTPAddr             string `json:"smtp_addr"`
	SMTPFrom             string `json:"smtp_from"`
	SMTPUser             string `json:"smtp_user"`
	SMTPPasswordSet      bool   `json:"smtp_password_set"`
	TelegramBotTokenSet  bool   `json:"telegram_bot_token_set"`
	AlertEmailTo         string `json:"alert_email_to"`
	AlertTelegramChatID  string `json:"alert_telegram_chat_id"`
	SessionHours         int    `json:"session_hours"`
	LoginMaxAttempts     int    `json:"login_max_attempts"`
	LoginLockSeconds     int    `json:"login_lock_seconds"`
	LoginLockMaxSeconds  int    `json:"login_lock_max_seconds"`
	LoginIPBurst         int    `json:"login_ip_burst"`
	LoginIPPerMinute     int    `json:"login_ip_per_minute"`
	CustodyRetentionDays int    `json:"custody_retention_days"`
	SecretsWritable      bool   `json:"secrets_writable"`
}

// Backend is the storage the service needs (store.PG implements it).
type Backend interface {
	ListInstanceSettings(ctx context.Context) (map[string][]byte, error)
	PutInstanceSettings(ctx context.Context, values map[string][]byte, updatedBy string, audit store.SettingsAudit, onlyIfAbsent bool, now time.Time) (int, error)
}

// Service holds the live snapshot.
type Service struct {
	backend Backend
	box     *secretbox.Box
	base    Snapshot
	now     func() time.Time

	mu   sync.RWMutex
	cur  Snapshot
	subs []func(Snapshot)
}

// New builds a service. base is what applies for keys the database does not hold (the
// built-in defaults overlaid with any environment values). box may be nil (no master key).
func New(backend Backend, box *secretbox.Box, base Snapshot) *Service {
	return &Service{backend: backend, box: box, base: base, cur: base, now: time.Now}
}

// Current returns the live snapshot, secrets included. In-process use only.
func (s *Service) Current() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

// Public returns the dashboard-safe view.
func (s *Service) Public() Public {
	c := s.Current()
	return Public{
		SMTPAddr: c.SMTPAddr, SMTPFrom: c.SMTPFrom, SMTPUser: c.SMTPUser, SMTPPasswordSet: c.SMTPPassword != "",
		TelegramBotTokenSet: c.TelegramBotToken != "", AlertEmailTo: c.AlertEmailTo, AlertTelegramChatID: c.AlertTelegramChatID,
		SessionHours: c.SessionHours, LoginMaxAttempts: c.LoginMaxAttempts, LoginLockSeconds: c.LoginLockSeconds,
		LoginLockMaxSeconds: c.LoginLockMaxSeconds, LoginIPBurst: c.LoginIPBurst, LoginIPPerMinute: c.LoginIPPerMinute,
		CustodyRetentionDays: c.CustodyRetentionDays, SecretsWritable: s.box != nil,
	}
}

// OnChange registers fn; it runs after every reload with the new snapshot, and once now.
func (s *Service) OnChange(fn func(Snapshot)) {
	s.mu.Lock()
	s.subs = append(s.subs, fn)
	cur := s.cur
	s.mu.Unlock()
	fn(cur)
}

// Load reads every stored setting and replaces the snapshot. A stored secret that does
// not open under this master key is an error naming the key: the installation was started
// with the wrong bootstrap file, and silently dropping the secret would hide that.
func (s *Service) Load(ctx context.Context) error {
	raw, err := s.backend.ListInstanceSettings(ctx)
	if err != nil {
		return err
	}
	next := s.base
	for key, value := range raw {
		if err := s.applyStored(&next, key, value); err != nil {
			return err
		}
	}
	if err := next.Validate(); err != nil {
		return fmt.Errorf("stored settings are invalid: %w", err)
	}
	s.mu.Lock()
	s.cur = next
	subs := append([]func(Snapshot){}, s.subs...)
	s.mu.Unlock()
	for _, fn := range subs {
		fn(next)
	}
	return nil
}

func (s *Service) applyStored(dst *Snapshot, key string, value []byte) error {
	if secretKeys[key] {
		var sealed struct {
			Sealed string `json:"sealed"`
		}
		if err := json.Unmarshal(value, &sealed); err != nil {
			return fmt.Errorf("setting %s is not a sealed secret", key)
		}
		plain := ""
		if sealed.Sealed != "" {
			if s.box == nil {
				return fmt.Errorf("setting %s is encrypted but no master key is configured", key)
			}
			b, err := s.box.Open(sealed.Sealed, key)
			if err != nil {
				return fmt.Errorf("setting %s: %w (wrong bootstrap file?)", key, err)
			}
			plain = string(b)
		}
		return setString(dst, key, plain)
	}
	if p := intField(dst, key); p != nil {
		var n int
		if err := json.Unmarshal(value, &n); err != nil {
			return fmt.Errorf("setting %s is not a number", key)
		}
		*p = n
		return nil
	}
	if !stringKeys[key] {
		return nil // a key a newer version wrote: ignored, so a rollback keeps working
	}
	var str string
	if err := json.Unmarshal(value, &str); err != nil {
		return fmt.Errorf("setting %s is not a string", key)
	}
	return setString(dst, key, str)
}

// Apply validates the merged result, stores the changed keys, and reloads. Nothing is
// written when validation fails.
func (s *Service) Apply(ctx context.Context, p Patch, updatedBy string, audit store.SettingsAudit) (Snapshot, error) {
	next := s.Current()
	values := map[string][]byte{}
	putStr := func(key string, v *string, dst *string) error {
		if v == nil {
			return nil
		}
		val := strings.TrimSpace(*v)
		if secretKeys[key] {
			val = *v // a password may legitimately end with a space
		}
		*dst = val
		enc, err := s.encode(key, val)
		if err != nil {
			return err
		}
		values[key] = enc
		return nil
	}
	putInt := func(key string, v *int, dst *int) {
		if v == nil {
			return
		}
		*dst = *v
		b, _ := json.Marshal(*v)
		values[key] = b
	}
	for _, f := range []struct {
		key string
		v   *string
		dst *string
	}{
		{KeySMTPAddr, p.SMTPAddr, &next.SMTPAddr}, {KeySMTPFrom, p.SMTPFrom, &next.SMTPFrom},
		{KeySMTPUser, p.SMTPUser, &next.SMTPUser}, {KeySMTPPassword, p.SMTPPassword, &next.SMTPPassword},
		{KeyTelegramBotToken, p.TelegramBotToken, &next.TelegramBotToken},
		{KeyAlertEmailTo, p.AlertEmailTo, &next.AlertEmailTo}, {KeyAlertTelegramChat, p.AlertTelegramChatID, &next.AlertTelegramChatID},
	} {
		if err := putStr(f.key, f.v, f.dst); err != nil {
			return Snapshot{}, err
		}
	}
	putInt(KeySessionHours, p.SessionHours, &next.SessionHours)
	putInt(KeyLoginMaxAttempts, p.LoginMaxAttempts, &next.LoginMaxAttempts)
	putInt(KeyLoginLockSeconds, p.LoginLockSeconds, &next.LoginLockSeconds)
	putInt(KeyLoginLockMaxSecs, p.LoginLockMaxSeconds, &next.LoginLockMaxSeconds)
	putInt(KeyLoginIPBurst, p.LoginIPBurst, &next.LoginIPBurst)
	putInt(KeyLoginIPPerMinute, p.LoginIPPerMinute, &next.LoginIPPerMinute)
	putInt(KeyCustodyRetentionDy, p.CustodyRetentionDays, &next.CustodyRetentionDays)
	if err := next.Validate(); err != nil {
		return Snapshot{}, err
	}
	if len(values) == 0 {
		return next, nil
	}
	if _, err := s.backend.PutInstanceSettings(ctx, values, updatedBy, audit, false, s.now()); err != nil {
		return Snapshot{}, err
	}
	if err := s.Load(ctx); err != nil {
		return Snapshot{}, err
	}
	return s.Current(), nil
}

// Seed writes, once, every value of env that differs from the built-in defaults and that
// the database does not hold yet: an existing deployment moves its environment into the
// dashboard on first start. Secrets need a master key; without one they are skipped (and
// keep applying from the environment through base) and named in the returned list.
func (s *Service) Seed(ctx context.Context, env Snapshot) (skipped []string, err error) {
	def := Defaults()
	values := map[string][]byte{}
	str := func(key, v, d string) error {
		if v == "" || v == d {
			return nil
		}
		if secretKeys[key] && s.box == nil {
			skipped = append(skipped, key)
			return nil
		}
		enc, err := s.encode(key, v)
		if err != nil {
			return err
		}
		values[key] = enc
		return nil
	}
	num := func(key string, v, d int) {
		if v != 0 && v != d {
			b, _ := json.Marshal(v)
			values[key] = b
		}
	}
	for _, f := range [][3]string{
		{KeySMTPAddr, env.SMTPAddr, def.SMTPAddr}, {KeySMTPFrom, env.SMTPFrom, def.SMTPFrom},
		{KeySMTPUser, env.SMTPUser, def.SMTPUser}, {KeySMTPPassword, env.SMTPPassword, ""},
		{KeyTelegramBotToken, env.TelegramBotToken, ""}, {KeyAlertEmailTo, env.AlertEmailTo, ""},
		{KeyAlertTelegramChat, env.AlertTelegramChatID, ""},
	} {
		if err := str(f[0], f[1], f[2]); err != nil {
			return nil, err
		}
	}
	num(KeySessionHours, env.SessionHours, def.SessionHours)
	num(KeyLoginMaxAttempts, env.LoginMaxAttempts, def.LoginMaxAttempts)
	num(KeyLoginLockSeconds, env.LoginLockSeconds, def.LoginLockSeconds)
	num(KeyLoginLockMaxSecs, env.LoginLockMaxSeconds, def.LoginLockMaxSeconds)
	num(KeyLoginIPBurst, env.LoginIPBurst, def.LoginIPBurst)
	num(KeyLoginIPPerMinute, env.LoginIPPerMinute, def.LoginIPPerMinute)
	num(KeyCustodyRetentionDy, env.CustodyRetentionDays, def.CustodyRetentionDays)
	if len(values) > 0 {
		if _, err := s.backend.PutInstanceSettings(ctx, values, "seed:environment", store.SettingsAudit{}, true, s.now()); err != nil {
			return skipped, err
		}
	}
	return skipped, nil
}

// Watch reloads on every settings NOTIFY (and after every reconnect) until ctx ends.
func (s *Service) Watch(ctx context.Context, databaseURL string, onError func(error)) {
	store.ListenChannel(ctx, databaseURL, store.SettingsChannel, func(string) {
		loadCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := s.Load(loadCtx); err != nil && onError != nil {
			onError(err)
		}
	})
}

func (s *Service) encode(key, val string) ([]byte, error) {
	if !secretKeys[key] {
		return json.Marshal(val)
	}
	sealed := ""
	if val != "" {
		if s.box == nil {
			return nil, ErrNoMasterKey
		}
		var err error
		if sealed, err = s.box.Seal([]byte(val), key); err != nil {
			return nil, err
		}
	}
	return json.Marshal(map[string]string{"sealed": sealed})
}

func setString(dst *Snapshot, key, v string) error {
	switch key {
	case KeySMTPAddr:
		dst.SMTPAddr = v
	case KeySMTPFrom:
		dst.SMTPFrom = v
	case KeySMTPUser:
		dst.SMTPUser = v
	case KeySMTPPassword:
		dst.SMTPPassword = v
	case KeyTelegramBotToken:
		dst.TelegramBotToken = v
	case KeyAlertEmailTo:
		dst.AlertEmailTo = v
	case KeyAlertTelegramChat:
		dst.AlertTelegramChatID = v
	default:
		// A key a newer version wrote: ignored, so a rollback to this binary keeps working
		// (expand/contract).
	}
	return nil
}

func intField(dst *Snapshot, key string) *int {
	switch key {
	case KeySessionHours:
		return &dst.SessionHours
	case KeyLoginMaxAttempts:
		return &dst.LoginMaxAttempts
	case KeyLoginLockSeconds:
		return &dst.LoginLockSeconds
	case KeyLoginLockMaxSecs:
		return &dst.LoginLockMaxSeconds
	case KeyLoginIPBurst:
		return &dst.LoginIPBurst
	case KeyLoginIPPerMinute:
		return &dst.LoginIPPerMinute
	case KeyCustodyRetentionDy:
		return &dst.CustodyRetentionDays
	}
	return nil
}
