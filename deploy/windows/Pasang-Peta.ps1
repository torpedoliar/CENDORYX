# Installs the Indonesia basemap package later, by double-click (revisi pilot item 283).
# Pasang-Peta.cmd starts it with the same folder; it asks for administrator rights itself.
#
#   Pasang-Peta.cmd                      pick the package folder in a dialog, then install it
#   Pasang-Peta.cmd -Path D:\Peta\package no dialog
# From PowerShell, quote the installed path (it has a space):
#   & "C:\Program Files\Cendoryx\Pasang-Peta.cmd" -Path "D:\Peta\package"
#
# The package must be the signed folder (manifest.json, basemap.pmtiles, style.json, glyphs\).
# It is verified and swapped in by setup.ps1 -Mode install-basemap; the Cendoryx service is
# stopped only for the swap and started again afterwards. This does not touch the
# installation itself, so it works with any Cendoryx version that has setup.ps1.
param([string]$Path = '')
$ErrorActionPreference = 'Stop'
# "D:\folder\" typed in cmd arrives as D:\folder" : the backslash escaped the closing quote.
$Path = $Path -replace '"$', '\'

$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    # Relaunch elevated, keeping the arguments, and wait: the caller gets the real exit code.
    # The elevated window closes by itself, so the result is reported here.
    $argList = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', "`"$PSCommandPath`"")
    # Trailing backslashes are doubled, or they would escape the closing quote.
    if ($Path) { $argList += @('-Path', ('"{0}"' -f ($Path -replace '(\\+)$', '$1$1'))) }
    try { $p = Start-Process -FilePath 'powershell.exe' -Verb RunAs -ArgumentList $argList -Wait -PassThru }
    catch {
        Write-Host 'Peta belum dipasang: hak Administrator tidak diberikan (permintaan UAC dibatalkan atau ditolak). Jalankan lagi, lalu pilih Yes.'
        Write-Host "Rincian: $($_.Exception.Message)"
        exit 1
    }
    if ($p.ExitCode -eq 0) { Write-Host 'Peta terpasang. Buka dashboard Cendoryx; peta muncul setelah halaman dimuat ulang.' }
    else { Write-Host "Peta belum terpasang (kode $($p.ExitCode): dibatalkan atau gagal). Lihat C:\ProgramData\Cendoryx\logs\setup.log." }
    exit $p.ExitCode
}

$App = $PSScriptRoot
$Setup = Join-Path $App 'setup.ps1'
if (-not (Test-Path -LiteralPath $Setup)) { throw "setup.ps1 not found next to this script ($App)" }

if (-not $Path) {
    # The folder picker needs the desktop runtime that Windows PowerShell has (STA).
    Add-Type -AssemblyName System.Windows.Forms
    $dialog = New-Object Windows.Forms.FolderBrowserDialog
    $dialog.Description = 'Pilih folder paket peta (berisi manifest.json, basemap.pmtiles, style.json, glyphs)'
    $dialog.ShowNewFolderButton = $false
    if ($dialog.ShowDialog() -ne [Windows.Forms.DialogResult]::OK) { Write-Host 'Dibatalkan: tidak ada folder yang dipilih.'; exit 1 }
    $Path = $dialog.SelectedPath
}
$Path = (Resolve-Path -LiteralPath $Path -ErrorAction Stop).Path
# Windows PowerShell 5.1 quotes an argument with spaces without escaping a trailing backslash.
if ($Path.Length -gt 3) { $Path = $Path.TrimEnd('\') }
if (-not (Test-Path -LiteralPath (Join-Path $Path 'manifest.json') -PathType Leaf)) {
    throw "folder ini bukan paket peta (manifest.json tidak ada): $Path"
}

Write-Host "Memasang paket peta dari $Path ..."
& powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File $Setup -Mode install-basemap -BasemapPath $Path
if ($LASTEXITCODE -ne 0) {
    Write-Host "Gagal memasang peta (kode $LASTEXITCODE). Lihat C:\ProgramData\Cendoryx\logs\setup.log untuk alasannya."
    exit $LASTEXITCODE
}
Write-Host 'Peta terpasang. Buka dashboard Cendoryx; peta muncul setelah halaman dimuat ulang.'
