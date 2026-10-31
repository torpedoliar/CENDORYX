# Cendoryx

> **Control with Confidence**

Cendoryx adalah platform **Mobile Device Management (MDM)** untuk perangkat milik perusahaan,
dengan fokus utama **lingkungan pabrik** (perangkat rugged Zebra & Honeywell) namun tetap
**universal** untuk semua merek Android (8.0+) dan Windows 10/11 Pro.

Tersedia dalam dua mode deployment dengan satu codebase:
- **Cendoryx Cloud** — SaaS multi-tenant, dihosting di Indonesia.
- **Cendoryx On-Premises** — diinstal di server pelanggan, bisa berjalan 100% offline.

## Dokumentasi
- [PRODUCT.md](PRODUCT.md) — ringkasan produk, pengguna, dan batas kebenaran
- [DESIGN.md](DESIGN.md) — kontrak visual ringkas
- [Audit terakhir](docs/audits/2026-10-31-audit.md) — temuan & perbaikan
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
├── proto/            # ✅ kontrak Protobuf v1 (belum ada codegen)
├── server/           # ✅ Go: skema tenant-safe, login+2FA, throttling, baca perangkat (belum ada operasi tulis)
├── web/              # ✅ mockup dashboard React (data contoh)
├── agent-android/    # ⏳ rencana — agent Kotlin (Device Owner)
├── agent-windows/    # ⏳ rencana — agent Go (Windows Service)
├── portal/           # ⏳ rencana — portal pusat: billing, lisensi, partner
├── deploy/           # ⏳ rencana — Helm/installer on-prem (dev compose ada di server/)
└── docs/
```

## Backend (fondasi)
`server/` belum siap produksi. Ada `/healthz`, `/readyz`, dan **API demo baca** `GET /v1/devices` yang hanya aktif dengan flag + bind loopback + tenant dari konfigurasi (tanpa autentikasi). Ada juga mode **terautentikasi**: login password + TOTP, sesi server-side, RBAC, serta pembatasan login (kunci bertahap per alamat + kuota per klien); tenant diambil dari sesi, bukan dari klien (ADR 0019, 0020). Dashboard menampilkan data nyata bila dibuka dengan `?api=…` (masih memakai halaman login demo, belum tersambung ke `/v1/auth/*`). Lihat [ADR 0017](docs/decisions/0017-backend-foundation.md), [ADR 0018](docs/decisions/0018-first-vertical-slice.md), [ADR 0019](docs/decisions/0019-admin-authentication.md), [ADR 0020](docs/decisions/0020-login-throttling.md).

## Status
**Fase D — Mockup Frontend.** Selesai: shell aplikasi, **Overview**, **Devices** (daftar & detail), **Custody Report**, **Kiosk Builder**, **Agent simulator** (Shift Login di perangkat), **Enrollment**, **Policies**, **Operators & Shifts**, **Apps**, **Rilis APK**, **Alerts**, **Settings**, **Web filter**, **Reports**, **Audit log**, dan demo **Login + 2FA** — 16 rute, semuanya frontend-only.
Buka `Cendoryx-Mockup.html` (dibuat dengan `pnpm build:file` di folder `web/`).

## Menjalankan dashboard (mockup)
```
cd web
pnpm install
pnpm dev          # http://localhost:5173 (biarkan terminal terbuka)
pnpm build:file   # atau: satu file HTML mandiri di web/dist-file/
```
