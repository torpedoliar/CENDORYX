# Verifies the 0.2.8 release artifacts (single variant: k1 = the vendor License Server authority key, fingerprint 53e39545...).
#   pwsh -File docs/reports/release-0.2.8/verify.ps1
# Writes verify-<check>.log next to this script and prints one line per check.
param()
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '../../..')).Path
$out = Join-Path $root 'release/0.2.8'
$logDir = $PSScriptRoot
$relCli = Join-Path $root 'release/release-cli.exe'
$keysDir = 'E:\Vibe\Mobile Device Management\keys'

# The shipped variant carries exactly one k1: the vendor License Server authority key (owner decision 2026-12-17).
$expected = @{ License = 'k1:39SvOY3/BPNT4wW/Sv1wRk+R+d93yc7E/VEMaL4zBuc='; Old = @('8G7Y', 'ae+m') }

function Log([string]$name, [string[]]$lines, [int]$code) {
    $file = Join-Path $logDir "verify-$name.log"
    [IO.File]::WriteAllLines($file, @("# $name exit=$code") + $lines)
    Write-Output "$name exit=$code -> $file"
}
function Run-Check([string]$name, [scriptblock]$body) {
    $result = & $body 2>&1
    $code = $LASTEXITCODE
    # Keep evidence lines (CHECK/FAIL/tar listings) even when the check itself passes.
    $lines = @($result | ForEach-Object { "$_" } | Where-Object { $_ -match '^(OK|FAIL|VERIFIED|SKIP|SUMMARY|CHECK|  )' -or $_ -match '(pmtiles\(s\)|\.tar\.gz|\.msi|\.exe)' })
    Log $name $lines $code
    $lines | Where-Object { $_ -match '^(OK|FAIL|VERIFIED|SKIP|SUMMARY|CHECK)' } | ForEach-Object { "  $_" }
}
function Sha([string]$path) { if (Test-Path -LiteralPath $path) { (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash } else { '' } }

$manifestDirs = Get-ChildItem $out -Directory -Filter 'bundle-*' -ErrorAction SilentlyContinue
$manifests = Get-ChildItem (Join-Path $out 'manifests') -Filter '*.manifest.json' -ErrorAction SilentlyContinue

Run-Check 'sha256size' {
    $rows = @()
    Get-ChildItem $out -File | Sort-Object Name | ForEach-Object {
        $rows += ("{0}  {1,12}  {2}" -f (Sha $_.FullName), $_.Length, $_.Name)
    }
    foreach ($b in $manifestDirs) {
        Get-ChildItem $b.FullName -File | Sort-Object Name | ForEach-Object {
            $rows += ("{0}  {1,12}  {2}/{3}" -f (Sha $_.FullName), $_.Length, $b.Name, $_.Name)
        }
    }
    $rows
}

Run-Check 'manifests' {
    $bad = 0
    foreach ($m in $manifests) {
        $product = ($m.BaseName -replace '\.manifest$', '')
        $dir = Get-ChildItem $out -Directory -Filter "bundle-$product" | Select-Object -First 1
        $res = & $relCli verify -manifest $m.FullName -dir $dir.FullName -pub (Join-Path $keysDir 'release-signing.pub') 2>&1
        $res | ForEach-Object { $_ }
        if ($LASTEXITCODE -ne 0) { $bad++ }
    }
    if ($bad -eq 0 -and $manifests.Count -gt 0) { 'OK all manifests VERIFIED with r1 public key' } else { 'FAIL manifest verification' }
}

Run-Check 'linux-tars' {
    $bad = 0
    foreach ($t in Get-ChildItem $out -File -Filter '*linux*.tar.gz') {
        $listing = tar -tzf $t.FullName 2>&1
        if ($LASTEXITCODE -ne 0) { $bad++; "FAIL tar -tzf $($t.Name)" } else {
            $n = @($listing).Count
            $pm = @($listing | Where-Object { $_ -like '*.pmtiles' }).Count
            "OK $($t.Name) entries=$n pmtiles=$pm"
            if ($pm -ne 0) { $bad++ }
        }
    }
    if ($bad -eq 0) { 'OK all linux archives list cleanly with no .pmtiles' } else { 'FAIL linux archives' }
}

Run-Check 'embedded-keys' {
    $bad = 0
    $binaries = @()
    # The Linux staging folders sit directly under release/, not inside release/0.2.8/.
    foreach ($t in Get-ChildItem (Join-Path $root 'release') -Directory -Filter '*linux*') {
        foreach ($n in 'cendoryx', 'cendoryx-admin', 'cendoryx-updater', 'cendoryx-license-server') {
            $p = Join-Path $t.FullName $n
            if (Test-Path $p) { $binaries += [pscustomobject]@{ Name = "$($t.Name)/$n"; Path = $p; Kind = if ($n -eq 'cendoryx-license-server') { 'ls' } else { 'mdm' } } }
        }
    }
    if ($binaries.Count -eq 0) { $bad++; 'FAIL no binaries found to scan' }
    foreach ($b in $binaries) {
        $text = [Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($b.Path))
        $r1 = $text.Contains('r1:')
        $lic = $text.Contains($expected.License)
        $old = @($expected.Old | Where-Object { $text.Contains($_) }).Count -gt 0
        $nk1 = ([regex]::Matches($text, 'k1:[A-Za-z0-9+/]{43}=')).Count
        # What each binary is supposed to carry (same shape as 0.2.7):
        #   cendoryx / cendoryx-admin  -> authority license key k1
        #   cendoryx-updater          -> release manifest key r1
        #   cendoryx-license-server   -> release manifest key r1, no authority license key
        $ok = switch -Wildcard ($b.Name.Split('/')[-1]) {
            'cendoryx-updater' { $r1 }
            'cendoryx-license-server' { $r1 -and -not $lic }
            default { $lic -and -not $old -and $nk1 -eq 1 }
        }
        "CHECK $($b.Name) r1=$r1 k1-39SvOY3=$lic oldkey=$old k1count=$nk1 ok=$ok"
        if (-not $ok) { $bad++ }
    }
    if ($bad -eq 0) { "OK embedded keys match the expected shape (only k1:39SvOY3..., no 8G7Y/ae+m; r1 in updater/license-server) across $($binaries.Count) binaries" } else { 'FAIL embedded keys' }
}

Run-Check 'map-key' {
    $bad = 0
    $checked = 0
    $mapKey = (Get-Content -Raw (Join-Path $keysDir 'map-signing.pub')).Trim()
    $mapId = $mapKey.Split(':')[0]
    foreach ($t in Get-ChildItem (Join-Path $root 'release') -Directory -Filter '*linux*') {
        $sh = Join-Path $t.FullName 'install.sh'
        if (Test-Path $sh) {
            $checked++
            $has = [IO.File]::ReadAllText($sh).Contains($mapKey)
            "CHECK $($t.Name)/install.sh carries map key $mapId = $has"
            if (-not $has) { $bad++ }
        }
        $mk = Join-Path $t.FullName 'map-public-key.txt'
        if (Test-Path $mk) {
            $checked++
            $has = (Get-Content -Raw $mk).Trim() -eq $mapKey
            "CHECK $($t.Name)/map-public-key.txt matches = $has"
            if (-not $has) { $bad++ }
        }
    }
    if ($checked -eq 0) { $bad++; 'FAIL nothing checked' }
    if ($bad -eq 0) { "OK map signing key pinned in every linux package ($checked files)" } else { 'FAIL map key' }
}

Run-Check 'versions' {
    $bad = 0
    $seen = 0
    foreach ($t in Get-ChildItem (Join-Path $root 'release') -Directory -Filter '*linux*') {
        $seen++
        $v = (Get-Content -Raw (Join-Path $t.FullName 'VERSION')).Trim()
        "OK $($t.Name)/VERSION = $v"
        if ($v -ne '0.2.8') { $bad++ }
    }
    if ($seen -eq 0) { $bad++; 'FAIL no linux staging folders' }
    $apk = Join-Path $out 'cendoryx-agent-0.2.8.apk'
    if (Test-Path $apk) {
        $aapt = Get-ChildItem (Join-Path $env:ANDROID_HOME 'build-tools') -Filter 'aapt2.exe' -Recurse | Sort-Object FullName -Descending | Select-Object -First 1
        $dump = & $aapt.FullName dump badging $apk 2>&1
        $line = @($dump | Where-Object { $_ -match "^package:" })
        $line | ForEach-Object { "OK $_" }
        if (-not ($line -match "versionCode='19'" -and $line -match "versionName='0\.2\.8'")) { $bad++ }
    }
    if ($bad -eq 0) { 'OK versions are 0.2.8 / 19' } else { 'FAIL versions' }
}

Run-Check 'msi-versions' {
    $bad = 0
    foreach ($msi in Get-ChildItem $out -File -Filter '*.msi') {
        $installer = New-Object -ComObject WindowsInstaller.Installer
        $db = $installer.GetType().InvokeMember('OpenDatabase', 'InvokeMethod', $null, $installer, @($msi.FullName, 0))
        $view = $db.GetType().InvokeMember('OpenView', 'InvokeMethod', $null, $db, @("SELECT ``Property``, ``Value`` FROM ``Property`` WHERE ``Property`` = 'ProductVersion'"))
        $view.GetType().InvokeMember('Execute', 'InvokeMethod', $null, $view, $null)
        while ($true) {
            $rec = $view.GetType().InvokeMember('Fetch', 'InvokeMethod', $null, $view, $null)
            if (-not $rec) { break }
            $prop = $rec.GetType().InvokeMember('StringData', 'GetProperty', $null, $rec, @(1))
            $val = $rec.GetType().InvokeMember('StringData', 'GetProperty', $null, $rec, @(2))
            "OK $($msi.Name) $prop=$val"
            if ($prop -eq 'ProductVersion' -and $val -notin @('0.2.8', '0.2.8.0')) { $bad++ }
        }
        [void][Runtime.InteropServices.Marshal]::ReleaseComObject($view)
        [void][Runtime.InteropServices.Marshal]::ReleaseComObject($db)
        [void][Runtime.InteropServices.Marshal]::ReleaseComObject($installer)
    }
    if ($bad -eq 0) { 'OK every MSI ProductVersion is 0.2.8 (agent MSI uses the 4-part 0.2.8.0)' } else { 'FAIL MSI versions' }
}

Run-Check 'msi-no-pmtiles' {
    $bad = 0
    foreach ($msi in Get-ChildItem $out -File -Filter '*.msi') {
        $installer = New-Object -ComObject WindowsInstaller.Installer
        $db = $installer.GetType().InvokeMember('OpenDatabase', 'InvokeMethod', $null, $installer, @($msi.FullName, 0))
        $view = $db.GetType().InvokeMember('OpenView', 'InvokeMethod', $null, $db, @("SELECT ``FileName`` FROM ``File``"))
        $view.GetType().InvokeMember('Execute', 'InvokeMethod', $null, $view, $null)
        $hits = 0; $total = 0
        while ($true) {
            $rec = $view.GetType().InvokeMember('Fetch', 'InvokeMethod', $null, $view, $null)
            if (-not $rec) { break }
            $total++
            $name = $rec.GetType().InvokeMember('StringData', 'GetProperty', $null, $rec, @(1))
            if ($name -like '*.pmtiles') { $hits++; "FAIL $($msi.Name) contains $name" }
        }
        "OK $($msi.Name) files=$total pmtiles=$hits"
        if ($hits -ne 0) { $bad++ }
        [void][Runtime.InteropServices.Marshal]::ReleaseComObject($view)
        [void][Runtime.InteropServices.Marshal]::ReleaseComObject($db)
        [void][Runtime.InteropServices.Marshal]::ReleaseComObject($installer)
    }
    if ($bad -eq 0) { 'OK no MSI contains a .pmtiles file' } else { 'FAIL pmtiles inside MSI' }
}

Run-Check 'apk' {
    $apk = Join-Path $out 'cendoryx-agent-0.2.8.apk'
    $signer = Get-ChildItem (Join-Path $env:ANDROID_HOME 'build-tools') -Filter 'apksigner.bat' -Recurse | Sort-Object FullName -Descending | Select-Object -First 1
    $res = & $signer.FullName verify --print-certs $apk 2>&1
    $digest = @($res | Where-Object { $_ -match 'SHA-256 digest' }) -join ' '
    "OK $digest"
    if ($digest -match '5a239e5edbe397ae309a80cc63bed510aa07d19cf49acb9a0c6026665283af1a') { 'OK certificate matches the previous APK signer' } else { 'FAIL certificate differs from 5a239e...af1a' }
}

$summary = @()
foreach ($f in Get-ChildItem $logDir -Filter "verify-*.log" | Sort-Object Name) {
    $head = [IO.File]::ReadAllLines($f.FullName)[0]
    $summary += "$($f.Name): $head"
}
[IO.File]::WriteAllLines((Join-Path $logDir 'verify-SUMMARY.log'), $summary)
Write-Output 'SUMMARY'
$summary | ForEach-Object { "  $_" }
