# Builds release/cendoryx-server-0.2.2-broken-x64.msi from the 0.2.1 stage by replacing
# cendoryx.exe with a stub that exits immediately with code 3, to test MSI upgrade rollback.
param(
    [string]$BaseVersion = '0.2.1',
    [string]$BrokenVersion = '0.2.2'
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path (Split-Path (Split-Path $PSScriptRoot -Parent) -Parent) -Parent
$release = Join-Path $repo 'release'
$baseStage = Join-Path $release "cendoryx-server-$BaseVersion-windows"
foreach ($need in 'cendoryx.exe', 'setup.ps1', 'pgsql\bin\postgres.exe', 'migrations') {
    if (-not (Test-Path (Join-Path $baseStage $need))) { throw "base stage $baseStage is incomplete ($need missing): build $BaseVersion first" }
}

$stage = Join-Path $release "cendoryx-server-$BrokenVersion-broken-windows"
if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
Copy-Item -Recurse $baseStage $stage
Set-Content -Path (Join-Path $stage 'VERSION') -Value $BrokenVersion -NoNewline

$stubDir = Join-Path $env:TEMP ('cdx-broken-stub-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $stubDir | Out-Null
try {
    @'
package main

import "os"

func main() { os.Exit(3) }
'@ | Set-Content -Path (Join-Path $stubDir 'main.go') -Encoding UTF8
    'module cdxbroken' | Set-Content -Path (Join-Path $stubDir 'go.mod') -Encoding UTF8
    Push-Location $stubDir
    try {
        $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
        go build -buildvcs=false -o (Join-Path $stage 'cendoryx.exe') .
        if ($LASTEXITCODE -ne 0) { throw 'build broken stub failed' }
    } finally {
        Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
        Pop-Location
    }
} finally {
    Remove-Item -Recurse -Force $stubDir -ErrorAction SilentlyContinue
}

# Generate component file list pointing to the broken stage
$sb = New-Object Text.StringBuilder
[void]$sb.AppendLine('<Wix xmlns="http://wixtoolset.org/schemas/v4/wxs"><Fragment>')
$script:n = 0
function Emit-Dir([string]$path, [string]$dirId) {
    foreach ($f in Get-ChildItem -LiteralPath $path -File) {
        $script:n++
        $src = [Security.SecurityElement]::Escape($f.FullName)
        [void]$sb.AppendLine(("<Component Id=""gc{0}"" Directory=""{1}"" Guid=""*""><File Id=""gf{0}"" Source=""{2}"" KeyPath=""yes"" /></Component>" -f $script:n, $dirId, $src))
    }
    foreach ($d in Get-ChildItem -LiteralPath $path -Directory) {
        $script:n++
        $id = "gd$($script:n)"
        [void]$sb.AppendLine(("<DirectoryRef Id=""{0}""><Directory Id=""{1}"" Name=""{2}"" /></DirectoryRef>" -f $dirId, $id, [Security.SecurityElement]::Escape($d.Name)))
        Emit-Dir $d.FullName $id
    }
}
[void]$sb.AppendLine('<DirectoryRef Id="INSTALLFOLDER"><Directory Id="PGSQLDIR" Name="pgsql" /><Directory Id="MIGRATIONSDIR" Name="migrations" /></DirectoryRef>')
[void]$sb.AppendLine('<ComponentGroup Id="GeneratedFiles">')
Emit-Dir (Join-Path $stage 'pgsql') 'PGSQLDIR'
Emit-Dir (Join-Path $stage 'migrations') 'MIGRATIONSDIR'
[void]$sb.AppendLine('</ComponentGroup></Fragment></Wix>')
$xml = $sb.ToString()
$dirs = [regex]::Matches($xml, '<DirectoryRef Id="[^"]+"><Directory [^>]+/></DirectoryRef>') | ForEach-Object { $_.Value }
$comps = [regex]::Replace($xml, '<DirectoryRef Id="[^"]+"><Directory [^>]+/></DirectoryRef>\r?\n?', '')
$gen = Join-Path $release 'cendoryx-server-broken-files.wxs'
[IO.File]::WriteAllText($gen, $comps.Replace('<Fragment>', '<Fragment>' + ($dirs -join "`n")))

$msi = Join-Path $release "cendoryx-server-$BrokenVersion-broken-x64.msi"
# wix reports a locked output file as "1631 The Windows Installer service failed to start";
# say what is really wrong instead.
if (Test-Path $msi) {
    try { [IO.File]::Open($msi, 'Open', 'ReadWrite', 'None').Dispose() }
    catch { throw "$msi is open in another process (an MSI viewer, an msiexec, or a shell holding a WindowsInstaller COM object); close it and build again" }
}
$caDll = Join-Path $release 'ca/CendoryxSetupCA.dll'
if (-not (Test-Path $caDll)) { & (Join-Path $repo 'deploy/windows/ca/build-ca.ps1') -OutDir (Join-Path $release 'ca') }
wix build -arch x64 -ext WixToolset.Util.wixext -ext WixToolset.UI.wixext -d "Version=$BrokenVersion" -d "Stage=$stage" -d "CaDll=$caDll" `
    (Join-Path $repo 'deploy/windows/cendoryx-server.wxs') (Join-Path $repo 'deploy/windows/ui.wxs') $gen -o $msi
if ($LASTEXITCODE -ne 0) { throw 'wix build broken MSI failed' }
Write-Output ("broken msi: {0} ({1:N0} MB)" -f $msi, ((Get-Item $msi).Length / 1MB))
