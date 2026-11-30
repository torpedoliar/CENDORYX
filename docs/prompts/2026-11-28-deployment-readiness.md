# PROMPT: Menutup temuan review kesiapan deployment (Linux, Docker, MSI, APK)

Salin seluruh dokumen ini sebagai instruksi awal sesi agent baru. Kerjakan di repo Cendoryx MDM
(`e:\Vibe\Mobile Device Management`), branch `security/audit-remediation`. Baca `CLAUDE.md`,
`AGENTS.md`, `deploy/linux/README.md`, `deploy/windows/README.md`,
`docs/runbooks/release-and-update.md`, `docs/runbooks/release-android.md`, dan
`docs/runbooks/on-prem-upgrade.md` sebelum mulai.

**Tujuan:** setiap artefak rilis (tarball Linux, image Docker, MSI server + license server, APK)
dibuat dari **satu commit yang sama** yang sudah memuat security remediation dan updater fase
1–7, lalu dibuktikan lewat lifecycle test dengan hasil `failures=0`.

**Nomor versi rilis:** `<ISI_VERSI>` (contoh `0.2.3`). Kalau masih kosong, TANYA pengguna dulu.
Jangan menebak. APK `versionCode` harus lebih besar dari 5 (baseline
`release/baseline/cendoryx-agent-0.2.1-vc5.apk`).

---

## 0. Kondisi saat review (2026-11-28)

Sudah diverifikasi hijau di working tree saat ini (belum di-commit):
- Server Go dan agent-windows: `go vet`, `go build`, semua `go test` lulus.
- Web: `npm run build` OK (bundle JS 3 MB, hanya peringatan, bukan blocker).
- Android: `testDebugUnitTest` + `assembleRelease` OK, APK ditandatangani `CN=Cendoryx Release`.
- Docker: `compose config` valid, keempat image (api, migrate, web, updater) berhasil di-build.

Temuan yang harus ditutup:
1. Ada 43 file modifikasi dan sekitar 15 file test baru (untracked) dari security remediation yang
   **belum di-commit** (lihat `git status`; plan-nya ada di
   `docs/superpowers/plans/2026-11-27-security-audit-remediation.md`).
2. **MSI basi.** Semua MSI di `release/` dibuat 22–23 Nov, sebelum updater fase 1–6 (27 Nov,
   termasuk updater MSI silent di fase 4). Lifecycle Windows terakhir dari 22 Nov.
3. **Linux belum memuat commit terbaru.** Lifecycle online terakhir lulus pukul 22:29 tanggal
   27 Nov, sebelum `f05f2aa` dan sebelum remediation. Tes offline terakhir dari 22 Nov.
4. **Docker baru sampai tahap build.** Stack belum pernah di-`up` lengkap dengan TLS asli,
   migrate, health check, dan update/rollback lewat sidecar.
5. **APK tanpa versi rilis.** Tanpa `-PcdxVersionCode/-PcdxVersionName`, hasilnya
   `0.2.0-agent-loop` / `versionCode 2`, lebih rendah dari baseline vc5.

## 1. Jebakan environment di mesin ini (sudah terbukti)

- `go test` lokal gagal dengan `fork/exec ...test.exe: Access is denied`, karena kebijakan
  Windows memblokir exe yang baru dibuat. Ini **bukan** kegagalan test. Jalankan test Go di
  container:
  ```
  MSYS_NO_PATHCONV=1 docker run --rm -v "$(pwd -W):/src" -v cendoryx-gocache:/root/.cache \
    -v cendoryx-gomod:/go/pkg/mod -w /src/server -e CGO_ENABLED=0 \
    golang:1.26-alpine@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab \
    sh -c 'go test ./... && cd ../agent-windows && go test ./...'
  ```
- Gradle: `JAVA_HOME` default mengarah ke JRE 8 dan `agent-android/local.properties` berisi
  `sdk.dir=` kosong. Set
  `JAVA_HOME="C:\Program Files\Eclipse Adoptium\jdk-17.0.18.8-hotspot"` dan
  `ANDROID_HOME=C:\Users\IT10\AppData\Local\Android\Sdk` per perintah. Jangan commit
  `local.properties`.
- `deploy/.env` lokal versi lama: belum ada `CENDORYX_DEPLOY_DIR`, `CENDORYX_UPDATER_TOKEN`, dan
  `CENDORYX_MASTER_KEY`. `deploy/tls/` kosong. Untuk smoke test, buat env dan TLS **terpisah**
  (mis. `deploy/.env.smoke`, CA dev sekali pakai). Jangan menimpa `.env` milik pengguna, dan jangan
  commit secret atau kunci apa pun.
- Lifecycle MSI (`deploy/windows/test/lifecycle.ps1`, `msi-elevated.ps1`) butuh PowerShell
  **elevated**. Kalau sesi tidak elevated, siapkan perintahnya lalu minta pengguna menjalankannya.

## 2. Langkah kerja (urut, tiap langkah ada bukti)

1. **Commit remediation.** Review `git diff` per area (android, agent-windows, deploy/windows,
   server, web, docs), jalankan semua verifikasi di §0, lalu commit kecil per area (pesan
   `fix(security): ...` / `test(...): ...`). Jangan masukkan `.claude/`, `graphify-out/`,
   `.gotmp/`, `server;C`, atau `server/internal/licenseserver/ui/.impeccable/`. Tanyakan ke
   pengguna sebelum memasukkan `docs/prompts/`. **Jangan push atau merge ke `main` tanpa izin
   pengguna.** Catat hash commit sebagai `RELEASE_SHA`.
2. **Build artefak dari `RELEASE_SHA`** (working tree bersih, cek dengan `git status`):
   - Linux online + offline, amd64 dan arm64:
     `deploy/build-release.ps1 -Version <ISI_VERSI>` (tambahkan `-Offline` untuk varian offline),
     plus `deploy/build-license-server-release.ps1`.
   - MSI: `deploy/build-windows-release.ps1 -Version <ISI_VERSI> -PgZip <path> -BuildWeb`, plus
     `deploy/build-license-server-windows.ps1`. Pastikan `CENDORYX_EMBEDDED_LICENSE_KEYS` /
     `CENDORYX_EMBEDDED_RELEASE_KEYS` terisi kalau rilisnya memang memakainya. Tanyakan ke pengguna
     sumber kunci dan path PostgreSQL zip, jangan mengarang.
   - Docker: build image dengan tag `<ISI_VERSI>`, lalu catat digest-nya.
   - APK: `:app:assembleRelease -PcdxVersionCode=<N lebih dari 5> -PcdxVersionName=<ISI_VERSI>`.
     Verifikasi dengan `apksigner verify --print-certs` (sertifikat harus `CN=Cendoryx Release`)
     dan `aapt dump badging` (versi harus sesuai).
   - Signed bundle/manifest updater: `deploy/build-signed-release.ps1`, sesuai
     `docs/runbooks/release-and-update.md`.
3. **Lifecycle Linux** (`deploy/linux/test/run.ps1` dan `run-license-server.ps1`) untuk varian
   online dan offline. Hasil harus `=== SUMMARY: failures=0 ===`. Simpan ke
   `release/linux-lifecycle-result.txt` dan `release/linux-offline-result.txt`.
4. **Lifecycle MSI** (elevated): install, upgrade, broken upgrade, rollback, uninstall, reinstall,
   purge, restore. **Tambahan wajib:** satu siklus update lewat updater MSI silent baru
   (`updater-pending.json` lalu `reconcilePending`, lihat `deploy/windows/README.md` §updater),
   termasuk satu rollback otomatis saat MSI gagal. Kalau `lifecycle.ps1` belum mencakup skenario
   ini, tambahkan check-nya dengan gaya `Check`/`CheckTrue` yang sudah ada. Simpan hasilnya ke
   `release/windows-lifecycle-result.txt` dengan `failures=0`.
5. **Smoke test Docker** dengan `deploy/compose.prod.yml` + env/TLS smoke:
   `up -d`, `migrate` selesai sukses, `api` healthy, `GET /readyz` = 200, `GET /v1/version` =
   `<ISI_VERSI>`, login dashboard via port web, enroll satu agent (emulator atau `cmd/loadagent`)
   lewat mTLS 8443, lalu satu update image lewat sidecar `updater` dan satu rollback (readyz gagal
   harus memicu kembali ke image lama). Setelah selesai, `down -v` untuk stack smoke. Tulis
   hasilnya ke `release/docker-smoke-result.txt` dengan format `ok/FAIL` + `SUMMARY` yang sama.
6. **Update dokumen status:** di `README.md` / runbook terkait, catat versi, `RELEASE_SHA`, dan
   tanggal setiap lifecycle. Jangan klaim "siap pilot" untuk hal yang belum diuji.

## 3. Di luar cakupan (catat saja, jangan dikerjakan)

- Keputusan pemilik: masa berlaku Agent Server CA produksi, kustodi kunci signing APK, uji Doze di
  Zebra, backup terjadwal/offsite.
- Code-split bundle web 3 MB.
- Mount `docker.sock` di sidecar updater (keputusan desain yang disengaja). Cukup pastikan
  tercantum di dokumen deploy sebagai risiko yang diterima.

## 4. Definisi selesai

- `git status` bersih (kecuali file lokal yang diabaikan), semua commit ada di branch, belum
  di-push tanpa izin.
- Test Go (container), Android unit test, `npm run build`, dan `docker compose build` semuanya
  hijau di `RELEASE_SHA`.
- Tiga file hasil (`linux-*`, `windows-lifecycle`, `docker-smoke`) dengan `failures=0`, semuanya
  bertanggal setelah `RELEASE_SHA`.
- APK, MSI, tarball, dan image punya versi `<ISI_VERSI>` yang sama, dan checksum SHA-256 setiap
  artefak dicatat di laporan akhir.
- Laporan akhir: daftar artefak + checksum, hasil setiap lifecycle, dan hal yang terblokir
  (mis. butuh elevated atau kunci dari pengguna).
