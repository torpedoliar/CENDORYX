# Builds the MSI's port-check custom action (deploy/windows/ca/PortCheck.cs) into
# <OutDir>\CendoryxSetupCA.dll and runs its tests first. Needs only the .NET Framework 4
# compiler that every Windows has, plus two pinned WiX DTF packages from nuget.org, cached
# under %LOCALAPPDATA%\cendoryx-build and checked against their SHA-256.
#
#   pwsh -File deploy/windows/ca/build-ca.ps1 -OutDir release\ca
param([Parameter(Mandatory = $true)][string]$OutDir)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$packages = @{
    'wixtoolset.dtf.customaction'     = '820C6BF15BFF5236A3290C46318B52AD48FE84ABD18126BCDE75C51589FBFD8C'
    'wixtoolset.dtf.windowsinstaller' = '624F87A7BD20CF0A69EBF4E179633A66B694E7D8887BE94C7B40AD958C75064A'
}
$dtfVersion = '4.0.5'
$cache = Join-Path $env:LOCALAPPDATA "cendoryx-build\dtf-$dtfVersion"
foreach ($p in $packages.Keys) {
    $dir = Join-Path $cache $p
    if (Test-Path (Join-Path $dir '.ok')) { continue }
    New-Item -ItemType Directory -Force -Path $cache | Out-Null
    $zip = Join-Path $cache "$p.$dtfVersion.zip"
    Invoke-WebRequest "https://api.nuget.org/v3-flatcontainer/$p/$dtfVersion/$p.$dtfVersion.nupkg" -OutFile $zip
    $hash = (Get-FileHash $zip -Algorithm SHA256).Hash
    if ($hash -ne $packages[$p]) { Remove-Item $zip; throw "$p $dtfVersion has SHA-256 $hash, expected $($packages[$p])" }
    if (Test-Path $dir) { Remove-Item -Recurse -Force $dir }
    Expand-Archive $zip $dir
    Set-Content (Join-Path $dir '.ok') $hash
}
$dtf = Join-Path $cache 'wixtoolset.dtf.windowsinstaller\lib\net20\WixToolset.Dtf.WindowsInstaller.dll'
$tools = Join-Path $cache 'wixtoolset.dtf.customaction\tools'
$csc = Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'
if (-not (Test-Path $csc)) { throw "no .NET Framework 4 compiler at $csc" }

New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
$OutDir = (Resolve-Path $OutDir).Path
$work = Join-Path $OutDir 'build'
if (Test-Path $work) { Remove-Item -Recurse -Force $work }
New-Item -ItemType Directory -Force -Path $work | Out-Null
$src = Join-Path $PSScriptRoot 'PortCheck.cs'

# Tests first: a packed action that fails its tests never reaches an MSI.
Copy-Item $dtf $work
$testExe = Join-Path $work 'PortCheckTest.exe'
& $csc /nologo /target:exe /platform:x64 /out:$testExe /reference:$dtf $src (Join-Path $PSScriptRoot 'PortCheckTest.cs')
if ($LASTEXITCODE -ne 0) { throw 'compiling the port-check tests failed' }
& $testExe
if ($LASTEXITCODE -ne 0) { throw "port-check tests failed ($LASTEXITCODE)" }

$caDll = Join-Path $work 'CendoryxSetupCA.Managed.dll'
& $csc /nologo /target:library /platform:anycpu /out:$caDll /reference:$dtf $src
if ($LASTEXITCODE -ne 0) { throw 'compiling the custom action failed' }
$config = Join-Path $work 'CustomAction.config'
Copy-Item (Join-Path $PSScriptRoot 'CustomAction.config') $config
$packed = Join-Path $OutDir 'CendoryxSetupCA.dll'
& (Join-Path $tools 'WixToolset.Dtf.MakeSfxCA.exe') $packed (Join-Path $tools 'x64\SfxCA.dll') $caDll $config $dtf | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'MakeSfxCA failed' }
Write-Output "custom action: $packed"
