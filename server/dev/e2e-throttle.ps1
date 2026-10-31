# End-to-end check of sign-in throttling (ADR 0020) and admin email normalisation
# (ADR 0021) against the dev database.
#
#   docker compose up -d
#   pwsh -File dev/e2e-throttle.ps1
#
# It starts four short-lived servers with different budgets, so each scenario is
# isolated: a lock that outlives a correct password, a lock that expires, the
# per-client budget that is independent of any account, and one counter per account
# regardless of how the address is spelled.
#
# Exit codes: 0 all checks passed, 1 an assertion failed, 2 the environment is missing.
$ErrorActionPreference = "Stop"
$base = "http://127.0.0.1:18778"
$email = "owner@sinarlogam.example"
$password = "dev-password-change-me"
# The TOTP secret belongs to the seeded admin. Override it with the same variable the
# seed accepts, so the script keeps working after a re-seed with another secret.
$secret = $env:CENDORYX_SEED_ADMIN_TOTP_SECRET
if (-not $secret) { $secret = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP" }
$script:failures = 0

if ((((docker compose ps --format "{{.Status}}") -join " ") -notmatch "healthy")) {
  Write-Output "SKIPPED: dev PostgreSQL is not running. Run \"docker compose up -d\" first."
  exit 2
}

function Check([string]$label, $actual, $expected) {
  if ("$actual" -eq "$expected") {
    Write-Output ("ok   {0} = {1}" -f $label, $actual)
  } else {
    Write-Output ("FAIL {0} = {1}, want {2}" -f $label, $actual, $expected)
    $script:failures++
  }
}

function Clear-Throttle {
  "DELETE FROM login_throttle" | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx -q
}

function Code { (./totp.exe -secret $secret).Trim() }

function Body([string]$address, [string]$pass, [string]$totp) {
  '{"email":"' + $address + '","password":"' + $pass + '","totp_code":"' + $totp + '"}'
}

function Start-Server([hashtable]$env) {
  Remove-Item Env:CENDORYX_LOGIN_* -ErrorAction SilentlyContinue
  Remove-Item Env:CENDORYX_TRUST_PROXY -ErrorAction SilentlyContinue
  $env:CENDORYX_DATABASE_URL = "postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
  $env:CENDORYX_AUTH_ENABLED = "1"
  $env:CENDORYX_LISTEN_ADDR = "127.0.0.1:18778"
  foreach ($k in $env.Keys) { Set-Item -Path ("Env:" + $k) -Value $env[$k] }
  $p = Start-Process -FilePath ./cendoryx.exe -PassThru -RedirectStandardError ./e2e-server.log -RedirectStandardOutput ./e2e-server.stdout.log
  for ($i = 0; $i -lt 40; $i++) {
    Start-Sleep -Milliseconds 150
    try { if ((Invoke-WebRequest "$base/healthz" -SkipHttpErrorCheck).StatusCode -eq 200) { return $p } } catch { }
  }
  throw "server did not become healthy"
}

function Stop-Server($p) {
  Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue
  Start-Sleep -Milliseconds 400
}

go build -o ./cendoryx.exe ./cmd/cendoryx
go build -o ./totp.exe ./cmd/totp

# 1. A lock outlives a correct password.
Clear-Throttle
$srv = Start-Server @{ CENDORYX_LOGIN_LOCK_SECONDS = "60"; CENDORYX_LOGIN_LOCK_MAX_SECONDS = "60"; CENDORYX_LOGIN_IP_BURST = "50" }
try {
  for ($i = 1; $i -le 5; $i++) {
    $r = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body $email "wrong-$i" "000000") -SkipHttpErrorCheck
    Check "attempt $i status" $r.StatusCode 401
  }
  $locked = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body $email $password (Code)) -SkipHttpErrorCheck
  Check "correct password while locked" $locked.StatusCode 429
  $retry = [int](@($locked.Headers["Retry-After"])[0])
  Check "retry-after is within the lock" ($retry -gt 0 -and $retry -le 60) True
  $cookies = @($locked.Headers["Set-Cookie"] | Where-Object { $_ })
  Check "no session cookie issued" $cookies.Count 0
} finally { Stop-Server $srv }

# 2. The lock expires and a correct sign-in then works.
Clear-Throttle
$srv = Start-Server @{ CENDORYX_LOGIN_LOCK_SECONDS = "2"; CENDORYX_LOGIN_LOCK_MAX_SECONDS = "4"; CENDORYX_LOGIN_IP_BURST = "50" }
try {
  for ($i = 1; $i -le 5; $i++) {
    Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body $email "wrong-$i" "000000") -SkipHttpErrorCheck | Out-Null
  }
  $early = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body $email $password (Code)) -SkipHttpErrorCheck
  Check "before expiry" $early.StatusCode 429
  Start-Sleep -Seconds 3
  $later = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body $email $password (Code)) -SkipHttpErrorCheck -SessionVariable session
  Check "after expiry" $later.StatusCode 200
  $devices = Invoke-WebRequest "$base/v1/devices?page_size=3" -WebSession $session -SkipHttpErrorCheck
  Check "authenticated devices" $devices.StatusCode 200
} finally { Stop-Server $srv }

# 3. The per-client budget is independent of any account.
Clear-Throttle
$srv = Start-Server @{ CENDORYX_LOGIN_IP_BURST = "2"; CENDORYX_LOGIN_IP_PER_MINUTE = "1"; CENDORYX_LOGIN_LOCK_SECONDS = "60" }
try {
  foreach ($n in 1, 2) {
    $r = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body "spray-$n@example.com" "wrong" "000000") -SkipHttpErrorCheck
    Check "spray $n status" $r.StatusCode 401
  }
  $cut = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body "spray-3@example.com" "wrong" "000000") -SkipHttpErrorCheck
  Check "third address from the same client" $cut.StatusCode 429
  $blocked = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body $email $password (Code)) -SkipHttpErrorCheck
  Check "valid sign-in also blocked by client budget" $blocked.StatusCode 429
} finally { Stop-Server $srv }

# 4. One account, one counter: spelling variants must not buy extra attempts.
Clear-Throttle
$srv = Start-Server @{ CENDORYX_LOGIN_LOCK_SECONDS = "60"; CENDORYX_LOGIN_LOCK_MAX_SECONDS = "60"; CENDORYX_LOGIN_IP_BURST = "50" }
try {
  $variants = @(
    "owner@sinarlogam.example",
    "OWNER@sinarlogam.example",
    " owner@sinarlogam.example ",
    "Owner@Sinarlogam.Example"
  )
  for ($i = 0; $i -lt $variants.Count; $i++) {
    $r = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body $variants[$i] "wrong" "000000") -SkipHttpErrorCheck
    Check "variant $($i + 1) status" $r.StatusCode 401
  }
  $fifth = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body "owner@SINARLOGAM.EXAMPLE" "wrong" "000000") -SkipHttpErrorCheck
  Check "fifth failure across spellings locks" ($fifth.Content -match '"retry_after_seconds"') True
  $canonical = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -Body (Body $email $password (Code)) -SkipHttpErrorCheck
  Check "canonical spelling is locked too" $canonical.StatusCode 429
} finally { Stop-Server $srv }

Clear-Throttle
Remove-Item ./totp.exe -ErrorAction SilentlyContinue
Write-Output ("failures: " + $script:failures)
if ($script:failures -gt 0) { exit 1 }
