package licenseserver

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/backup"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

const (
	SettingPublicURL            = "network.public_url"
	SettingTrustedProxies       = "network.trusted_proxies"
	SettingSMTPAddr             = "notify.smtp_addr"
	SettingSMTPFrom             = "notify.smtp_from"
	SettingSMTPUser             = "notify.smtp_user"
	SettingSMTPPassword         = "notify.smtp_password"
	SettingAlertEmailTo         = "notify.alert_email_to"
	SettingTelegramBotToken     = "notify.telegram_bot_token"
	SettingTelegramChatID       = "notify.telegram_chat_id"
	SettingReleaseStorageDir    = "releases.storage_dir"
	SettingBackupEnabled        = "backup.enabled"
	SettingBackupTime           = "backup.time"
	SettingBackupDir            = "backup.dir"
	SettingBackupRetention      = "backup.retention_count"
	SettingBackupPassphrase     = "backup.passphrase"
	SettingRecoveryPackStale    = "authority.recovery_pack_stale"
	SettingLastRecoveryPackAt   = "authority.last_recovery_pack_at"
	SettingLastBackupAt         = "backup.last_run_at"
	SettingUpdatesWindowEnabled = "updates.window_enabled"
	SettingUpdatesWindowTime    = "updates.window_time"
	SettingUpdatesChannel       = "updates.channel"
	SetupCodeFilename           = "setup-code.txt"
	defaultBackupRetentionDays  = 7
)

type SetupState struct {
	CodeHash                 []byte
	CodeCreatedAt            *time.Time
	RecoveryPackDownloadedAt *time.Time
	CompletedAt              *time.Time
}

type SetupStatus struct {
	Required bool `json:"required"`
	// TotpSkipAvailable tells the wizard it may offer the first-owner "skip for now" path
	// (MDM #225): true only while first-run setup is still pending. When setup is complete
	// the wizard never runs, so the field is always false outside fresh installs.
	TotpSkipAvailable      bool               `json:"totp_skip_available"`
	RecoveryPackDownloaded bool               `json:"recovery_pack_downloaded"`
	OperatorCount          int                `json:"operator_count"`
	PublicKeys             []AuthorityKeyInfo `json:"public_keys,omitempty"`
	// PublicURL is the wizard's starting value (CENDORYX_CENTRAL_PUBLIC_URL), sent only while
	// setup is pending.
	PublicURL string `json:"public_url,omitempty"`
}

type BackupRun struct {
	ID           string     `json:"id"`
	Trigger      string     `json:"trigger"`
	Status       string     `json:"status"`
	FileName     string     `json:"file_name"`
	SizeBytes    int64      `json:"size_bytes"`
	SHA256       string     `json:"sha256"`
	ErrorMessage string     `json:"error_message,omitempty"`
	StartedAt    time.Time  `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
}

type ServerSettingsPublic struct {
	PublicURL            string     `json:"public_url"`
	TrustedProxies       string     `json:"trusted_proxies"`
	SMTPAddr             string     `json:"smtp_addr"`
	SMTPFrom             string     `json:"smtp_from"`
	SMTPUser             string     `json:"smtp_user"`
	SMTPPasswordSet      bool       `json:"smtp_password_set"`
	AlertEmailTo         string     `json:"alert_email_to"`
	TelegramBotTokenSet  bool       `json:"telegram_bot_token_set"`
	TelegramChatID       string     `json:"telegram_chat_id"`
	ReleaseStorageDir    string     `json:"release_storage_dir"`
	BackupEnabled        bool       `json:"backup_enabled"`
	BackupTime           string     `json:"backup_time"`
	BackupDir            string     `json:"backup_dir"`
	BackupRetentionCount int        `json:"backup_retention_count"`
	BackupPassphraseSet  bool       `json:"backup_passphrase_set"`
	RecoveryPackStale    bool       `json:"recovery_pack_stale"`
	LastRecoveryPackAt   *time.Time `json:"last_recovery_pack_at,omitempty"`
	LastBackupAt         *time.Time `json:"last_backup_at,omitempty"`
	UpdatesWindowEnabled bool       `json:"updates_window_enabled"`
	UpdatesWindowTime    string     `json:"updates_window_time"`
	UpdatesChannel       string     `json:"updates_channel"`
	// Filled for GET /v1/settings only: the zone BackupTime is read in, and the next run.
	ServerTimezone string     `json:"server_timezone,omitempty"`
	NextBackupAt   *time.Time `json:"next_backup_at,omitempty"`
}

type SettingsPatch struct {
	PublicURL            *string `json:"public_url"`
	TrustedProxies       *string `json:"trusted_proxies"`
	SMTPAddr             *string `json:"smtp_addr"`
	SMTPFrom             *string `json:"smtp_from"`
	SMTPUser             *string `json:"smtp_user"`
	SMTPPassword         *string `json:"smtp_password"`
	AlertEmailTo         *string `json:"alert_email_to"`
	TelegramBotToken     *string `json:"telegram_bot_token"`
	TelegramChatID       *string `json:"telegram_chat_id"`
	ReleaseStorageDir    *string `json:"release_storage_dir"`
	BackupEnabled        *bool   `json:"backup_enabled"`
	BackupTime           *string `json:"backup_time"`
	BackupDir            *string `json:"backup_dir"`
	BackupRetentionCount *int    `json:"backup_retention_count"`
	BackupPassphrase     *string `json:"backup_passphrase"`
	UpdatesWindowEnabled *bool   `json:"updates_window_enabled"`
	UpdatesWindowTime    *string `json:"updates_window_time"`
	UpdatesChannel       *string `json:"updates_channel"`
}

type sealedSetting struct {
	Sealed string `json:"sealed"`
}

const setupAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func generateSetupCode() (string, error) {
	var raw [20]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	chars := make([]byte, 20)
	for i, b := range raw {
		chars[i] = setupAlphabet[int(b)%len(setupAlphabet)]
	}
	return fmt.Sprintf("%s-%s-%s-%s", string(chars[0:5]), string(chars[5:10]), string(chars[10:15]), string(chars[15:20])), nil
}

func normalizeSetupCode(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func hashSetupCode(code string) []byte {
	sum := sha256.Sum256([]byte(normalizeSetupCode(code)))
	return sum[:]
}

// EnsureSetupCode checks if first-run setup is needed (no operators yet). If needed, it
// generates a fresh 100-bit one-time setup code, stores its SHA-256 hash, and writes
// <dataDir>/setup-code.txt (0600).
func EnsureSetupCode(ctx context.Context, st Store, dataDir string, now time.Time) (string, bool, error) {
	count, err := st.CountOperators(ctx)
	if err != nil {
		return "", false, err
	}
	state, err := st.GetSetupState(ctx)
	if err != nil {
		return "", false, err
	}
	if count > 0 || state.CompletedAt != nil {
		RemoveSetupCodeFile(dataDir)
		return "", false, nil
	}
	code, err := generateSetupCode()
	if err != nil {
		return "", false, err
	}
	if err := st.SetSetupCodeHash(ctx, hashSetupCode(code), now); err != nil {
		return "", false, err
	}
	if strings.TrimSpace(dataDir) != "" {
		if err := os.MkdirAll(dataDir, 0o750); err != nil {
			return "", false, err
		}
		p := filepath.Join(dataDir, SetupCodeFilename)
		if err := os.WriteFile(p, []byte(code+"\n"), 0o600); err != nil {
			return "", false, err
		}
	}
	return code, true, nil
}

func RemoveSetupCodeFile(dataDir string) {
	if strings.TrimSpace(dataDir) == "" {
		return
	}
	_ = os.Remove(filepath.Join(dataDir, SetupCodeFilename))
}

func defaultBackupDir(dataDir string) string {
	if strings.TrimSpace(dataDir) == "" {
		return ""
	}
	return filepath.Join(dataDir, "backups")
}

func defaultReleasesDir(dataDir string) string {
	if strings.TrimSpace(dataDir) == "" {
		return ""
	}
	return filepath.Join(dataDir, "releases")
}

var ErrBackupPassphraseRequired = errors.New("backup passphrase (>= 12 chars) must be configured before running backups")

func ReadPublicSettings(ctx context.Context, st Store, dataDir string) (ServerSettingsPublic, error) {
	return readPublicSettings(ctx, st, dataDir)
}

func readPublicSettings(ctx context.Context, st Store, dataDir string) (ServerSettingsPublic, error) {
	rows, err := st.GetAllServerSettings(ctx)
	if err != nil {
		return ServerSettingsPublic{}, err
	}
	out := ServerSettingsPublic{
		ReleaseStorageDir:    defaultReleasesDir(dataDir),
		BackupTime:           "02:30",
		BackupDir:            defaultBackupDir(dataDir),
		BackupRetentionCount: defaultBackupRetentionDays,
		UpdatesWindowTime:    "03:00",
		UpdatesChannel:       "stable",
	}
	decodeString(rows[SettingPublicURL], &out.PublicURL)
	decodeString(rows[SettingTrustedProxies], &out.TrustedProxies)
	decodeString(rows[SettingSMTPAddr], &out.SMTPAddr)
	decodeString(rows[SettingSMTPFrom], &out.SMTPFrom)
	decodeString(rows[SettingSMTPUser], &out.SMTPUser)
	out.SMTPPasswordSet = isSealedSet(rows[SettingSMTPPassword])
	decodeString(rows[SettingAlertEmailTo], &out.AlertEmailTo)
	out.TelegramBotTokenSet = isSealedSet(rows[SettingTelegramBotToken])
	decodeString(rows[SettingTelegramChatID], &out.TelegramChatID)
	if v := ""; decodeString(rows[SettingReleaseStorageDir], &v) && v != "" {
		out.ReleaseStorageDir = v
	}
	decodeBool(rows[SettingBackupEnabled], &out.BackupEnabled)
	if v := ""; decodeString(rows[SettingBackupTime], &v) && v != "" {
		out.BackupTime = v
	}
	if v := ""; decodeString(rows[SettingBackupDir], &v) && v != "" {
		out.BackupDir = v
	}
	if n := 0; decodeInt(rows[SettingBackupRetention], &n) && n > 0 {
		out.BackupRetentionCount = n
	}
	out.BackupPassphraseSet = isSealedSet(rows[SettingBackupPassphrase])
	decodeBool(rows[SettingRecoveryPackStale], &out.RecoveryPackStale)
	out.LastRecoveryPackAt = decodeTime(rows[SettingLastRecoveryPackAt])
	out.LastBackupAt = decodeTime(rows[SettingLastBackupAt])
	decodeBool(rows[SettingUpdatesWindowEnabled], &out.UpdatesWindowEnabled)
	if v := ""; decodeString(rows[SettingUpdatesWindowTime], &v) && v != "" {
		out.UpdatesWindowTime = v
	}
	if v := ""; decodeString(rows[SettingUpdatesChannel], &v) && (v == "stable" || v == "pilot") {
		out.UpdatesChannel = v
	}
	return out, nil
}

func validateAndPrepareSettingsPatch(patch SettingsPatch, box *secretbox.Box, bootstrapPath string, existingBackupEnabled, hasSavedBackupPassphrase bool) (map[string][]byte, []string, error) {
	out := make(map[string][]byte)
	var keys []string
	setStr := func(key, val string) {
		b, _ := json.Marshal(strings.TrimSpace(val))
		out[key] = b
		keys = append(keys, key)
	}
	setSealed := func(key, plain string) error {
		plain = strings.TrimSpace(plain)
		if plain == "" {
			b, _ := json.Marshal(sealedSetting{Sealed: ""})
			out[key] = b
			keys = append(keys, key)
			return nil
		}
		if box == nil {
			return errors.New("master key is not configured")
		}
		ct, err := box.Seal([]byte(plain), "ls_setting:"+key)
		if err != nil {
			return err
		}
		b, _ := json.Marshal(sealedSetting{Sealed: ct})
		out[key] = b
		keys = append(keys, key)
		return nil
	}

	if patch.PublicURL != nil {
		u := strings.TrimRight(strings.TrimSpace(*patch.PublicURL), "/")
		if u != "" {
			parsed, err := url.Parse(u)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				return nil, nil, errors.New("public_url must be a valid http:// or https:// URL")
			}
		}
		setStr(SettingPublicURL, u)
	}
	if patch.TrustedProxies != nil {
		raw := strings.TrimSpace(*patch.TrustedProxies)
		if _, err := ParseTrustedProxies(raw); err != nil {
			return nil, nil, err
		}
		setStr(SettingTrustedProxies, raw)
	}
	if patch.SMTPAddr != nil {
		addr := strings.TrimSpace(*patch.SMTPAddr)
		if addr != "" {
			if _, _, err := net.SplitHostPort(addr); err != nil {
				return nil, nil, errors.New("smtp_addr must be host:port")
			}
		}
		setStr(SettingSMTPAddr, addr)
	}
	if patch.SMTPFrom != nil {
		setStr(SettingSMTPFrom, *patch.SMTPFrom)
	}
	if patch.SMTPUser != nil {
		setStr(SettingSMTPUser, *patch.SMTPUser)
	}
	if patch.SMTPPassword != nil {
		if err := setSealed(SettingSMTPPassword, *patch.SMTPPassword); err != nil {
			return nil, nil, err
		}
	}
	if patch.AlertEmailTo != nil {
		setStr(SettingAlertEmailTo, *patch.AlertEmailTo)
	}
	if patch.TelegramBotToken != nil {
		if err := setSealed(SettingTelegramBotToken, *patch.TelegramBotToken); err != nil {
			return nil, nil, err
		}
	}
	if patch.TelegramChatID != nil {
		setStr(SettingTelegramChatID, *patch.TelegramChatID)
	}
	if patch.ReleaseStorageDir != nil {
		cleanDir, err := validateSafeStorageDir("release_storage_dir", *patch.ReleaseStorageDir, bootstrapPath)
		if err != nil {
			return nil, nil, err
		}
		setStr(SettingReleaseStorageDir, cleanDir)
	}
	if patch.BackupEnabled != nil {
		b, _ := json.Marshal(*patch.BackupEnabled)
		out[SettingBackupEnabled] = b
		keys = append(keys, SettingBackupEnabled)
	}
	if patch.BackupTime != nil {
		bt := strings.TrimSpace(*patch.BackupTime)
		if err := validateHHMM(bt); err != nil {
			return nil, nil, err
		}
		setStr(SettingBackupTime, bt)
	}
	if patch.BackupDir != nil {
		cleanDir, err := validateSafeStorageDir("backup_dir", *patch.BackupDir, bootstrapPath)
		if err != nil {
			return nil, nil, err
		}
		setStr(SettingBackupDir, cleanDir)
	}
	if patch.BackupRetentionCount != nil {
		if *patch.BackupRetentionCount < 1 || *patch.BackupRetentionCount > 365 {
			return nil, nil, errors.New("backup_retention_count must be between 1 and 365")
		}
		b, _ := json.Marshal(*patch.BackupRetentionCount)
		out[SettingBackupRetention] = b
		keys = append(keys, SettingBackupRetention)
	}
	if patch.BackupPassphrase != nil {
		trimmed := strings.TrimSpace(*patch.BackupPassphrase)
		if len(trimmed) < 12 {
			return nil, nil, errors.New("backup_passphrase must be at least 12 characters")
		}
		if err := setSealed(SettingBackupPassphrase, trimmed); err != nil {
			return nil, nil, err
		}
	}
	if patch.BackupEnabled != nil && *patch.BackupEnabled && !existingBackupEnabled && !hasSavedBackupPassphrase {
		hasNewPassphrase := patch.BackupPassphrase != nil && len(strings.TrimSpace(*patch.BackupPassphrase)) >= 12
		if !hasNewPassphrase {
			return nil, nil, errors.New("backup_passphrase must be at least 12 characters before enabling automated backups")
		}
	}
	if patch.UpdatesWindowEnabled != nil {
		b, _ := json.Marshal(*patch.UpdatesWindowEnabled)
		out[SettingUpdatesWindowEnabled] = b
		keys = append(keys, SettingUpdatesWindowEnabled)
	}
	if patch.UpdatesWindowTime != nil {
		ut := strings.TrimSpace(*patch.UpdatesWindowTime)
		if err := validateHHMM(ut); err != nil {
			return nil, nil, errors.New("updates_window_time must be valid 24-hour HH:MM")
		}
		setStr(SettingUpdatesWindowTime, ut)
	}
	if patch.UpdatesChannel != nil {
		ch := strings.TrimSpace(*patch.UpdatesChannel)
		if ch != "stable" && ch != "pilot" {
			return nil, nil, errors.New("updates_channel must be stable or pilot")
		}
		setStr(SettingUpdatesChannel, ch)
	}
	sort.Strings(keys)
	return out, keys, nil
}

// ParseTrustedProxies parses a comma/whitespace-separated list of IP addresses or CIDRs
// into normalized netip.Prefix entries.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out []netip.Prefix
	for _, tok := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	}) {
		if strings.Contains(tok, "/") {
			p, err := netip.ParsePrefix(tok)
			if err != nil {
				return nil, fmt.Errorf("trusted_proxies entry %q must be an IP or CIDR", tok)
			}
			if a := p.Addr(); a.Is4In6() {
				bits := p.Bits() - 96
				if bits < 0 {
					bits = 0
				}
				p = netip.PrefixFrom(a.Unmap(), bits)
			}
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(tok)
		if err != nil {
			return nil, fmt.Errorf("trusted_proxies entry %q must be an IP or CIDR", tok)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

func hasDotDotSegment(raw string) bool {
	for _, seg := range strings.FieldsFunc(raw, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isForbiddenSystemDir(clean string) bool {
	norm := strings.ToLower(filepath.ToSlash(clean))
	if norm == "/" {
		return true
	}
	if len(norm) == 3 && norm[1] == ':' && norm[2] == '/' {
		return true
	}
	prefixes := []string{"/etc", "/bin", "/sbin", "/usr", "/boot", "/lib", "/lib64", "/proc", "/sys", "/dev", "c:/windows"}
	for _, p := range prefixes {
		if norm == p || strings.HasPrefix(norm, p+"/") {
			return true
		}
	}
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		sr := strings.ToLower(filepath.ToSlash(filepath.Clean(sysRoot)))
		if norm == sr || strings.HasPrefix(norm, sr+"/") {
			return true
		}
	}
	return false
}

func isSameOrParentDir(candidate, target string) bool {
	c := filepath.Clean(candidate)
	t := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		c = strings.ToLower(c)
		t = strings.ToLower(t)
	}
	if c == t {
		return true
	}
	rel, err := filepath.Rel(c, t)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func validateSafeStorageDir(field, raw, bootstrapPath string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if hasDotDotSegment(trimmed) {
		return "", fmt.Errorf("%s must not contain '..' path segments", field)
	}
	clean := filepath.Clean(trimmed)
	if !filepath.IsAbs(clean) {
		return "", fmt.Errorf("%s must be an absolute path", field)
	}
	if isForbiddenSystemDir(clean) {
		return "", fmt.Errorf("%s must not point to a system directory", field)
	}
	if strings.TrimSpace(bootstrapPath) != "" {
		bootDir := filepath.Dir(strings.TrimSpace(bootstrapPath))
		if isSameOrParentDir(clean, bootDir) {
			return "", fmt.Errorf("%s must not equal or contain the bootstrap configuration directory", field)
		}
	}
	return clean, nil
}

func validateHHMM(v string) error {
	parts := strings.Split(v, ":")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return errors.New("backup_time must be HH:MM")
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return errors.New("backup_time must be valid 24-hour HH:MM")
	}
	return nil
}

func openSealedSetting(raw []byte, box *secretbox.Box, key string) string {
	if len(raw) == 0 || box == nil {
		return ""
	}
	var sw sealedSetting
	if json.Unmarshal(raw, &sw) != nil || sw.Sealed == "" {
		return ""
	}
	plain, err := box.Open(sw.Sealed, "ls_setting:"+key)
	if err != nil {
		return ""
	}
	return string(plain)
}

func RunBackup(ctx context.Context, opts Options, trigger string) (BackupRun, error) {
	now := opts.now()
	pubSet, err := readPublicSettings(ctx, opts.Store, opts.DataDir)
	if err != nil {
		return BackupRun{}, err
	}
	destDir := pubSet.BackupDir
	if strings.TrimSpace(destDir) == "" {
		return BackupRun{}, errors.New("backup destination directory is not configured")
	}
	rows, err := opts.Store.GetAllServerSettings(ctx)
	if err != nil {
		return BackupRun{}, err
	}
	passphrase := strings.TrimSpace(openSealedSetting(rows[SettingBackupPassphrase], opts.Box, SettingBackupPassphrase))
	if len(passphrase) < 12 {
		return BackupRun{}, ErrBackupPassphraseRequired
	}

	run := BackupRun{
		Trigger:   trigger,
		Status:    "running",
		StartedAt: now,
	}
	run, err = opts.Store.InsertBackupRun(ctx, run)
	if err != nil {
		return BackupRun{}, err
	}

	finishErr := func(e error) (BackupRun, error) {
		fin := opts.now()
		_ = opts.Store.FinishBackupRun(ctx, run.ID, "failed", "", 0, "", e.Error(), fin)
		run.Status = "failed"
		run.ErrorMessage = e.Error()
		run.FinishedAt = &fin
		return run, e
	}

	if err := os.MkdirAll(destDir, 0o750); err != nil {
		return finishErr(fmt.Errorf("create backup directory: %w", err))
	}
	tmpDir, err := os.MkdirTemp("", "cdx-ls-bk-*")
	if err != nil {
		return finishErr(err)
	}
	defer os.RemoveAll(tmpDir)

	dumpPath := filepath.Join(tmpDir, "db.dump")
	if opts.BackupDumpFunc != nil {
		if err := opts.BackupDumpFunc(ctx, dumpPath); err != nil {
			return finishErr(err)
		}
	} else if opts.DatabaseURL != "" {
		if err := execPgDump(ctx, opts.PgDumpPath, opts.DatabaseURL, dumpPath); err != nil {
			return finishErr(err)
		}
	} else {
		if err := os.WriteFile(dumpPath, []byte{}, 0o600); err != nil {
			return finishErr(err)
		}
	}

	fileName := fmt.Sprintf("cendoryx-license-%s-%s.zip", trigger, now.UTC().Format("20060102T150405Z"))
	outPath := filepath.Join(destDir, fileName)
	if err := writeLicenseBackupZip(outPath, dumpPath, opts.BootstrapPath, passphrase); err != nil {
		return finishErr(err)
	}

	size, digest, err := fileSizeAndSHA256(outPath)
	if err != nil {
		return finishErr(err)
	}
	fin := opts.now()
	if err := opts.Store.FinishBackupRun(ctx, run.ID, "succeeded", fileName, size, digest, "", fin); err != nil {
		return BackupRun{}, err
	}
	tsJSON, _ := json.Marshal(fin.UTC().Format(time.RFC3339))
	_ = opts.Store.PutServerSettings(ctx, map[string][]byte{SettingLastBackupAt: tsJSON}, "backup", fin)
	pruneOldBackups(destDir, pubSet.BackupRetentionCount)

	run.Status = "succeeded"
	run.FileName = fileName
	run.SizeBytes = size
	run.SHA256 = digest
	run.FinishedAt = &fin
	return run, nil
}

func escapePgPass(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	return strings.ReplaceAll(v, `:`, `\:`)
}

var pgURIUserInfoPattern = regexp.MustCompile(`(?i)\b(postgres(?:ql)?://)([^\s/@]+@)`)

func sanitizePgDumpOutput(rawOut, dbURL string) string {
	safe := strings.TrimSpace(rawOut)
	if safe == "" {
		return ""
	}
	trimmedDSN := strings.TrimSpace(dbURL)
	if trimmedDSN != "" {
		safe = strings.ReplaceAll(safe, trimmedDSN, "[redacted-dsn]")
		if u, err := url.Parse(trimmedDSN); err == nil && u.User != nil {
			if pass, hasPass := u.User.Password(); hasPass && pass != "" {
				safe = strings.ReplaceAll(safe, pass, "[REDACTED]")
				if escaped := url.QueryEscape(pass); escaped != "" && escaped != pass {
					safe = strings.ReplaceAll(safe, escaped, "[REDACTED]")
				}
			}
		}
	}
	return pgURIUserInfoPattern.ReplaceAllString(safe, "${1}[REDACTED]@")
}

func preparePgDumpCommand(ctx context.Context, bin, dbURL, outFile string) (*exec.Cmd, func(), error) {
	cleanup := func() {}
	if strings.ContainsAny(dbURL, "\r\n\x00") {
		return nil, cleanup, errors.New("database DSN contains invalid control characters")
	}
	trimmed := strings.TrimSpace(dbURL)
	if trimmed == "" {
		return nil, cleanup, errors.New("database DSN is required for pg_dump")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, cleanup, errors.New("invalid database DSN format for pg_dump")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "postgres" && scheme != "postgresql" {
		return nil, cleanup, errors.New("unsupported database DSN scheme for pg_dump")
	}
	q := u.Query()
	for k := range q {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "password", "passfile":
			return nil, cleanup, fmt.Errorf("database DSN query parameter %q is not permitted for pg_dump", strings.ToLower(strings.TrimSpace(k)))
		}
	}

	safeURL := u.String()
	var extraEnv []string

	if u.User != nil {
		if pass, hasPass := u.User.Password(); hasPass {
			for k := range q {
				switch strings.ToLower(strings.TrimSpace(k)) {
				case "host", "hostaddr", "dbname", "user", "port", "service":
					return nil, cleanup, fmt.Errorf("database DSN query parameter %q is not permitted with credentials for pg_dump", strings.ToLower(strings.TrimSpace(k)))
				}
			}
			host := u.Hostname()
			if host == "" || host == "*" || strings.ContainsAny(host, ",/\r\n\x00") {
				return nil, cleanup, errors.New("database DSN with credentials requires an explicit host")
			}
			port := u.Port()
			if port == "" {
				port = "*"
			}
			if strings.ContainsAny(port, ",/\r\n\x00") {
				return nil, cleanup, errors.New("database DSN with credentials has invalid port")
			}
			dbname := strings.TrimPrefix(u.Path, "/")
			if dbname == "" || dbname == "*" || strings.ContainsAny(dbname, "/\r\n\x00") {
				return nil, cleanup, errors.New("database DSN with credentials requires an explicit database name")
			}
			username := u.User.Username()
			if username == "" || username == "*" || strings.ContainsAny(username, "\r\n\x00") {
				return nil, cleanup, errors.New("database DSN with credentials requires an explicit username")
			}
			line := fmt.Sprintf("%s:%s:%s:%s:%s\n",
				escapePgPass(host),
				escapePgPass(port),
				escapePgPass(dbname),
				escapePgPass(username),
				escapePgPass(pass),
			)
			f, err := os.CreateTemp("", "cdx-pgpass-*")
			if err != nil {
				return nil, cleanup, fmt.Errorf("create pgpass file: %w", err)
			}
			pgpassPath := f.Name()
			cleanup = func() { _ = os.Remove(pgpassPath) }
			if err := os.Chmod(pgpassPath, 0o600); err != nil {
				_ = f.Close()
				cleanup()
				return nil, func() {}, fmt.Errorf("chmod pgpass file: %w", err)
			}
			if _, err := f.WriteString(line); err != nil {
				_ = f.Close()
				cleanup()
				return nil, func() {}, fmt.Errorf("write pgpass file: %w", err)
			}
			if err := f.Close(); err != nil {
				cleanup()
				return nil, func() {}, fmt.Errorf("close pgpass file: %w", err)
			}
			u.User = url.User(username)
			safeURL = u.String()
			extraEnv = append(extraEnv, "PGPASSFILE="+pgpassPath)
		}
	}

	cmd := exec.CommandContext(ctx, bin, "-Fc", "-d", safeURL, "-f", outFile)
	if len(extraEnv) > 0 {
		env := make([]string, 0, len(os.Environ())+len(extraEnv))
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "PGPASSFILE=") || strings.HasPrefix(kv, "PGPASSWORD=") {
				continue
			}
			env = append(env, kv)
		}
		cmd.Env = append(env, extraEnv...)
	}
	return cmd, cleanup, nil
}

func execPgDump(ctx context.Context, pgDumpPath, dbURL, outFile string) error {
	bin := strings.TrimSpace(pgDumpPath)
	if bin == "" {
		var err error
		bin, err = exec.LookPath("pg_dump")
		if err != nil {
			if runtime.GOOS == "windows" {
				exe, _ := os.Executable()
				cand := filepath.Join(filepath.Dir(exe), "pgsql", "bin", "pg_dump.exe")
				if _, stErr := os.Stat(cand); stErr == nil {
					bin = cand
				}
			}
			if bin == "" {
				return errors.New("pg_dump binary not found")
			}
		}
	}
	cmd, cleanup, err := preparePgDumpCommand(ctx, bin, dbURL, outFile)
	if err != nil {
		return err
	}
	defer cleanup()
	if out, err := cmd.CombinedOutput(); err != nil {
		safeOut := sanitizePgDumpOutput(string(out), dbURL)
		if safeOut != "" {
			return fmt.Errorf("pg_dump failed (%v): %s", err, safeOut)
		}
		return fmt.Errorf("pg_dump failed: %v", err)
	}
	return nil
}

func writeLicenseBackupZip(zipPath, dumpPath, bootstrapPath, passphrase string) error {
	passphrase = strings.TrimSpace(passphrase)
	if len(passphrase) < 12 {
		return ErrBackupPassphraseRequired
	}
	f, err := os.OpenFile(zipPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	failZip := func(e error) error {
		_ = zw.Close()
		_ = f.Close()
		_ = os.Remove(zipPath)
		return e
	}
	addBytes := func(name string, b []byte) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write(b)
		return err
	}
	dumpBytes, err := os.ReadFile(dumpPath)
	if err != nil {
		return failZip(err)
	}
	if err := addBytes("db.dump", dumpBytes); err != nil {
		return failZip(err)
	}
	if bootPath := strings.TrimSpace(bootstrapPath); bootPath != "" {
		confBytes, err := os.ReadFile(bootPath)
		if err != nil {
			return failZip(fmt.Errorf("read bootstrap configuration for backup: %w", err))
		}
		sealed, err := backup.SealBootstrap(confBytes, passphrase)
		if err != nil {
			return failZip(err)
		}
		if err := addBytes("license-server.conf.enc", sealed); err != nil {
			return failZip(err)
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(zipPath)
		return err
	}
	return f.Close()
}

func fileSizeAndSHA256(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func pruneOldBackups(dir string, keep int) {
	if keep <= 0 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type item struct {
		name string
		mod  time.Time
	}
	var list []item
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "cendoryx-license-") || !strings.HasSuffix(e.Name(), ".zip") {
			continue
		}
		if info, err := e.Info(); err == nil {
			list = append(list, item{name: e.Name(), mod: info.ModTime()})
		}
	}
	if len(list) <= keep {
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
	for _, old := range list[keep:] {
		_ = os.Remove(filepath.Join(dir, old.name))
	}
}

// describeBackupSchedule reads BackupTime the way StartBackupScheduler does: as wall clock
// time in now's zone, which the caller sets to the server's local one.
func describeBackupSchedule(s *ServerSettingsPublic, now time.Time) {
	zone, _ := now.Zone()
	s.ServerTimezone = "UTC" + now.Format("-07:00")
	// Unnamed zones are abbreviated "+07", which the offset already says.
	if zone != "UTC" && zone != "" && zone[0] != '+' && zone[0] != '-' {
		s.ServerTimezone += " " + zone
	}
	at, err := time.Parse("15:04", s.BackupTime)
	if !s.BackupEnabled || err != nil {
		return
	}
	next := time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, now.Location())
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	s.NextBackupAt = &next
}

// StartBackupScheduler polls every 30s and runs a daily scheduled backup when enabled.
func StartBackupScheduler(ctx context.Context, opts Options) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	lastDay := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s, err := readPublicSettings(ctx, opts.Store, opts.DataDir)
			if err != nil || !s.BackupEnabled {
				continue
			}
			nowLocal := opts.now().Local()
			day := nowLocal.Format("2006-01-02")
			if day == lastDay {
				continue
			}
			if nowLocal.Format("15:04") == s.BackupTime {
				lastDay = day
				if _, err := RunBackup(ctx, opts, "scheduled"); err != nil {
					slog.Warn("scheduled license server backup failed", "error", err)
				}
			}
		}
	}
}

func decodeString(raw []byte, dst *string) bool {
	if len(raw) == 0 {
		return false
	}
	return json.Unmarshal(raw, dst) == nil
}

func decodeBool(raw []byte, dst *bool) {
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, dst)
	}
}

func decodeInt(raw []byte, dst *int) bool {
	if len(raw) == 0 {
		return false
	}
	return json.Unmarshal(raw, dst) == nil
}

func decodeTime(raw []byte) *time.Time {
	var s string
	if !decodeString(raw, &s) || s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	return &t
}

func isSealedSet(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	var sw sealedSetting
	return json.Unmarshal(raw, &sw) == nil && sw.Sealed != ""
}
