# Update Docker Compose dari 0.2.9 ke Cendoryx 0.3.0

Untuk stack License Server (`compose.license-server.yml`) dan MDM (`compose.prod.yml`) bagi pemilik
yang **sudah menjalankan 0.2.9**.
Sumber: `deploy/docker-update.sh`, `deploy/docker-update-license-server.sh`,
`deploy/lib/docker-common.sh`, `deploy/compose.prod.yml`, `deploy/compose.license-server.yml`,
`deploy/backup.sh`, `deploy/restore.sh`.

> **Belum diuji:** update **0.2.9 -> 0.3.0** di mesin nyata / VM. `docker-update.sh` dan
> `docker-update-license-server.sh` diturunkan dari skrip dan belum dijalankan otomatis di CI.
>
> **Arsip image 0.3.0:** arsip OCI lokal ada di `01-INSTALLER/License-Server/Docker/` (`license-server`,
> `migrate-central`) dan `01-INSTALLER/MDM-Server/Docker/` (`api`, `web`, `migrate`, `updater`).
> Digest `image_id` masing-masing tercantum di `50-Manifest/` dan `docker-refs.json` /
> `license-server-docker-refs.json` di keluaran build.

> **Prasyarat lisensi (0.3.0):** sebelum menaikkan MDM, baca [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md).
> Check-in pertama MDM 0.3.0 mengonversi lisensi v2 ke v3 dan **menghanguskan sisa masa tenggang v2**:
> lisensi yang sudah lewat `expires_at` (walau masih dalam 14 hari) langsung `expired` dan dashboard hanya-baca.
> Periksa instalasi berstatus *Masa tenggang* di License Server, lalu perpanjang atau tunda sesuai bagian 2 dokumen itu.

## 1. Prasyarat `[Dari skrip]`

- Docker Engine + `docker compose` v2, `bash`, `curl`, `tar`, `awk`.
- Berkas `deploy/.env` dan/atau `deploy/.env.license-server` mode `0600` (bukan symlink).
- Skrip update **hanya** menerima referensi immutable `<repo>@sha256:<64 hex>` (`cdx_require_digest_ref`).
- Ruang disk untuk dump database + snapshot volume di `deploy/backups/` serta **≥ 2,4 GB ruang kosong** pada volume/drive `CENDORYX_DATA_DIR` untuk `maps-cache`.
- **Urutan wajib:** **License Server DULU, lalu MDM.**
- **Jangan pernah memakai `docker compose down -v`** (menghapus volume menghapus kunci otoritas `k1` dan seluruh data).

## 2. Cek versi saat ini (0.2.9) `[Terverifikasi]`

License Server:

```bash
cd /opt/cendoryx-license/deploy
docker compose --env-file .env.license-server -f compose.license-server.yml ps
curl -fsS http://127.0.0.1:18800/readyz
curl -fsS http://127.0.0.1:18800/v1/version
```

MDM:

```bash
cd /opt/cendoryx/deploy
docker compose --env-file .env -f compose.prod.yml ps
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version
grep -E 'CENDORYX_(API|WEB|MIGRATE)_IMAGE' .env
```

## 3. Cocokkan arsip image 0.3.0 `[Terverifikasi]`

Di folder `01-INSTALLER/License-Server/Docker/` dan `01-INSTALLER/MDM-Server/Docker/`:

```bash
sha256sum -c SHA256SUMS.txt
```

Cocokkan juga dengan manifest `r1` di `50-Manifest/` (`80-Verifikasi/71-Memverifikasi-Paket.md`).

## 4. Backup sebelum mulai `[Terverifikasi]`

1. Pastikan **Paket Pemulihan Terenkripsi** License Server sudah tersimpan offline.
2. Buat backup terenkripsi kedua stack lalu salin ke off-host:

```bash
# License Server
bash backup-license-server.sh --passphrase-file /root/cdx-passphrase

# MDM (peta di volume cendoryx_maps tidak ikut backup)
CENDORYX_BACKUP_PASSPHRASE_FILE=/root/cdx-passphrase bash backup.sh
```

Salin folder `backups/` serta salinan `.env` / `.env.license-server` (berisi `CENDORYX_MASTER_KEY`) ke penyimpanan off-host.

## 5. Langkah update berurutan

### 5a. Langkah 1 — Muat image baru & update License Server DULU `[Dari skrip]`

```bash
cd /opt/cendoryx-license/deploy
docker load -i cendoryx-docker-license-server-0.3.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-migrate-central-0.3.0-linux-amd64.tar.gz
```

Lihat digest (`sha256:...` dari `docker images --digests` atau dari manifest `50-Manifest/cendoryx-license-server-0.3.0.manifest.json`), atau untuk arsip offline beri tag & push ke registry lokal agar memiliki `@sha256:<digest>`, lalu jalankan:

```bash
bash docker-update-license-server.sh \
  --image <repo-license-server>@sha256:<digest> \
  --migrate-image <repo-migrate-central>@sha256:<digest> \
  --env-file .env.license-server
```

*(Jika host offline tanpa registry lokal, jalankan `backup-license-server.sh` dulu, catat image ID lama, perbarui variabel image di `.env.license-server`, lalu jalankan `docker compose --env-file .env.license-server -f compose.license-server.yml up --no-build --exit-code-from migrate-central migrate-central` kemudian `up -d --no-build central`.)*

`migrate-central` menjalankan migrasi `0015_license_packages.sql` **secara otomatis** tanpa menyentuh kunci otoritas `k1`.

Verifikasi License Server 0.3.0:

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml ps
curl -fsS http://127.0.0.1:18800/readyz
curl -fsS http://127.0.0.1:18800/v1/version      # harus 0.3.0
```

Login UI License Server dan pastikan menu **Keamanan** menampilkan fingerprint `53e39545...`.

### 5b. Langkah 2 — Muat image baru & update MDM `[Dari skrip]`

> Jalankan langkah ini **hanya setelah** License Server 0.3.0 sehat pada langkah 5a.

```bash
cd /opt/cendoryx/deploy
docker load -i cendoryx-docker-api-0.3.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-web-0.3.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-migrate-0.3.0-linux-amd64.tar.gz
```

Jalankan update dengan referensi `@sha256:<digest>`:

```bash
bash docker-update.sh \
  --api-image <repo-api>@sha256:<digest> \
  --web-image <repo-web>@sha256:<digest> \
  --migrate-image <repo-migrate>@sha256:<digest> \
  --env-file .env
```

`docker-update.sh` otomatis: mengambil snapshot image lama, dump DB + snapshot volume, menulis digest baru, menjalankan `migrate` (migrasi baru `0067`/`0068` otomatis), menyalakan `api` & `web`, dan memeriksa `/readyz` + `/nginx-health`. Gagal -> rollback otomatis.

Verifikasi MDM 0.3.0:

```bash
docker compose --env-file .env -f compose.prod.yml ps
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8902/nginx-health
curl -fsS http://127.0.0.1:8080/v1/version      # harus 0.3.0
docker compose --env-file .env -f compose.prod.yml logs --tail 50 api
```

### 5c. Langkah 3 — Verifikasi lisensi tetap valid & Periksa sekarang `[Terverifikasi]`

Setelah check-in pertama, `GET /v1/license` harus menampilkan `format_version: 3` dan `set_sequence >= 1` dengan seat/edisi yang sama (bila v2 masih berlaku). Bila `state` menjadi `expired` dengan notice konversi, itu akibat konversi (bagian 2 Migrasi-Lisensi-0.3.0.md): perpanjang paket `base` di License Server, lalu **Periksa sekarang**.

- MDM 0.3.0 tetap menanam kunci `k1` (`53e39545...`) yang sama dengan 0.2.9.
- Login dashboard MDM → **Pengaturan → Lisensi**: pastikan status **Aktif**, klik **Periksa sekarang**, dan cek di UI License Server status penyaluran berubah/tetap **Terpasang di MDM**.

### 5d. Langkah 4 — Peta Indonesia: volume dipertahankan & verifikasi latar belakang `[Dari skrip + kode]`

- **Peta tidak perlu dipasang ulang:** volume `cendoryx_maps` tidak disentuh oleh `docker-update.sh`.
- Saat container `api` start, MDM memverifikasi peta di latar belakang:
  - Dashboard menampilkan progres `%` dan `GET /v1/maps/config` memuat `progress_bytes` & `total_bytes`.
  - Log container `api` (`docker compose ... logs api | grep "map package verification"`) mencatat `started`, `progress`, `finished`/`failed`.
  - Snapshot ditulis ke `maps-cache` di dalam volume `CENDORYX_DATA_DIR`, sehingga butuh **≥ 2,4 GB ruang kosong** pada filesystem Docker volume host (batas 30 menit).
- **Data yang diminta bila macet** (> 30 menit `verifying` atau `invalid` padahal ruang cukup):
  1. Output `GET /v1/maps/config`.
  2. Output `docker compose --env-file .env -f compose.prod.yml logs --tail 200 api | grep "map package verification"`.
  3. Output `df -h` pada host volume Docker dan daftar berkas `maps-cache` di dalam volume data `api`.
  4. Jenis installer (`Docker`), `/v1/version`, jenis storage Docker, dan isi `/maps/manifest.json`.

### 5e. Dari web updater

`compose.prod.yml` standar tidak menyertakan layanan `updater` (dashboard menampilkan "Updater belum dikonfigurasi"); gunakan `docker-update.sh` di atas.

## 6. Rollback / pemulihan

- **Otomatis:** `docker-update.sh` dan `docker-update-license-server.sh` mengembalikan image, DB, dan volume secara otomatis bila migrasi atau health check gagal.
- **Manual MDM (image lama):** jalankan lagi `docker-update.sh` memakai digest lama (`docker inspect --format '{{.Config.Image}}' ...`) atau restore penuh:
  ```bash
  bash restore.sh backups/cendoryx-docker-<ts>.tar.gz --passphrase-file /root/cdx-passphrase
  ```
- **Manual License Server:**
  ```bash
  bash restore-license-server.sh backups/cendoryx-license-docker-<ts>.tar.gz --passphrase-file /root/cdx-passphrase
  ```
- Setelah restore penuh MDM bila volume peta hilang, pasang ulang paket peta (`30-Peta-Indonesia/52-Peta-Docker.md`).

## 7. Masalah umum

| Gejala | Penyebab | Solusi |
|---|---|---|
| `env file permissions (644) are too open` | `.env` terlalu terbuka | `chmod 600 .env` |
| `image must be pinned by immutable ... digest` | memakai tag bukan `@sha256:...` | pakai digest `@sha256:<64 hex>` |
| `migrate exited non-zero` | migrasi gagal -> rollback | baca log `migrate`; laporkan ke vendor |
| Peta `invalid` karena ruang disk | volume data < 2,4 GB bebas | kosongkan disk host lalu restart `api` |
| Lisensi ditolak setelah update | volume License Server sempat dihapus (`down -v`) | pulihkan Paket Pemulihan `k1` (`53e39545...`) |
