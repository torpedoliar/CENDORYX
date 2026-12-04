# Merilis APK agent Android — prosedur

Dokumen ini menjelaskan **cara membangun APK rilis agent bertanda tangan** serta integrasinya dengan **pipeline rilis bertanda tangan (Task 15)** dan **Server Lisensi**.

Rujukan: [ADR 0030](../decisions/0030-android-agent-skeleton.md), [ADR 0015](../decisions/0015-apk-releases.md), [ADR 0032](../decisions/0032-device-identity.md), dan [release-keys.md](release-keys.md).

## Status saat ini

| Hal | Keadaan |
|---|---|
| Keystore rilis | **Tersedia di `keys/` (gitignored).** `keys/cendoryx-release.jks` + `keys/keystore.properties` (dibuat 2026-11-04; sidik SHA-256 `5a239e5edbe397ae309a80cc63bed510aa07d19cf49acb9a0c6026665283af1a`). |
| Konfigurasi Gradle | **Aktif.** `agent-android/app/build.gradle.kts` membaca `../keys/keystore.properties` bila ada untuk `signingConfigs.release`, serta menerima `-PcdxVersionCode=N` dan `-PcdxVersionName=X.Y.Z`. Bila `keys/keystore.properties` tidak ada (seperti di CI PR debug), build fallback ke unsigned. |
| Pipeline bertanda tangan | **Tersedia (Task 15).** `deploy/build-signed-release.ps1` membangun APK rilis bertanda tangan, menolak build unsigned maupun `versionCode` yang mundur/sama, mencatatnya di manifest Ed25519 (`cmd/release`), dan mengunggah ke Server Lisensi (`POST /v1/releases`). |
| Checksum QR & hosting APK | **Otomatis sejak Task 4.** Dashboard MDM mengekstrak `Package`, `VersionCode`, `VersionName`, dan `PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM` dari APK Signing Block (v3/v2) serta menyajikannya lewat `/agent/cendoryx-agent.apk`. |
| Uji provisioning reset pabrik | **Menunggu Task 24** bersama perangkat fisik dengan izin eksplisit pengguna. |

## Prasyarat mesin build

- JDK 17: `%LOCALAPPDATA%\cendoryx-tools\jdk-17.0.20.1+1`, set `JAVA_HOME` (AGP 8.13 menolak JDK 8).
- Android SDK: `platforms;android-34` dan `build-tools;35.0.0` (atau `36.0.0`) di `%ANDROID_HOME%`.
- `keys/cendoryx-release.jks` dan `keys/keystore.properties` di luar Git (`keys/` ada di `.gitignore`).
- Kunci penandatanganan manifest Ed25519 di `keys/release-signing.key` & `keys/release-signing.pub` (di luar Git).

## Aturan wajib `versionCode`

`versionCode` **harus selalu naik secara ketat (`new > previous`)**.
1. `deploy/build-signed-release.ps1` menolak bila `-AndroidVersionCode` lebih kecil atau sama dengan nilai tertinggi sebelumnya (di `keys/android-last-version-code.txt` atau manifest rilis lokal sebelumnya).
2. `server/cmd/release sign` juga menolak bila `-min-android-version-code` tidak dilampaui oleh APK signing block/manifest.
3. Server Lisensi (`POST /v1/releases`) menolak unggahan `cendoryx` dengan HTTP `409 version_code_regression` bila `android_version_code <= MAX(android_version_code)` di database.

## Build manual APK rilis bertanda tangan

```powershell
$env:JAVA_HOME = "$env:LOCALAPPDATA\cendoryx-tools\jdk-17.0.20.1+1"
Set-Location agent-android
.\gradlew.bat :app:assembleRelease -PcdxVersionCode=11 -PcdxVersionName=0.2.0
& "$env:LOCALAPPDATA\Android\Sdk\build-tools\35.0.0\apksigner.bat" verify --print-certs --verbose `
    app\build\outputs\apk\release\app-release.apk
```

Build lewat pipeline penuh (Linux `amd64`/`arm64`, Windows MSI, APK rilis, manifest bertanda tangan Ed25519, verifikasi SHA-256 & `versionCode`):

```powershell
pwsh -File deploy/build-signed-release.ps1 -Version 0.2.0 -Channel pilot -MinFromVersion 0.1.0 `
    -AndroidVersionCode 11 -PgZip E:\gotmp-k2\pg16-win.zip -InitKeys
```

Untuk mengunggah langsung ke Server Lisensi dari script/CI: tambahkan `-LicenseServerUrl https://license.example -ReleaseToken cdxrel_...`.

## Verifikasi di perangkat (upgrade & checksum)

```powershell
adb install -r release\cendoryx-0.2.0\cendoryx-agent-0.2.0.apk
adb shell dumpsys package id.cendoryx.agent | Select-String 'versionCode|versionName'
```

Pemasangan ulang (`adb install -r`) di atas versi lama dengan kunci `keys/cendoryx-release.jks` wajib berhasil tanpa `INSTALL_FAILED_UPDATE_INCOMPATIBLE`.

## Baseline Provisioning & Strategi Self-Update (Keputusan 2026-11-26)

1. **APK Baseline Terarsip (untuk Appeal Play Protect & Provisioning Awal):**
   - Versi: `0.2.1` (`versionCode=5`), `ALLOW_CLEARTEXT_DEV=false`.
   - Arsip lokal (gitignored): `release/baseline/cendoryx-agent-0.2.1-vc5.apk`
   - SHA-256 APK (VirusTotal / Play Protect Appeal): `cda5cd7114d9f0f2e1c57f337a81c44373a0a2fdd7959387aec896d07b5ad5cd`
   - Signer SHA-256 (`keys/cendoryx-release.jks`): `5a239e5edbe397ae309a80cc63bed510aa07d19cf49acb9a0c6026665283af1a`
2. **Jangan timpa APK baseline** di `release/baseline/` saat build versi baru (`versionCode >= 11`; build rilis baru wajib memakai `-AndroidVersionCode >= 11` agar selalu naik di atas build pilot sebelumnya). Gunakan baseline `v5` untuk QR Setup Wizard / [provision-usb.ps1](../../deploy/provision-usb.ps1), lalu biarkan **self-update** dari katalog Cendoryx (Settings → APK Agent / Server Lisensi) menaikkan perangkat ter-enroll ke versi terbaru memakai keystore yang sama (`keys/cendoryx-release.jks`).
