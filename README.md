# Cendoryx

> **Control with Confidence**

Cendoryx adalah platform **Mobile Device Management (MDM)** untuk perangkat milik perusahaan,
dengan fokus utama **lingkungan pabrik** (perangkat rugged Zebra & Honeywell) namun tetap
**universal** untuk semua merek Android (8.0+) dan Windows 10/11 Pro.

Tersedia dalam dua mode deployment dengan satu codebase:
- **Cendoryx Cloud** — SaaS multi-tenant, dihosting di Indonesia.
- **Cendoryx On-Premises** — diinstal di server pelanggan, bisa berjalan 100% offline.

## Dokumentasi
- [Log Brainstorming](docs/brainstorming-log.md) — ringkasan semua keputusan
- [Visi & Ruang Lingkup](docs/vision.md)
- [Arsitektur & Tech Stack](docs/architecture.md)
- [Edisi & Lisensi](docs/editions.md)
- [Glosarium Domain](docs/glossary.md)
- [Roadmap](docs/roadmap.md)
- [Pertanyaan Terbuka](docs/open-questions.md)
- [Architecture Decision Records](docs/decisions/README.md)
- [Lingkungan Development](docs/dev-environment.md)
- [Design System v1.0 — patokan desain](docs/design/design-system.md) · [style tile (HTML)](docs/design/reference/style-tile-v1.0.html)

## Struktur repo
```
cendoryx/
├── proto/            # Kontrak API (Protobuf) — sumber kebenaran bersama
├── server/           # Backend Go (API, scheduler, license, gateway agent)
├── web/              # Dashboard React (di-embed ke binary server)
├── agent-android/    # Agent Kotlin (Device Owner)
├── agent-windows/    # Agent Go (Windows Service) + installer MSI
├── portal/           # Portal pusat: billing, license server, partner (fase akhir)
├── deploy/           # Docker Compose, Helm chart, installer on-prem
└── docs/
```

## Backend (fondasi)
`server/` berisi proses Go yang **belum siap produksi**: hanya `/healthz` (200) dan `/readyz` (503). Kontrak ada di `proto/cendoryx/v1/`, skema tenant-safe di `server/migrations/`. Lihat [ADR 0017](docs/decisions/0017-backend-foundation.md).

## Status
**Fase D — Mockup Frontend.** Selesai: shell aplikasi, **Overview**, **Devices** (daftar & detail), **Custody Report**, **Kiosk Builder**, **Agent simulator** (Shift Login di perangkat), **Enrollment**, **Policies**, **Operators & Shifts**, **Apps**, **Rilis APK**, **Alerts**, **Settings**, dan demo **Login + 2FA** (semuanya frontend-only).
Buka `Cendoryx-Mockup.html` (dibuat dengan `pnpm build:file` di folder `web/`).

## Menjalankan dashboard (mockup)
```
cd web
pnpm install
pnpm dev          # http://localhost:5173 (biarkan terminal terbuka)
pnpm build:file   # atau: satu file HTML mandiri di web/dist-file/
```
