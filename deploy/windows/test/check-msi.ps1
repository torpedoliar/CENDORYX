# Checks the Windows installer sources without installing anything (CI, job agent-windows):
#   agent.wxs builds only as an x64 package, and the built MSI's tables say so.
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

} finally {
    [GC]::Collect(); [GC]::WaitForPendingFinalizers()
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
if ($script:fails) { Write-Output "$script:fails check(s) failed"; exit 1 }
Write-Output 'all installer source checks passed'
