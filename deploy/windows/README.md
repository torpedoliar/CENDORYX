# Cendoryx Server on Windows

`cendoryx-server-<version>-x64.msi` installs everything one server needs: `cendoryx.exe`
with the dashboard embedded, `cendoryx-admin.exe`, a private PostgreSQL 16 and the
setup scripts. Nothing is downloaded during the install.

## Install

Double-click the MSI. The **Network** page asks for the dashboard port, the device port
and the proxy address. Any free ports work, and Cendoryx uses whatever you enter there: the
bootstrap file, the firewall rules and the services all follow it. **Next** checks both
ports on this server. A port that Windows reserved (Hyper-V, WSL 2 and Docker Desktop
reserve blocks of ports at boot) or that another program uses is refused with the reason
and a free port to use instead. On a first install the page opens with 8080/8443, or with
free ports when those cannot be used. The private database picks its own free port
(54329 or the next free one).

Quiet install, from an elevated prompt:

```powershell
msiexec /i cendoryx-server-0.2.0-x64.msi PROXYIP=10.0.0.2 DASHBOARDPORT=8080 AGENTPORT=8443 /qn /l*v install.log
```

| Property | Default | Meaning |
|---|---|---|
| `PROXYIP` | empty | Address of the reverse proxy. The firewall rules admit only it; empty means the local subnet. |
| `DASHBOARDPORT` | 8080 | Dashboard and API port. |
| `AGENTPORT` | 8443 | Device (mTLS) port. |

The chosen values are recorded in `HKLM\SOFTWARE\Cendoryx\Server`. An upgrade or a
reinstall without these properties keeps them; giving a property changes it (the
bootstrap file and firewall follow). A quiet install checks the ports the same way and
stops with the reason before anything else is set up.

The reverse proxy must forward to the ports chosen here.

The install log ends with a `SETUP REQUIRED` line naming the restricted file that holds the one-time code; the code itself is never logged. The same line is in
`%ProgramData%\Cendoryx\logs\setup.log`. Open the dashboard and enter that code in the
setup wizard. No file has to be edited afterwards.

## What is where

| Item | Location |
|---|---|
| Programs | `C:\Program Files\Cendoryx\` |
| Bootstrap file | `%ProgramData%\Cendoryx\cendoryx.conf` |
| Data (PKI, files) | `%ProgramData%\Cendoryx\data\` |
| Database cluster | `%ProgramData%\Cendoryx\pgdata\` (port 54329, 127.0.0.1 only) |
| Logs | `%ProgramData%\Cendoryx\logs\setup.log`, `cendoryx.log` |
| Backups | `%ProgramData%\Cendoryx\backups\` |
| Services | `Cendoryx` (`NT SERVICE\Cendoryx`, delayed start), `CendoryxPostgreSQL` (NetworkService), `CendoryxUpdater` (`LocalSystem`, loopback `127.0.0.1:18910`) |
| Updater config & state | `%ProgramData%\Cendoryx\updater.conf`, `%ProgramData%\Cendoryx\data\updater-cache\`, `updater-backups\`, `updater-logs\` |
| Scheduled task | `Cendoryx custody retention` |

## Upgrade, uninstall, backup, restore

- **Update from Dashboard (recommended):** `setup.ps1` installs the `CendoryxUpdater` Windows
  service (`%ProgramData%\Cendoryx\updater.conf`, wired automatically into `cendoryx.conf`).
  In the dashboard (**Instance settings → Updates**), admins can trigger a **1-click online
  update** (or schedule a daily maintenance window) or **upload an offline signed bundle**
  (`.tar.gz` / `.zip` targeting `windows-x64` for air-gapped hosts):
  1. `CendoryxUpdater` verifies the Ed25519 signature, SHA-256 hashes, license entitlement,
     and checks that no other `msiexec` installation is running.
  2. It writes a pre-update database dump to `%ProgramData%\Cendoryx\data\updater-backups\` and
     caches both the current (`N-1`) and new (`N`) MSIs under
     `%ProgramData%\Cendoryx\data\updater-cache\` (`cendoryx-server-<version>-x64.msi`).
  3. It persists `%ProgramData%\Cendoryx\data\updater-pending.json` and launches silent MSI
     execution: `msiexec.exe /i <cached-msi> /qn /norestart /l*v <updater-logs\msi-<run>.log>`.
     Because the MSI invokes `setup.ps1 -Mode preupgrade`, Windows services are stopped cleanly
     before files are replaced, keeping *Add/Remove Programs*, PostgreSQL 16, and
     `cendoryx-updater.exe` in sync.
  4. When `CendoryxUpdater` starts again after the MSI finishes, it runs `reconcilePending`,
     waits for `/readyz` and `/v1/version` (or inspects the MSI log status on failure), and
     records the final `succeeded` or `rolled_back` status.
- **Rollback (Dashboard or manual `msiexec`):** Click **Rollback to v\<version\>** in the
  dashboard to launch a silent `msiexec` downgrade using the cached `N-1` MSI from
  `updater-cache\` (supported because `cendoryx-server.wxs` sets `AllowDowngrades="yes"` on
  `<MajorUpgrade>`). If the dashboard is unreachable, run an elevated `msiexec` manually:

  ```powershell
  msiexec /i "%ProgramData%\Cendoryx\data\updater-cache\cendoryx-server-<prev-version>-x64.msi" /qn /l*v rollback.log
  ```

  Database migrations are expand-only and are not reverted automatically; restore a backup if a
  full database revert is required.
- Upgrade (manual CLI): install the newer MSI the same way. It writes a `cendoryx-pre-upgrade-*.zip`
  backup first. If the new version does not become ready, the MSI rolls back to the
  installed version.
- Uninstall: `msiexec /x <msi> /qn` removes the programs and keeps the database and
  `%ProgramData%\Cendoryx`, so installing again picks them up. Add `PURGE=1` to delete the
  data as well.
- Backup by hand: `powershell -File "C:\Program Files\Cendoryx\setup.ps1" -Mode backup`.
- Restore: `powershell -File "C:\Program Files\Cendoryx\setup.ps1" -Mode restore -Backup <zip>`.

## Troubleshooting

- **EDR or antivirus.** Allow `C:\Program Files\Cendoryx\` (both services and the
  PowerShell setup script that the installer runs) in the EDR/AV policy before installing.
  If an EDR blocks `cendoryx.exe`, the install fails with 1603 and the System event log
  shows event 7000 for service Cendoryx with error code 5 (access denied).
- **Install fails with 1603.** The reason is in the MSI log:
  `Get-Content install.log -Encoding Unicode | Select-String 'WixQuietExec:'`.
- **PostgreSQL does not start** ("pre-existing shared memory block is still in use" in the
  Application event log, source PostgreSQL). A postgres.exe from an earlier run is still
  alive. Setup stops those itself; if one survives, reboot.
- **Port already in use or reserved.** Another program listens on the port, or Windows
  reserved it for Hyper-V, WSL 2 or Docker Desktop (`netsh int ipv4 show excludedportrange
  protocol=tcp`). The Network page and a quiet install both refuse such a port and name a
  free one. The reserved blocks are chosen at boot and can move after a reboot, so a port
  that worked can become reserved later; the server log then says `bind: An attempt was
  made to access a socket in a way forbidden by its access permissions`. Run the MSI again
  and pick other ports (the data is kept), then point the proxy at them.

## Mengaktifkan lisensi setelah install

Release `0.2.3` embeds the authority public key at build time (`CENDORYX_EMBEDDED_LICENSE_KEYS`). For builds without an embedded key, or to add/rotate authority keys without reinstalling:

1. Append `CENDORYX_LICENSE_PUBLIC_KEY=k1:<base64>` (format `kid:base64`, comma-separated for multiple keys from License Server `GET /v1/authority-keys`) to `%ProgramData%\Cendoryx\cendoryx.conf` (default `C:\ProgramData\Cendoryx\cendoryx.conf`).
2. Restart the service from an elevated prompt: `Restart-Service Cendoryx`.
3. Verify `%ProgramData%\Cendoryx\logs\cendoryx.log` logs `"license verification enabled"` and the Dashboard **Settings → License** card displays the activation form.

Subsequent releases embed the authority keys at build time (`CENDORYX_EMBEDDED_LICENSE_KEYS`).
