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
- **Port already in use or reserved.** Another program listens on the port, or Windows
  reserved it for Hyper-V, WSL 2 or Docker Desktop (`netsh int ipv4 show excludedportrange
  protocol=tcp`). The Network page and a quiet install both refuse such a port and name a
  free one. The reserved blocks are chosen at boot and can move after a reboot, so a port
  that worked can become reserved later; the server log then says `bind: An attempt was
  made to access a socket in a way forbidden by its access permissions`. Run the MSI again
  and pick other ports (the data is kept), then point the proxy at them.
