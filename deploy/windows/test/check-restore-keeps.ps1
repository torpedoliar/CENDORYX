# A restore replaces the data and leaves what is no part of it: above all updater-cache, where
# Windows Installer finds the MSI it repairs the installed version from. Runs the restore
# functions of both setup scripts on a scratch folder; no install, no service, no elevation.
#   powershell -NoProfile -ExecutionPolicy Bypass -File deploy\windows\test\check-restore-keeps.ps1
param([string]$Windows = (Split-Path -Parent $PSScriptRoot))
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.IO.Compression, System.IO.Compression.FileSystem

$tmp = Join-Path $env:TEMP ('cdx-restore-keeps-' + [guid]::NewGuid().ToString('N'))
$failed = 0
function Check([string]$name, [bool]$ok) {
    if ($ok) { "PASS  $name" } else { "FAIL  $name"; $script:failed++ }
}
function NewFile([string]$path, [string]$text) {
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $path) | Out-Null
    Set-Content -Path $path -Value $text
}
function Content([string]$path) { if (Test-Path -LiteralPath $path) { "$(Get-Content -LiteralPath $path)" } }
# The source of the named functions, to be dot-sourced by the caller.
function Functions([string]$script, [string[]]$names) {
    $ast = [Management.Automation.Language.Parser]::ParseFile((Join-Path $Windows $script), [ref]$null, [ref]$null)
    $text = foreach ($name in $names) {
        $f = $ast.Find({ param($n) $n -is [Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq $name }, $true)
        if (-not $f) { throw "$script has no function $name" }
        $f.Extent.Text
    }
    [scriptblock]::Create($text -join "`n")
}

try {
    foreach ($case in 'setup.ps1', 'setup-license-server.ps1') {
        $DataDir = Join-Path $tmp "$case-data"
        $source = Join-Path $tmp "$case-archive"
        NewFile "$DataDir\updater-cache\installed.msi" 'installed'
        NewFile "$DataDir\updater-logs\msi-1.log" 'log'
        NewFile "$DataDir\backups\kept.zip" 'backup'
        NewFile "$DataDir\newer.txt" 'written after the backup'
        NewFile "$DataDir\pki\ca.pem" 'current'
        NewFile "$source\pki\ca.pem" 'from archive'
        # An archive made by 0.3.0 carries the whole data folder.
        NewFile "$source\updater-cache\installed.msi" 'other build'
        NewFile "$source\updater-cache\older.msi" 'older'
        NewFile "$source\updater-cache2\x.txt" 'data'
        $zip = Join-Path $tmp "$case.zip"
        [IO.Compression.ZipFile]::CreateFromDirectory($source, $zip)

        try {
            if ($case -eq 'setup.ps1') {
                . (Functions $case 'RestoreDataDir', 'AssertSafeZipNames')
                RestoreDataDir $zip (Join-Path $tmp 'unpacked')
            } else {
                . (Functions $case 'RestoreDataDir', 'SafeExtractZip')
                RestoreDataDir $zip
            }
        } catch { "$case : $($_.Exception.Message)" }

        Check "${case}: the data comes from the archive" ((Content "$DataDir\pki\ca.pem") -eq 'from archive')
        Check "${case}: data newer than the backup is gone" (-not (Test-Path "$DataDir\newer.txt"))
        Check "${case}: the installed MSI survives" ((Content "$DataDir\updater-cache\installed.msi") -eq 'installed')
        Check "${case}: installer files are not mixed in from the archive" (-not (Test-Path "$DataDir\updater-cache\older.msi"))
        Check "${case}: a folder that only starts like a kept one is data" ((Content "$DataDir\updater-cache2\x.txt") -eq 'data')
        Check "${case}: logs and backup archives survive" ((Test-Path "$DataDir\updater-logs\msi-1.log") -and (Test-Path "$DataDir\backups\kept.zip"))
    }

    # Names NTFS would read as a kept folder: the archive is refused and nothing changes.
    function Fail([string]$m) { throw $m }
    foreach ($case in 'setup.ps1', 'setup-license-server.ps1') {
        foreach ($name in 'updater-cache./evil.msi', 'updater-cache /evil.msi', 'UPDATE~1/evil.msi',
            'updater-cache::$INDEX_ALLOCATION/evil.msi', 'pki/ca.pem.') {
            $DataDir = Join-Path $tmp ('bad-' + [guid]::NewGuid().ToString('N'))
            NewFile "$DataDir\updater-cache\installed.msi" 'installed'
            NewFile "$DataDir\pki\ca.pem" 'current'
            $zip = "$DataDir.zip"
            $z = [IO.Compression.ZipFile]::Open($zip, 'Create')
            foreach ($entry in 'pki/other.pem', $name) {
                $w = New-Object IO.StreamWriter ($z.CreateEntry($entry).Open()); $w.Write('evil'); $w.Dispose()
            }
            $z.Dispose()
            $refused = $false
            try {
                if ($case -eq 'setup.ps1') {
                    . (Functions $case 'RestoreDataDir', 'AssertSafeZipNames')
                    RestoreDataDir $zip "$DataDir-unpacked"
                } else {
                    # DoRestore runs this on data.zip before it changes anything.
                    . (Functions $case 'SafeExtractZip')
                    SafeExtractZip $zip "$DataDir-unpacked" $true
                }
            } catch { $refused = $_.Exception.Message -like '*unsafe*' }
            Check "${case}: refuses '$name'" ($refused -and (Content "$DataDir\pki\ca.pem") -eq 'current' -and
                (Content "$DataDir\updater-cache\installed.msi") -eq 'installed' -and -not (Test-Path "$DataDir-unpacked\pki"))
        }
    }
} finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
if ($failed) { "$failed check(s) failed"; exit 1 }
'all checks passed'
