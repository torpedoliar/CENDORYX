# Basemap Indonesia — staging measurement and Windows MSI rehearsal

This runbook is the procedure for the **objective measurements** the pilot needs before the
basemap zoom limits are fixed (revisi pilot item 257, Task 8). Nothing here is a number
invented in advance: each step produces a recorded value, and `maxzoom` is set only from
those values.

> **Release gate.** Building a candidate MSI and deploying to production stay on hold until a
> separate release approval. This runbook is for an isolated, non-production staging VM.

## What is measured, and why

| Question | Measurement | Where it goes |
|---|---|---|
| Is the map package really outside the MSI? | `cendoryx-server.msi` size before vs after the change, and a search of the MSI for `.pmtiles` / `maps\` | `msi_size_before`, `msi_size_after`, `msi_contains_maps` |
| Is it outside the backups? | `data.zip` / `data.tar.gz` member list, and the backup archive size, with a package installed | `backup_contains_maps`, `backup_size_with_package` |
| Does it survive an upgrade? | package SHA-256 before and after the MSI upgrade, and `/v1/maps/config` state | `package_sha_before`, `package_sha_after`, `config_state_after` |
| How much Range traffic does a real package cost? | `node dev/map-perf-benchmark.cjs --json` plus the server access log of `/v1/maps/tiles.pmtiles` 206 responses | `range_bytes_initial`, `range_bytes_zoom` |
| What zoom limit do we set? | the byte/time/heap numbers above for a z14 and a z15 candidate | `maxzoom_decision` |

## Prerequisites

- An isolated **Windows staging VM** (not production), with the MSI of version N installed.
- A **national map package** built outside this workspace (`.pmtiles`, `glyphs/`,
  `manifest.json`, signed by the map keyring). Never check it into the repository.
- The repository checked out on the pilot branch, `web` dependencies installed
  (`pnpm install`), and `pnpm build` run once.

## 1. Package size and MSI isolation

1. Note the installed MSI size:
   ```powershell
   (Get-Item 'C:\ProgramData\Cendoryx\backups\*' -ErrorAction SilentlyContinue).Length
   (Get-Item (Get-ChildItem $env:TEMP -Filter 'cendoryx-server-*.msi' | Select-Object -First 1).FullName).Length
   ```
   Record the real MSI path and size — do not assume a value.
2. Install the basemap package from local media (manifest and every SHA-256 are verified
   before a byte is copied):
   ```powershell
   & 'C:\Program Files\Cendoryx\setup.ps1' -Mode install-basemap -BasemapPath D:\media\maps
   ```
3. Measure the package on disk:
   ```powershell
   $maps = 'C:\ProgramData\Cendoryx\maps'
   '{0:N0} bytes' -f ((Get-ChildItem $maps -Recurse -File | Measure-Object Length -Sum).Sum)
   (Get-ChildItem $maps -Recurse -File | Group-Object Extension | Select-Object Name, Count, @{n='Bytes';e={($_.Group | Measure-Object Length -Sum).Sum}})
   ```
   Record `.pmtiles`, `glyphs/` and `manifest.json` separately.
4. Confirm the MSI does not contain the package (it is installed outside the MSI):
   ```powershell
   # An MSI is a database; list its files.
   $msi = (Get-ChildItem $env:TEMP -Filter 'cendoryx-server-*.msi' | Select-Object -First 1).FullName
   $wi = New-Object -ComObject WindowsInstaller.Installer
   $db = $wi.GetType().InvokeMember('OpenDatabase','InvokeMethod',$null,$wi,@($msi,0))
   $view = $db.GetType().InvokeMember('OpenView','InvokeMethod',$null,$db,@("SELECT FileName FROM File"))
   $view.GetType().InvokeMember('Execute','InvokeMethod',$null,$view,$null)
   while ($rec = $view.GetType().InvokeMember('Fetch','InvokeMethod',$null,$view,$null)) {
     $rec.GetType().InvokeMember('StringData','GetProperty',$null,$rec,1)
   }
   ```
   Expected: **no** `.pmtiles` file and no `maps` directory. Record `msi_contains_maps = no`.
   The MSI size delta is reported, not assumed to be zero: the app change itself can move it,
   so the check is the file list above, not a byte-exact difference.

## 2. Backups exclude the package

1. With the package installed, run a manual backup:
   ```powershell
   & 'C:\Program Files\Cendoryx\setup.ps1' -Mode backup
   ```
2. List the archive members and its size:
   ```powershell
   $zip = Get-ChildItem 'C:\ProgramData\Cendoryx\backups' -Filter 'cendoryx-manual-*.zip' | Sort-Object LastWriteTime | Select-Object -Last 1
   '{0:N0} bytes' -f $zip.Length
   Add-Type -AssemblyName System.IO.Compression.FileSystem
   # The outer archive holds db.dump, cendoryx.conf and data.zip; the data dir is inside
   # data.zip, so its entries are what must be checked for maps.
   $outer = [IO.Compression.ZipFile]::OpenRead($zip.FullName)
   try {
     $outer.Entries | Select-Object FullName
     $dataEntry = $outer.Entries | Where-Object FullName -eq 'data.zip'
     $inner = New-Object IO.Compression.ZipArchive($dataEntry.Open())
     try { $inner.Entries | Select-Object FullName } finally { $inner.Dispose() }
   } finally { $outer.Dispose() }
   ```
   Expected: `data.zip` contains only files from `%ProgramData%\Cendoryx\data\`, never
   `maps\` or any `.pmtiles`. Record `backup_contains_maps = no` and the archive size, and
   compare it with a backup taken on a machine without the package.

## 3. Upgrade persistence

1. Record the package hash before the upgrade:
   ```powershell
   (Get-FileHash 'C:\ProgramData\Cendoryx\maps\basemap.pmtiles' -Algorithm SHA256).Hash
   ```
2. Run the MSI upgrade from version N to N+1 (the updater or the MSI itself).
3. After the upgrade:
   ```powershell
   (Get-FileHash 'C:\ProgramData\Cendoryx\maps\basemap.pmtiles' -Algorithm SHA256).Hash
   Select-String -Path 'C:\ProgramData\Cendoryx\cendoryx.conf' -Pattern '^CENDORYX_MAP_DIR='
   # signed in to the dashboard:
   Invoke-RestMethod 'http://127.0.0.1:8080/v1/maps/config' -WebSession $session
   ```
   Expected: the hash is unchanged, the conf still names the maps dir, and the config state
   is `ready`. Also confirm enrollment and a v1/v2 license still behave as before the upgrade.

## 4. Performance measurements

Two modes, same harness. The **remote** mode measures the already-running staging
installation and mocks nothing; the **fixture** mode (the default, no `--base-url`) starts
the local synthetic package for offline checks.

```powershell
cd web
# Against the running staging dashboard. The cookie comes from an environment variable so
# the secret never lands in shell history, argv or a log: only its NAME is printed.
$env:CENDORYX_SESSION_COOKIE = 'cendoryx_session=<value from the signed-in browser>'
node dev/map-perf-benchmark.cjs --base-url https://mdm.staging.example --runs 5 --json > ..\..\perf-staging.json
Remove-Item Env:CENDORYX_SESSION_COOKIE
```

The harness records, with no hardcoded budget:

- `map_config`: the `/v1/maps/config` answer the installation actually serves (never assumed),
- `range_initial` / `range_zoom`: HTTP requests and bytes served with 206 for the archive,
- `load_ms`: map creation to `load`,
- `fit_bounds_ms`,
- `frames_2d_ms` / `frames_3d_ms`: median, p95 and max frame durations sampled while clicking
  the map's real 3D button (`toggle_via_ui` says whether that control was available),
- `heap_before_bytes` / `heap_after_bytes` (when the browser exposes `performance.memory`).

Run it once with a z14 candidate package and once with a z15 candidate, and cross-check the
Range bytes against the server log (`/v1/maps/tiles.pmtiles` 206 responses).

## 5. The maxzoom decision gate

Set `maxzoom` only when all of the following are recorded:

- [ ] z14 and z15 numbers from the same machine and package (bytes at initial load and
      while zooming, load time, frame durations, heap).
- [ ] MSI file list contains no map assets; package and backup sizes recorded.
- [ ] Upgrade keeps the package (matching hash) and `/v1/maps/config` reports `ready`.
- [ ] Backup archive does not contain the package.
- [ ] Reviewer sign-off on the chosen `maxzoom` and the default 3D extrusion setting.

Until every box has a real number, the limit stays at its conservative default.

## Boundaries for an agent working in this repo

An agent may prepare the harness and this runbook, and run the non-destructive local parts.
It must not build an MSI, install the national package, or touch a live server: those need
the staging VM, the real package, and separate approval.
