# Instalasi MDM dengan Docker Compose

Panduan ini disusun untuk administrator IT yang memasang server MDM Cendoryx 0.3.0 di dalam kontainer Docker (wadah aplikasi siap pakai yang terisolasi dari program lain). Berkas arsip image tersedia di folder `01-INSTALLER/MDM-Server/Docker/`, sedangkan berkas `compose.prod.yml`, `.env.example`, dan skrip pendukung diminta dari tim atau paket deployment karena tidak disertakan di dalam folder arsip image tersebut.

Instalasi stack Docker 0.3.0 belum dijalankan langsung di server nyata pada tahap perakitan, jadi pastikan Anda memeriksa setiap hasil perintah pada bagian 6.

## 1. Prasyarat

- Server Linux dengan Docker Engine dan plugin `docker compose` v2.
- Tiga berkas arsip image utama dari folder `01-INSTALLER/MDM-Server/Docker/` di paket rilis ini:
  - `cendoryx-docker-api-0.3.0-linux-amd64.tar.gz`
  - `cendoryx-docker-web-0.3.0-linux-amd64.tar.gz`
  - `cendoryx-docker-migrate-0.3.0-linux-amd64.tar.gz`
  *(Arsip `cendoryx-docker-updater-0.3.0-linux-amd64.tar.gz` juga tersedia di folder yang sama bila pembaru mandiri dipakai.)*
- Berkas `compose.prod.yml`, `.env.example`, skrip `backup.sh`, `restore.sh`, `docker-update.sh`, folder `lib/`, dan `caddy/` dari tim deployment.
- Akses internet ke Docker Hub saat pertama kali menyalakan stack untuk mengunduh image database `postgres:16` (atau muat `postgres:16@sha256:1beaa3084eee2676f20a9cd9928f0bf2c5bf674f8e49f81017912183d377c61c` secara manual bila server offline, karena image ini tidak disertakan di arsip rilis).
- Ruang disk mencukupi untuk database, cadangan (*backup*), dan paket peta Indonesia (sekitar **2,4 GB**).
- Jika Anda tidak mengelola DNS, *reverse proxy*, atau sertifikat HTTPS, minta tim jaringan menyiapkan domain dashboard menuju port `8902` dan domain perangkat TCP *passthrough* menuju port `8443` (lihat `../33-Reverse-Proxy.md`).

## 2. Memuat image dari arsip paket rilis

1. Masuk ke server Linux melalui SSH (misalnya `ssh user@alamat-server`; ganti `user` dan `alamat-server` dengan akun serta IP server Anda).
2. Salin ketiga berkas `.tar.gz` dari `01-INSTALLER/MDM-Server/Docker/` ke server (misalnya memakai WinSCP atau `scp`), pindah ke folder tempat Anda menyimpan berkas itu, lalu muat ke Docker:

```bash
docker load -i cendoryx-docker-api-0.3.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-web-0.3.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-migrate-0.3.0-linux-amd64.tar.gz
docker images | grep cendoryx
```

Keluaran yang benar menampilkan `Loaded image: cendoryx-api:0.3.0-amd64`, `cendoryx-web:0.3.0-amd64`, dan `cendoryx-migrate:0.3.0-amd64`.

3. Ambil nilai *digest* tetap (`repo@sha256:...`) yang diwajibkan oleh `compose.prod.yml` dan skrip pembaruan:

```bash
docker image inspect cendoryx-api:0.3.0-amd64 --format '{{range .RepoDigests}}{{println .}}{{end}}'
docker image inspect cendoryx-web:0.3.0-amd64 --format '{{range .RepoDigests}}{{println .}}{{end}}'
docker image inspect cendoryx-migrate:0.3.0-amd64 --format '{{range .RepoDigests}}{{println .}}{{end}}'
```

Keluaran yang benar berupa satu baris masing-masing berformat `cendoryx-api@sha256:<64-huruf-dan-angka>`, `cendoryx-web@sha256:<64-huruf-dan-angka>`, dan `cendoryx-migrate@sha256:<64-huruf-dan-angka>` (pada Docker dengan *containerd image store*, seperti Docker 29.8.0, *digest* ini tersedia langsung tanpa *registry* luar). Jika tidak ada baris yang keluar, mesin Docker Anda belum menyimpan *RepoDigests* dari arsip lokal; gunakan versi Docker yang lebih baru atau dorong image ke *registry* internal terlebih dahulu. Catat ketiga baris tersebut untuk langkah berikutnya.

## 3. Menyiapkan folder deployment dan berkas `.env`

Buat folder kerja (ganti `/opt/cendoryx` bila Anda memilih lokasi lain), salin berkas `compose.prod.yml`, `.env.example`, serta skrip pendukung dari tim deployment ke folder tersebut, lalu salin dan kunci izin berkas `.env`:

```bash
mkdir -p /opt/cendoryx && cd /opt/cendoryx
cp .env.example .env
chmod 600 .env
```

Perintah `chmod 600` memastikan hanya pemilik berkas yang bisa membaca kata sandi di dalam `.env`. Buka `.env` dengan penyunting teks (misalnya `nano .env`), lalu isi minimal variabel berikut:

| Variabel | Nilai yang harus diisi |
|---|---|
| `CENDORYX_API_IMAGE`, `CENDORYX_WEB_IMAGE`, `CENDORYX_MIGRATE_IMAGE` | Tiga baris `repo@sha256:...` dari langkah 2 (atau referensi dari *registry*) |
| `CENDORYX_MASTER_KEY` | Hasil perintah `openssl rand -base64 32` (simpan salinannya di luar server) |
| `CENDORYX_MIGRATOR_DB_PASSWORD`, `CENDORYX_APP_DB_PASSWORD`, `CENDORYX_BACKUP_DB_PASSWORD` | Tiga kata sandi acak yang berbeda dan kuat (misalnya dari `openssl rand -hex 32`) |
| `CENDORYX_ALLOWED_ORIGINS` | Alamat dashboard HTTPS Anda, misalnya `https://mdm.perusahaan.com` |
| `CENDORYX_TRUSTED_PROXIES` | Alamat IP atau CIDR *reverse proxy* dari tim jaringan |
| `CENDORYX_AGENT_PUBLIC_URL`, `CENDORYX_AGENT_SPKI_PINS` | Alamat publik perangkat dan *pin* sertifikat perangkat |

Variabel `CENDORYX_MAP_PUBLIC_KEY` boleh dibiarkan kosong saat pertama kali menyalakan stack; nilainya akan diisi otomatis ketika Anda memasang peta Indonesia (`../../30-Peta-Indonesia/52-Peta-Docker.md`). Docker Compose akan menolak menyala bila ada variabel wajib yang kosong.

## 4. Menyalakan stack kontainer

Dari dalam folder `/opt/cendoryx`, jalankan ketiga perintah berikut secara berurutan:

```bash
docker compose --env-file .env -f compose.prod.yml up -d postgres
docker compose --env-file .env -f compose.prod.yml run --rm migrate
docker compose --env-file .env -f compose.prod.yml up -d
```

Perintah pertama menyalakan database PostgreSQL, perintah kedua menjalankan migrasi skema database, dan perintah ketiga menyalakan layanan dashboard web serta API. Kontainer `api` menunggu `migrate` selesai sukses sebelum mulai melayani.

## 5. Membaca kode setup awal

Kode setup adalah kode sekali pakai untuk membuka wizard konfigurasi pertama kali. Baca kodenya dari volume data dengan perintah:

```bash
docker compose --env-file .env -f compose.prod.yml exec api cat /var/lib/cendoryx/data/setup-code.txt
```

Catatan: `/var/lib/cendoryx/data` adalah `CENDORYX_DATA_DIR` di dalam `compose.prod.yml`, dan berkas kode ini otomatis dihapus setelah setup selesai. Buka dashboard di `http://127.0.0.1:8902` (lewat *reverse proxy* HTTPS atau *SSH tunnel*), lalu lanjutkan ke `31-Wizard-Setup-dan-2FA-MDM.md`.

## 6. Memastikan pemasangan berhasil

Dari folder `/opt/cendoryx`, jalankan perintah berikut:

```bash
docker compose --env-file .env -f compose.prod.yml ps
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8902/nginx-health
curl -fsS http://127.0.0.1:8080/v1/version      # 0.3.0
```

Arti keluaran yang benar:
- `ps` menampilkan layanan berstatus `running` atau `healthy` (bukan `Restarting` atau `Exited`).
- `curl` ke `/readyz` dan `/nginx-health` selesai tanpa pesan kesalahan.
- `curl` ke `/v1/version` menampilkan versi `0.3.0`.

Setelah itu, masuk melalui dashboard web dan periksa status lisensi, 2FA, serta tampilan peta.

## 7. Rollback dan pemulihan

Lihat `../../00-Panduan/91-Rollback-dan-Pemulihan.md` dan `../../40-Update/62-Update-Docker.md`. Skrip `docker-update.sh` otomatis mengembalikan versi lama (*rollback*) bila pemeriksaan kesehatan gagal; gunakan `restore.sh` untuk memulihkan cadangan penuh.

## 8. Jika mengalami kegagalan

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| `set CENDORYX_X_IMAGE ... in deploy/.env` | Ada variabel wajib yang masih kosong | Lengkapi variabel tersebut di dalam `.env`. |
| `env file permissions (644) are too open` | Berkas `.env` bisa dibaca pengguna lain | Jalankan `chmod 600 .env` di dalam folder deployment. |
| `postgres did not become healthy` | Kata sandi tidak cocok dengan volume lama | Gunakan `--use-local-env` saat *restore*, atau reset volume jika ini instalasi baru yang belum berisi data. |
| `migrate exited non-zero` | Migrasi database gagal | Baca log `migrate` terlebih dahulu dan jangan lanjut menyalakan layanan. |
| `api /readyz check failed` | Aplikasi API belum siap atau bermasalah | Periksa `docker compose --env-file .env -f compose.prod.yml logs api`, atau lakukan *rollback* ke image lama. |
| Dashboard tidak bisa dibuka | Kontainer web/nginx atau arah proxy salah | Jalankan `curl 127.0.0.1:8902/nginx-health`; pastikan *reverse proxy* mengarah ke port `8902`, bukan `8080`. |
