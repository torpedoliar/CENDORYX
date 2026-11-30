# Desain Sistem Update Terpadu Cendoryx (On-Premises & VPS)

## Tujuan

Menyediakan sistem update server yang **proper, mudah bagi operator awam maupun enterprise, minim risiko, dan seragam** di seluruh target deployment Cendoryx — **Linux Native (`systemd`)**, **Windows Server (MSI)**, dan **Docker Compose** — baik di VPS yang terhubung internet maupun lingkungan on-premises *air-gapped*.

Prinsip utama:
- **Satu UX di sisi penerima:** semua target memakai alur `Dashboard (UpdatesPanel)` → `API (/v1/instance/updates/*)` → `cendoryx-updater` (loopback/internal) dengan fallback CLI bila UI tidak bisa diakses.
- **Satu tombol rilis di sisi pengirim:** CI GitHub Actions (`.github/workflows/release.yml`) membangun, memvalidasi, menandatangani, dan menerbitkan seluruh target secara otomatis dari satu tag `vX.Y.Z`.
- **Re-use maksimal:** membangun di atas `server/internal/release`, `server/internal/updater`, `server/internal/httpapi/updates.go`, `server/internal/licenseserver/releases.go`, `deploy/linux/install.sh`, `deploy/windows/setup.ps1`, dan `deploy/compose.prod.yml` tanpa menulis ulang pondasi yang sudah ada.

## Status Implementasi & Keputusan Default (Aktual)

Seluruh gelombang sistem update terpadu (Fase 1–6) telah diimplementasikan dan diverifikasi terhadap arsitektur di bawah ini. Status gap awal telah tertutup dengan detail aktual berikut:

- **Installer & Service Updater (Linux & Windows):**
  - `deploy/linux/install.sh` dan `deploy/build-release.ps1` kini memaketkan dan memasang `cendoryx-updater`, menulis `/etc/cendoryx/updater.conf` (loopback `127.0.0.1:18910`, mode `native`), mengisi `CENDORYX_UPDATER_URL` & `CENDORYX_UPDATER_TOKEN` pada `/etc/cendoryx/cendoryx.conf`, serta menjalankan `cendoryx-updater.service` (`Restart=always`, exit code `3` untuk self-update).
  - `deploy/windows/cendoryx-server.wxs`, `deploy/windows/setup.ps1`, dan `deploy/build-windows-release.ps1` memaketkan `cendoryx-updater.exe`, mendaftarkan Windows Service `CendoryxUpdater` (`delayed-auto`, loopback `127.0.0.1:18910`), serta menulis `%ProgramData%\Cendoryx\updater.conf`.
- **CI Release Pipeline (`.github/workflows/release.yml`):**
  - Job `build-linux-and-android` membangun `cendoryx-updater` di dalam tarball `cendoryx-<ver>-linux-<arch>-online.tar.gz` dan `cendoryx-license-server-<ver>-linux-<arch>-online.tar.gz` (`amd64` & `arm64`), ditambah `cendoryx-agent-<ver>.apk`.
  - Job `build-docker` membangun & push multi-arch (`linux/amd64,linux/arm64`) ke GHCR, merekam `@sha256` digest di `docker-refs.json`, sekaligus mengekspor arsip OCI offline `cendoryx-docker-{api,migrate,updater,web}-<ver>-linux-<arch>.tar.gz` (`kind: docker-archive`).
  - Job `sign-verify-publish` berjalan di environment `release-signing` (wajib `refs/tags/v*`), menandatangani manifest (`cmd/release sign` dengan `-docker-refs`), memverifikasi, dan mengunggah ke License Server.
- **Windows Silent MSI & Reconcile (`server/internal/updater/updater.go`):**
  - `applyWindowsMSI` membuat backup DB pra-update, men-cache MSI versi `N` dan `N-1` di `%ProgramData%\Cendoryx\data\updater-cache\`, menulis `%ProgramData%\Cendoryx\data\updater-pending.json`, lalu meluncurkan `msiexec.exe /i <msi> /qn /norestart /l*v <log>`.
  - Saat `CendoryxUpdater` menyala kembali setelah MSI selesai, `NewEngine` menjalankan `reconcilePending()` untuk memeriksa `/readyz` + `/v1/version` (serta `ParseMSILogStatus` bila gagal) guna menetapkan status `succeeded`, `rolled_back`, atau `failed`.
- **Docker Sidecar Updater (`deploy/compose.prod.yml`, `deploy/.env.example`, `server/cmd/updater/main.go`):**
  - Service `updater` terhubung ke network `default` dan network internal `updater_net` (`internal: true`), mem-validasi referensi image terhadap `CENDORYX_UPDATER_IMAGE_ALLOWLIST` (default `ghcr.io/`), mendukung mode online (`docker pull` + verifikasi `RepoDigests`) dan offline (`docker load` + verifikasi `ImageID`), memperbarui `.env` secara atomik (`updateEnvFileAtomic`) dengan menyimpan `prev-images.env`, lalu menjalankan `compose-self-up` untuk memperbarui container `updater` terakhir.
- **License Server Fleet Controls (`server/migrations-central/0006_release_fleet_controls.sql`, `releases.go`, `updates.go`):**
  - Mendukung promosi `pilot` → `stable` (`POST /v1/releases/{id}/promote`), kill-switch `yank`/`unyank` (`POST /v1/releases/{id}/yank`, `/unyank`), pinning versi per instalasi (`PUT /v1/installations/{id}/pin`), pencatatan status update dari heartbeat (`last_update_status`, `last_update_version`, `last_update_at`), serta pembuatan **Bundle Offline** per target (`GET /v1/releases/{id}/bundle?target=linux-amd64|linux-arm64|windows-x64|docker-amd64|docker-arm64`).
- **MDM Audit, Notifikasi, Heartbeat & Rollout APK (`server/migrations/0055_update_run_updater_ref.sql`, `server/internal/httpapi/updates.go`):**
  - Tabel `public.update_run` melacak `updater_run_id`, `notified_at`, dan trigger `rollback`.
  - Scheduler (`StartUpdateScheduler` / `reconcileUpdateRuns`) mencatat hasil ke Audit Log (`instance.update.*`), mengirim notifikasi Email/Telegram, memicu heartbeat ke License Server (`TriggerCheckIn`), serta mengatur `agent_update_rollout_percent` ke `0%` saat APK agent baru otomatis di-stage ke kanal `pilot`.

### Keputusan Default Terkunci

1. **GHCR Private Registry:** Image Docker resmi diterbitkan ke `ghcr.io/<owner>/cendoryx-{api,web,migrate,updater}` (default private). Host Docker online perlu `docker login ghcr.io` satu kali; host *air-gapped* memakai bundle offline `docker-archive`.
2. **Windows MSI `AllowDowngrades="yes"`:** `deploy/windows/cendoryx-server.wxs` mengaktifkan `AllowDowngrades="yes"` pada `<MajorUpgrade>` sehingga rollback manual 1-klik ke MSI `N-1` yang di-cache di `updater-cache` dapat dijalankan langsung oleh `msiexec`.
3. **Urutan Deploy Server:** **License Server selalu diperbarui lebih dulu** sebelum server MDM pelanggan, agar endpoint kontrol rilis (`promote`, `yank`, `pin`, `bundle`) dan skema heartbeat sudah tersedia saat server MDM melakukan check-in atau cek update.
4. **Rollout Agent APK Baru pada `0%`:** Setiap kali update server membawa APK agent baru, `cendoryx-updater` men-stage APK tersebut ke kanal `pilot` dan otomatis menyetel `agent_update_rollout_percent = 0` (`0%`) agar perangkat lapangan tidak langsung ter-update sebelum admin menaikkan persentasenya secara bertahap di Dashboard.

## Keputusan Arsitektur (Terkunci)

| Aspek | Keputusan |
| :--- | :--- |
| **Target Deployment** | Setara penuh: Linux Native (`systemd`), Windows Server (MSI), dan Docker Compose. |
| **Trigger Update** | **Operator-approved:** 1-klik di Dashboard + opsi jadwal *maintenance window*. Tidak pernah silent auto-update tanpa persetujuan admin. |
| **Distribusi Artefak** | **Hybrid:** Online via License Server (+ Docker Registry `@sha256` digest-pinned untuk Docker); Air-gapped via upload 1-file *Signed Bundle* di Dashboard (termasuk OCI `.tar` untuk Docker). |
| **Keamanan & Verifikasi** | Semua manifest & artefak wajib lolos tanda tangan **Ed25519**, checksum **SHA-256**, **license entitlement**, dan **`min_from_version`** sebelum disentuh. |
| **Arsitektur Docker** | Sidecar container `updater` terisolasi di `deploy/compose.prod.yml` (hanya `updater` mengakses `docker.sock`, container `api` tetap `read_only` + `cap_drop: ALL`). `updater` hanya mengeksekusi digest bertanda tangan Ed25519 dari allowlist repo resmi. |
| **Arsitektur Windows** | Windows Service `CendoryxUpdater` (`LocalSystem`, loopback) mengeksekusi **Silent MSI (`msiexec /i <verified.msi> /qn`)** agar versi *Add/Remove Programs*, PostgreSQL 16, script, dan `cendoryx-updater` selalu sinkron (zero drift). |
| **Release Control** | 2 channel (**`pilot`** → **`stable`**) + **Release Yank (kill-switch)** + optional *version pinning* per lisensi di License Server. |
| **Downtime & Rollback** | In-place atomic upgrade (downtime singkat 5–60 dtk), **Expand-Only DB** (dijaga CI N-1 vs N), pre-update backup otomatis, **Auto-Rollback** saat `/readyz` gagal, dan tombol **Manual Rollback** ke N-1. |
| **Agent Coupling** | Artefak Android/Windows agent otomatis ter-stage & terverifikasi saat server update, tetapi rollout ke perangkat tetap terpisah dan bertahap (`0% → 10% → 50% → 100%`) dikontrol admin. |
| **Operasional** | Self-update `cendoryx-updater` di tahap akhir, pencatatan Audit Log + Alert ke Email/Telegram yang sudah dikonfigurasi, serta heartbeat versi & status update ke License Server (khusus server online). |

## Alur End-to-End

### 1. Sisi Pengirim (Vendor Release Pipeline)

1. **Tag & Dispatch:** Maintainer merge ke `main` (migrasi wajib *expand-only*), buat tag `vX.Y.Z`, lalu jalankan workflow `.github/workflows/release.yml` pada tag tersebut dengan channel awal `pilot`.
2. **Guard & Build Paralel:**
   - **Expand/Contract Guard:** jalankan binary `N-1` terhadap schema DB `N` (gagal = blokir rilis).
   - **Linux (`amd64`/`arm64`):** build `cendoryx` (web embedded), `cendoryx-admin`, dan `cendoryx-updater` → paketkan tarball (`online` & `offline`).
   - **Windows (`x64`):** build `cendoryx.exe`, `cendoryx-admin.exe`, `cendoryx-updater.exe` → paketkan `cendoryx-server-X.Y.Z-x64.msi`.
   - **Docker:** build & push image `api`, `web`, dan `updater` ke registry → rekam `@sha256` digest ke manifest + ekspor OCI `.tar.gz` untuk bundle air-gapped.
   - **Agent:** build signed Android `.apk` (dan Windows agent).
3. **Approval & Signing:** Job `sign-verify-publish` berhenti di environment `release-signing` (membutuhkan reviewer manual + ref wajib `refs/tags/v*`). `cmd/release sign` menandatangani `manifest.json` dengan Ed25519 dan mempaketkan **Offline Signed Bundle** per target.
4. **Publish ke `pilot` → Validasi → Promote ke `stable`:** CI upload ke License Server di channel `pilot`. Setelah validasi di server pilot, vendor klik **Promote ke `stable`** di License Server (tanpa rebuild).
5. **Kill-Switch (Yank):** Jika bug kritis ditemukan, vendor klik **Yank** pada versi `vX.Y.Z` di License Server. Server yang belum update berhenti melihat versi tersebut; server yang sudah terlanjur update dapat klik **Manual Rollback** ke N-1.

### 2. Sisi Penerima (Server Customer: On-Premises & VPS)

1. **Discovery / Upload:**
   - **Online:** `cendoryx` polling License Server secara berkala (membawa info lisensi, channel, dan versi aktif) untuk cek rilis baru yang tidak di-yank.
   - **Air-Gapped:** Admin upload 1-file *Offline Signed Bundle* di Dashboard `UpdatesPanel`.
2. **Pre-Flight Check:** Sebelum eksekusi (baik klik langsung maupun saat *maintenance window* tiba), `cendoryx-updater` memverifikasi: signature Ed25519, SHA-256, entitlement lisensi, `min_from_version`, ruang disk bebas, kesehatan DB, dan (khusus Windows) tidak ada proses `msiexec` aktif.
3. **Eksekusi Per Target:**
   - **Linux Native:** `pg_dump` backup → stop `cendoryx` → atomic swap binary (simpan `.old` untuk rollback) → jalankan `migrate.sh` → start `cendoryx` → tunggu `/readyz` sehat (maks 60 dtk) → stage artefak agent → self-update `cendoryx-updater` terakhir.
   - **Windows Server:** verifikasi `.msi` → jalankan `msiexec /i <msi> /qn /l*v <log>` (menjalankan `setup.ps1` backup zip, migrasi, update service & updater) → tunggu `/readyz` sehat → stage artefak agent.
   - **Docker Compose:** validasi allowlist repo + digest → online: `docker pull repo@sha256:...` / offline: `docker load` OCI `.tar` → `pg_dump` backup → jalankan service `migrate` → update `.env` (`CENDORYX_API_IMAGE`, `CENDORYX_WEB_IMAGE`) → `docker compose up -d --no-build api web` → tunggu `/readyz` sehat → stage artefak agent → update sidecar `updater` terakhir.
4. **Auto-Rollback & Manual Rollback:**
   - Bila `/readyz` gagal dalam batas waktu, `cendoryx-updater` otomatis mengembalikan artefak `N-1` (schema DB *expand-only* tetap kompatibel).
   - Artefak `N-1` dan backup DB pra-update tetap disimpan sehingga admin dapat memicu **Manual Rollback** 1-klik dari Dashboard bila ditemukan regresi pasca-update.
5. **Observabilitas & Notifikasi:**
   - Hasil update (`available`, `scheduled`, `succeeded`, `rolled_back`, `failed`) dicatat ke Audit Log, dikirim ke kanal Alert Email/Telegram (bila aktif), dan dilaporkan ke License Server melalui heartbeat (khusus server online).

## Gelombang Implementasi

### Gelombang 1 — Packaging & Auto-Install `cendoryx-updater` (3 Target)
1. **Linux Native:** Build `cendoryx-updater` di `deploy/build-release.ps1` & `.github/workflows/release.yml`. Perbarui `deploy/linux/install.sh` untuk memasang binary `cendoryx-updater`, menulis `/etc/cendoryx/updater.conf` (token acak 32-byte, loopback `127.0.0.1:18910`), memasang `cendoryx-updater.service`, serta mengisi `CENDORYX_UPDATER_URL` & `CENDORYX_UPDATER_TOKEN` di `/etc/cendoryx/cendoryx.conf`.
2. **Windows MSI:** Build `cendoryx-updater.exe` di `deploy/build-windows-release.ps1` & `release.yml`. Tambahkan ke `deploy/windows/cendoryx-server.wxs` & `deploy/windows/setup.ps1` sebagai Windows Service `CendoryxUpdater` (`LocalSystem`, loopback) dengan `updater.conf` di `%ProgramData%\Cendoryx\`.
3. **Docker Compose:** Tambahkan Dockerfile/target untuk `cendoryx-updater` dan sidecar service `updater` di `deploy/compose.prod.yml` (mount `docker.sock` hanya pada `updater`, internal network + bearer token shared lewat `.env`, container `api` tetap hardened).

### Gelombang 2 — Engine Updater: Windows Silent MSI, Docker OCI Offline, Self-Update & Manual Rollback
4. **Windows Silent MSI mode:** Extend `server/internal/updater/updater.go` (mode `windows-msi` atau deteksi `.msi` di native Windows) untuk cek mutex installer, eksekusi `msiexec /i <verified.msi> /qn`, pantau exit code + `/readyz`, dan tangani rollback MSI.
5. **Docker Online Digest + Offline OCI `.tar` + Allowlist:** Extend `DockerRunner` di `server/internal/updater/updater.go` untuk memvalidasi allowlist repository image, mendukung `docker load` dari bundle air-gapped, serta memperbarui kedua service `api` dan `web` sekaligus (bukan hanya `api`).
6. **Self-Update Daemon & Manual Rollback N-1:** Tambahkan penyimpanan metadata/artefak N-1 dan endpoint `POST /v1/rollback` pada `server/internal/updater/http.go` serta `POST /v1/instance/updates/rollback` pada `server/internal/httpapi/updates.go`. Tambahkan tahap self-update aman untuk `cendoryx-updater` (Linux & Docker) setelah target utama sehat.

### Gelombang 3 — License Server Fleet Controls & CI Pipeline Lengkap
7. **License Server Promote, Yank & Pinning:** Perbarui `server/internal/licenseserver/releases.go`, `store.go`, dan UI admin License Server untuk mendukung:
   - Promosi rilis `pilot` → `stable` tanpa re-upload.
   - Status `yanked` (kill-switch) yang otomatis menyaring rilis dari endpoint cek update.
   - Optional `pinned_version` per lisensi.
   - Endpoint heartbeat versi aktif & status update terakhir per instalasi.
8. **CI Release Pipeline:** Lengkapi `.github/workflows/release.yml` untuk build & push Docker image (`api`, `web`, `updater`) dengan `@sha256` digest ke manifest, serta mempaketkan **Offline Signed Bundle** per target (Linux, Windows, Docker OCI).

### Gelombang 4 — Dashboard UX, Maintenance Window, Pre-Flight & Alerting
9. **Maintenance Window & Pre-Flight UI:** Tambahkan penjadwalan *maintenance window* (jam/tanggal lokal server) di `server/internal/httpapi/updates.go` & `UpdatesPanel.tsx`, ringkasan pre-flight check (disk, DB, lisensi, target mode), serta tombol **Manual Rollback**.
10. **Audit Trail, Alert & Agent Auto-Stage:** Pastikan artefak Android/Windows agent ter-stage otomatis saat update server dengan `AgentUpdateRolloutPercent` tetap terkendali admin, serta hubungkan event update ke Audit Log dan kanal `internal/notify` (Email/Telegram).

## Verifikasi

- **Go unit & integration tests:** `go test ./internal/release/... ./internal/updater/... ./internal/licenseserver/... ./internal/httpapi/... -count=1` di `server/` (mencakup verifikasi Ed25519, allowlist repo Docker, simulasi rollback `/readyz` gagal, promote/yank/pinning, dan maintenance window).
- **Linux lifecycle test:** `pwsh -File deploy/linux/test/run.ps1` memverifikasi `cendoryx-updater.service` aktif, upgrade via loopback API sukses, dan rollback otomatis bekerja.
- **Docker smoke test:** `docker compose -f deploy/compose.prod.yml` memverifikasi sidecar `updater` menolak image tidak bertanda tangan / di luar allowlist, serta sukses upgrade & rollback.
- **Windows MSI test:** validasi `CendoryxUpdater` terpasang di MSI dan mampu menjalankan upgrade silent MSI + menjaga versi *Add/Remove Programs*.
- **CI Expand/Contract Guard:** workflow `release.yml` tetap lulus uji kompatibilitas binary `N-1` terhadap schema DB `N`.
