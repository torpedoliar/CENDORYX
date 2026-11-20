# Cendoryx Agent (Android)

Agent Device Owner untuk Cendoryx MDM. Kotlin, `minSdk 26`, `targetSdk 34`, paket `id.cendoryx.agent`.
Kerangka awal: [ADR 0030](../docs/decisions/0030-android-agent-skeleton.md). Penyambungan ke server
(enrollment, heartbeat, antrean perintah): [ADR 0035](../docs/decisions/0035-agent-wiring.md).

## Prasyarat

- JDK 17 (`%LOCALAPPDATA%\cendoryx-tools\jdk-17.0.20.1+1`), set `JAVA_HOME` ke sana.
- Android SDK dengan `platforms;android-34` dan build-tools bawaan AGP 8.13 (35.0.0).
- `local.properties` (tidak di-commit) berisi `sdk.dir=C\:\\Users\\<anda>\\AppData\\Local\\Android\\Sdk`, atau set `ANDROID_HOME`.

## Build & tes

```powershell
$env:JAVA_HOME = "$env:LOCALAPPDATA\cendoryx-tools\jdk-17.0.20.1+1"
.\gradlew.bat :app:assembleDebug :app:testDebugUnitTest :app:lintDebug
```

92 tes JVM, 0 gagal; lint 0 error (hanya peringatan versi toolchain/`targetSdk`).

## Struktur

| Paket | Isi | Android? |
|---|---|---|
| `id.cendoryx.agent.core` | `EnrollmentConfig`, `EnrollmentRequestBuilder/Client`, `Json`, `BackoffPolicy/Retrier`, `AckLedger`, `AgentWire`, `Commands` (pemetaan + ack), `AgentSession` (state machine 401), `SyncEngine`, `HttpAgentApi` | Tidak — dites di JVM |
| `id.cendoryx.agent.store` | `AgentStore` (pref non-rahasia + state), `SecureStore` (AES-256-GCM dengan kunci Android Keystore) | Ya |
| `id.cendoryx.agent.sync` | `AgentSync` (satu pass: enroll → heartbeat → tarik → eksekusi → ack), `AndroidCommandExecutor` (notifikasi + DPM) | Ya |
| `id.cendoryx.agent.work` | `AgentScheduler` (periodik 15 menit + one-shot), `AgentSyncWorker`, `BootReceiver` | Ya |
| `id.cendoryx.agent.admin` | `CendoryxAdminReceiver`, aktivitas `GET_PROVISIONING_MODE` / `ADMIN_POLICY_COMPLIANCE`, `Provisioning` | Ya |
| `id.cendoryx.agent.service` | `HeartbeatService` (notifikasi status + pemicu penjadwalan; **bukan** loop jaringan) | Ya |
| `id.cendoryx.agent.ui` | `StatusActivity` (status, sinkron manual, konfirmasi wipe) | Ya |

## Apa yang benar-benar berjalan

1. **Provisioning selesai** → `Provisioning.accept` menyimpan server + token, memberi izin
   `READ_PHONE_STATE`/`POST_NOTIFICATIONS` ke dirinya sendiri (Device Owner), lalu menjadwalkan
   `AgentScheduler.schedulePeriodic` + satu `syncNow`.
2. **Enroll** → `POST {server}/v1/agent/enroll` dengan body `{"device":{…}}` (termasuk `device_key`
   turunan SHA-256 serial). Kredensial dari respons 201 disimpan terenkripsi; token QR dihapus.
3. **Policy + heartbeat** → `GET /v1/agent/policy` lalu `POST /v1/agent/heartbeat` setiap 15 menit
   (WorkManager), sekali setelah boot, sekali setelah enroll, dan saat tombol "Sinkron sekarang" /
   "Mulai layanan" ditekan. Snapshot policy disimpan dengan commit sinkron sebelum
   `policy_version_seen` dilaporkan; rules belum diterapkan (ADR 0038).
4. **Perintah** → `GET /v1/agent/commands?limit=5`. `lock`/`reboot` lewat `DevicePolicyManager`,
   `message` jadi notifikasi, `wipe` **tidak** dijalankan dan **tidak langsung di-ack** (lihat di bawah); command lain lalu
   `POST /v1/agent/commands/{id}/ack`.
5. **401/403** → kredensial dihapus, status "perlu daftar ulang", tidak ada retry (tidak ada loop).
6. **Backoff** → eksponensial dengan jitter, basis 2 s, cap 60 s, 4 percobaan; id perintah yang sudah
   di-ack diingat (maks 256) sehingga tidak pernah dieksekusi/di-ack dua kali.

## Pengaman wipe

`wipe` dari server **tidak pernah** dieksekusi otomatis. Agent menyimpan perintah itu sebagai wipe
tertunda dan **tidak meng-ack saat delivery**, sehingga server tetap menganggapnya claimable sampai
operator memutuskan. Eksekusi hanya lewat dua dialog di `StatusActivity` ("Lanjutkan" → "HAPUS"),
setelah itu agent meng-ack `succeeded`; tombol "Abaikan" meng-ack `failed`. Hanya agent yang benar-benar
Device Owner yang boleh menjalankannya. Perintah yang sudah lewat `expires_at` ditolak dan di-ack
`failed`.

## Uji provisioning manual (emulator, debug)

```powershell
adb install app\build\outputs\apk\debug\app-debug.apk
adb shell dpm set-device-owner id.cendoryx.agent/.admin.CendoryxAdminReceiver
```

`dpm set-device-owner` **tidak** membawa `ADMIN_EXTRAS_BUNDLE`, jadi status akan "belum dikonfigurasi"
dan tidak ada enrollment. Alur QR penuh butuh APK yang ditandatangani dan URL unduhan (ADR 0030),
plus token enrollment dari server.

Build **debug** juga memiliki `DebugProvisionReceiver` (hanya ada di `src/debug/AndroidManifest.xml`,
tidak pernah masuk APK release) untuk harness emulator. Receiver dilindungi permission platform
`android.permission.DUMP`, jadi hanya `adb shell`/alat debug yang memegang permission itu yang bisa
mengirim konfigurasi. Jalankan [harness e2e](../server/dev/e2e-emulator.ps1) mengikuti
[runbook emulator](../docs/runbooks/android-emulator-agent-loop.md).

## Batas yang jujur

- Provisioning QR dan `lock`/`reboot` belum diuji di perangkat nyata; `wipe` belum dijalankan
  end-to-end. Enrollment, heartbeat, policy fetch, dan `message` sudah diuji di emulator (lihat
  [runbook](../docs/runbooks/android-emulator-agent-loop.md)).
- *(Diperbarui 2026-11-20)* mTLS dengan kunci Keystore + attestation dan pin SPKI server
  sudah ada (ADR 0032, 0042, 0043); bearer hanya fallback bila server tidak mewajibkan mTLS.
- Rule policy diterapkan per rule dan dilaporkan applied/partial (ADR 0041, 0048);
  doorbell long-poll + outbox event ada (ADR 0044). Tanpa FCM.
- Layar operator mengikuti design-system §8: Shift Login scan-first (siaran scanner
  `id.cendoryx.agent.SCAN` dari DataWedge/Honeywell, atau keyboard-wedge + Enter), umpan balik
  warna + getar + bunyi, target ≥ 56dp, progres enrollment; launcher kiosk terang dengan
  status strip. Belum ada: keluar kiosk "logo 5× + PIN", layar app/situs diblokir, izin
  remote view (pratinjau desain ada di Agent simulator dashboard).
- Latensi perintah tanpa long-poll aktif = periode 15 menit + Doze (lihat [runbook pengerasan](../docs/runbooks/agent-hardening.md)).
- `device_key` hasil minted (saat serial tidak terbaca) tidak stabil setelah factory reset.
