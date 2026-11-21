package main

import (
	"context"
	"log/slog"
	"net/netip"
	"net/url"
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
	return settings.Snapshot{
		SMTPAddr: cfg.SMTPAddr, SMTPFrom: cfg.SMTPFrom, SMTPUser: cfg.SMTPUser, SMTPPassword: cfg.SMTPPass,
		TelegramBotToken: cfg.TelegramBotToken, AlertEmailTo: cfg.AlertEmailTo, AlertTelegramChatID: cfg.AlertTelegramChatID,
		SessionHours:     int(cfg.SessionTTL / time.Hour),
		LoginMaxAttempts: cfg.LoginMaxAttempts,
		LoginLockSeconds: int(cfg.LoginLockBase / time.Second), LoginLockMaxSeconds: int(cfg.LoginLockCap / time.Second),
		LoginIPBurst: cfg.LoginIPBurst, LoginIPPerMinute: int(cfg.LoginIPPerMinute),
		CustodyRetentionDays: cfg.CustodyRetentionDays,
		AgentHost:            agentHostOf(cfg.AgentPublicURL),
	}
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
		if m == nil {
			return st
		}
		ca, leaf, dev := m.ServerCANotAfter(), m.LeafNotAfter(), m.DeviceCANotAfter()
		st.ManagedPKI = true
		st.ServerSPKIPins = m.Pins()
		st.ServerCANotAfter, st.LeafNotAfter, st.DeviceCANotAfter = &ca, &leaf, &dev
		st.LeafHosts = m.LeafHosts()
		st.ServerCAPEM = string(m.ServerCAPEM())
		return st
	}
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
