# Task 25 — Multi-Brand Android Compatibility & Battery Hardening Spec

**Date:** 2026-11-26  
**Status:** Approved for Implementation  
**Scope:** Task 25 of `docs/plans/2026-11-pilot-plan.md`

---

## 1. Goal

Menyediakan bukti kompatibilitas lintas merek Android (`Zebra`, `Samsung`, `Xiaomi`, `Honeywell`, `Android 9–14`) dengan perbaikan manajemen baterai/Doze OEM dan satu harness uji tergeneralisasi yang menghasilkan laporan matriks jujur.

## 2. Android Agent Improvements (All Brands & Xiaomi MIUI/HyperOS)

1. **`OemCompatibility`** (`agent-android/.../core/OemCompatibility.kt`, murni JVM + unit tests):
   - Mengklasifikasikan profil OEM (`ZEBRA`, `SAMSUNG`, `XIAOMI`, `HONEYWELL`, `GENERIC`) dari `Build.MANUFACTURER` (case-insensitive, mencakup `Xiaomi`, `Redmi`, `POCO`).
   - Menentukan apakah peringatan optimasi baterai harus ditampilkan (`!ignoringBatteryOptimizations || isXiaomi(manufacturer)`) serta memberikan konstanta intent MIUI Autostart (`com.miui.securitycenter/.permcenter.autostart.AutoStartManagementActivity` / `miui.intent.action.OP_AUTO_START`).
2. **Device Owner User-Control Protection (`AndroidPolicyApplier.kt`):**
   - Pada Android 11+ (`Build.VERSION.SDK_INT >= 30`), saat Device Owner aktif di akhir `applyAll`, panggil `dpm.setUserControlDisabledPackages(admin, listOf(context.packageName))` agar *Force stop*, *Clear data*, dan penghentian paksa latar belakang oleh pengguna/UI OEM ditolak OS.
3. **Battery Optimization & Xiaomi Autostart Onboarding (`AndroidManifest.xml`, `StatusActivity.kt`, `activity_status.xml`, `strings.xml`):**
   - Tambah izin `android.permission.REQUEST_IGNORE_BATTERY_OPTIMIZATIONS`.
   - Di `StatusActivity`, tampilkan kartu peringatan ringkas + tombol **"Matikan Optimasi Baterai"** saat `PowerManager.isIgnoringBatteryOptimizations(packageName) == false`, serta tombol pintas **Autostart MIUI** khusus bila `OemCompatibility.isXiaomi(Build.MANUFACTURER)` bernilai true. Sembunyikan otomatis ketika optimasi baterai sudah diabaikan (kecuali hint Autostart Xiaomi bila belum aktif).

## 3. Generalized Multi-Brand Harness (`server/dev/e2e-oem-compat.ps1`)

- Parameter: `-Serial` (wajib), `-ApiPort 18781`, `-AgentPort 18782`, `-ReportPath` (opsional JSON/Markdown), `-IncludeReboot`, `-SkipRemoteView`.
- Langkah adaptif per perangkat:
  1. Deteksi `manufacturer`, `model`, `release`, `sdk`, `ro.radio.noril`, status `Device Owner`, dan jenis build (`debug` vs `release`).
  2. Jika build `debug`: uji clean re-enroll via `DEBUG_RESET` + `DEBUG_PROVISION`; jika build `release`: verifikasi enrollment aktif saat ini / mTLS heartbeat & Doorbell latency langsung.
  3. **Matriks fitur:** Heartbeat + Doorbell + `deviceidle` Doze check (`force-idle`), Inventaris (IMEI jika ada radio seluler, MAC/SSID/IP), Shift Login scan broadcast (`Zebra DataWedge` intent dan generic broadcast), Kiosk + Exit PIN, Web Filter (`dns.google` / domain uji terblokir + reload aturan hidup), `push_file` (upload file via `/v1/files`, kirim command, verifikasi file mendarat & terhapus bersih), `Remote View / Control` (`control_available` / `RemoteSessionService` & modal/API check), `setUserControlDisabledPackages` (API 30+), dan `Reboot` (opsional flag `-IncludeReboot` agar non-destruktif default atau penuh saat diminta).
  4. Mencetak tabel ringkas hasil `PASS` / `FAIL` / `SKIPPED (alasan jujur)`.

## 4. Compatibility Matrix Report (`docs/reports/task25-compatibility-matrix.md`)

- Menyimpan tabel matriks resmi berisi perangkat fisik yang benar-benar teruji (kolom: Merek & Model, Android/API, Build, Enroll, Heartbeat/Doze, 8-jam Idle, Kiosk, Web Filter, `push_file`, Inventaris, Remote View/Control, Reboot, Catatan OEM).
- Merek atau durasi (seperti 8 jam layar mati nyata, Honeywell, atau Xiaomi full Device Owner ketika akun belum dihapus) dicatat jujur dengan status `⏸ Menunggu perangkat fisik / durasi 8 jam` tanpa klaim palsu.
