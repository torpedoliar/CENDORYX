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
- [Audit terakhir](docs/audits/2026-11-20-audit.md) — temuan & perbaikan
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
├── proto/            # kontrak rujukan Protobuf v1 (wire saat ini JSON; belum ada codegen, ADR 0003)
├── server/           # ✅ Go API: RLS per tenant, login + 2FA opsional, perintah, policy, enrollment mTLS, lisensi, alert
│   └── cmd/central/  # ✅ otoritas lisensi pusat (token operator wajib)
├── web/              # ✅ dashboard React: mode live (API) dan mode demo berlabel sampel
├── agent-android/    # ✅ agent Kotlin Device Owner (pra-pilot; teruji di emulator + Zebra TC22)
├── agent-windows/    # ⏳ awal — program konsol Go (belum Windows Service)
├── deploy/           # ✅ compose produksi satu host (listener mTLS untuk perangkat)
└── docs/
```

## Status (2026-11-20)
**Pra-pilot.** Server, dashboard, dan agent Android berjalan end-to-end di lingkungan pengembangan dan di satu Zebra TC22 fisik; belum pernah berjalan di jaringan pabrik pelanggan. Ringkasan jujur ada di [PRODUCT.md](PRODUCT.md) (Truth constraints) dan [audit 2026-11-20](docs/audits/2026-11-20-audit.md).

`Cendoryx-Mockup.html` di root adalah build mandiri dashboard (`pnpm build:file` di `web/`) dalam mode demo dengan data contoh; file ini di-gitignore. Mockup yang disetujui 2026-10-31 disimpan sebagai `Cendoryx-Mockup.approved-2026-10-31.html`.

## Deployment
Lihat `deploy/compose.prod.yml` dan `deploy/.env.example`. Perangkat terhubung ke listener mTLS terpisah (port 8443) yang membutuhkan materi CA di `deploy/tls/` sebelum `docker compose up` (lihat [runbook CA](docs/runbooks/ca-backup-and-rotation.md)).
## Menjalankan dashboard
```
cd web
pnpm install
pnpm dev          # http://localhost:5173 (biarkan terminal terbuka)
pnpm build:file   # atau: satu file HTML mandiri di web/dist-file/
```
