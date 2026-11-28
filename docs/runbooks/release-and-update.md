# Panduan Rilis & Update Server Cendoryx

Dokumen ini menjelaskan langkah praktis **mengirim update** (sisi vendor) dan **menerima update / rollback** (sisi customer) untuk seluruh target deployment Cendoryx: **Linux Native (`systemd`)**, **Windows Server (MSI)**, dan **Docker Compose**.

> [!IMPORTANT]
> **Urutan Deploy Wajib:** Selalu perbarui **License Server** lebih dulu sebelum memperbarui server **MDM** milik customer, agar kontrol rilis (`promote`, `yank`, `pin`, unduh bundle) dan pencatatan heartbeat versi terbaru sudah siap dipakai oleh server MDM.

---

## Bagian A — Langkah Vendor (Mengirim Update)

### 1. Pastikan Migrasi Database *Expand-Only*

Sebelum membuat rilis, pastikan seluruh berkas baru di `server/migrations/` dan `server/migrations-central/` bersifat *expand-only*:
- Boleh menambah tabel, kolom baru (nullable atau memiliki `DEFAULT`), atau indeks.
- Jangan langsung menghapus atau mengganti nama kolom/tabel yang masih dipakai oleh binary versi sebelumnya (`N-1`).
- Aturan ini otomatis diuji oleh job `expand-contract` (`server/dev/test-expand-contract.ps1`) saat pipeline rilis berjalan.

### 2. Buat dan Push Tag Versi

Pastikan semua perubahan sudah di-merge ke branch utama, lalu buat tag berawalan `v` sesuai format semver `vX.Y.Z`:

```bash
git tag v0.2.0
git push origin v0.2.0
```

> [!NOTE]
> Job penandatanganan rilis (`sign-verify-publish`) di CI hanya mau berjalan dari ref `refs/tags/v*`.

### 3. Jalankan Workflow GitHub Actions `release`

1. Buka tab **Actions** di repositori GitHub → pilih workflow **release** (`.github/workflows/release.yml`).
2. Klik **Run workflow** dan pastikan **Use workflow from** memilih **Tag `vX.Y.Z`** yang baru dibuat.
3. Isi parameter input:
   - `version`: versi tanpa awalan `v`, misalnya `0.2.0`.
   - `channel`: pilih **`pilot`** terlebih dahulu (jangan langsung `stable`).
   - `min_from_version`: versi minimum yang diizinkan upgrade langsung (mis. `0.1.0`).
   - `android_version_code`: angka bulat yang lebih tinggi dari rilis APK sebelumnya.
   - `notes`: catatan rilis singkat untuk admin customer.
4. Klik **Run workflow**. CI akan menjalankan uji kompatibilitas DB `expand-contract` dan membangun paket Linux (`amd64`/`arm64`), APK Android, MSI Windows (bila `PG16_WIN_ZIP_URL` dikonfigurasi), serta Docker multi-arch + arsip OCI offline.

### 4. Approve di Environment `release-signing`

1. Saat job `sign-verify-publish` menunggu persetujuan di environment **`release-signing`**, reviewer yang berwenang membuka halaman workflow run dan klik **Review deployments → Approve and deploy**.
2. CI akan menandatangani `manifest.json` dengan kunci privat **Ed25519**, memverifikasi semua checksum SHA-256, mendorong image ke `ghcr.io/<owner>/cendoryx-{api,web,migrate,updater}:<versi>`, dan mengunggah paket rilis ke License Server pada channel **`pilot`**.

### 5. Uji di Server Pilot, lalu Promote ke `stable`

1. Uji rilis `vX.Y.Z` di server pilot internal/terpilih (pastikan server pilot memakai channel `pilot`).
2. Jika hasil uji sehat, buka UI **License Server** → tab **Rilis**.
3. Cari rilis `cendoryx vX.Y.Z` (dan `cendoryx-license-server` bila ada), lalu klik tombol **Promote to stable** (`POST /v1/releases/{id}/promote`).
4. Rilis kini tersedia untuk seluruh server customer di channel `stable` **tanpa perlu build ulang**.

### 6. Penanganan Bug Kritis: Yank & Pin Versi

- **Hentikan penyebaran rilis bermasalah (Kill-Switch / Yank):**
  1. Buka UI **License Server** → tab **Rilis**.
  2. Klik tombol **Yank** pada versi bermasalah (`POST /v1/releases/{id}/yank`) dan isi alasannya.
  3. Server yang belum update tidak akan melihat versi tersebut di daftar update. Server yang sudah terlanjur update dapat melakukan **Rollback** ke `N-1`. (Jika perlu mengaktifkan kembali, tersedia tombol **Unyank**).
- **Kunci versi untuk instalasi tertentu (Pin):**
  1. Buka UI **License Server** → tab **Instalasi**.
  2. Klik **Pin versi** pada instalasi tujuan (`PUT /v1/installations/{id}/pin`), isi versi maksimum (mis. `0.2.0`) lalu simpan. Kosongkan isian untuk melepas pin.

### 7. Mengunduh Bundle Offline untuk Customer *Air-Gapped*

Untuk server customer yang tidak terhubung internet ke License Server maupun GHCR:
1. Buka UI **License Server** → tab **Rilis**.
2. Pada baris versi rilis yang diinginkan, pilih target dari dropdown di kolom **Bundle & Aksi**:
   - `linux-amd64` — server Linux x86_64 (`systemd`)
   - `linux-arm64` — server Linux ARM64 (`systemd`)
   - `windows-x64` — Windows Server 64-bit (MSI)
   - `docker-amd64` — Docker Compose x86_64 (berisi arsip image OCI `.tar.gz`)
   - `docker-arm64` — Docker Compose ARM64 (berisi arsip image OCI `.tar.gz`)
3. Klik **Bundle offline** (memanggil `GET /v1/releases/{id}/bundle?target=<target>`) untuk mengunduh satu file `.tar.gz` bertanda tangan Ed25519 (sudah menyertakan APK agent bila ada), lalu kirimkan file tersebut ke admin customer.

---

## Bagian B — Langkah Customer per Target (Menerima Update & Rollback)

Semua target memakai menu yang sama di Dashboard Cendoryx: buka **Pengaturan instalasi → tab Pembaruan**.

### 1. Linux Native (`systemd`)

Layanan `cendoryx-updater.service` terpasang otomatis saat instalasi melalui [install.sh](../../deploy/linux/install.sh).

- **Update 1-Klik Online:**
  1. Pastikan status badge menunjukkan **Updater aktif (native)**.
  2. Di bagian **Rilis tersedia**, klik **Update sekarang** pada versi baru. (Atau centang **Jendela pembaruan terjadwal**, isi jam lokal mis. `03:00`, lalu simpan agar berjalan otomatis pada jam maintenance).
  3. Server melakukan backup dump ke `/var/lib/cendoryx/updater-backups/`, mengganti binary dengan menyimpan `*.old`, menjalankan migrasi, memeriksa `/readyz`, lalu melakukan *self-update* `cendoryx-updater`. Halaman akan menyegarkan status setelah selesai (~10–30 detik).
- **Update Offline (*Air-Gapped*):**
  1. Di bagian **Unggah bundle pembaruan offline**, pilih file `cendoryx-<versi>-linux-<arch>.tar.gz` dari vendor.
  2. Klik **Unggah & Terapkan** dan tunggu hingga versi aktif berubah.
- **Rollback:**
  - **Otomatis:** Jika `/readyz` gagal setelah update, updater langsung mengembalikan binary `*.old` dan database pra-update (`rolled_back`).
  - **Manual lewat UI:** Klik tombol **Rollback ke v\<versi\>** di bagian atas halaman **Pembaruan** untuk memulihkan binary `*.old`. (Migrasi DB bersifat *expand-only* sehingga tetap kompatibel).
- **Fallback CLI (bila Dashboard tidak bisa dibuka):**
  ```bash
  tar xzf cendoryx-<versi>-linux-<arch>-online.tar.gz
  cd cendoryx-<versi>-linux-<arch>-online
  sudo bash install.sh upgrade
  ```

### 2. Windows Server (MSI)

Windows Service `CendoryxUpdater` terpasang otomatis oleh MSI ([cendoryx-server.wxs](../../deploy/windows/cendoryx-server.wxs) dan [setup.ps1](../../deploy/windows/setup.ps1)) dengan konfigurasi di `%ProgramData%\Cendoryx\updater.conf`.

- **Update 1-Klik Online:**
  1. Pastikan status menunjukkan **Updater aktif (native)** dan tidak ada proses instalasi MSI lain yang sedang berjalan.
  2. Klik **Update sekarang** pada versi target (atau gunakan **Jendela pembaruan terjadwal**).
  3. `CendoryxUpdater` membuat dump DB ke `%ProgramData%\Cendoryx\data\updater-backups\`, menyimpan salinan MSI di `%ProgramData%\Cendoryx\data\updater-cache\`, mencatat `updater-pending.json`, lalu menjalankan silent MSI (`msiexec.exe /i ... /qn /norestart`).
  4. Setelah service menyala kembali, `CendoryxUpdater` otomatis memverifikasi `/readyz` & `/v1/version` (`reconcilePending`) dan memperbarui riwayat di Dashboard.
- **Update Offline (*Air-Gapped*):**
  1. Unggah file bundle target `windows-x64` pada bagian **Unggah bundle pembaruan offline** → klik **Unggah & Terapkan**.
- **Rollback:**
  - Klik **Rollback ke v\<versi\>** di Dashboard. `CendoryxUpdater` menjalankan `msiexec` secara silent memakai MSI `N-1` yang tersimpan di `%ProgramData%\Cendoryx\data\updater-cache\` (didukung oleh `AllowDowngrades="yes"`).
- **Catatan *Add/Remove Programs* & Fallback CLI:**
  - Karena update memakai MSI resmi, versi yang tercatat di **Apps & Features / Add or Remove Programs**, PostgreSQL 16, dan `cendoryx-updater.exe` selalu sinkron.
  - Jika Dashboard tidak dapat diakses, buka Command Prompt / PowerShell **Run as Administrator** lalu jalankan manual:
    ```powershell
    msiexec /i cendoryx-server-<versi>-x64.msi /qn /l*v upgrade.log
    ```
    Untuk rollback manual ke versi sebelumnya dari cache lokal:
    ```powershell
    msiexec /i "%ProgramData%\Cendoryx\data\updater-cache\cendoryx-server-<versi-sebelumnya>-x64.msi" /qn /l*v rollback.log
    ```

### 3. Docker Compose

Pada mode Docker ([compose.prod.yml](../../deploy/compose.prod.yml)), pembaruan dijalankan oleh container sidecar `updater` yang terhubung ke `api` melalui network internal `updater_net`.

- **Risiko yang diterima (`docker.sock` pada sidecar):** Container `updater` me-mount `/var/run/docker.sock` (setara akses root ke Docker host) secara sengaja agar orchestrator compose dapat menarik image, me-restart stack, dan memperbarui dirinya sendiri, sementara container `api` tetap terisolasi (`read_only: true`, `tmpfs: /tmp` dibatasi `noexec,nosuid`, `cap_drop: ALL`, tanpa akses socket Docker). Hanya `updater` yang berjalan pada `updater_net` internal dan mengeksekusi image bertanda tangan Ed25519 dari `CENDORYX_IMAGE_ALLOWLIST`.

- **Persiapan Awal (Setup di `deploy/.env`):**
  Lihat contoh di [deploy/.env.example](../../deploy/.env.example) dan pastikan variabel berikut terisi di `deploy/.env`:
  1. `CENDORYX_DEPLOY_DIR`: path absolut direktori `deploy/` pada host Docker (mis. `/opt/cendoryx/deploy`, cek dengan `pwd` di dalam folder `deploy/`).
  2. `CENDORYX_UPDATER_TOKEN`: token acak minimal 16 karakter (mis. `openssl rand -hex 32`) untuk komunikasi `api` ↔ `updater`.
  3. `CENDORYX_IMAGE_ALLOWLIST`: biarkan `ghcr.io/` (daftar prefix registry/repo yang diizinkan).
  4. **Khusus server online dengan GHCR private:** jalankan `docker login ghcr.io` satu kali di host Docker menggunakan kredensial yang memiliki akses baca image Cendoryx.
- **Update 1-Klik Online:**
  1. Pastikan status menunjukkan **Updater aktif (docker)**, lalu klik **Update sekarang** pada rilis target.
  2. Sidecar `updater` memvalidasi allowlist & signature Ed25519, menarik image `api`, `web`, `migrate`, dan `updater` yang di-pin `@sha256`, melakukan `pg_dump` ke volume `updater_data`, memperbarui `deploy/.env` secara atomik (sambil menyimpan `prev-images.env`), menjalankan job `migrate`, menyalakan `api` & `web`, mengecek `/readyz`, lalu menjalankan `compose-self-up` untuk memperbarui dirinya sendiri di langkah akhir.
- **Update Offline (*Air-Gapped*):**
  1. Unduh bundle `docker-amd64` atau `docker-arm64` dari License Server.
  2. Unggah di **Unggah bundle pembaruan offline → Unggah & Terapkan**. Sidecar `updater` akan menjalankan `docker load`, memverifikasi `image_id`, dan me-restart container tanpa akses internet.
- **Rollback:**
  - Klik **Rollback ke v\<versi\>** di Dashboard. Sidecar `updater` mengembalikan tag/digest image dari `prev-images.env` ke `deploy/.env` dan menyalakan ulang container `api` & `web`.
- **Fallback CLI (bila Dashboard tidak bisa dibuka):**
  Gunakan skrip [deploy/docker-update.sh](../../deploy/docker-update.sh) dengan digest `@sha256` dari `manifest.json`:
  ```bash
  ./deploy/docker-update.sh \
    --api-image ghcr.io/<owner>/cendoryx-api@sha256:<digest-api> \
    --web-image ghcr.io/<owner>/cendoryx-web@sha256:<digest-web> \
    -f deploy/compose.prod.yml \
    --env-file deploy/.env
  ```

---

## Rollout Agent APK & Notifikasi

- **Rollout Agent APK Dimulai dari `0%`:** Jika paket update server menyertakan file APK agent Android baru, `cendoryx-updater` otomatis memvalidasi dan men-stage APK tersebut ke katalog tenant pada kanal `pilot`, lalu mengatur **persentase rollout agent** (`agent_update_rollout_percent`) ke **`0%`**. Perangkat di lapangan **tidak** langsung ter-update sampai admin menaikkan persentase rollout secara bertahap (mis. `10% → 50% → 100%`) di **Pengaturan instalasi → Pembaruan → Distribusi bertahap agent APK**.
- **Audit Log, Email/Telegram & Heartbeat:** Setiap kejadian update (`succeeded`, `rolled_back`, `failed`, maupun pemberitahuan rilis baru yang tersedia) dicatat ke **Audit Log** (`instance.update.*`), dikirim ke kanal **Email / Telegram** apabila sudah dikonfigurasi di tab **Email & Telegram**, serta dilaporkan ke License Server melalui **heartbeat** (khusus instalasi online) agar tim support/vendor dapat memantau status versi seluruh instalasi.

---

## Mengaktifkan Lisensi Setelah Install

Rilis `0.2.3` dan seterusnya menanam public key authority (`k1`) secara *build-time* lewat `CENDORYX_EMBEDDED_LICENSE_KEYS`. Untuk instalasi lama tanpa embedded key, atau saat menambah/merotasi key authority tanpa install ulang:

1. Ambil daftar public key authority dari License Server (`GET /v1/authority-keys` atau halaman **Authority Keys**), lalu gabungkan semua key dengan format `<key_id>:<base64>` dipisahkan koma:
   ```text
   CENDORYX_LICENSE_PUBLIC_KEY=k1:<base64_pub_1>,k2:<base64_pub_2>
   ```
2. Tambahkan baris tersebut ke file bootstrap `cendoryx.conf`:
   - **Windows Server (MSI):** `C:\ProgramData\Cendoryx\cendoryx.conf`
   - **Linux (`systemd`):** `/etc/cendoryx/cendoryx.conf`
   - **Docker Compose:** `deploy/.env`
3. Restart service (`Restart-Service Cendoryx` di Windows, `sudo systemctl restart cendoryx` di Linux, atau `docker compose up -d api`).
4. Pastikan log startup memuat `"license verification enabled"` (`keys >= 1`), lalu buka **Pengaturan → Lisensi** di dashboard untuk mengaktifkan lisensi (online atau offline request/import).

> [!NOTE]
> Rilis berikutnya menanam authority public key langsung ke binary pada saat build (`CENDORYX_EMBEDDED_LICENSE_KEYS`), sehingga langkah edit `cendoryx.conf` tidak lagi diperlukan untuk instalasi baru.
