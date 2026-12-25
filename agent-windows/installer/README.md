# Cendoryx Agent Windows — MSI installer

Packages the Go-built agent (`../cendoryx-agent-windows.exe`) into a per-machine MSI under
`Program Files\Cendoryx Agent` and registers the auto-start Windows Service `CendoryxAgent`
(LocalSystem). The installer source is the single `agent.wxs`.

## Build

Prerequisites: Go, and the WiX **v4** line (`dotnet tool install --global wix --version 4.0.5`).
WiX v5+ requires accepting a maintenance-fee EULA, so this project pins v4.

```bash
# from agent-windows/
GOOS=windows GOARCH=amd64 go build -trimpath -o cendoryx-agent-windows.exe .
cd installer
wix build -arch x64 agent.wxs -o cendoryx-agent-<version>-x64.msi
```

`-arch x64` is required (`agent.wxs` refuses any other architecture). Check the package sources with
`powershell -File deploy/windows/test/check-msi.ps1` from the repository root (CI runs it).

The MSI is git-ignored build output. The binary and the MSI are **unsigned**;
sign both (Authenticode) before distributing.

## Install and enroll (elevated console)

```powershell
msiexec /i cendoryx-agent-<version>-x64.msi /qn | Out-Null
& "C:\Program Files\Cendoryx Agent\cendoryx-agent-windows.exe" enroll `
    -server https://mdm.example:8443 -token <one-time token> -pin <base64 SPKI of the Agent Server CA>
```

- The service starts at install and waits until `enroll` has written
  `%ProgramData%\Cendoryx\agent-state.json` (restricted to SYSTEM and Administrators).
- `-server` is the **device listener** (port 8443 in the compose deployment), not the dashboard.
- `-pin` takes the same value as `server_spki_pins` in the Android QR payload. `-system-trust`
  uses the Windows certificate store instead; plain `http://` is refused unless
  `-allow-insecure-http` (lab only).
- The agent sends a CSR at enrollment: with a Device Issuing CA the server answers with a client
  certificate (mTLS, renewed a week before expiry); without one it falls back to a bearer.
- Logs: `%ProgramData%\Cendoryx\agent.log`.

## What the commands do

| Command | Windows action | Acked `succeeded` only when |
|---|---|---|
| `message` | message box on the console user's desktop (`WTSSendMessage`) | a user is signed in and the box was shown |
| `lock` | disconnects the console session (back to the sign-in screen) | the session was disconnected |
| `reboot` | `shutdown /r /t 30` with a visible reason | the restart was scheduled |
| anything else | not supported | never (acked `failed` with the reason) |

Not done yet: AppLocker, DNS filter, USB control, software deploy, remote desktop, key
attestation (the key is software-held; the server records it as `software`).
