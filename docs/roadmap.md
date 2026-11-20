# Roadmap — Cendoryx

Disusun untuk developer tunggal. Setiap fase menghasilkan sesuatu yang bisa didemokan. **Status per item yang paling mutakhir ada di [overnight-90-ledger](plans/overnight-90-ledger.md) dan [audit 2026-11-20](audits/2026-11-20-audit.md)**; centang di bawah tidak selalu diperbarui. Eksekusi paralel per gelombang: [workplan-parallel.md](workplan-parallel.md).

## Fase D — Desain & Mockup Frontend (SEDANG BERJALAN)
- ✅ Arah visual "Clean Industrial", design system v1.0, style tile disetujui (ADR 0011, 0012).
- ✅ Git repo + shell aplikasi: sidebar kiri, Ctrl K, i18n EN/ID, tema, kepadatan, motion, toast, data contoh (1.312 perangkat, 3 site, 830 operator).
- ✅ **Devices + detail** (review #1, disetujui).
- ✅ **Overview** + peta geografis offline (review #2, disetujui) + kartu Lisensi, Sinkron kebijakan, Versi agent.
- ✅ **Custody Report** (review #3, disetujui).
- ✅ **Kiosk Builder** (review #4, disetujui).
- ✅ **Shift Login (agent)** sebagai *Agent simulator*: scan / keypad → sukses / gagal → kiosk → End shift, mode offline + antrean event (review #5).
- ✅ Layar prioritas 2 (bagian 1): **Enrollment**, **Policies**, **Operators & Shifts** (review #6).
- ✅ Rilis APK, unduhan manual di Enrollment, dan pengaturan pembaruan otomatis di Aplikasi (mockup, ADR 0015).
- ✅ Mockup Login + 2FA, Alerts, Settings (ADR 0016): demonstrasi lokal; autentikasi, notifikasi, dan penyimpanan pengaturan sungguhan memerlukan backend.
- ✅ Mockup **Web filter**, **Reports**, dan **Audit log** — seluruh 19 layar di design-system §12 kini punya mockup (sebagian sebagai pratinjau lokal).
- ✅ **Wiring live** bertahap: Devices+detail+komands, Alerts, Audit log, Custody history, operator CRUD, enrollment, laporan pemakaian, katalog aplikasi (unggah+install), dan **editor kebijakan** (draft/publish) memakai API sungguhan; mode demo tetap berlabel sampel.
- ⏳ Review menyeluruh; lanjut layar prioritas 3 tersisa atau hubungkan dashboard ke backend.
- Mockup layar prioritas 2 & 3 (lihat design-system §12).
- Hasil: frontend yang bisa diklik dan nantinya disambungkan ke backend.

## Fase 0 — Fondasi (SEDANG BERJALAN)
- ✅ Kontrak Protobuf v1 (`proto/cendoryx/v1`): tenant/site/group/device, policy draft+publish, enrollment token, command status, operator/custody, APK release, alert. Belum ada binding HTTP/JSON atau codegen.
- ✅ Skema PostgreSQL tenant-safe (`server/migrations/0001_cendoryx_fase0.sql`): tabel awal 13 (kini 27 setelah migrasi lanjutan), composite FK ber-tenant, RLS FORCE fail-closed; teruji isolasi lintas tenant.
- ✅ Fondasi proses Go: `/healthz` 200, `/readyz` 503, path produk 404, `go vet` + unit test lulus. Docker Compose dev Postgres.
- ✅ **Irisan vertikal pertama**: `GET /v1/devices` (demo, loopback-only, tenant dari konfigurasi), store pgx ber-RLS, seed dev, role least-privilege, dan panel “Live read API” di halaman Devices (ADR 0018).
- ✅ **Autentikasi admin**: argon2id + TOTP (wajib di ADR 0019, kini opsional per akun sejak ADR 0051), sesi server-side dengan cookie HttpOnly, tenant dari sesi, dan RBAC fail-closed (ADR 0019).
- ✅ **Throttling sign-in**: kunci bertahap per alamat (persisten) + kuota per klien, tanpa membocorkan keberadaan akun (ADR 0020).
- ✅ **Login dashboard tersambung**: kebijakan origin allowlist ber-credentials + layar login memanggil `/v1/auth/*`, sesi dipulihkan lewat `/v1/auth/me`, dan sign-out mencabut sesi (ADR 0022).
- ✅ **Nama dari API**: `/v1/tenant`, `/v1/sites`, `/v1/groups` (RLS, tenant dari sesi). Sidebar menampilkan nama tenant nyata dan tabel perangkat menampilkan nama site/group, bukan UUID pendek. (Kuota kursi kini dari lisensi aktif, ADR 0050.)
- ✅ **Pemulihan akun offline**: `cendoryx-admin list|unlock|set-password|reset-totp`, reset mencabut sesi hidup (ADR 0023). Pemulihan mandiri menunggu email.
- ✅ **Operasi tulis pertama**: acknowledge alert (`post /v1/alerts/{id}/acknowledge`) dengan guard origin CSRF (ADR 0024). Tabel `alert` ditambahkan (migrasi 0005) untuk menutup gap antara proto `AlertService` dan skema.
- ✅ Kirim perintah perangkat (dispatch lock/reboot/message/wipe/install_app) dengan Idempotency-Key + audit. Berikutnya: lisensi/kursi saat Fase 3.
- ✅ **Audit log admin append-only**: acknowledge dan aksi CLI (`unlock`/`set-password`/`reset-totp`) menulis baris `audit_event` yang immutabel, atomik dengan mutasinya, aktor dari sesi atau OS user; role runtime hanya `INSERT` (ADR 0025). Halaman Audit log & hash-chain menyusul.
- ✅ **Baca jejak audit di dashboard**: `GET /v1/audit-events` + kapabilitas `audit.read` (owner/admin) + mode live di halaman Audit log; role runtime mendapat `SELECT` ber-RLS tetapi tetap tanpa `UPDATE`/`DELETE` (ADR 0026).
- ⏳ Setelah itu: CI (`buf lint`, `go test`, migrasi di Postgres target).

## Fase 1 — Android Core (MVP)
- Agent Kotlin sebagai Device Owner, enrollment QR.
- ✅ Koneksi agent ↔ server: HTTPS + mTLS dengan long-poll doorbell, heartbeat, status online (ADR 0031, 0032, 0044). NATS (ADR 0004) digantikan.
- Inventaris perangkat & aplikasi.
- Command: lock, reboot, wipe, pesan.
- Policy keamanan dasar + allowlist/blocklist aplikasi.
- Kiosk single-app ✅; kiosk multi-app belum (allowlist tanpa pin otomatis, disengaja).

## Fase 2 — Factory Pack
- Shift Mode: login operator dengan Employee ID (scan/ketik), mode Anonymous, laporan pemakaian & custody (ADR 0009).
- ✅ App Catalog + silent install (unggah APK, hash SHA-256, command `install_app`, PackageInstaller Device Owner). Update otomatis menyusul.
- OEMConfig Zebra & Honeywell; enrollment via StageNow / Honeywell barcode.
- Kontrol website (VPN lokal + filter DNS).
- ✅ Alert Email + Telegram (ADR 0010, antrean + retry); laporan dasar: pemakaian custody live ✅, laporan lain masih mock.

## Fase 3 — Lisensi & On-Prem
- License service (Ed25519), aktivasi online/offline.
- Installer on-prem (single binary / compose), backup & upgrade.
- Edisi fitur Essential / Professional / Enterprise (lihat editions.md).

## Fase 4 — Remote & Lokasi
- Lokasi GPS + riwayat + geofence.
- Remote view/control (WebRTC, Pion + coturn).
- File push.

## Fase 5 — Windows
- Agent Go (Windows Service) + MSI.
- Inventaris, command, AppLocker, filter DNS, policy browser, USB, deploy software, remote desktop.

## Fase 6 — Komersial SaaS
- Portal Pusat: signup, billing (Xendit/Midtrans/Stripe), manajemen lisensi.
- Dashboard Partner (multi-tenant), white-label.

## Nanti
- BYOD / Work Profile, integrasi AD/LDAP/SAML, webhook & public API, ERP/WMS.
