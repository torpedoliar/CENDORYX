# Arsitektur & Tech Stack — Cendoryx

**Status:** Draft (2026-10-30)

## 1. Gambaran besar

```
                ┌──────────────────────────────────────────┐
                │              PORTAL PUSAT                │
                │  penjualan · billing · license server    │
                │  download agent/installer · partner      │
                └───────────────┬──────────────────────────┘
                     lisensi bertanda tangan (Ed25519)
              ┌─────────────────┴───────────────────┐
              ▼                                     ▼
 ┌──────────────────────────────┐   ┌──────────────────────────────┐
 │   CENDORYX CLOUD (SaaS)      │   │  CENDORYX ON-PREMISES        │
 │   region Indonesia           │   │  server pelanggan, bisa      │
 │   multi-tenant (RLS)         │   │  100% offline                │
 └──────────────┬───────────────┘   └──────────────┬───────────────┘
                │      (kode server yang SAMA)     │
     ┌──────────┴───────────┐           ┌──────────┴───────────┐
     ▼                      ▼           ▼                      ▼
 Agent Android         Agent Windows  Agent Android      Agent Windows
 (Kotlin, DO)          (Go service)
```

## 2. Komponen server (satu binary Go)

| Modul | Tugas |
|---|---|
| **API** | Connect-RPC untuk dashboard (gRPC + HTTP/JSON) |
| **Agent Gateway** | Koneksi agent via HTTPS + mTLS: enrollment, heartbeat, long-poll doorbell, outbox event (ADR 0031/0044) |
| **Command Service** | Antrian perintah per Device (JetStream), status, TTL, retry |
| **Policy Engine** | Resolusi Policy Tenant → Group → Device, versioning, compliance |
| **App Catalog** | Upload APK/MSI, metadata, distribusi |
| **Shift Service** | Operator, Shift, Shift Session, laporan custody |
| **Notifier** | Alert via Email (SMTP) & Telegram |
| **License** | Verifikasi lisensi, hitung Seat, edisi fitur, grace period |
| **Retention Job** | Hapus/arsip partisi lama sesuai retensi Tenant |
| **Remote Session** | Signaling WebRTC (Pion) untuk remote view/control |
| **Web (embedded)** | Dashboard React statis di-embed via `go:embed` |

## 3. Tech stack

| Lapisan | Teknologi |
|---|---|
| Backend | **Go** · Connect-RPC · sqlc · pgx · golang-migrate |
| Kontrak | **Protobuf + Buf** (codegen Go, TypeScript, Kotlin; `buf breaking`) |
| Database | **PostgreSQL 17** · Row Level Security · partisi bulanan untuk time-series |
| Messaging | HTTPS long-poll (`/v1/agent/signal`) + PostgreSQL `LISTEN/NOTIFY`; NATS (ADR 0004) digantikan, belum dipakai |
| Object storage | S3 (Cloud) / MinIO atau disk lokal (on-prem) |
| Peta | **MapLibre GL JS** · tile vector (Cloud) / **PMTiles Indonesia** disajikan server (on-prem offline) |
| Dashboard | **React + TypeScript + Vite** · TanStack Router/Query · Tailwind v4 · shadcn/ui · i18next (EN default, ID) |
| Agent Android | **Kotlin** · Jetpack Compose · Coroutines · WorkManager · minSdk 26 · DevicePolicyManager · VpnService · Zebra EMDK/OEMConfig |
| Agent Windows | **Go** Windows Service · MSI (WiX) · AppLocker · DNS filter |
| Remote | WebRTC — **Pion** + coturn |
| Auth admin | Password (argon2id) + TOTP 2FA · OIDC/SAML/LDAP nanti |
| Observability | OpenTelemetry · Prometheus · Grafana |
| Deploy | Cloud: Kubernetes + Helm · On-prem: Docker Compose / single binary |

## 4. Keamanan (garis besar)
- Setiap Device mendapat **sertifikat klien** saat enrollment (mTLS ke gateway).
- Lisensi & update agent ditandatangani; public key tertanam di binary.
- **Kunci signing APK agent** disimpan aman + dibackup offline (kehilangan = semua perangkat harus factory reset untuk update).
- Audit log append-only untuk setiap aksi Admin.

## 5. Sizing on-prem (target 1.000 Device)
- 4 vCPU · 8 GB RAM · SSD 100 GB (+ penyimpanan APK).
- Retensi 5–7 tahun riwayat lokasi butuh storage tambahan; estimasi dihitung di installer.

Detail keputusan: lihat [decisions/](decisions/README.md).
