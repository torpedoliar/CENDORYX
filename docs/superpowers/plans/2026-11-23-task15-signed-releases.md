# Task 15 Signed Release Pipeline Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Membangun pipeline rilis bertanda tangan (Linux amd64/arm64, Windows MSI, APK agent rilis dengan `versionCode` naik), penyimpanan & UI rilis terverifikasi di Server Lisensi dengan 2FA operator opsional, serta tes penjaga expand/contract `N-1` terhadap skema `N`.

**Architecture:** Satu paket Go `server/internal/release` memusatkan format manifest kanonik, signing/verifikasi Ed25519 (`EmbeddedReleaseKeys`), verifikasi SHA-256 artefak, dan validasi APK (`apkinfo`). CLI `server/cmd/release` menghubungkan skrip build (`deploy/build-signed-release.ps1`) ke endpoint `POST /v1/releases` di `server/internal/licenseserver` yang juga mendukung token rilis CI/script dan 2FA opsional sesuai arahan pengguna.

**Tech Stack:** Go 1.24 (`crypto/ed25519`, `crypto/sha256`, `net/http`, `pgx/v5`), PostgreSQL 16, Gradle / Android SDK (`apksigner`), WiX v4, PowerShell 7, Node/Playwright Chrome E2E.

## Global Constraints
- `go build` / `go test -c` wajib memakai `-buildvcs=false`; kompilasi `.test.exe` ke `E:\gotmp-k2\`.
- Kerja lokal di `main`, jangan pernah push.
- Kunci rilis (`keys/cendoryx-release.jks`, `keys/keystore.properties`, `keys/release-signing.*`) tetap gitignored di `keys/`.
- Uji terlebih dahulu (TDD: tulis tes → pastikan merah → implementasi → hijau).

---

### Subtask 1: Paket `server/internal/release` + CLI `server/cmd/release`
**Files:**
- Create: `server/internal/release/manifest.go`
- Create: `server/internal/release/manifest_test.go`
- Create: `server/cmd/release/main.go`
- Modify: `deploy/build-release.ps1`, `deploy/build-windows-release.ps1`, `deploy/build-license-server-release.ps1`, `deploy/build-license-server-windows.ps1` (menyuntikkan `-X .../release.EmbeddedReleaseKeys=...` dari `$env:CENDORYX_EMBEDDED_RELEASE_KEYS`)

- [ ] Tulis `manifest_test.go`: round-trip sign & verify manifest, tolak manifest yang dimodifikasi, tolak `key_id` tak dikenal / keyring kosong (fail-closed), tolak SHA-256 atau ukuran artefak tidak cocok, tolak path traversal nama file artefak, cocokkan & tolak APK `apkinfo` (`versionCode` dan checksum mismatch).
- [ ] Jalankan `go test` pada `./internal/release` untuk memastikan tes merah dulu.
- [ ] Implementasikan `manifest.go` dan `cmd/release/main.go` (`keygen`, `sign`, `verify`, `upload`).
- [ ] Jalankan kembali tes `./internal/release` dan verifikasi semua lulus.

### Subtask 2: Server Lisensi — Migrasi `0004` (2FA Opsional + Rilis + Token Rilis) & Store
**Files:**
- Create: `server/migrations-central/0004_releases_and_optional_2fa.sql`
- Modify: `server/internal/licenseserver/{types.go,store.go,memstore.go,config.go,server.go,setup_handlers.go,settings.go}`
- Create: `server/internal/licenseserver/releases.go`
- Test: `server/internal/licenseserver/releases_test.go` & update `server/internal/licenseserver/{server_test.go,setup_recovery_settings_test.go}`

- [ ] Tulis tes di `releases_test.go`: upload manifest valid + artefak via owner session dan bearer release token, tolak manifest diubah / signature salah / sha256 salah, tolak `versionCode` mundur/sama pada `cendoryx`, simpan file ke `release_storage_dir`, revoke release token menolak upload berikutnya, list & download manifest/artefak terverifikasi.
- [ ] Tulis tes 2FA opsional di `server_test.go` / `releases_test.go`: operator tanpa 2FA berhasil login email+password; owner/admin mengaktifkan 2FA (`setup` -> `enable`), login selanjutnya menolak tanpa TOTP dan lulus dengan TOTP valid; admin dapat nonaktifkan/reset 2FA.
- [ ] Jalankan test kompilasi untuk melihat kegagalan sebelum implementasi.
- [ ] Implementasikan migrasi `0004`, metode `Store` (`PGStore` & `MemStore`), `releases.go`, wiring di `config.go` (`CENDORYX_RELEASE_PUBLIC_KEYS` + `release.ResolveKeyRing`), `cmd/central/main.go`, `server.go`, dan `setup_handlers.go`.
- [ ] Pastikan seluruh suite Go (`t15-*.test.exe`) lulus 100% terhadap PostgreSQL 16 lokal.

### Subtask 3: UI Server Lisensi (2FA Opsional + Tab Rilis) + E2E Chrome
**Files:**
- Modify: `server/internal/licenseserver/ui/{index.html,app.js,style.css}`
- Create: `server/dev/e2e-license-server-releases.cjs`
- Check existing: `server/dev/e2e-license-server.cjs`, `server/dev/e2e-license-server-setup.cjs`

- [ ] Perbarui UI Wizard setup, Login, tab Operator (2FA opsional + modal aktivasi/nonaktifkan 2FA), dan tambah tab **Rilis** (daftar rilis terverifikasi v0.2.0, lencana verifikasi, sha256, form upload manual, kelola token rilis).
- [ ] Jalankan Chrome E2E `e2e-license-server-releases.cjs` (plus pastikan E2E sebelumnya tetap lulus dengan alur 2FA opsional & aktif).

### Subtask 4: Android Signing, Script Pipeline Rilis Penuh, CI & Expand/Contract N-1
**Files:**
- Modify: `agent-android/app/build.gradle.kts` (`-PcdxVersionName`)
- Modify: `docs/runbooks/release-android.md`
- Create: `deploy/build-signed-release.ps1`
- Create: `.github/workflows/release.yml`
- Create: `server/dev/test-expand-contract.ps1`

- [ ] Jalankan test Android (`:app:assembleRelease` bertanda tangan via `keys/keystore.properties`, cek `apksigner verify`, `:app:testDebugUnitTest`).
- [ ] Jalankan `deploy/build-signed-release.ps1` membangun paket `v0.2.0` (`cendoryx` Linux `amd64`/`arm64`, Windows MSI, Android APK rilis bertanda tangan; `cendoryx-license-server` Linux `amd64`/`arm64`, Windows MSI), sign manifest dengan `keys/release-signing.key`, verifikasi penolakan manifest/SHA-256 rusak dan `versionCode` mundur.
- [ ] Jalankan `server/dev/test-expand-contract.ps1`: bangun binary `N-1` (`HEAD~1`) dan jalankan smoke test terhadap skema `N` (`migrations/` & `migrations-central/`).
- [ ] Demo live: unggah rilis `v0.2.0` ke Server Lisensi hidup dan verifikasi tampil serta terverifikasi di browser UI Chrome (`e2e-license-server-releases.cjs`).
- [ ] Catat ADR `0061` (atau `0060`? Cek nomor bebas `0061`) untuk pipeline rilis bertanda tangan & 2FA opsional Server Lisensi.
