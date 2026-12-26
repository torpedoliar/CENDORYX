# ADR 0035: Menyambungkan agent Android ke lingkaran server — enrollment, heartbeat, dan antrean perintah

**Status:** Diterima (2026-11-02). Aliran `ws/i-agent` (Gelombang 2, "Agent tersambung"). Memakai
protokol [ADR 0031](0031-agent-protocol.md) dan [ADR 0034](0034-agent-loop.md), kredensial
[ADR 0033](0033-enrollment-completion.md), dan melengkapi kerangka [ADR 0030](0030-android-agent-skeleton.md).

Dokumen terkait: [pengerasan agent](../runbooks/agent-hardening.md) · [ADR 0028 pengaman wipe](0028-device-commands.md) ·
[ADR 0032 identitas perangkat](0032-device-identity.md).

## Masalah

Setelah ADR 0033 dan ADR 0034, server sudah punya `POST /v1/agent/enroll`, `POST /v1/agent/heartbeat`,
`GET /v1/agent/commands` dan `POST /v1/agent/commands/{id}/ack`. Agent Android (stream D) sudah punya
`EnrollmentRequestBuilder` dan `EnrollmentClient`, tetapi:

- tidak ada kode yang **memanggil** enrollment setelah provisioning selesai;
- kredensial perangkat tidak pernah disimpan, karena respons 201 belum diurai;
- `HeartbeatService` hanya notifikasi foreground tanpa loop jaringan dan tanpa penjadwalan;
- tidak ada yang menarik perintah, menjalankannya, atau meng-ack hasilnya;
- tidak ada penanganan `401` dan tidak ada pengaman agar agent tidak mengirim ack dua kali.

Akibatnya perangkat yang di-provision tetap "offline" dan perintah admin tetap `queued` selamanya.
ADR ini mencatat apa yang disambungkan, bagaimana, dan apa yang **belum**.

## Keputusan

### 1. Enrollment dipicu provisioning, dijalankan WorkManager

- `Provisioning.accept` memakai `AgentStore.applyConfig`: menyimpan server URL + token, lalu
  **mempertahankan kredensial** bila server tidak berubah dan perangkat sudah terdaftar. Ini penting
  karena Android 10+ bisa mengirim `PROFILE_PROVISIONING_COMPLETE` **dan** `ADMIN_POLICY_COMPLIANCE`;
  tanpa aturan ini, pass kedua akan menghapus kredensial yang masih sah, dan bila token sudah terpakai
  handset bisa tertinggal tanpa kredensial.
- Saat kredensial dipertahankan, token QR **tidak** disimpan (tidak ada gunanya menyimpan rahasia
  sekali pakai); saat enrollment diperlukan, token disimpan di penyimpanan terenkripsi (§2).
- Tidak ada foreground service yang dijalankan dari receiver/aktivitas provisioning: Android 12+
  membatasi start FGS dari latar. Provisioning hanya menjadwalkan `AgentScheduler.schedulePeriodic`
  dan satu `syncNow` (WorkManager `OneTimeWorkRequest`, `ExistingWorkPolicy.REPLACE`).
- `device_key` adalah SHA-256 dari serial hardware dengan awalan `sn-` — **persis** fallback server
  (ADR 0033 §7), sehingga retry setelah respons hilang merotasi perangkat yang sama, bukan membuat baris
  baru. Bila serial tidak terbaca (butuh `READ_PHONE_STATE` + Device Owner), agent membuat kunci acak
  `agent-<32 hex>` dan menyimpannya; kunci ini stabil antar-restart tetapi **tidak** bertahan pada
  factory reset (server membuat baris perangkat baru setelah QR baru).
- Device Owner memberi dirinya sendiri `READ_PHONE_STATE` dan (API 33+) `POST_NOTIFICATIONS` lewat
  `DevicePolicyManager.setPermissionGrantState` saat provisioning. Gagal memberi izin tidak
  menggagalkan provisioning: agent hanya kehilangan serial/notifikasi dan tetap jalan.
- Enrollment diulang dengan backoff (basis 2 s, cap 60 s, 4 percobaan) untuk `408/429/5xx`/I/O.
  `403` dari server adalah **penolakan final** (token salah/habis/dicabut): agent pindah ke
  status "perlu daftar ulang" dan berhenti mencoba. Token yang sudah berhasil dipakai dihapus.

### 2. Penyimpanan kredensial: AES-GCM dengan kunci Android Keystore (tanpa dependensi baru)

Keputusan: **tidak** memakai `androidx.security:security-crypto`. Alasan:

| Aspek | `androidx.security` | Implementasi sendiri (`store/SecureStore.kt`) |
|---|---|---|
| Status | `EncryptedSharedPreferences` 1.0.0 stabil; 1.1.0 masih alpha dan sudah *deprecated* | kode sendiri, ±90 baris, mudah dibaca |
| Dependensi | menambah Tink + library pendukung | nol dependensi baru; hanya `AndroidKeyStore` + `javax.crypto` |
| Perilaku | API pref-nya menggantikan seluruh file | pref biasa + enkripsi per nilai, mudah diuji manual |
| Risiko | API alpha berubah; kunci dikelola library | kesalahan kripto sendiri (lihat mitigasi) |

Implementasi: satu kunci AES-256-GCM di `AndroidKeyStore` (alias `cendoryx_agent_secrets_v1`,
`setUserAuthenticationRequired(false)`, non-exportable), IV 12 byte acak per enkripsi dari `Cipher`,
tag 128 bit, ciphertext disimpan sebagai `base64(iv).base64(ct)` di SharedPreferences privat
(`cendoryx_agent_secure`). Nilai yang disimpan: token enrollment dan kredensial perangkat (JSON
`{device_id, tenant_id, group_id, secret, expires_at}`). Metadata non-rahasia (server, fase, id
perangkat, id perintah yang sudah di-ack, wipe tertunda, hasil sync terakhir) ada di
`cendoryx_agent`. Keduanya dikecualikan dari backup (`allowBackup=false`, `data_extraction_rules`).

Mitigasi kesalahan sendiri: hanya dua operasi (enkripsi/dekripsi), GCM dipilih agar ciphertext yang
diubah gagal didekripsi (bukan menghasilkan plaintext sampah), dan bila dekripsi gagal nilai itu
**dihapus** dan agent dianggap perlu daftar ulang (fail closed, bukan fail open). Tidak ada kripto
buatan sendiri: yang ditulis hanyalah pemanggilan `Cipher` standar.

**Model ancaman (jujur):**

| # | Ancaman | Mitigasi | Sisa risiko |
|---|---|---|---|
| K1 | File prefs terbaca (adb bug report, backup, file manager, aplikasi lain) | Kunci di Keystore, ciphertext di pref privat, backup dimatikan | — |
| K2 | Perangkat di-root / app UID dikompromikan | Kunci non-exportable, hanya bisa dipakai UID aplikasi | Penyerang dengan akses UID itu bisa meminta Keystore mendekripsi; bearer tetap bisa dicuri |
| K3 | Kunci hilang (factory reset, lock screen dihapus) | Kunci ikut hilang; agent gagal dekripsi lalu re-enroll | Perlu QR baru (sesuai ADR 0032) |
| K4 | Kredensial dipakai dari perangkat lain | Kredensial bearer 90 hari (ADR 0033) | Belum ada mTLS/attestation; target akhir ADR 0032 |
| K5 | Rahasia bocor lewat log/crash/UI | `toString()` menyamarkan; UI hanya menampilkan "tersimpan"/maskeran token; tidak ada log nilai | Log sistem di luar kendali aplikasi |

Kredensial **tidak pernah** dicetak ke log, tidak masuk `Intent`, tidak ditampilkan penuh di layar
status, dan tidak pernah dikirim ke URL (selalu header `Authorization: Bearer`).

### 3. Heartbeat & doorbell: HeartbeatService pemilik long-poll, WorkManager 15 menit sebagai penjaga (diperbarui A2, 2026-12-26)

- Menggantikan keputusan lama "`HeartbeatService` bukan pemilik loop". Satu titik mulai: akhir `AgentSync.runOnce` bila `ENROLLED`, Device Owner, dan layanan belum jalan (mencakup QR/USB, boot, update agent, dan pemulihan setelah proses mati). `onStartCommand` tidak lagi memanggil `syncNow` agar tidak berputar.
- `HeartbeatService` memakai tipe `systemExempted` di Android 14+ untuk Device Owner (menghindari batas 6 jam `dataSync` dan larangan start dari `BOOT_COMPLETED` di Android 15); bukan Device Owner tetap `dataSync` tanpa loop.
- Loop doorbell berjalan di luar kunci `AgentSync.runOnce`. Ada alasan -> `runOnce` tanpa hold (ulangi selama `claimed = 5`), cursor disimpan **sesudah** sync berhasil. Kosong sesudah hold selesai -> langsung tahan lagi tanpa sync. Early empty 200 / error berjaringan -> revert hold, kunci 6 jam, backoff 2–300 dtk. Jaringan hilang -> tunggu `NetworkCallback` tanpa mengunci 6 jam. `wake` ditandai per koneksi. `401/403/404/410` -> `REENROLL_REQUIRED` dan layanan berhenti.
- WorkManager `PeriodicWorkRequestBuilder<AgentSyncWorker>(15, MINUTES)` tetap berjalan sebagai penjaga. Di mode Doze tanpa charger, jaringan tetap bisa ditangguhkan sehingga tidak dijanjikan "segera". Perkiraan baterai: hold 270 dtk ≈ 13 bangun/jam (tanpa wakelock tetap).

### 4. Antrean perintah: tarik 5, jalankan, ack sekali

- `GET /v1/agent/commands?limit=5` setiap pass (server men-clamp ke 50; 5 dipilih agar satu putaran
  pendek dan kegagalan satu perintah tidak menahan empat lainnya).
- Pemetaan (fungsi murni `CommandMapping`):

| Tipe | Aksi | Ack |
|---|---|---|
| `lock` | `DevicePolicyManager.lockNow()` (wajib Device Owner) | `succeeded`; gagal → `failed` + alasan |
| `reboot` | `DevicePolicyManager.reboot(admin)` (API 24+, semua perangkat didukung) | idem |
| `message` | notifikasi kanal `agent_commands` (IMPORTANCE_HIGH), teks payload | idem; notifikasi mati → `failed` |
| `wipe` | **tidak dieksekusi** — disimpan sebagai wipe tertunda untuk UI | `failed` + `"wipe requires on-device confirmation"` |
| lainnya | tidak dijalankan | `failed` + `"unsupported command type: …"` |

- Perintah kedaluwarsa (`expires_at <= now`) tidak dieksekusi dan di-ack `failed` dengan
  `"command expired before execution"`.
- **Ack sekali**: `AckLedger` menyimpan maksimum 256 id terakhir (FIFO) dan dipersistensikan ke pref.
  Id yang sudah tercatat tidak pernah dieksekusi/di-ack lagi. `404` pada ack berarti server menganggap
  perintah itu sudah selesai (atau bukan milik perangkat) → dianggap selesai, bukan error yang diulang.
  `400` juga dicatat agar tidak menjadi loop panas. Pengulangan ack hanya terjadi **di dalam** retry
  jaringan sebelum sukses pertama; server menolak ack kedua dengan `404` (ADR 0034 §5).
- **Retry**: backoff eksponensial dengan *equal jitter* — `upper = min(cap, base·2^attempt)`,
  `delay ∈ [upper/2, upper]`, basis 2 s, cap 60 s, maksimum 4 percobaan per operasi (heartbeat, klaim,
  ack, enrollment). Jitter mencegah seluruh armada menyerbu server serentak setelah Wi-Fi pabrik pulih.
- `wipe`: satu-satunya jalan eksekusi adalah dialog ganda di `StatusActivity` ("Lanjutkan" lalu
  "HAPUS"), lalu `dpm.wipeData(0)`. `wipeData` hanya dipanggil bila `isDeviceOwnerApp` benar.
  Ack `succeeded` dikirim **setelah** platform menerima `wipeData` dan sebelum perangkat reset; ack
  itu bisa hilang karena reset lebih cepat, jadi pencabutan kredensial tidak boleh bergantung padanya
  (ADR 0032 sudah menetapkan fallback 24 jam). Menekan "Abaikan" hanya menghapus penanda lokal; perintah
  tetap tercatat `failed` di server.

  Wipe tertunda juga menyimpan `expires_at` perintah. Konfirmasi setelah TTL 24 jam server lewat
  **ditolak** (`WipeResult.EXPIRED`), karena menghapus perangkat berhari-hari setelah admin memintanya
  bukan lagi keputusan yang sah.

### 5. Baterai dan Doze

- WorkManager memakai `JobScheduler`; eksekusi digabung platform dan ditunda saat Doze. Perangkat shift
  yang di-charge tidak terkena Doze sama sekali; perangkat di rak bisa tertunda sampai keluar dari
  idle. Ini **keterbatasan yang diterima** (ADR 0031 §2): tanpa FCM high-priority (tidak tersedia di
  on-prem tanpa GMS) tidak ada mekanisme yang membangunkan perangkat dari Doze.
- Foreground service tidak dipakai untuk menjaga koneksi; tidak ada long-poll di implementasi ini.
  Latensi perintah karenanya = periode WorkManager (15 menit) + waktu tunggu Doze. Bila pilot
  menunjukkan p95 > 60 detik, ADR 0031 memicu jalur MQTT/long-poll — bukan menambah FGS.
- Prosedur pengukuran ada di [runbooks/agent-hardening.md](../runbooks/agent-hardening.md) R1/R3;
  implementasi ini mengisi `acked_at` sehingga kueri latensi R3 akhirnya punya data.

### 6. Batas implementasi (apa yang **tidak** dilakukan)

- Tidak ada mTLS/pinning server (ADR 0032 masih usulan). Jalur data tetap bearer di atas TLS sistem.
- Tidak ada `GET /v1/agent/policy`; policy tidak diterapkan ke perangkat.
- Tidak ada doorbell/long-poll/FCM: perintah hanya tiba pada pass berikutnya.
- Tidak ada outbox event perangkat dan tidak ada job penyapu kedaluwarsa di server (ADR 0034).
- Tidak ada rotasi kredensial otomatis; kredensial kedaluwarsa (90 hari) → status perlu daftar ulang.
- Tidak ada penjadwalan adaptif per policy; interval 15 menit masih konstan.
- `BOOT_COMPLETED` hanya diterima setelah aplikasi pernah dijalankan (aturan Android untuk aplikasi
  yang baru dipasang) — pada perangkat ter-provisioning aturan itu sudah terpenuhi.

## Konsekuensi

**Positif**
- Perangkat yang di-provision langsung mendaftar, muncul online, dan menerima `lock`/`reboot`/`message`
  tanpa langkah manual.
- Seluruh keputusan (backoff, pemetaan perintah, ack-once, transisi 401) ada di Kotlin murni dan
  diuji di JVM; lapisan Android hanya efek samping.
- Tidak ada dependensi runtime baru selain WorkManager; HTTP/JSON tetap tanpa pustaka pihak ketiga.

**Negatif / risiko**
- Latensi perintah sampai 15 menit + Doze (lihat §5).
- Bearer 90 hari di Keystore adalah jembatan, bukan target akhir; pencurian kredensial masih mungkin
  pada perangkat yang di-root.
- `device_key` hasil minted tidak stabil setelah factory reset; identitas kriptografis menunggu ADR 0032.
- Notifikasi `message` bergantung pada izin `POST_NOTIFICATIONS`; bila Device Owner gagal
  memberikannya, perintah di-ack `failed` (jujur, bukan sukses palsu).

## Alternatif yang ditolak

- **Foreground service sebagai loop utama**: dibatasi Android 12+/15, butuh notifikasi permanen, dan
  tetap tidak menembus Doze. WorkManager lebih tepat untuk cadence 15 menit.
- **`androidx.security:security-crypto`**: lihat tabel §2 — alpha/deprecated dan menambah Tink untuk
  dua operasi.
- **Menyimpan kredensial plaintext di pref privat**: siapa pun yang bisa membaca file (bug report,
  backup yang salah konfigurasi, file manager di perangkat yang di-root) langsung memegang kredensial.
- **Ack sebelum eksekusi**: akan mencatat sukses untuk perintah yang gagal dijalankan.
- **Menjalankan `wipe` otomatis lalu meminta konfirmasi belakangan**: tidak ada "belakangan" setelah
  data hilang; ADR 0028 §4 sudah menetapkan konfirmasi sebagai prasyarat.
- **Mengulang ack tanpa batas saat server menjawab 404**: loop panas dan riwayat palsu.

## Verifikasi

- `gradlew.bat :app:assembleDebug :app:testDebugUnitTest :app:lintDebug` → **BUILD SUCCESSFUL** (JDK 17,
  compileSdk 34, WorkManager 2.9.1).
- 85 tes JVM, 0 gagal: `BackoffTest` 7 (batas jitter, cap, jumlah percobaan, validasi policy),
  `AckLedgerTest` 6 (ingat id, dedup, eviksi FIFO, restore, kapasitas), `CommandMappingTest` 8
  (empat perintah MVP, pesan kosong/terlalu panjang, tipe tak dikenal, sanitasi alasan ack),
  `AgentSessionTest` 8 + `AgentWireTest` 15 (state machine 401 → perlu daftar ulang, normalisasi
  state, builder/parser wire, klasifikasi status, encoding id), `SyncEngineTest` 19 (tanpa kredensial
  tidak menyentuh jaringan, 401 menghentikan pass, fase perlu-daftar-ulang tidak pernah memanggil
  jaringan, perintah dieksekusi+ack sekali, replay tidak dieksekusi ulang, wipe tidak pernah dieksekusi,
  perintah kedaluwarsa, retry ack dengan backoff, 404 dianggap selesai, 400 tidak menjadi loop,
  enrollment sukses/ditolak/retry), `EnrollmentConfigTest` 10 dan `EnrollmentRequestBuilderTest` 12
  (bentuk body `device_key`/serial opsional, respons 201 + kredensial, rahasia tidak bocor di
  `toString`).
- **Belum** dijalankan di emulator atau perangkat fisik: provisioning QR end-to-end, `lock`/`reboot`
  nyata, notifikasi `message`, dan dialog wipe belum diuji di Android. Klaim di atas hanya berlaku
  untuk logika dan build, bukan perilaku perangkat.

## Sumber
- WorkManager periodic work & minimum interval: https://developer.android.com/topic/libraries/architecture/workmanager/how-to/define-work
- Doze & App Standby: https://developer.android.com/training/monitoring-device-state/doze-standby
- FGS types & batas waktu: https://developer.android.com/develop/background-work/services/fg-service-types
- Android Keystore: https://developer.android.com/privacy-and-security/keystore
- `DevicePolicyManager.lockNow/reboot/wipeData`: https://developer.android.com/reference/android/app/admin/DevicePolicyManager
- `setPermissionGrantState` (Device Owner): https://developer.android.com/reference/android/app/admin/DevicePolicyManager#setPermissionGrantState(android.content.ComponentName,%20java.lang.String,%20java.lang.String,%20int)