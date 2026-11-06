# Cendoryx Agent Windows — MSI installer (row 36)

Packages the Go-built agent (`../cendoryx-agent-windows.exe`) into a per-machine MSI under
`Program Files\Cendoryx Agent`. This is the honest MVP: it installs the binary and nothing
else — service registration and an enrollment UX are separate, later items. There are no
third-party dependencies to author; the installer source is the single `agent.wxs`.

## Build

Prerequisites: Go, and the WiX **v4** line (`dotnet tool install --global wix --version 4.0.5`).
WiX v5+ requires accepting a maintenance-fee EULA, so this project pins v4.

```bash
# from agent-windows/
go build -o cendoryx-agent-windows.exe .
cd installer
wix build agent.wxs -o cendoryx-agent.msi
```

`cendoryx-agent.msi` is git-ignored build output; the source of truth is `agent.wxs`.

## Install / upgrade

- Install: `msiexec /i cendoryx-agent.msi /qn` (per-machine, requires an elevated console).
- The `MajorUpgrade` rule means a later build with a bumped `Version` performs an upgrade.
- The agent binary is then at `C:\Program Files\Cendoryx Agent\cendoryx-agent-windows.exe`;
  run it with `enroll` then `run` (see `../main.go`).