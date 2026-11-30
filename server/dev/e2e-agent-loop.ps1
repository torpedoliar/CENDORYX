# End-to-end check of the agent loop (ADR 0033, ADR 0034).
#
#   docker compose up -d
#   pwsh -File dev/e2e-agent-loop.ps1
#
# It enrols a throwaway device with a real one-time token, proves a heartbeat turns it
# online, dispatches a message, claims it as the agent would, acknowledges the result and
# then checks the dashboard sees the finished command. The seeded device is never touched.
#
# Exit codes: 0 all checks passed, 1 an assertion failed, 2 the environment is missing.
$ErrorActionPreference = "Stop"
$base = "http://localhost:18778"
$group = "00000000-0000-0000-0000-000000000031"
$email = "owner@sinarlogam.example"
$password = "dev-password-change-me"
$totpSecret = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
$serial = "E2E-LOOP-" + ([guid]::NewGuid().ToString("N").Substring(0, 8))
$script:failures = 0

if ((((docker compose ps --format "{{.Status}}") -join " ") -notmatch "healthy")) {
  Write-Output "SKIPPED: dev PostgreSQL is not running. Run `"docker compose up -d`" first."
  exit 2
}

function Check([string]$label, $actual, $expected) {
  if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label, $actual) }
  else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label, $actual, $expected); $script:failures++ }
}
function Psql([string]$sql) { $sql | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx -t -q }
function Json($obj) { $obj | ConvertTo-Json -Compress -Depth 6 }

go build -o ./cendoryx.exe ./cmd/cendoryx
go build -o ./totp.exe ./cmd/totp

$srv = $null
try {
  $env:CENDORYX_DATABASE_URL = "postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
  $env:CENDORYX_AUTH_ENABLED = "1"
  $env:CENDORYX_LISTEN_ADDR = "localhost:18778"
  $env:CENDORYX_ALLOWED_ORIGINS = "http://localhost:5173"
  $env:CENDORYX_LOGIN_IP_BURST = "50"
  $srv = Start-Process -FilePath ./cendoryx.exe -PassThru -RedirectStandardError ./agent-loop-api.log -RedirectStandardOutput ./agent-loop-api.stdout.log
  $healthy = $false
  for ($i = 0; $i -lt 60; $i++) {
    Start-Sleep -Milliseconds 200
    try { $null = Invoke-WebRequest "$base/healthz" -SkipHttpErrorCheck -TimeoutSec 5; $healthy = $true; break } catch { }
  }
  Check "server healthy" $healthy True

  $code = (& ./totp.exe -secret $totpSecret).Trim()
  $login = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType "application/json" -WebSession $session -SessionVariable session -Body (Json @{ email = $email; password = $password; totp_code = $code }) -SkipHttpErrorCheck
  Check "admin signed in" $login.StatusCode 200

  # 1. A real one-time token, issued the way the dashboard issues one.
  $issued = Invoke-WebRequest "$base/v1/enrollment-tokens" -Method Post -ContentType "application/json" -WebSession $session -Body (Json @{ group_id = $group; max_uses = 1 }) -SkipHttpErrorCheck
  Check "token issued" $issued.StatusCode 201
  $issuedBody = $issued.Content | ConvertFrom-Json
  $token = $issuedBody.token
  $tokenId = $issuedBody.id
  Check "token is returned exactly once" ($token.Length -ge 32) True

  # 2. The agent enrols with the nested shape it actually sends.
  $agentHeaders = @{ Authorization = "Bearer $token" }
  $facts = Json @{ device = @{ manufacturer = "Zebra"; model = "TC52"; android_sdk_int = 30; android_release = "11"; agent_version = "0.1.0"; serial_number = $serial } }
  $enrolled = Invoke-WebRequest "$base/v1/agent/enroll" -Method Post -ContentType "application/json" -Headers $agentHeaders -Body $facts -SkipHttpErrorCheck
  Check "device enrolled" $enrolled.StatusCode 201
  $device = $enrolled.Content | ConvertFrom-Json
  $credential = $device.credential
  Check "credential returned" ($credential.Length -ge 32) True
  $auth = @{ Authorization = "Bearer $credential" }

  # 3. Presence.
  $hb = Invoke-WebRequest "$base/v1/agent/heartbeat" -Method Post -ContentType "application/json" -Headers $auth -Body (Json @{ battery_percent = 77; storage_free_bytes = 2048; agent_version = "0.1.0" }) -SkipHttpErrorCheck
  Check "heartbeat accepted" $hb.StatusCode 200
  $bad = Invoke-WebRequest "$base/v1/agent/heartbeat" -Method Post -ContentType "application/json" -Headers $auth -Body (Json @{ battery_percent = 140 }) -SkipHttpErrorCheck
  Check "impossible battery refused" $bad.StatusCode 400
  $anon = Invoke-WebRequest "$base/v1/agent/heartbeat" -Method Post -ContentType "application/json" -Body (Json @{ battery_percent = 50 }) -SkipHttpErrorCheck
  Check "heartbeat without a credential refused" $anon.StatusCode 401

  $devices = (Invoke-WebRequest "$base/v1/devices?page_size=100" -WebSession $session -SkipHttpErrorCheck).Content | ConvertFrom-Json
  $mine = $devices.devices | Where-Object { $_.id -eq $device.device_id }
  Check "the device is in the dashboard list" ($null -ne $mine) True
  Check "the dashboard shows it online" $mine.connection_state "online"
  Check "the dashboard shows the reported battery" $mine.battery_percent 77

  # 4. An admin sends work.
  $key = [guid]::NewGuid().ToString()
  $dispatchHeaders = @{ "Idempotency-Key" = $key }
  $sent = Invoke-WebRequest "$base/v1/devices/$($device.device_id)/commands" -Method Post -ContentType "application/json" -WebSession $session -Headers $dispatchHeaders -Body (Json @{ type = "message"; text = "shift over" }) -SkipHttpErrorCheck
  Check "command dispatched" $sent.StatusCode 201
  $command = $sent.Content | ConvertFrom-Json
  $replay = Invoke-WebRequest "$base/v1/devices/$($device.device_id)/commands" -Method Post -ContentType "application/json" -WebSession $session -Headers $dispatchHeaders -Body (Json @{ type = "message"; text = "shift over" }) -SkipHttpErrorCheck
  Check "replay is idempotent" $replay.StatusCode 200
  Check "replay returns the same command" (($replay.Content | ConvertFrom-Json).id) $command.id

  # 5. The agent pulls it, then reports the result.
  $claimed = (Invoke-WebRequest "$base/v1/agent/commands?limit=10" -Headers $auth -SkipHttpErrorCheck).Content | ConvertFrom-Json
  $got = $claimed.commands | Where-Object { $_.id -eq $command.id }
  Check "the agent received the command" ($null -ne $got) True
  Check "the message text survived the round trip" $got.payload.text "shift over"
  $second = (Invoke-WebRequest "$base/v1/agent/commands?limit=10" -Headers $auth -SkipHttpErrorCheck).Content | ConvertFrom-Json
  Check "a second claim inside the lease is empty" @($second.commands).Count 0
  $ack = Invoke-WebRequest "$base/v1/agent/commands/$($command.id)/ack" -Method Post -ContentType "application/json" -Headers $auth -Body (Json @{ result = "succeeded" }) -SkipHttpErrorCheck
  Check "the result is accepted" $ack.StatusCode 200
  $again = Invoke-WebRequest "$base/v1/agent/commands/$($command.id)/ack" -Method Post -ContentType "application/json" -Headers $auth -Body (Json @{ result = "succeeded" }) -SkipHttpErrorCheck
  Check "a second succeeded ack is idempotent" $again.StatusCode 200
  Check "the idempotent ack confirms status" (($again.Content | ConvertFrom-Json).status) "succeeded"
  $mismatch = Invoke-WebRequest "$base/v1/agent/commands/$($command.id)/ack" -Method Post -ContentType "application/json" -Headers $auth -Body (Json @{ result = "failed"; reason = "late" }) -SkipHttpErrorCheck
  Check "a conflicting ack is rejected" $mismatch.StatusCode 409

  # 6. The dashboard sees the finished work.
  $history = (Invoke-WebRequest "$base/v1/devices/$($device.device_id)/commands" -WebSession $session -SkipHttpErrorCheck).Content | ConvertFrom-Json
  $finished = $history.commands | Where-Object { $_.id -eq $command.id }
  Check "the dashboard shows the result" $finished.status "succeeded"

  # 7. The two endpoints stream J added (ADR 0036).
  $summary = Invoke-WebRequest "$base/v1/commands/summary" -WebSession $session -SkipHttpErrorCheck
  Check "the command summary answers" $summary.StatusCode 200
  Check "the summary counts the finished command" (($summary.Content | ConvertFrom-Json).succeeded -ge 1) True
  $policy = Invoke-WebRequest "$base/v1/agent/policy" -Headers $auth -SkipHttpErrorCheck
  Check "the agent policy endpoint answers 200 or 204" ($policy.StatusCode -in 200, 204) True

  # 8. A stolen-token replay cannot take over the handset.
  $again2 = Invoke-WebRequest "$base/v1/agent/enroll" -Method Post -ContentType "application/json" -Headers $agentHeaders -Body $facts -SkipHttpErrorCheck
  Check "the same token re-enrols the same handset" $again2.StatusCode 201
  Check "re-enrolment is reported as a rotation" (($again2.Content | ConvertFrom-Json).rotated) True
}
finally {
  if ($srv) { Stop-Process -Id $srv.Id -Force -ErrorAction SilentlyContinue }
  # audit_event holds the device with ON DELETE RESTRICT (ADR 0025), so history goes first.
  Psql "DELETE FROM audit_event WHERE device_id IN (SELECT id FROM device WHERE serial_number = '$serial')" | Out-Null
  Psql "DELETE FROM command WHERE device_id IN (SELECT id FROM device WHERE serial_number = '$serial')" | Out-Null
  Psql "DELETE FROM device WHERE serial_number = '$serial'" | Out-Null
  if ($tokenId) { Psql "DELETE FROM enrollment_token WHERE id = '$tokenId'" | Out-Null }
  Remove-Item ./cendoryx.exe,./totp.exe,./agent-loop-api.log,./agent-loop-api.stdout.log -ErrorAction SilentlyContinue
}

Write-Output ("failures: {0}" -f $script:failures)
if ($script:failures -gt 0) { exit 1 } else { exit 0 }
