# Instalasi License Server dengan Docker

Panduan ini **khusus untuk vendor atau operator penerbit lisensi** yang menjalankan License Server di dalam kontainer Docker (wadah aplikasi siap pakai yang terisolasi dari program lain di server). Konfigurasi ini memakai berkas `compose.license-server.yml` yang terpisah dari server MDM.

Langkah di bawah diturunkan dari skrip dan berkas konfigurasi Docker, dan belum diuji langsung di server Docker nyata untuk rilis 0.3.0.

Peringatan wajib tentang kunci License Server: saat pertama kali menyala di database kosong, License Server membuat kunci otoritas acak. Padahal MDM hanya mempercayai kunci yang tertanam saat program dibuat (sidik jari paket ini `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`). Segera setelah setup selesai, ekspor **Paket Pemulihan Terenkripsi** dan simpan secara *offline* (terpisah dari frasa sandinya); **kehilangan Paket Pemulihan berarti semua MDM harus dibangun ulang**. Untuk server cadangan atau pengganti, pilih **Opsi B: Pulihkan dari Paket Pemulihan Lama (DR)** sebelum setup selesai. **Jangan menghapus bersih (*wipe* atau `down -v`) License Server produksi** karena kunci baru membuat semua MDM tidak cocok. Baca rinciannya di `../../00-Panduan/Memahami-Kunci.md`.

## 1. Prasyarat

- Server Linux yang sudah terpasang Docker dan plugin `docker compose` v2.
- Dua berkas arsip image dari folder `01-INSTALLER/License-Server/Docker/` di paket rilis ini:
  - `cendoryx-docker-license-server-0.3.0-linux-amd64.tar.gz`
  - `cendoryx-docker-migrate-central-0.3.0-linux-amd64.tar.gz`
- Berkas konfigurasi `compose.license-server.yml`, `.env.license-server.example`, dan skrip `backup-license-server.sh`, `docker-update-license-server.sh`, serta `restore-license-server.sh` dari tim/operator deployment (berkas-berkas tersebut tidak ikut di dalam folder `01-INSTALLER/License-Server/Docker/`).
- Akses internet ke Docker Hub saat pertama kali menyalakan stack untuk mengunduh image database `postgres:16` (atau muat image `postgres:16@sha256:1beaa3084eee2676f20a9cd9928f0bf2c5bf674f8e49f81017912183d377c61c` secara manual bila server offline, karena image ini tidak disertakan di arsip rilis).
- Port `18800` kosong untuk antarmuka web License Server.
- Jika Anda tidak mengelola *reverse proxy*, DNS, atau sertifikat HTTPS, minta tim jaringan meneruskan alamat HTTPS menuju port `18800` server Docker ini.

## 2. Memuat image dari arsip paket rilis dan menyiapkan `.env.license-server`

1. Masuk ke server Linux melalui SSH (misalnya `ssh user@alamat-server`; ganti `user` dan `alamat-server` dengan akun serta IP server Anda).
2. Salin kedua arsip `.tar.gz` dari `01-INSTALLER/License-Server/Docker/` ke server (misalnya memakai WinSCP atau `scp`), pindah ke folder tempat Anda menyimpan kedua arsip itu, lalu muat ke Docker:

```bash
docker load -i cendoryx-docker-license-server-0.3.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-migrate-central-0.3.0-linux-amd64.tar.gz
```

Keluaran yang benar menampilkan baris `Loaded image: cendoryx-license-server:0.3.0-amd64` dan `Loaded image: cendoryx-migrate-central:0.3.0-amd64`.

3. Ambil nilai *digest* tetap (`repo@sha256:...`) yang dibutuhkan berkas `compose.license-server.yml` dan skrip pembaruan:

```bash
docker image inspect cendoryx-license-server:0.3.0-amd64 --format '{{range .RepoDigests}}{{println .}}{{end}}'
docker image inspect cendoryx-migrate-central:0.3.0-amd64 --format '{{range .RepoDigests}}{{println .}}{{end}}'
```

Keluaran yang benar berupa satu baris masing-masing berformat `cendoryx-license-server@sha256:<64-huruf-dan-angka>` dan `cendoryx-migrate-central@sha256:<64-huruf-dan-angka>` (teruji pada Docker 29.8.0 dengan *containerd image store*, tanpa perlu *registry* luar). Jika perintah tidak mencetak baris apa pun, artinya mesin Docker Anda belum menyimpan *RepoDigests* dari arsip lokal; Anda perlu memakai Docker yang lebih baru atau mendorong image ke *registry* internal dan memakai referensi `repo@sha256:...` dari *registry* tersebut.

4. Pindah ke folder deployment Docker (tempat `compose.license-server.yml` dan `.env.license-server.example` disimpan), lalu salin contoh pengaturan:

```bash
cd /opt/cendoryx-license/deploy
cp .env.license-server.example .env.license-server
chmod 600 .env.license-server
```

Ganti `/opt/cendoryx-license/deploy` bila Anda menaruh berkas deployment di folder lain. Perintah `chmod 600` mengunci izin berkas agar hanya pemiliknya yang bisa membaca kata sandi di dalamnya.
5. Buka `.env.license-server` dengan penyunting teks (misalnya `nano .env.license-server`), lalu isi:
   - `CENDORYX_CENTRAL_IMAGE` dengan baris `cendoryx-license-server@sha256:...` dari langkah 3.
   - `CENDORYX_CENTRAL_MIGRATE_IMAGE` dengan baris `cendoryx-migrate-central@sha256:...` dari langkah 3.
   - `CENDORYX_CENTRAL_MIGRATOR_DB_PASSWORD` dan `CENDORYX_CENTRAL_APP_DB_PASSWORD` (dua kata sandi berbeda, dapat dibuat dengan `openssl rand -hex 32`).
   - `CENDORYX_CENTRAL_MASTER_KEY` (dapat dibuat dengan `openssl rand -base64 32`).
   - `CENDORYX_CENTRAL_ALLOWED_ORIGINS` dan `CENDORYX_CENTRAL_PUBLIC_URL` dengan URL HTTPS License Server Anda.
   Simpan dan tutup berkas.

## 3. Menjalankan kontainer License Server

Dari dalam folder yang sama (`/opt/cendoryx-license/deploy`), jalankan:

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml up -d
curl -fsS http://127.0.0.1:18800/readyz
```

Perintah pertama mengunduh dan menyalakan kontainer di latar belakang (`-d`). Perintah kedua memeriksa apakah layanan sudah siap; jika berhasil, perintah selesai tanpa pesan kesalahan (bila baru menyala dan masih muncul galat koneksi, tunggu sekitar 15 detik lalu ulangi perintah `curl`).

## 4. Membaca kode setup awal

Kode setup adalah kode sekali pakai untuk membuka wizard awal. Jalankan dari folder yang sama:

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml exec central cat /var/lib/cendoryx-license-server/setup-code.txt
```

Catatan: `/var/lib/cendoryx-license-server` adalah nilai `CENDORYX_CENTRAL_DATA_DIR` di dalam `compose.license-server.yml`. Salin kode yang tampil di layar.

## 5. Menjalankan wizard pertama, 2FA, dan Paket Pemulihan

Buka antarmuka web License Server melalui alamat HTTPS di balik *reverse proxy*, lalu ikuti `../2FA-License-Server.md`:
1. Buat akun pemilik (*owner*) dan aktifkan 2FA dengan memindai kode QR (opsi melewati 2FA tersedia, tetapi seluruh operasi sensitif tetap terkunci sampai 2FA diaktifkan).
2. Pada tahap kunci otoritas: untuk **server baru**, pilih **Opsi A: Unduh Paket Pemulihan Baru** dan simpan berkasnya secara *offline*; untuk **server pengganti atau DR**, pilih **Opsi B: Pulihkan dari Paket Pemulihan Lama (DR)** sebelum wizard selesai.
3. Peringatan: **jangan pernah menjalankan `docker compose down -v` atau menghapus volume database License Server produksi**, karena database kosong akan membuat kunci baru sehingga semua MDM tidak cocok lagi.

## 6. Memastikan pemasangan berhasil

Dari dalam folder Docker yang sama, jalankan:

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml ps
curl -fsS http://127.0.0.1:18800/v1/version
docker compose --env-file .env.license-server -f compose.license-server.yml logs --tail 50 central
```

Arti hasil yang benar:
- Perintah `ps` menampilkan kontainer berstatus `running` atau `healthy` (bukan `Restarting` atau `Exited`).
- Perintah `curl` menampilkan versi `0.3.0`.
- Perintah `logs` menampilkan 50 baris catatan terbaru tanpa pesan `error` atau `fatal` berulang di akhir.

## 7. Cadangan (backup), pembaruan, dan pemulihan

Ganti `<ref>` dengan *digest* image tujuan, `<ts>` dengan stempel waktu berkas cadangan, dan sesuaikan jalur `/root/cdx-passphrase` dengan lokasi berkas frasa sandi Anda:

```bash
bash backup-license-server.sh --passphrase-file /root/cdx-passphrase
bash docker-update-license-server.sh --image <ref> --migrate-image <ref> --env-file .env.license-server --skip-pull
bash restore-license-server.sh backups/cendoryx-license-docker-<ts>.tar.gz --passphrase-file /root/cdx-passphrase
```

Opsi `--skip-pull` dipakai bila image sudah dimuat dari arsip lokal lewat `docker load -i` (hapus opsi itu bila menarik dari *registry*). Skrip pembaruan otomatis mengembalikan versi sebelumnya (*rollback*) jika pemeriksaan kesehatan layanan gagal setelah pembaruan.

## 8. Jika mengalami kegagalan

| Gejala | Tindakan |
|---|---|
| Muncul `set CENDORYX_CENTRAL_IMAGE ... in deploy/.env.license-server` | Isi variabel wajib yang disebutkan pada pesan galat di dalam berkas `.env.license-server`. |
| Pesan berkas `.env` terlalu terbuka | Jalankan `chmod 600 .env.license-server` dari folder deployment Docker. |
| Halaman web kosong atau kode `502` | Jalankan perintah `logs` untuk layanan `central`, dan minta tim jaringan memastikan *reverse proxy* diarahkan ke port `18800`. |
| Akses 2FA hilang | Minta operator atau pemilik lain mereset 2FA dari menu **Keamanan** (Operator), atau pulihkan memakai Paket Pemulihan. |
| Kunci otoritas tidak cocok dengan MDM | Pulihkan Paket Pemulihan yang benar lewat **Opsi B: Pulihkan dari Paket Pemulihan Lama (DR)** sebelum wizard setup selesai. Jangan menjalankan `down -v` atau menghapus bersih server produksi. |
