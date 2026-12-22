# Modul: agent-android

## Fungsi
Agent Android Device Owner berbasis Kotlin (`id.cendoryx.agent`, `minSdk 26`, `targetSdk 34`, `compileSdk 34`). Mengelola provisioning (QR/USB/debug), enrollment mTLS + CSR PKCS#10 & SPKI pinning, sinkronisasi kebijakan per rule, kiosk & prasyarat kiosk, managed config (OEMConfig), filter web DNS (`VpnService`), Shift Mode scan-first, inventaris aplikasi/jaringan, doorbell long-poll, outbox event, dan sesi remote view/control.

## File inti
- `agent-android/app/build.gradle.kts` — konfigurasi AGP 8.13, Kotlin 2.0.21, JDK 17, `versionName = 0.2.9`, `versionCode = 20`, signing opsional dari `../keys/keystore.properties`, cache offline Robolectric (`syncRobolectricJars`).
- `agent-android/app/src/main/java/id/cendoryx/agent/CendoryxApp.kt` — class aplikasi utama.
- `agent-android/app/src/main/java/id/cendoryx/agent/admin/` — `CendoryxAdminReceiver.kt`, `Provisioning.kt`, `GetProvisioningModeActivity.kt`, `AdminPolicyComplianceActivity.kt`, `UsbProvisionReceiver.kt`.
- `agent-android/app/src/main/java/id/cendoryx/agent/core/` (37 file, murni JVM-testable) — `AgentWire.kt`, `HttpAgentApi.kt`, `SyncEngine.kt`, `AgentSession.kt`, `Enrollment.kt`, `EnrollmentClient.kt`, `EnrollmentConfig.kt`, `Pkcs10.kt`, `PinnedTrust.kt`, `CredentialRenewal.kt`, `Doorbell.kt`, `DoorbellWake.kt`, `Commands.kt`, `AckLedger.kt`, `Backoff.kt`, `PolicyRules.kt`, `PolicyApply.kt`, `AppBlockPlan.kt`, `WebFilterPlan.kt`, `DnsReply.kt`, `KioskPlan.kt`, `KioskResolver.kt`, `KioskCompanions.kt`, `KioskPrerequisitePlanner.kt`, `KioskExitPin.kt`, `ManagedConfig.kt`, `OemCompatibility.kt`, `Inventory.kt`, `NetworkInventory.kt`, `ScanInput.kt`, `ShiftEvents.kt`, `RemoteFrame.kt`, `RemoteInput.kt`, `WsClient.kt`, `ApkDigest.kt`, `Json.kt`, `KeyAliases.kt`.
- `agent-android/app/src/main/java/id/cendoryx/agent/store/` — `AgentStore.kt`, `SecureStore.kt`, `KeystoreOutboxCipher.kt`.
- `agent-android/app/src/main/java/id/cendoryx/agent/sync/` — `AgentSync.kt`, `AndroidCommandExecutor.kt`, `AndroidPolicyApplier.kt`, `AndroidManagedConfig.kt`, `DeviceKeyStore.kt`, `DnsFilterVpnService.kt`, `InstalledApps.kt`, `KioskCategoryMatcher.kt`, `KioskPrerequisiteInstaller.kt`, `PackageOperationResult.kt`, `PublicDownloads.kt`, `RemoteControlAccessibilityService.kt`, `RemoteSessionService.kt`, `RingPlayback.kt`, `RingService.kt`.
- `agent-android/app/src/main/java/id/cendoryx/agent/work/` — `AgentScheduler.kt`, `AgentSyncWorker.kt`, `BootReceiver.kt`.
- `agent-android/app/src/main/java/id/cendoryx/agent/service/HeartbeatService.kt` — foreground notification & pemicu penjadwalan.
- `agent-android/app/src/main/java/id/cendoryx/agent/ui/` — `StatusActivity.kt`, `KioskLauncherActivity.kt`, `KioskExitGesture.kt`, `OperatorFeedback.kt`, `RemoteConsentActivity.kt`.
- `agent-android/app/src/debug/` — `DebugProvisionReceiver.kt` (hanya debug, dilindungi permission `DUMP`).

## Relasi
- **Memanggil:** endpoint `/v1/agent/*` di `server/` (HTTPS mTLS + SPKI pin, JSON tulisan tangan, WebSocket remote session).
- **Dipanggil oleh:** Android Device Policy Manager, WorkManager, `BootReceiver`, scanner broadcast `id.cendoryx.agent.SCAN` (atau keyboard-wedge).
- **Kontrak bersama:** `docs/protocol/agent-v1.md`; `HttpAgentApi`/`AgentWire` ↔ `server/internal/httpapi/agent_*.go` (route di `server/internal/httpapi/routes.go`); `RemoteFrame`/`RemoteInput` ↔ `server/internal/remote/frame.go`; `ManagedConfig` ↔ `server/internal/managedconfig/`.

## Perintah tes
- Build, unit test (50 file test), dan lint: `cd agent-android && ./gradlew :app:assembleDebug :app:testDebugUnitTest :app:lintDebug` (di Windows: `.\gradlew.bat ...` dengan `JAVA_HOME` JDK 17).
- Override versi rilis: tambahkan `-PcdxVersionCode=N -PcdxVersionName=X.Y.Z`.
- Harness emulator: `server/dev/e2e-emulator.ps1`, `e2e-emulator-mtls.ps1`, `e2e-emulator-tls.ps1`, `e2e-emulator-wipe.ps1`.

## Jebakan terbukti dari kode
- Perintah `wipe` tidak pernah dieksekusi atau di-ack otomatis saat delivery; butuh dua konfirmasi dialog di `StatusActivity` (`agent-android/README.md:52-59`).
- Hanya dua dependensi runtime (`work-runtime-ktx:2.9.1` dan `bcpkix-jdk15on:1.70`); HTTP memakai `HttpURLConnection` dan JSON memakai `core/Json.kt` agar paket `core` tetap JVM-testable (`agent-android/app/build.gradle.kts:77-83`).
- `robolectric:4.14.1` wajib `exclude(group = "org.bouncycastle")` agar tidak menimpa `bcpkix:1.70` di classpath test; task `syncRobolectricJars` memaksa Robolectric berjalan offline (`build.gradle.kts:87-110`).
- `ALLOW_CLEARTEXT_DEV` bernilai `true` di build `debug` dan `false` di `release` (`build.gradle.kts:45,49`).
- `agent-android/README.md` (bagian bawah & "Apa yang benar-benar berjalan") sebagian tertinggal dibanding kode aktual yang sudah punya `RemoteSessionService.kt`, `RemoteControlAccessibilityService.kt`, `RemoteConsentActivity.kt`, `AndroidManagedConfig.kt`, `KioskExitGesture.kt`, dan `DnsFilterVpnService.kt`.
- Status pengujian fisik untuk remote view/control, OEMConfig, dan wipe di perangkat nyata belum dipastikan dari kode.
