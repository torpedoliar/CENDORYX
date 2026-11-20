# ADR 0048: Rule pembatasan keamanan — usb, bluetooth, status_bar, developer_options, screen_capture, factory_reset, auto_time

**Status:** Diterima (2026-11-05). Melengkapi [ADR 0041](0041-policy-rule-schema-and-enforcement.md); tidak mengubahnya.

## Masalah

ADR 0041 mendukung empat rule (`kiosk`, `camera`, `password`, `install`). Daftar keamanan di
[vision.md §5](../vision.md) menuntut lebih: USB/MTP, Bluetooth, tangkapan layar, factory reset,
mode developer, status bar, dan waktu otomatis (yang menegakkan [ADR 0032 §4](0032-device-identity.md)).
Editor policy live masih berupa JSON mentah; penulis rule harus mengetahui bentuk wire dari luar kepala.

## Keputusan

### 1. Tujuh rule satu-boolean baru

Setiap rule memetakan ke panggilan Device Owner konkret; tidak ada rule tanpa jalur penerapan
(mengikuti aturan ADR 0041):

| Rule | Bentuk | Penerapan Android |
|---|---|---|
| `usb` | `{"blocked": true}` | `addUserRestriction(DISALLOW_USB_FILE_TRANSFER, DISALLOW_MOUNT_PHYSICAL_MEDIA)` |
| `bluetooth` | `{"blocked": true}` | `addUserRestriction(DISALLOW_BLUETOOTH, DISALLOW_BLUETOOTH_SHARING, DISALLOW_CONFIG_BLUETOOTH)` |
| `developer_options` | `{"blocked": true}` | `addUserRestriction(DISALLOW_DEBUGGING_FEATURES, DISALLOW_SAFE_BOOT)` |
| `factory_reset` | `{"blocked": true}` | `addUserRestriction(DISALLOW_FACTORY_RESET)` — kekuatannya tergantung OEM; lapisan MX/OEMConfig disarankan untuk perangkat Zebra/Honeywell |
| `screen_capture` | `{"blocked": true}` | `setScreenCaptureDisabled` — tersedia untuk Device Owner sejak **API 21**, jadi berlaku di semua level yang didukung (minSdk 26). *Koreksi 2026-11-20: versi awal ADR ini keliru menyebut API 34+.* |
| `status_bar` | `{"disabled": true}` | `setStatusBarDisabled` — platform bisa menolak (keyguard ber-password); boolean kembalian `false` dilaporkan **failed**, bukan applied |
| `auto_time` | `{"required": true}` | `setAutoTimeRequired` — menegakkan ADR 0032 §4 |

Validasi dua pintu dari ADR 0041 tetap: `PUT /v1/policies/{id}/draft` dan `POST .../publish`
menolak rule unknown/malformed dengan `400` yang menyebut rule-nya. Untuk rule satu-boolean ini
hanya literal `true`/`false` yang diterima (JSON `null` ditolak, bukan dibaca sebagai `false`).

### 2. Re-assert tiap pass, bukan fitur baru

`handleAgentPolicy` menjawab policy terbit penuh pada setiap fetch, dan agent menyimpan
snapshot serta **menerapkan ulang seluruh rule pada setiap pass sinkron** (`savePolicy` selalu
mengembalikan true). Artinya re-assert pembatasan sudah terjadi tiap heartbeat/doorbell —
termasuk setelah boot, karena `BootReceiver` menjadwalkan pass — tanpa mekanisme tambahan.
Perilaku ini kini dipatok oleh tes JVM (`theSamePolicyReappliesOnEveryPassSoRestrictionsReassert`).

### 3. Editor terstruktur, bukan JSON mentah

Panel Policies live mengedit rule lewat form: tiga keadaan per rule satu-boolean
(default/yes/no), editor `password` (quality + min_length) dan `kiosk` (daftar paket per baris).
"Device default" berarti kategori tidak ada di rules — agent me-reset kategori itu ke default
platform (pola ADR 0041). Kunci asing di objek rules **dipertahankan apa adanya** dan diberi
catatan di UI, sehingga draft yang ditulis klien API tidak terpotong diam-diam.

## Konsekuensi & batas jujur

- `applied_policy_version` tetap klaim klien (ADR 0038 §3); dashboard menampilkan laporan
  per-rule, bukan bukti kepatuhan kriptografis.
- `factory_reset` pada banyak build tidak menghentikan reset dari semua jalur; enforcements
  kuat butuh OEM (MX). Rule ini berlaku sebagai lapisan pertama, bukan jaminan.
- `status_bar` tidak ber efek bila perangkat memakai kredensial layar kunci (dokumentasi
  platform); penolakan dilaporkan `failed` dengan alasannya.
- `screen_capture` berlaku di semua API yang didukung (koreksi 2026-11-20; sebelumnya
  keliru dilaporkan `unsupported` di bawah API 34).

## Verifikasi

- Server: `TestValidateAcceptsSupportedRules` / `TestValidateRejectsUnknownAndMalformedRules`
  diperluas untuk ketujuh rule (termasuk `null` ditolak).
- Agent (JVM): `parsesEveryAdr0048RestrictionRule`, `adr0048MalformedPayloadsAreUnsupportedWithAReason`,
  `theSamePolicyReappliesOnEveryPassSoRestrictionsReassert`.
- Emulator: harness `e2e-emulator.ps1` menerbitkan policy ADR 0048 dan memverifikasi
  restriction platform (`dumpsys user`/`dumpsys device_policy`) serta konvergensi versi.
