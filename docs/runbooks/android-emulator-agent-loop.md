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
- Server pinning (ADR 0042) and mTLS device identity (ADR 0032 §1–3, ADR 0043) are implemented
  and proven end-to-end on the TC22, including attested enrollment and forced rekey; the
  remaining gaps are recorded in the attestation/rekey sections above (no attestation CRL
  check, renewed keys are not attested, bearer sunset is structural rather than a flag).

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
12 checks, `failures: 0` — device enrolled, credential `mtls-cert`, revocation noticed.
**Honest correction (2026-11-04):** in those runs the "heartbeat landed over mTLS" check was
vacuous — `EnrollDevice` stamps `last_seen_at` itself, so `last_seen_at IS NOT NULL` proved
nothing, and the device-side mTLS heartbeat had **never actually worked**. The check now
compares `last_seen_at > enrolled_at`, and four real agent bugs had to be fixed before a
device mTLS heartbeat genuinely landed (see the attestation section below).

## Device attestation with the Google roots (ADR 0032 §1–2)

When `CENDORYX_ATTESTATION_ROOTS` points at a PEM bundle, the API answers
`POST /v1/agent/enroll/begin` with `attestation_required=true`; the agent asks for the nonce,
generates its Keystore key with `setAttestationChallenge`, and sends the chain with the CSR.
The server consumes the nonce, verifies the chain against the roots, checks the attested key
matches the CSR, and records the verified facts (`attestation`, `key_security_level`) on the
credential — overriding whatever the client claimed.

`server/dev/tls/attestation-roots.pem` holds the two roots Google currently publishes for
trust anchors (RSA 2022–2042 and the ECDSA "Key Attestation CA1" 2025–2035); the bundle is
deliberately **not** committed (the whole `dev/tls/` directory is gitignored because of the
dev keys), so a fresh clone must fetch the two certificates from Google's key-attestation
page before the attestation checks can run — without the file the harness prints
`attestation roots: absent` and the server ignores chains, exactly as before. Production must
refresh this bundle from Google's page (or the JSON endpoint) and eventually check the
revocation status list — the verifier does **not** do CRL checking yet.

The harness enables attestation whenever the bundle exists and asserts on the device run:

- the enrolled credential carries `attestation` with a secure-hardware level
  (`trusted_environment`/`strong_box`) **and** `verified_boot_state = 0`;
- `key_security_level` equals the verified level (the verified attestation wins over claims).

## Kiosk single-app hold (ADR 0041 + agent-v1 kiosk UX)

The kiosk rule always sets the lock-task allowlist; with **exactly one** allowlisted package
the agent now also holds the user inside it: it launches that app with
`ActivityOptions.setLockTaskEnabled(true)` (API 28+; the intent carries
`FLAG_ACTIVITY_NEW_TASK` because the applier runs in a background context). Clearing the
allowlist makes the system exit lock task by itself — no admin stop exists or is needed.
A target that is not installed reports the rule FAILED instead of a half-applied state.

The harness publishes a v2 policy pinning `id.cendoryx.agent`, asserts
`dumpsys activity activities` reports `mLockTaskModeState=LOCKED`, then a v3 with an empty
allowlist and asserts the mode returns to `NONE` (2026-11-04, physical TC22).

## Doorbell long-poll + outbox (ADR 0031, agent-v1 §5/§8, ADR 0044)

The mTLS harness now also proves the doorbell and the event pipeline on the device:

- after the enrolled device's first sync it **holds a long-poll** (`POST /v1/agent/signal`,
  hold starting at 60 s and growing to 270 s on success); the harness dispatches a `message`
  command while the device holds and asserts the command reaches `succeeded` within a
  minute — measured **3 s** on the TC22 (2026-11-04);
- the applied policy lands in `device_event` as a `policy_applied` event **exactly once**
  (the server's `UNIQUE (tenant_id, device_id, client_event_id)` makes replays
  `DUPLICATE`; unit + integration tests cover accepted/duplicate/retry/rejected);
- the agent's outbox is an append-only JSONL file encrypted with its own Keystore AES key,
  atomically rewritten on ack, sequence derived from the file so a crash never skips one;
- the run's revocation step waits for the held long-poll to end (at most the remaining
  hold) — the accepted latency of a best-effort doorbell.

Verified result on 2026-11-04 with the physical **Zebra TC22**: **25 checks, `failures: 0`**
including the doorbell latency and the event assertions.

## Forced rekey (ADR 0032 §3)

Renewal normally waits for 2/3 of the 30-day certificate life, which no test wants to wait
for. The debug build (only the debug APK carries the receiver) accepts
`id.cendoryx.agent.DEBUG_FORCE_RENEW`, which requests one rekey on the next sync pass; the
agent builds the next key under the spare alias, installs the new certificate there, switches
the active alias, and only then deletes the old key — a failed renewal leaves the working
identity untouched. The harness asserts the public key hash changed, the previous credential
is revoked, exactly one live credential remains, and the device still heartbeats over mTLS
afterwards.

The renewed key **is attested** (2026-11-04): the agent asks
`POST /v1/agent/credentials/renew/begin` for a single-use device nonce (10 minutes, bound to
the device), generates the spare key with it as the attestation challenge, and sends chain +
nonce with the CSR. The server consumes the nonce and verifies the chain BEFORE the old
credential is revoked — a refused attestation leaves the working identity untouched. The
harness asserts the renewed credential carries `trusted_environment`/`strong_box` and that
the nonce was consumed. Google's attestation status list (revoked/suspended serials) is
checked at every verified attestation: load it from
`CENDORYX_ATTESTATION_STATUS_FILE`/`_URL`, with `CENDORYX_ATTESTATION_STATUS_MODE=warn`
(default; stale snapshot must not lock a fleet out) or `enforce`.

Verified result on 2026-11-04 with the physical **Zebra TC22**: **22 checks, `failures: 0`**
— host CSR → mTLS heartbeat → renewal → revocation, device attested enrollment
(`trusted_environment`, verified boot), a real mTLS heartbeat (`last_seen_at > enrolled_at`),
forced rekey with a **different public key** and the previous credential revoked, and a
heartbeat over the renewed identity.

Getting there surfaced (and fixed) four agent bugs that earlier runs had missed:

1. the enroll response parser refused the certificate-only shape (`credential: ""` plus a
   certificate), so the agent kept its token and re-enrolled in a loop — the server rotated
   the credential four times in sixteen seconds while the agent believed nothing happened;
2. `PinnedTrust.checkClientTrusted` threw for the agent's own mTLS chain — Android validates
   the local client chain through that callback, so every client-cert handshake aborted
   (the server logged `TLS handshake error … EOF`);
3. the Keystore key restricted digests to SHA-256, but Conscrypt signs the TLS
   `CertificateVerify` via `NONEwithECDSA` — `KeyStoreException "Incompatible digest"` killed
   every handshake; the key now allows `DIGEST_NONE` + SHA-256/384/512/1 (with no
   `setDigests` at all this Keymaster authorizes NONE only, which then broke the SHA-256 CSR
   — both variants were reproduced on the TC22);
4. `AgentStateMachine.normalize` treated an ENROLLED credential with an empty secret as
   corruption and forced re-enroll; an empty secret next to a certificate is the legitimate
   certificate-only shape, so only a missing device id still fails closed.
