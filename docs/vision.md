# Visi & Ruang Lingkup — Cendoryx

**Tagline:** Control with Confidence
**Status:** Draft hasil brainstorming (2026-10-30)

## 1. Masalah
Pabrik menggunakan ratusan hingga ribuan perangkat (handheld scanner, tablet, PC lantai produksi)
yang dipakai bergantian antar shift. Tim IT kesulitan:
- Menjaga perangkat hanya menjalankan aplikasi kerja (WMS/MES/scanner).
- Mengonfigurasi perangkat rugged (scanner, tombol, Wi-Fi) secara massal.
- Melacak perangkat yang hilang, rusak, atau dipakai di luar ketentuan.
- Mengelola perangkat di jaringan yang kadang terputus dari internet.

## 2. Target pasar
- **Utama:** pabrik / manufaktur, gudang, logistik (perangkat Zebra & Honeywell dominan).
- **Sekunder (all-rounder):** retail, rumah sakit, field service, sekolah — siapa pun dengan perangkat milik perusahaan.

## 3. Prinsip produk
1. **Factory-first, universal-always** — fitur khusus Zebra/Honeywell adalah nilai tambah, bukan syarat. Semua fitur inti jalan di Android AOSP standar.
2. **Offline-capable** — on-prem harus berfungsi penuh tanpa internet (termasuk aktivasi lisensi). Agent tetap menegakkan policy saat terputus dari server.
3. **Satu codebase, dua mode** — SaaS dan on-prem dibangun dari kode yang sama, dibedakan konfigurasi.
4. **Simpel untuk dioperasikan** — on-prem = satu binary / satu `docker compose up`.
5. **Auditable** — setiap aksi admin tercatat (kepatuhan UU PDP).

## 4. Keputusan ruang lingkup

| Topik | Keputusan |
|---|---|
| Kepemilikan perangkat | **Corporate-owned** dulu (Device Owner). BYOD / Work Profile menyusul. |
| Platform | **Android 8.0+ (API 26)** prioritas; **Windows 10/11 Pro** fase berikutnya. |
| Merek | Universal; integrasi khusus **Zebra (MX/OEMConfig)** dan **Honeywell (OEMConfig)**. |
| Mode perangkat | **Dedicated**, **Shared – Login** (operator login dengan nomor ID card pegawai), atau **Shared – Anonymous** (tanpa login). Dipilih per Group. |
| Jaringan | Hybrid: internet + LAN lokal. Agent bisa terhubung ke server lokal maupun cloud. |
| Skala awal | Target desain **1.000 perangkat per pelanggan** (on-prem spesifikasi kecil). |
| Deployment | **SaaS multi-tenant (region Indonesia)** + **On-Premises** dengan **Portal Pusat** (lisensi & billing). |
| Alert | **Email + Telegram**. |
| Retensi data | Default **5 tahun**, maks **7 tahun**, per kategori. |
| Role admin | Owner, Admin, Operator Manager, Helpdesk, Viewer. |
| Reseller | Ya — hierarki **Partner (MSP/Reseller) → Tenant**. |
| Lisensi | **Bulanan, Tahunan, Perpetual** (+ maintenance tahunan). Per perangkat (seat). |
| Bahasa | **English default**, bisa diganti (Bahasa Indonesia sebagai bahasa kedua). Berlaku untuk dashboard & agent. |
| Integrasi eksternal | Ditunda (AD/LDAP, ERP/WMS, webhook — nanti). |

## 5. Fitur (target lengkap)

### Android
- **Enrollment:** QR code (Device Owner), Zebra StageNow / Honeywell Provisioner barcode, enrollment massal.
- **Inventaris:** model, serial, IMEI, OS/patch level, baterai (termasuk kesehatan baterai rugged), storage, jaringan, aplikasi terinstal.
- **Remote action:** lock, reboot, wipe, reset password, bunyikan alarm, kirim pesan.
- **Manajemen aplikasi:** install / update / uninstall diam-diam, app catalog privat (APK di server), allowlist / blocklist aplikasi.
- **Kontrol website:** allowlist / blocklist domain via VPN lokal (filter DNS) + kategori.
- **Policy keamanan:** PIN wajib, kamera, USB/MTP, Bluetooth, screenshot, factory reset, mode developer, status bar, dll.
- **Kiosk:** single-app & multi-app launcher bermerek pelanggan.
- **Shift Mode:** lihat [ADR 0009](decisions/0009-shift-mode.md) — login operator dengan nomor ID card pegawai (ketik atau scan barcode), mode tanpa login, laporan pemakaian & custody (siapa memegang perangkat apa, kapan).
- **Konfigurasi OEM:** push managed configuration ke OEMConfig Zebra/Honeywell (scanner, tombol, Wi-Fi, dll.).
- **Lokasi:** GPS / riwayat lokasi (dengan consent & dapat dimatikan per policy).
- **Remote view / control:** WebRTC (dengan persetujuan pengguna di Android standar; tanpa prompt di perangkat yang mendukung, mis. Zebra).
- **File push:** kirim file/config ke perangkat.
- **Laporan & alert:** offline, baterai lemah, policy dilanggar, perangkat keluar geofence.

### Windows (fase berikutnya)
- Inventaris hardware/software, remote action, kontrol aplikasi (AppLocker + monitoring proses),
  kontrol website (DNS filter + policy Chrome/Edge), USB control, remote desktop, deploy software (MSI/EXE).

### Platform / SaaS
- Multi-tenant, hierarki Partner → Tenant → Site → Group → Device.
- RBAC admin, audit log, 2FA.
- Lisensi: bulanan / tahunan / perpetual, aktivasi online & offline.
- White-label untuk partner (fase akhir).

## 6. Desain
Arah visual **Clean Industrial**, patokan: [design-system.md](design/design-system.md) (v1.0, disetujui).

## 6b. Edisi
Lihat [editions.md](editions.md).

## 7. Di luar ruang lingkup (sementara)
- BYOD / Work Profile.
- iOS / macOS.
- Integrasi AD/LDAP, SAML, ERP/WMS, webhook publik.
- Protokol MDM native Windows (OMA-DM).
