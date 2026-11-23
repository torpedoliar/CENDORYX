# Task 15 Design Spec: Pipeline Rilis Bertanda Tangan & 2FA Opsional Server Lisensi

**Tanggal:** 2026-11-23
**Status:** Disetujui pengguna (`ok setuju sesuai rekomendasi`), siap diimplementasikan.
**Rujukan:** `docs/plans/2026-11-pilot-plan.md` (Task 15), `docs/decisions/0015-apk-releases.md`, `docs/runbooks/release-keys.md`, `docs/runbooks/release-android.md`.

---

## 1. Tujuan & Batasan

Setiap rilis produk Cendoryx (`cendoryx` dan `cendoryx-license-server`) dikemas menjadi artefak lintas-platform yang disertai satu manifest JSON bertanda tangan Ed25519, diverifikasi sebelum dan sesudah diunggah ke penyimpanan rilis Server Lisensi, dan dijaga oleh tes kompatibilitas mundur (*expand/contract*) di mana binary rilis `N-1` dijalankan melawan skema DB `N`.

Selain itu, sesuai arahan pengguna pada sesi ini, autentikasi 2FA TOTP pada **Server Lisensi** dibuat **opsional saat setup/pembuatan operator** dan dapat diaktifkan/dinonaktifkan belakangan oleh admin/owner atau operator dari UI/API.

Batasan keamanan dan operasional:
- Kunci signing APK (`keys/cendoryx-release.jks`, `keys/keystore.properties`) dan kunci signing manifest (`keys/release-signing.key`, `keys/release-signing.pub`) tetap berada di `keys/` (gitignored, tidak pernah di-commit).
- Verifikasi manifest bersifat *fail-closed*: tanpa kunci publik rilis (`EmbeddedReleaseKeys` lewat `-ldflags`, atau `CENDORYX_RELEASE_PUBLIC_KEYS` / opsi tes eksplisit), verifikasi menolak manifest.
- `versionCode` APK rilis Android wajib naik secara ketat (`new > max_existing`); regresi ditolak di pipeline build maupun saat unggah ke Server Lisensi.
- Pekerjaan hanya dilakukan lokal pada branch `main` (tidak pernah push ke remote).

---

## 2. Arsitektur & Komponen

### 2.1 Paket Go `server/internal/release`
Menyediakan kontrak kanonik tunggal untuk manifest rilis bertanda tangan (dipakai bersama oleh `cmd/release`, `internal/licenseserver`, `cmd/cendoryx`, dan `cmd/admin` serta pondasi `cendoryx-updater` pada Task 16):
- `Manifest` struct:
  - `FormatVersion int` (`1`)
  - `Product string` (`"cendoryx"` | `"cendoryx-license-server"`)
  - `Version string` (semver valid non-kosong, mis. `"0.2.0"`)
  - `Channel string` (`"pilot"` | `"stable"`)
  - `MinFromVersion string` (versi minimum untuk upgrade langsung)
  - `ReleasedAt string` (RFC3339 UTC)
  - `Notes string`
  - `Android *AndroidMeta` (khusus `product == "cendoryx"` jika membawa APK: `Package`, `VersionCode`, `VersionName`, `SignatureChecksum`)
  - `Artifacts []ArtifactSpec` (wajib non-kosong, diurutkan kanonik berdasarkan `OS`, `Arch`, `Variant`, `Kind`, `Filename`; setiap entri berisi `OS`, `Arch`, `Variant`, `Kind`, `Filename`, `SizeBytes`, `SHA256`)
  - `Signature *SignatureBlock` (`KeyID`, `Alg: "Ed25519"`, `Value` base64 standar)
- Keyring rilis:
  - `var EmbeddedReleaseKeys = ""` (diisi lewat `-ldflags "-X github.com/cendoryx/cendoryx/server/internal/release.EmbeddedReleaseKeys=..."`)
  - `ResolveKeyRing(override string)` menggunakan ulang format `<key_id>:<base64>,...` yang sama dengan `license.ParseKeyRing` (bisa langsung mem-parse via `license.ParseKeyRing`).
- Fungsi inti:
  - `GenerateSigningKeyPair(keyID string)` -> seed Ed25519 + `<key_id>:<pub_b64>`.
  - `SignManifest(m Manifest, keyID string, priv ed25519.PrivateKey) (Manifest, error)`: memvalidasi metadata & artefak, menormalkan urutan artefak, menyusun JSON kanonik tanpa `signature`, menandatangani dengan Ed25519.
  - `VerifyManifest(m Manifest, kr license.KeyRing) error`: mengecek format, `FormatVersion == 1`, `Product`, `Channel`, keberadaan `signature`, kecocokan `KeyID` dalam keyring, dan memverifikasi tanda tangan Ed25519 atas payload kanonik.
  - `VerifyArtifactsDir(m Manifest, dir string) error`: untuk setiap entri `Artifacts`, memastikan file ada di `dir` (tanpa path traversal), ukuran tepat sama, dan SHA-256 cocok; jika `Kind == "apk"` dan `m.Android != nil`, memeriksa APK melalui `apkinfo.Parse` agar `Package`, `VersionCode`, `VersionName`, dan `SignatureChecksum` cocok dengan metadata manifest.

### 2.2 CLI `server/cmd/release`
Tool ringan untuk dipakai oleh `deploy/build-signed-release.ps1` maupun GitHub Actions:
- `keygen -key-id r1 -priv-out <path> -pub-out <path>` (menulis kunci private `0600` dan public `<key_id>:<b64>`).
- `sign -product <p> -version <v> -channel <c> -min-from <m> -notes <txt> -dir <artefacts_dir> -key <priv_path> -key-id <id> [-out <manifest.json>]`: memindai artefak di `-dir` (atau daftar file eksplisit), membaca info APK via `apkinfo` bila ada file `.apk`, mengecek `--min-android-version-code`, menghitung SHA-256, menandatangani manifest.
- `verify -manifest <path> -dir <dir> [-pub <key_id:b64,...>]`: memverifikasi signature & seluruh artefak; mengembalikan exit code != 0 jika manifest diubah atau SHA-256 tidak cocok.
- `upload -url <server_url> -token <bearer_token> -manifest <path> -dir <dir>`: mengunggah multipart manifest + artefak ke `POST /v1/releases` di Server Lisensi.

### 2.3 Build APK Android & Penegakan `versionCode` Naik
- `agent-android/app/build.gradle.kts`: menambahkan dukungan `-PcdxVersionName=...` selain `-PcdxVersionCode=...` yang sudah ada.
- `deploy/android-version-code.txt` (atau pelacakan di manifest/Server Lisensi + flag `-AndroidVersionCode`): script build membandingkan `versionCode` target terhadap nilai tertinggi di Server Lisensi / catatan lokal sebelumnya dan gagal sebelum build bila `versionCode <= previous`.
- Pembaruan `docs/runbooks/release-android.md` agar mendokumentasikan `keys/` (`cendoryx-release.jks`), `assembleRelease` bertanda tangan, aturan monotonic `versionCode`, serta manifest & unggah ke Server Lisensi.

### 2.4 Skrip Pipeline & Workflow CI
- `deploy/build-signed-release.ps1`:
  - Memastikan `keys/release-signing.key` + `keys/release-signing.pub` tersedia (atau generate sekali bila flag `-InitKeys`).
  - Menyuntikkan `release.EmbeddedReleaseKeys` via env/ldflags ke script build Linux & Windows untuk kedua produk:
    - `cendoryx` (Linux `amd64`/`arm64`, Windows `.msi` via `build-windows-release.ps1`, dan Android release APK bertanda tangan via `.\gradlew.bat :app:assembleRelease` menggunakan `keys/keystore.properties` — gagal jika APK unsigned).
    - `cendoryx-license-server` (Linux `amd64`/`arm64`, Windows `.msi` via `build-license-server-windows.ps1`).
  - Membuat manifest bertanda tangan per produk di `release/manifests/<product>-<version>.manifest.json`, memverifikasi lokal via `cmd/release verify`, dan opsional mengunggah ke Server Lisensi via `cmd/release upload`.
- `.github/workflows/release.yml`: workflow terstruktur untuk build Linux (`amd64`/`arm64`), Windows MSI, APK release (dengan signing key via secret bila ada, unsigned check di PR/test), manifest signing, verifikasi SHA-256 + monotonic `versionCode`, dan job `expand-contract`.

### 2.5 Server Lisensi: 2FA Opsional + Penyimpanan Rilis (`0004_releases_and_optional_2fa.sql`)
- **Migrasi `server/migrations-central/0004_releases_and_optional_2fa.sql`** (aturan expand-only):
  - `ALTER TABLE license_operator ALTER COLUMN totp_secret_sealed SET DEFAULT '';` (tetap `NOT NULL`, sehingga binary N-1 yang scan ke `string` tidak rusak; string kosong berarti 2FA tidak aktif).
  - Tabel `license_release_token`:
    - `id uuid PRIMARY KEY`, `label text NOT NULL`, `token_prefix text NOT NULL`, `token_hash bytea NOT NULL UNIQUE`, `created_by uuid REFERENCES license_operator(id) ON DELETE SET NULL`, `revoked_at timestamptz`, `last_used_at timestamptz`, `created_at timestamptz NOT NULL DEFAULT now()`.
  - Tabel `license_release`:
    - `id uuid PRIMARY KEY`, `product text NOT NULL CHECK (product IN ('cendoryx','cendoryx-license-server'))`, `version text NOT NULL`, `channel text NOT NULL CHECK (channel IN ('pilot','stable'))`, `min_from_version text NOT NULL DEFAULT ''`, `release_notes text NOT NULL DEFAULT ''`, `released_at timestamptz NOT NULL`, `signer_key_id text NOT NULL`, `verified boolean NOT NULL DEFAULT false`, `android_package text NOT NULL DEFAULT ''`, `android_version_code bigint NOT NULL DEFAULT 0`, `android_version_name text NOT NULL DEFAULT ''`, `android_sig_checksum text NOT NULL DEFAULT ''`, `manifest_json jsonb NOT NULL`, `artifacts_json jsonb NOT NULL`, `storage_rel_dir text NOT NULL`, `uploaded_by text NOT NULL DEFAULT ''`, `created_at timestamptz NOT NULL DEFAULT now()`, `UNIQUE (product, version)`.
- **Perilaku 2FA Opsional di Server Lisensi**:
  - `Operator` memuat `TOTPEnabled bool` (`json:"totp_enabled"`).
  - `POST /v1/setup/complete` dan `POST /v1/operators`: tidak mewajibkan `totp_secret`/`totp_code`; bisa langsung dibuat dengan password (dan opsi mengaktifkan 2FA jika kode dikirim atau lewat menu Operator).
  - `POST /v1/auth/login`: jika `op.TOTPSecretSealed == ""`, lolos cukup dengan email+password; jika non-kosong, wajib kode 6-digit TOTP yang valid.
  - Endpoint baru aktivasi/kelola 2FA oleh admin/owner atau operator yang bersangkutan:
    - `POST /v1/operators/{id}/2fa/setup` -> membuat candidate `totp_secret` + `otpauth_uri` sementara (untuk di-scan admin/operator sebelum diaktifkan).
    - `POST /v1/operators/{id}/2fa/enable` (`{totp_secret, totp_code}`) -> verifikasi 6-digit TOTP lalu segel ke DB & aktifkan 2FA.
    - `POST /v1/operators/{id}/2fa/disable` (owner, atau diri sendiri dengan verifikasi password) -> mengosongkan `totp_secret_sealed` menjadi `""`.
- **Endpoint Rilis & Token Penerbit**:
  - `GET/POST /v1/release-tokens`, `POST /v1/release-tokens/{id}/revoke` (owner only).
  - `POST /v1/releases`: autentikasi via sesi Owner **atau** `Authorization: Bearer <release_token>`. Memvalidasi ukuran unggahan wajar, menyalin part ke direktori staging sementara, memverifikasi signature Ed25519 manifest terhadap `opts.ReleaseKeys` (dari `release.ResolveKeyRing`), memverifikasi seluruh artefak (`size_bytes`, `sha256`, dan `apkinfo` jika APK), menolak bila `android_version_code <=` `max(android_version_code)` untuk `cendoryx`, lalu memindahkan artefak secara atomik ke `<SettingReleaseStorageDir>/<product>/<version>/` dan menyimpan baris `license_release` + mencatat audit `release.upload`.
  - `GET /v1/releases` (viewer+ atau check-in nanti), `GET /v1/releases/{id}/manifest`, `GET /v1/releases/{id}/artifacts/{filename}`.
- **UI Server Lisensi**:
  - Perbarui Wizard & Login & Tab Operator agar 2FA opsional (login otomatis tidak mewajibkan kode TOTP bila tidak diisi, atau menerima kode saat 2FA aktif; di tab Operator tersedia tombol **Aktifkan 2FA** / **Nonaktifkan 2FA** dengan modal/form ringkas untuk verifikasi kode 6 digit).
  - Tambah tab **Rilis** (`data-tab="releases"`): daftar rilis terverifikasi (`v0.2.0` dst., lencana `Terverifikasi Ed25519`, key ID, versionCode Android, daftar artefak & SHA-256 + tombol unduh), form unggah rilis dari UI (manifest JSON + multi-file artefak), dan tabel manajemen **Token Unggah Rilis**.

### 2.6 Tes Penjaga Expand/Contract (`binary N-1` terhadap `schema N`)
- Skrip terotomatisasi `server/dev/test-expand-contract.ps1` (dan job di CI):
  - Mengompilasi binary **N-1** dari commit induk (`HEAD~1` via `git worktree` bersih di `E:\gotmp-k2\wt-prev` dengan `-buildvcs=false`) untuk `cendoryx.exe` dan `cendoryx-license-server.exe`.
  - Membuat dua database uji baru (`expand_mdm_test` dengan seluruh `server/migrations/*.sql` **N** + `app-role.sql` + seed; `expand_central_test` dengan seluruh `server/migrations-central/*.sql` **N**).
  - Menyalakan **kedua binary N-1** terhadap skema **N** dan menjalankan *smoke test* HTTP nyata:
    - `cendoryx` N-1: `/healthz`, `/readyz`, `/v1/auth/me` atau login admin, `GET /v1/devices`, `GET /v1/instance/license`, buat/baca policy/group.
    - `cendoryx-license-server` N-1: `/healthz`, `/readyz`, setup/login operator, list customer/installations/authority keys, terbit & check-in lisensi v2.
  - Menghentikan proses, membersihkan worktree & DB uji, dan gagal (exit != 0) jika ada error SQL/scan/handler akibat skema baru.
