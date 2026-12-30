# Checks the Windows installer sources without installing anything (CI, job agent-windows):
#   1. agent.wxs builds only as an x64 package, and the built MSI's tables say so;
#   2. the MDM and License Server MSIs stop an upgrade when the backup before it fails;
#   3. no MSI restarts the machine by itself, and a repair stops the services before the files;
#   4. an MDM upgrade keeps the installed version's package for Rollback, for administrators only.
# Needs the WiX v4 tool (dotnet tool install --global wix --version 4.0.5) on PATH.
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $PSScriptRoot))
$script:fails = 0
function Check([string]$label, $actual, $expected) {
    if ("$actual" -eq "$expected") { Write-Output ('ok   {0} = {1}' -f $label, $actual) }
    else { Write-Output ('FAIL {0} = {1} (want {2})' -f $label, $actual, $expected); $script:fails++ }
}
function Com($object, [string]$member, [object[]]$arguments, [string]$kind = 'InvokeMethod') {
    return $object.GetType().InvokeMember($member, $kind, $null, $object, $arguments)
}
function Column($db, [string]$sql) {
    $view = Com $db 'OpenView' @($sql)
    Com $view 'Execute' $null | Out-Null
    while ($record = Com $view 'Fetch' $null) { Com $record 'StringData' @(1) 'GetProperty' }
    Com $view 'Close' $null | Out-Null
}

$tmp = Join-Path ([IO.Path]::GetTempPath()) ('cdx-msi-check-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
New-Item -ItemType Directory -Path (Join-Path $tmp 'installer') | Out-Null
try {
    # --- agent MSI: the tables only, so a placeholder stands in for the exe -------------------
    Copy-Item (Join-Path $root 'agent-windows/installer/agent.wxs') (Join-Path $tmp 'installer')
    Set-Content -Path (Join-Path $tmp 'cendoryx-agent-windows.exe') -Value 'placeholder'
    Push-Location (Join-Path $tmp 'installer')
    try {
        $ErrorActionPreference = 'Continue'
        $x86 = (& wix build agent.wxs -o x86.msi 2>&1) -join "`n"
        Check 'agent.wxs refuses a build without -arch x64' ($LASTEXITCODE -ne 0 -and $x86 -match 'x64 package') True
        $built = (& wix build -arch x64 agent.wxs -o agent.msi 2>&1) -join "`n"
        $ErrorActionPreference = 'Stop'
        if ($LASTEXITCODE -ne 0) { throw "wix build -arch x64 failed: $built" }
    } finally { Pop-Location; $ErrorActionPreference = 'Stop' }

    $installer = New-Object -ComObject WindowsInstaller.Installer
    $msi = [string](Join-Path $tmp 'installer/agent.msi')
    $summary = Com $installer 'SummaryInformation' @($msi, 0) 'GetProperty'
    Check 'agent MSI template' (Com $summary 'Property' @(7) 'GetProperty') 'x64;1033'
    $db = Com $installer 'OpenDatabase' @($msi, 0)
    $attributes = @(Column $db 'SELECT `Attributes` FROM `Component`')
    Check 'every agent component is 64-bit' (@($attributes | Where-Object { -not ([int]$_ -band 256) }).Count) 0
    $ids = @(Column $db 'SELECT `ComponentId` FROM `Component`')
    Check 'the 32-bit component GUID is not reused' ($ids -contains '{63B94A6D-1B22-4E2D-9A6E-2F0A41C0D2B7}') False
    Check 'UpgradeCode unchanged' (Column $db "SELECT ``Value`` FROM ``Property`` WHERE ``Property``='UpgradeCode'") '{688C0EA6-0FDE-4F5A-85DB-3B7804A476DD}'
    function Seq([string]$action) { [int](Column $db "SELECT ``Sequence`` FROM ``InstallExecuteSequence`` WHERE ``Action``='$action'") }
    $rep = Seq 'RemoveExistingProducts'
    Check 'old product removed inside the transaction, before the new one' ($rep -gt (Seq 'InstallInitialize') -and $rep -lt (Seq 'ProcessComponents')) True
    Check 'agent MSI never restarts by itself' (Column $db "SELECT ``Value`` FROM ``Property`` WHERE ``Property``='REBOOT'") 'ReallySuppress'
    Check 'agent service stops and starts around a repair' ([int](Column $db 'SELECT `Event` FROM `ServiceControl`') -band 3) 3
    [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($db)

    # --- server MSIs: the tables, built with placeholders for every file ----------------------
    $ErrorActionPreference = 'Continue'
    foreach ($ext in 'WixToolset.Util.wixext', 'WixToolset.UI.wixext') { & wix extension add -g "$ext/4.0.5" 2>&1 | Out-Null }
    $ErrorActionPreference = 'Stop'
    $stage = Join-Path $tmp 'stage'
    New-Item -ItemType Directory -Path $stage | Out-Null
    Set-Content (Join-Path $tmp 'files.wxs') '<Wix xmlns="http://wixtoolset.org/schemas/v4/wxs"><Fragment><ComponentGroup Id="GeneratedFiles" /></Fragment></Wix>'
    $packages = @(
        @{ Wxs = 'cendoryx-server.wxs'; Ui = 'ui.wxs'; Script = 'setup.ps1' }
        @{ Wxs = 'cendoryx-license-server.wxs'; Ui = 'ls-ui.wxs'; Script = 'setup-license-server.ps1' }
    )
    foreach ($package in $packages) {
        $name = $package.Wxs
        $source = Join-Path $root "deploy/windows/$name"
        foreach ($m in [regex]::Matches((Get-Content -Raw $source), 'Source="\$\(var\.Stage\)\\([^"]+)"')) {
            Set-Content -Path (Join-Path $stage $m.Groups[1].Value) -Value 'placeholder'
        }
        $out = [string](Join-Path $tmp "$name.msi")
        $ErrorActionPreference = 'Continue'
        $built = (& wix build -arch x64 -ext WixToolset.Util.wixext -ext WixToolset.UI.wixext -d Version=0.4.0 -d "Stage=$stage" -d "CaDll=$stage\VERSION" `
                $source (Join-Path $root "deploy/windows/$($package.Ui)") (Join-Path $tmp 'files.wxs') -o $out 2>&1) -join "`n"
        $ErrorActionPreference = 'Stop'
        if ($LASTEXITCODE -ne 0) { throw "wix build $name failed: $built" }
        $db = Com $installer 'OpenDatabase' @($out, 0)
        function Value([string]$sql) { [string](Column $db $sql) }
        function Condition([string]$action) { Value "SELECT ``Condition`` FROM ``InstallExecuteSequence`` WHERE ``Action``='$action'" }
        Check "$name never restarts by itself" (Value "SELECT ``Value`` FROM ``Property`` WHERE ``Property``='REBOOT'") 'ReallySuppress'
        $actions = @(Column $db 'SELECT `Action` FROM `InstallExecuteSequence`')
        Check "$name schedules no restart" (@($actions -match 'Reboot').Count) 0
        $stop = Seq 'RunRepairStop'
        Check "$name repair stops the services before the files" ($stop -gt (Seq 'InstallInitialize') -and $stop -lt (Seq 'InstallFiles')) True
        Check "$name repair stop only on repair" (Condition 'RunRepairStop') 'Installed AND NOT (REMOVE~="ALL")'
        Check "$name repair starts them again" ((Condition 'RunSetup') -eq 'NOT (REMOVE~="ALL")' -and (Seq 'RunSetup') -gt (Seq 'InstallFiles')) True
        Check "$name failed repair starts them again" ((Condition 'RunRollbackStart') -eq '(WIX_UPGRADE_DETECTED OR Installed) AND NOT (REMOVE~="ALL")' -and (Seq 'RunRollbackStart') -lt $stop) True
        Check "$name failed repair does not uninstall" (Condition 'RunInstallRollback') 'NOT Installed AND NOT WIX_UPGRADE_DETECTED AND NOT (REMOVE~="ALL")'
        # The stop command is only parsed here: running it would stop this machine's services.
        $line = Value "SELECT ``Target`` FROM ``CustomAction`` WHERE ``Action``='SetRunRepairStop'"
        $command = [regex]::Match($line, '-Command "(.*)"$').Groups[1].Value
        $errors = $null
        [void][Management.Automation.Language.Parser]::ParseInput($command, [ref]$null, [ref]$errors)
        Check "$name repair stop command parses" ($command -ne '' -and -not $errors) True
        # MSI drops braces that hold a [Property], which would break the script block.
        Check "$name repair stop braces keep their text" ($command -notmatch '\{[^}]*\[') True
        $services = @([regex]::Matches((Get-Content -Raw (Join-Path $root "deploy/windows/$($package.Script)")), "(?m)^\`$(?:Pg|Updater)?Service = '([^']+)'") | ForEach-Object { $_.Groups[1].Value })
        $stopped = [regex]::Match($command, '^Stop-Service (.*?) -Force').Groups[1].Value -split ', '
        Check "$name repair stop names every service of $($package.Script)" (@($services | Where-Object { $stopped -notcontains $_ }).Count -eq 0 -and $services.Count -eq 3) True
        [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($db)
    }

    # --- server MSIs: a failed pre-upgrade backup stops the upgrade ---------------------------
    foreach ($name in 'cendoryx-server.wxs', 'cendoryx-license-server.wxs') {
        [xml]$wxs = Get-Content -Raw (Join-Path $root "deploy/windows/$name")
        $ca = $wxs.SelectNodes("//*[local-name()='CustomAction'][@Id='RunPreUpgrade']")
        Check "$name RunPreUpgrade return code" $ca[0].Return 'check'
        $step = $wxs.SelectNodes("//*[local-name()='Custom'][@Action='RunPreUpgrade']")
        Check "$name RunPreUpgrade only on upgrade" $step[0].Condition 'WIX_UPGRADE_DETECTED AND NOT (REMOVE~="ALL")'
    }

    # The MDM command line itself, run against a stand-in setup.ps1: its exit code and message.
    [xml]$wxs = Get-Content -Raw (Join-Path $root 'deploy/windows/cendoryx-server.wxs')
    $line = $wxs.SelectNodes("//*[local-name()='SetProperty'][@Id='RunPreUpgrade']")[0].Value
    $app = Join-Path $tmp 'Program Files\Cendoryx'
    $log = Join-Path $tmp 'Cendoryx\logs\setup.log'
    New-Item -ItemType Directory -Force -Path $app, (Split-Path -Parent $log) | Out-Null
    $line = $line.Replace('[System64Folder]', [Environment]::SystemDirectory + '\').Replace('[INSTALLFOLDER]', "$app\")
    if ($line -notmatch '^"([^"]+)"\s+(.*)$') { throw "unexpected RunPreUpgrade command line: $line" }
    $exe = $Matches[1]; $arguments = $Matches[2]
    $programData = $env:ProgramData
    try {
        $env:ProgramData = $tmp
        foreach ($rc in 0, 1) {
            Set-Content -Path (Join-Path $app 'setup.ps1') -Value "param([string]`$Mode) exit $rc"
            $p = Start-Process -FilePath $exe -ArgumentList $arguments -Wait -PassThru -NoNewWindow -RedirectStandardOutput (Join-Path $tmp 'out.txt')
            Check "pre-upgrade command exit code when setup.ps1 exits $rc" $p.ExitCode $rc
            Check "stop message logged when setup.ps1 exits $rc" ([bool]((Test-Path $log) -and (Select-String -Path $log -Pattern 'update was stopped' -Quiet))) ([bool]$rc)
        }
    } finally { $env:ProgramData = $programData }

    # --- MDM: the upgrade keeps the installed version's package for Rollback --------------------
    # The command as Windows Installer itself formats it, so a property inside braces or a stray
    # square bracket shows. HKLM is swapped for a throwaway key: nothing installed is read.
    $msiPath = [string](Join-Path $tmp 'cendoryx-server.wxs.msi')   # built above, Version 0.4.0
    $session = Com $installer 'OpenPackage' @($msiPath, 1)
    foreach ($p in @{ INSTALLFOLDER = "$app\"; System64Folder = [Environment]::SystemDirectory + '\' }.GetEnumerator()) {
        [void]$session.GetType().InvokeMember('Property', 'SetProperty', $null, $session, @($p.Key, $p.Value))
    }
    $db = Com $session 'Database' $null 'GetProperty'
    $record = Com $installer 'CreateRecord' @(1)
    [void]$record.GetType().InvokeMember('StringData', 'SetProperty', $null, $record, @(0, [string](Column $db "SELECT ``Target`` FROM ``CustomAction`` WHERE ``Action``='SetRunPreUpgrade'")))
    $formatted = [string](Com $session 'FormatRecord' @($record))
    foreach ($o in $record, $db, $session) { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($o) }
    $hklm = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Installer\UserData\S-1-5-18\Products'
    Check 'the formatted command still reads the Windows Installer cache record' ($formatted.Contains($hklm)) True
    $key = 'HKCU:\Software\CendoryxMsiCheck-' + [guid]::NewGuid().ToString('N')
    if ($formatted -notmatch '^"([^"]+)"\s+(.*)$') { throw "unexpected formatted command line: $formatted" }
    $exe = $Matches[1]; $arguments = $Matches[2].Replace($hklm, "$key\Products")
    $cache = Join-Path $tmp 'Cendoryx\data\updater-cache'
    function Product([string]$id, [string]$productName, [string]$version, [string]$package) {
        $k = "$key\Products\$id\InstallProperties"
        New-Item -Path $k -Force | Out-Null
        foreach ($v in @{ DisplayName = $productName; DisplayVersion = $version; LocalPackage = $package }.GetEnumerator()) {
            Set-ItemProperty -Path $k -Name $v.Key -Value $v.Value
        }
    }
    function Upgrade([string]$installed, [int]$backup = 0) {
        Remove-Item -Recurse -Force $cache -ErrorAction SilentlyContinue
        New-Item -ItemType Directory -Force -Path $cache | Out-Null
        foreach ($v in '0.2.0', '0.3.0', '0.4.0') { Set-Content (Join-Path $cache "cendoryx-server-$v-x64.msi") "old $v" -NoNewline }
        Set-Content (Join-Path $cache 'mine.msi') 'mine' -NoNewline
        Set-Content (Join-Path $app 'VERSION') $installed -NoNewline
        Set-Content -Path (Join-Path $app 'setup.ps1') -Value "param([string]`$Mode) exit $backup"
        $p = Start-Process -FilePath $exe -ArgumentList $arguments -PassThru -NoNewWindow -RedirectStandardOutput (Join-Path $tmp 'out.txt')
        if (-not $p.WaitForExit(120000)) { $p.Kill(); throw 'the RunPreUpgrade command did not end' }
        return $p.ExitCode
    }
    function Cached { (@(Get-ChildItem $cache | Sort-Object Name | ForEach-Object Name) -join ' ') }
    $all = 'cendoryx-server-0.2.0-x64.msi cendoryx-server-0.3.0-x64.msi cendoryx-server-0.4.0-x64.msi mine.msi'
    $programData = $env:ProgramData
    try {
        $env:ProgramData = $tmp
        $package = Join-Path $tmp 'local package.msi'
        Set-Content $package 'the installed package' -NoNewline
        Product 'A' 'Cendoryx License Server' '0.3.0' (Join-Path $tmp 'out.txt')
        Product 'B' 'Cendoryx Server' '0.3.0' $package
        Check 'upgrade exit code' (Upgrade '0.3.0') 0
        Check 'only the installed and the new version stay' (Cached) 'cendoryx-server-0.3.0-x64.msi cendoryx-server-0.4.0-x64.msi mine.msi'
        Check 'the kept package is the Windows Installer copy' ((Get-FileHash (Join-Path $cache 'cendoryx-server-0.3.0-x64.msi')).Hash) ((Get-FileHash $package).Hash)
        Check 'a failed backup exit code' (Upgrade '0.3.0' 1) 1
        Check 'a failed backup leaves the cache' (Cached) $all
        Check 'same version exit code' (Upgrade '0.4.0') 0
        Check 'the same version leaves the cache' (Cached) $all
        Remove-Item $package
        Check 'a missing package does not stop the upgrade' (Upgrade '0.3.0') 0
        Check 'a missing package leaves the cache' (Cached) $all
        Check 'a missing package is logged' ([bool](Select-String -Path $log -Pattern 'Rollback will not be offered' -Quiet)) True
    } finally {
        $env:ProgramData = $programData
        Remove-Item -Recurse -Force $key -ErrorAction SilentlyContinue
    }

    # Its rights: icacls needs elevation, so the calls are recorded. A link planted by the
    # service goes, and what it points at stays.
    Set-Content (Join-Path $tmp 'acl.ps1') @'
param($Script)
. $Script
function Exec([string]$file, [string[]]$arguments) { "$file $($arguments -join ' ')" | Add-Content (Join-Path $Root 'icacls.txt') }
$elsewhere = Join-Path $Root 'elsewhere'
$cache = Join-Path $DataDir 'updater-cache'
New-Item -ItemType Directory -Force -Path $elsewhere, $DataDir | Out-Null
Set-Content (Join-Path $elsewhere 'keep.txt') 'x'
New-Item -ItemType Junction -Path $cache -Target $elsewhere | Out-Null
SecureMsiCache
"link=$([bool]((Get-Item $cache -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) target=$(Test-Path (Join-Path $elsewhere 'keep.txt'))"
Set-Content (Join-Path $cache 'a.msi') 'x'
SecureMsiCache
Get-Content (Join-Path $Root 'icacls.txt')
'@
    $env:CENDORYX_SETUP_TEST_ROOT = Join-Path $tmp 'acl-root'
    try { $acl = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $tmp 'acl.ps1') -Script (Join-Path $root 'deploy\windows\setup.ps1')) -join "`n" }
    finally { Remove-Item Env:CENDORYX_SETUP_TEST_ROOT }
    Check 'a planted link is replaced, its target kept' ($acl -match 'link=False target=True') True
    Check 'the cache is for SYSTEM and Administrators only' ($acl -match 'updater-cache /inheritance:r /grant:r \*S-1-5-18:\(OI\)\(CI\)F /grant:r \*S-1-5-32-544:\(OI\)\(CI\)F(\n|$)') True
    Check 'files already there lose their own rights' ($acl -match 'updater-cache\\\* /reset') True
    Check 'SecureFiles secures the cache' ([bool]((Get-Content -Raw (Join-Path $root 'deploy/windows/setup.ps1')) -match '(?s)function SecureFiles \{.*?\n    SecureMsiCache\r?\n')) True

    # A failing backup now stops the upgrade, so it must not fail by itself: an empty data
    # folder, in a fresh Windows PowerShell 5.1 as the MSI starts it.
    $zip = Join-Path $tmp 'empty-data.zip'
    $env:CENDORYX_SETUP_TEST_ROOT = Join-Path $tmp 'setup-root'
    try {
        $ErrorActionPreference = 'Continue'
        & powershell.exe -NoProfile -ExecutionPolicy Bypass -Command ". '$root\deploy\windows\setup.ps1'; CompressDataDir '$zip'" 2>&1 | Out-Null
    } finally { $ErrorActionPreference = 'Stop'; Remove-Item Env:CENDORYX_SETUP_TEST_ROOT }
    Check 'the backup handles an empty data folder' (Test-Path $zip) True

    # A password with quotes or backslashes is masked in every form psql may quote it back.
    Set-Content (Join-Path $tmp 'mask.ps1') @'
param($Script)
. $Script
$pw = "Zq'7\kW9"
$script:Secrets += $pw
$doubled = $pw.Replace("'", "''")
SanitizeLog "LINE 1: ...ASSWORD E'$($doubled.Replace('\', '\\'))' x; '$doubled'; raw $pw; ALTER ROLE r PASSWORD 'Zq''other'; end"
'@
    foreach ($name in 'setup.ps1', 'setup-license-server.ps1') {
        $env:CENDORYX_SETUP_TEST_ROOT = Join-Path $tmp 'setup-root'
        $env:CENDORYX_LS_TEST_ROOT = Join-Path $tmp 'ls-root'
        try { $masked = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $tmp 'mask.ps1') -Script (Join-Path $root "deploy\windows\$name")) -join "`n" }
        finally { Remove-Item Env:CENDORYX_SETUP_TEST_ROOT, Env:CENDORYX_LS_TEST_ROOT }
        Check "$name masks a password with quotes" ($masked -match 'end$' -and $masked -notmatch 'Zq|kW9|other') True
    }
} finally {
    [GC]::Collect(); [GC]::WaitForPendingFinalizers()
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
if ($script:fails) { Write-Output "$script:fails check(s) failed"; exit 1 }
Write-Output 'all installer source checks passed'
