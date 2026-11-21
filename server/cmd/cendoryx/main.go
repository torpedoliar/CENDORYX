package main

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/attestation"
	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/central"
	"github.com/cendoryx/cendoryx/server/internal/config"
	"github.com/cendoryx/cendoryx/server/internal/httpapi"
	"github.com/cendoryx/cendoryx/server/internal/notify"
	"github.com/cendoryx/cendoryx/server/internal/pki"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// loadCertPool reads one or more PEM certificates into a verification pool.
func loadCertPool(path string) (*x509.CertPool, error) {
	pemBytes, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, errors.New("no certificates found in the PEM file")
	}
	return pool, nil
}

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(2)
	}

	// The process-lifetime context: cancelled on SIGINT/SIGTERM. Everything that must
	// outlive startup (the API server, the phone-home loop) hangs off this one; the
	// short DB-open context below is a separate variable so it can never shadow it.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	opts := httpapi.Options{
		SessionTTL: cfg.SessionTTL,
		LoginPolicy: auth.LoginPolicy{
			MaxAttempts: cfg.LoginMaxAttempts,
			Window:      auth.FailureWindow,
			LockBase:    cfg.LoginLockBase,
			LockCap:     cfg.LoginLockCap,
		},
		LoginLimiter: ratelimit.New(cfg.LoginIPBurst, cfg.LoginIPPerMinute),
		// Enrollment is unauthenticated by design. A token is 256 bits, so this brake only
		// stops noise and casual guessing, not a determined attacker.
		EnrollLimiter:             ratelimit.New(10, 6),
		TrustProxy:                cfg.TrustProxy,
		TrustProxyHops:            cfg.TrustProxyHops,
		ForceSecureCookie:         cfg.CookieSecure,
		AgentPublicURL:            cfg.AgentPublicURL,
		AgentSPKIPins:             cfg.AgentSPKIPins,
		AgentAPKURL:               cfg.AgentAPKURL,
		AgentAPKSignatureChecksum: cfg.AgentAPKSignatureChecksum,
		AllowedOrigins:            cfg.AllowedOrigins,
		RequireAgentCert:          cfg.AgentRequireMTLS,
	}
	// The Device Issuing CA signs mTLS client certificates when an enrollment carries a CSR
	// (ADR 0032 §3); it is optional until the agent can present one.
	if cfg.DeviceCACertFile != "" {
		certPEM, err := os.ReadFile(cfg.DeviceCACertFile)
		if err != nil {
			slog.Error("cannot read device issuing CA certificate", "error", err)
			os.Exit(2)
		}
		keyPEM, err := os.ReadFile(cfg.DeviceCAKeyFile)
		if err != nil {
			slog.Error("cannot read device issuing CA key", "error", err)
			os.Exit(2)
		}
		issuer, err := pki.LoadIssuer(certPEM, keyPEM)
		if err != nil {
			slog.Error("invalid device issuing CA", "error", err)
			os.Exit(2)
		}
		opts.DeviceIssuer = issuer
	}
	if cfg.AttestationRootsFile != "" {
		pool, err := loadCertPool(cfg.AttestationRootsFile)
		if err != nil {
			slog.Error("cannot read attestation roots", "error", err)
			os.Exit(2)
		}
		opts.AttestationRoots = pool
	}
	// Google's attestation status list (ADR 0032 §1, ADR 0045): a local snapshot is
	// authoritative for offline/on-prem; a URL is fetched at startup and then refreshed in
	// the background. A failed fetch keeps whatever list is already in force and only logs —
	// the check must never wedge enrollment.
	var statusCache *attestation.StatusCache
	switch {
	case cfg.AttestationStatusFile != "":
		data, err := os.ReadFile(cfg.AttestationStatusFile)
		if err != nil {
			slog.Error("cannot read attestation status file", "error", err)
			os.Exit(2)
		}
		list, err := attestation.LoadRevocationStatus(data)
		if err != nil {
			slog.Error("cannot parse attestation status file", "error", err)
			os.Exit(2)
		}
		statusCache = attestation.NewStatusCache(list)
	case cfg.AttestationStatusURL != "":
		statusCache = attestation.NewStatusCache(nil)
		client := &http.Client{Timeout: 15 * time.Second}
		resp, err := client.Get(cfg.AttestationStatusURL)
		if err != nil {
			slog.Warn("cannot fetch the attestation status list; enforce mode will refuse attested enrollments until a refresh lands", "error", err)
		} else {
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			_ = resp.Body.Close()
			if readErr != nil || resp.StatusCode != http.StatusOK {
				slog.Warn("attestation status fetch failed; enforce mode will refuse attested enrollments until a refresh lands", "status", resp.StatusCode)
			} else if list, err := attestation.LoadRevocationStatus(data); err != nil {
				slog.Warn("attestation status list unusable; enforce mode will refuse attested enrollments until a refresh lands", "error", err)
			} else {
				statusCache.Replace(list)
				slog.Info("attestation status list loaded", "mode", cfg.AttestationStatusMode, "url", cfg.AttestationStatusURL)
			}
		}

	}
	opts.AttestationStatus = statusCache
	opts.AttestationStatusMode = cfg.AttestationStatusMode
	if opts.AttestationStatusMode == "" && statusCache != nil {
		// A configured list is for enforcement unless the operator explicitly downgrades to
		// warn. A failed fetch leaves the cache empty, which checks nothing — the fail-open
		// path stays visible in the startup log either way.
		opts.AttestationStatusMode = "enforce"
	}
	if statusCache != nil {
		slog.Info("attestation status checking enabled", "mode", opts.AttestationStatusMode)
	}
	if statusCache != nil && cfg.AttestationStatusURL != "" && cfg.AttestationStatusRefreshMinutes > 0 {
		refreshCtx, refreshCancel := context.WithCancel(context.Background())
		defer refreshCancel()
		go attestation.StartStatusRefresher(refreshCtx, cfg.AttestationStatusURL,
			time.Duration(cfg.AttestationStatusRefreshMinutes)*time.Minute, statusCache)
	}
	if cfg.AuthEnabled || cfg.DemoReadAPI {
		openCtx, openCancel := context.WithTimeout(context.Background(), 10*time.Second)
		reader, err := store.Open(openCtx, cfg.DatabaseURL)
		openCancel()
		if err != nil {
			slog.Error("cannot open database", "error", err)
			os.Exit(1)
		}
		defer reader.Close()
		opts.Devices = reader
		opts.TenantID = cfg.DemoTenantID
		if cfg.AuthEnabled {
			opts.Auth = reader
			opts.Taxonomy = reader
			opts.Alerts = reader
			opts.Audit = reader
			opts.Commands = reader
			opts.Policies = reader
			opts.Enrollment = reader
			opts.Settings = reader
			opts.Partners = reader
			opts.Agent = reader
			opts.AgentPolicy = reader
			opts.Expiry = reader
			opts.Apps = reader
			opts.APKDir = cfg.APKDir
			// Licensing (ADR 0008): the authority's public key enables enforcement — seat
			// limits at enrollment, edition gates and the expired-grace read-only mode.
			// Without it the server runs unlicensed (dev mode) and says so on the dashboard.
			if cfg.LicensePublicKey != "" {
				raw, err := base64.StdEncoding.DecodeString(cfg.LicensePublicKey)
				if err != nil || len(raw) != ed25519.PublicKeySize {
					slog.Error("invalid license public key")
					os.Exit(2)
				}
				opts.LicenseKey = ed25519.PublicKey(raw)
				opts.License = reader
			}
			// Self-update lane (T8, ADR 0015): the heartbeat flags a newer stable agent
			// release; the agent confirms by evidence (its next heartbeat reports the new
			// version code), never by an ack that dies with the reinstall.
			opts.AgentPackage = cfg.AgentPackage
			// The doorbell hub (ADR 0031) listens for NOTIFY and wakes held long-polls; a
			// degraded start only means the hold falls through to its timeout, never wrong
			// data, because the cursor — not the note — decides what the agent does.
			hubCtx, hubCancel := context.WithCancel(context.Background())
			defer hubCancel()
			opts.Signals = store.NewSignalHub(hubCtx, cfg.DatabaseURL)
			defer opts.Signals.Close()
			// Expiry is derived state, not an admin decision: an in-process sweeper keeps
			// the command status honest without an external scheduler (ADR 0036).
			reader.CustodyRetentionDays = cfg.CustodyRetentionDays
			go reader.RunExpirySweeper(store.ExpirySweepInterval)
			// Central phone-home (T11): report this installation to the owner's authority.
			// Disabled unless both URL and the registration key are configured; a failure
			// is logged and the loop backs off — telemetry never takes the server down.
			phoneHome := &central.Client{URL: cfg.CentralURL, Key: cfg.CentralRegistrationKey, HTTP: &http.Client{Timeout: 15 * time.Second}}
			go central.RunLoops(ctx, phoneHome, func() central.Facts {
				devices, state, err := reader.InstallationTelemetry(ctx)
				if err != nil {
					slog.Warn("installation telemetry failed", "error", err)
					return central.Facts{LicenseState: "unknown"}
				}
				return central.Facts{SeatsUsed: devices, DeviceCount: devices, AgentVersion: central.AgentVersionLabel, LicenseState: state}
			}, time.Hour)
			// Alert delivery (ADR 0010): Email and/or Telegram, each only when configured.
			// Alerts enqueue inside their event transaction; this worker owns the network.
			// The worker runs whenever a transport exists, not only when a deployment-wide
			// recipient is set: a tenant may set its own recipients in Settings (T13), and
			// those rows must have something to drain them.
			emailTransport, telegramTransport := cfg.SMTPAddr != "", cfg.TelegramBotToken != ""
			reader.SetAlertDelivery(store.AlertDelivery{EmailTo: cfg.AlertEmailTo, TelegramChat: cfg.AlertTelegramChatID,
				EmailTransport: emailTransport, TelegramTransport: telegramTransport})
			if (cfg.AlertEmailTo != "" && !emailTransport) || (cfg.AlertTelegramChatID != "" && !telegramTransport) {
				slog.Warn("an alert recipient is configured without its transport; that channel stays off",
					"email_without_smtp", cfg.AlertEmailTo != "" && !emailTransport,
					"telegram_without_bot_token", cfg.AlertTelegramChatID != "" && !telegramTransport)
			}
			if emailTransport || telegramTransport {
				senders := map[string]notify.Sender{}
				if emailTransport {
					senders["email"] = notify.Email{Addr: cfg.SMTPAddr, From: cfg.SMTPFrom, User: cfg.SMTPUser, Pass: cfg.SMTPPass}
				}
				if telegramTransport {
					senders["telegram"] = notify.Telegram{Token: cfg.TelegramBotToken}
				}
				notifier := notify.NewMulti(senders)
				notifyCtx, notifyCancel := context.WithCancel(context.Background())
				defer notifyCancel()
				go reader.RunNotificationWorker(notifyCtx, store.ExpirySweepInterval, func(ctx context.Context, n store.AlertNotification) error {
					return notifier.Send(ctx, notify.Message{Channel: n.Channel, Destination: n.Destination, Subject: n.Subject, Body: n.Body})
				})
				slog.Info("alert notification worker started", "email", emailTransport, "telegram", telegramTransport,
					"default_email_to", cfg.AlertEmailTo != "", "default_telegram_chat", cfg.AlertTelegramChatID != "")
			}
			slog.Info("authenticated API enabled; writes are audited and every agent endpoint requires a device credential",
				"session_hours", cfg.SessionTTL.Hours(),
				"login_max_attempts", cfg.LoginMaxAttempts,
				"login_lock_seconds", cfg.LoginLockBase.Seconds(),
				"login_lock_max_seconds", cfg.LoginLockCap.Seconds(),
				"login_ip_burst", cfg.LoginIPBurst,
				"login_ip_per_minute", cfg.LoginIPPerMinute)
			if len(cfg.AllowedOrigins) > 0 {
				slog.Info("cross-origin dashboard allowed", "origins", strings.Join(cfg.AllowedOrigins, ","))
			}
			if cfg.TrustProxy {
				slog.Info("X-Forwarded-For is trusted for client throttling", "proxies", cfg.TrustProxyHops)
			}
		} else {
			slog.Warn("DEMO READ API ENABLED: unauthenticated, loopback-only, single tenant", "tenant", cfg.DemoTenantID)
		}
	}

	// Certificate health for the dashboard (ADR 0045 follow-up): the listener leaf and the
	// device issuing CA expiries come from the files the server was started with.
	if opts.ServerTLSNotAfter == nil && cfg.TLSCertFile != "" {
		if notAfter, err := certNotAfterOf(cfg.TLSCertFile); err == nil {
			opts.ServerTLSNotAfter = &notAfter
		} else {
			slog.Warn("cannot read the server certificate expiry", "error", err)
		}
	}
	if opts.DeviceCANotAfter == nil && cfg.DeviceCACertFile != "" {
		if notAfter, err := certNotAfterOf(cfg.DeviceCACertFile); err == nil {
			opts.DeviceCANotAfter = &notAfter
		} else {
			slog.Warn("cannot read the device CA expiry", "error", err)
		}
	}

	handler := httpapi.New(opts)
	newServer := func(addr string) *http.Server {
		return &http.Server{
			Addr: addr, Handler: handler, ReadHeaderTimeout: cfg.ReadTimeout,
			ReadTimeout: cfg.ReadTimeout, WriteTimeout: cfg.WriteTimeout,
			// Headers here are tiny (a session cookie and, behind a proxy, one forwarded
			// address). 32 KiB keeps a hostile header block from becoming a large map key.
			MaxHeaderBytes: 32 << 10,
		}
	}
	var tlsCfg *tls.Config
	if cfg.TLSCertFile != "" {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
		cert, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
		if err != nil {
			slog.Error("invalid TLS certificate", "error", err)
			os.Exit(2)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
		// mTLS (ADR 0032 §5): verify the device client certificate cryptographically against
		// the Device Issuing CA; the per-request identity still comes from the fingerprint
		// lookup in the DB (ADR 0043), so this CA check is belt-and-braces, not the auth.
		if cfg.DeviceClientCAFile != "" {
			pool, err := loadCertPool(cfg.DeviceClientCAFile)
			if err != nil {
				slog.Error("invalid device client CA", "error", err)
				os.Exit(2)
			}
			tlsCfg.ClientCAs = pool
			tlsCfg.ClientAuth = tls.VerifyClientCertIfGiven
		}
	}

	errs := make(chan error, 2)
	servers := []*http.Server{}
	serveTLS := func(srv *http.Server, role string) {
		srv.TLSConfig = tlsCfg
		go func() { errs <- srv.ListenAndServeTLS("", "") }()
		slog.Info("Cendoryx listening on TLS", "role", role, "address", srv.Addr, "mtls", cfg.DeviceClientCAFile != "")
	}
	primary := newServer(cfg.ListenAddr)
	servers = append(servers, primary)
	switch {
	case cfg.AgentListenAddr != "":
		// Split listeners (compose deployment): the dashboard listener stays plain HTTP
		// behind the same-host reverse proxy, and devices reach a dedicated TLS listener
		// that terminates mTLS in this process (ADR 0032 §4) — a proxy cannot.
		go func() { errs <- primary.ListenAndServe() }()
		slog.Info("Cendoryx listening", "role", "dashboard", "address", cfg.ListenAddr)
		agent := newServer(cfg.AgentListenAddr)
		servers = append(servers, agent)
		serveTLS(agent, "agent")
	case tlsCfg != nil:
		serveTLS(primary, "all")
	default:
		go func() { errs <- primary.ListenAndServe() }()
		slog.Info("Cendoryx listening", "address", cfg.ListenAddr, "demo_read_api", cfg.DemoReadAPI)
	}
	select {
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server stopped", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		// Held doorbell long-polls (up to 270 s) would otherwise keep Shutdown waiting until
		// its timeout and then be cut. Closing the hub answers every waiter now; the agents
		// run their sync and reconnect to the next instance.
		if opts.Signals != nil {
			opts.Signals.Close()
		}
		failed := false
		for _, srv := range servers {
			if err := srv.Shutdown(shutCtx); err != nil {
				slog.Error("shutdown failed", "address", srv.Addr, "error", err)
				failed = true
			}
		}
		if failed {
			os.Exit(1)
		}
	}
}

// certNotAfterOf reads the FIRST certificate in a PEM file and returns its notAfter.
func certNotAfterOf(path string) (time.Time, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return time.Time{}, errors.New("no certificate PEM block")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return time.Time{}, err
	}
	return cert.NotAfter.UTC(), nil
}
