# Matriks Fitur Cendoryx Android — Build `vc8` (`a52a248`)

Dokumen ini memindahkan matriks penerimaan 83 Feature ID ke repositori dengan pembaruan kolom **Emulator** untuk kandidat build `vc8` (`0.2.7-lab.a52a248`, commit `a52a248`) berdasarkan bukti verifikasi terisolasi pada AVD `B21_b3eb04aa` (`emulator-5678`, Android 15 / API 35) dan AVD `cendoryx-kiosk-fix-5586` (API 35).

Hasil perangkat fisik (**Zebra `TC22` vc7 historis**, **Samsung `SM-T515`**, dan **Zebra `TC22` vc8**) disalin apa adanya dari catatan uji fisik `a52a248-physical/matrix-tc22-a52a248-installer.md` tanpa perluasan cakupan maupun perubahan verdict.

---

## 1. Provenance & Cakupan Bukti

- **Target commit:** `a52a248` (`a52a248bf03bb4f70281115962118463c6c8f21a`), APK lab `0.2.7-lab.a52a248` `versionCode=8` (SHA-256 `15f226c8f34bb2dc926c8799063127abe2cee76326f37be5fa899a24db9316b1`), backend/dashboard lab `cendoryx-api:a52a248-lab` dan `cendoryx-web:a52a248-lab`.
- **Baseline historis:** `bae451c` (`61 PASS / 3 FAIL / 4 BLOCKED / 15 N/A` pada emulator, setelah retest `19aa781` meluluskan `AND-CMD-03`, `AND-APP-03`, dan `AND-APP-04`).
- **Pembaruan Emulator pada `vc8` (`a52a248`):** tiga `FAIL` yang tersisa pada baseline `bae451c` — `AND-POL-18`, `AND-KSK-03`, dan `AND-KSK-04` — kini **PASS** setelah perbaikan pada `6538b6d` dan `448426a` diverifikasi langsung pada emulator `vc8` (`B21_b3eb04aa` dan `cendoryx-kiosk-fix-5586`).
- **Artefak lokal (di luar repo):** `%TEMP%/cendoryx-qa21-tc22/a52a248-physical/matrix-tc22-a52a248-installer.md`, `C:/Users/IT10/AppData/Local/Beatrice21-b3eb04aa/` (`evidence.ndjson`, `pause.ndjson`, `verify_vc8.py`, `verify_vc8_clean.py`, `verify_vc8_features.py`, `downgrade.txt`), `C:/Users/IT10/.orca/cdx-build-a52a248/report-a52a248.md`, dan `C:/Users/IT10/.orca/cdx-backup/report-tc22-vc8.md`.

---

## 2. Ringkasan Status (83 Feature ID)

| Status | Backend simulasi | Emulator (`vc8` `a52a248`) | `TC22` `vc7` historis | Samsung `SM-T515` | `TC22` `vc8` (`a52a248`) |
|---|---:|---:|---:|---:|---:|
| **PASS** | 63 | 64 | 3 | 0 | 7 |
| **FAIL** | 3 | 0 | 0 | 0 | 0 |
| **BLOCKED** | 5 | 4 | 40 | 43 | 36 |
| **N/A** | 12 | 15 | 40 | 40 | 40 |
| **Total** | **83** | **83** | **83** | **83** | **83** |

---

## 3. Matriks 83 Feature ID

| Feature ID | Fitur | Backend simulasi | Emulator (`vc8` `a52a248`) | `TC22` `vc7` historis | Samsung | `TC22` `vc8` | Bukti atau prasyarat `TC22` `vc8` |
|---|---|---|---|---|---|---|---|
| `AND-ENR-01` | Token Enrollment (Issue, List, Expiry, Quota, Revoke) | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-ENR-02` | Provisioning QR Factory-Reset (Setup Wizard 6-Tap) | PASS | BLOCKED | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-ENR-03` | Provisioning USB ADB Device Owner (`provision-usb.ps1`) | BLOCKED | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-ENR-04` | Enrollment Nonce & Hardware Key Attestation | PASS | BLOCKED | BLOCKED | BLOCKED | BLOCKED | Identitas mTLS hardware-backed yang sudah ada masih aktif. Attestation ulang saat enrollment tidak diuji. |
| `AND-ENR-05` | Penyelesaian Enrollment & Sertifikat mTLS | PASS | PASS | BLOCKED | BLOCKED | PASS | Retensi enrollment dan Device Owner: satu record Demo Tenant, kredensial aktif mTLS, heartbeat vc8 maju; enrollment baru tidak dilakukan. |
| `AND-ENR-06` | Batch Enrollment Progress (`/progress`) | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-ENR-07` | Autentikasi mTLS & SPKI Pinning (Tanpa TOFU) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-ENR-08` | Rotasi & Pembaruan Sertifikat mTLS + `/v1/certificates` | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-ENR-09` | Doorbell Long-Poll (`POST /v1/agent/signal`) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-ENR-10` | Retire Device (`DELETE /v1/devices/{id}`) & `REENROLL_REQUIRED` | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-ENR-11` | Perintah `unenroll` / `clearDeviceOwnerApp` | N/A | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-ENR-12` | Zebra StageNow / Honeywell Provisioner | N/A | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-ENR-13` | Android Zero-Touch (ZTE) & FRP | N/A | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-ENR-14` | Layar Progres Enrollment & Re-Enroll (`StatusActivity`) | BLOCKED | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-01` | Policy CRUD Draft (Optimistic Lock) & Immutable Publish | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-POL-02` | Auto-Create Policy 1:1 Saat Grup Dibuat | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-POL-03` | Penerapan Policy, Reset Rule Dihapus & Laporan Per-Rule | PASS | PASS | PASS | BLOCKED | PASS | Dashboard dan layar Android menunjukkan apply serta rollback; policy kamera v11 lalu policy kosong v12. |
| `AND-POL-04` | Server-Computed `compliance_state` & `attention_reasons` | FAIL | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-POL-05` | Endpoint Rollback / Archive / Delete Policy | N/A | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-POL-06` | Rule `camera` (`disabled: true/false`) | PASS | PASS | PASS | BLOCKED | PASS | Android `no_camera` muncul pada v11 dan hilang pada v12. MDM dan layar agen menunjukkan kedua versi applied. |
| `AND-POL-07` | Rule `password` (`quality`, `min_length`) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-08` | Rule `install` (`unknown_sources_blocked`) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-09` | Rule `usb` (`blocked`) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-10` | Rule `bluetooth` (`blocked`) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-11` | Rule `status_bar` (`disabled`) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-12` | Rule `developer_options` (`blocked`) | PASS | N/A | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-13` | Rule `screen_capture` (`blocked`) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-14` | Rule `factory_reset` (`blocked`) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-15` | Rule `auto_time` (`required`) | PASS | PASS | PASS | BLOCKED | BLOCKED | PASS fisik terdahulu berlaku untuk vc7/bae451c. Tidak diulang pada vc8. |
| `AND-POL-16` | Rule `apps` — App Blocklist (`apps.blocked`) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-17` | Rule `location` — Izin Lokasi Opt-In | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-18` | Rule `web_filter` — DNS Web Filter VPN | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Memerlukan fixture DNS lab yang bisa membuktikan pemblokiran dan memastikan jalur pemulihan tetap dapat dijangkau. *(Emulator `vc8` `a52a248` lulus pada `B21_b3eb04aa`; lihat §4.)* |
| `AND-POL-19` | Rule `oem_config` (Flat Key-Value) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-20` | Rule `managed_config` (Schema-Driven) | PASS | BLOCKED | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-21` | Proteksi Force-Stop & Clear Data Agent (Android 11+) | BLOCKED | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-POL-22` | Kategori Web Filter & Profil Wi-Fi/VPN/Cert Runtime | N/A | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-KSK-01` | Kiosk Profile API & Builder Authoring (`GET /v1/kiosk-profiles`) | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-KSK-02` | Kiosk Single-App (`allowlist: ["id.cendoryx.agent"]`) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-KSK-03` | Kiosk Multi-App Launcher Bermerek & Status Strip | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Retest belum dimulai. Akses operator fisik selama kiosk aktif belum terkonfirmasi. *(Emulator `vc8` `a52a248` lulus pada `B21_b3eb04aa` dan `cendoryx-kiosk-fix-5586`; lihat §4.)* |
| `AND-KSK-04` | Gestur Keluar 5× Tap & Exit PIN Offline | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Retest exit dan event baru menunggu operator pemulihan hadir. *(Emulator `vc8` `a52a248` lulus pada `B21_b3eb04aa` dan `cendoryx-kiosk-fix-5586`; lihat §4.)* |
| `AND-KSK-05` | Keluar / Rollback Kiosk ke Launcher Bawaan | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Baseline v13 kosong masih applied. Retest clear setelah kiosk aktif menunggu operator fisik. |
| `AND-KSK-06` | Validasi Konflik Kiosk vs Blocklist & Multi-App | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-APP-01` | Upload Katalog APK Privat & Channel Pilot/Stable | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-APP-02` | Download APK Agen + Header `X-Cendoryx-Sha256` | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-APP-03` | Silent Install / Upgrade (`install_app`) | PASS | PASS | BLOCKED | BLOCKED | PASS | Fixture katalog resmi 1.0.0 vc1: install succeeded; versi cocok di Package Manager dan inventaris. Release teracak yang tidak ada ditolak HTTP 404 sebelum enqueue. |
| `AND-APP-04` | Silent Uninstall (`uninstall_app`) | PASS | PASS | BLOCKED | BLOCKED | PASS | Uninstall fixture succeeded; paket hilang di Android dan MDM. Kedua daftar 312 paket persis sama dengan sebelum uji. |
| `AND-APP-05` | Sinkronisasi Inventaris Aplikasi Terpasang | PASS | PASS | BLOCKED | BLOCKED | PASS | Semua 312 paket yang dilaporkan MDM hadir di Package Manager, termasuk agen vc8. |
| `AND-APP-06` | Self-Update Agen via Heartbeat | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Pemulihan APK vc8→vc7 ditolak di emulator. Build pemulihan resmi vc9+ belum tersedia atau diuji. |
| `AND-APP-07` | Managed Google Play & Maintenance-Window App Auto-Update | N/A | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-INV-01` | Telemetri Heartbeat (Baterai, OS/Patch, Storage) & Post-Boot | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Heartbeat dan telemetri online lulus secara independen. Auto-resume pasca-reboot belum diuji. |
| `AND-INV-02` | Inventaris Identitas & Jaringan (IMEI, MAC, SSID, IP, Carrier) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-INV-03` | Pencarian & Filter Perangkat (`/v1/devices?group_id=&q=`) | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-INV-04` | Outbox Event Terenkripsi Saat Offline & Flush Saat Online | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-INV-05` | Pengumpulan Lokasi GPS & Riwayat (`/locations`) | FAIL | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-INV-06` | Derived Condition Alerts (`battery_low`/`storage_low`/`offline`) & Ack | FAIL | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-INV-07` | Event Lifecycle Agent (`started` vs invalid) | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-INV-08` | Rugged Battery `health_percent` & OEM Extras | N/A | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-INV-09` | Kesiapan Remote Control (`control_available`) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-CMD-01` | Antrean Command, `Idempotency-Key`, Cancel, Summary | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-CMD-02` | Perintah `message` (Notifikasi Admin) | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-CMD-03` | Perintah `ring` (Alarm 30 Detik & Pulih Volume) | PASS | PASS | BLOCKED | BLOCKED | PASS | Satu perintah succeeded dan satu playback 30,0 dtk; STREAM_ALARM 6 → 7 → 6. |
| `AND-CMD-04` | Perintah `push_file` ke `Download/Cendoryx/` | PASS | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-CMD-05` | Perintah `remote_session` — Live Remote View (H.264/WS) | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-CMD-06` | Remote Control (Input Injection via Accessibility) | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-CMD-07` | Perintah `sync` | N/A | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-CMD-08` | Perintah `lock` (Destruktif ringan, non-permanen) | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-CMD-09` | Perintah `reboot` (Destruktif ringan) | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-CMD-10` | Perintah `reset_password` (Reset PIN/Lock) | PASS | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-CMD-11` | Perintah `clear_app_data` | PASS | BLOCKED | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-CMD-12` | Perintah `wipe` (Factory Reset) | PASS | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-CMD-13` | Remote View Tanpa Prompt (Unattended OEM) | N/A | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-OTH-01` | Direktori Operator CRUD (`/v1/operators`) | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-OTH-02` | Shift Mode — Scan Check-In & End Shift di Perangkat | BLOCKED | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-OTH-03` | Custody Enforcement, History & Usage Reports | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-OTH-04` | Hierarki Organisasi (Site & Group CRUD) | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-OTH-05` | Audit Trail Admin Append-Only (`/v1/audit-events`) | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-OTH-06` | Onboarding Kompatibilitas OEM (Battery Opt & Xiaomi) | BLOCKED | PASS | BLOCKED | BLOCKED | BLOCKED | Belum diuji independen pada pasangan build ini. |
| `AND-OTH-07` | Pilot Phase-Gate Report & Manual Reset Log | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-OTH-08` | Lisensi Ed25519, Seat & Edition Gates | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-OTH-09` | Managed PKI, Network Status & Instance Settings | PASS | PASS | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-OTH-10` | Google Play Integrity & Device Tags / Smart Groups | N/A | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-OTH-11` | Cache Operator Offline di Perangkat | N/A | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |
| `AND-OTH-12` | Pindah Grup Perangkat (`PATCH /v1/devices/{id}`) | N/A | N/A | N/A | N/A | N/A | Skenario backend-only, belum diimplementasikan, atau di luar cakupan fisik. |

---

## 4. Bukti Verifikasi Emulator `vc8` (`a52a248`) untuk Perubahan Status

Tiga item berikut berubah dari **FAIL** (baseline `bae451c`) menjadi **PASS** pada emulator `vc8` (`a52a248`, `0.2.7-lab.a52a248`):

1. **`AND-POL-18` — Rule `web_filter` (DNS Web Filter VPN):**
   - **Perbaikan kode (`6538b6d`):** [`AndroidPolicyApplier.kt`](../../agent-android/app/src/main/java/id/cendoryx/agent/sync/AndroidPolicyApplier.kt) memindahkan setup dan penghentian VPN web filter ke dalam siklus `applyWebFilter`, menerapkan `UserManager.DISALLOW_CONFIG_PRIVATE_DNS`, serta menunggu [`DnsFilterVpnService.isFiltering`](../../agent-android/app/src/main/java/id/cendoryx/agent/sync/DnsFilterVpnService.kt) aktif sebelum melaporkan policy `applied`.
   - **Bukti emulator `vc8` (`B21_b3eb04aa`, Android 15 / API 35):** pada `verify_vc8.py` dan `verify_vc8_clean.py`, policy `web_filter` blocklist (`blocked.example` / `blocked-qa.example`) berstatus `applied` pada sync pertama; `dumpsys device_policy` mencatat `mAlwaysOnVpnPackage=id.cendoryx.agent` dan `dumpsys user` mencatat `no_config_private_dns`; `ping blocked.example` dan `ping dns.google` menghasilkan `unknown host` sementara `ping www.google.com` tetap ter-resolve. Rollback policy kosong `{}` mengembalikan `mAlwaysOnVpnPackage=null` dan membersihkan pembatasan `no_config_private_dns`.

2. **`AND-KSK-03` — Kiosk Multi-App Launcher Bermerek & Status Strip:**
   - **Perbaikan kode (`6538b6d`, `448426a`):** [`AndroidPolicyApplier.kt`](../../agent-android/app/src/main/java/id/cendoryx/agent/sync/AndroidPolicyApplier.kt) menonaktifkan komponen [`KioskLauncherActivity`](../../agent-android/app/src/main/java/id/cendoryx/agent/ui/KioskLauncherActivity.kt) saat non-kiosk, membersihkan persistent-preferred HOME lama, mengaktifkan serta meluncurkan `KioskLauncherActivity` saat mode `LAUNCHER`, dan memverifikasi resolusi HOME + lock task sebelum melapor `applied`.
   - **Bukti emulator `vc8`:**
     - Pada AVD `B21_b3eb04aa` (`evidence.ndjson`, stage `policy1` dan `clock-foreground`), publikasi allowlist multi-app (`com.google.android.deskclock` + `id.cendoryx.agent`) secara otomatis memunculkan `id.cendoryx.agent/.ui.KioskLauncherActivity` sebagai `topResumedActivity` dan target `HOME`, dengan `mLockTaskModeState=LOCKED` dan `policy_applied` versi `1`; membuka `com.google.android.deskclock` tetap menjaga `mLockTaskModeState=LOCKED`; dan rollback dashboard policy kosong v2 (`after-clear-v2`) mengembalikan `mLockTaskModeState=NONE` serta `HOME` ke `NexusLauncherActivity`.
     - Pada AVD `cendoryx-kiosk-fix-5586` (`report-a52a248.md`, API 35, allowlist `com.android.settings` + `id.cendoryx.agent`), `KioskLauncherActivity` berstatus `LOCKED` sebagai target `HOME` dan menampilkan header logo+judul beserta dialog exit resmi.

3. **`AND-KSK-04` — Gestur Keluar 5× Tap & Exit PIN Offline (ADR 0055):**
   - **Perbaikan kode (`6538b6d`, `448426a`):** [`KioskLauncherActivity.statusStrip`](../../agent-android/app/src/main/java/id/cendoryx/agent/ui/KioskLauncherActivity.kt#L166-L188) menempelkan [`KioskExitGesture`](../../agent-android/app/src/main/java/id/cendoryx/agent/ui/KioskExitGesture.kt) pada `logo` dan `label` judul; [`KioskExitGesture`](../../agent-android/app/src/main/java/id/cendoryx/agent/ui/KioskExitGesture.kt#L68-L75) mencatat event `agent_lifecycle` `kiosk_exit` dan `kiosk_exit_pin_failed` ke outbox (diizinkan server di [`server/internal/store/events.go`](../../server/internal/store/events.go)); dan [`KioskLauncherActivity.leaveKiosk`](../../agent-android/app/src/main/java/id/cendoryx/agent/ui/KioskLauncherActivity.kt#L73-L80) memanggil [`AndroidPolicyApplier.releaseKioskForPause`](../../agent-android/app/src/main/java/id/cendoryx/agent/sync/AndroidPolicyApplier.kt#L360) agar seluruh task allowlist dan `HOME` dilepas selama jeda 15 menit (`PAUSE_MS`).
   - **Bukti emulator `vc8` + unit test:**
     - Pada AVD `cendoryx-kiosk-fix-5586` (`report-a52a248.md`), 5 ketukan pada logo+judul membuka dialog **Admin PIN** (ADR 0055), PIN benar melepas kiosk ke `mLockTaskModeState=NONE` dan `NexusLauncherActivity`, serta mencatat `device_event` `agent_lifecycle {"event":"kiosk_exit"}`.
     - Pada AVD `B21_b3eb04aa` (`evidence.ndjson` stage `after-local-exit` dan `pause.ndjson`), exit PIN dari kiosk multi-app melepaskan `mLockTaskModeState=NONE`, mengembalikan `HOME` ke `NexusLauncherActivity`, menaikkan hitungan `agent_lifecycle` menjadi `2`, menahan status `NONE` selama jeda < 900 detik, dan melakukan re-lock otomatis setelah masa jeda habis (`elapsed_s=1001.93`, `LOCKED`).
     - Uji unit Robolectric yang terverifikasi pada [`KioskLauncherActivityTest.kt`](../../agent-android/app/src/test/java/id/cendoryx/agent/ui/KioskLauncherActivityTest.kt) dan [`KioskExitGestureTest.kt`](../../agent-android/app/src/test/java/id/cendoryx/agent/ui/KioskExitGestureTest.kt): `fiveTapsAcrossLogoAndTitleOpenOnePinPrompt`, `adminExitReleasesEveryLockTaskAppAndHomeNotOnlyTheLauncherTask`, dan `exitAndWrongPinAreQueuedAsLifecycleEventsWithoutThePin`.

4. **Regresi tambahan terverifikasi di `B21_b3eb04aa` (`vc8` `a52a248`):**
   - Upgrade in-place `vc7 -> vc8` mempertahankan Device Owner dan kredensial `mtls-cert` (`AND-ENR-05`), heartbeat `vc8` maju (`AND-INV-01` cakupan online), `camera` apply/rollback (`AND-POL-03/06`), `ring` (`AND-CMD-03`), `install_app` + `uninstall_app` (`AND-APP-03/04`), serta downgrade `vc8 -> vc7` ditolak OS Android dengan `INSTALL_FAILED_VERSION_DOWNGRADE` tanpa merusak state `vc8`.
