# Emulator agent loop proof (policy enforcement + commands)

Harnesses: [e2e-emulator.ps1](../../server/dev/e2e-emulator.ps1) (policy enforcement, lock, message, reboot, idempotency, 401), [e2e-emulator-wipe.ps1](../../server/dev/e2e-emulator-wipe.ps1) (wipe on a separate AVD), and [e2e-emulator-tls.ps1](../../server/dev/e2e-emulator-tls.ps1) (SPKI pinning of the agent transport).

## Preconditions

- PostgreSQL dev compose is healthy, schema migrations through `0012_policy_apply.sql` and `dev/app-role.sql` are applied.
- Authenticated API is built from the current checkout and listens on `0.0.0.0:18778`; the AVD accesses it through `10.0.2.2:18778`.
- The `Pixel_9_Pro_XL` AVD (`emulator-5554`) is booted, the current debug APK is installed, and `CendoryxAdminReceiver` is Device Owner (verify with `adb shell dumpsys device_policy` before every run).
- The debug-only provisioning receiver is not included in release builds. It injects the same extras consumed by `Provisioning.accept` and triggers sync passes; it does not replace QR provisioning in production.

## Run

From `server/`, execute:

```powershell
pwsh -File dev/e2e-emulator.ps1
```

The harness creates a temporary group and a published version-1 probe policy with schema-valid rules (ADR 0041), issues a single-use enrollment token, injects it through the debug receiver, waits for the WorkManager one-shot, then:

- waits for the agent to **apply** the policy: `policy_apply_state=applied` and `applied_policy_version=1` land in the DB, and the platform record of "Device policy global restrictions" in `dumpsys user` really shows `no_camera` while v1 is in force;
- publishes version 2 through the draft/publish API (schema-valid, platform defaults restored) and waits for the agent to converge to `applied_policy_version=2`, with `no_camera` gone from the platform record;
- rejects an unknown rule (`400`, message names the rule) and shows the device detail distinguishing seen vs applied plus the per-rule report;
- dispatches `message` and `lock` (both pulled, executed, acked `succeeded`), proves command idempotency at the API (identical replay `200`, same key different payload `409`), and the identical-`401` behaviour for bad agent credentials;
- dispatches `reboot`, waits through the emulator restart, and polls **past the 5-minute claim lease**: whether the pre-reboot ack landed or not, the command reaches a final status and was dispatched exactly once (the agent re-acks from its ledger instead of rebooting twice — agent-v1 §6).

The password rule stays `numeric` in both versions on this AVD: the dev image carries a lock-screen credential, so the platform refuses to lower the quality below SOMETHING. That refusal is a real `failed` outcome the agent reports honestly (exercised by the JVM tests rather than the e2e); the numeric quality remains set on the dev AVD afterwards — a dev-image trace, not a production device.

The temporary group, policy versions, token, device and its commands/audit rows are deleted in `finally`. Nothing seeded is modified.

## Verified result (policy + commands)

Successful current-checkout run on 2026-11-03, 00:15 Asia/Jakarta: **35 checks passed, `failures: 0`** — including enforcement (`applied`/`applied_policy_version=1`, platform `no_camera` under v1, convergence to v2, camera restored), unknown-rule rejection naming the rule, `message`+`lock` `succeeded`, idempotency `200`/`409`, identical `401` bodies, and `reboot` reaching `succeeded` after the lease redelivery with exactly one dispatch audit row and Device Owner intact.

Earlier iterations of the same harness also surfaced and fixed two real findings: `setPasswordMinimumLength` ordering (fixed in `AndroidPolicyApplier`), and the reboot redelivery path (now covered by JVM tests).

## Wipe (separate AVD only)

```powershell
pwsh -File dev/e2e-emulator-wipe.ps1                     # creates its own throwaway AVD
pwsh -File dev/e2e-emulator-wipe.ps1 -AvdName <name>     # or an existing AVD whose data does not matter
```

The script boots a **separate** AVD, installs the debug APK, makes the agent Device Owner if needed, enrolls it, dispatches `wipe`, and confirms it the way an operator would: the two-dialog flow (`Confirm wipe` → `CONTINUE` → `ERASE`) driven through UI taps. It refuses to run against `Pixel_9_Pro_XL` (the main development AVD).

On this dev host only one emulator can run at a time and the installed images are `google_apis_playstore` user-builds (a fresh AVD holds adb until the on-screen RSA dialog is tapped), so the create-own-AVD path is skipped in favour of an existing separate AVD (`Medium_Phone_API_36.1`) — still never the main AVD, still no data that matters on it.

Verified result on 2026-11-03, 01:20 Asia/Jakarta: **11 checks passed, `failures: 0`** — the wipe stayed `sent` at delivery (never acked terminal before the operator decided), the ERASE tap ran `wipeData(0)`, the Device Owner was gone after the reset, and the server command ended `sent`/`succeeded` (the ack may be lost with the reset; the credential revocation then falls back to ADR 0032's 24-hour rule, exactly as ADR 0035 §4 records).

## TLS pinning (ADR 0042)

```powershell
pwsh -File dev/gen-dev-tls.ps1                    # dev CA + fullchain agent listener cert
pwsh -File dev/e2e-emulator-tls.ps1               # proof against a TLS API on 18779
```

`gen-dev-tls.ps1` prints the CA SPKI pin and `CENDORYX_TLS_CERT/KEY` env into `server/dev/tls/` (gitignored). `e2e-emulator-tls.ps1` starts a TLS API on `0.0.0.0:18779` (or reuses a live one), provisions the agent with `https://10.0.2.2:18779` + that pin, and verifies:

- enrollment and a landed heartbeat over the pinned transport;
- the served chain verifies against the dev CA;
- a **wrong pin never completes enrollment** — no device row appears for that token (no TOFU).

Verified result on 2026-11-03: **`failures: 0`**. The good-pin policy fetch round trip was additionally shown in a manual step (the harness asserts a landed heartbeat, which already runs through the same pinned transport as every subsequent agent call).

## Honest limits

- Policy `rules` enforcement is proven for the four supported rules; kiosk *hold* behaviour (startLockTask UX) is not exercised, only `setLockTaskPackages` state.
- `applied_policy_version` remains a client claim stored by the server (ADR 0041); there is no cryptographic verification of device state.
- Wipe is proven on an emulator, not on physical Zebra/Honeywell hardware; no physical device is available (open-questions A5).
- Lock/reboot/message/wipe have not been exercised on a real factory network (Doze, proxies, slow links).
- mTLS and device identity (ADR 0032 §1–3) are still unimplemented; **server pinning** (ADR 0042) is done, so the agent path is a pinned 90-day bearer credential — no longer trusting the system store — but still bearer, and the QR must carry the server pin.

## mTLS device identity (ADR 0032 §3/§5, ADR 0043)

```powershell
pwsh -File dev/e2e-emulator-mtls.ps1                      # host-only deterministic proof
pwsh -File dev/e2e-emulator-mtls.ps1 -Serial <serial>     # plus a device (AVD or a physical Zebra)
```

The harness starts the API with TLS + `CENDORYX_DEVICE_CLIENT_CA` + the Device Issuing CA
(`gen-dev-tls.ps1` now emits `dev-device-ca.pem`/key), then:

- **deterministic host proof**: a host CSR enrolls over pinned TLS, the issued client
  certificate authenticates `/v1/agent/heartbeat` over mTLS (`200`), an anonymous request is
  `401`, and after `revoked_at` is set the very next request with the same certificate is
  `401` — revocation is immediate, no CRL;
- **device proof** (`-Serial`): the agent generates its EC P-256 key in Android Keystore,
  builds the PKCS#10 CSR, enrolls with `csr_der`, the server issues the certificate, the
  agent installs it and heartbeats over mTLS; revoking it makes the agent require re-enrollment.

mTLS requests from the harness go through `dev/agentprobe` (a tiny Go client) because Windows
`curl.exe` is Schannel and refuses PEM client certificates.

Verified result on 2026-11-03 with the physical **Zebra TC22** (`-Serial 25315524700876`):
12 checks, `failures: 0` — device enrolled, credential `mtls-cert`, heartbeat landed over mTLS,
revocation noticed. Two real bugs were caught by this run and fixed: the agent sent `csr_der`
inside the nested `device` object while the server read it at top level, and the enrollment
pass kept using the revoked bearer instead of rebuilding its transport with the new certificate.
