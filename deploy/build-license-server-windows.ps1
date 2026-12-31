# Builds the Cendoryx License Server Windows MSI (pilot plan Task 13).
# Output: release/cendoryx-license-server-<version>-x64.msi
#
#   pwsh -File deploy/build-license-server-windows.ps1 -Version 0.2.0 -PgZip E:\gotmp-k2\pg16-win.zip
param(
    [string]$Version = '0.6.0',
    [Parameter(Mandatory = $true)][string]$PgZip
)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$out = Join-Path $root 'release'
$stage = Join-Path $out "cendoryx-license-server-$Version-windows"
$msiVersion = ($Version -replace '[^0-9.].*$', '')
if (($msiVersion -split '\.').Count -lt 3) { throw "Version must start with major.minor.patch (got $Version)" }

$commit = ''
if (Test-Path (Join-Path $root '.git')) {
    $commit = ((& git -C $root rev-parse --short=12 HEAD 2>$null) | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) { $commit = '' }
}
$builtAt = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
$ldflags = "-s -w -X github.com/cendoryx/cendoryx/server/internal/buildinfo.Version=$Version -X github.com/cendoryx/cendoryx/server/internal/buildinfo.BuiltAt=$builtAt"
if ($commit -ne '') { $ldflags += " -X github.com/cendoryx/cendoryx/server/internal/buildinfo.Commit=$commit" }
if (-not [string]::IsNullOrWhiteSpace($env:CENDORYX_EMBEDDED_RELEASE_KEYS)) {
    $ldflags += " -X github.com/cendoryx/cendoryx/server/internal/release.EmbeddedReleaseKeys=$($env:CENDORYX_EMBEDDED_RELEASE_KEYS)"
}

if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
New-Item -ItemType Directory -Force $stage | Out-Null

Push-Location (Join-Path $root 'server')
try {
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
    go build -buildvcs=false -trimpath -ldflags $ldflags -o (Join-Path $stage 'cendoryx-license-server.exe') ./cmd/central
    if ($LASTEXITCODE -ne 0) { throw 'build cendoryx-license-server.exe failed' }
    go build -buildvcs=false -trimpath -ldflags $ldflags -o (Join-Path $stage 'cendoryx-updater.exe') ./cmd/updater
    if ($LASTEXITCODE -ne 0) { throw 'build cendoryx-updater.exe failed' }
} finally {
    Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
    Pop-Location
}

Copy-Item (Join-Path $PSScriptRoot 'windows/setup-license-server.ps1'), (Join-Path $PSScriptRoot 'windows/recovery.ps1') $stage
Copy-Item (Join-Path $PSScriptRoot 'license-server-role.sql') $stage
Copy-Item -Recurse (Join-Path $root 'server/migrations-central') (Join-Path $stage 'migrations-central')
Set-Content -Path (Join-Path $stage 'VERSION') -Value $Version -NoNewline

$pgTmp = Join-Path $env:TEMP 'cdx-ls-pgzip'
if (Test-Path $pgTmp) { Remove-Item -Recurse -Force $pgTmp }
Expand-Archive $PgZip -DestinationPath $pgTmp
$pg = Join-Path $stage 'pgsql'
New-Item -ItemType Directory $pg | Out-Null
foreach ($d in 'bin', 'lib', 'share') { Copy-Item -Recurse (Join-Path $pgTmp "pgsql/$d") (Join-Path $pg $d) }
Remove-Item -Recurse -Force (Join-Path $pg 'share/doc') -ErrorAction SilentlyContinue
Get-ChildItem $pg -Recurse -Include '*.pdb', '*.lib' | Remove-Item -Force
Get-ChildItem (Join-Path $pg 'bin') -Filter 'pgAdmin*' | Remove-Item -Recurse -Force
foreach ($dll in 'vcruntime140.dll', 'vcruntime140_1.dll', 'msvcp140.dll', 'msvcp140_1.dll', 'msvcp140_2.dll', 'concrt140.dll') {
    $src = Join-Path $env:windir "System32\$dll"
    if (Test-Path $src) { Copy-Item $src (Join-Path $pg 'bin') -Force }
}
Remove-Item -Recurse -Force $pgTmp

$sb = New-Object Text.StringBuilder
[void]$sb.AppendLine('<Wix xmlns="http://wixtoolset.org/schemas/v4/wxs"><Fragment>')
$script:n = 0
function Emit-Dir([string]$path, [string]$dirId) {
    foreach ($f in Get-ChildItem -LiteralPath $path -File) {
        $script:n++
        $src = [Security.SecurityElement]::Escape($f.FullName)
        [void]$sb.AppendLine(("<Component Id=""lsgc{0}"" Directory=""{1}"" Guid=""*""><File Id=""lsgf{0}"" Source=""{2}"" KeyPath=""yes"" /></Component>" -f $script:n, $dirId, $src))
    }
    foreach ($d in Get-ChildItem -LiteralPath $path -Directory) {
        $script:n++
        $id = "lsgd$($script:n)"
        [void]$sb.AppendLine(("<DirectoryRef Id=""{0}""><Directory Id=""{1}"" Name=""{2}"" /></DirectoryRef>" -f $dirId, $id, [Security.SecurityElement]::Escape($d.Name)))
        Emit-Dir $d.FullName $id
    }
}
[void]$sb.AppendLine('<DirectoryRef Id="INSTALLFOLDER"><Directory Id="PGSQLDIR" Name="pgsql" /><Directory Id="MIGCENTRALDIR" Name="migrations-central" /></DirectoryRef>')
[void]$sb.AppendLine('<ComponentGroup Id="GeneratedFiles">')
Emit-Dir $pg 'PGSQLDIR'
Emit-Dir (Join-Path $stage 'migrations-central') 'MIGCENTRALDIR'
[void]$sb.AppendLine('</ComponentGroup></Fragment></Wix>')
$xml = $sb.ToString()
$dirs = [regex]::Matches($xml, '<DirectoryRef Id="[^"]+"><Directory [^>]+/></DirectoryRef>') | ForEach-Object { $_.Value }
$comps = [regex]::Replace($xml, '<DirectoryRef Id="[^"]+"><Directory [^>]+/></DirectoryRef>\r?\n?', '')
$gen = Join-Path $out 'cendoryx-license-server-files.wxs'
[IO.File]::WriteAllText($gen, $comps.Replace('<Fragment>', '<Fragment>' + ($dirs -join "`n")))

$msi = Join-Path $out "cendoryx-license-server-$Version-x64.msi"
wix extension add -g WixToolset.Util.wixext/4.0.5 | Out-Null
wix extension add -g WixToolset.UI.wixext/4.0.5 | Out-Null
if (Test-Path $msi) {
    try { [IO.File]::Open($msi, 'Open', 'ReadWrite', 'None').Dispose() }
    catch { throw "$msi is open in another process; close it and retry" }
}
wix build -arch x64 -ext WixToolset.Util.wixext -ext WixToolset.UI.wixext -d "Version=$msiVersion" -d "Stage=$stage" `
    (Join-Path $PSScriptRoot 'windows/cendoryx-license-server.wxs') (Join-Path $PSScriptRoot 'windows/ls-ui.wxs') $gen -o $msi
if ($LASTEXITCODE -ne 0) { throw 'wix build failed' }
Write-Output ("msi: {0} ({1:N0} MB)" -f $msi, ((Get-Item $msi).Length / 1MB))
