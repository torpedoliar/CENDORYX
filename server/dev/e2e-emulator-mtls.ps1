# mTLS end-to-end proof (ADR 0032 §3/§5, ADR 0043).
# Deterministic part (no device): a host-generated CSR enrolls over pinned TLS, the issued
# client certificate authenticates /v1/agent/heartbeat over mTLS, and revoking it in the DB
# makes the very next request 401. Device part (when a serial is passed): the agent
# generates its Keystore key + CSR, receives a certificate and heartbeats over mTLS.
param(
    [int]$Port = 18782,
    [string]$Serial = '',
    # When set (e.g. https://10.10.6.9:18782) the device reaches the API over the LAN instead
    # of an adb reverse tunnel; the dev leaf then also carries that IP as a SAN.
    [string]$DeviceServer = '',
    # Google's attestation status list is fetched (and enforced) unless switched off.
    [switch]$NoStatus
)
$ErrorActionPreference = 'Stop'
$serverRoot = Split-Path $PSScriptRoot -Parent
$tlsDir = Join-Path $PSScriptRoot 'tls'
$sfx = [guid]::NewGuid().ToString('N').Substring(0,8)
$script:failures = 0
$group = $null; $policy = $null; $tokenId = $null; $deviceId = $null; $srv = $null
function Check([string]$label, $actual, $expected) {
  $stamp = Get-Date -Format 'HH:mm:ss'
  if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label,$actual) }
  else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label,$actual,$expected); $script:failures++ }
}
function Psql([string]$sql) {
  $raw = $sql | docker compose -f "$serverRoot\docker-compose.yml" exec -T postgres psql -U cendoryx_migrator -d cendoryx -t -q 2>&1
  if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join " ")) }
  $text = (($raw -join "").Trim())
  if ($text -match '(?m)^ERROR:') { throw ("psql error: " + $text) }
  return $text
}
if (((docker compose -f "$serverRoot\docker-compose.yml" ps --format '{{.Status}}') -join ' ') -notmatch 'healthy') { Write-Output 'SKIPPED: Postgres not healthy'; exit 2 }
# Regenerate the dev TLS material only when missing: the pin stays stable and we avoid the
# occasional child-pwsh startup stall. Fresh checkouts get a bounded regeneration attempt.
if ($DeviceServer) {
  try { $env:CENDORYX_DEV_EXTRA_SAN = 'IP:' + (([uri]$DeviceServer).Host) } catch { }
}
$needGen = ($DeviceServer -ne '') -or -not (Test-Path (Join-Path $tlsDir 'dev-server-fullchain.pem'))
if ($needGen) {
  $gen = Start-Job -ScriptBlock { param($d) & pwsh -NoProfile -File "$d\gen-dev-tls.ps1" } -ArgumentList $PSScriptRoot
  if (Wait-Job $gen -Timeout 120) { Receive-Job $gen | Out-Null } else { Stop-Job $gen; Write-Output 'WARNING: gen-dev-tls timed out' }
  Remove-Job $gen -Force -ErrorAction SilentlyContinue
} else {
  Write-Output 'TLS material present; generation skipped'
}
$fullchain = Join-Path $tlsDir 'dev-server-fullchain.pem'
$leafKey = Join-Path $tlsDir 'dev-server-key.pem'
$deviceCA = Join-Path $tlsDir 'dev-device-ca.pem'
$deviceCAKey = Join-Path $tlsDir 'dev-device-ca-key.pem'
$attestationRoots = Join-Path $tlsDir 'attestation-roots.pem'
$pinCA = (openssl x509 -in (Join-Path $tlsDir 'dev-ca.pem') -pubkey -noout | openssl pkey -pubin -outform DER 2>$null | openssl dgst -sha256 -binary | base64).Trim()

# Start the API with TLS + the device issuing CA via `go run` (the host blocks fresh exe
# execution, but the toolchain's temp binary runs). The server's log goes to a file so
# enrollment/refusal reasons stay inspectable after the run.
$serverLog = Join-Path $env:TEMP "cdx-mtls-server-$Port.log"
Remove-Item $serverLog -ErrorAction SilentlyContinue
$psi = New-Object System.Diagnostics.ProcessStartInfo
$psi.FileName = 'cmd.exe'
$psi.Arguments = "/c go run ./cmd/cendoryx >> `"$serverLog`" 2>&1"
$psi.WorkingDirectory = $serverRoot
$psi.UseShellExecute = $false
$envs = @(
  "CENDORYX_DATABASE_URL=postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable",
  "CENDORYX_AUTH_ENABLED=1",
  "CENDORYX_LISTEN_ADDR=0.0.0.0:$Port",
  "CENDORYX_TLS_CERT=$fullchain",
  "CENDORYX_TLS_KEY=$leafKey",
  "CENDORYX_DEVICE_CLIENT_CA=$deviceCA",
  # Pin the intent: with a client CA configured the loader now defaults to mTLS, and this
  # harness enrolls over certificates, so make the requirement explicit rather than implied.
  "CENDORYX_AGENT_REQUIRE_MTLS=1",
  "CENDORYX_DEVICE_CA_CERT=$deviceCA",
  "CENDORYX_DEVICE_CA_KEY=$deviceCAKey"
)
# Real Google attestation roots when the bundle is present: the server then asks the agent
# for an attested key at enrollment (ADR 0032 §1–2) and records the verified facts.
if (Test-Path $attestationRoots) { $envs += "CENDORYX_ATTESTATION_ROOTS=$attestationRoots" }
# Google's revocation status list, enforced: a revoked device key must be refused. The
# server fetches it at startup and refreshes it in the background; offline it only logs.
if (-not $NoStatus) {
  $envs += "CENDORYX_ATTESTATION_STATUS_URL=https://android.googleapis.com/attestation/status"
  $envs += "CENDORYX_ATTESTATION_STATUS_MODE=enforce"
  Write-Output 'attestation status list: enforce (Google)'
}
Write-Output ("attestation roots: " + $(if (Test-Path $attestationRoots) { 'enabled' } else { 'absent (server ignores chains)' }))
foreach ($kv in $envs) { $k, $v = $kv -split '=', 2; $psi.Environment[$k] = $v }
$srv = [System.Diagnostics.Process]::Start($psi)
$base = "https://127.0.0.1:$Port"
$up = $false
for ($i=0; $i -lt 30; $i++) { Start-Sleep -Seconds 1; & curl.exe -k -s --max-time 2 "$base/healthz" | Out-Null; if ($LASTEXITCODE -eq 0) { $up = $true; break } }
Check 'TLS API with device CA is up' $up True
if (-not $up) { throw 'the TLS API did not start' }
try {
  # Probe group + published policy.
  $group = (Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000011','00000000-0000-0000-0000-000000000021','mTLS probe $sfx','dedicated') RETURNING id::text").Trim()
  $policy = (Psql "INSERT INTO policy(id,tenant_id,group_id,name) VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000011','$group','mTLS probe policy $sfx') RETURNING id::text").Trim()
  Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000011','$policy',1,'published','{`"camera`":{`"disabled`":true}}'::jsonb,now())" | Out-Null

  # Admin sign-in + token over the TLS API (curl -k: the dev CA is not in the host store).
  $cookie = Join-Path $env:TEMP 'cdx-mtls-cookie.txt'
  $totp = (& "$serverRoot\totp.exe" -secret 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP').Trim()
  $loginBody = "{`"email`":`"owner@sinarlogam.example`",`"password`":`"dev-password-change-me`",`"totp_code`":`"$totp`"}"
  & curl.exe -k -s -c $cookie -o NUL -X POST "$base/v1/auth/login" -H 'Content-Type: application/json' -d $loginBody
  $tokJson = & curl.exe -k -s -b $cookie -X POST "$base/v1/enrollment-tokens" -H 'Content-Type: application/json' -d "{`"group_id`":`"$group`",`"ttl_seconds`":3600,`"max_uses`":2}"
  $tok = $tokJson | ConvertFrom-Json
  $tokenId = $tok.id
  Check 'enrollment token issued over TLS' ($null -ne $tokenId -and $tokenId.Length -eq 36) True

  # --- Deterministic host CSR -> client cert -> mTLS ---
  $ck = Join-Path $env:TEMP 'cdx-host-key.pem'
  $csr = Join-Path $env:TEMP 'cdx-host.csr'
  $csrDer = Join-Path $env:TEMP 'cdx-host.csr.der'
  openssl ecparam -name prime256v1 -genkey -noout -out $ck 2>$null
  openssl req -new -key $ck -out $csr -subj '//CN=host-mtls-probe' 2>$null
  openssl req -in $csr -outform DER -out $csrDer 2>$null
  $csrB64 = [Convert]::ToBase64String([IO.File]::ReadAllBytes($csrDer))
  $enrollBody = "{`"device_key`":`"mtls-host-$([guid]::NewGuid().ToString('N').Substring(0,8))`",`"platform`":`"android`",`"csr_der`":`"$csrB64`"}"
  $enroll = (& curl.exe -k -s -X POST "$base/v1/agent/enroll" -H "Authorization: Bearer $($tok.token)" -H 'Content-Type: application/json' -d $enrollBody) | ConvertFrom-Json
  Check 'enrollment issued a client certificate' ($null -ne $enroll.certificate -and $enroll.certificate.Length -gt 100) True
  Check 'bearer is cleared once the cert exists' ([string]::IsNullOrEmpty($enroll.credential)) True
  $hostCert = Join-Path $env:TEMP 'cdx-host-cert.pem'
  [IO.File]::WriteAllText($hostCert, $enroll.certificate)
  $hostDevice = $enroll.device_id
  Check 'certificate credential stored as mtls-cert' (Psql "SELECT count(*) FROM device_credential WHERE device_id='$hostDevice' AND kind='mtls-cert' AND revoked_at IS NULL") '1'

  # Windows curl is Schannel and refuses PEM client certs, so the mTLS requests go through
  # a tiny Go probe (dev/agentprobe) that presents the PEM pair natively.
  Push-Location $serverRoot
  try {
    $hb = (& go run ./dev/agentprobe -url "$base/v1/agent/heartbeat" -cert $hostCert -key $ck 2>$null | Select-Object -Last 1)
    Check 'heartbeat accepted over mTLS' $hb '200'
    $anon = & curl.exe -k -s -o NUL -w '%{http_code}' -X POST "$base/v1/agent/heartbeat" -H 'Content-Type: application/json' -d '{}'
    Check 'anonymous agent request rejected' $anon '401'

    # Renewal rekeys: a fresh CSR presented over the current certificate yields a new one,
    # and the previous certificate stops working (ADR 0032 §3).
    $nk = Join-Path $env:TEMP 'cdx-renew-key.pem'
    $ncsrDer = Join-Path $env:TEMP 'cdx-renew.csr.der'
    openssl ecparam -name prime256v1 -genkey -noout -out $nk 2>$null
    openssl req -new -key $nk -out ($ncsrDer + '.csr') -subj '//CN=host-renew-probe' 2>$null
    openssl req -in ($ncsrDer + '.csr') -outform DER -out $ncsrDer 2>$null
    $nb64 = [Convert]::ToBase64String([IO.File]::ReadAllBytes($ncsrDer))
    $renewOut = Join-Path $env:TEMP 'cdx-renew.json'
    $rc = (& go run ./dev/agentprobe -url "$base/v1/agent/credentials/renew" -cert $hostCert -key $ck -body "{`"csr_der`":`"$nb64`"}" -out $renewOut 2>$null | Select-Object -Last 1)
    Check 'renewal accepted over mTLS' $rc '200'
    $renewed = Get-Content $renewOut -Raw | ConvertFrom-Json
    $newCert = Join-Path $env:TEMP 'cdx-host-cert2.pem'
    [IO.File]::WriteAllText($newCert, $renewed.certificate)
    $hbNew = (& go run ./dev/agentprobe -url "$base/v1/agent/heartbeat" -cert $newCert -key $nk 2>$null | Select-Object -Last 1)
    Check 'renewed certificate authenticates' $hbNew '200'
    $hbOld = (& go run ./dev/agentprobe -url "$base/v1/agent/heartbeat" -cert $hostCert -key $ck 2>$null | Select-Object -Last 1)
    Check 'renewal revoked the previous certificate' $hbOld '401'

    # Revocation is immediate: the next request with the current certificate is refused.
    Psql "UPDATE device_credential SET revoked_at = now() WHERE device_id='$hostDevice' AND kind='mtls-cert'" | Out-Null
    $after = (& go run ./dev/agentprobe -url "$base/v1/agent/heartbeat" -cert $newCert -key $nk 2>$null | Select-Object -Last 1)
    Check 'revoked certificate is refused on the next request' $after '401'
  } finally { Pop-Location }

  Psql "DELETE FROM audit_event WHERE device_id='$hostDevice'" | Out-Null
  Psql "DELETE FROM device_event WHERE device_id='$hostDevice'" | Out-Null
  Psql "DELETE FROM device_credential WHERE device_id='$hostDevice'" | Out-Null
  Psql "DELETE FROM device WHERE id='$hostDevice'" | Out-Null
  if ($deviceId) { $deviceId = $null }

  # --- Device part: the agent generates its Keystore key + CSR and presents mTLS ---
  if ($Serial) {
    $adb = "$env:LOCALAPPDATA\Android\Sdk\platform-tools\adb.exe"
    if ((& $adb devices | Select-String "$Serial\s+device" | Measure-Object).Count -eq 0) { Write-Output "SKIPPED device part: $Serial not connected"; }
    else {
      # A device_key is derived from the hardware serial, so a probe enrollment left in
      # the DB would make this run fail with "device already enrolled". Remove only probe
      # devices (never seeded rows) for this serial.
      $devSerial = (& $adb -s $Serial shell getprop ro.serialno 2>$null).Trim()
      if ($devSerial) {
        $stale = (Psql "SELECT d.id::text FROM device d JOIN device_group g ON g.id=d.group_id WHERE d.serial_number='$devSerial' AND (g.name LIKE 'Zebra probe%' OR g.name LIKE 'TLS%probe%' OR g.name LIKE 'mTLS probe%')") -split '\s+' | Where-Object { $_ }
        foreach ($d in $stale) {
          & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET | Out-Null
          Psql "DELETE FROM audit_event WHERE device_id='$d'" | Out-Null
          Psql "DELETE FROM command WHERE device_id='$d'" | Out-Null
          Psql "DELETE FROM shift_session WHERE device_id='$d'" | Out-Null
          Psql "DELETE FROM alert WHERE device_id='$d'" | Out-Null
          Psql "DELETE FROM device_event WHERE device_id='$d'" | Out-Null
          Psql "DELETE FROM device_credential WHERE device_id='$d'" | Out-Null
          Psql "DELETE FROM device WHERE id='$d'" | Out-Null
          Write-Output "removed stale probe device $d"
        }
      }
      $devUrl = if ($DeviceServer) { $DeviceServer.TrimEnd('/') } else { "https://127.0.0.1:$Port" }
      if (-not $DeviceServer) {
        & $adb -s $Serial reverse tcp:$Port tcp:$Port | Out-Null
      } else {
        Write-Output ("device reaches the API over the LAN at " + $devUrl)
      }
      & $adb -s $Serial shell svc power stayon true | Out-Null
      $tok2 = (& curl.exe -k -s -b $cookie -X POST "$base/v1/enrollment-tokens" -H 'Content-Type: application/json' -d "{`"group_id`":`"$group`",`"ttl_seconds`":3600,`"max_uses`":1}") | ConvertFrom-Json
      Check 'device enrollment token issued' ($null -ne $tok2.token -and $tok2.token.Length -ge 32) True
      if (-not $tok2.token) { throw 'the device enrollment token was not issued; aborting before provisioning' }
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET | Out-Null
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_PROVISION --es server $devUrl --es token $tok2.token --es server_spki_pins $pinCA | Out-Null
      for ($i=0; $i -lt 45; $i++) { Start-Sleep -Seconds 2; $deviceId=(Psql "SELECT id::text FROM device WHERE enrolled_via_token_id='$($tok2.id)' LIMIT 1").Trim(); if ($deviceId) { break } }
      Check 'device enrolled over pinned TLS' ($null -ne $deviceId -and $deviceId.Length -eq 36) True
      if ($deviceId) {
        Check 'device credential is mtls-cert' (Psql "SELECT count(*) FROM device_credential WHERE device_id='$deviceId' AND kind='mtls-cert' AND revoked_at IS NULL") '1'
        if (Test-Path $attestationRoots) {
          # The agent asked for a nonce, generated the key with it, and sent the chain; the
          # server verified it against the Google roots before issuing the certificate.
          $att = (Psql "SELECT COALESCE(attestation->>'security_level','none') || '|' || COALESCE(attestation->>'verified_boot_state','none') FROM device_credential WHERE device_id='$deviceId' AND kind='mtls-cert' AND revoked_at IS NULL").Trim()
          Check 'device key attested in secure hardware with verified boot' ($att -match '^(trusted_environment|strong_box)\|0$') True
          $level = (Psql "SELECT key_security_level FROM device_credential WHERE device_id='$deviceId' AND kind='mtls-cert' AND revoked_at IS NULL").Trim()
          Check 'verified attestation level recorded' ($level -match '^(trusted_environment|strong_box)$') True
        }
        $seen = ''
        # 'landed' means last_seen_at advanced PAST enrolled_at: EnrollDevice stamps
        # last_seen_at itself, so equality would only prove the enroll, not a heartbeat.
        for ($i=0; $i -lt 45; $i++) { Start-Sleep -Seconds 2; $seen=(Psql "SELECT CASE WHEN last_seen_at IS NULL THEN 'null' WHEN last_seen_at = enrolled_at THEN 'stale' ELSE 'landed' END FROM device WHERE id='$deviceId'").Trim(); if ($seen -eq 'landed') { break }; & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null }
        Check 'device heartbeat over mTLS' $seen 'landed'
        # Application inventory (roadmap Fase 1): the first successful sync reports the
        # installed packages as a snapshot.
        $appsReported = (Psql "SELECT count(*) FROM device_app WHERE device_id='$deviceId'").Trim()
        Write-Output ("apps reported: " + $appsReported)
        Check 'application inventory reported' ([int]$appsReported -gt 0) True
        Check 'inventory rows are unique per package' (Psql "SELECT count(*) - count(DISTINCT package_name) FROM device_app WHERE device_id='$deviceId'") '0'
        # Shift custody (ADR 0009): a login opens the session, the device detail exposes the
        # holder, a logout closes it, and an unknown employee is refused with an alert.
        # The probe group is created dedicated, but named custody is REFUSED on non-shared
        # devices (shift.not_shared_mode gate) — that refusal made this phase red ever since
        # the gate landed. Flip the group to shared_login for exactly this phase so the gate
        # is exercised the way a shared scanner fleet is configured, then restore dedicated.
        Psql "UPDATE device_group SET device_mode='shared_login' WHERE id='$group'" | Out-Null
        $employee = "EMP-$sfx"
        Psql "INSERT INTO operator(id,tenant_id,site_id,employee_id,name) VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000011','00000000-0000-0000-0000-000000000021','$employee','Shift Operator')" | Out-Null
        & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SHIFT_LOGIN --es employee $employee | Out-Null
        # A queued sync pass waits behind an active long-poll (max 3 min), so the shift
        # window is generous on purpose.
        $holder = ''
        for ($i=0; $i -lt 110; $i++) { Start-Sleep -Seconds 2; $holder=(Psql "SELECT COALESCE(o.employee_id,'') FROM shift_session s JOIN operator o ON o.id=s.operator_id WHERE s.device_id='$deviceId' AND s.ended_at IS NULL").Trim(); if ($holder) { break } }
        Check 'shift login opened a custody session' $holder $employee
        $detail = (& curl.exe -k -s -b $cookie "$base/v1/devices/$deviceId") | ConvertFrom-Json
        Check 'device detail exposes the current holder' $detail.current_shift.employee_id $employee
        & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SHIFT_LOGOUT | Out-Null
        $open = '1'
        for ($i=0; $i -lt 110; $i++) { Start-Sleep -Seconds 2; $open=(Psql "SELECT count(*) FROM shift_session WHERE device_id='$deviceId' AND ended_at IS NULL").Trim(); if ($open -eq '0') { break } }
        Check 'shift logout closed the session' $open '0'
        & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SHIFT_LOGIN --es employee "NO-SUCH-$sfx" | Out-Null
        $alert = '0'
        for ($i=0; $i -lt 110; $i++) { Start-Sleep -Seconds 2; $alert=(Psql "SELECT count(*) FROM alert WHERE device_id='$deviceId' AND type='operator.unknown'").Trim(); if ($alert -eq '1') { break } }
        Check 'unknown operator refused with an alert' $alert '1'
        Psql "UPDATE device_group SET device_mode='dedicated' WHERE id='$group'" | Out-Null
        if ($deviceId) {
          # Doorbell (ADR 0031): a command dispatched while the device holds its long-poll is
          # picked up within seconds, and the applied policy lands as an idempotent event.
          $disp0 = (Psql "SELECT count(*) FROM device_event WHERE device_id='$deviceId' AND kind='policy_applied'").Trim()
          $t0 = Get-Date
          $cmdBody = "{`"type`":`"message`",`"text`":`"doorbell probe $sfx`"}"
          $cmdRaw = (& curl.exe -k -s -b $cookie -X POST "$base/v1/devices/$deviceId/commands" -H 'Content-Type: application/json' -H "Idempotency-Key: $sfx-doorbell" -d $cmdBody)
          $cmdJson = $cmdRaw | ConvertFrom-Json
          $cmdId = $cmdJson.id
          if ($null -eq $cmdId) { Write-Output ("dispatch response: " + $cmdRaw) }
          Check 'command dispatched for the doorbell test' ($null -ne $cmdId -and $cmdId.Length -eq 36) True
          $status = ''
          for ($i=0; $i -lt 60; $i++) { Start-Sleep -Seconds 2; $status=(Psql "SELECT status FROM command WHERE id='$cmdId'").Trim(); if ($status -eq 'succeeded') { break } }
          $elapsed = [int]((Get-Date) - $t0).TotalSeconds
          Write-Output ("doorbell latency: {0}s" -f $elapsed)
          Check 'doorbell picked the command up within a minute' ($status -eq 'succeeded' -and $elapsed -lt 60) True
          $disp1 = (Psql "SELECT count(*) FROM device_event WHERE device_id='$deviceId' AND kind='policy_applied'").Trim()
          # ADR 0048: the agent re-applies the current version on EVERY sync pass (re-assert
          # against OEM quirks), and each apply appends an honest policy_applied event. The
          # old exactly-once contract died with it; what must hold is "the apply was
          # reported", i.e. at least the first event, still deduplicated per event id.
          Check 'policy_applied event reported (re-assert appends per pass)' ([int]$disp1 -ge 1) True
          # The FIRST outbox event carries sequence 0; the watermark must start at -1 or it
          # is refused as out_of_order forever (off-by-one fixed 2026-11-04).
          $enrolledEv = (Psql "SELECT count(*) FROM device_event WHERE device_id='$deviceId' AND kind='agent_lifecycle' AND payload->>'event'='enrolled'").Trim()
          Check 'enrolled event stored (sequence 0 accepted)' $enrolledEv '1'
          # Kiosk single-app hold (ADR 0041 + agent-v1 kiosk UX): a single-package allowlist
          # pins the user into that app; clearing it releases the hold again.
          $pkg = (& $adb -s $Serial shell pm list packages 2>$null | Select-String 'id.cendoryx.agent' | ForEach-Object { ($_ -replace 'package:', '').Trim() } | Select-Object -First 1)
          if ($pkg) {
            Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000011','$policy',2,'published','{`"kiosk`":{`"allowlist`":[`"$pkg`"]}}'::jsonb,now())" | Out-Null
            $applied = ''
            for ($i=0; $i -lt 30; $i++) { Start-Sleep -Seconds 2; & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null; $applied=(Psql "SELECT COALESCE(applied_policy_version::text,'') FROM device WHERE id='$deviceId'").Trim(); if ($applied -eq '2') { break } }
            Check 'kiosk policy v2 applied' $applied '2'
            # The kiosk app pins itself when it is in front (Android drops background
            # activity launches), so bring it to the foreground like an operator would.
            & $adb -s $Serial shell am start -n id.cendoryx.agent/.ui.StatusActivity 2>$null | Out-Null
            # Device-side grep keeps the answer to one line: a full dumpsys over a busy USB
            # link can time out and return nothing. Poll: the launch takes a moment.
            $lockState = ''
            for ($i=0; $i -lt 15; $i++) {
              Start-Sleep -Seconds 1
              $lockState = (& $adb -s $Serial shell "dumpsys activity activities | grep -o 'mLockTaskModeState=[A-Z]*'" 2>$null)
              if ("$lockState" -match 'LOCKED') { break }
            }
            Write-Output ("locktask state: " + $lockState)
            Check 'kiosk single-app hold engaged' ("$lockState" -match 'LOCKED') True
            Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000011','$policy',3,'published','{`"kiosk`":{`"allowlist`":[]}}'::jsonb,now())" | Out-Null
            $applied3 = ''
            for ($i=0; $i -lt 30; $i++) { Start-Sleep -Seconds 2; & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null; $applied3=(Psql "SELECT COALESCE(applied_policy_version::text,'') FROM device WHERE id='$deviceId'").Trim(); if ($applied3 -eq '3') { break } }
            Check 'kiosk cleared (v3 applied)' $applied3 '3'
            $lock3 = ''
            for ($i=0; $i -lt 15; $i++) {
              Start-Sleep -Seconds 1
              $lock3 = (& $adb -s $Serial shell "dumpsys activity activities | grep -o 'mLockTaskModeState=[A-Z]*'" 2>$null)
              if ("$lock3" -match 'NONE') { break }
            }
            Check 'kiosk cleared releases the hold' ("$lock3" -match 'NONE') True
          } else {
            Check 'kiosk single-app hold engaged' 'agent package not found' True
          }

          # The rekey broadcast below targets a quiesced agent: the wake above ended the pass.
          & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
          Start-Sleep -Seconds 2
          # Rekey on demand (ADR 0032 §3): a fresh Keystore key presents a new certificate,
          # the previous one stops working, and exactly one live credential remains.
          $pubBefore = (Psql "SELECT COALESCE(encode(public_key_sha256,'hex'),'') FROM device_credential WHERE device_id='$deviceId' AND kind='mtls-cert' AND revoked_at IS NULL").Trim()
          $seenBefore = (Psql "SELECT COALESCE(last_seen_at::text,'') FROM device WHERE id='$deviceId'").Trim()
          & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_FORCE_RENEW | Out-Null
          $pubAfter = $pubBefore
          for ($i=0; $i -lt 30; $i++) { Start-Sleep -Seconds 2; $pubAfter = (Psql "SELECT COALESCE(encode(public_key_sha256,'hex'),'') FROM device_credential WHERE device_id='$deviceId' AND kind='mtls-cert' AND revoked_at IS NULL").Trim(); if ($pubAfter -and $pubAfter -ne $pubBefore) { break } }
          Check 'device rekeyed (public key changed)' ($pubAfter.Length -eq 64 -and $pubAfter -ne $pubBefore) True
          Check 'rekey retired the previous key material' (Psql "SELECT count(*) FROM device_credential WHERE device_id='$deviceId' AND kind='mtls-cert' AND revoked_at IS NOT NULL") '1'
          Check 'exactly one live credential after rekey' (Psql "SELECT count(*) FROM device_credential WHERE device_id='$deviceId' AND revoked_at IS NULL") '1'
          # The renewed key is attested like the enrolled one (ADR 0032 §2/§3): the server
          # issued a device nonce, the spare key carried it as the challenge, and the
          # verified facts land on the new credential.
          $att2 = (Psql "SELECT COALESCE(attestation->>'security_level','none') FROM device_credential WHERE device_id='$deviceId' AND kind='mtls-cert' AND revoked_at IS NULL").Trim()
          Check 'renewed key is attested' ($att2 -match '^(trusted_environment|strong_box)$') True
          $nonceUsed = (Psql "SELECT count(*) FROM device_nonce WHERE device_id='$deviceId' AND used_at IS NOT NULL").Trim()
          Check 'renewal nonce consumed' ($nonceUsed -ge '1') True
          & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
          $seenAfter = $seenBefore
          for ($i=0; $i -lt 20; $i++) { Start-Sleep -Seconds 2; $seenAfter = (Psql "SELECT COALESCE(last_seen_at::text,'') FROM device WHERE id='$deviceId'").Trim(); if ($seenAfter -ne $seenBefore) { break } }
          Check 'device heartbeats over mTLS after rekey' ($seenAfter -ne $seenBefore) True
          # Diagnosis dump: every credential row of this device, so a failed rekey check
          # shows exactly what the server issued and revoked, and when.
          Write-Output ("credential rows: " + (Psql "SELECT string_agg(kind || ':' || COALESCE(encode(public_key_sha256,'hex'),'') || '@' || to_char(created_at,'HH24:MI:SS') || (CASE WHEN revoked_at IS NULL THEN ':live' ELSE ':rev@' || to_char(revoked_at,'HH24:MI:SS') END), ' ') FROM device_credential WHERE device_id='$deviceId'"))
          & $adb -s $Serial logcat -d -t 500 > (Join-Path $env:TEMP "cdx-mtls-device-$Port.log")
        }
        Psql "UPDATE device_credential SET revoked_at = now() WHERE device_id='$deviceId' AND kind='mtls-cert'" | Out-Null
        # With the doorbell holding, the queued sync can start only after the hold ends
        # (at most three minutes later) — the accepted latency of a best-effort doorbell.
        $outcome = ''
        for ($i=0; $i -lt 120; $i++) {
          Start-Sleep -Seconds 2
          & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
          $outcome = (& $adb -s $Serial logcat -d -s CendoryxSync:I 2>$null) -join ' '
          if ($outcome -match 'REENROLL_REQUIRED|NOT_ENROLLED') { break }
        }
        Check 'device notices the revoked certificate (needs re-enroll)' ($outcome -match 'REENROLL_REQUIRED|NOT_ENROLLED') 'true'
        & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET | Out-Null
      }
    }
  }
} finally {
  if ($deviceId) { Psql "DELETE FROM shift_session WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM alert WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_app WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_event WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM audit_event WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM command WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_credential WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device WHERE id='$deviceId'" | Out-Null }
  if ($tokenId) { Psql "DELETE FROM audit_event WHERE details->>'token_id'='$tokenId'" | Out-Null; Psql "DELETE FROM enrollment_token WHERE id='$tokenId'" | Out-Null }
  if ($policy) { Psql "DELETE FROM policy_version WHERE policy_id='$policy'" | Out-Null; Psql "DELETE FROM policy WHERE id='$policy'" | Out-Null }
  Psql "DELETE FROM operator WHERE employee_id='EMP-$sfx'" | Out-Null
  if ($group) {
    # The device part issues its own token; clear every token of this probe group first or
    # the group delete hits the enrollment_token FK.
    Psql "DELETE FROM audit_event WHERE details->>'token_id' IN (SELECT id::text FROM enrollment_token WHERE group_id='$group')" | Out-Null
    Psql "DELETE FROM enrollment_token WHERE group_id='$group'" | Out-Null
    Psql "DELETE FROM device_group WHERE id='$group'" | Out-Null
  }
  if ($srv -and -not $srv.HasExited) { & taskkill /F /T /PID $srv.Id 2>$null | Out-Null; Start-Sleep -Seconds 2 }
}
Write-Output ("failures: {0}" -f $script:failures); if ($script:failures -gt 0) { exit 1 } else { exit 0 }