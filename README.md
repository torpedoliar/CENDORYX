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
├── deploy/           # installer native produksi (linux/install.sh, windows/setup.ps1 + MSI), stack Docker
│                     # Compose produksi (compose.prod.yml MDM & compose.license-server.yml), skrip backup/restore/update, contoh Caddy
└── docs/
```

## Jalur Deployment

### 1. Installer Native (Linux & Windows Server)
Cocok untuk instalasi langsung di host dengan pembaruan satu-klik terintegrasi dan layanan `systemd` / Windows Service:
- **Panduan end-to-end:** [docs/quick-start-id.md](docs/quick-start-id.md)
- **Linux (`systemd` + `install.sh`):** [deploy/linux/README.md](deploy/linux/README.md)
- **Windows Server (MSI + `setup.ps1`):** [deploy/windows/README.md](deploy/windows/README.md)
- **Reverse proxy HTTPS dashboard (`:8080` -> `:443`):** [deploy/caddy/Caddyfile.example](deploy/caddy/Caddyfile.example) (jalur agen `:8443` tetap langsung ke host / L4 passthrough tanpa terminasi TLS di proxy)

### 2. Docker Compose Produksi (MDM & License Server Terpisah)
Stack kontainer produksi menggunakan image `@sha256:` immutable, kontainer non-root (`10001:10001`) `read_only`, `ManagedPKI` + `/setup` aktif (`CENDORYX_DATA_DIR=/var/lib/cendoryx/data`), dan pembaruan manual terverifikasi dengan rollback otomatis:
- **Cendoryx MDM:** `deploy/compose.prod.yml` + `deploy/.env.example` (opsional `deploy/compose.static-tls.yml` untuk TLS eksternal di `deploy/tls/`, dan `deploy/compose.build.yml` untuk build lokal). Operasi: `deploy/backup.sh` / `deploy/backup.ps1`, `deploy/restore.sh`, `deploy/docker-update.sh`.
- **Cendoryx License Server:** `deploy/compose.license-server.yml` + `deploy/.env.license-server.example` (opsional `deploy/compose.license-server.build.yml`). Operasi: `deploy/backup-license-server.sh`, `deploy/restore-license-server.sh`, `deploy/docker-update-license-server.sh`.
- **Development lokal Go & database uji:** gunakan `server/docker-compose.yml` dan lihat [docs/dev-environment.md](docs/dev-environment.md) serta [runbook CA](docs/runbooks/ca-backup-and-rotation.md).

## Menjalankan dashboard (Development)
```
cd web
pnpm install
pnpm dev          # http://localhost:5173 (biarkan terminal terbuka)
pnpm build:file   # atau: satu file HTML mandiri di web/dist-file/
```
