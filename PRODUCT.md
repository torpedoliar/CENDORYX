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
- The dashboard in `web/` is a **clickable mockup with sample data**: no authentication, no persistence, no device communication.
- `server/` is a **foundation plus one demo read endpoint**: health/readiness, a v1 protobuf contract, a tenant-safe schema, and `GET /v1/devices` that only runs with an explicit flag, a loopback bind and a server-configured tenant. Authentication (argon2id + TOTP, server-side sessions, role-based access) exists for reading devices; there is still **no write path and no agent**, and the dashboard login screen is not yet wired to it.
- The Devices screen can read that endpoint (`?api=…`) but falls back to sample data; never present the demo API as production or as multi-tenant-safe.
- Never describe the mockup as a working MDM.

## Where the truth lives
[vision](docs/vision.md) · [architecture](docs/architecture.md) · [domain glossary](docs/glossary.md) · [decisions](docs/decisions/README.md) · [roadmap](docs/roadmap.md) · [API contract](docs/api-contract.md)
