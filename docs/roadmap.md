# Roadmap — Cendoryx

Disusun untuk developer tunggal. Setiap fase menghasilkan sesuatu yang bisa didemokan.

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
- ⏳ Review seluruh layar prioritas 2; lanjut layar prioritas 3 atau desain kontrak backend.
- Mockup layar prioritas 2 & 3 (lihat design-system §12).
- Hasil: frontend yang bisa diklik dan nantinya disambungkan ke backend.

## Fase 0 — Fondasi
- Monorepo, Protobuf/Buf, CI, Docker Compose dev.
- Server Go: auth admin, multi-tenant (Partner/Tenant/Site/Group), RBAC dasar, audit log.
- Menyambungkan dashboard hasil Fase D ke API (mengganti data contoh).

## Fase 1 — Android Core (MVP)
- Agent Kotlin sebagai Device Owner, enrollment QR.
- Koneksi agent ↔ server (MQTT via NATS), heartbeat, status online.
- Inventaris perangkat & aplikasi.
- Command: lock, reboot, wipe, pesan.
- Policy keamanan dasar + allowlist/blocklist aplikasi.
- Kiosk single-app & multi-app.

## Fase 2 — Factory Pack
- Shift Mode: login operator dengan Employee ID (scan/ketik), mode Anonymous, laporan pemakaian & custody (ADR 0009).
- App Catalog + silent install/update.
- OEMConfig Zebra & Honeywell; enrollment via StageNow / Honeywell barcode.
- Kontrol website (VPN lokal + filter DNS).
- Alert Email + Telegram & laporan dasar (ADR 0010).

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
