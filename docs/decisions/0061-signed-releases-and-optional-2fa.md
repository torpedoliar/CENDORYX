# ADR 0061: Pipeline Rilis Bertanda Tangan & 2FA Opsional Server Lisensi

**Status:** Diterima (2026-11-23, Task 15).

## Keputusan

1. **Manifest rilis kanonik bertanda tangan Ed25519 (`internal/release` + `cmd/release`).**
   Setiap rilis untuk `cendoryx` (Linux `amd64`/`arm64`, Windows MSI, Android APK rilis) maupun `cendoryx-license-server` (Linux `amd64`/`arm64`, Windows MSI) membawa manifest JSON kanonik (`format_version: 1`, `product`, `version`, `channel`, `min_from_version`, `released_at`, `notes`, `android`, `artifacts[]`, `signature`). Kunci penandatanganan Ed25519 disimpan di `keys/` (gitignored), sedangkan kunci publiknya (`<key_id>:<base64>`) ditanam ke binary Go via `-ldflags` (`release.EmbeddedReleaseKeys`). Verifikasi bersifat *fail-closed* bila keyring kosong.

2. **Monotonic `versionCode` APK agent rilis.**
   APK rilis Android ditandatangani dengan keystore di `keys/cendoryx-release.jks` + `keys/keystore.properties` (`-PcdxVersionCode`, `-PcdxVersionName`). Pipeline build maupun `POST /v1/releases` di Server Lisensi menolak regresi atau pengulangan `versionCode` (`new <= previous`, HTTP `409 version_code_regression`).

3. **Penyimpanan rilis & token penerbit di Server Lisensi (`0004_releases_and_optional_2fa.sql`).**
   `POST /v1/releases` menerima sesi `owner` atau `Authorization: Bearer cdxrel_...` (token ter-hash dan dapat dicabut di UI). Server men-stage multipart ke disk, memverifikasi signature Ed25519 manifest, SHA-256 + ukuran tiap artefak, serta metadata `apkinfo` sebelum menyimpan ke `<releases.storage_dir>/<product>/<version>/`.

4. **2FA TOTP operator Server Lisensi bersifat opsional (opt-in dari UI/API).**
   Atas arahan operator proyek, `license_operator.totp_secret_sealed` diberi `DEFAULT ''` (tetap `NOT NULL` agar kompatibel dengan binary `N-1`). Operator baru maupun setup awal tidak memaksa TOTP, dan admin/owner atau operator yang bersangkutan dapat mengaktifkan/menonaktifkan 2FA kapan saja lewat tab **Operator** (`POST /v1/operators/{id}/2fa/{setup,enable,disable}`).

5. **Penjaga kompatibilitas mundur *expand/contract* (`server/dev/test-expand-contract.ps1`).**
   Setiap skema baru wajib lolos smoke test dengan menjalankan binary rilis sebelumnya (`N-1`, baik `cendoryx` maupun `cendoryx-license-server`) di atas database yang sudah dimigrasi penuh ke skema terbaru (`N`).
