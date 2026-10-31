# ADR 0017: Fondasi backend Fase 0 — kontrak, skema, dan proses yang belum siap produksi

**Status:** Diterima (2026-10-31). Menetapkan bagaimana backend mulai dibangun; belum ada fitur MDM yang aktif.

## Konteks
Mockup frontend sudah menyetujui alur (device, enrollment, policy, custody, rilis APK, alert). Backend harus mulai dari kontrak dan isolasi data, bukan dari endpoint yang tampak jalan tetapi belum aman.

## Keputusan
1. **Kontrak lebih dulu.** `proto/cendoryx/v1/` (Buf v2, STANDARD lint, FILE breaking) menjadi sumber kebenaran untuk dashboard dan agent. v1 hanya read-only untuk inventaris/command/rilis, dengan mutasi terbatas pada draft policy, publish policy, dan pembuatan/pencabutan enrollment token. `buf.gen.yaml` sengaja belum dibuat: target Go/TS/Kotlin, plugin, dan output belum ditetapkan.
2. **`tenant_id` bukan bukti akses.** Setiap pesan memuat tenant sebagai *selector*; identitas dan otorisasi wajib berasal dari mekanisme server terpisah. Kontrak tidak memuat klaim login/2FA/RBAC.
3. **Skema tenant-safe.** `server/migrations/0001_cendoryx_fase0.sql` memakai composite FK ber-tenant (device tidak bisa menunjuk group/site tenant lain), unique per tenant, partial unique index untuk satu sesi aktif per device/operator dan satu draft policy, serta RLS `FORCE` fail-closed berbasis `app.tenant_id`. Koneksi aplikasi **bukan** pemilik tabel dan tanpa `BYPASSRLS`.
4. **Proses Go fail-closed.** Fondasi hanya menyajikan `GET /healthz` (200) dan `GET /readyz` (503) karena database, autentikasi, dan gateway agent belum terhubung. Path produk mengembalikan 404. Tidak ada endpoint yang berpura-pura berfungsi.
5. **Batas kepercayaan eksplisit.** Runtime RLS menganggap konteks tenant sudah diverifikasi API; `app.tenant_id` adalah GUC yang dapat diatur pemanggil sehingga bukan pertahanan terhadap klien dengan SQL arbitrer. Audit hanya SELECT/INSERT untuk role aplikasi; provisioning partner/tenant lewat jalur istimewa terpisah dan teraudit.
6. **Rilis APK belum dapat diterbitkan hanya dari input admin.** `app_release` mensyaratkan manifest terverifikasi, ukuran, SHA-256, dan sertifikat signing sebelum state `published`; verifikasi dilakukan backend, bukan SQL.

## Konsekuensi
- UI belum bisa dihubungkan sampai ada lapisan autentikasi, resolusi tenant, otorisasi per operasi, dan penyimpanan nyata.
- Buf/protoc tidak tersedia di mesin pengembangan saat ini; validasi proto terbatas pada pemeriksaan statis (77 deklarasi, 25 RPC, tanpa referensi yang hilang). Jalankan `buf lint` dan `buf breaking` sebelum mengubah kontrak.
- Migrasi sudah diuji ulang pada PostgreSQL 16 dengan role aplikasi **non-superuser, NOLOGIN, tanpa BYPASSRLS** (`SET ROLE`): tanpa konteks → 0 baris; konteks Tenant A → hanya 1 site + 1 device milik A; konteks Tenant B → 0 baris (tidak ada kebocoran); insert site/device lintas tenant ditolak RLS; baris `partner` hanya terlihat lewat keanggotaan tenant. Pengujian integrasi tetap harus diulang pada PostgreSQL target sebelum rilis.
- **Bootstrap tenant butuh jalur istimewa.** `partner`/`tenant` hanya punya policy SELECT, dan RLS `FORCE` juga mengikat pemilik tabel. Karena itu pembuatan Partner/Tenant pertama harus lewat superuser atau migrasi/CLI terpisah yang teraudit — bukan lewat role runtime API. `server/docker-compose.yml` memakai user superuser bawaan image Postgres dan **hanya untuk pengembangan lokal**.
- Verifikasi pada lingkungan ini: `go vet` dan `go test ./...` lulus; biner dijalankan dan `/healthz`=200, `/readyz`=503, path produk=404. Buf/protoc tidak tersedia sehingga proto hanya divalidasi statis.
