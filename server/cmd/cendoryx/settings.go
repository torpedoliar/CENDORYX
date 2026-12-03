package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/config"
	"github.com/cendoryx/cendoryx/server/internal/httpapi"
	"github.com/cendoryx/cendoryx/server/internal/pki"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// envSnapshot is what the environment says (dev, CI, and deployments from before the
// dashboard owned these values). It is both the fallback for keys the database does not
// hold and the one-time seed.
func envSnapshot(cfg config.Config) settings.Snapshot {
	s := settings.Defaults()
	s.SMTPAddr = cfg.SMTPAddr
	s.SMTPFrom = cfg.SMTPFrom
	s.SMTPUser = cfg.SMTPUser
	s.SMTPPassword = cfg.SMTPPass
	s.TelegramBotToken = cfg.TelegramBotToken
	s.AlertEmailTo = cfg.AlertEmailTo
	s.AlertTelegramChatID = cfg.AlertTelegramChatID
	s.SessionHours = int(cfg.SessionTTL / time.Hour)
	s.LoginMaxAttempts = cfg.LoginMaxAttempts
	s.LoginLockSeconds = int(cfg.LoginLockBase / time.Second)
	s.LoginLockMaxSeconds = int(cfg.LoginLockCap / time.Second)
	s.LoginIPBurst = cfg.LoginIPBurst
	s.LoginIPPerMinute = int(cfg.LoginIPPerMinute)
	s.CustodyRetentionDays = cfg.CustodyRetentionDays
	s.AgentHost = agentHostOf(cfg.AgentPublicURL)
	return s
}

// agentHostOf turns CENDORYX_AGENT_PUBLIC_URL into the host[:port] setting.
func agentHostOf(publicURL string) string {
	u, err := url.Parse(publicURL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Host
}

// liveNetwork adapts the settings and the managed PKI to the API's network accessors.
type liveNetwork struct {
	s   *settings.Service
	pki *pki.Managed
}

func (l liveNetwork) AgentPublicURL() string { return l.s.Current().AgentPublicURL() }
func (l liveNetwork) AgentSPKIPins() []string {
	if l.pki == nil {
		return nil
	}
	return l.pki.Pins()
}
func (l liveNetwork) TrustedProxies() []netip.Prefix { return l.s.Current().TrustedProxyPrefixes() }
func (l liveNetwork) DashboardHTTPS() bool           { return l.s.Current().DashboardHTTPS() }
func (l liveNetwork) DashboardURL() string           { return l.s.Current().DashboardURL }

// networkStatus reports listeners and certificates for the settings page and its reverse
// proxy guide.
func networkStatus(cfg config.Config, live *settings.Service, m *pki.Managed) func() httpapi.NetworkStatus {
	return func() httpapi.NetworkStatus {
		st := httpapi.NetworkStatus{DashboardListen: cfg.ListenAddr, AgentListen: cfg.AgentListenAddr,
			AgentPublicURL: live.Current().AgentPublicURL()}
		var caChunks []string
		seen := map[string]bool{}
		addPublicPEM := func(raw []byte) bool {
			extracted := extractPublicCertsPEM(raw)
			if extracted == "" {
				return false
			}
			for _, part := range splitCertBlocks(extracted) {
				if !seen[part] {
					seen[part] = true
					caChunks = append(caChunks, part)
				}
			}
			return true
		}

		if m != nil {
			ca, leaf, dev := m.ServerCANotAfter(), m.LeafNotAfter(), m.DeviceCANotAfter()
			st.ManagedPKI = true
			st.ServerSPKIPins = m.Pins()
			st.ServerCANotAfter, st.LeafNotAfter, st.DeviceCANotAfter = &ca, &leaf, &dev
			st.LeafHosts = m.LeafHosts()
			_ = addPublicPEM(m.ServerCAPEM())
		} else if cfg.TLSCertFile != "" {
			st.StaticTLS = true
			st.ServerSPKIPins = append([]string(nil), cfg.AgentSPKIPins...)
			raw, err := os.ReadFile(cfg.TLSCertFile)
			if err != nil {
				slog.Warn("cannot read static TLS certificate for provisioning CA bundle", "error", err)
				st.ServerCAPEMError = "static TLS certificate file could not be read"
			} else if !addPublicPEM(raw) {
				st.ServerCAPEMError = "static TLS certificate file contains no valid public X.509 certificates"
			}
		}

		if cfg.AgentAPKCAFile != "" {
			raw, err := os.ReadFile(cfg.AgentAPKCAFile)
			if err != nil {
				slog.Warn("cannot read agent APK CA certificate", "error", err)
				if st.ServerCAPEMError == "" {
					st.ServerCAPEMError = "configured agent APK CA certificate file could not be read"
				}
			} else if !addPublicPEM(raw) && st.ServerCAPEMError == "" {
				st.ServerCAPEMError = "configured agent APK CA certificate file contains no valid public X.509 certificates"
			}
		}

		st.ServerCAPEM = strings.Join(caChunks, "\n")
		return st
	}
}

// extractPublicCertsPEM keeps only valid public X.509 CERTIFICATE blocks and discards any
// private key or header-bearing PEM blocks so secrets never leave the process.
func extractPublicCertsPEM(raw []byte) string {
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

func splitCertBlocks(pemBundle string) []string {
	var out []string
	rest := []byte(pemBundle)
	for {
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil {
			break
		}
		out = append(out, strings.TrimSpace(string(pem.EncodeToMemory(blk))))
	}
	return out
}

// startSettings opens the live settings: seal box from the master key, one-time seed from
// the environment, initial load, then a NOTIFY watcher for the process lifetime.
func startSettings(ctx context.Context, db *store.PG, cfg config.Config) (*settings.Service, error) {
	var box *secretbox.Box
	if cfg.MasterKey != nil {
		b, err := secretbox.New(cfg.MasterKey)
		if err != nil {
			return nil, err
		}
		box = b
	} else {
		slog.Warn("no master key (CENDORYX_MASTER_KEY): secrets cannot be stored in the dashboard; environment secrets still apply")
	}
	env := envSnapshot(cfg)
	svc := settings.New(db, box, env)
	initCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	skipped, err := svc.Seed(initCtx, env)
	if err != nil {
		return nil, err
	}
	if len(skipped) > 0 {
		slog.Warn("environment secrets were not moved into the dashboard (no master key)", "keys", skipped)
	}
	if err := svc.Load(initCtx); err != nil {
		return nil, err
	}
	go svc.Watch(ctx, cfg.DatabaseURL, func(err error) { slog.Error("reloading instance settings failed", "error", err) })
	return svc, nil
}

// liveAuth adapts the settings snapshot to the sign-in accessors of the API.
type liveAuth struct{ s *settings.Service }

func (l liveAuth) SessionTTL() time.Duration {
	return time.Duration(l.s.Current().SessionHours) * time.Hour
}

func (l liveAuth) LoginPolicy() auth.LoginPolicy {
	c := l.s.Current()
	return auth.LoginPolicy{
		MaxAttempts: c.LoginMaxAttempts, Window: auth.FailureWindow,
		LockBase: time.Duration(c.LoginLockSeconds) * time.Second,
		LockCap:  time.Duration(c.LoginLockMaxSeconds) * time.Second,
	}
}
