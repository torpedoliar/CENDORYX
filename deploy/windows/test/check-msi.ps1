# Checks the Windows installer sources without installing anything (CI, job agent-windows):
#   1. agent.wxs builds only as an x64 package, and the built MSI's tables say so;
#   2. the MDM and License Server MSIs stop an upgrade when the backup before it fails.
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
    [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($db)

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
