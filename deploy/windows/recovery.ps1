# Boot recovery for a Windows update a power cut interrupted (K10 finding 1). Runs as SYSTEM at
# startup from the scheduled task (no login), copied by setup.ps1 to %ProgramData%\<product>\
# recovery\ outside the files the MSI replaces; it uses only Windows (PowerShell, msiexec,
# Windows Installer COM), never the program binaries, updater.conf or the database.
#
# Contract (docs/modules/server-updater.md, docs/modules/deploy.md):
# - Acts only on a valid <StateDir>\updater-state.json (names and versions, see the updater's
#   state.go) in a trusted state folder: not a link/reparse, owned by SYSTEM/Administrators.
# - Holds Global\CendoryxUpdaterState while it works; the updater service waits on the same
#   mutex before it judges the run, so the run is not closed before the repair has settled.
# - Waits bounded for Windows Installer (Global\_MSIExecute) and for PostgreSQL; checks /readyz
#   and /v1/version from the trusted updater.conf.valid. A healthy target (to_version) is kept;
#   a healthy from_version (Windows Installer rolled the files back) is kept.
# - Neither answers: repairs at most once per run with msiexec /fa from the registered
#   product's own package under Windows\Installer (UpgradeCode, ProductCode, Version and
#   PackageCode checked; never a path from service data or the data folder). The repair record
#   <StateDir>\recovery-repair.json is written durably BEFORE msiexec starts. Ambiguous or
#   untrusted input stops and reports. The database and data are never touched.
# - Never removes updater-state.json: the updater writes the final history and closes the run.
#   When the state is gone (next boot) the repair record is removed.
[CmdletBinding()]
param(
    [string]$Root = (Join-Path $env:ProgramData 'Cendoryx'),
    [string]$StateDir = (Join-Path $env:ProgramData 'Cendoryx\updater-state'),
    [string]$Service = 'Cendoryx',
    [string]$PgService = 'CendoryxPostgreSQL',
    [string]$UpdaterService = 'CendoryxUpdater',
    [string]$UpgradeCode = '{3F1C2B8E-6A0D-4C55-9E21-7B4D0F6A9C13}',
    [int]$MsiWaitSeconds = 900,
    [int]$PgWaitSeconds = 120,
    [int]$ReadyWaitSeconds = 180,
    [int]$LockWaitSeconds = 120,
    [int]$RepairWaitSeconds = 900
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$script:InstallerRegRoot = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Installer\'
$script:InstallerDir = Join-Path $env:SystemRoot 'Installer'
$script:TestHooks = @{}  # set by check-msi.ps1: GetService, StartService, MsiRepair, Ready, Identity

function Write-RecoveryLog([string]$Root, [string]$Message) {
    try {
        $logs = Join-Path $Root 'logs'
        New-Item -ItemType Directory -Force -Path $logs | Out-Null
        Add-Content -Path (Join-Path $logs 'recovery.log') -Value ('{0} {1}' -f (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ'), $Message)
    } catch { }
}

# Trusted: a plain file or folder (not a link or junction) owned by SYSTEM or Administrators,
# the same rule the updater applies to the state folder (state_trust_windows.go).
function Get-OwnerSid([string]$Path) {
    $item = Get-Item -LiteralPath $Path -Force -ErrorAction Stop
    if ($item.Attributes -match 'ReparsePoint') { return '' }
    try { $sec = [System.IO.FileSystemAclExtensions]::GetAccessControl($item, [System.Security.AccessControl.AccessControlSections]::Owner) }
    catch { $sec = $item.GetAccessControl([System.Security.AccessControl.AccessControlSections]::Owner) }
    $owner = $sec.GetOwner([System.Security.Principal.SecurityIdentifier])
    return $owner.Value
}
function Test-TrustedPath([string]$Path) {
    try {
        if (-not (Test-Path -LiteralPath $Path)) { return $false }
        $sid = Get-OwnerSid $Path
        if ($sid -eq 'S-1-5-18' -or $sid -eq 'S-1-5-32-544') { return $true }
        return ($script:TestHooks.ContainsKey('TrustedOwner') -and $sid -eq [string]$script:TestHooks.TrustedOwner)
    } catch { return $false }
}
function Get-PackedGuid([string]$Guid) {
    $h = ($Guid -replace '[{}\-]', '').ToUpperInvariant()
    $a = -join ($h.Substring(0, 8).ToCharArray()[7..0])
    $b = -join ($h.Substring(8, 4).ToCharArray()[3..0])
    $c = -join ($h.Substring(12, 4).ToCharArray()[3..0])
    $t = ''
    for ($i = 16; $i -lt 32; $i += 2) { $t += [string]$h[$i + 1] + [string]$h[$i] }
    return $a + $b + $c + $t
}

# Get-ValidUpdaterConf reads the trusted copy of updater.conf the updater keeps beside its state
# (updater.conf.valid). Returns READY_URL, VERSION_URL and TARGET_SERVICE, only for loopback
# URLs; throws a reason when missing, untrusted or unreadable.
function Get-ValidUpdaterConf([string]$StateDir) {
    $path = Join-Path $StateDir 'updater.conf.valid'
    if (-not (Test-Path -LiteralPath $path)) { throw "no updater.conf.valid in $StateDir" }
    if (-not (Test-TrustedPath $path)) { throw "updater.conf.valid in $StateDir is not trusted" }
    $raw = [IO.File]::ReadAllText($path)
    if (-not $raw.Trim() -or $raw.Contains([char]0)) { throw 'updater.conf.valid is empty or zero-filled' }
    $vals = @{}
    foreach ($line in ($raw -split "`r?`n")) {
        $t = $line.Trim()
        if (-not $t -or $t.StartsWith('#')) { continue }
        $i = $t.IndexOf('=')
        if ($i -lt 1 -or -not $t.StartsWith('CENDORYX_')) { throw 'updater.conf.valid is not a Cendoryx config' }
        $vals[$t.Substring(0, $i).Trim()] = $t.Substring($i + 1).Trim()
    }
    foreach ($k in 'CENDORYX_UPDATER_READY_URL', 'CENDORYX_UPDATER_VERSION_URL') {
        $u = [string]$vals[$k]
        if ($u -notmatch '^http://127\.0\.0\.1:\d+/[A-Za-z0-9/_.-]+$') { throw "updater.conf.valid has no loopback $k" }
    }
    return [pscustomobject]@{
        ReadyUrl       = [string]$vals['CENDORYX_UPDATER_READY_URL']
        VersionUrl     = [string]$vals['CENDORYX_UPDATER_VERSION_URL']
        TargetService  = [string]$vals['CENDORYX_UPDATER_TARGET_SERVICE']
    }
}

# Get-ReadyVersion returns the version the server answers on $ReadyUrl/$VersionUrl, or '' when it
# is not ready. Only the two loopback URLs from the trusted config are called.
function Get-ReadyVersion([string]$ReadyUrl, [string]$VersionUrl) {
    if ($script:TestHooks.ContainsKey('Ready')) { return (& $script:TestHooks.Ready $ReadyUrl $VersionUrl) }
    try {
        $r = Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 $ReadyUrl
        if ($r.StatusCode -ne 200) { return '' }
        $v = Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 $VersionUrl
        if ($v.StatusCode -ne 200) { return '' }
        return (([string](($v.Content | ConvertFrom-Json).version)).Trim() -replace '^v')
    } catch { return '' }
}

function Test-MsiIdle {
    if ($script:TestHooks.ContainsKey('MsiIdle')) { return [bool](& $script:TestHooks.MsiIdle) }
    # Same probe as the updater's msiInProgress: the mutex can be opened => an installation
    # is running; access denied also means it is held (by another account); not existing
    # means no installation is running.
    try {
        $m = [System.Threading.Mutex]::OpenExisting('Global\_MSIExecute')
        $m.Dispose()
        return $false
    } catch {
        $e = $_.Exception
        while ($e.InnerException) { $e = $e.InnerException }
        if ($e -is [System.Threading.WaitHandleCannotBeOpenedException]) { return $true }
        return $false
    }
}
function Wait-MsiIdle([int]$Seconds) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    while ((Get-Date) -lt $deadline) {
        if (Test-MsiIdle) { return $true }
        Start-Sleep -Seconds 1
    }
    return (Test-MsiIdle)
}

# Wait-Postgres waits bounded for the cluster service; starts it when a cut left it stopped.
function Get-SvcStatus([string]$Name) {
    if ($script:TestHooks.ContainsKey('GetService')) { return [string](& $script:TestHooks.GetService $Name) }
    try { return [string](Get-Service -Name $Name -ErrorAction Stop).Status } catch { return '' }
}
function Start-Svc([string]$Name) {
    if ($script:TestHooks.ContainsKey('StartService')) { & $script:TestHooks.StartService $Name; return }
    try { Start-Service -Name $Name -ErrorAction Stop } catch { }
}
function Wait-Postgres([string]$PgService, [int]$Seconds) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    $tried = $false
    while ((Get-Date) -lt $deadline) {
        if ((Get-SvcStatus $PgService) -eq 'Running') { return $true }
        if (-not $tried) {
            $tried = $true
            Start-Svc $PgService
        }
        Start-Sleep -Seconds 1
    }
    return ((Get-SvcStatus $PgService) -eq 'Running')
}

function Get-RegisteredProduct([string]$UpgradeCode) {
    $base = $script:InstallerRegRoot
    $ucKey = $base + 'UpgradeCodes\' + (Get-PackedGuid $UpgradeCode)
    if (-not (Test-Path -LiteralPath $ucKey)) { return @() }
    $out = @()
    foreach ($id in @((Get-Item -LiteralPath $ucKey).Property)) {
        $ip = Get-ItemProperty -LiteralPath ($base + 'UserData\S-1-5-18\Products\' + $id + '\InstallProperties') -ErrorAction SilentlyContinue
        if (-not $ip) { continue }
        $out += [pscustomobject]@{
            BundleId       = $id
            LocalPackage   = [string]$ip.LocalPackage
            DisplayVersion = [string]$ip.DisplayVersion
            PackageCode    = [string](Get-ItemProperty -LiteralPath ($base + 'Classes\Installer\Products\' + $id) -ErrorAction SilentlyContinue).PackageCode
        }
    }
    return $out
}

# Test-MsiIdentity checks a cached package with Windows Installer itself: it must be this
# product (UpgradeCode), the registered ProductCode and Version, and the registered revision
# (PackageCode). Something that does not match is not a package of this product.
function Test-MsiIdentity([string]$MsiPath, [string]$UpgradeCode, [string]$BundleId, [string]$DisplayVersion, [string]$PackageCode) {
    if ($script:TestHooks.ContainsKey('Identity')) { return (& $script:TestHooks.Identity $MsiPath $UpgradeCode $BundleId $DisplayVersion $PackageCode) }
    $inst = New-Object -ComObject WindowsInstaller.Installer
    $db = $inst.OpenDatabase($MsiPath, 0)
    try {
        $props = @{}
        foreach ($name in 'ProductCode', 'UpgradeCode', 'ProductVersion') {
            $view = $db.OpenView("SELECT Value FROM Property WHERE Property='" + $name + "'")
            try {
                # Windows Installer COM methods return nothing; void them so the only output of
                # this function is the single true/false result (an extra $null made the old
                # -not test read an array as true).
                [void]$view.Execute(); $rec = $view.Fetch(); if ($rec) { $props[$name] = [string]$rec.StringData(1) }
            } finally { [void]$view.Close() }
        }
        $si = $inst.SummaryInformation($MsiPath, 0)
        $rev = ([string]$si.Property(9)).Trim('{}').ToUpperInvariant()
        if ($si) { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($si) }
    } finally {
        if ($db) { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($db) }
    }
    if (-not $props['ProductCode'] -or -not $props['UpgradeCode'] -or -not $props['ProductVersion'] -or -not $rev) { return $false }
    if (($props['UpgradeCode'] -replace '[{}]', '').ToUpperInvariant() -ne ($UpgradeCode -replace '[{}]', '').ToUpperInvariant()) { return $false }
    if ((Get-PackedGuid $props['ProductCode']) -ne $BundleId) { return $false }
    if ($props['ProductVersion'] -ne $DisplayVersion) { return $false }
    if ($PackageCode -and ((Get-PackedGuid ('{' + $rev + '}')) -ne $PackageCode.ToUpperInvariant())) { return $false }
    return $true
}

# Find-CachedCopy looks for the product's package among the other Windows Installer cached
# copies when the registered LocalPackage cannot be read or fails its identity check (a power
# cut during RunSetup left the registered file zero-filled, and no PackageCode is registered).
# Only plain files directly under %SystemRoot%\Installer owned by SYSTEM/Administrators that
# pass the same identity check count; exactly one must match. None or several throws.
function Find-CachedCopy([string]$UpgradeCode, $Product) {
    $winInstaller = [IO.Path]::GetFullPath($script:InstallerDir).TrimEnd('\')
    # Not $matches: that is PowerShell's automatic regex variable and -match below would
    # replace it with a hash table.
    $found = @()
    foreach ($f in @(Get-ChildItem -LiteralPath $winInstaller -Filter '*.msi' -File -Force -ErrorAction SilentlyContinue)) {
        if ($f.Attributes -match 'ReparsePoint') { continue }
        if (-not (Test-TrustedPath $f.FullName)) { continue }
        $ident = $null
        try { $ident = @(Test-MsiIdentity $f.FullName $UpgradeCode $Product.BundleId $Product.DisplayVersion $Product.PackageCode) } catch { continue }
        if ($ident.Count -eq 1 -and ($ident[0] -is [bool]) -and $ident[0]) { $found += $f.FullName }
    }
    if ($found.Count -eq 1) { return $found[0] }
    if ($found.Count -eq 0) { throw ("no other cached package under {0} matches the registered product {1} {2}; nothing repaired" -f $winInstaller, $Product.DisplayVersion, $Product.BundleId) }
    throw ("more than one cached package under {0} matches the registered product {1} {2} ({3}); ambiguous, nothing repaired" -f $winInstaller, $Product.DisplayVersion, $Product.BundleId, ($found -join ', '))
}

# Find-TrustedPackage picks the Windows Installer cached package of the registered product to
# repair: registered under this UpgradeCode, under %SystemRoot%\Installer, not a link, owned by
# SYSTEM/Administrators, identity checked against the registry and the MSI itself. Versions are
# the registered DisplayVersion strings to accept (target first, then source). When the
# registered file is unreadable or fails the identity check, a single valid cached copy with
# the same product identity (Find-CachedCopy) is used instead. Ambiguous input throws; the
# caller stops and reports.
function Find-TrustedPackage([string]$UpgradeCode, [string[]]$WantedVersions) {
    $reg = @(Get-RegisteredProduct $UpgradeCode)
    if ($reg.Count -eq 0) { throw "no registered product for UpgradeCode $UpgradeCode" }
    $want = @($WantedVersions | Where-Object { $_ } | Select-Object -Unique)
    $cands = @($reg | Where-Object { $want -contains $_.DisplayVersion })
    if ($cands.Count -eq 0) { throw ("the registered product version {0} is not one of the update versions ({1})" -f (($reg | ForEach-Object { $_.DisplayVersion }) -join ', '), ($want -join ', ')) }
    if ($cands.Count -gt 1) { throw ("more than one registered product matches the update versions ({0}); ambiguous" -f (($cands | ForEach-Object { $_.BundleId + '=' + $_.DisplayVersion }) -join ', ')) }
    $c = $cands[0]
    $winInstaller = [IO.Path]::GetFullPath($script:InstallerDir)
    # The identity check must be exactly one boolean: several values (the old COM null leak),
    # no value or an error leave the package unverified. Then the single valid cached copy of
    # the same product is used; none or several stops without a repair.
    $why = ''
    if (-not $c.LocalPackage) {
        $why = 'the registered product has no LocalPackage'
    } else {
        $dir = [IO.Path]::GetDirectoryName([IO.Path]::GetFullPath($c.LocalPackage))
        if (-not [string]::Equals($dir.TrimEnd('\'), $winInstaller.TrimEnd('\'), [StringComparison]::OrdinalIgnoreCase)) {
            throw ("the registered package is not under {0}" -f $winInstaller)
        }
        if (-not (Test-TrustedPath $c.LocalPackage)) { throw ("the registered package {0} is not trusted" -f $c.LocalPackage) }
        $ident = $null
        try { $ident = @(Test-MsiIdentity $c.LocalPackage $UpgradeCode $c.BundleId $c.DisplayVersion $c.PackageCode) }
        catch { $why = ("the cached package {0} could not be checked: {1}" -f $c.LocalPackage, $_.Exception.Message) }
        if (-not $why) {
            if ($ident.Count -ne 1 -or ($ident[0] -isnot [bool])) { $why = ("the identity check of cached package {0} was ambiguous ({1} results); not trusted" -f $c.LocalPackage, $ident.Count) }
            elseif (-not $ident[0]) { $why = ("the cached package {0} does not match the registered product" -f $c.LocalPackage) }
        }
    }
    if (-not $why) { return $c }
    $copy = $null
    try { $copy = Find-CachedCopy $UpgradeCode $c } catch { throw ("{0}; {1}" -f $why, $_.Exception.Message) }
    return [pscustomobject]@{
        BundleId       = $c.BundleId
        LocalPackage   = $copy
        DisplayVersion = $c.DisplayVersion
        PackageCode    = $c.PackageCode
        Fallback       = $true
        FallbackReason = $why
    }
}

function Write-DurableFile([string]$Path, [string]$Text) {
    if (-not ('CdxDurable' -as [type])) {
        Add-Type -TypeDefinition @'
using System; using System.Runtime.InteropServices;
public static class CdxDurable {
    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern bool MoveFileEx(string from, string to, uint flags);
    // MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH
    public static bool Replace(string from, string to) { return MoveFileEx(from, to, 1 | 8); }
}
'@
    }
    $tmp = $Path + '.tmp'
    $bytes = (New-Object Text.UTF8Encoding $false).GetBytes($Text)
    $fs = [IO.File]::Open($tmp, [IO.FileMode]::Create, [IO.FileAccess]::Write, [IO.FileShare]::None)
    try { $fs.Write($bytes, 0, $bytes.Length); $fs.Flush($true) } finally { $fs.Close() }
    if ([CdxDurable]::Replace($tmp, $Path)) { return }
    if (Test-Path -LiteralPath $Path) { [IO.File]::Replace($tmp, $Path, [NullString]::Value) } else { [IO.File]::Move($tmp, $Path) }
}

function Read-RepairRecord([string]$StateDir) {
    $path = Join-Path $StateDir 'recovery-repair.json'
    if (-not (Test-Path -LiteralPath $path)) { return $null }
    if (-not (Test-TrustedPath $path)) { return [pscustomobject]@{ RunId = ''; Untrusted = $true } }
    try { $o = Get-Content -Raw -LiteralPath $path | ConvertFrom-Json } catch { return [pscustomobject]@{ RunId = ''; Untrusted = $true } }
    return [pscustomobject]@{ RunId = [string]$o.run_id; Untrusted = $false; Package = [string]$o.package }
}

# Invoke-MsiRepair runs msiexec /fa over the package and waits bounded. A dead msiexec child
# (access violation while the files are half-copied) is not a completed repair: report it so
# the caller stops instead of starting broken services. 3010 = reboot required is success.
function Invoke-MsiRepair([string]$MsiPath, [string]$LogPath, [int]$Seconds) {
    if ($script:TestHooks.ContainsKey('MsiRepair')) { return [int](& $script:TestHooks.MsiRepair $MsiPath $LogPath) }
    $args = '/fa "{0}" /qn /norestart /l*v "{1}"' -f $MsiPath, $LogPath
    $p = Start-Process -FilePath (Join-Path $env:SystemRoot 'System32\msiexec.exe') -ArgumentList $args -PassThru
    if (-not $p.WaitForExit($Seconds * 1000)) {
        try { $p.Kill() } catch { }
        return -1
    }
    return $p.ExitCode
}

function Invoke-Recovery {
    param(
        [string]$Root, [string]$StateDir, [string]$Service, [string]$PgService, [string]$UpdaterService, [string]$UpgradeCode,
        [int]$MsiWaitSeconds = 900, [int]$PgWaitSeconds = 120, [int]$ReadyWaitSeconds = 180, [int]$LockWaitSeconds = 120, [int]$RepairWaitSeconds = 900
    )
    # Done logs the verdict and, for a version it saw healthy (ok / rolled_back), leaves the
    # verdict file the updater reads for this run (<StateDir>\recovery.json: run_id, verdict,
    # version). The updater still judges the run itself; the file only bounds its wait.
    function Done([string]$Verdict, [string]$Detail, [string]$Version = '') {
        Write-RecoveryLog $Root ("{0}: {1}" -f $Verdict, $Detail)
        if (($Verdict -eq 'ok' -or $Verdict -eq 'rolled_back') -and $runId -and $Version) {
            try {
                $tmp = Join-Path $StateDir 'recovery.json.tmp'
                [IO.File]::WriteAllText($tmp, (([ordered]@{ run_id = $runId; verdict = $Verdict; version = $Version; at = (Get-Date).ToUniversalTime().ToString('o') } | ConvertTo-Json)), (New-Object Text.UTF8Encoding $false))
                $dst = Join-Path $StateDir 'recovery.json'
                if (Test-Path -LiteralPath $dst) { [IO.File]::Replace($tmp, $dst, [NullString]::Value) } else { [IO.File]::Move($tmp, $dst) }
            } catch { }
        }
        return $Verdict
    }
    $stateFile = Join-Path $StateDir 'updater-state.json'
    if (-not (Test-Path -LiteralPath $StateDir)) { return (Done 'idle' 'no state folder: nothing to recover') }
    if (-not (Test-TrustedPath $StateDir)) { return (Done 'help' "state folder $StateDir is not trusted; nothing done") }
    if (-not (Test-Path -LiteralPath $stateFile)) {
        # The run finished (the updater closed it and removed the state): drop the repair record.
        $old = Read-RepairRecord $StateDir
        if ($old -and -not $old.Untrusted) { Remove-Item -LiteralPath (Join-Path $StateDir 'recovery-repair.json') -Force -ErrorAction SilentlyContinue }
        return (Done 'idle' 'no update state: nothing to recover')
    }
    if (-not (Test-TrustedPath $stateFile)) { return (Done 'help' "state file $stateFile is not trusted; nothing done") }
    $st = $null
    try { $st = Get-Content -Raw -LiteralPath $stateFile | ConvertFrom-Json } catch { $st = $null }
    if (-not $st -or -not $st.run_id -or -not $st.phase) { return (Done 'help' "state file $stateFile is not a valid update state; nothing done") }
    $runId = [string]$st.run_id
    $from = ([string]$st.from_version) -replace '^v'
    $to = ([string]$st.to_version) -replace '^v'
    if (-not $from -and -not $to) { return (Done 'help' "state of run $runId names no version; nothing done") }

    $mutex = New-Object System.Threading.Mutex($false, 'Global\CendoryxUpdaterState')
    $locked = $false
    try { $locked = $mutex.WaitOne([Math]::Max(1, $LockWaitSeconds) * 1000) } catch [System.Threading.AbandonedMutexException] { $locked = $true }
    if (-not $locked) { $mutex.Dispose(); return (Done 'help' "another recovery still holds the update state for run $runId; left for the next boot") }
    try {
        # The state may have been closed while this task waited for the lock.
        if (-not (Test-Path -LiteralPath $stateFile)) { return (Done 'idle' 'the update state is gone: nothing to recover') }
        if (-not (Wait-MsiIdle $MsiWaitSeconds)) { return (Done 'help' "Windows Installer still active after $MsiWaitSeconds s for run $runId; left for the next boot") }
        # PostgreSQL not up after the bound is a broken install (files half-copied), not a reason
        # to stop: the repair below restores the files and the service is started again after it.
        if (-not (Wait-Postgres $PgService $PgWaitSeconds)) {
            Write-RecoveryLog $Root ("run {0}: PostgreSQL service {1} is not running after {2} s; checking the installed version" -f $runId, $PgService, $PgWaitSeconds)
        }
        $conf = $null
        try { $conf = Get-ValidUpdaterConf $StateDir } catch { return (Done 'help' ("run {0}: {1}; nothing done" -f $runId, $_.Exception.Message)) }
        $targetSvc = $Service
        if ($conf.TargetService) { $targetSvc = $conf.TargetService }

        $live = Get-ReadyVersion $conf.ReadyUrl $conf.VersionUrl
        # Before InstallFiles (phase verify/backup) nothing was replaced: give the previous
        # version its normal startup time at boot, then leave the run to the updater without a
        # repair when it answers. A repair here would only happen if it does not come up.
        if ($st.phase -in @('verify', 'backup')) {
            $deadline = (Get-Date).AddSeconds($ReadyWaitSeconds)
            while (-not $live -and (Get-Date) -lt $deadline) {
                Start-Sleep -Seconds 1
                $live = Get-ReadyVersion $conf.ReadyUrl $conf.VersionUrl
            }
            if ($live -and $from -and $live -eq $from) {
                return (Done 'help' "run ${runId}: the previous version $live answers before install (phase $($st.phase)); nothing repaired")
            }
        }
        if ($live -and $to -and $live -eq $to) { return (Done 'ok' "run ${runId}: the new version $live is healthy; kept" $live) }
        if ($live -and $from -and $live -eq $from) { return (Done 'rolled_back' "run ${runId}: the previous version $live is healthy; kept" $live) }
        if ($live) { return (Done 'help' ("run {0}: version {1} answers but is neither {2} nor {3}; nothing repaired" -f $runId, $live, $from, $to)) }

        $rec = Read-RepairRecord $StateDir
        if ($rec -and $rec.Untrusted) { return (Done 'help' "run ${runId}: the repair record is not trusted; nothing done") }
        if ($rec -and $rec.RunId -eq $runId) { return (Done 'help' "run ${runId}: already repaired once from $($rec.Package); not repaired again") }

        $toBase = ($to -replace '-.*$', '')
        $fromBase = ($from -replace '-.*$', '')
        $pkg = $null
        try { $pkg = Find-TrustedPackage $UpgradeCode @($toBase, $fromBase) } catch { return (Done 'help' ("run {0}: {1}; nothing repaired" -f $runId, $_.Exception.Message)) }

        # Recorded durably before the repair: a cut during the repair must not lead to a second
        # /fa on the next boot.
        $repairLog = Join-Path (Join-Path $Root 'logs') ("recovery-msi-{0}.log" -f $runId)
        New-Item -ItemType Directory -Force -Path (Split-Path -Parent $repairLog) | Out-Null
        Write-DurableFile (Join-Path $StateDir 'recovery-repair.json') (([ordered]@{ run_id = $runId; package = $pkg.LocalPackage; revision = $pkg.PackageCode; version = $pkg.DisplayVersion; at = (Get-Date).ToUniversalTime().ToString('o') } | ConvertTo-Json))
        if ($pkg.Fallback) { Write-RecoveryLog $Root ("run {0}: fallback: {1}; using the one valid cached copy {2}" -f $runId, $pkg.FallbackReason, $pkg.LocalPackage) }
        Write-RecoveryLog $Root ("run {0}: repairing registered product {1} ({2}) from {3}" -f $runId, $pkg.DisplayVersion, $pkg.BundleId, $pkg.LocalPackage)
        $code = Invoke-MsiRepair $pkg.LocalPackage $repairLog $RepairWaitSeconds
        Write-RecoveryLog $Root ("run {0}: msiexec /fa exit {1}" -f $runId, $code)
        if ($code -ne 0 -and $code -ne 3010) {
            $hex = if ($code -lt 0) { ' (0x{0:X8})' -f $code } else { '' }
            return (Done 'help' ("run {0}: repair of {1} failed with exit {2}{3}; check by hand" -f $runId, $pkg.LocalPackage, $code, $hex))
        }
        if (-not (Wait-MsiIdle $MsiWaitSeconds)) { return (Done 'help' "run ${runId}: Windows Installer still active after the repair; left for the next boot") }

        # Start what the repair did not start (old installers only start what is Stopped).
        foreach ($name in @($PgService, $targetSvc)) {
            if ((Get-SvcStatus $name) -ne 'Running') { Start-Svc $name }
        }
        $deadline = (Get-Date).AddSeconds($ReadyWaitSeconds)
        do {
            Start-Sleep -Seconds 1
            $live = Get-ReadyVersion $conf.ReadyUrl $conf.VersionUrl
        } while (-not $live -and (Get-Date) -lt $deadline)
        if ($live -and $to -and $live -eq $to) { return (Done 'ok' "run ${runId}: the new version $live is healthy after repair; kept" $live) }
        if ($live -and $from -and $live -eq $from) { return (Done 'rolled_back' "run ${runId}: the previous version $live is healthy after repair; kept" $live) }
        return (Done 'help' ("run {0}: neither version answers after the repair; check the server by hand (state kept for the updater)" -f $runId))
    } finally {
        try { if ($locked) { $mutex.ReleaseMutex() } } catch { }
        try { $mutex.Dispose() } catch { }
    }
}

# Dot-sourcing (deploy/windows/test/check-msi.ps1 loads the functions only).
if ($MyInvocation.InvocationName -eq '.') { return }
$verdict = Invoke-Recovery -Root $Root -StateDir $StateDir -Service $Service -PgService $PgService -UpdaterService $UpdaterService -UpgradeCode $UpgradeCode -MsiWaitSeconds $MsiWaitSeconds -PgWaitSeconds $PgWaitSeconds -ReadyWaitSeconds $ReadyWaitSeconds -LockWaitSeconds $LockWaitSeconds -RepairWaitSeconds $RepairWaitSeconds
if ($verdict -eq 'help') { exit 0 }
exit 0
