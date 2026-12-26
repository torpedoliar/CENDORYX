# ADR 0049: Kiosk multi-app — launcher Cendoryx sebagai home terkelola

**Status:** Diterima (2026-11-06). Melengkapi [ADR 0041](0041-policy-rule-schema-and-enforcement.md) (rule `kiosk`) dan UX single-app dari ADR 0045; tidak mengubah keduanya.

## Masalah

Rule `kiosk` hanya mengunci lock task packages; dengan satu paket, StatusActivity mem-pin dirinya sendiri. Allowlist multi-paket tidak punya pegangan UX: tidak ada yang mem-pin, pengguna bisa keluar dari kiosk dengan menekan home, dan dashboard tidak bisa membedakan "kiosk jalan" dari "kiosk setengah jalan".

## Keputusan

### 1. KioskPlan — keputusan murni, diuji JVM

`core/KioskPlan.forAllowlist(allowlist, agentPackage, isInstalled)` memetakan bentuk allowlist ke satu rencana:

| Bentuk | Rencana | Alasan |
|---|---|---|
| kosong | `NONE` | kiosk dimatikan; state direset |
| 1 paket = agent | `SELF_PIN` | StatusActivity mem-pin dirinya (pola ADR 0045) |
| 1 paket lain, terpasang | `LAUNCHER` | launcher Cendoryx menjadi home, mengunci perangkat, lalu membuka target setelah jeda 5 detik (diperbarui 2026-12-26) |
| 1 paket lain, tidak terpasang | `FAILED` + alasan | tidak ada yang bisa mem-pin; laporkan jujur, jangan setengah jalan |
| >1 paket, agen ikut | `LAUNCHER` | launcher menjadi home dan mem-pin dirinya |
| >1 paket, agen tidak ikut | `FAILED` + alasan | tanpa launcher tidak ada yang menahan pengguna |

Rencana `FAILED` tidak meninggalkan setengah state: lock task packages dan home override justru direset.

### 2. Launcher kiosk = home terkelola

Saat rencana `LAUNCHER`, applier memanggil `addPersistentPreferredActivity` (filter MAIN/HOME/DEFAULT) ke `KioskLauncherActivity` — pola standar EMM kiosk; pengguna berpindah antar aplikasi yang diizinkan tetapi tidak bisa keluar. Launcher menampilkan tile besar per aplikasi (Clean Industrial: latar gelap, label besar); paket yang belum terpasang tampil redup dan tak bisa diklik — jujur, bukan disembunyikan.

### 3. Clear: serahkan ke home sistem

Keanehan platform: DO `addPersistentPreferredActivity` mendaftarkan agent sebagai pemegang **role HOME**, dan tidak ada API publik untuk mencabut role itu — `clearPackagePersistentPreferredActivities` menghapus preferensi DO tetapi bukan role holder. Finish() saja membuat home memantul kembali ke launcher. Maka saat rencana bukan `LAUNCHER`, launcher menyerahkan ke home sistem secara eksplisit (kandidat HOME sistem pertama yang bukan dirinya) lalu finish. Kontrak untuk pengguna: menekan home mendarat di home sistem — diverifikasi end-to-end di emulator, bukan lewat output internal `resolve-activity`.

### 4. Kiosk satu aplikasi asing (A1, diperbarui 2026-12-26)

Aplikasi biasa tidak memanggil `startLockTask()`. Maka untuk satu paket asing (baik `layout.mode == "single"` maupun allowlist 1 paket), `KioskResolver`/`KioskPlan` memilih `LAUNCHER` dengan `autoLaunchPackage` = target dan `lockTaskPackages` berisi agent + target + companion. `KioskLauncherActivity` mengunci dirinya lebih dulu (`minSdk 26`, tanpa `ActivityOptions.setLockTaskEnabled`), memberi jeda 5 detik bagi teknisi (ketukan header membatalkan pembukaan otomatis), lalu membuka target. Bila target sedang diperbarui (tidak punya intent peluncuran), layar menulis "sedang diperbarui" dan mencoba ulang tiap 2 detik. Tiga kali kembali dalam 10 detik memicu jeda 60 detik dan melaporkan `FAILED` dengan alasan `kiosk_app_crashing`. Bila `lockTaskModeState != LOCKED`, applier melaporkan `FAILED` dengan alasan `kiosk_not_locked`. `onLockTaskModeExiting` di luar jeda PIN memicu sync.

## Batas jujur

- Role HOME tetap menunjuk agent setelah kiosk clear; redirect menutup pengalaman, tetapi satu lompatan tetap terjadi. Bila Android kelak menyediakan API manajemen role untuk DO, ganti redirect menjadi pencabutan role.
- `resolve-activity` bisa masih menampilkan launcher Cendoryx; yang diuji adalah perilaku ujung-ke-ujung (aktivitas yang benar-benar muncul di depan), bukan output alat internal.

## Verifikasi

- JVM: `KioskPlanTest` (8 kasus: NONE, SELF_PIN agent/target asing, FAILED target hilang, LAUNCHER, FAILED tanpa launcher, duplikat, alasan).
- Emulator (`dev/e2e-emulator.ps1`, fase ADR 0049): policy multi-app (agent + Settings) diterapkan → home resolves ke `KioskLauncherActivity` → `mLockTaskModeState=LOCKED` → pindah ke Settings tetap `LOCKED` → clear (allowlist kosong) → `applied=4`, tekan home mendarat di home sistem, lock task `NONE`. Semua 50 check harness hijau.
- TC22 tidak tersentuh (§4.1) — fase kiosk hanya di emulator.
