# Cendoryx

> **Control with Confidence**

Cendoryx adalah platform **Mobile Device Management (MDM)** untuk perangkat milik perusahaan,
dengan fokus utama **lingkungan pabrik** (perangkat rugged Zebra & Honeywell) namun tetap
**universal** untuk semua merek Android (8.0+) dan Windows 10/11 Pro.

Tersedia dalam dua mode deployment dengan satu codebase:
- **Cendoryx Cloud** — SaaS multi-tenant, dihosting di Indonesia.
- **Cendoryx On-Premises** — diinstal di server pelanggan, bisa berjalan 100% offline.

## Dokumentasi
- [**Panduan Cepat Deployment Produksi (Indonesia)**](docs/quick-start-id.md) — alur end-to-end instalasi native, firewall, wizard setup, APK agen, kebijakan, enroll Android/Windows, hingga backup off-host
- [Panduan Installer Linux](deploy/linux/README.md) · [Panduan Installer Windows MSI](deploy/windows/README.md) · [Contoh Caddyfile](deploy/caddy/Caddyfile.example)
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
- [Lingkungan Development & Lab Lokal](docs/dev-environment.md)
- [Design System v1.0 — patokan desain](docs/design/design-system.md) · [style tile (HTML)](docs/design/reference/style-tile-v1.0.html)

## Struktur repo
```
cendoryx/
├── proto/            # kontrak rujukan Protobuf v1 (wire saat ini JSON; ADR 0003)
├── server/           # Go API: PostgreSQL 16 + RLS, auth + TOTP 2FA opsional, setup wizard, managed PKI,
│                     #         mTLS perangkat, katalog APK, remote view WebSocket, backup, updater
│   ├── cmd/central/  # otoritas lisensi pusat (License Server)
│   └── cmd/updater/  # layanan updater transaksional (native & Docker sidecar)
├── web/              # dashboard React (di-embed ke binary server; mendukung mode live & demo)
├── agent-android/    # agent Kotlin Device Owner (enrollment QR/ADB + mTLS, kebijakan, kiosk, DNS filter, shift, remote view)
├── agent-windows/    # agent Windows Go Service (cendoryx-agent-windows.exe + WiX MSI; enrollment mTLS + SPKI pin, heartbeat, perintah dasar)
├── deploy/           # installer native produksi (linux/install.sh, windows/setup.ps1 + MSI), contoh Caddy,
│                     # serta compose.prod.yml (khusus developer / lab lokal)
└── docs/
```

## Jalur Deployment

### Pelanggan Produksi (Direkomendasikan): Installer Native
Gunakan installer native untuk mendapatkan managed PKI (`CENDORYX_DATA_DIR`), wizard setup pertama, backup terenkripsi dari UI, dan pembaruan transaksional satu-klik:
- **Panduan end-to-end:** [docs/quick-start-id.md](docs/quick-start-id.md)
- **Linux (`systemd` + `install.sh`):** [deploy/linux/README.md](deploy/linux/README.md)
- **Windows Server (MSI + `setup.ps1`):** [deploy/windows/README.md](deploy/windows/README.md)
- **Reverse proxy HTTPS dashboard (`:8080` -> `:443`):** [deploy/caddy/Caddyfile.example](deploy/caddy/Caddyfile.example) (jalur agen `:8443` tetap langsung ke host / L4 passthrough tanpa terminasi TLS di proxy)

### Developer / Lab Lokal: Docker Compose
`deploy/compose.prod.yml` dan `deploy/.env.example` ditujukan **khusus untuk developer dan lab lokal** (bukan untuk deployment produksi pelanggan: wizard `/setup` tidak aktif tanpa `CENDORYX_DATA_DIR`, Backup UI butuh `pg_dump` di luar container `api`, dan pembaruan satu-klik membutuhkan registry publik / manifest bertanda tangan). Lihat [docs/dev-environment.md](docs/dev-environment.md) dan [runbook CA](docs/runbooks/ca-backup-and-rotation.md).

## Menjalankan dashboard (Development)
```
cd web
pnpm install
pnpm dev          # http://localhost:5173 (biarkan terminal terbuka)
pnpm build:file   # atau: satu file HTML mandiri di web/dist-file/
```
