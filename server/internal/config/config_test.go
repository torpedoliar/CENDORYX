package config

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

// clearEnv blanks every Cendoryx variable so a developer shell cannot change what
// these tests load. Each test then sets only what it is about.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "CENDORYX_") {
			t.Setenv(name, "")
		}
	}
}

func TestLoadDefaults(t *testing.T) {
	clearEnv(t)
	got, err := Load()
	if err != nil || got.ListenAddr != "127.0.0.1:8080" || got.DemoReadAPI {
		t.Fatalf("default = %+v, %v", got, err)
	}
}

func TestLoadInvalid(t *testing.T) {
	clearEnv(t)
	for _, address := range []string{"0.0.0.0:0", ":8080", "localhost:0", "localhost:70000", "localhost:abc"} {
		t.Run(address, func(t *testing.T) {
			t.Setenv("CENDORYX_LISTEN_ADDR", address)
			if _, err := Load(); err == nil {
				t.Fatalf("accepted %q", address)
			}
		})
	}
}

// TLS config is all-or-nothing: a half-set cert/key must refuse to start instead of
// silently serving cleartext (ADR 0042).
func TestTLSConfigIsPaired(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_AUTH_ENABLED", "1")
	t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:18779")
	t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
	t.Run("cert without key", func(t *testing.T) {
		t.Setenv("CENDORYX_TLS_CERT", "cert.pem")
		t.Setenv("CENDORYX_TLS_KEY", "")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "together") {
			t.Fatalf("err = %v, want a paired-TLS error", err)
		}
	})
	t.Run("key without cert", func(t *testing.T) {
		t.Setenv("CENDORYX_TLS_CERT", "")
		t.Setenv("CENDORYX_TLS_KEY", "key.pem")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "together") {
			t.Fatalf("err = %v, want a paired-TLS error", err)
		}
	})
	t.Run("both set", func(t *testing.T) {
		t.Setenv("CENDORYX_TLS_CERT", "cert.pem")
		t.Setenv("CENDORYX_TLS_KEY", "key.pem")
		got, err := Load()
		if err != nil || got.TLSCertFile != "cert.pem" || got.TLSKeyFile != "key.pem" {
			t.Fatalf("got = %+v, %v", got, err)
		}
	})
	t.Run("client CA without TLS is refused", func(t *testing.T) {
		t.Setenv("CENDORYX_TLS_CERT", "")
		t.Setenv("CENDORYX_TLS_KEY", "")
		t.Setenv("CENDORYX_DEVICE_CLIENT_CA", "ca.pem")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "requires") {
			t.Fatalf("err = %v, want a client-CA-requires-TLS error", err)
		}
	})
	t.Run("issuing CA is paired too", func(t *testing.T) {
		t.Setenv("CENDORYX_DEVICE_CA_CERT", "issuer.pem")
		t.Setenv("CENDORYX_DEVICE_CA_KEY", "")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "together") {
			t.Fatalf("err = %v, want a paired-issuing-CA error", err)
		}
	})
}

func TestAuthModeGuards(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_AUTH_ENABLED", "1")
	t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:18778")

	t.Run("requires database", func(t *testing.T) {
		if _, err := Load(); err == nil {
			t.Fatal("auth mode without database must fail")
		}
	})
	t.Run("rejects bad session hours", func(t *testing.T) {
		t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
		t.Setenv("CENDORYX_SESSION_HOURS", "0")
		if _, err := Load(); err == nil {
			t.Fatal("session hours 0 accepted")
		}
	})
	t.Run("allows non-loopback bind when authenticated", func(t *testing.T) {
		t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
		t.Setenv("CENDORYX_SESSION_HOURS", "12")
		t.Setenv("CENDORYX_LISTEN_ADDR", "0.0.0.0:8443")
		got, err := Load()
		if err != nil || !got.AuthEnabled || got.SessionTTL.Hours() != 12 {
			t.Fatalf("got %+v err %v", got, err)
		}
	})
}

func TestDemoReadAPIGuards(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_DEMO_READ_API", "1")

	t.Run("rejects non-loopback bind", func(t *testing.T) {
		t.Setenv("CENDORYX_LISTEN_ADDR", "0.0.0.0:8080")
		t.Setenv("CENDORYX_DEMO_TENANT_ID", "00000000-0000-0000-0000-000000000011")
		t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
		if _, err := Load(); err == nil {
			t.Fatal("expected non-loopback bind to be refused")
		}
	})
	t.Run("requires tenant uuid", func(t *testing.T) {
		t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:8080")
		t.Setenv("CENDORYX_DEMO_TENANT_ID", "demo")
		t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
		if _, err := Load(); err == nil {
			t.Fatal("expected tenant uuid requirement")
		}
	})
	t.Run("requires database url", func(t *testing.T) {
		t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:8080")
		t.Setenv("CENDORYX_DEMO_TENANT_ID", "00000000-0000-0000-0000-000000000011")
		if _, err := Load(); err == nil {
			t.Fatal("expected database url requirement")
		}
	})
	t.Run("accepts loopback with config", func(t *testing.T) {
		t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:18777")
		t.Setenv("CENDORYX_DEMO_TENANT_ID", "00000000-0000-0000-0000-000000000011")
		t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
		got, err := Load()
		if err != nil || !got.DemoReadAPI {
			t.Fatalf("got %+v err %v", got, err)
		}
	})
}

func TestLoginThrottleDefaults(t *testing.T) {
	clearEnv(t)
	got, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.LoginMaxAttempts != 5 || got.LoginLockBase != time.Minute || got.LoginLockCap != 15*time.Minute {
		t.Fatalf("lockout defaults = %+v", got)
	}
	if got.LoginIPBurst != 10 || got.LoginIPPerMinute != 20 || got.TrustProxy {
		t.Fatalf("per-client defaults = %+v", got)
	}
}

func TestLoginThrottleOverride(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_LOGIN_MAX_ATTEMPTS", "3")
	t.Setenv("CENDORYX_LOGIN_LOCK_SECONDS", "5")
	t.Setenv("CENDORYX_LOGIN_LOCK_MAX_SECONDS", "120")
	t.Setenv("CENDORYX_LOGIN_IP_BURST", "2")
	t.Setenv("CENDORYX_LOGIN_IP_PER_MINUTE", "7")
	t.Setenv("CENDORYX_TRUST_PROXY", "1")
	got, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.LoginMaxAttempts != 3 || got.LoginLockBase != 5*time.Second || got.LoginLockCap != 120*time.Second {
		t.Fatalf("lockout = %+v", got)
	}
	if got.LoginIPBurst != 2 || got.LoginIPPerMinute != 7 || !got.TrustProxy {
		t.Fatalf("per-client = %+v", got)
	}
}

func TestLoginThrottleRejectsBadValues(t *testing.T) {
	clearEnv(t)
	for _, tc := range []struct{ name, value, why string }{
		{"CENDORYX_LOGIN_MAX_ATTEMPTS", "0", "zero attempts would lock every sign-in"},
		{"CENDORYX_LOGIN_MAX_ATTEMPTS", "21", "beyond the documented range"},
		{"CENDORYX_LOGIN_MAX_ATTEMPTS", "five", "not a number"},
		{"CENDORYX_LOGIN_LOCK_SECONDS", "0", "a zero lock never applies"},
		{"CENDORYX_LOGIN_LOCK_SECONDS", "3601", "beyond the documented range"},
		{"CENDORYX_LOGIN_LOCK_MAX_SECONDS", "0", "a zero cap never applies"},
		{"CENDORYX_LOGIN_IP_BURST", "0", "no attempts allowed"},
		{"CENDORYX_LOGIN_IP_PER_MINUTE", "0", "no refill"},
		{"CENDORYX_LOGIN_IP_PER_MINUTE", "100001", "beyond the documented range"},
	} {
		t.Run(tc.name+"="+tc.value, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)
			if _, err := Load(); err == nil {
				t.Fatalf("accepted %s: %s", tc.value, tc.why)
			}
		})
	}
}

func TestLoginLockCapMustCoverBase(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_LOGIN_LOCK_SECONDS", "600")
	t.Setenv("CENDORYX_LOGIN_LOCK_MAX_SECONDS", "60")
	if _, err := Load(); err == nil {
		t.Fatal("a cap below the base was accepted")
	}
}

func TestAllowedOriginsParsing(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_ALLOWED_ORIGINS", " http://localhost:5173 , https://admin.example.com , http://localhost:5173 ")
	got, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := []string{"http://localhost:5173", "https://admin.example.com"}
	if len(got.AllowedOrigins) != len(want) {
		t.Fatalf("origins = %v, want %v", got.AllowedOrigins, want)
	}
	for i := range want {
		if got.AllowedOrigins[i] != want[i] {
			t.Fatalf("origins = %v, want %v", got.AllowedOrigins, want)
		}
	}
}

func TestAllowedOriginsRejectsAnythingButAnOrigin(t *testing.T) {
	for _, raw := range []string{
		"*",
		"https://*.example.com",
		"localhost:5173",
		"ftp://example.com",
		"https://example.com/dashboard",
		"https://example.com?x=1",
		"https://user:pass@example.com",
		"",
	} {
		t.Run(raw, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("CENDORYX_ALLOWED_ORIGINS", raw)
			got, err := Load()
			if raw == "" {
				if err != nil || len(got.AllowedOrigins) != 0 {
					t.Fatalf("empty value = %v, %v", got.AllowedOrigins, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted %q as an origin: %v", raw, got.AllowedOrigins)
			}
		})
	}
}

func TestAllowedOriginTrailingSlashIsNormalised(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_ALLOWED_ORIGINS", "https://admin.example.com/")
	got, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got.AllowedOrigins) != 1 || got.AllowedOrigins[0] != "https://admin.example.com" {
		t.Fatalf("origins = %v", got.AllowedOrigins)
	}
}

func TestAllowedOriginDropsTheDefaultPort(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_ALLOWED_ORIGINS", "https://admin.example.com:443, http://localhost:80")
	got, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := []string{"https://admin.example.com", "http://localhost"}
	if len(got.AllowedOrigins) != len(want) || got.AllowedOrigins[0] != want[0] || got.AllowedOrigins[1] != want[1] {
		t.Fatalf("origins = %v, want %v", got.AllowedOrigins, want)
	}
}

func TestDemoModeRefusesAnOriginAllowlist(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_DEMO_READ_API", "1")
	t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:18777")
	t.Setenv("CENDORYX_DEMO_TENANT_ID", "00000000-0000-0000-0000-000000000011")
	t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
	t.Setenv("CENDORYX_ALLOWED_ORIGINS", "http://localhost:5173")
	if _, err := Load(); err == nil {
		t.Fatal("demo mode accepted an allowlist it cannot honour")
	}
}

// Retiring the bearer path is only meaningful when mTLS can be verified.
func TestAttestationStatusModeAndRefreshConfiguration(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_ATTESTATION_STATUS_MODE", "enforce")
	if _, err := Load(); err == nil {
		t.Fatal("enforce mode without a status source was accepted")
	}
	t.Setenv("CENDORYX_ATTESTATION_STATUS_URL", "https://status.example/list.json")
	if _, err := Load(); err == nil {
		t.Fatal("enforce mode without attestation roots was accepted")
	}
	t.Setenv("CENDORYX_ATTESTATION_ROOTS", "attestation-roots.pem")
	got, err := Load()
	if err != nil || got.AttestationStatusMode != "enforce" || got.AttestationStatusRefreshMinutes != 60 {
		t.Fatalf("default status config = %+v, %v", got, err)
	}
	t.Setenv("CENDORYX_ATTESTATION_STATUS_MODE", "warn")
	t.Setenv("CENDORYX_ATTESTATION_STATUS_REFRESH_MINUTES", "0")
	got, err = Load()
	if err != nil || got.AttestationStatusMode != "warn" || got.AttestationStatusRefreshMinutes != 0 {
		t.Fatalf("overridden status config = %+v, %v", got, err)
	}
	t.Setenv("CENDORYX_ATTESTATION_STATUS_MODE", "fail-open")
	if _, err := Load(); err == nil {
		t.Fatal("invalid status mode was accepted")
	}
}

func TestRequireMTLSNeedsAClientCA(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_AUTH_ENABLED", "1")
	t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:18779")
	t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
	t.Setenv("CENDORYX_TLS_CERT", "cert.pem")
	t.Setenv("CENDORYX_TLS_KEY", "key.pem")
	t.Setenv("CENDORYX_AGENT_REQUIRE_MTLS", "1")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CENDORYX_DEVICE_CLIENT_CA") {
		t.Fatalf("err = %v, want a client-CA requirement", err)
	}
	t.Setenv("CENDORYX_DEVICE_CLIENT_CA", "ca.pem")
	got, err := Load()
	if err != nil || !got.AgentRequireMTLS {
		t.Fatalf("got = %+v, %v", got, err)
	}
}

func TestFileTLSAgentMTLSDefaults(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_AUTH_ENABLED", "1")
	t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:18779")
	t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
	t.Setenv("CENDORYX_TLS_CERT", "cert.pem")
	t.Setenv("CENDORYX_TLS_KEY", "key.pem")
	for _, tc := range []struct {
		name, ca, flag string
		want           bool
	}{
		{"client CA", "ca.pem", "", true},
		{"explicit opt out", "ca.pem", "0", false},
		{"no client CA", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CENDORYX_DEVICE_CLIENT_CA", tc.ca)
			t.Setenv("CENDORYX_AGENT_REQUIRE_MTLS", tc.flag)
			got, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if got.AgentRequireMTLS != tc.want {
				t.Errorf("AgentRequireMTLS = %t, want %t", got.AgentRequireMTLS, tc.want)
			}
		})
	}
}

// Alert delivery (ADR 0010) is opt-in per channel and refuses half-configured pairs: a
// deployment must not believe it notifies anyone when the SMTP relay or bot token is
// missing.
func TestLoadAlertDelivery(t *testing.T) {
	clearEnv(t)
	c, err := Load()
	if err != nil || c.AlertEmailTo != "" || c.AlertTelegramChatID != "" {
		t.Fatalf("defaults must leave alert delivery off: %+v %v", c, err)
	}

	clearEnv(t)
	t.Setenv("CENDORYX_ALERT_EMAIL_TO", "ops@example.test")
	t.Setenv("CENDORYX_SMTP_ADDR", "smtp.example.test:587")
	t.Setenv("CENDORYX_SMTP_FROM", "cendoryx@example.test")
	c, err = Load()
	if err != nil || c.AlertEmailTo != "ops@example.test" || c.SMTPAddr != "smtp.example.test:587" {
		t.Fatalf("email delivery = %+v, %v", c, err)
	}

	clearEnv(t)
	t.Setenv("CENDORYX_ALERT_TELEGRAM_CHAT_ID", "-1001")
	t.Setenv("CENDORYX_TELEGRAM_BOT_TOKEN", "token")
	if c, err = Load(); err != nil || c.AlertTelegramChatID != "-1001" || c.TelegramBotToken != "token" {
		t.Fatalf("telegram delivery = %+v, %v", c, err)
	}

	for _, tc := range []struct {
		name string
		env  map[string]string
	}{
		{"email target without relay", map[string]string{"CENDORYX_ALERT_EMAIL_TO": "ops@example.test"}},
		{"email target without from", map[string]string{"CENDORYX_ALERT_EMAIL_TO": "ops@example.test", "CENDORYX_SMTP_ADDR": "smtp.example.test:587"}},
		{"telegram target without token", map[string]string{"CENDORYX_ALERT_TELEGRAM_CHAT_ID": "-1001"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Fatal("a half-configured channel must refuse to start")
			}
		})
	}
}

// The dedicated agent listener (compose deployment) never serves cleartext and must not
// collide with the dashboard listener.
func TestAgentListenerRequiresTLS(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_AUTH_ENABLED", "1")
	t.Setenv("CENDORYX_LISTEN_ADDR", "0.0.0.0:8080")
	t.Setenv("CENDORYX_DATABASE_URL", "postgres://x")
	t.Setenv("CENDORYX_AGENT_LISTEN_ADDR", "0.0.0.0:8443")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "cleartext") {
		t.Fatalf("err = %v, want an agent-listener-requires-TLS error", err)
	}
	t.Setenv("CENDORYX_TLS_CERT", "cert.pem")
	t.Setenv("CENDORYX_TLS_KEY", "key.pem")
	got, err := Load()
	if err != nil || got.AgentListenAddr != "0.0.0.0:8443" {
		t.Fatalf("got = %+v, %v", got, err)
	}
	t.Setenv("CENDORYX_AGENT_LISTEN_ADDR", "0.0.0.0:8080")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "differ") {
		t.Fatalf("err = %v, want a same-address error", err)
	}
}

func TestTrustProxyHopsAndAgentPublicURL(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_TRUST_PROXY", "2")
	got, err := Load()
	if err != nil || !got.TrustProxy || got.TrustProxyHops != 2 {
		t.Fatalf("hops = %+v, %v", got.TrustProxyHops, err)
	}
	t.Setenv("CENDORYX_TRUST_PROXY", "yes")
	if _, err := Load(); err == nil {
		t.Fatal("non-numeric TRUST_PROXY accepted")
	}
	t.Setenv("CENDORYX_TRUST_PROXY", "")
	pin := "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70="
	t.Setenv("CENDORYX_AGENT_PUBLIC_URL", "https://mdm.example:8443/")
	t.Setenv("CENDORYX_AGENT_SPKI_PINS", pin)
	got, err = Load()
	if err != nil || got.AgentPublicURL != "https://mdm.example:8443" || len(got.AgentSPKIPins) != 1 {
		t.Fatalf("agent url = %q pins=%v, %v", got.AgentPublicURL, got.AgentSPKIPins, err)
	}
	for _, bad := range []string{"http://mdm.example:8443", "https://mdm.example/v1", "mdm.example"} {
		t.Setenv("CENDORYX_AGENT_PUBLIC_URL", bad)
		if _, err := Load(); err == nil {
			t.Errorf("agent public url %q accepted", bad)
		}
	}
	t.Setenv("CENDORYX_AGENT_PUBLIC_URL", "https://mdm.example:8443")
	t.Setenv("CENDORYX_AGENT_SPKI_PINS", "")
	if _, err := Load(); err == nil {
		t.Fatal("public URL without pins accepted")
	}
	t.Setenv("CENDORYX_AGENT_SPKI_PINS", "AAAA")
	if _, err := Load(); err == nil {
		t.Fatal("malformed pin accepted")
	}
}

// The QR provisioning extras: both or neither, an https URL, and a 32-byte URL-safe base64
// checksum (what `apksigner`-derived SHA-256 of the signing cert encodes to).
func TestAgentAPKProvisioningConfig(t *testing.T) {
	clearEnv(t)
	sum := "2Hu8SBsZ1pdRCrKUG1W-iVGzyo-5a3XpYyEXnwmT8AY"
	t.Setenv("CENDORYX_AGENT_APK_URL", "https://mdm.example/agent/cendoryx-agent.apk")
	t.Setenv("CENDORYX_AGENT_APK_SIGNATURE_CHECKSUM", sum)
	got, err := Load()
	if err != nil || got.AgentAPKURL == "" || got.AgentAPKSignatureChecksum != sum {
		t.Fatalf("apk config = %q %q, %v", got.AgentAPKURL, got.AgentAPKSignatureChecksum, err)
	}
	for name, env := range map[string][2]string{
		"url only":      {"https://mdm.example/a.apk", ""},
		"checksum only": {"", sum},
		"http url":      {"http://mdm.example/a.apk", sum},
		"short sum":     {"https://mdm.example/a.apk", "AAAA"},
		"std base64":    {"https://mdm.example/a.apk", "2Hu8SBsZ1pdRCrKUG1W+iVGzyo+5a3XpYyEXnwmT8AY"},
	} {
		t.Setenv("CENDORYX_AGENT_APK_URL", env[0])
		t.Setenv("CENDORYX_AGENT_APK_SIGNATURE_CHECKSUM", env[1])
		if _, err := Load(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestAgentAPKSHA256Validation(t *testing.T) {
	clearEnv(t)
	upper := strings.Repeat("A1B2C3D4", 8)
	t.Setenv("CENDORYX_AGENT_APK_SHA256", "  "+upper+"  ")
	got, err := Load()
	if err != nil {
		t.Fatalf("valid sha256 rejected: %v", err)
	}
	if got.AgentAPKSHA256 != strings.ToLower(upper) {
		t.Fatalf("sha256 = %q, want lowercase %q", got.AgentAPKSHA256, strings.ToLower(upper))
	}
	for _, bad := range []string{"abc", strings.Repeat("a", 63), strings.Repeat("a", 65), strings.Repeat("g", 64)} {
		t.Setenv("CENDORYX_AGENT_APK_SHA256", bad)
		if _, err := Load(); err == nil {
			t.Errorf("bad sha256 %q accepted", bad)
		}
	}
}

func TestMasterKeyParsing(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_MASTER_KEY", "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
	got, err := Load()
	if err != nil || len(got.MasterKey) != 32 {
		t.Fatalf("master key = %d bytes, %v", len(got.MasterKey), err)
	}
	t.Setenv("CENDORYX_MASTER_KEY", "short")
	if _, err := Load(); err == nil {
		t.Fatal("a short master key was accepted")
	}
}

// A data dir without certificate files turns the managed PKI on (Task 3): it needs the
// master key, opens the agent listener on :8443 by default and requires mTLS unless "0".
func TestDataDirTurnsOnTheManagedPKI(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_DATA_DIR", t.TempDir())
	if _, err := Load(); err == nil {
		t.Fatal("a data dir without a master key was accepted")
	}
	t.Setenv("CENDORYX_MASTER_KEY", "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !got.ManagedPKI || got.AgentListenAddr != ":8443" || !got.AgentRequireMTLS {
		t.Fatalf("managed=%v agent=%q mtls=%v", got.ManagedPKI, got.AgentListenAddr, got.AgentRequireMTLS)
	}
	t.Setenv("CENDORYX_AGENT_REQUIRE_MTLS", "0")
	t.Setenv("CENDORYX_AGENT_LISTEN_ADDR", "127.0.0.1:18783")
	got, err = Load()
	if err != nil || got.AgentRequireMTLS || got.AgentListenAddr != "127.0.0.1:18783" {
		t.Fatalf("overrides: mtls=%v agent=%q err=%v", got.AgentRequireMTLS, got.AgentListenAddr, err)
	}
	// Certificate files keep the file mode (dev material still works).
	t.Setenv("CENDORYX_TLS_CERT", "cert.pem")
	t.Setenv("CENDORYX_TLS_KEY", "key.pem")
	if got, err := Load(); err != nil || got.ManagedPKI {
		t.Fatalf("files mode: managed=%v err=%v", got.ManagedPKI, err)
	}
}

// The bootstrap file (Task 5) supplies what the environment does not; a real environment
// variable still wins, junk lines are refused, and a missing default file is fine.
func TestBootstrapFile(t *testing.T) {
	clearEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "cendoryx.conf")
	body := "# written by the installer\n" +
		"CENDORYX_AUTH_ENABLED=1\n" +
		"CENDORYX_DATABASE_URL=\"postgres://cendoryx_app:secret@127.0.0.1:5432/cendoryx\"\n" +
		"CENDORYX_LISTEN_ADDR=127.0.0.1:18999\n" +
		"CENDORYX_DATA_DIR=" + dir + "\n" +
		"CENDORYX_MASTER_KEY=MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, used, err := LoadBootstrap(path)
	if err != nil {
		t.Fatal(err)
	}
	if used != path || !cfg.AuthEnabled || cfg.ListenAddr != "127.0.0.1:18999" || !cfg.ManagedPKI ||
		cfg.DatabaseURL != "postgres://cendoryx_app:secret@127.0.0.1:5432/cendoryx" {
		t.Fatalf("cfg = listen %s managed %v db %s (from %s)", cfg.ListenAddr, cfg.ManagedPKI, cfg.DatabaseURL, used)
	}
	t.Setenv("CENDORYX_LISTEN_ADDR", "127.0.0.1:18998")
	if cfg, _, _ := LoadBootstrap(path); cfg.ListenAddr != "127.0.0.1:18998" {
		t.Fatalf("the environment must win over the file: %s", cfg.ListenAddr)
	}
	bad := filepath.Join(dir, "bad.conf")
	_ = os.WriteFile(bad, []byte("DATABASE_URL=x\n"), 0o600)
	if _, _, err := LoadBootstrap(bad); err == nil {
		t.Fatal("a non-CENDORYX key was accepted")
	}
	if _, _, err := LoadBootstrap(filepath.Join(dir, "missing.conf")); err == nil {
		t.Fatal("a missing explicit file was accepted")
	}
	bootstrapValues = nil
}

func TestBackupConfigFields(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_AUTH_ENABLED", "1")
	t.Setenv("CENDORYX_DATABASE_URL", "postgres://app@127.0.0.1:5432/cendoryx")
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.BackupDatabaseURL != got.DatabaseURL || got.PgDumpPath != "" {
		t.Fatalf("defaults mismatch: backup=%q pgdump=%q", got.BackupDatabaseURL, got.PgDumpPath)
	}
	t.Setenv("CENDORYX_BACKUP_DATABASE_URL", "postgres://migrator@127.0.0.1:5432/cendoryx")
	t.Setenv("CENDORYX_PG_DUMP", `E:\pgsql\bin\pg_dump.exe`)
	got, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.BackupDatabaseURL != "postgres://migrator@127.0.0.1:5432/cendoryx" || got.PgDumpPath != `E:\pgsql\bin\pg_dump.exe` {
		t.Fatalf("overrides mismatch: backup=%q pgdump=%q", got.BackupDatabaseURL, got.PgDumpPath)
	}
}

func TestLicensePublicKeySupportsKeyRing(t *testing.T) {
	clearEnv(t)
	origEmbedded := license.EmbeddedAuthorityKeys
	t.Cleanup(func() { license.EmbeddedAuthorityKeys = origEmbedded })
	license.EmbeddedAuthorityKeys = ""

	k1 := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	k2 := "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
	t.Setenv("CENDORYX_LICENSE_PUBLIC_KEY", "k1:"+k1+",k2:"+k2)
	got, err := Load()
	if err != nil || got.LicensePublicKey != "k1:"+k1+",k2:"+k2 {
		t.Fatalf("keyring load failed: got=%q err=%v", got.LicensePublicKey, err)
	}

	// Malformed override fails in dev mode without embedded keys.
	t.Setenv("CENDORYX_LICENSE_PUBLIC_KEY", "bad-key")
	if _, err := Load(); err == nil {
		t.Fatal("expected malformed CENDORYX_LICENSE_PUBLIC_KEY to fail in dev mode")
	}

	// With embedded keys, even an obsolete/malformed CENDORYX_LICENSE_PUBLIC_KEY does not crash Load().
	license.EmbeddedAuthorityKeys = "k1:" + k1
	gotEmbedded, err := Load()
	if err != nil || gotEmbedded.LicensePublicKey != "bad-key" {
		t.Fatalf("embedded build must tolerate obsolete override without crashing: got=%q err=%v", gotEmbedded.LicensePublicKey, err)
	}
}

func TestUpdaterURLAllowsComposeServiceNameAndRejectsExternal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		url    string
		wantOK bool
	}{
		{"loopback ipv4", "http://127.0.0.1:18910", true},
		{"loopback localhost", "http://localhost:18910/", true},
		{"compose updater service", "http://updater:18910", true},
		{"https rejected", "https://updater:18910", false},
		{"external host rejected", "http://evil.com:18910", false},
		{"subdomain spoof rejected", "http://updater.evil.com:18910", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("CENDORYX_UPDATER_URL", tc.url)
			t.Setenv("CENDORYX_UPDATER_TOKEN", "0123456789abcdef")
			got, err := Load()
			if tc.wantOK {
				if err != nil {
					t.Fatalf("Load(%q) err = %v, want nil", tc.url, err)
				}
				if got.UpdaterURL == "" {
					t.Fatalf("UpdaterURL empty for %q", tc.url)
				}
			} else if err == nil {
				t.Fatalf("Load(%q) succeeded, want error", tc.url)
			}
		})
	}
}

func TestAgentAPKCAFileConfig(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_AGENT_APK_CA_CERT", "  /etc/cendoryx/apk-ca.pem  ")
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.AgentAPKCAFile != "/etc/cendoryx/apk-ca.pem" {
		t.Fatalf("AgentAPKCAFile = %q", got.AgentAPKCAFile)
	}
}

func TestLicensePhase2PolicyFlagsDefaultOff(t *testing.T) {
	clearEnv(t)
	def, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if def.LicenseRejectV1 || def.LicenseStrictUnlicensed {
		t.Fatalf("Phase 2 cutoff flags must default OFF, got reject_v1=%v strict_unlicensed=%v", def.LicenseRejectV1, def.LicenseStrictUnlicensed)
	}

	t.Setenv("CENDORYX_LICENSE_REJECT_V1", "1")
	t.Setenv("CENDORYX_LICENSE_STRICT_UNLICENSED", "1")
	strict, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !strict.LicenseRejectV1 || !strict.LicenseStrictUnlicensed {
		t.Fatalf("expected Phase 2 cutoff flags enabled, got %+v", strict)
	}
}

func TestTrustedProxiesConfig(t *testing.T) {
	clearEnv(t)
	t.Setenv("CENDORYX_TRUSTED_PROXIES", "172.28.0.0/24, 10.0.0.2")
	got, err := Load()
	if err != nil {
		t.Fatalf("Load valid CENDORYX_TRUSTED_PROXIES: %v", err)
	}
	if got.TrustedProxies != "172.28.0.0/24, 10.0.0.2" {
		t.Fatalf("TrustedProxies = %q", got.TrustedProxies)
	}

	t.Setenv("CENDORYX_TRUSTED_PROXIES", "not-an-ip")
	if _, err := Load(); err == nil {
		t.Fatal("expected invalid CENDORYX_TRUSTED_PROXIES to fail")
	}
}

func TestBackupPasswordInjectionRequiresUsableURL(t *testing.T) {
	cases := []struct{ name, url, wantErr string }{
		{"empty url", "", "unusable"},
		{"not a url", "://bad", "unusable"},
		{"wrong scheme", "mysql://cendoryx_backup@db/cendoryx", "unusable"},
		{"no username", "postgres://db:5432/cendoryx", "unusable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CENDORYX_BACKUP_DB_PASSWORD", "secret")
			if tc.url != "" {
				t.Setenv("CENDORYX_BACKUP_DATABASE_URL", tc.url)
			}
			t.Setenv("CENDORYX_DATABASE_URL", "postgres://app@db/cendoryx")
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CENDORYX_BACKUP_DB_PASSWORD") {
				t.Fatalf("Load() error = %v, want a fail-closed error naming CENDORYX_BACKUP_DB_PASSWORD", err)
			}
		})
	}
}

func TestBackupPasswordInjectedIntoDSN(t *testing.T) {
	t.Setenv("CENDORYX_BACKUP_DB_PASSWORD", "p@ss:word")
	t.Setenv("CENDORYX_BACKUP_DATABASE_URL", "postgres://cendoryx_backup@db/cendoryx")
	t.Setenv("CENDORYX_DATABASE_URL", "postgres://app@db/cendoryx")
	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	u, err := url.Parse(c.BackupDatabaseURL)
	if err != nil {
		t.Fatalf("parse injected URL: %v", err)
	}
	pw, _ := u.User.Password()
	if u.User.Username() != "cendoryx_backup" || pw != "p@ss:word" {
		t.Fatalf("injected URL userinfo = %q/%q, want cendoryx_backup/p@ss:word", u.User.Username(), pw)
	}
}

func TestMapDirConfig(t *testing.T) {
	clearEnv(t)
	def, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if def.MapDir != "" {
		t.Fatalf("MapDir must default to empty without a data dir, got %q", def.MapDir)
	}

	// The basemap lives beside the data dir, never inside it: a backup of the data dir
	// (data.zip / data.tar.gz) must not grow by gigabytes of map tiles.
	dataDir := t.TempDir()
	t.Setenv("CENDORYX_DATA_DIR", dataDir)
	t.Setenv("CENDORYX_MASTER_KEY", "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
	derived, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(filepath.Dir(dataDir), "maps"); derived.MapDir != want {
		t.Fatalf("MapDir = %q, want %q", derived.MapDir, want)
	}

	explicit := t.TempDir()
	t.Setenv("CENDORYX_MAP_DIR", explicit)
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.MapDir != explicit {
		t.Fatalf("MapDir = %q, want the explicit %q", got.MapDir, explicit)
	}
}

func TestMapPublicKeyConfig(t *testing.T) {
	clearEnv(t)
	def, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if def.MapPublicKey != "" {
		t.Fatalf("MapPublicKey must default to empty, got %q", def.MapPublicKey)
	}
	// The map signing key is deliberately separate from the license authority key: the
	// two ring sources must not be the same variable.
	// A valid Ed25519 public key is 32 bytes of base64.
	key := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	t.Setenv("CENDORYX_MAP_PUBLIC_KEY", "map1:"+key)
	t.Setenv("CENDORYX_LICENSE_PUBLIC_KEY", "lic1:"+key)
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.MapPublicKey != "map1:"+key || got.LicensePublicKey != "lic1:"+key {
		t.Fatalf("keys mixed: map=%q license=%q", got.MapPublicKey, got.LicensePublicKey)
	}
}
