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
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/pki"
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
	// Network (pilot plan Task 3).
	KeyDashboardURL         = "network.dashboard_url"
	KeyDashboardInternalURL = "network.dashboard_internal_url"
	KeyAgentHost            = "network.agent_host"
	KeyAgentExtraHosts      = "network.agent_extra_hosts"
	KeyTrustedProxies       = "network.trusted_proxies"
	KeyAgentAPKCAPEM        = "network.agent_apk_ca_pem"
	KeyEnrollPerToken       = "enrollment.per_token_per_minute"
	KeyEnrollGlobal         = "enrollment.global_per_minute"
	// Backup (pilot plan Task 9).
	KeyBackupEnabled        = "backup.enabled"
	KeyBackupTime           = "backup.time"
	KeyBackupDir            = "backup.dir"
	KeyBackupRetentionCount = "backup.retention_count"
	KeyBackupPassphrase     = "backup.passphrase" // secret
	// Updates & agent rollout (pilot plan Task 16).
	KeyUpdatesWindowEnabled   = "updates.window_enabled"
	KeyUpdatesWindowTime      = "updates.window_time"
	KeyUpdatesChannel         = "updates.channel"
	KeyUpdatesLastNotifiedVer = "updates.last_notified_version"
	KeyAgentUpdateChannel     = "agent.update_channel"
	KeyAgentUpdateRolloutPct  = "agent.update_rollout_percent"
	// Central console task policy (Item 258, Task 9). Every boolean defaults to false and the
	// maintenance window to disabled: absent configuration means no auto-approval.
	KeyCentralAutoApproveSync   = "central.auto_approve_sync_license"
	KeyCentralAutoApproveBackup = "central.auto_approve_backup"
	KeyCentralAutoApproveUpgr   = "central.auto_approve_upgrade"
	KeyCentralWindowEnabled     = "central.maintenance_window_enabled"
	KeyCentralWindowStart       = "central.maintenance_window_start"
	KeyCentralWindowEnd         = "central.maintenance_window_end"
	KeyCentralWindowTimezone    = "central.maintenance_window_timezone"
)

// DefaultAgentPort is the device listener port when the agent host names none.
const DefaultAgentPort = "8443"

// MaxAgentAPKCAPEMBytes bounds the optional uploaded CA bundle for agent APK downloads.
const MaxAgentAPKCAPEMBytes = 64 << 10

var secretKeys = map[string]bool{KeySMTPPassword: true, KeyTelegramBotToken: true, KeyBackupPassphrase: true}

var boolKeys = map[string]bool{KeyBackupEnabled: true, KeyUpdatesWindowEnabled: true,
	KeyCentralAutoApproveSync: true, KeyCentralAutoApproveBackup: true, KeyCentralAutoApproveUpgr: true,
	KeyCentralWindowEnabled: true}

var stringKeys = map[string]bool{KeySMTPAddr: true, KeySMTPFrom: true, KeySMTPUser: true,
	KeyAlertEmailTo: true, KeyAlertTelegramChat: true,
	KeyDashboardURL: true, KeyDashboardInternalURL: true, KeyAgentHost: true, KeyAgentExtraHosts: true, KeyTrustedProxies: true, KeyAgentAPKCAPEM: true,
	KeyBackupTime: true, KeyBackupDir: true,
	KeyUpdatesWindowTime: true, KeyUpdatesChannel: true, KeyUpdatesLastNotifiedVer: true, KeyAgentUpdateChannel: true,
	KeyCentralWindowStart: true, KeyCentralWindowEnd: true, KeyCentralWindowTimezone: true}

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
	// Network (Task 3). DashboardURL/DashboardInternalURL are how admins reach the
	// dashboard (through the proxy, and directly on the LAN); AgentHost is host[:port] the
	// devices dial (the proxy's stream port); AgentExtraHosts are more names for the leaf;
	// TrustedProxies are comma-separated IPs/CIDRs whose X-Forwarded-For is believed.
	DashboardURL, DashboardInternalURL string
	AgentHost, AgentExtraHosts         string
	TrustedProxies                     string
	AgentAPKCAPEM                      string
	EnrollPerTokenPerMinute            int
	EnrollGlobalPerMinute              int
	// Backup (Task 9).
	BackupEnabled        bool
	BackupTime           string
	BackupDir            string
	BackupRetentionCount int
	BackupPassphrase     string
	// Updates & agent rollout (Task 16).
	UpdatesWindowEnabled       bool
	UpdatesWindowTime          string
	UpdatesChannel             string
	UpdatesLastNotifiedVersion string
	AgentUpdateChannel         string
	AgentUpdateRolloutPercent  int
	// Central console task policy (Item 258): pre-approval is opt-in per action and only
	// applies inside the maintenance window.
	CentralAutoApproveSyncLicense bool
	CentralAutoApproveBackup      bool
	CentralAutoApproveUpgrade     bool
	CentralMaintenanceWindowOn    bool
	CentralMaintenanceWindowStart string
	CentralMaintenanceWindowEnd   string
	// CentralMaintenanceWindowTimezone is the IANA name the window is written in. It is
	// explicit on purpose: "01:00" is meaningless without a zone.
	CentralMaintenanceWindowTimezone string
}

// Defaults are the built-in values (ADR 0020 throttling, ADR 0010 retention). Enrollment is
// limited per token and globally, never per address: a whole site enrolls through one NAT
// and every device reaches the listener through the proxy's single address.
func Defaults() Snapshot {
	return Snapshot{
		SessionHours: 8, LoginMaxAttempts: 5, LoginLockSeconds: 60, LoginLockMaxSeconds: 900,
		LoginIPBurst: 10, LoginIPPerMinute: 20, CustodyRetentionDays: 1825,
		EnrollPerTokenPerMinute: 300, EnrollGlobalPerMinute: 1200,
		BackupEnabled: false, BackupTime: "02:00", BackupRetentionCount: 14,
		UpdatesWindowEnabled: false, UpdatesWindowTime: "03:00", UpdatesChannel: "stable",
		AgentUpdateChannel: "stable", AgentUpdateRolloutPercent: 100,
		CentralMaintenanceWindowStart: "01:00", CentralMaintenanceWindowEnd: "04:00",
		CentralMaintenanceWindowTimezone: "UTC",
	}
}

// withDefaults fills zero numbers from Defaults, so a base built before a key existed
// still validates.
func withDefaults(s Snapshot) Snapshot {
	d := Defaults()
	for _, p := range []struct{ v, d *int }{
		{&s.SessionHours, &d.SessionHours}, {&s.LoginMaxAttempts, &d.LoginMaxAttempts},
		{&s.LoginLockSeconds, &d.LoginLockSeconds}, {&s.LoginLockMaxSeconds, &d.LoginLockMaxSeconds},
		{&s.LoginIPBurst, &d.LoginIPBurst}, {&s.LoginIPPerMinute, &d.LoginIPPerMinute},
		{&s.CustodyRetentionDays, &d.CustodyRetentionDays},
		{&s.EnrollPerTokenPerMinute, &d.EnrollPerTokenPerMinute}, {&s.EnrollGlobalPerMinute, &d.EnrollGlobalPerMinute},
		{&s.BackupRetentionCount, &d.BackupRetentionCount},
	} {
		if *p.v == 0 {
			*p.v = *p.d
		}
	}
	if s.BackupTime == "" {
		s.BackupTime = d.BackupTime
	}
	if s.UpdatesWindowTime == "" {
		s.UpdatesWindowTime = d.UpdatesWindowTime
	}
	if s.UpdatesChannel == "" {
		s.UpdatesChannel = d.UpdatesChannel
	}
	if s.AgentUpdateChannel == "" {
		s.AgentUpdateChannel = d.AgentUpdateChannel
	}
	if s.CentralMaintenanceWindowStart == "" {
		s.CentralMaintenanceWindowStart = d.CentralMaintenanceWindowStart
	}
	if s.CentralMaintenanceWindowEnd == "" {
		s.CentralMaintenanceWindowEnd = d.CentralMaintenanceWindowEnd
	}
	if s.CentralMaintenanceWindowTimezone == "" {
		s.CentralMaintenanceWindowTimezone = d.CentralMaintenanceWindowTimezone
	}
	return s
}

// AgentPublicURL is the device listener URL written into enrollment tokens, or "" when
// no agent host is set.
func (s Snapshot) AgentPublicURL() string {
	if s.AgentHost == "" {
		return ""
	}
	host, port := splitAgentHost(s.AgentHost)
	return "https://" + net.JoinHostPort(host, port)
}

// AgentLeafHosts are the names the listener certificate must carry.
func (s Snapshot) AgentLeafHosts() []string {
	var out []string
	if s.AgentHost != "" {
		h, _ := splitAgentHost(s.AgentHost)
		out = append(out, h)
	}
	for _, h := range splitList(s.AgentExtraHosts) {
		out = append(out, h)
	}
	for _, u := range []string{s.DashboardURL, s.DashboardInternalURL} {
		if p, err := url.Parse(u); err == nil && p.Hostname() != "" {
			out = append(out, p.Hostname())
		}
	}
	return out
}

// TrustedProxyPrefixes parses TrustedProxies (validated on write).
func (s Snapshot) TrustedProxyPrefixes() []netip.Prefix {
	var out []netip.Prefix
	for _, v := range splitList(s.TrustedProxies) {
		if p, ok := parseProxy(v); ok {
			out = append(out, p)
		}
	}
	return out
}

// DashboardHTTPS reports whether admins reach the dashboard over https, so the session
// cookie must be Secure.
func (s Snapshot) DashboardHTTPS() bool { return strings.HasPrefix(s.DashboardURL, "https://") }

func splitAgentHost(v string) (string, string) {
	if h, p, err := net.SplitHostPort(v); err == nil {
		return h, p
	}
	return strings.Trim(v, "[]"), DefaultAgentPort
}

func splitList(v string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == ';' }) {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func parseProxy(v string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(v); err == nil {
		return p.Masked(), true
	}
	if a, err := netip.ParseAddr(v); err == nil {
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}

func validBaseURL(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && pki.ValidHost(u.Hostname()) &&
		(u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.User == nil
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
		{"enrollments per token per minute", s.EnrollPerTokenPerMinute, 1, 100000},
		{"enrollments per minute", s.EnrollGlobalPerMinute, 10, 1000000},
		{"backup retention count", s.BackupRetentionCount, 1, 365},
	} {
		if v.val < v.min || v.val > v.max {
			return invalid("%s must be %d..%d", v.name, v.min, v.max)
		}
	}
	if s.LoginLockMaxSeconds < s.LoginLockSeconds {
		return invalid("login lock max seconds must be at least login lock seconds")
	}
	if s.EnrollGlobalPerMinute < s.EnrollPerTokenPerMinute {
		return invalid("enrollments per minute must be at least the per-token limit")
	}
	for _, u := range []struct{ name, v string }{{"dashboard url", s.DashboardURL}, {"internal dashboard url", s.DashboardInternalURL}} {
		if u.v != "" && !validBaseURL(u.v) {
			return invalid("%s must be http(s)://host[:port] without a path", u.name)
		}
	}
	if s.AgentHost != "" {
		h, p := splitAgentHost(s.AgentHost)
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 || !pki.ValidHost(h) {
			return invalid("agent host must be host or host:port")
		}
	}
	for _, h := range splitList(s.AgentExtraHosts) {
		if !pki.ValidHost(h) {
			return invalid("%q is not a hostname or IP address", h)
		}
	}
	proxies := splitList(s.TrustedProxies)
	if len(proxies) > 32 {
		return invalid("at most 32 trusted proxies")
	}
	for _, v := range proxies {
		if _, ok := parseProxy(v); !ok {
			return invalid("%q is not an IP address or CIDR", v)
		}
	}
	if _, err := ValidatePublicCertsPEM(s.AgentAPKCAPEM); err != nil {
		return err
	}
	if !validHHMM(s.BackupTime) {
		return invalid("backup time must be HH:MM (00:00..23:59)")
	}
	if len(s.BackupDir) > 512 || strings.ContainsAny(s.BackupDir, "\x00\r\n") {
		return invalid("backup directory must be at most 512 characters without line breaks")
	}
	if !validHHMM(s.UpdatesWindowTime) {
		return invalid("updates window time must be HH:MM (00:00..23:59)")
	}
	if s.UpdatesChannel != "stable" && s.UpdatesChannel != "pilot" {
		return invalid("updates channel must be stable or pilot")
	}
	if s.AgentUpdateChannel != "stable" && s.AgentUpdateChannel != "pilot" {
		return invalid("agent update channel must be stable or pilot")
	}
	if s.AgentUpdateRolloutPercent < 0 || s.AgentUpdateRolloutPercent > 100 {
		return invalid("agent update rollout percent must be 0..100")
	}
	if !validHHMM(s.CentralMaintenanceWindowStart) || !validHHMM(s.CentralMaintenanceWindowEnd) {
		return invalid("central maintenance window must be HH:MM (00:00..23:59)")
	}
	if s.CentralMaintenanceWindowStart == s.CentralMaintenanceWindowEnd {
		return invalid("central maintenance window start and end must differ")
	}
	if _, err := time.LoadLocation(s.CentralMaintenanceWindowTimezone); err != nil {
		return invalid("central maintenance window timezone must be an IANA name such as UTC or Asia/Jakarta")
	}
	return nil
}

func validHHMM(v string) bool {
	if len(v) != 5 || v[2] != ':' {
		return false
	}
	for _, idx := range []int{0, 1, 3, 4} {
		if v[idx] < '0' || v[idx] > '9' {
			return false
		}
	}
	hh := int(v[0]-'0')*10 + int(v[1]-'0')
	mm := int(v[3]-'0')*10 + int(v[4]-'0')
	return hh >= 0 && hh <= 23 && mm >= 0 && mm <= 59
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
	DashboardURL, DashboardInternalURL         *string
	AgentHost, AgentExtraHosts                 *string
	TrustedProxies                             *string
	AgentAPKCAPEM                              *string
	EnrollPerTokenPerMinute                    *int
	EnrollGlobalPerMinute                      *int
	BackupEnabled                              *bool
	BackupTime                                 *string
	BackupDir                                  *string
	BackupRetentionCount                       *int
	BackupPassphrase                           *string
	UpdatesWindowEnabled                       *bool
	UpdatesWindowTime                          *string
	UpdatesChannel                             *string
	UpdatesLastNotifiedVersion                 *string
	AgentUpdateChannel                         *string
	AgentUpdateRolloutPercent                  *int
	CentralAutoApproveSyncLicense              *bool
	CentralAutoApproveBackup                   *bool
	CentralAutoApproveUpgrade                  *bool
	CentralMaintenanceWindowOn                 *bool
	CentralMaintenanceWindowStart              *string
	CentralMaintenanceWindowEnd                *string
	CentralMaintenanceWindowTimezone           *string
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
	// Network (Task 3).
	DashboardURL            string `json:"dashboard_url"`
	DashboardInternalURL    string `json:"dashboard_internal_url"`
	AgentHost               string `json:"agent_host"`
	AgentExtraHosts         string `json:"agent_extra_hosts"`
	TrustedProxies          string `json:"trusted_proxies"`
	AgentAPKCAPEM           string `json:"agent_apk_ca_pem"`
	AgentAPKCASet           bool   `json:"agent_apk_ca_set"`
	EnrollPerTokenPerMinute int    `json:"enroll_per_token_per_minute"`
	EnrollGlobalPerMinute   int    `json:"enroll_global_per_minute"`
	// Backup (Task 9).
	BackupEnabled        bool   `json:"backup_enabled"`
	BackupTime           string `json:"backup_time"`
	BackupDir            string `json:"backup_dir"`
	BackupRetentionCount int    `json:"backup_retention_count"`
	BackupPassphraseSet  bool   `json:"backup_passphrase_set"`
	// Updates & agent rollout (Task 16).
	UpdatesWindowEnabled      bool   `json:"updates_window_enabled"`
	UpdatesWindowTime         string `json:"updates_window_time"`
	UpdatesChannel            string `json:"updates_channel"`
	AgentUpdateChannel        string `json:"agent_update_channel"`
	AgentUpdateRolloutPercent int    `json:"agent_update_rollout_percent"`
	// Central console task policy (Item 258, Task 9).
	CentralAutoApproveSyncLicense    bool   `json:"central_auto_approve_sync_license"`
	CentralAutoApproveBackup         bool   `json:"central_auto_approve_backup"`
	CentralAutoApproveUpgrade        bool   `json:"central_auto_approve_upgrade"`
	CentralMaintenanceWindowOn       bool   `json:"central_maintenance_window_enabled"`
	CentralMaintenanceWindowStart    string `json:"central_maintenance_window_start"`
	CentralMaintenanceWindowEnd      string `json:"central_maintenance_window_end"`
	CentralMaintenanceWindowTimezone string `json:"central_maintenance_window_timezone"`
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
	base = withDefaults(base)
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
	safeCA, err := ValidatePublicCertsPEM(c.AgentAPKCAPEM)
	if err != nil {
		safeCA = ""
	}
	return Public{
		SMTPAddr: c.SMTPAddr, SMTPFrom: c.SMTPFrom, SMTPUser: c.SMTPUser, SMTPPasswordSet: c.SMTPPassword != "",
		TelegramBotTokenSet: c.TelegramBotToken != "", AlertEmailTo: c.AlertEmailTo, AlertTelegramChatID: c.AlertTelegramChatID,
		SessionHours: c.SessionHours, LoginMaxAttempts: c.LoginMaxAttempts, LoginLockSeconds: c.LoginLockSeconds,
		LoginLockMaxSeconds: c.LoginLockMaxSeconds, LoginIPBurst: c.LoginIPBurst, LoginIPPerMinute: c.LoginIPPerMinute,
		CustodyRetentionDays: c.CustodyRetentionDays, SecretsWritable: s.box != nil,
		DashboardURL: c.DashboardURL, DashboardInternalURL: c.DashboardInternalURL, AgentHost: c.AgentHost,
		AgentExtraHosts: c.AgentExtraHosts, TrustedProxies: c.TrustedProxies,
		AgentAPKCAPEM: safeCA, AgentAPKCASet: safeCA != "",
		EnrollPerTokenPerMinute: c.EnrollPerTokenPerMinute, EnrollGlobalPerMinute: c.EnrollGlobalPerMinute,
		BackupEnabled: c.BackupEnabled, BackupTime: c.BackupTime, BackupDir: c.BackupDir,
		BackupRetentionCount: c.BackupRetentionCount, BackupPassphraseSet: c.BackupPassphrase != "",
		UpdatesWindowEnabled: c.UpdatesWindowEnabled, UpdatesWindowTime: c.UpdatesWindowTime,
		UpdatesChannel: c.UpdatesChannel, AgentUpdateChannel: c.AgentUpdateChannel,
		AgentUpdateRolloutPercent:     c.AgentUpdateRolloutPercent,
		CentralAutoApproveSyncLicense: c.CentralAutoApproveSyncLicense, CentralAutoApproveBackup: c.CentralAutoApproveBackup,
		CentralAutoApproveUpgrade:        c.CentralAutoApproveUpgrade,
		CentralMaintenanceWindowOn:       c.CentralMaintenanceWindowOn,
		CentralMaintenanceWindowStart:    c.CentralMaintenanceWindowStart,
		CentralMaintenanceWindowEnd:      c.CentralMaintenanceWindowEnd,
		CentralMaintenanceWindowTimezone: c.CentralMaintenanceWindowTimezone,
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
	if bp := boolField(dst, key); bp != nil {
		var b bool
		if err := json.Unmarshal(value, &b); err != nil {
			return fmt.Errorf("setting %s is not a boolean", key)
		}
		*bp = b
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
	next, values, err := s.prepare(p)
	if err != nil {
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

// Check validates p against the current settings without writing anything: the setup
// wizard checks its network and mail values before it creates the organization.
func (s *Service) Check(p Patch) error {
	_, _, err := s.prepare(p)
	return err
}

// prepare merges p into the current snapshot, validates the result and encodes the changed
// keys.
func (s *Service) prepare(p Patch) (Snapshot, map[string][]byte, error) {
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
	putBool := func(key string, v *bool, dst *bool) {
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
		{KeyDashboardURL, p.DashboardURL, &next.DashboardURL}, {KeyDashboardInternalURL, p.DashboardInternalURL, &next.DashboardInternalURL},
		{KeyAgentHost, p.AgentHost, &next.AgentHost}, {KeyAgentExtraHosts, p.AgentExtraHosts, &next.AgentExtraHosts},
		{KeyTrustedProxies, p.TrustedProxies, &next.TrustedProxies}, {KeyAgentAPKCAPEM, p.AgentAPKCAPEM, &next.AgentAPKCAPEM},
		{KeyBackupTime, p.BackupTime, &next.BackupTime}, {KeyBackupDir, p.BackupDir, &next.BackupDir},
		{KeyBackupPassphrase, p.BackupPassphrase, &next.BackupPassphrase},
		{KeyUpdatesWindowTime, p.UpdatesWindowTime, &next.UpdatesWindowTime},
		{KeyUpdatesChannel, p.UpdatesChannel, &next.UpdatesChannel},
		{KeyUpdatesLastNotifiedVer, p.UpdatesLastNotifiedVersion, &next.UpdatesLastNotifiedVersion},
		{KeyAgentUpdateChannel, p.AgentUpdateChannel, &next.AgentUpdateChannel},
		{KeyCentralWindowStart, p.CentralMaintenanceWindowStart, &next.CentralMaintenanceWindowStart},
		{KeyCentralWindowEnd, p.CentralMaintenanceWindowEnd, &next.CentralMaintenanceWindowEnd},
		{KeyCentralWindowTimezone, p.CentralMaintenanceWindowTimezone, &next.CentralMaintenanceWindowTimezone},
	} {
		if err := putStr(f.key, f.v, f.dst); err != nil {
			return Snapshot{}, nil, err
		}
	}
	putBool(KeyBackupEnabled, p.BackupEnabled, &next.BackupEnabled)
	putBool(KeyUpdatesWindowEnabled, p.UpdatesWindowEnabled, &next.UpdatesWindowEnabled)
	putBool(KeyCentralAutoApproveSync, p.CentralAutoApproveSyncLicense, &next.CentralAutoApproveSyncLicense)
	putBool(KeyCentralAutoApproveBackup, p.CentralAutoApproveBackup, &next.CentralAutoApproveBackup)
	putBool(KeyCentralAutoApproveUpgr, p.CentralAutoApproveUpgrade, &next.CentralAutoApproveUpgrade)
	putBool(KeyCentralWindowEnabled, p.CentralMaintenanceWindowOn, &next.CentralMaintenanceWindowOn)
	putInt(KeySessionHours, p.SessionHours, &next.SessionHours)
	putInt(KeyLoginMaxAttempts, p.LoginMaxAttempts, &next.LoginMaxAttempts)
	putInt(KeyLoginLockSeconds, p.LoginLockSeconds, &next.LoginLockSeconds)
	putInt(KeyLoginLockMaxSecs, p.LoginLockMaxSeconds, &next.LoginLockMaxSeconds)
	putInt(KeyLoginIPBurst, p.LoginIPBurst, &next.LoginIPBurst)
	putInt(KeyLoginIPPerMinute, p.LoginIPPerMinute, &next.LoginIPPerMinute)
	putInt(KeyCustodyRetentionDy, p.CustodyRetentionDays, &next.CustodyRetentionDays)
	putInt(KeyEnrollPerToken, p.EnrollPerTokenPerMinute, &next.EnrollPerTokenPerMinute)
	putInt(KeyEnrollGlobal, p.EnrollGlobalPerMinute, &next.EnrollGlobalPerMinute)
	putInt(KeyBackupRetentionCount, p.BackupRetentionCount, &next.BackupRetentionCount)
	putInt(KeyAgentUpdateRolloutPct, p.AgentUpdateRolloutPercent, &next.AgentUpdateRolloutPercent)
	if err := next.Validate(); err != nil {
		return Snapshot{}, nil, err
	}
	if p.AgentAPKCAPEM != nil {
		norm, err := ValidatePublicCertsPEM(next.AgentAPKCAPEM)
		if err != nil {
			return Snapshot{}, nil, err
		}
		next.AgentAPKCAPEM = norm
		enc, err := s.encode(KeyAgentAPKCAPEM, norm)
		if err != nil {
			return Snapshot{}, nil, err
		}
		values[KeyAgentAPKCAPEM] = enc
	}
	return next, values, nil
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
		{KeyAgentHost, env.AgentHost, ""}, {KeyTrustedProxies, env.TrustedProxies, ""},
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
	case KeyDashboardURL:
		dst.DashboardURL = v
	case KeyDashboardInternalURL:
		dst.DashboardInternalURL = v
	case KeyAgentHost:
		dst.AgentHost = v
	case KeyAgentExtraHosts:
		dst.AgentExtraHosts = v
	case KeyTrustedProxies:
		dst.TrustedProxies = v
	case KeyAgentAPKCAPEM:
		dst.AgentAPKCAPEM = v
	case KeyBackupTime:
		dst.BackupTime = v
	case KeyBackupDir:
		dst.BackupDir = v
	case KeyBackupPassphrase:
		dst.BackupPassphrase = v
	case KeyUpdatesWindowTime:
		dst.UpdatesWindowTime = v
	case KeyUpdatesChannel:
		dst.UpdatesChannel = v
	case KeyUpdatesLastNotifiedVer:
		dst.UpdatesLastNotifiedVersion = v
	case KeyAgentUpdateChannel:
		dst.AgentUpdateChannel = v
	case KeyCentralWindowStart:
		dst.CentralMaintenanceWindowStart = v
	case KeyCentralWindowEnd:
		dst.CentralMaintenanceWindowEnd = v
	case KeyCentralWindowTimezone:
		dst.CentralMaintenanceWindowTimezone = v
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
	case KeyEnrollPerToken:
		return &dst.EnrollPerTokenPerMinute
	case KeyEnrollGlobal:
		return &dst.EnrollGlobalPerMinute
	case KeyBackupRetentionCount:
		return &dst.BackupRetentionCount
	case KeyAgentUpdateRolloutPct:
		return &dst.AgentUpdateRolloutPercent
	}
	return nil
}

func boolField(dst *Snapshot, key string) *bool {
	switch key {
	case KeyBackupEnabled:
		return &dst.BackupEnabled
	case KeyUpdatesWindowEnabled:
		return &dst.UpdatesWindowEnabled
	case KeyCentralAutoApproveSync:
		return &dst.CentralAutoApproveSyncLicense
	case KeyCentralAutoApproveBackup:
		return &dst.CentralAutoApproveBackup
	case KeyCentralAutoApproveUpgr:
		return &dst.CentralAutoApproveUpgrade
	case KeyCentralWindowEnabled:
		return &dst.CentralMaintenanceWindowOn
	}
	return nil
}

// ValidatePublicCertsPEM strictly validates an optional PEM bundle of X.509 CERTIFICATE blocks:
// empty clears the setting; non-empty must be <= 64 KiB, contain at least one valid X.509
// certificate, and must reject private keys, non-certificate PEM blocks, or trailing invalid PEM.
func ValidatePublicCertsPEM(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > MaxAgentAPKCAPEMBytes {
		return "", invalid("agent APK CA certificate must be at most 64 KiB")
	}
	rest := []byte(trimmed)
	var blocks []string
	for {
		rest = bytes.TrimLeft(rest, " \t\r\n")
		if len(rest) == 0 {
			break
		}
		if !bytes.HasPrefix(rest, []byte("-----BEGIN ")) {
			return "", invalid("agent APK CA certificate contains invalid PEM data")
		}
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil {
			return "", invalid("agent APK CA certificate contains invalid PEM data")
		}
		if strings.Contains(strings.ToUpper(blk.Type), "PRIVATE KEY") {
			return "", invalid("agent APK CA certificate must not contain private keys")
		}
		if blk.Type != "CERTIFICATE" || len(blk.Headers) > 0 {
			return "", invalid("agent APK CA certificate must contain only public X.509 CERTIFICATE blocks")
		}
		if _, err := x509.ParseCertificate(blk.Bytes); err != nil {
			return "", invalid("agent APK CA certificate contains an invalid X.509 certificate")
		}
		blocks = append(blocks, strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: blk.Bytes}))))
	}
	if len(blocks) == 0 {
		return "", invalid("agent APK CA certificate contains no valid X.509 certificates")
	}
	return strings.Join(blocks, "\n"), nil
}

// ExtractPublicCertsPEM keeps only valid public X.509 CERTIFICATE blocks and discards any
// private key or header-bearing PEM blocks so secrets never leave the process.
func ExtractPublicCertsPEM(raw []byte) string {
	rest := raw
	var blocks []string
	for {
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil {
			break
		}
		if blk.Type != "CERTIFICATE" || len(blk.Headers) > 0 {
			continue
		}
		if _, err := x509.ParseCertificate(blk.Bytes); err != nil {
			continue
		}
		blocks = append(blocks, strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: blk.Bytes}))))
	}
	return strings.Join(blocks, "\n")
}
