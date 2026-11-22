# Cendoryx Server on Windows

`cendoryx-server-<version>-x64.msi` installs everything one server needs: `cendoryx.exe`
with the dashboard embedded, `cendoryx-admin.exe`, a private PostgreSQL 16 and the
setup scripts. Nothing is downloaded during the install.

## Install

From an elevated prompt:

```powershell
msiexec /i cendoryx-server-0.2.0-x64.msi PROXYIP=10.0.0.2 /qn /l*v install.log
```

| Property | Default | Meaning |
|---|---|---|
| `PROXYIP` | empty | Address of the reverse proxy. The firewall rules admit only it; empty means the local subnet. |
| `DASHBOARDPORT` | 8080 | Dashboard and API port. |
| `AGENTPORT` | 8443 | Device (mTLS) port. |

The install log ends with `SETUP CODE for the dashboard wizard: ...`. The same line is in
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
| Services | `Cendoryx` (`NT SERVICE\Cendoryx`, delayed start), `CendoryxPostgreSQL` (NetworkService) |
| Scheduled task | `Cendoryx custody retention` |

## Upgrade, uninstall, backup, restore

- Upgrade: install the newer MSI the same way. It writes a `cendoryx-pre-upgrade-*.zip`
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
- **Port already in use or reserved.** Another program listens on 8080, 8443 or 54329, or
  Windows reserved the port for Hyper-V, WSL 2 or Docker Desktop. Reserved ports show up in
  `netsh int ipv4 show excludedportrange protocol=tcp`; the server log then says
  `bind: An attempt was made to access a socket in a way forbidden by its access
  permissions`, and setup stops before installing with "Windows reserves port(s)". The
  reserved blocks are chosen at boot and can move after a reboot. Install with other
  `DASHBOARDPORT`/`AGENTPORT` values, or do not run Hyper-V/WSL/Docker on the server.
