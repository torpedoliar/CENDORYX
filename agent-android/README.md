# Cendoryx Agent (Android)

Kerangka agent Device Owner untuk Cendoryx MDM. Kotlin, `minSdk 26`, `targetSdk 34`, paket `id.cendoryx.agent`. Latar belakang dan batasannya: [ADR 0030](../docs/decisions/0030-android-agent-skeleton.md).

## Prasyarat

- JDK 17 (`%LOCALAPPDATA%\cendoryx-tools\jdk-17.0.20.1+1`), set `JAVA_HOME` ke sana.
- Android SDK dengan `platforms;android-34` dan `build-tools;34.0.0`.
- `local.properties` (tidak di-commit) berisi `sdk.dir=C\:\\Users\\<anda>\\AppData\\Local\\Android\\Sdk`, atau set `ANDROID_HOME`.

## Build & tes

```powershell
$env:JAVA_HOME = "$env:LOCALAPPDATA\cendoryx-tools\jdk-17.0.20.1+1"
.\gradlew.bat :app:assembleDebug :app:testDebugUnitTest
```

## Struktur

| Paket | Isi | Android? |
|---|---|---|
| `id.cendoryx.agent.core` | `EnrollmentConfig` (parser extras QR), `EnrollmentRequestBuilder`, `EnrollmentClient`, `Json` mini | Tidak — dites di JVM |
| `id.cendoryx.agent.admin` | `CendoryxAdminReceiver`, aktivitas `GET_PROVISIONING_MODE` / `ADMIN_POLICY_COMPLIANCE` | Ya |
| `id.cendoryx.agent.service` | `HeartbeatService` (foreground, stub tanpa loop jaringan) | Ya |
| `id.cendoryx.agent.ui` | `StatusActivity` | Ya |

## Uji provisioning manual (emulator, debug)

```powershell
adb install app\build\outputs\apk\debug\app-debug.apk
adb shell dpm set-device-owner id.cendoryx.agent/.admin.CendoryxAdminReceiver
```

`dpm set-device-owner` tidak membawa `ADMIN_EXTRAS_BUNDLE`, jadi status akan "belum dikonfigurasi". Alur QR penuh butuh APK yang ditandatangani dan URL unduhan (lihat ADR 0030).
