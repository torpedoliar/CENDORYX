# Emulator agent loop proof (A/B/C)

Harness: [e2e-emulator.ps1](../../server/dev/e2e-emulator.ps1).

## Preconditions

- PostgreSQL dev compose is healthy, schema migrations through `0011_policy_version_seen.sql` and `dev/app-role.sql` are applied.
- Authenticated API is built from the current checkout and listens on `0.0.0.0:18778`; the AVD accesses it through `10.0.2.2:18778`.
- The existing `Pixel_9_Pro_XL` AVD (`emulator-5554`) is booted, the debug APK is installed, and `CendoryxAdminReceiver` is Device Owner.
- The debug-only provisioning receiver is not included in release builds. It injects the same extras consumed by `Provisioning.accept`; it does not replace QR provisioning in production.

## Run

From `server/`, execute:

```powershell
pwsh -File dev/e2e-emulator.ps1
```

The harness creates a temporary group and published version-1 probe policy, issues a single-use enrollment token, injects it through the debug receiver, waits for WorkManager, dispatches a message command, and deletes its temporary server rows and local debug credential in `finally`.

## Verified result

The successful current-checkout run on 2026-11-02 (about 20:55 Asia/Jakarta) reported 14 checks passed and `failures: 0`. The script then broadcast `DEBUG_RESET`; Postgres checks confirmed zero leftover probe groups, devices, or policies. It reported:

- enrollment: passed; agent heartbeat included battery and agent version;
- policy: the agent fetched and durably retained version `1`, then reported `policy_version_seen=1` (not `applied_policy_version`);
- single-device detail and tenant-wide command summary: HTTP `200`;
- message command: pulled, executed, and acknowledged with server status `succeeded`;
- `failures: 0`.

This proves the emulator loop, not rule enforcement. Policy `rules` are stored for later consumption but are **not applied** to Device Owner settings. The executed command was a non-destructive message; wipe/reboot/lock were not part of this run.
