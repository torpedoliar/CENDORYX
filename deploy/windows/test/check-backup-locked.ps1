# Backups while files are really locked, in Windows PowerShell 5.1, started through -Command the
# way the MSI starts setup.ps1. No elevation, no install, no service is touched.
#   powershell -NoProfile -ExecutionPolicy Bypass -File deploy\windows\test\check-backup-locked.ps1
param([string]$Windows = (Split-Path -Parent $PSScriptRoot))
$ErrorActionPreference = 'Stop'

$tmp = Join-Path $env:TEMP ('cdx-locked-' + [guid]::NewGuid().ToString('N'))
$failed = 0
$locks = @()
function Check([string]$name, [bool]$ok) {
    if ($ok) { "PASS  $name" } else { "FAIL  $name"; $script:failed++ }
}
function NewFile([string]$path) {
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $path) | Out-Null
    Set-Content -Path $path -Value 'x'
}
function Lock([string]$path, [string]$share) {
    $script:locks += [IO.File]::Open($path, 'Open', 'Write', $share)
}
function Unlock { $script:locks | ForEach-Object { $_.Dispose() }; $script:locks = @() }
function FunctionText([string]$file, [string]$name) {
    $ast = [Management.Automation.Language.Parser]::ParseFile($file, [ref]$null, [ref]$null)
    $ast.Find({ param($n) $n -is [Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq $name }, $true).Extent.Text
}
# A child process, so that 'Stop' stays in a script scope as it does under the MSI.
function RunCommand([string]$command) {
    $enc = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($command))
    $ErrorActionPreference = 'Continue'
    $script:output = (& powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand $enc 2>&1 | Out-String)
    return $LASTEXITCODE
}
# Runs one backup function of a setup script on $data; returns the zip entry names, or $null
# when the backup failed.
function Pack([string]$script, [string]$function, [string]$data) {
    $zip = Join-Path $tmp ([guid]::NewGuid().ToString('N') + '.zip')
    $child = Join-Path $tmp 'pack.ps1'
    Set-Content $child (@(
            '$ErrorActionPreference = ''Stop'''
            'Add-Type -AssemblyName System.IO.Compression, System.IO.Compression.FileSystem'
            "`$DataDir = '$data'"
            (FunctionText (Join-Path $Windows $script) $function)
            "try { $function '$zip' } catch { `$_.Exception.Message; exit 1 }"
        ) -join "`r`n")
    if ((RunCommand "& '$child'; exit `$LASTEXITCODE") -ne 0) { return $null }
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $z = [IO.Compression.ZipFile]::OpenRead($zip)
    try { return @($z.Entries | ForEach-Object { $_.FullName.Replace('\', '/') }) } finally { $z.Dispose() }
}

try {
    foreach ($case in @(@('setup.ps1', 'CompressDataDir'), @('setup-license-server.ps1', 'PackDataZip'))) {
        $data = Join-Path $tmp ($case[1] + '-data')
        NewFile "$data\pki\ca.pem"
        NewFile "$data\updater-logs\msi-1.log"
        if ($case[0] -eq 'setup.ps1') { NewFile "$data\update-staging\staged-bundle" }
        NewFile "$data\updater-logs\msi-2.log"
        Lock "$data\updater-logs\msi-2.log" 'ReadWrite'
        $names = Pack $case[0] $case[1] $data
        Check "$($case[0]): a held msiexec log does not stop the backup" ($names -contains 'pki/ca.pem' -and -not ($names -like '*msi-*'))
        Check "$($case[0]): an uploaded update file stays out of the backup" (-not ($names -like 'update-staging*'))
        Unlock
        Lock "$data\pki\ca.pem" 'None'
        Check "$($case[0]): an unreadable data file fails the backup" ($null -eq (Pack $case[0] $case[1] $data))
        Unlock
    }

    # Update FROM 0.3.0: its setup.ps1 is still installed and zips the whole data folder; only
    # the command line in the new MSI is ours.
    [xml]$wxs = Get-Content -Raw (Join-Path $Windows 'cendoryx-server.wxs')
    $value = ($wxs.SelectNodes("//*[local-name()='SetProperty']") | Where-Object { $_.Id -eq 'RunPreUpgrade' }).Value
    $programData = Join-Path $tmp 'ProgramData'
    $app = Join-Path $tmp 'app'
    $command = ($value -replace '^.*?-Command "(.*)"$', '$1').Replace('[INSTALLFOLDER]', "$app\")
    $mark = Join-Path $tmp 'restarted'
    # Stand-ins: the real service of this PC must never be restarted by a test.
    $fakes = "function Get-Service { [pscustomobject]@{ Status = 'Running' } }`n" +
    "function Restart-Service { [CmdletBinding()] param([switch]`$Force, [Parameter(ValueFromPipeline = `$true)]`$InputObject) process { Set-Content '$mark' 1 } }`n"
    $data = Join-Path $programData 'Cendoryx\data'
    NewFile "$data\pki\ca.pem"
    NewFile "$data\updater-logs\msi-1.log"
    Start-Sleep -Milliseconds 50
    NewFile "$data\updater-logs\msi-2.log"
    Lock "$data\updater-logs\msi-2.log" 'ReadWrite'
    NewFile "$app\setup.ps1"
    Set-Content "$app\setup.ps1" @"
`$ErrorActionPreference = 'Stop'
try { Compress-Archive -Path '$data\*' -DestinationPath '$tmp\old.zip' -Force; exit 0 } catch { `$_.Exception.Message; exit 1 }
"@
    $realProgramData = $env:ProgramData
    $env:ProgramData = $programData
    try {
        $code = RunCommand ($fakes + $command)
        Check 'update from 0.3.0: a retry with an older log backs up' ($code -eq 0 -and (Test-Path "$tmp\old.zip"))
        if ($code -ne 0) { $output }
        Check 'update from 0.3.0: the older log is kept in logs\, created if missing' (Test-Path "$programData\Cendoryx\logs\msi-1.log")
        Check 'a good backup restarts no service' (-not (Test-Path $mark))
        Set-Content "$app\setup.ps1" 'exit 1'
        $code = RunCommand ($fakes + $command)
        Check 'a failed backup stops the MSI and restarts the updater' ($code -eq 1 -and (Test-Path $mark))
    } finally {
        $env:ProgramData = $realProgramData
    }
} finally {
    Unlock
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
if ($failed) { "$failed check(s) failed"; exit 1 }
'all checks passed'
