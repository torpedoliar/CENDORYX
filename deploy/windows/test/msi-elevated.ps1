# Elevated MSI test (pilot plan Task 8). Run from an ELEVATED PowerShell on a test machine:
#
#   powershell.exe -NoProfile -ExecutionPolicy Bypass -File deploy\windows\test\msi-elevated.ps1 -Phase install
#   (complete the setup wizard, or let the agent do it), then
#   ... -Phase lifecycle        upgrade (same MSI, forced reinstall), uninstall keeps data, reinstall, backup + purge + restore
#   ... -Phase afterreboot      after restarting Windows: both services running, server ready
#   ... -Phase cleanup          uninstall with PURGE=1
#
# Every phase appends to release\msi-test.log so the results can be read without the console.
param(
    [ValidateSet('install', 'lifecycle', 'afterreboot', 'cleanup')][string]$Phase = 'install',
    [string]$Msi = (Join-Path (Split-Path (Split-Path (Split-Path $PSScriptRoot -Parent) -Parent) -Parent) 'release\cendoryx-server-0.2.0-x64.msi'),
    [string]$ProxyIp = '127.0.0.1'
)
$ErrorActionPreference = 'Stop'
$Msi = (Resolve-Path $Msi).Path   # absolute: [IO.File] does not follow the PowerShell location
$log = Join-Path (Split-Path $Msi -Parent) 'msi-test.log'
$Root = Join-Path $env:ProgramData 'Cendoryx'
$App = Join-Path $env:ProgramFiles 'Cendoryx'
$script:fails = 0
# The log can be held open for a moment by another reader (indexer, antivirus, an editor);
# retry, and never let logging stop a check.
function Say([string]$m) {
    $l = '{0} [{1}] {2}' -f (Get-Date).ToString('s'), $Phase, $m
    Write-Host $l
    for ($i = 0; $i -lt 10; $i++) {
        try { [IO.File]::AppendAllText($log, $l + "`r`n"); return } catch { Start-Sleep -Milliseconds 300 }
    }
    Write-Host "(could not write $log)"
}
function Check([string]$label, $actual, $expected) {
    if ("$actual" -eq "$expected") { Say ('ok   {0} = {1}' -f $label, $actual) } else { Say ('FAIL {0} = {1} (want {2})' -f $label, $actual, $expected); $script:fails++ }
}
# The ports are whatever the installation was given: read them from its own files.
function DashPort { $m = Select-String -Path (Join-Path $Root 'cendoryx.conf') -Pattern '^CENDORYX_LISTEN_ADDR=.*:(\d+)' -ErrorAction SilentlyContinue; if ($m) { $m.Matches[0].Groups[1].Value } else { '8080' } }
function PgPort { $m = Select-String -Path (Join-Path $Root 'pgdata\postgresql.conf') -Pattern '^\s*port\s*=\s*(\d+)' -ErrorAction SilentlyContinue | Select-Object -Last 1; if ($m) { $m.Matches[0].Groups[1].Value } else { '54329' } }
function Ready { try { (Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 "http://127.0.0.1:$(DashPort)/readyz").StatusCode } catch { 0 } }
function SetupState { try { (Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 "http://127.0.0.1:$(DashPort)/v1/setup").Content.Trim() } catch { 'error' } }
function Svc([string]$n) { $s = Get-Service $n -ErrorAction SilentlyContinue; if ($s) { "$($s.Status)/$($s.StartType)" } else { 'missing' } }
function Msiexec([string[]]$a, [string]$name) {
    $l = Join-Path (Split-Path $Msi -Parent) "msiexec-$name.log"
    $p = Start-Process msiexec.exe -ArgumentList ($a + @('/qn', '/l*v', "`"$l`"")) -Wait -PassThru
    return $p.ExitCode
}
function Facts {
    $pw = (Get-Content -Raw (Join-Path $Root 'pgsuper.pw')).Trim()
    $env:PGPASSWORD = $pw
    $admins = & (Join-Path $App 'pgsql\bin\psql.exe') -h 127.0.0.1 -p (PgPort) -U postgres -d cendoryx -tAc 'SELECT count(*) FROM admin_user' 2>$null
    Remove-Item Env:PGPASSWORD
    $ca = (Get-FileHash (Join-Path $Root 'data\pki\agent-server-ca.pem')).Hash.Substring(0, 16)
    $conf = (Get-FileHash (Join-Path $Root 'cendoryx.conf')).Hash.Substring(0, 16)
    return "$("$admins".Trim())/$ca/$conf"
}

$admin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $admin) { throw 'run this from an elevated PowerShell (Run as administrator)' }
Say "start: $((Get-CimInstance Win32_OperatingSystem).Caption) PowerShell $($PSVersionTable.PSVersion) msi=$Msi"

switch ($Phase) {
    'install' {
        Check 'msiexec install exit' (Msiexec @('/i', "`"$Msi`"", "PROXYIP=$ProxyIp") 'install') 0
        Check 'PostgreSQL service' (Svc 'CendoryxPostgreSQL') 'Running/Automatic'
        Check 'Cendoryx service' (Svc 'Cendoryx') 'Running/Automatic'
        Check 'service account' ((Get-CimInstance Win32_Service -Filter "Name='Cendoryx'").StartName) 'NT SERVICE\Cendoryx'
        Check 'server ready' (Ready) 200
        Check 'setup wizard pending' (SetupState) '{"required":true}'
        $codeSrc = Join-Path (Join-Path $Root 'data') 'setup-code.txt'
        Check 'setup code file exists' (Test-Path $codeSrc) True
        $logged = Get-Content -Raw (Join-Path $Root 'logs\setup.log')
        Check 'setup.log names the file instead of the code' ($logged -match 'SETUP REQUIRED: read the dashboard one-time code') True
        if (Test-Path $codeSrc) { $codeValue = (Get-Content -Raw $codeSrc).Trim(); Set-Content -Path (Join-Path (Split-Path $Msi -Parent) 'msi-setup-code.txt') -Value $codeValue -NoNewline; Say "SETUP CODE: $codeValue" }
        $rules = Get-NetFirewallRule -DisplayName 'Cendoryx dashboard', 'Cendoryx devices' -ErrorAction SilentlyContinue
        Check 'two firewall rules' (@($rules).Count) 2
        Check 'firewall limited to the proxy' ((@($rules | Get-NetFirewallAddressFilter | ForEach-Object { $_.RemoteAddress }) | Sort-Object -Unique) -join ',') $ProxyIp
        Check 'retention task' ([bool](Get-ScheduledTask -TaskName 'Cendoryx custody retention' -ErrorAction SilentlyContinue)) True
        $acl = (Get-Acl (Join-Path $Root 'cendoryx.conf')).Access | ForEach-Object { $_.IdentityReference.Value } | Sort-Object -Unique
        Check 'bootstrap readable only by SYSTEM, Administrators, the service' (($acl | Where-Object { $_ -notin @('NT AUTHORITY\SYSTEM', 'BUILTIN\Administrators', 'NT SERVICE\Cendoryx') }).Count) 0
        Check 'Users cannot read pgsuper.pw' ([bool]((Get-Acl (Join-Path $Root 'pgsuper.pw')).Access | Where-Object { $_.IdentityReference.Value -like '*Users*' })) False
        Check 'postgres listens on loopback only' ((Get-NetTCPConnection -LocalPort (PgPort) -State Listen | ForEach-Object { $_.LocalAddress } | Sort-Object -Unique) -join ',') '127.0.0.1'
    }
    'lifecycle' {
        $before = Facts
        Say "facts (admins/ca/conf): $before"
        Check 'upgrade (reinstall) exit' (Msiexec @('/i', "`"$Msi`"", 'REINSTALL=ALL', 'REINSTALLMODE=vamus', "PROXYIP=$ProxyIp") 'reinstall') 0
        Check 'ready after reinstall' (Ready) 200
        Check 'data kept by the reinstall' (Facts) $before
        Check 'uninstall exit' (Msiexec @('/x', "`"$Msi`"") 'uninstall') 0
        Check 'service removed' (Svc 'Cendoryx') 'missing'
        Check 'data kept after uninstall' ((Test-Path (Join-Path $Root 'data\pki\agent-server-ca.pem')) -and (Test-Path (Join-Path $Root 'pgdata\PG_VERSION'))) True
        Check 'reinstall exit' (Msiexec @('/i', "`"$Msi`"", "PROXYIP=$ProxyIp") 'install2') 0
        Check 'ready after reinstall over kept data' (Ready) 200
        Check 'reinstall reuses everything' (Facts) $before
        Check 'no new setup wizard' (SetupState) '{"required":false}'
        & powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $App 'setup.ps1') -Mode backup | Out-Null
        $bk = Get-ChildItem (Join-Path $Root 'backups') -Filter 'cendoryx-manual-*.zip' | Sort-Object LastWriteTime | Select-Object -Last 1
        Check 'backup written' ([bool]$bk) True
        $keep = Join-Path $env:TEMP 'cdx-restore-test.zip'
        Copy-Item $bk.FullName $keep -Force
        Check 'purge exit' (Msiexec @('/x', "`"$Msi`"", 'PURGE=1') 'purge') 0
        Check 'purged' (Test-Path $Root) False
        Check 'install on a clean machine exit' (Msiexec @('/i', "`"$Msi`"", "PROXYIP=$ProxyIp") 'install3') 0
        & powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $App 'setup.ps1') -Mode restore -Backup $keep -ProxyIp $ProxyIp | Out-Null
        Check 'restore exit' $LASTEXITCODE 0
        Check 'ready after restore' (Ready) 200
        Check 'restore brings back the same admins, CA and bootstrap file' (Facts) $before
        Say 'now restart Windows and run -Phase afterreboot'
    }
    'afterreboot' {
        Start-Sleep -Seconds 30
        Check 'PostgreSQL service after reboot' (Svc 'CendoryxPostgreSQL') 'Running/Automatic'
        Check 'Cendoryx service after reboot' (Svc 'Cendoryx') 'Running/Automatic'
        Check 'ready after reboot' (Ready) 200
        Check 'setup stays closed' (SetupState) '{"required":false}'
    }
    'cleanup' {
        Check 'purge exit' (Msiexec @('/x', "`"$Msi`"", 'PURGE=1') 'cleanup') 0
        Check 'purged' (Test-Path $Root) False
    }
}
Say "failures: $script:fails"
exit $script:fails
