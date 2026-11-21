# PRODUCT — Cendoryx

> Control with Confidence

## What it is
Cendoryx is a Mobile Device Management platform for **corporate-owned** Android handhelds and Windows endpoints, built factory-first but sold to any organisation that hands out shared devices: warehouses, logistics, retail, healthcare, field service.

Two deployments from one codebase: **Cendoryx Cloud** (multi-tenant SaaS, hosted in Indonesia) and **Cendoryx On-Premises** (customer server, able to run fully offline).

## Who it serves
| Person | Context | Needs |
|---|---|---|
| IT admin | Desktop, many devices | Dense tables, bulk actions, fast search, policy authoring |
| Supervisor / operator manager | Desktop or tablet | Shift reports, custody ("who held this device?"), lost-device tracing |
| Factory operator | Rugged handheld, gloves, bright floor | Large targets, high contrast, scan-first login, three-channel feedback |

## Differentiators
1. **Shift Mode** — operator login by Employee ID, one device per operator per shift, custody history. Anonymous mode for groups that reject named logins.
2. **Zebra & Honeywell knowledge, universal core** — core features use standard Android APIs; vendor depth (OEMConfig, StageNow, DataWedge) is additive, never required.
3. **Offline-capable on-prem** — fonts, maps, licensing and operator validation work without internet.
4. **Rilis APK terkendali** — signed, verified releases, pilot/stable channels, maintenance-window rollout.

## Non-goals (for now)
iOS/macOS, BYOD/work profile, external integrations (AD/ERP), public API, native Windows OMA-DM.

## Truth constraints
_Updated 2026-11-20 (see [audit](docs/audits/2026-11-20-audit.md))._
- **Pre-pilot, not production.** The parts below run end to end in development and on one physical Zebra TC22; they have not run on a customer's factory network.
- `server/` is a working API: tenant isolation with forced row-level security, sign-in (argon2id, optional per-account TOTP, server-side sessions, roles), about 25 audited write routes (commands, policies, enrollment, operators, apps, files, settings), device enrollment with mTLS + Android key attestation, long-poll doorbell, licensing with seats, and Email/Telegram alerts.
- `agent-android/` is a Device Owner agent: enrollment, heartbeat, policy enforcement per rule (including an app blocklist), commands (lock, reboot, ring, message, remote wipe without an operator, reset screen lock, install/uninstall, file push), kiosk with an admin exit PIN, DNS web filter, location, scan-first Shift Mode check-in. Remote view and OEMConfig are not done; remote wipe has not been run on a physical device yet.
- `agent-windows/` is an early Windows Service (enroll with mTLS, heartbeat, message, lock, reboot); no AppLocker, DNS filter, USB control or software deploy yet, and the binary/MSI are unsigned.
- The dashboard in `web/` runs in two modes: **live** when served with the API (same origin or `?api=…`), and **demo** with labelled sample data when opened as the standalone file. Several screens are still partly sample even in live mode; they carry a sample badge. Never present sample numbers as live data.
- The wire format is hand-written JSON, not protobuf (ADR 0003 partly revised); `proto/` is a reference model.
- Never describe Cendoryx as production-ready MDM until a pilot has run.

## Where the truth lives
[vision](docs/vision.md) · [architecture](docs/architecture.md) · [domain glossary](docs/glossary.md) · [decisions](docs/decisions/README.md) · [roadmap](docs/roadmap.md) · [API contract](docs/api-contract.md)
