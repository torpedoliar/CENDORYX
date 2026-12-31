# Update Docker Compose ke Cendoryx 0.6.0 (dari 0.5.0, 0.4.0, 0.3.0, atau 0.2.9)

> **PENTING:** HP di grup **tanpa kebijakan** bebas dari aturan lama begitu server MDM diperbarui. Periksa grup sebelum update (`../00-Panduan/95-Mengelola-HP-Sehari-hari.md`).

- **Apakah saya perlu dokumen ini?** Ya, jika License Server (`compose.license-server.yml`) dan/atau MDM (`compose.prod.yml`) Anda berjalan di Docker Compose versi **0.5.0**, **0.4.0**, **0.3.0**, atau **0.2.9**. Mulai 0.6.0, dashboard Docker hanya menampilkan informasi versi baru dan kontak penyedia layanan (**Pembaruan server ini**); tidak ada pembaruan lewat dashboard. Untuk instalasi baru, gunakan `../10-Instalasi-MDM/Docker/30-Instalasi-MDM-Docker.md` dan `../20-License-Server/Docker/42-Instalasi-License-Server-Docker.md`.
- **Cadangan wajib:** (1) Simpan **Paket Pemulihan Terenkripsi** License Server di luar server, (2) jalankan `backup-license-server.sh` dan `backup.sh`, (3) salin berkas cadangan beserta `.env` dan `.env.license-server` ke luar server.
- **Berapa layanan yang berhenti:** Pada License Server, layanan `central` berhenti sebentar (`postgres` tetap jalan). Pada MDM, `api` dan `web` berhenti sebentar (`postgres` tetap jalan).
- **Titik di mana masih bisa mundur:** Bila pemeriksaan kesehatan gagal, skrip update mengembalikan keadaan lama sendiri. Sesudah berhasil, lihat bagian 6.

> **Perbarui License Server 0.6.0 dulu, baru MDM.** Dari 0.2.9, baca [Migrasi-Lisensi-0.6.0.md](Migrasi-Lisensi-0.6.0.md) dulu: sisa masa tenggang lisensi lama hangus saat konversi.

Catatan status uji 0.6.0: **pembaruan paket Docker 0.6.0 belum diuji** (image `amd64` 0.6.0 sudah dibangun dan terverifikasi manifest `r1`). Server produksi fisik, `arm64`, dan lisensi resmi juga belum diuji.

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

## 2. Cek kondisi awal (versi lama)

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
cd /opt/cendoryx
docker compose --env-file .env -f compose.prod.yml ps
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version
grep -E 'CENDORYX_(API|WEB|MIGRATE)_IMAGE' .env
```

## 3. Cocokkan SHA-256 arsip image 0.6.0

Berkas `01-INSTALLER/SHA256SUMS.txt` menyimpan jalur relatif dari folder **`01-INSTALLER/`**. Dari folder `01-INSTALLER/`:

```bash
cd /path/ke/Cendoryx-Deployment-0.6.0/01-INSTALLER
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
cd /opt/cendoryx
mkdir -p backups
sudo bash backup.sh --passphrase-file /root/cdx-passphrase
```

*(Menjalankan `mkdir -p backups` tanpa `sudo` terlebih dahulu memastikan folder `backups/` dimiliki akun Anda sehingga `docker-update*.sh` tanpa `sudo` tetap dapat menulis di sana; berkas arsip di dalamnya tetap milik `root` izin `0600`.)*

Catat nama persis kedua berkas cadangan pra-update di atas (jangan nanti memilih berkas "terbaru"). Salin folder `backups/` beserta salinan `.env` dan `.env.license-server` (berisi `CENDORYX_MASTER_KEY`) ke tempat aman di luar server dengan `sudo`.

## 5. Langkah pembaruan berurutan

### 5a. Langkah 1 — License Server terlebih dahulu

Salin arsip `cendoryx-docker-license-server-0.6.0-linux-amd64.tar.gz`, `cendoryx-docker-migrate-central-0.6.0-linux-amd64.tar.gz` (serta `postgres-16-linux-amd64.tar.gz` bila diperlukan) ke `/opt/cendoryx-license/deploy/`, lalu muat dan ambil *digest*:

```bash
cd /opt/cendoryx-license/deploy
docker load -i postgres-16-linux-amd64.tar.gz
docker load -i cendoryx-docker-license-server-0.6.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-migrate-central-0.6.0-linux-amd64.tar.gz
LS_IMG=$(docker image inspect cendoryx-license-server:0.6.0-amd64 --format '{{index .RepoDigests 0}}')
LS_MIG=$(docker image inspect cendoryx-migrate-central:0.6.0-amd64 --format '{{index .RepoDigests 0}}')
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

Skrip menjalankan langkah database otomatis tanpa menyentuh kunci otoritas `k1`. Sejak 0.5.0: License Server `0017`, MDM `0073` (dari 0.4.0 ikut `0016` dan `0070`–`0072`; dari 0.3.0 ditambah MDM `0069`).

Verifikasi License Server 0.6.0:

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml ps
curl -fsS http://127.0.0.1:18800/readyz
docker compose --env-file .env.license-server -f compose.license-server.yml logs central | grep listening | tail -n 1
```

Pastikan log menampilkan `version=0.6.0` dan `active_key_id=k1`. Masuk ke License Server, buka **Pengaturan**, **Keamanan**, dan pastikan sidik jari diawali `53e39545...`. Isi **Kontak bantuan: nama** dan **Kontak bantuan: telepon** di formulir pelanggan agar tampil di layar pembaruan MDM. Lalu di **Pengaturan**, **Server & pemberitahuan**, pastikan **URL Publik Server Lisensi** diawali `https://`, agar **Kode Koneksi** bisa dibuat.

### 5b. Langkah 2 — Perbarui MDM (hanya setelah License Server sehat)

Salin arsip `cendoryx-docker-api-0.6.0-linux-amd64.tar.gz`, `cendoryx-docker-web-0.6.0-linux-amd64.tar.gz`, dan `cendoryx-docker-migrate-0.6.0-linux-amd64.tar.gz` ke `/opt/cendoryx/`, muat, lalu ambil *digest*:

```bash
cd /opt/cendoryx
docker load -i cendoryx-docker-api-0.6.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-web-0.6.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-migrate-0.6.0-linux-amd64.tar.gz
API_IMG=$(docker image inspect cendoryx-api:0.6.0-amd64 --format '{{index .RepoDigests 0}}')
WEB_IMG=$(docker image inspect cendoryx-web:0.6.0-amd64 --format '{{index .RepoDigests 0}}')
MIG_IMG=$(docker image inspect cendoryx-migrate:0.6.0-amd64 --format '{{index .RepoDigests 0}}')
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

`docker-update.sh` otomatis mengambil snapshot image lama, membuat dump database dan snapshot volume, memperbarui `.env`, menjalankan langkah database (sejak 0.5.0: MDM `0073`; dari 0.4.0 ikut `0070`–`0072`; dari 0.3.0 ditambah `0069`), menyalakan `api` dan `web`, lalu memeriksa `/readyz` serta `/nginx-health`. Bila ada tahap yang gagal, skrip mengembalikan keadaan lama secara otomatis.

Verifikasi MDM 0.6.0:

```bash
docker compose --env-file .env -f compose.prod.yml ps
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8902/nginx-health
curl -fsS http://127.0.0.1:8080/v1/version
docker compose --env-file .env -f compose.prod.yml logs --tail 50 api
```

Pastikan `/v1/version` mengembalikan `{"version":"0.6.0"}` dan `/nginx-health` mengembalikan `ok`.

### 5c. Langkah 3 — Verifikasi lisensi

Di dashboard MDM, buka **Pengaturan**, lalu **Lisensi**, dan klik **Periksa sekarang**. Jatah dan edisi harus sama seperti sebelumnya, dan tabel **Paket terpasang** muncul (tanda lisensi sudah memakai format paket yang baru). Bila status menjadi **Kedaluwarsa** disertai pemberitahuan konversi (hanya dari 0.2.9), perpanjang paket **Utama** di License Server, lalu klik **Periksa sekarang** lagi.

### 5d. Langkah 4 — Peta Indonesia

Volume `cendoryx_maps` tidak disentuh oleh `docker-update.sh`, sehingga peta tidak perlu dipasang ulang. Saat `api` menyala, MDM memverifikasi peta di latar belakang dan menulis *cache* ke `maps-cache` di volume `CENDORYX_DATA_DIR` (membutuhkan ruang kosong minimal **2,4 GB**, batas waktu 30 menit).

Pantau progres lewat dashboard atau perintah berikut:

```bash
docker compose --env-file .env -f compose.prod.yml logs --tail 200 api | grep "map package verification"
```

### 5e. Catatan updater web

Berkas `compose.prod.yml` standar tidak menyertakan layanan `updater`. Mulai 0.6.0, layar **Pembaruan** di dashboard Docker hanya menampilkan informasi versi terpasang, versi baru, daftar perubahan, dan kontak penyedia layanan (**Pembaruan server ini**). Pembaruan selalu dijalankan penyedia/admin host memakai `docker-update.sh`.

## 6. Rollback

**Pastikan versi asal Anda terlebih dahulu** (`0.4.0`, `0.3.0`, atau `0.2.9`) sebelum memilih digest image yang dikembalikan.

- **Otomatis:** `docker-update.sh` dan `docker-update-license-server.sh` mengembalikan image, database, dan volume bila pemeriksaan kesehatan gagal.
- **Manual:** kembalikan image versi asal **dulu**, baru pulihkan cadangan yang dibuat **sebelum** pembaruan (`backups/cendoryx-license-docker-<ts>.tar.gz` dan `backups/cendoryx-docker-<ts>.tar.gz`, sesuai `backup-license-server.sh` dan `backup.sh`). Pakai nama persis yang Anda catat; **jangan** memilih berkas "terbaru". Data yang masuk sesudah cadangan dibuat akan hilang. Jangan memakai `docker compose down -v`.

### Jalur utama: kembali ke 0.4.0 (asal 0.4.0)

1. Buka `.env.license-server` (`nano .env.license-server`) dan `.env` (`nano .env`), lalu kembalikan baris image ke digest versi **0.4.0** (tersimpan di salinan `.env` saat cadangan dibuat). Jika image 0.4.0 sudah tidak ada di server, muat lagi dengan `docker load` dari paket 0.4.0.
2. Jalankan pemulihan dari cadangan pra-upgrade:

```bash
# License Server: nama persis cadangan SEBELUM update ke 0.6.0
cd /opt/cendoryx-license/deploy \
  && sudo bash restore-license-server.sh backups/cendoryx-license-docker-<ts-pra-060>.tar.gz --passphrase-file /root/cdx-passphrase \
  && sudo chown "$USER" .env.license-server

# MDM: nama persis cadangan SEBELUM update ke 0.6.0
cd /opt/cendoryx \
  && sudo bash restore.sh backups/cendoryx-docker-<ts-pra-060>.tar.gz --passphrase-file /root/cdx-passphrase \
  && sudo chown "$USER" .env
```

### Kembali ke 0.3.0 atau 0.2.9

1. Kembalikan baris image di `.env.license-server` dan `.env` ke digest versi asal (**0.3.0** atau **0.2.9**). Bila image lama tidak ada di server, muat lagi dengan `docker load` dari paket versi asal.
2. Jalankan perintah pemulihan yang sama seperti di atas dengan nama persis cadangan sebelum update ke 0.6.0. Untuk asal **0.2.9**, **kedua sisi wajib dipulihkan** karena konversi lisensi v2 ke v3 terjadi di kedua sisi.

*(Perintah `sudo chown "$USER"` mengembalikan kepemilikan berkas `.env` / `.env.license-server` agar `docker compose` tanpa `sudo` tetap dapat membacanya; izin berkas tetap ketat `0600`.)*

Status uji rollback Docker: rollback paket Docker 0.6.0 **belum diuji**. Lihat juga `../00-Panduan/91-Rollback-dan-Pemulihan.md` dan [Migrasi-Lisensi-0.6.0.md](Migrasi-Lisensi-0.6.0.md). Bila peta hilang setelah pemulihan, pasang ulang (`../30-Peta-Indonesia/52-Peta-Docker.md`).

## 7. Masalah umum

| Gejala | Penyebab | Tindakan |
|---|---|---|
| `env file permissions (644) are too open` | Izin `.env` terlalu terbuka | Jalankan `chmod 600 .env` |
| `image must be pinned by immutable ... digest` | Memakai tag, bukan `@sha256:...` | Ambil nilai dari `docker image inspect ... RepoDigests` |
| `No such image: ...@sha256:...` | Docker masih memakai penyimpanan klasik (`overlay2`) | Periksa `docker info --format '{{.DriverStatus}}'`; gunakan Docker dengan *containerd image store* |
| `migrate exited non-zero` | Migrasi gagal (skrip melakukan rollback) | Periksa log `migrate` dan laporkan ke vendor |
| Peta `invalid` | Ruang disk volume data kurang dari 2,4 GB | Kosongkan ruang disk host lalu restart `api` |
| Lisensi ditolak setelah update | Volume License Server sempat terhapus (`down -v`) | Pulihkan Paket Pemulihan `k1` (`53e39545...`) |
