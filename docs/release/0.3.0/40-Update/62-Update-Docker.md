# Update Docker Compose dari 0.2.9 ke Cendoryx 0.3.0

- **Apakah saya perlu dokumen ini?** Ya, jika License Server (`compose.license-server.yml`) dan/atau server MDM (`compose.prod.yml`) Anda saat ini berjalan di Docker Compose versi **0.2.9** dan Anda ingin menaikkan ke **0.3.0**. Untuk instalasi baru dari nol, gunakan `../10-Instalasi-MDM/Docker/30-Instalasi-MDM-Docker.md` dan `../20-License-Server/Docker/42-Instalasi-License-Server-Docker.md`.
- **Cadangan wajib:** (1) Simpan **Paket Pemulihan Terenkripsi** License Server secara *offline*, (2) jalankan `backup-license-server.sh` dan `backup.sh`, serta (3) salin berkas cadangan beserta `.env` dan `.env.license-server` ke penyimpanan terpisah di luar server.
- **Berapa layanan yang berhenti:** Pada License Server, layanan `central` berhenti sebentar saat pertukaran kontainer (`postgres` tetap jalan). Pada MDM, layanan `api` dan `web` berhenti sebentar saat migrasi dan pertukaran kontainer (`postgres` tetap jalan).
- **Titik di mana masih bisa mundur:** Bila migrasi atau pemeriksaan kesehatan gagal saat skrip dijalankan, skrip update mengembalikan image, database, dan volume lama secara otomatis. Setelah MDM 0.3.0 aktif dan melakukan *check-in* ke License Server 0.3.0 (konversi lisensi v2 ke v3), kembali bersih ke 0.2.9 memerlukan *restore* cadangan pra-update di **kedua sisi** (License Server dan MDM).

> **Prasyarat wajib:** perbarui **License Server ke 0.3.0 lebih dulu** dan baca [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md). *Check-in* pertama MDM 0.3.0 mengonversi lisensi v2 ke v3 dan **menghanguskan sisa masa tenggang v2**.

Catatan status uji: pemasangan baru *offline* 0.3.0 tanpa jaringan sudah diuji pada `docker:29-dind` dan `docker:28-dind` dengan `containerd-snapshotter` aktif; namun pembaruan **0.2.9 ke 0.3.0** pada server nyata belum diuji otomatis.

## 1. Prasyarat

- Docker Engine + plugin `docker compose` v2, `bash`, `curl`, `tar`, dan `awk`.
- **Containerd image store aktif** (bawaan Docker 29+) agar *digest* `repo@sha256:...` terbaca langsung dari arsip lokal tanpa *registry*. Periksa dengan satu baris:

```bash
docker info --format '{{.DriverStatus}}'
```

  Keluaran harus memuat `io.containerd.snapshotter.v1`. Jika tidak (Docker klasik `overlay2`), `docker load` tidak menyimpan *digest* sehingga pembaruan tanpa *registry* akan gagal. Untuk server baru yang kosong, tambahkan `{"features":{"containerd-snapshotter":true}}` di `/etc/docker/daemon.json` lalu mulai ulang Docker. **Peringatan:** jangan mengubah pengaturan ini di server yang sudah menjalankan kontainer lain karena image dan kontainer lama akan menjadi tidak terlihat.
- Berkas `.env` dan `.env.license-server` berizin `0600` (bukan symlink).
- Skrip pembaruan hanya menerima referensi *digest* tetap (`repo@sha256:<64 hex>`).
- Ruang disk cukup untuk dump database + snapshot volume di folder `backups/`, ditambah **minimal 2,4 GB ruang kosong** di drive volume `CENDORYX_DATA_DIR` untuk `maps-cache`.
- **Jangan pernah memakai `docker compose down -v`** karena menghapus volume akan menghapus kunci otoritas `k1` dan seluruh data.

## 2. Cek kondisi awal (0.2.9)

License Server:

```bash
cd /opt/cendoryx-license/deploy
docker compose --env-file .env.license-server -f compose.license-server.yml ps
curl -fsS http://127.0.0.1:18800/readyz
curl -fsS http://127.0.0.1:18800/v1/version
docker compose --env-file .env.license-server -f compose.license-server.yml logs central | grep listening | tail -n 1
```

MDM:

```bash
cd /opt/cendoryx/deploy
docker compose --env-file .env -f compose.prod.yml ps
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version
grep -E 'CENDORYX_(API|WEB|MIGRATE)_IMAGE' .env
```

## 3. Cocokkan SHA-256 arsip image 0.3.0

Berkas `01-INSTALLER/SHA256SUMS.txt` menyimpan jalur relatif dari folder **`01-INSTALLER/`**. Dari folder `01-INSTALLER/`:

```bash
cd /path/ke/Cendoryx-Deployment-0.3.0/01-INSTALLER
sha256sum -c SHA256SUMS.txt 2>/dev/null | grep -E 'Docker/.*tar\.gz'
```

Atau periksa tanda tangan manifest `r1` penuh di `50-Manifest/` (`../80-Verifikasi/71-Memverifikasi-Paket.md`).

## 4. Cadangan wajib sebelum mulai

1. Pastikan **Paket Pemulihan Terenkripsi** License Server sudah tersimpan *offline*.
2. Siapkan berkas frasa sandi (minimal 12 karakter) dengan izin ketat `0600` (perintah ini aman diulang dan **tidak** menimpa berkas yang sudah ada):

```bash
sudo bash -c 'f=/root/cdx-passphrase; if [ -e "$f" ]; then echo "BERKAS SUDAH ADA: $f — tidak ditimpa"; else umask 077; read -r -s -p "Frasa sandi backup (min 12 karakter): " p; echo; [ "${#p}" -ge 12 ] || { echo "Minimal 12 karakter"; exit 1; }; printf "%s\n" "$p" > "$f"; chmod 600 "$f"; fi'
```

3. Buat cadangan terenkripsi kedua stack lalu salin ke penyimpanan di luar server (pakai `sudo` karena skrip membaca `/root/cdx-passphrase`; arsip hasil cadangan dimiliki `root` dengan izin `0600`, jadi gunakan `sudo` juga saat menyalinnya ke luar server):

```bash
# License Server
cd /opt/cendoryx-license/deploy
mkdir -p backups
sudo bash backup-license-server.sh --passphrase-file /root/cdx-passphrase

# MDM (volume peta cendoryx_maps tidak ikut backup)
cd /opt/cendoryx/deploy
mkdir -p backups
sudo bash backup.sh --passphrase-file /root/cdx-passphrase
```

*(Menjalankan `mkdir -p backups` tanpa `sudo` terlebih dahulu memastikan folder `backups/` dimiliki akun Anda sehingga `docker-update*.sh` tanpa `sudo` tetap dapat menulis di sana; berkas arsip di dalamnya tetap milik `root` izin `0600`.)*

Catat nama persis kedua berkas cadangan pra-update di atas (jangan nanti memilih berkas "terbaru"). Salin folder `backups/` beserta salinan `.env` dan `.env.license-server` (berisi `CENDORYX_MASTER_KEY`) ke tempat aman di luar server dengan `sudo`.

## 5. Langkah pembaruan berurutan

### 5a. Langkah 1 — License Server terlebih dahulu

Salin arsip `cendoryx-docker-license-server-0.3.0-linux-amd64.tar.gz`, `cendoryx-docker-migrate-central-0.3.0-linux-amd64.tar.gz` (serta `postgres-16-linux-amd64.tar.gz` bila diperlukan) ke `/opt/cendoryx-license/deploy/`, lalu muat dan ambil *digest*:

```bash
cd /opt/cendoryx-license/deploy
docker load -i postgres-16-linux-amd64.tar.gz
docker load -i cendoryx-docker-license-server-0.3.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-migrate-central-0.3.0-linux-amd64.tar.gz
LS_IMG=$(docker image inspect cendoryx-license-server:0.3.0-amd64 --format '{{index .RepoDigests 0}}')
LS_MIG=$(docker image inspect cendoryx-migrate-central:0.3.0-amd64 --format '{{index .RepoDigests 0}}')
echo "LS_IMG=$LS_IMG"
echo "LS_MIG=$LS_MIG"
```

Pastikan kedua baris tercetak dengan format `@sha256:<64-karakter>`. Jalankan pembaruan dengan opsi `--skip-pull` agar Docker memakai image lokal tanpa mengunduh dari internet:

```bash
bash docker-update-license-server.sh \
  --image "$LS_IMG" \
  --migrate-image "$LS_MIG" \
  --env-file .env.license-server \
  --skip-pull
```

*(Jika Anda memakai *registry* lokal atau pribadi, ganti nilai `$LS_IMG`/`$LS_MIG` dengan referensi `@sha256:...` dari *registry* dan hapus `--skip-pull`.)*

Skrip akan menjalankan migrasi `0015_license_packages.sql` secara otomatis tanpa menyentuh kunci otoritas `k1`.

Verifikasi License Server 0.3.0:

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml ps
curl -fsS http://127.0.0.1:18800/readyz
docker compose --env-file .env.license-server -f compose.license-server.yml logs central | grep listening | tail -n 1
```

Pastikan log menampilkan `version=0.3.0` dan `active_key_id=k1`. Masuk ke UI License Server → menu **Keamanan**, lalu pastikan sidik jari kunci diawali `53e39545...`.

### 5b. Langkah 2 — Perbarui MDM (hanya setelah License Server sehat)

Salin arsip `cendoryx-docker-api-0.3.0-linux-amd64.tar.gz`, `cendoryx-docker-web-0.3.0-linux-amd64.tar.gz`, dan `cendoryx-docker-migrate-0.3.0-linux-amd64.tar.gz` ke `/opt/cendoryx/deploy/`, muat, lalu ambil *digest*:

```bash
cd /opt/cendoryx/deploy
docker load -i cendoryx-docker-api-0.3.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-web-0.3.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-migrate-0.3.0-linux-amd64.tar.gz
API_IMG=$(docker image inspect cendoryx-api:0.3.0-amd64 --format '{{index .RepoDigests 0}}')
WEB_IMG=$(docker image inspect cendoryx-web:0.3.0-amd64 --format '{{index .RepoDigests 0}}')
MIG_IMG=$(docker image inspect cendoryx-migrate:0.3.0-amd64 --format '{{index .RepoDigests 0}}')
echo "API_IMG=$API_IMG"
echo "WEB_IMG=$WEB_IMG"
echo "MIG_IMG=$MIG_IMG"
```

Jalankan pembaruan dengan `--skip-pull`:

```bash
bash docker-update.sh \
  --api-image "$API_IMG" \
  --web-image "$WEB_IMG" \
  --migrate-image "$MIG_IMG" \
  --env-file .env \
  --skip-pull
```

`docker-update.sh` otomatis mengambil snapshot image lama, membuat dump database dan snapshot volume, memperbarui `.env`, menjalankan migrasi (`0067` dan `0068`), menyalakan `api` dan `web`, lalu memeriksa `/readyz` serta `/nginx-health`. Bila ada tahap yang gagal, skrip mengembalikan keadaan lama secara otomatis.

Verifikasi MDM 0.3.0:

```bash
docker compose --env-file .env -f compose.prod.yml ps
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8902/nginx-health
curl -fsS http://127.0.0.1:8080/v1/version
docker compose --env-file .env -f compose.prod.yml logs --tail 50 api
```

Pastikan `/v1/version` mengembalikan `{"version":"0.3.0"}` dan `/nginx-health` mengembalikan `ok`.

### 5c. Langkah 3 — Verifikasi lisensi

Setelah *check-in* pertama, pastikan `GET /v1/license` menampilkan `format_version: 3` dan `set_sequence >= 1` dengan jumlah seat serta edisi yang sesuai. Bila `state` berubah menjadi `expired` disertai pemberitahuan konversi, perpanjang paket `base` di License Server lalu klik **Periksa sekarang** di dashboard MDM (**Pengaturan → Lisensi**).

### 5d. Langkah 4 — Peta Indonesia

Volume `cendoryx_maps` tidak disentuh oleh `docker-update.sh`, sehingga peta tidak perlu dipasang ulang. Saat `api` menyala, MDM memverifikasi peta di latar belakang dan menulis *cache* ke `maps-cache` di volume `CENDORYX_DATA_DIR` (membutuhkan ruang kosong minimal **2,4 GB**, batas waktu 30 menit).

Pantau progres lewat dashboard atau perintah berikut:

```bash
docker compose --env-file .env -f compose.prod.yml logs --tail 200 api | grep "map package verification"
```

### 5e. Catatan updater web

Berkas `compose.prod.yml` standar tidak menyertakan layanan `updater` (dashboard menampilkan **Updater belum dikonfigurasi**); gunakan `docker-update.sh` di atas.

## 6. Rollback dan batas kembali 0.3.0 ke 0.2.9

- **Otomatis:** `docker-update.sh` dan `docker-update-license-server.sh` mengembalikan image, database, dan volume bila migrasi atau pemeriksaan kesehatan gagal.
- **Manual kembali ke 0.2.9:** migrasi database `0.3.0` bersifat menambah saja (*expand-only*), dan *check-in* pertama MDM 0.3.0 sudah mengubah status lisensi ke v3 di License Server. **Catat nama persis berkas cadangan pra-update (sebelum naik ke 0.3.0) terlebih dahulu** — jangan memilih berkas "terbaru". Untuk kembali bersih ke 0.2.9: **pasang/aktifkan kembali *image* 0.2.9 terlebih dahulu (tanpa `docker compose down -v` atau menghapus volume), lalu lakukan *restore* memakai cadangan pra-update tersebut di kedua sisi**:

```bash
# 1. License Server: kembalikan digest image 0.2.9 di .env.license-server (atau lewat docker load 0.2.9),
#    lalu jalankan restore memakai nama persis cadangan SEBELUM update ke 0.3.0
cd /opt/cendoryx-license/deploy \
  && sudo bash restore-license-server.sh backups/cendoryx-license-docker-<ts-pra-030>.tar.gz --passphrase-file /root/cdx-passphrase \
  && sudo chown "$USER" .env.license-server

# 2. MDM: kembalikan digest image 0.2.9 di .env (atau lewat docker load 0.2.9),
#    lalu jalankan restore memakai nama persis cadangan SEBELUM update ke 0.3.0
cd /opt/cendoryx/deploy \
  && sudo bash restore.sh backups/cendoryx-docker-<ts-pra-030>.tar.gz --passphrase-file /root/cdx-passphrase \
  && sudo chown "$USER" .env
```

*(Perintah `sudo chown "$USER"` mengembalikan kepemilikan berkas `.env` / `.env.license-server` agar `docker compose` tanpa `sudo` tetap dapat membacanya; izin berkas tetap ketat `0600`.)*

Langkah *rollback* 0.3.0 ke 0.2.9 ini **belum diuji di mesin nyata**. Lihat juga `../00-Panduan/91-Rollback-dan-Pemulihan.md` dan [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md). Bila volume peta sempat hilang setelah *restore*, pasang ulang peta (`../30-Peta-Indonesia/52-Peta-Docker.md`).

## 7. Masalah umum

| Gejala | Penyebab | Tindakan |
|---|---|---|
| `env file permissions (644) are too open` | Izin `.env` terlalu terbuka | Jalankan `chmod 600 .env` |
| `image must be pinned by immutable ... digest` | Memakai tag, bukan `@sha256:...` | Ambil nilai dari `docker image inspect ... RepoDigests` |
| `No such image: ...@sha256:...` | Docker masih memakai penyimpanan klasik (`overlay2`) | Periksa `docker info --format '{{.DriverStatus}}'`; gunakan Docker dengan *containerd image store* |
| `migrate exited non-zero` | Migrasi gagal (skrip melakukan rollback) | Periksa log `migrate` dan laporkan ke vendor |
| Peta `invalid` | Ruang disk volume data kurang dari 2,4 GB | Kosongkan ruang disk host lalu restart `api` |
| Lisensi ditolak setelah update | Volume License Server sempat terhapus (`down -v`) | Pulihkan Paket Pemulihan `k1` (`53e39545...`) |
