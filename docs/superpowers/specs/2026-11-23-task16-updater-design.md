# Task 16 Design Spec: Updater Terpadu (`cendoryx-updater`) untuk Cendoryx MDM & Server Lisensi

**Tanggal:** 2026-11-23
**Status:** Disetujui (desain & opsi pilot per-tenant dikonfirmasi), siap diimplementasikan.
**Rujukan:** `docs/plans/2026-11-pilot-plan.md` (Task 16), `docs/decisions/0061-signed-releases-and-optional-2fa.md`.

---

## 1. Tujuan & Prinsip Desain

Menyediakan satu mekanisme pembaruan **satu klik** dari UI (online via Server Lisensi maupun unggah paket offline) dan penjadwalan jendela pemeliharaan untuk **Cendoryx MDM** maupun **Cendoryx Server Lisensi** memakai satu binary service bersama (`cendoryx-updater`).

Jaminan inti:
- Pembaruan selalu **terverifikasi** (tanda tangan Ed25519 manifest & SHA-256 artefak via `internal/release`, plus hak lisensi `maintenance_until`).
- Pembaruan selalu **atomik terhadap kegagalan**: bila migrasi SQL gagal atau `/readyz` + `/v1/version` tidak sehat setelah start, `cendoryx-updater` otomatis mengembalikan binary `.old`, `migrations.old`, dan me-restore database dari backup pra-update.
- Untuk `cendoryx`, APK agent rilis dalam paket otomatis dipublikasikan ke katalog `apk_release` kanal `pilot` bagi **semua tenant aktif**, dan self-update armada dikendalikan oleh **rollout persen deterministik**.

---

## 2. Arsitektur Komponen

### 2.1 Kanal Lokal Terautentikasi (`server/internal/updater` & `server/cmd/updater`)
- Binary tunggal `cendoryx-updater` (`cendoryx-updater.exe` di Windows), dijalankan sebagai `systemd` unit (`cendoryx-updater.service`) / Windows Service (`CendoryxUpdater` / `CendoryxLicenseUpdater`).
- Mendengarkan hanya di loopback (`127.0.0.1:<port>`), setiap permintaan HTTP lokal wajib membawa `Authorization: Bearer <token>` (`constant-time` terhadap `CENDORYX_UPDATER_TOKEN`).
- Endpoint internal updater:
  - `GET /v1/health` -> status updater, versi, mode (`native`|`docker`), dan run yang sedang aktif.
  - `POST /v1/apply` -> menerima manifest + path/arsip paket (atau image digest untuk Docker), menjalankan siklus 9 langkah secara eksklusif (mutex single-flight).
- Abstraksi `ServiceController`: implementasi produksi (`systemd` / `sc.exe` / Docker Compose CLI) dan implementasi teruji untuk harness proses nyata lokal di Linux container maupun Windows.

### 2.2 Langkah Eksekusi Update & Rollback Otomatis
1. **Verifikasi paket**: muat & verifikasi manifest Ed25519 menggunakan `release.ResolveKeyRing`, verifikasi SHA-256 & ukuran seluruh artefak lokal (`tar.gz`/`.msi`/`.apk`/binary) di staging sementara, periksa `min_from_version`, dan periksa batas hak lisensi (`maintenance_until` bila `term == "perpetual"`).
2. **Pre-flight**: cek ruang disk kosong minimal dan uji koneksi PostgreSQL (`SELECT 1`).
3. **Backup otomatis**: dump DB (`pg_dump -Fc`) + snapshot config & `migrations` ke `<data_dir>/updater-backups/pre-update-<ts>/`.
4. **Stop service target** (`cendoryx` / `cendoryx-license-server`).
5. **Ganti binary & migrations**: simpan binary lama sebagai `<bin>.old` dan direktori migrasi lama sebagai `migrations.old`, pasang binary & migrasi baru.
6. **Migrasi DB**: terapkan migrasi baru secara berurutan (mencatat ke `cendoryx_deploy.applied_migration` agar idempoten; terapkan `app-role.sql` untuk `cendoryx`). Bila gagal -> restore binary `.old` & `migrations.old`, **restore DB dari backup pra-update**, start service lama, verifikasi `/readyz`, status = `rolled_back`.
7. **Start service target**.
8. **Cek kesehatan (`/readyz` + `/v1/version`)**: poll hingga `200 OK` dan `version == target`. Bila timeout/versi salah -> stop service, restore binary `.old` & `migrations.old`, **restore DB** (karena migrasi sempat dijalankan), start service lama, verifikasi `/readyz`, status = `rolled_back`.
9. **Pasca-sukses (`cendoryx`)**: jika paket membawa APK agent rilis (`android` metadata + `.apk`), salin ke `CENDORYX_APK_DIR` untuk setiap tenant aktif dan insert baris ke `apk_release` pada kanal `pilot` (idempoten bila `(tenant_id, package, version_code)` sudah ada).

### 2.3 Hak Update per Lisensi (`maintenance_until`)
- `internal/release.FilterEntitledReleases(releases, currentVersion, licensePayload)`:
  - Bila `licensePayload != nil && Term == "perpetual" && MaintenanceUntil != nil`: hanya rilis dengan `ReleasedAt <= *MaintenanceUntil` yang diizinkan dan ditampilkan ke UI sebagai versi tersedia.
  - Rilis dengan `ReleasedAt > *MaintenanceUntil` disaring keluar di `GET /v1/instance/updates` dan ditolak eksplisit bila diunggah offline atau dipaksa via API (`403 maintenance_expired`).

### 2.4 Rollout Persen Self-Update Agent & Kanal Rilis Server Lisensi
- **Server Lisensi** menambah endpoint instalasi bertanda tangan Ed25519:
  - `POST /v1/installations/releases` -> memverifikasi tanda tangan instalasi (sama seperti check-in) dan mengembalikan daftar rilis terverifikasi untuk produk (`manifest` + daftar artefak).
  - `POST /v1/installations/releases/{id}/download` -> memverifikasi tanda tangan instalasi dan mengirimkan file artefak rilis (`http.ServeFile`) setelah cek SHA-256.
  - Server Lisensi UI & API sendiri juga terhubung ke `cendoryx-updater` (tab Pengaturan -> Self-Update: daftar versi tersedia, Update sekarang, unggah paket offline, jendela pemeliharaan, riwayat).
- **MDM Server & Web UI**:
  - Migrasi `0047_updater_and_agent_rollout.sql`: tabel `update_run` (riwayat pembaruan) + pengaturan live di `instance_settings`: `updates.window_enabled`, `updates.window_time`, `updates.channel`, `agent.update_channel`, `agent.update_rollout_percent`.
  - `agent_loop.go`: `handleHeartbeat` membaca `agent.update_channel` & `agent.update_rollout_percent`. Penentuan eligibility deterministik per perangkat (`fnv/sha256(device_id + ":" + version_code) % 100 < rollout_percent`) sehingga stabil per perangkat.
  - UI **Pengaturan → Pembaruan** (`UpdatesPanel.tsx` di `InstanceSettingsCard`): versi aktif & status updater, daftar rilis tersedia + catatan (terfilter lisensi), tombol **Update sekarang**, unggah paket offline, jendela pemeliharaan, rollout persen self-update agent (`0–100%`), dan riwayat pembaruan (`succeeded` / `rolled_back` / `failed`).

### 2.5 Varian Docker Pull per Digest
- `internal/release` mendukung `kind: "docker"` dengan `digest` (`sha256:...`) / `filename` image reference ber-digest (`image@sha256:...`).
- `deploy/compose.prod.yml` dan `deploy/docker-update.sh` (+ mode `docker` di `cendoryx-updater`) menarik image berdasarkan `@sha256:<digest>` yang tercantum di manifest bertanda tangan, memverifikasi `RepoDigest` sebelum mengaktifkan container baru, dan rollback ke digest sebelumnya bila `/readyz` gagal.

### 2.6 Pembaruan Installer Linux & Windows
- `deploy/linux/install.sh` & `install-license-server.sh` ikut memasang `cendoryx-updater` + unit systemd (`cendoryx-updater.service` / `cendoryx-license-updater.service`), menulis `updater.conf` (`0600`) dengan token lokal acak, serta menyuntikkan `CENDORYX_UPDATER_URL` + `CENDORYX_UPDATER_TOKEN` ke bootstrap server.
- `deploy/windows/setup.ps1`, `setup-license-server.ps1`, dan file WiX `.wxs` ikut membundel dan mendaftarkan `cendoryx-updater.exe` sebagai Windows Service (`CendoryxUpdater` / `CendoryxLicenseUpdater`).
