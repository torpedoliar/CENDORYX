# Instalasi License Server dengan Docker

Panduan ini **khusus untuk vendor atau operator penerbit lisensi** yang menjalankan License Server di dalam kontainer Docker (wadah aplikasi siap pakai yang terisolasi dari program lain di server). Konfigurasi ini memakai berkas `compose.license-server.yml` yang terpisah dari server MDM.

Status uji: pemasangan tanpa jaringan di Docker-in-Docker sudah diuji pada rilis 0.3.0 dengan `containerd image store` (berhasil) dan tanpa fitur itu (gagal pada `compose up --pull never`). Arsip image paket akhir 0.4.0 juga sudah dicoba dipasang baru di Docker dengan `containerd image store` dan berhasil.

<!-- MENUNGGU-UJI-AKHIR: catatan uji merujuk rakitan sebelum perbaikan simulasi -->

Peringatan wajib tentang kunci License Server: saat pertama kali menyala di database kosong, License Server membuat kunci otoritas acak. Padahal MDM hanya mempercayai kunci yang tertanam saat program dibuat (sidik jari paket ini `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`). Segera setelah setup selesai, ekspor **Paket Pemulihan Terenkripsi** dan simpan secara *offline* (terpisah dari frasa sandinya); **kehilangan Paket Pemulihan berarti semua MDM harus dibangun ulang**. Untuk server cadangan atau pengganti, pulihkan paket lama di wizard awal sebelum setup selesai. **Jangan menghapus bersih (*wipe* atau `down -v`) License Server produksi** karena kunci baru membuat semua MDM tidak cocok. Baca rinciannya di `../../00-Panduan/Memahami-Kunci.md`.

## 1. Prasyarat

- Server Linux dengan Docker dan plugin `docker compose` v2 yang memakai **containerd image store** (wajib agar *digest* `repo@sha256:...` dari `docker load` tetap terbaca tanpa *registry*; bawaan Docker 29+). Jalankan perintah cek satu baris berikut sebelum memulai:

```bash
docker info --format '{{.DriverStatus}}'
```

  - **Siap dipakai:** keluaran memuat `io.containerd.snapshotter.v1`.
  - **Tidak siap (penyimpanan klasik):** keluaran tidak memuat `io.containerd.snapshotter.v1` (misalnya hanya `Backing Filesystem extfs`).
  - **Cara mengaktifkan pada server baru (kosong):** buat atau ubah `/etc/docker/daemon.json` menjadi `{"features":{"containerd-snapshotter":true}}`, lalu mulai ulang layanan Docker (`systemctl restart docker`), dan ulangi perintah cek di atas. (Cara ini sudah diuji pada `docker:28-dind` dan langsung mengaktifkan `io.containerd.snapshotter.v1`.)
  - **Peringatan penting:** jangan mengaktifkan `containerd-snapshotter` di server yang **sudah menjalankan kontainer lain**, karena pergantian penyimpanan tersebut membuat image dan kontainer lama tidak terlihat lagi (gunakan server baru atau pindahkan ke Docker 29+ terpisah).
- Isi folder `01-INSTALLER/License-Server/Docker/` di paket rilis (setelah perakitan akhir):
  - `cendoryx-docker-license-server-0.4.0-linux-amd64.tar.gz`
  - `cendoryx-docker-migrate-central-0.4.0-linux-amd64.tar.gz`
  - `postgres-16-linux-amd64.tar.gz` (image PostgreSQL 16 `amd64`, ~152 MB terkompresi, *digest* sama persis dengan `compose.license-server.yml`)
  - `compose.license-server.yml`, `.env.license-server.example`, `backup-license-server.sh`, `restore-license-server.sh`, `docker-update-license-server.sh`, dan `lib/docker-common.sh`
- Port `18800` kosong untuk antarmuka web License Server.
- Jika Anda tidak mengelola *reverse proxy*, DNS, atau sertifikat HTTPS, minta tim jaringan meneruskan alamat HTTPS menuju port `18800` server Docker ini.

## 2. Memuat image dari arsip paket rilis dan menyiapkan `.env.license-server`

1. Masuk ke server Linux melalui SSH (misalnya `ssh user@alamat-server`; ganti `user` dan `alamat-server` dengan akun serta IP server Anda).
2. Salin seluruh isi folder `01-INSTALLER/License-Server/Docker/` ke server (misalnya ke `/opt/cendoryx-license/deploy`), pindah ke folder itu, lalu muat ketiga arsip image ke Docker:

```bash
cd /opt/cendoryx-license/deploy
docker load -i postgres-16-linux-amd64.tar.gz
docker load -i cendoryx-docker-license-server-0.4.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-migrate-central-0.4.0-linux-amd64.tar.gz
```

Keluaran yang benar menampilkan baris `Loaded image: postgres:16`, `Loaded image: cendoryx-license-server:0.4.0-amd64`, dan `Loaded image: cendoryx-migrate-central:0.4.0-amd64`. Arsip PostgreSQL menyertakan *index digest* `sha256:1beaa3084eee2676f20a9cd9928f0bf2c5bf674f8e49f81017912183d377c61c` agar cocok dengan `compose.license-server.yml` tanpa mengunduh dari internet.

3. Pastikan *digest* PostgreSQL terbaca dan ambil nilai *digest* tetap (`repo@sha256:...`) yang dibutuhkan berkas `compose.license-server.yml` serta skrip pembaruan:

```bash
docker image inspect postgres:16@sha256:1beaa3084eee2676f20a9cd9928f0bf2c5bf674f8e49f81017912183d377c61c --format '{{.Id}}'
docker image inspect cendoryx-license-server:0.4.0-amd64 --format '{{range .RepoDigests}}{{println .}}{{end}}'
docker image inspect cendoryx-migrate-central:0.4.0-amd64 --format '{{range .RepoDigests}}{{println .}}{{end}}'
```

Keluaran yang benar menampilkan ID image PostgreSQL serta satu baris masing-masing berformat `cendoryx-license-server@sha256:<64-huruf-dan-angka>` dan `cendoryx-migrate-central@sha256:<64-huruf-dan-angka>`. Pada Docker lama dengan penyimpanan klasik (*overlay2* tanpa *containerd image store*), `docker load` tidak menyimpan *RepoDigests* sehingga `compose up` gagal; referensi *digest* tidak dilonggarkan — gunakan server Docker dengan *containerd image store* (lihat Prasyarat) atau *registry* lokal.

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
docker compose --env-file .env.license-server -f compose.license-server.yml up -d --pull never
curl -fsS http://127.0.0.1:18800/readyz
```

Opsi `--pull never` memastikan Docker memakai image yang sudah dimuat dari paket rilis tanpa mencoba mengunduh dari internet. Perintah pertama menyalakan kontainer di latar belakang (`-d`). Perintah kedua memeriksa apakah layanan sudah siap; jika berhasil, perintah menampilkan `{"status":"ready"}` tanpa pesan kesalahan (bila baru menyala dan masih muncul galat koneksi, tunggu sekitar 15 detik lalu ulangi perintah `curl`).

## 4. Membaca kode setup awal

Kode setup adalah kode sekali pakai untuk membuka wizard awal. Jalankan dari folder yang sama:

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml exec central cat /var/lib/cendoryx-license-server/setup-code.txt
```

Catatan: `/var/lib/cendoryx-license-server` adalah nilai `CENDORYX_CENTRAL_DATA_DIR` di dalam `compose.license-server.yml`. Salin kode yang tampil di layar.

## 5. Setup awal di peramban

Buka antarmuka web License Server melalui alamat HTTPS di balik *reverse proxy*, lalu:

1. Buka alamat License Server. Halaman **Setup awal License Server** tampil. Isi **Kode setup (sekali pakai)**, lalu tekan **Periksa kode setup**.
2. **Langkah 1 Akun Pemilik:** isi **Email Pemilik**, **Nama Anda**, dan **Kata sandi** (minimal 12 karakter). Pindai kode QR dengan aplikasi pengaman, lalu isi **Kode 6 angka yang tampil sekarang** (lihat `../2FA-License-Server.md`). Isi **Alamat publik License Server** dengan alamat `https://`; tanpa itu **Kode Koneksi** tidak bisa dibuat. **Lanjutan** hanya untuk alamat komputer perantara.
3. **Langkah 2 Paket pemulihan (wajib):**
   - **Server baru:** buat frasa sandi (minimal 12 karakter), tekan **Unduh paket pemulihan**, simpan berkasnya di luar server dan frasa sandinya di tempat terpisah. **Kehilangan paket ini berarti semua MDM harus dibangun ulang.**
   - **Server pengganti atau cadangan:** buka **Sudah punya paket pemulihan lama? Pulihkan di sini**, tempel isi paket, isi frasa sandinya, lalu tekan **Pulihkan kunci**. Ini hanya bisa dilakukan sebelum setup selesai.
4. Tekan **Selesaikan setup**, lalu masuk. Jadwal backup boleh diisi nanti dari **Beranda** (kotak **Lengkapi nanti**). Isian email dan Telegram belum mengirim pemberitahuan apa pun.

Backup dari layar (**Pengaturan**, **Backup**) dan cara memulihkannya dijelaskan di `../../00-Panduan/92-Backup-dan-Restore.md` bagian 5.

Peringatan: **jangan pernah menjalankan `docker compose down -v` atau menghapus volume database License Server produksi**, karena database kosong akan membuat kunci baru sehingga semua MDM tidak cocok lagi.

## 6. Memastikan pemasangan berhasil

Dari dalam folder Docker yang sama, jalankan:

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml ps
docker compose --env-file .env.license-server -f compose.license-server.yml logs --tail 50 central
```

Arti hasil yang benar:
- Perintah `ps` menampilkan kontainer berstatus `running` atau `healthy` (bukan `Restarting` atau `Exited`).
- Perintah `logs` menampilkan baris `Cendoryx License Server listening version=0.4.0` tanpa pesan `error` atau `fatal` berulang di akhir.

## 7. Cadangan (backup), pembaruan, dan pemulihan

Ganti `<ref>` dengan *digest* image tujuan, `<ts>` dengan stempel waktu berkas cadangan, dan sesuaikan jalur `/root/cdx-passphrase` dengan lokasi berkas frasa sandi Anda (minimal 12 karakter, tidak menimpa berkas yang sudah ada):

```bash
sudo bash -c 'f=/root/cdx-passphrase; if [ -e "$f" ]; then echo "BERKAS SUDAH ADA: $f — tidak ditimpa"; else umask 077; read -r -s -p "Frasa sandi backup (min 12 karakter): " p; echo; [ "${#p}" -ge 12 ] || { echo "Minimal 12 karakter"; exit 1; }; printf "%s\n" "$p" > "$f"; chmod 600 "$f"; fi'
mkdir -p backups
sudo bash backup-license-server.sh --passphrase-file /root/cdx-passphrase
bash docker-update-license-server.sh --image <ref> --migrate-image <ref> --env-file .env.license-server --skip-pull
sudo bash restore-license-server.sh backups/cendoryx-license-docker-<ts>.tar.gz --passphrase-file /root/cdx-passphrase \
  && sudo chown "$USER" .env.license-server
```

*(Jalankan `mkdir -p backups` tanpa `sudo` terlebih dahulu agar `docker-update-license-server.sh` tetap dapat menulis di folder `backups/`. Arsip hasil backup tetap milik `root` dengan izin `0600`; gunakan `sudo` saat menyalin ke luar server. Perintah `sudo chown "$USER" .env.license-server` setelah `restore` menjaga agar `docker compose` tanpa `sudo` tetap dapat membacanya tanpa mengubah izin `0600`.)*

Opsi `--skip-pull` dipakai bila image sudah dimuat dari arsip lokal lewat `docker load -i` (hapus opsi itu bila menarik dari *registry*). Skrip pembaruan otomatis mengembalikan versi sebelumnya (*rollback*) jika pemeriksaan kesehatan layanan gagal setelah pembaruan.

## 8. Jika mengalami kegagalan

| Gejala | Tindakan |
|---|---|
| Muncul `set CENDORYX_CENTRAL_IMAGE ... in deploy/.env.license-server` | Isi variabel wajib yang disebutkan pada pesan galat di dalam berkas `.env.license-server`. |
| Pesan berkas `.env` terlalu terbuka | Jalankan `chmod 600 .env.license-server` dari folder deployment Docker. |
| Halaman web kosong atau kode `502` | Jalankan perintah `logs` untuk layanan `central`, dan minta tim jaringan memastikan *reverse proxy* diarahkan ke port `18800`. |
| Akses 2FA hilang | Minta Pemilik lain menekan **Reset kode pengaman** di **Pengaturan**, **Keamanan**, **Daftar Operator**, atau pulihkan memakai Paket Pemulihan. |
| Kunci otoritas tidak cocok dengan MDM | Pulihkan Paket Pemulihan yang benar di wizard awal (**Sudah punya paket pemulihan lama? Pulihkan di sini**) sebelum setup selesai. Jangan menjalankan `down -v` atau menghapus bersih server produksi. |
