package licenseserver

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
)

// The wizard starts from CENDORYX_CENTRAL_PUBLIC_URL and an empty field does not erase it.
func TestSetupKeepsConfiguredPublicURL(t *testing.T) {
	h, code := newUnsetHarness(t)
	h.handler = NewHandler(Options{
		Store: h.store, Authority: h.authority, Box: h.box, DataDir: t.TempDir(), PublicURL: "https://env.example",
		LoginPolicy: auth.DefaultLoginPolicy, LoginLimiter: ratelimit.New(50, 120), Now: func() time.Time { return h.now },
	})
	if rec := h.do(http.MethodGet, "/v1/setup", nil, nil); !strings.Contains(rec.Body.String(), `"public_url":"https://env.example"`) {
		t.Fatalf("GET /v1/setup = %s, want the configured public_url", rec.Body.String())
	}
	if rec := h.do(http.MethodPost, "/v1/setup/recovery-pack", map[string]string{"code": code, "passphrase": "recovery-passphrase-2026"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("recovery pack = %d %s", rec.Code, rec.Body.String())
	}
	rec := h.do(http.MethodPost, "/v1/setup/complete", map[string]any{
		"code": code, "email": "founder@vendor.example", "display_name": "Founder",
		"password": "founder-password-1234", "skip_totp_enrollment": true, "public_url": "",
	}, nil)
	if rec.Code >= 300 {
		t.Fatalf("complete = %d %s", rec.Code, rec.Body.String())
	}
	s, err := ReadPublicSettings(t.Context(), h.store, "")
	if err != nil || s.PublicURL != "https://env.example" {
		t.Fatalf("saved public_url = %q, %v", s.PublicURL, err)
	}
	if rec := h.do(http.MethodGet, "/v1/setup", nil, nil); strings.Contains(rec.Body.String(), "public_url") {
		t.Fatalf("public_url still sent after setup: %s", rec.Body.String())
	}
}

func TestDescribeBackupSchedule(t *testing.T) {
	wib := time.FixedZone("WIB", 7*3600)
	now := time.Date(2026, 12, 31, 10, 0, 30, 0, wib)
	for _, c := range []struct {
		at   string
		want time.Time
	}{
		{"11:00", time.Date(2026, 12, 31, 11, 0, 0, 0, wib)},
		{"02:30", time.Date(2027, 1, 1, 2, 30, 0, 0, wib)},
		{"10:00", time.Date(2027, 1, 1, 10, 0, 0, 0, wib)},
	} {
		s := ServerSettingsPublic{BackupEnabled: true, BackupTime: c.at}
		describeBackupSchedule(&s, now)
		if s.ServerTimezone != "UTC+07:00 WIB" || s.NextBackupAt == nil || !s.NextBackupAt.Equal(c.want) {
			t.Fatalf("%s: %q %v, want %v", c.at, s.ServerTimezone, s.NextBackupAt, c.want)
		}
	}
	off := ServerSettingsPublic{BackupTime: "02:30"}
	describeBackupSchedule(&off, now.UTC())
	if off.ServerTimezone != "UTC+00:00" || off.NextBackupAt != nil {
		t.Fatalf("disabled: %q %v", off.ServerTimezone, off.NextBackupAt)
	}
}

// Settings warns about an http address at once and names the server's zone by the backup time.
func TestUISettingsWarnsHTTPAndShowsSchedule(t *testing.T) {
	f := newGuardFixture(t, false)
	f.run(t, f.h.ownerEmail, f.h.ownerPass, f.h.ownerTOTP, `
  await tick(30);
  const input = getEl('set-public-url');
  const warn = getEl('set-public-url-warn');
  input.value = 'http://lisensi.contoh.invalid';
  input.dispatch('input', {});
  assert(!warn.classList.contains('hidden'), 'no warning for http');
  input.value = 'https://lisensi.contoh.invalid';
  input.dispatch('input', {});
  assert(warn.classList.contains('hidden'), 'warning stays for https');
  const text = getEl('set-backup-schedule').textContent;
  assert(/zona waktu server: UTC[+-]\d\d:\d\d/.test(text) && text.includes('belum aktif'), 'schedule: ' + text);
`)
}
