# ADR 0030: Kerangka agent Android — jalur provisioning Device Owner

**Status:** Diterima (2026-11-02). Melanjutkan [ADR 0006](0006-android-agent.md) dan [ADR 0014](0014-enrollment-policy-model.md). Aliran kerja D (Gelombang 1).

## Konteks
Agent harus menjadi **Device Owner** (perangkat milik perusahaan) dan menerima alamat server + token pendaftaran dari QR provisioning. Protokol agent–server (aliran F) dan endpoint enrollment (aliran C) belum ada, jadi kerangka ini memisahkan logika murni dari lapisan Android agar bisa dites di JVM dan disambungkan nanti tanpa membongkar ulang.

## Keputusan

### 1. Proyek
- `agent-android/`, satu modul `:app`, Kotlin, paket `id.cendoryx.agent`, `minSdk 26`, `compileSdk`/`targetSdk 34`. Platform 36 juga terpasang; 34 dipilih sesuai rencana kerja dan baru dinaikkan setelah diuji di emulator (peringatan lint `OldTargetApi` diterima secara sadar).
- AGP 8.13.0, Kotlin 2.0.21, Gradle wrapper 8.14.3 (`bin`, checksum SHA-256 dipaku di `gradle-wrapper.properties`). Build-tools memakai default AGP (35.0.0; 34.0.0 di bawah minimum AGP 8.13).
- **Tanpa dependensi runtime pihak ketiga**: HTTP lewat `HttpURLConnection`, JSON lewat codec mini sendiri (`core/Json.kt`, karena `org.json` hanya stub di classpath tes JVM), UI tanpa AppCompat/Compose. Satu-satunya dependensi adalah JUnit 4 untuk tes. Compose (ADR 0006) ditunda sampai ada layar yang membutuhkannya.

### 2. Jalur provisioning Device Owner
| Android | Alur | Komponen |
|---|---|---|
| 8–9 (API 26–28) | QR/NFC → setup wizard memasang APK → broadcast `PROFILE_PROVISIONING_COMPLETE` | `CendoryxAdminReceiver.onProfileProvisioningComplete` |
| 10+ (API 29+) | Setup wizard memanggil `GET_PROVISIONING_MODE` (selalu dijawab `PROVISIONING_MODE_FULLY_MANAGED_DEVICE`; dibatalkan bila daftar mode yang diizinkan di API 31+ tidak memuatnya), lalu `ADMIN_POLICY_COMPLIANCE` sebagai Device Owner | `GetProvisioningModeActivity`, `AdminPolicyComplianceActivity` |

- Kedua aktivitas dilindungi `android:permission="android.permission.BIND_DEVICE_ADMIN"` sehingga hanya sistem yang bisa memanggilnya.
- Komponen admin untuk payload QR: `id.cendoryx.agent/.admin.CendoryxAdminReceiver`. `device_admin.xml` hanya meminta policy yang relevan untuk perintah MVP (kunci, wipe, kata sandi, kamera).
- Kedua jalur memanggil `Provisioning.accept` yang idempoten (konfigurasi lama ditimpa), jadi di Android 10+ yang bisa menerima keduanya tidak ada duplikasi.
- `ADMIN_POLICY_COMPLIANCE` **selalu** mengembalikan `RESULT_OK`: QR yang salah tidak boleh menggagalkan setup; kode kesalahan disimpan dan ditampilkan di layar status.

### 3. `PROVISIONING_ADMIN_EXTRAS_BUNDLE`
Kunci `server` dan `token` (ADR 0014). `PersistableBundle` diratakan menjadi `Map` lalu diurai oleh `EnrollmentConfig.parse` (Kotlin murni):
- Tanpa bundle / tanpa kedua kunci → `Missing` (mis. `adb shell dpm set-device-owner`).
- `server` wajib **HTTPS**; tanpa userinfo, query, atau fragment; dinormalisasi (skema/host huruf kecil, tanpa garis miring akhir).
- `http://` hanya diterima di **build debug** (`BuildConfig.ALLOW_CLEARTEXT_DEV`) dan hanya untuk `localhost`, `127.0.0.1`, `::1`, `10.0.2.2` (alias host emulator). Build release menolak semua cleartext; `network_security_config` release juga melarang cleartext dan hanya memercayai CA sistem (overlay debug di `src/debug` membuka cleartext untuk host tersebut saja).
- `token`: 1–512 karakter dari himpunan aman URL/base64 (`A-Z a-z 0-9 . _ ~ + / = -`).
- Token **tidak pernah** dicetak: `toString()` dan layar status hanya menampilkan 4 karakter awal + panjang.

### 4. Klien enrollment (sementara)
- `EnrollmentRequestBuilder` membentuk `POST {server}/v1/agent/enroll`, header `Authorization: Bearer <token>` (token tidak di URL maupun body), body JSON `{"device":{manufacturer, model, android_sdk_int, android_release, agent_version, serial_number?}}`.
- Interpretasi respons: 2xx dengan `device_id` → `Enrolled`; 401/403/404/410 → `Rejected` (jangan diulang); 408/429/5xx/kegagalan I/O → `Retryable`; lainnya → `Failed`.
- `HttpTransport` adalah seam: `UrlConnectionTransport` tidak mengikuti redirect (agar bearer token tidak terkirim ke host lain), batas waktu 15 s/30 s, batas body 64 KiB.
- **Path dan bentuk body bersifat sementara** sampai ADR protokol (aliran F) dan endpoint (aliran C) final; semuanya terkumpul di `core/Enrollment.kt`.

## Yang masih stub
- **Enrollment belum dipanggil otomatis.** Klien ada dan dites, tetapi belum dijalankan dari provisioning (butuh endpoint C, kebijakan retry/backoff, WorkManager).
- **`HeartbeatService`**: foreground service tipe `dataSync` dengan notifikasi permanen; **tanpa loop jaringan** dan tanpa penjadwalan.
- **Kebijakan baseline** belum diterapkan di `ADMIN_POLICY_COMPLIANCE` (mis. larangan factory reset, USB debugging).
- **Layar status** minimal (Device Owner ya/tidak, server, token tersamar, device id, status layanan); bukan UI operator.

## Kunci penandatanganan
**Kunci rilis TIDAK dibuat.** Hanya build debug (kunci debug Android bawaan di mesin pengembang) yang dihasilkan; `release` sengaja tanpa `signingConfig`. `.gitignore` root sudah menolak `*.jks`/`*.keystore`. Akibatnya payload QR rilis (butuh `PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM` dan URL unduhan APK, ADR 0015) belum bisa dibuat; checksum kunci debug hanya untuk uji emulator.

## Verifikasi
- `gradlew.bat clean :app:assembleDebug :app:testDebugUnitTest :app:lintDebug` → `BUILD SUCCESSFUL` (JDK 17, platform android-34, build-tools 35.0.0). Lint: 0 error.
- Tes JVM: `EnrollmentConfigTest` 10 tes dan `EnrollmentRequestBuilderTest` 8 tes, semuanya lulus (parser extras: valid, normalisasi, missing, tipe salah, cleartext release/debug, URL berbahaya, token cacat, token tidak bocor; builder: method/URL/header/body, serial opsional, klasifikasi status, body rusak, transport I/O, round-trip JSON).
- **Belum** diuji di emulator atau perangkat; provisioning QR end-to-end belum dijalankan.

## Butir terbuka
1. Kontrak enrollment final dan identitas perangkat (mTLS/sertifikat per perangkat) dari aliran F; setelah enrollment, token pendaftaran dibuang dan diganti kredensial perangkat.
2. Simpan token/kredensial di penyimpanan berbasis Android Keystore (sekarang SharedPreferences privat, dikecualikan dari backup, **tidak terenkripsi**).
3. `POST_NOTIFICATIONS` (API 33+): Device Owner perlu memberi izin ke dirinya sendiri (`setPermissionGrantState`) agar notifikasi layanan terlihat.
4. Heartbeat/antrean perintah via WorkManager + backoff; perilaku offline/outbox.
5. Uji emulator API 26 dan 34: `dpm set-device-owner` dan QR provisioning dengan APK yang di-host.
6. Kunci rilis + rotasi, checksum tanda tangan di QR (ADR 0015), dan menaikkan `targetSdk` ke 35/36.
7. Baseline policy saat `ADMIN_POLICY_COMPLIANCE`, deteksi OEM (Zebra/Honeywell) sesuai ADR 0006.
