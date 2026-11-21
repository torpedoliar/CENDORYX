# Merilis APK agent Android — prosedur

Dokumen ini menjawab dua hal: **bagaimana membangun APK rilis agent**, dan **apa yang masih
menghalangi rilis yang bisa dipasang di perangkat pelanggan**. Penghalangnya bukan langkah teknis
yang rumit, melainkan satu keputusan pemilik (kustodi kunci) dan dua hal yang belum dibangun
(hosting APK dan `PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM` di payload QR).

Rujukan: [ADR 0030](../decisions/0030-android-agent-skeleton.md) (kerangka agent, bagian "Kunci
penandatanganan"), [ADR 0015](../decisions/0015-apk-releases.md) (alur rilis APK di produk),
[ADR 0032](../decisions/0032-device-identity.md) (identitas perangkat, pinning SPKI), dan
[agent-hardening.md](agent-hardening.md) butir R2 (kustodi kunci).

## Status hari ini

| Hal | Keadaan |
|---|---|
| CI membangun agent | **Ya.** Job `android` di `.github/workflows/ci.yml` menjalankan `:app:assembleDebug`, `:app:testDebugUnitTest`, `:app:lintDebug` dan mengunggah artifact `cendoryx-agent-debug-apk`, `cendoryx-agent-debug-lint`, `cendoryx-agent-debug-unit-tests`. **Job itu belum pernah berjalan di runner**; eksekusi pertama terjadi setelah integrator merge dan push ke `main`. |
| APK rilis | **Tidak ada.** `buildTypes.release` sengaja tanpa `signingConfig` (`agent-android/app/build.gradle.kts`), jadi `:app:assembleRelease` hanya menghasilkan `app-release-unsigned.apk` yang tidak bisa dipasang. |
| Kunci rilis | **Belum dibuat** (ADR 0030). Yang ada hanya kunci debug Android bawaan mesin pengembang, dan kunci debug bersifat publik. |
| Checksum tanda tangan untuk QR | **Belum dihitung di mana pun.** Tanpa itu QR bisa dipakai mem-provision DPC tiruan (agent-hardening R2). |
| Hosting APK | **Belum ada.** Backend "Rilis APK" (ADR 0015) belum dibuat: tidak ada penyimpanan APK maupun URL unduhan berumur pendek untuk `PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION`. |
| Uji di perangkat | **Belum.** Hanya build + 18 tes JVM; emulator dan perangkat fisik belum (ADR 0030 butir 5). |

## Prasyarat di mesin yang membangun

- JDK 17: `%LOCALAPPDATA%\cendoryx-tools\jdk-17.0.20.1+1`, set `JAVA_HOME`. AGP 8.13 menolak JDK di bawah 17.
- Android SDK: `platforms;android-34` dan `build-tools;35.0.0` (default AGP 8.13). `apksigner` ada di `%ANDROID_HOME%\build-tools\35.0.0\`.
- Gradle wrapper 8.14.3 — tidak perlu memasang Gradle; checksum distribusinya dipaku di `gradle/wrapper/gradle-wrapper.properties`.
- Tidak ada kredensial di repo: `.gitignore` akar menolak `*.jks`, `*.keystore`, `*.pem`, `*.key`.

## Langkah 1 — naikkan versi

`versionCode` **hanya boleh naik** (ADR 0015: nomor versi tidak boleh mundur tanpa persetujuan
eksplisit), dan `versionName` mengikuti. Keduanya di `agent-android/app/build.gradle.kts`
(`defaultConfig`); sekarang `1` dan `0.1.0-skeleton`.

## Langkah 2 — build rilis tanpa tanda tangan

```powershell
$env:JAVA_HOME = "$env:LOCALAPPDATA\cendoryx-tools\jdk-17.0.20.1+1"
Set-Location agent-android
.\gradlew.bat :app:assembleRelease
# hasil: app\build\outputs\apk\release\app-release-unsigned.apk
```

Diverifikasi 2026-11-02 di JDK 17 + platform 34: `BUILD SUCCESSFUL`, keluaran
`app-release-unsigned.apk` (641.277 byte) — tanpa tanda tangan, sesuai keadaan repo sekarang.

## Langkah 3 — kunci rilis: keputusan pemilik dulu

Yang harus diputuskan (rinciannya di [agent-hardening.md](agent-hardening.md) R2): siapa pemegang
kunci dan cadangannya, di mana disimpan (HSM/cloud KMS disarankan; file terenkripsi + salinan
offline sebagai jalan tengah), dan siapa yang menandatangani build rilis.

Kunci ini **permanen**. APK pembaruan harus ditandatangani kunci yang sama; kalau tidak, Android
menolak pemasangan (`INSTALL_FAILED_UPDATE_INCOMPATIBLE`). Kehilangan kunci = agent yang sudah
terpasang tidak bisa diperbarui lagi, dan skenario terburuknya factory reset massal.

Kalau pemilik memilih keystore file sebagai jalan tengah (bukan rekomendasi jangka panjang):

```powershell
# DI LUAR REPO. Jangan pernah menyimpan file ini di worktree.
& "$env:JAVA_HOME\bin\keytool.exe" -genkeypair -keystore C:\keys\cendoryx-agent-release.jks `
    -storetype PKCS12 -alias cendoryx-agent -keyalg RSA -keysize 4096 -validity 10000 `
    -dname "CN=Cendoryx Agent, O=<organisasi>, C=ID"
```

## Langkah 4 — tanda tangani dan catat

Opsi A — tanpa mengubah repo, pakai `apksigner` (jalur tercepat sekarang):

```powershell
$env:ANDROID_HOME = "$env:LOCALAPPDATA\Android\Sdk"
$bt = "$env:ANDROID_HOME\build-tools\35.0.0"
& "$bt\apksigner.bat" sign --ks C:\keys\cendoryx-agent-release.jks --ks-key-alias cendoryx-agent `
    --ks-pass env:CENDORYX_KS_PASS --out dist\cendoryx-agent-0.2.0-release.apk `
    agent-android\app\build\outputs\apk\release\app-release-unsigned.apk
& "$bt\apksigner.bat" verify --print-certs --verbose dist\cendoryx-agent-0.2.0-release.apk
(Get-FileHash -Algorithm SHA256 dist\cendoryx-agent-0.2.0-release.apk).Hash.ToLower()
```

Opsi B — `signingConfigs` di `app/build.gradle.kts` yang membaca variabel lingkungan /
`keystore.properties` (tidak di-commit). Ini perubahan file milik aliran Android, jadi butuh
pemiliknya atau integrator; belum ada di repo.

Catat tiga nilai per rilis untuk baris "Rilis APK" (ADR 0015): `versionCode`, `versionName`, dan
SHA-256 file APK. `apksigner verify --print-certs` juga mencetak sertifikat yang dipakai —
cocokkan dengan checksum di Langkah 5.

Catatan jujur: perintah `apksigner sign` di atas **belum dijalankan** di mesin ini karena kunci
rilis memang belum ada. Yang sudah dipastikan: APK rilis keluar tanpa tanda tangan, dan
`apksigner` tersedia di `build-tools\35.0.0`.

## Langkah 5 — checksum tanda tangan untuk QR

**Sejak pilot Task 4 (2026-11-22) langkah ini otomatis.** Unggah APK rilis di Pengaturan →
Pengaturan instalasi → APK Agent. Server membaca sertifikat dari APK Signing Block (v3, lalu v2),
menampilkan checksum-nya, menyajikan APK di `/agent/cendoryx-agent.apk` tanpa login, dan
menaruh URL serta checksum itu di setiap token baru. APK tanpa tanda tangan v2/v3 ditolak.
Checksum dari server sudah dicocokkan dengan `apksigner verify --print-certs` untuk APK debug
(`web/dev/e2e-agent-apk.cjs`). Cara manual di bawah tetap berguna sebagai pembanding.

`PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM` adalah SHA-256 dari **sertifikat signing dalam
bentuk DER**, di-encode Base64 URL-safe **tanpa padding** (dokumentasi Android untuk
`DevicePolicyManager.EXTRA_PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM`). Cara menghitungnya dari
keystore rilis:

```powershell
$der = Join-Path $env:TEMP 'cendoryx-agent-cert.der'
& "$env:JAVA_HOME\bin\keytool.exe" -exportcert -alias cendoryx-agent `
    -keystore C:\keys\cendoryx-agent-release.jks -file $der
$hash = [System.Security.Cryptography.SHA256]::HashData([System.IO.File]::ReadAllBytes($der))
$checksum = [Convert]::ToBase64String($hash).Replace('+','-').Replace('/','_').TrimEnd('=')
$checksum
# pembanding: hex dari digest harus sama dengan fingerprint "SHA256:" cetakan keytool
& "$env:JAVA_HOME\bin\keytool.exe" -list -v -alias cendoryx-agent `
    -keystore C:\keys\cendoryx-agent-release.jks | Select-String 'SHA256:'
```

Jalur DER → digest → Base64 di atas sudah diverifikasi 2026-11-02 memakai kunci debug:
`keytool -exportcert` menghasilkan 744 byte DER, digest hex-nya sama persis dengan fingerprint
`SHA256:` yang dicetak `keytool -list -v`, dan encoding-nya menghasilkan
`Jd8owDalSOWO5S-5miodEon75mUCWtbEU-dKpv40ILw` (itu checksum kunci **debug**, hanya untuk uji
emulator).

**Yang belum dibuktikan:** bahwa setup wizard menerima string ini di QR sungguhan. Uji emulator
atau perangkat (ADR 0030 butir 5) adalah bukti pertama. Nilai yang salah membuat wizard menolak QR
— gagal tertutup, bukan memasang DPC tiruan.

Checksum ini harus **stabil** untuk setiap rilis yang QR-nya sudah tercetak: mengganti kunci
berarti QR lama harus dianggap kedaluwarsa (ADR 0015).

## Langkah 6 — payload QR, dan apa yang masih menghalangi

| Kunci payload | Isi | Status |
|---|---|---|
| `PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME` | `id.cendoryx.agent/.admin.CendoryxAdminReceiver` | ada di manifest; belum pernah dipakai QR nyata |
| `PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION` | `<URL dashboard>/agent/cendoryx-agent.apk` | disajikan server sejak Task 4; lewat proxy HTTP dengan sertifikat publik |
| `PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM` | hasil Langkah 5 | dihitung server dari APK yang diunggah (Task 4) |
| `PROVISIONING_ADMIN_EXTRAS_BUNDLE` | `server`, `token`, `server_spki_pins` | dibaca agent (`core/EnrollmentConfig.kt`); pin dari PKI terkelola (Task 3) |
| `PROVISIONING_WIFI_*` | SSID, kata sandi, keamanan, tersembunyi | opsional per token (Task 4); kata sandi disimpan tersegel |

Bukti bahwa setup wizard menerima QR ini pada perangkat yang baru di-reset ada di Task 24
(butuh izin reset pabrik dari pengguna).

Build rilis menolak `http://` (`ALLOW_CLEARTEXT_DEV=false`): `server` di extras **wajib** HTTPS.
URL unduhan APK juga harus dijangkau perangkat saat setup wizard berjalan — sebelum perangkat
punya kredensial apa pun. Itulah sebabnya hosting APK tidak bisa sekadar "taruh di dashboard".

## Langkah 7 — verifikasi setelah pemasangan

```powershell
adb install -r dist\cendoryx-agent-0.2.0-release.apk
adb shell dumpsys package id.cendoryx.agent | Select-String 'versionCode|versionName'
```

Uji kontinuitas pembaruan: pasang rilis sebelumnya, lalu rilis baru dengan `adb install -r` —
harus berhasil. Kalau gagal dengan `INSTALL_FAILED_UPDATE_INCOMPATIBLE`, kunci signing berbeda.
Status Device Owner bisa dilihat di layar status agent (ADR 0030).

## Checklist manusia

1. Pemilik menunjuk pemegang kunci + cadangan organisasi, dan memilih penyimpanan (HSM/KMS atau file terenkripsi + salinan offline).
2. Buat atau impor kunci rilis sesuai keputusan itu; catat siapa yang boleh menandatangani.
3. Tentukan jalur penandatanganan: `apksigner` manual (Opsi A) atau `signingConfigs` (Opsi B, perubahan kode).
4. Hitung checksum sertifikat (Langkah 5) dan simpan bersama metadata rilis.
5. Build + tanda tangani; catat `versionCode`, `versionName`, SHA-256 APK, checksum sertifikat.
6. Sediakan hosting APK HTTPS yang bisa dijangkau perangkat saat provisioning (belum ada di repo).
7. Susun payload QR (Langkah 6) dan provisioning satu perangkat uji.
8. Verifikasi Device Owner, versi, dan bahwa checksum cocok — di emulator API 26 dan 34, lalu Zebra/Honeywell (agent-hardening R1/R3).
9. Baru setelah itu cetak QR untuk batch.

## Batas jujur

- CI hanya membangun **debug**. Tidak ada artifact rilis, tidak ada kunci signing di CI, dan belum ada langkah CI yang menolak rilis bila checksum tidak cocok (agent-hardening R2).
- Job `android` belum pernah berjalan di GitHub; perintah Gradle yang sama sudah dijalankan lokal di Windows dengan wrapper yang sama, tetapi bukan di runner (ADR 0037).
- Semua langkah di atas belum pernah dijalankan end-to-end: belum ada kunci rilis, belum ada hosting, belum ada perangkat.
