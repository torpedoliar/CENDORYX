// Command central builds the Cendoryx License Server binary (`cendoryx-license-server` /
// `cendoryx-license-server.exe`). It manages customers, installations, Ed25519 v2 license
// issuance/revocation, one-time activation codes, signed installation check-ins, offline
// license signing, mandatory-2FA operator accounts, and an embedded operator UI.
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
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

func main() {
	configPath, rest := extractConfigFlag(os.Args[1:])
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
	default:
		log.Fatalf("unknown subcommand %q (expected serve or bootstrap-operator)", sub)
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

func runServe(configPath string, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, loadedPath, err := licenseserver.LoadConfig(configPath)
	if err != nil {
		return err
	}
	box, err := secretbox.New(cfg.MasterKey)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}

	st := licenseserver.NewPGStore(pool)
	authMgr, err := licenseserver.LoadOrInitAuthority(ctx, st, box, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("initialize authority key: %w", err)
	}

	handler := licenseserver.NewHandler(licenseserver.Options{
		Store:          st,
		Authority:      authMgr,
		Box:            box,
		AllowedOrigins: cfg.AllowedOrigins,
		TrustProxy:     cfg.TrustProxy,
		TrustProxyHops: cfg.TrustProxyHops,
		CookieSecure:   cfg.CookieSecure,
		SessionTTL:     cfg.SessionTTL,
		LoginPolicy:    auth.DefaultLoginPolicy,
		LoginLimiter:   ratelimit.New(15, 30),
		CheckReady:     pool.Ping,
	})

	srv := &http.Server{
		Addr:         cfg.ListenAddr,
		Handler:      handler,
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
