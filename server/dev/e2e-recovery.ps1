# End-to-end check of the offline recovery path (ADR 0023).
#
#   docker compose up -d
#   pwsh -File dev/e2e-recovery.ps1
#
# It creates a throwaway admin, then proves that a lock is visible and can be cleared, that
# a password reset revokes live sessions and changes the credential, and that a TOTP reset
# does the same for the second factor. The seeded admin is never touched.
#
# Exit codes: 0 all checks passed, 1 an assertion failed, 2 the environment is missing.
$ErrorActionPreference = "Stop"
$base = "http://localhost:18778"
$probe = "cli-probe@example.com"
$tenant = "00000000-0000-0000-0000-000000000011"
$adminURL = "postgres://cendoryx_migrator:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
$script:failures = 0

if ((((docker compose ps --format "{{.Status}}") -join " ") -notmatch "healthy")) {
  Write-Output "SKIPPED: dev PostgreSQL is not running. Run \"docker compose up -d\" first."
  exit 2
}

function Check([string]$label, $actual, $expected) {
  if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label, $actual) }
  else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label, $actual, $expected); $script:failures++ }
}

function Psql([string]$sql) { $sql | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx -t -q }

# The CLI must run as a role that may write admin_user; the server must not.
function Admin { $env:CENDORYX_DATABASE_URL = $adminURL; & ./cendoryx-admin.exe @args }

function Body([string]$pass, [string]$totp) {
  '{"email":"' + $probe + '","password":"' + $pass + '","totp_code":"' + $totp + '"}'
}

function TryLogin([string]$pass, [string]$totp) {
  (Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body $pass $totp) -SkipHttpErrorCheck).StatusCode
}

go build -o ./cendoryx.exe ./cmd/cendoryx
go build -o ./cendoryx-admin.exe ./cmd/admin
go build -o ./totp.exe ./cmd/totp

Psql "DELETE FROM admin_user WHERE email = '$probe'" | Out-Null
Psql "INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role) VALUES (gen_random_uuid(), '$tenant', '$probe', 'CLI Probe', 'x', 'JBSWY3DPEHPK3PXP', 'viewer')" | Out-Null
$srv = $null

try {
  Check "listing shows the probe admin" ((Admin list | Out-String) -match [regex]::Escape($probe)) True

  $env:CENDORYX_ADMIN_PASSWORD = "probe-password-123"
  Check "password set" ((Admin set-password $probe | Out-String) -match "password updated") True

  # The server runs as the least-privilege role on the same host as the dashboard origin.
  $env:CENDORYX_DATABASE_URL = "postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
  $env:CENDORYX_AUTH_ENABLED = "1"
  $env:CENDORYX_LISTEN_ADDR = "localhost:18778"
  $env:CENDORYX_LOGIN_IP_BURST = "50"
  $srv = Start-Process -FilePath ./cendoryx.exe -PassThru -RedirectStandardError ./recovery-api.log -RedirectStandardOutput ./recovery-api.stdout.log
  $healthy = $false
  for ($i = 0; $i -lt 60; $i++) {
    Start-Sleep -Milliseconds 200
    # Any HTTP answer means the listener is up; the status itself is checked elsewhere.
    try { $null = Invoke-WebRequest "$base/healthz" -SkipHttpErrorCheck -TimeoutSec 5; $healthy = $true; break } catch { }
  }
  Check "server healthy" $healthy True

  Check "login with the new password" (TryLogin "probe-password-123" (./totp.exe -secret JBSWY3DPEHPK3PXP).Trim()) 200

  for ($i = 0; $i -lt 5; $i++) { TryLogin "wrong-$i" "000000" | Out-Null }
  Check "locked after repeated failures" (TryLogin "probe-password-123" (./totp.exe -secret JBSWY3DPEHPK3PXP).Trim()) 429
  Check "listing shows the lock" ((Admin list | Out-String) -match "locked until") True

  Check "unlock reports success" ((Admin unlock $probe | Out-String) -match "unlocked") True
  Check "login works right after unlock" (TryLogin "probe-password-123" (./totp.exe -secret JBSWY3DPEHPK3PXP).Trim()) 200

  $login = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body "probe-password-123" (./totp.exe -secret JBSWY3DPEHPK3PXP).Trim()) -SkipHttpErrorCheck -SessionVariable session
  Check "signed in before the reset" $login.StatusCode 200

  $env:CENDORYX_ADMIN_PASSWORD = "probe-password-456"
  # Earlier logins each created a session, so the count is whatever is live right now.
  Check "reset revokes the live sessions" ((Admin set-password $probe | Out-String) -match "([1-9]\d*) live session") True
  Check "old session rejected" (Invoke-WebRequest "$base/v1/auth/me" -WebSession $session -SkipHttpErrorCheck).StatusCode 401
  Check "old password rejected" (TryLogin "probe-password-123" (./totp.exe -secret JBSWY3DPEHPK3PXP).Trim()) 401
  Check "new password accepted" (TryLogin "probe-password-456" (./totp.exe -secret JBSWY3DPEHPK3PXP).Trim()) 200

  Remove-Item Env:CENDORYX_ADMIN_TOTP_SECRET -ErrorAction SilentlyContinue
  $totpOut = Admin reset-totp $probe | Out-String
  $secret = [regex]::Match($totpOut, "new secret: ([A-Z2-7]+)").Groups[1].Value
  Check "new secret printed" ([bool]$secret) True
  Check "old authenticator rejected" (TryLogin "probe-password-456" (./totp.exe -secret JBSWY3DPEHPK3PXP).Trim()) 401
  Check "new authenticator accepted" (TryLogin "probe-password-456" (./totp.exe -secret $secret).Trim()) 200
} finally {
  if ($srv) { Stop-Process -Id $srv.Id -Force -ErrorAction SilentlyContinue }
  Psql "DELETE FROM login_throttle WHERE key = sha256(convert_to('$probe', 'UTF8'))" | Out-Null
  Psql "DELETE FROM admin_user WHERE email = '$probe'" | Out-Null
  Remove-Item ./cendoryx-admin.exe, ./totp.exe, ./recovery-api.log, ./recovery-api.stdout.log -ErrorAction SilentlyContinue
}
Write-Output ("failures: " + $script:failures)
if ($script:failures -gt 0) { exit 1 }
