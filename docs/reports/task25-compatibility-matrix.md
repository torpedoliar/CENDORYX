# Laporan Matriks Kompatibilitas Per Merek — Task 25

Tanggal: 2026-11-26  
Harness: [`server/dev/e2e-oem-compat.ps1`](../../server/dev/e2e-oem-compat.ps1)  
Perubahan agen Android: `OemCompatibility`, proteksi Force Stop Android 11+ (`setUserControlDisabledPackages`), izin `REQUEST_IGNORE_BATTERY_OPTIMIZATIONS`, dan onboarding baterai/Autostart Xiaomi MIUI di `StatusActivity`.

---

## 1. Ringkasan Matriks Perangkat

| Cek Matriks | Samsung `SM-T515` (Android 11 / SDK 30, DO Debug) | Zebra `TC22` (`25315524700876`, Android 14, DO Rilis `0.2.1` v5) | Xiaomi `21061110AG` (Android 13 / MIUI `V140`, Non-DO) | Honeywell / Android 9–10 / 12 |
| --- | --- | --- | --- | --- |
| **Enroll (QR / USB Provision)** | **PASS** — `enroll_mtls` via USB `adb reverse` (`id=b5b086d0-dda9-4c72-8291-ef16f74a6058`) | **PASS (USB LAN)** — `deploy/provision-usb.ps1` via Wi-Fi LAN (`mtls-cert`, `trusted_environment`). *QR online:* terblokir Google Play Protect (`Got it` only; appeal v5 terdaftar) | **PASS (APK Install non-DO) / ⏸ DO penuh butuh 0 akun** — setelah *Install via USB* aktif di layar unlocked, `app-debug.apk` terpasang tanpa ganggu 1 akun Mi + 4 Google | **⏸ Menunggu perangkat fisik** |
| **Heartbeat / Doorbell / Doze** | **PASS** — `ring=succeeded`; `dumpsys deviceidle whitelist` `False` (Doze exemption tetap ditawarkan via tombol `DISABLE BATTERY OPTIMIZATION`) | **PASS** — Doorbell `message` (`f22d6efa...`) `succeeded` tanpa loop debug | **PASS (UI & Intent MIUI 14)** — `StatusActivity` tampilkan **DISABLE BATTERY OPTIMIZATION** (`MiuiResolverActivity`) & **OPEN XIAOMI AUTOSTART SETTINGS** (`com.miui.securitycenter/...AutoStartManagementActivity`) | **⏸ Menunggu perangkat fisik** |
| **8 jam layar mati (long-poll)** | **⏸ Menunggu uji durasi 8 jam** | **⏸ Menunggu uji durasi 8 jam** | **⏸ Menunggu perangkat DO + durasi 8 jam** | **⏸ Menunggu perangkat + durasi 8 jam** |
| **Inventaris** | **PASS** — `imei=present`, `wifi_mac=68:bf:c4:34:6d:54`, `ip=10.10.188.207` | **PASS** — terdaftar & laporan sinkron (`SYNCED`, `Warehouse Scanners`) | **⏸ Menunggu DO / install USB** | **⏸ Menunggu perangkat fisik** |
| **Scan / Shift Login** | **PASS** — `zebra=False`, intent generik `barcode` (`ScanInput.ACTION`), `holder=EMP-516614bb` | DataWedge diverifikasi pada Task 10 (`ScanInput` mendukung `com.symbol.datawedge.data_string`) | Mekanisme `ScanInput` vendor-neutral (`data` / `barcode`) | **⏸ Menunggu perangkat fisik** |
| **Kiosk + PIN Keluar** | **PASS** — `applied=True`, `mLockTaskModeState=LOCKED` & `NONE` setelah 5x tap + PIN `4821` | Diverifikasi pada Task 12/20 via `e2e-device-features.ps1` | Memerlukan DO | **⏸ Menunggu perangkat fisik** |
| **Web Filter** | **PASS** — `applied=True`, `wikipedia.org` diblokir (`unknown host`), `google.com` diizinkan | Diverifikasi pada Task 12 via `e2e-device-features.ps1` | **⏸ Menunggu DO** | **⏸ Menunggu perangkat fisik** |
| **Push File** | **PASS** — `status=succeeded`, SHA-256 terverifikasi ke `/sdcard/Download/Cendoryx/` | Diverifikasi pada Task 11 (`e2e-push-file.ps1`) | **⏸ Menunggu DO** | **⏸ Menunggu perangkat fisik** |
| **Remote View / Control** | **PASS** — `user_ctrl_api30=True` (`setUserControlDisabledPackages` API 30+), `control_available=False` (Accessibility opsional belum diaktifkan di Tablet) | **PASS** — Task 22 & 23: H.264 `720x1344`, `control_available=true`, ketuk/geser/ketik Settings `wifi` lulus Chrome E2E | **⏸ Menunggu DO** | **⏸ Menunggu perangkat fisik** |
| **Reboot** | **PASS** — `boot_id` berubah pasca `DevicePolicyManager.reboot()`, agen otomatis kembali aktif & `post_reboot_ring=succeeded` | Terverifikasi pada Task 24 (`SYNCED` & Doorbell aktif setelah setup) | **⏸ Menunggu DO** | **⏸ Menunggu perangkat fisik** |

---

## 2. Temuan & Perbaikan Per Merek Selama Uji

1. **Samsung One UI (Android 11 / SDK 30):**
   - `dumpsys deviceidle whitelist` tidak otomatis memasukkan paket `Device Owner` (`idle_whitelist=False`); `StatusActivity` kini mendeteksi status `PowerManager.isIgnoringBatteryOptimizations()` dan menampilkan tombol **Nonaktifkan Optimasi Baterai** (`ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS`) serta menyembunyikan tombol khusus Xiaomi.
   - `adb shell input tap` sekuensial 5× memakan `5056 ms` (melewati `KioskExitGesture.WINDOW_MS = 3_000L`), sehingga E2E `e2e-oem-compat.ps1` mengirim 5 tap terstagger paralel (`1503 ms`).
   - Perintah `reboot` langsung mematikan perangkat sebelum HTTP ack dikirim (sesuai desain `AckLedger` sebelum `dpm.reboot()`, menunggu `ClaimLease` 5 menit bila tidak pakai cek ulang pasca-boot); harness memverifikasi perubahan `/proc/sys/kernel/random/boot_id` sekaligus `ring` baru pasca-reboot (`succeeded`).
2. **Xiaomi / MIUI (`21061110AG`, MIUI `V140`, Android 13):**
   - MIUI memblokir `adb install` dengan `INSTALL_FAILED_USER_RESTRICTED: Install canceled by user` apabila opsi Pengembang **Install via USB** belum aktif atau layar terkunci (pop-up MIUI butuh layar terbuka & konfirmasi *Install* ~10 detik), dan melarang `dpm set-device-owner` selama ada akun Mi/Google aktif.
   - Setelah *Install via USB* diaktifkan, uji langsung pada `zxukpbdqmbcqkrvg` membuktikan `StatusActivity` menampilkan tombol khusus **OPEN XIAOMI AUTOSTART SETTINGS** dan ketukan langsung membuka `com.miui.securitycenter/com.miui.permcenter.autostart.AutoStartManagementActivity`, serta **DISABLE BATTERY OPTIMIZATION** membuka `MiuiResolverActivity` tanpa crash.
   - Force Stop dari Settings dikunci pada Android 11+ (`SDK >= 30`) via `setUserControlDisabledPackages` saat Device Owner aktif.
3. **Zebra (`TC22`, Android 14):**
   - Jalur `deploy/provision-usb.ps1` + rilis APK `0.2.1` (`v5`) lulus mTLS + Doorbell + Remote Control (Task 23 & 24); QR online Setup Wizard masih menunggu proses Play Protect Appeal yang sudah didaftarkan pengguna untuk baseline SHA-256 `CDA5CD71...`.

---

## 3. Bukti Verifikasi Terakhir

- Android JVM & Lint (`agent-android`):
  - `.\gradlew :app:assembleDebug :app:testDebugUnitTest :app:lintDebug --offline -q` → **exit 0** (`OemCompatibilityTest` & seluruh unit test lulus).
- Harness multi-merek pada Samsung `SM-T515` (`RR2N500316P`):
  - `pwsh -NoProfile -File server\dev\e2e-oem-compat.ps1 -Serial RR2N500316P -IncludeReboot` → **failures: 0** (9/9 cek `PASS`).
