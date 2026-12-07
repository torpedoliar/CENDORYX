// Command central builds the Cendoryx License Server binary (`cendoryx-license-server` /
// `cendoryx-license-server.exe`). It manages customers, installations, Ed25519 v2 license
// issuance/revocation, one-time activation codes, signed installation check-ins, offline
// license signing, mandatory-2FA operator accounts, first-run setup wizard with mandatory
// encrypted recovery pack export/restore, scheduled backups, and an embedded operator UI.
//
// See docs/license-server.md for configuration, CLI usage, and API endpoints.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/backup"
	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

func main() {
	configPath, rest := extractConfigFlag(os.Args[1:])
	if len(rest) == 0 && runAsService(configPath) {
		return
	}
	sub := "serve"
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		sub = rest[0]
		rest = rest[1:]
	}

	switch sub {
	case "serve":
		if err := runServe(configPath, rest); err != nil {
			log.Fatal(err)
		}
	case "bootstrap-operator":
		if err := runBootstrapOperator(configPath, rest, os.Stdout); err != nil {
			log.Fatal(err)
		}
	case "restore-recovery-pack":
		if err := runRestoreRecoveryPack(configPath, rest, os.Stdout); err != nil {
			log.Fatal(err)
		}
	case "decrypt-bootstrap":
		if err := runDecryptBootstrap(rest); err != nil {
			log.Fatal(err)
		}
	case "reset-totp":
		if err := runResetTOTP(configPath, rest, os.Stdout); err != nil {
			log.Fatal(err)
		}
	default:
		log.Fatalf("unknown subcommand %q (expected serve, bootstrap-operator, restore-recovery-pack, decrypt-bootstrap, or reset-totp)", sub)
	}
}

func extractConfigFlag(args []string) (string, []string) {
	var cfg string
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-config" || a == "--config" {
			if i+1 < len(args) {
				cfg = args[i+1]
				i++
				continue
			}
		} else if strings.HasPrefix(a, "-config=") {
			cfg = strings.TrimPrefix(a, "-config=")
			continue
		} else if strings.HasPrefix(a, "--config=") {
			cfg = strings.TrimPrefix(a, "--config=")
			continue
		}
		out = append(out, a)
	}
	return cfg, out
}

// logFirstRunSetup announces first-run setup without leaking the one-time code: logs are
// copied, shipped and retained, while the file channel is access-controlled.
func logFirstRunSetup(code, dataDir string) {
	if strings.TrimSpace(dataDir) == "" {
		// No data dir means no access-controlled channel exists; saying "read the file"
		// would send the operator looking for one that was never written.
		slog.Warn("first-run setup required but no data directory is configured; set one so the one-time code can be read from a restricted file")
		return
	}
	slog.Info("first-run setup required: read the one-time code from the restricted file",
		"file", filepath.Join(dataDir, licenseserver.SetupCodeFilename))
	_ = code // deliberately not logged
}

func runServe(configPath string, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveContext(ctx, configPath)
}

func serveContext(ctx context.Context, configPath string) error {
	cfg, loadedPath, err := licenseserver.LoadConfig(configPath)
	if err != nil {
		return err
	}
	box, err := secretbox.New(cfg.MasterKey)
	if err != nil {
		return err
	}

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}

	st := licenseserver.NewPGStore(pool)
	now := time.Now().UTC()
	authMgr, err := licenseserver.LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		return fmt.Errorf("initialize authority key: %w", err)
	}

	code, needed, err := licenseserver.EnsureSetupCode(ctx, st, cfg.DataDir, now)
	if err != nil {
		return fmt.Errorf("prepare setup state: %w", err)
	}
	if needed {
		// The code is the setup credential; it lives in the restricted file only. The log
		// names where to read it, never what it is.
		logFirstRunSetup(code, cfg.DataDir)
	}

	relKeys, err := release.ResolveKeyRing(cfg.ReleasePublicKeys)
	if err != nil {
		return fmt.Errorf("invalid release public keys: %w", err)
	}

	pubURL := cfg.PublicURL
	if pubURL == "" {
		if pubSet, rerr := licenseserver.ReadPublicSettings(ctx, st, cfg.DataDir); rerr == nil {
			pubURL = pubSet.PublicURL
		}
	}
	if !isLoopbackListen(cfg.ListenAddr) && !cfg.CookieSecure && !cfg.TrustProxy && !strings.HasPrefix(strings.ToLower(pubURL), "https://") {
		slog.Warn("CookieSecure is disabled on non-loopback listener; enable TLS proxy and CENDORYX_CENTRAL_COOKIE_SECURE=1 in production", "listen_addr", cfg.ListenAddr)
	}

	opts := licenseserver.Options{
		Store:          st,
		Authority:      authMgr,
		Box:            box,
		ReleaseKeys:    relKeys,
		DataDir:        cfg.DataDir,
		BootstrapPath:  loadedPath,
		DatabaseURL:    cfg.BackupDatabaseURL,
		PgDumpPath:     cfg.PgDumpPath,
		AllowedOrigins: cfg.AllowedOrigins,
		TrustProxy:     cfg.TrustProxy,
		TrustProxyHops: cfg.TrustProxyHops,
		CookieSecure:   cfg.CookieSecure,
		PublicURL:      pubURL,
		SessionTTL:     cfg.SessionTTL,
		LoginPolicy:    auth.DefaultLoginPolicy,
		LoginLimiter:   ratelimit.New(15, 30),
		CheckReady:     pool.Ping,
		UpdaterURL:     cfg.UpdaterURL,
		UpdaterToken:   cfg.UpdaterToken,
	}

	go licenseserver.StartBackupScheduler(ctx, opts)
	go licenseserver.StartUpdateScheduler(ctx, opts)

	srv := &http.Server{
		Addr:         cfg.ListenAddr,
		Handler:      licenseserver.NewHandler(opts),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		_ = srv.Shutdown(shCtx)
	}()

	slog.Info("Cendoryx License Server listening",
		"version", buildinfo.Current().Version,
		"address", cfg.ListenAddr,
		"active_key_id", authMgr.ActiveKeyID(),
		"config", loadedPath,
	)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

func runBootstrapOperator(configPath string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("bootstrap-operator", flag.ContinueOnError)
	email := fs.String("email", "", "operator sign-in email")
	name := fs.String("name", "", "operator display name")
	role := fs.String("role", licenseserver.RoleOwner, "owner | operator | viewer")
	password := fs.String("password", "", "operator password (at least 12 characters)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, _, err := licenseserver.LoadConfig(configPath)
	if err != nil {
		return err
	}
	box, err := secretbox.New(cfg.MasterKey)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}

	st := licenseserver.NewPGStore(pool)
	return bootstrapOperatorWithStore(ctx, st, box, *email, *name, *role, *password, time.Now().UTC(), out)
}

func bootstrapOperatorWithStore(ctx context.Context, st licenseserver.Store, box *secretbox.Box, email, name, role, password string, now time.Time, out io.Writer) error {
	normEmail := auth.NormalizeEmail(email)
	if !strings.Contains(normEmail, "@") || len(normEmail) > 254 {
		return errors.New("valid --email is required")
	}
	if strings.TrimSpace(name) == "" {
		name = normEmail
	}
	if !licenseserver.ValidRole(role) {
		return errors.New("--role must be owner, operator, or viewer")
	}
	passHash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	totpSecret, err := auth.NewTOTPSecret()
	if err != nil {
		return err
	}
	sealed, err := box.Seal([]byte(totpSecret), "operator_totp:"+normEmail)
	if err != nil {
		return err
	}
	op, err := st.CreateOperator(ctx, licenseserver.OperatorCreate{
		Email:            normEmail,
		DisplayName:      name,
		Role:             role,
		PasswordHash:     passHash,
		TOTPSecretSealed: sealed,
	}, now)
	if err != nil {
		return err
	}
	details, _ := json.Marshal(map[string]any{"email": op.Email, "role": op.Role})
	_ = st.RecordAudit(ctx, licenseserver.AuditEntry{
		OccurredAt: now,
		ActorType:  "cli",
		ActorID:    op.ID,
		ActorLabel: "bootstrap-operator",
		Action:     "operator.bootstrap",
		TargetType: "operator",
		TargetID:   op.ID,
		Details:    details,
	})
	uri := fmt.Sprintf("otpauth://totp/Cendoryx%%20License%%20Server:%s?secret=%s&issuer=Cendoryx+License+Server", url.QueryEscape(op.Email), totpSecret)
	_, _ = fmt.Fprintf(out, "Operator created: %s (%s)\nTOTP_SECRET=%s\nOTPAUTH_URI=%s\n", op.Email, op.Role, totpSecret, uri)
	return nil
}

func runRestoreRecoveryPack(configPath string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("restore-recovery-pack", flag.ContinueOnError)
	file := fs.String("file", "", "path to cendoryx-license-recovery-pack.json")
	passphrase := fs.String("passphrase", "", "recovery pack passphrase")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*file) == "" {
		return errors.New("--file is required")
	}
	pass := strings.TrimSpace(*passphrase)
	if pass == "" {
		pass = strings.TrimSpace(os.Getenv("CENDORYX_RECOVERY_PASSPHRASE"))
	}
	if pass == "" {
		return errors.New("--passphrase or CENDORYX_RECOVERY_PASSPHRASE is required")
	}
	data, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	cfg, _, err := licenseserver.LoadConfig(configPath)
	if err != nil {
		return err
	}
	box, err := secretbox.New(cfg.MasterKey)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	st := licenseserver.NewPGStore(pool)
	now := time.Now().UTC()
	authMgr, err := licenseserver.LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		return err
	}
	payload, err := authMgr.ImportRecoveryPack(ctx, data, pass, now)
	if err != nil {
		return err
	}
	_ = st.MarkRecoveryPackDownloaded(ctx, now)
	_, _ = fmt.Fprintf(out, "Restored %d authority keys (active: %s)\n", len(payload.Keys), authMgr.ActiveKeyID())
	return nil
}

func runDecryptBootstrap(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: decrypt-bootstrap <encrypted.conf.enc> <out.conf>")
	}
	pass := os.Getenv("CENDORYX_BACKUP_PASSPHRASE")
	if pass == "" {
		return errors.New("CENDORYX_BACKUP_PASSPHRASE is required")
	}
	sealed, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	plain, err := backup.OpenBootstrap(sealed, pass)
	if err != nil {
		return err
	}
	return os.WriteFile(args[1], plain, 0o600)
}

func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func runResetTOTP(configPath string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("reset-totp", flag.ContinueOnError)
	email := fs.String("email", "", "operator email to reset 2FA TOTP")
	clear := fs.Bool("clear", false, "clear TOTP secret so the operator enrolls a new secret on next sign-in")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, _, err := licenseserver.LoadConfig(configPath)
	if err != nil {
		return err
	}
	box, err := secretbox.New(cfg.MasterKey)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	st := licenseserver.NewPGStore(pool)
	return resetTOTPWithStore(ctx, st, box, *email, *clear, time.Now().UTC(), out)
}

func resetTOTPWithStore(ctx context.Context, st licenseserver.Store, box *secretbox.Box, email string, clear bool, now time.Time, out io.Writer) error {
	normEmail := auth.NormalizeEmail(email)
	if !strings.Contains(normEmail, "@") || len(normEmail) > 254 {
		return errors.New("valid --email is required")
	}
	op, err := st.GetOperatorByEmail(ctx, normEmail)
	if err != nil {
		return err
	}
	var sealed string
	var totpSecret string
	if !clear {
		if box == nil {
			return errors.New("master key box is required to seal new TOTP secret")
		}
		totpSecret, err = auth.NewTOTPSecret()
		if err != nil {
			return err
		}
		sealed, err = box.Seal([]byte(totpSecret), "operator_totp:"+op.Email)
		if err != nil {
			return err
		}
	}
	updated, err := st.UpdateOperator(ctx, op.ID, licenseserver.OperatorUpdate{TOTPSecretSealed: &sealed}, now)
	if err != nil {
		return err
	}
	_ = st.RevokeOperatorSessions(ctx, updated.ID)
	details, _ := json.Marshal(map[string]any{"email": updated.Email, "role": updated.Role, "cleared": clear})
	_ = st.RecordAudit(ctx, licenseserver.AuditEntry{
		OccurredAt: now,
		ActorType:  "cli",
		ActorID:    updated.ID,
		ActorLabel: "reset-totp",
		Action:     "operator.2fa_reset",
		TargetType: "operator",
		TargetID:   updated.ID,
		Details:    details,
	})
	if clear {
		_, _ = fmt.Fprintf(out, "TOTP cleared for %s (%s); operator must enroll 2FA on next sign-in\n", updated.Email, updated.Role)
		return nil
	}
	uri := fmt.Sprintf("otpauth://totp/Cendoryx%%20License%%20Server:%s?secret=%s&issuer=Cendoryx+License+Server", url.QueryEscape(updated.Email), totpSecret)
	_, _ = fmt.Fprintf(out, "TOTP reset for %s (%s)\nTOTP_SECRET=%s\nOTPAUTH_URI=%s\n", updated.Email, updated.Role, totpSecret, uri)
	return nil
}
