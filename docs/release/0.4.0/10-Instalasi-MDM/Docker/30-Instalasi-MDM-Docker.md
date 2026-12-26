# Instalasi MDM dengan Docker Compose

Panduan ini disusun untuk administrator IT yang memasang server MDM Cendoryx 0.4.0 di dalam kontainer Docker (wadah aplikasi siap pakai yang terisolasi dari program lain). Arsip image, `postgres-16-linux-amd64.tar.gz`, `compose.prod.yml`, `.env.example`, `map-public-key.txt`, skrip operasi (`backup.sh`, `restore.sh`, `docker-update.sh`, `docker-install-maps.sh`, `docker-install-maps.ps1`), serta folder `lib/`, `linux/`, `windows/`, dan `caddy/Caddyfile.example` berada di `01-INSTALLER/MDM-Server/Docker/`, sehingga pemasangan bisa dilakukan tanpa internet.

Status uji: pemasangan tanpa jaringan di Docker-in-Docker sudah diuji pada rilis 0.3.0 dengan `containerd image store` (berhasil) dan tanpa fitur itu (gagal pada `compose up --pull never`). Arsip image paket akhir 0.4.0 juga sudah dicoba dipasang baru di Docker dengan `containerd image store` dan berhasil.

<!-- MENUNGGU-UJI-AKHIR: catatan uji merujuk rakitan sebelum perbaikan simulasi -->

## 1. Prasyarat

- Server Linux dengan Docker Engine dan plugin `docker compose` v2 yang memakai **containerd image store** (wajib agar *digest* `repo@sha256:...` dari `docker load` tetap terbaca tanpa *registry*; bawaan Docker 29+). Jalankan perintah cek satu baris berikut sebelum memulai:

```bash
docker info --format '{{.DriverStatus}}'
```

  - **Siap dipakai:** keluaran memuat `io.containerd.snapshotter.v1`.
  - **Tidak siap (penyimpanan klasik):** keluaran tidak memuat `io.containerd.snapshotter.v1` (misalnya hanya `Backing Filesystem extfs`).
  - **Cara mengaktifkan pada server baru (kosong):** buat atau ubah `/etc/docker/daemon.json` menjadi `{"features":{"containerd-snapshotter":true}}`, lalu mulai ulang layanan Docker (`systemctl restart docker`), dan ulangi perintah cek di atas. (Cara ini sudah diuji pada `docker:28-dind` dan langsung mengaktifkan `io.containerd.snapshotter.v1`.)
  - **Peringatan penting:** jangan mengaktifkan `containerd-snapshotter` di server yang **sudah menjalankan kontainer lain**, karena pergantian penyimpanan tersebut membuat image dan kontainer lama tidak terlihat lagi (gunakan server baru atau pindahkan ke Docker 29+ terpisah).
- Isi folder `01-INSTALLER/MDM-Server/Docker/` di paket rilis (setelah perakitan akhir):
  - `cendoryx-docker-api-0.4.0-linux-amd64.tar.gz`
  - `cendoryx-docker-web-0.4.0-linux-amd64.tar.gz`
  - `cendoryx-docker-migrate-0.4.0-linux-amd64.tar.gz`
  - `postgres-16-linux-amd64.tar.gz` (image PostgreSQL 16 `amd64`, ~152 MB terkompresi, *digest* sama persis dengan `compose.prod.yml`)
  - `compose.prod.yml`, `.env.example`, `map-public-key.txt` (wajib untuk verifikasi paket peta Indonesia)
  - `backup.sh`, `restore.sh`, `docker-update.sh`, `docker-install-maps.sh`, `docker-install-maps.ps1`, `lib/docker-common.sh`, `linux/map-package.sh`, `windows/map-package.ps1`, `caddy/Caddyfile.example`
  *(Arsip `cendoryx-docker-updater-0.4.0-linux-amd64.tar.gz` juga tersedia di folder yang sama bila pembaru mandiri dipakai.)*
- Ruang disk mencukupi untuk database, cadangan (*backup*), dan paket peta Indonesia (sekitar **2,4 GB**).
- Jika Anda tidak mengelola DNS, *reverse proxy*, atau sertifikat HTTPS, minta tim jaringan menyiapkan domain dashboard menuju port `8902` dan domain perangkat TCP *passthrough* menuju port `8443` (lihat `../33-Reverse-Proxy.md`).

## 2. Memuat image dari arsip paket rilis

1. Masuk ke server Linux melalui SSH (misalnya `ssh user@alamat-server`; ganti `user` dan `alamat-server` dengan akun serta IP server Anda).
2. Salin seluruh isi folder `01-INSTALLER/MDM-Server/Docker/` ke server (misalnya ke `/opt/cendoryx`), pindah ke folder itu, lalu muat keempat arsip image ke Docker:

```bash
cd /opt/cendoryx
docker load -i postgres-16-linux-amd64.tar.gz
docker load -i cendoryx-docker-api-0.4.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-web-0.4.0-linux-amd64.tar.gz
docker load -i cendoryx-docker-migrate-0.4.0-linux-amd64.tar.gz
docker images | grep -E 'cendoryx|postgres'
```

Keluaran yang benar menampilkan `Loaded image: postgres:16`, `Loaded image: cendoryx-api:0.4.0-amd64`, `Loaded image: cendoryx-web:0.4.0-amd64`, dan `Loaded image: cendoryx-migrate:0.4.0-amd64`. Arsip PostgreSQL menyertakan *index digest* `sha256:1beaa3084eee2676f20a9cd9928f0bf2c5bf674f8e49f81017912183d377c61c` agar cocok dengan `compose.prod.yml` tanpa mengunduh dari internet.

3. Pastikan *digest* PostgreSQL terbaca dan ambil *digest* tetap (`repo@sha256:...`) ketiga image Cendoryx yang diwajibkan oleh `compose.prod.yml` serta skrip pembaruan:

```bash
docker image inspect postgres:16@sha256:1beaa3084eee2676f20a9cd9928f0bf2c5bf674f8e49f81017912183d377c61c --format '{{.Id}}'
docker image inspect cendoryx-api:0.4.0-amd64 --format '{{range .RepoDigests}}{{println .}}{{end}}'
docker image inspect cendoryx-web:0.4.0-amd64 --format '{{range .RepoDigests}}{{println .}}{{end}}'
docker image inspect cendoryx-migrate:0.4.0-amd64 --format '{{range .RepoDigests}}{{println .}}{{end}}'
```

Keluaran yang benar menampilkan ID image PostgreSQL serta satu baris masing-masing berformat `cendoryx-api@sha256:<64-huruf-dan-angka>`, `cendoryx-web@sha256:<64-huruf-dan-angka>`, dan `cendoryx-migrate@sha256:<64-huruf-dan-angka>`. Pada Docker lama dengan penyimpanan klasik (*overlay2* tanpa *containerd image store*), `docker load` tidak menyimpan *RepoDigests* sehingga `compose up` gagal; referensi *digest* tidak dilonggarkan — gunakan server Docker dengan *containerd image store* (lihat Prasyarat) atau *registry* lokal. Catat ketiga baris tersebut untuk langkah berikutnya.

## 3. Menyiapkan berkas `.env`

Di dalam `/opt/cendoryx` (tempat `compose.prod.yml`, `.env.example`, dan skrip sudah disalin), salin dan kunci izin berkas `.env`:

```bash
cd /opt/cendoryx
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

**Jangan isi `CENDORYX_AGENT_PUBLIC_URL` dan `CENDORYX_AGENT_SPKI_PINS` saat pasang baru**; biarkan keduanya tetap berawalan `#` seperti di `.env.example`. *Pin* (sidik jari sertifikat server yang dipakai HP untuk mengenali server) belum ada sebelum stack menyala: server membuat sertifikat perangkatnya sendiri pada saat pertama kali menyala. Alurnya:

1. Nyalakan stack dengan kedua baris itu kosong (langkah 4).
2. Di wizard setup, isi **alamat perangkat** dalam format `host:port`, misalnya `mdm-agent.perusahaan.com:8443` (`31-Wizard-Setup-dan-2FA-MDM.md`). Alamat ini bisa diubah nanti di **Pengaturan**, **Server**, **Jaringan**.
3. *Pin* dipasang otomatis ke setiap QR dan token pendaftaran. Anda bisa melihatnya di halaman yang sama, bagian **Sertifikat**, baris **Pin di QR baru**.

Kedua variabel itu hanya untuk pemasangan dengan sertifikat sendiri (`compose.static-tls.yml`), saat *pin* dihitung dari sertifikat Anda. Mengisi `CENDORYX_AGENT_PUBLIC_URL` tanpa `CENDORYX_AGENT_SPKI_PINS` membuat kontainer `api` berstatus `unhealthy` dengan pesan `CENDORYX_AGENT_PUBLIC_URL requires CENDORYX_AGENT_SPKI_PINS`.

Variabel `CENDORYX_MAP_PUBLIC_KEY` boleh dibiarkan kosong saat pertama kali menyalakan stack; nilainya akan diisi otomatis ketika Anda memasang peta Indonesia (`../../30-Peta-Indonesia/52-Peta-Docker.md`). Docker Compose akan menolak menyala bila ada variabel wajib yang kosong.

## 4. Menyalakan stack kontainer

Dari dalam folder `/opt/cendoryx`, jalankan ketiga perintah berikut secara berurutan:

```bash
docker compose --env-file .env -f compose.prod.yml up -d --pull never postgres
docker compose --env-file .env -f compose.prod.yml run --rm --pull never migrate
docker compose --env-file .env -f compose.prod.yml up -d --pull never
```

Opsi `--pull never` memastikan Docker memakai image yang sudah dimuat dari paket rilis tanpa mencoba mengunduh dari internet. Perintah pertama menyalakan database PostgreSQL, perintah kedua menjalankan migrasi skema database, dan perintah ketiga menyalakan layanan dashboard web serta API. Kontainer `api` menunggu `migrate` selesai sukses sebelum mulai melayani.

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
curl -fsS http://127.0.0.1:8080/v1/version      # 0.4.0
```

Arti keluaran yang benar:
- `ps` menampilkan layanan berstatus `running` atau `healthy` (bukan `Restarting` atau `Exited`).
- `curl` ke `/readyz` dan `/nginx-health` selesai tanpa pesan kesalahan.
- `curl` ke `/v1/version` menampilkan versi `0.4.0`.

Setelah itu, masuk melalui dashboard web dan periksa status lisensi, 2FA, serta tampilan peta.

## 7. Rollback dan pemulihan

Lihat `../../00-Panduan/91-Rollback-dan-Pemulihan.md` dan `../../40-Update/62-Update-Docker.md`. Skrip `docker-update.sh` otomatis mengembalikan versi lama (*rollback*) bila pemeriksaan kesehatan gagal; gunakan `restore.sh` untuk memulihkan cadangan penuh.

## 8. Jika mengalami kegagalan

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| `set CENDORYX_X_IMAGE ... in deploy/.env` | Ada variabel wajib yang masih kosong | Lengkapi variabel tersebut di dalam `.env`. |
| `env file permissions (644) are too open` | Berkas `.env` bisa dibaca pengguna lain | Jalankan `chmod 600 .env` di dalam folder deployment. |
| `postgres did not become healthy` | Kata sandi tidak cocok dengan volume lama | Gunakan `--use-local-env` saat *restore*, atau reset volume jika ini instalasi baru yang belum berisi data. |
| Log `api` berisi `CENDORYX_AGENT_PUBLIC_URL requires CENDORYX_AGENT_SPKI_PINS` | Alamat perangkat diisi di `.env` tanpa *pin* | Hapus atau beri `#` pada `CENDORYX_AGENT_PUBLIC_URL`, jalankan `up -d` lagi, lalu isi alamat perangkat di wizard atau di **Pengaturan**. |
| `migrate exited non-zero` | Migrasi database gagal | Baca log `migrate` terlebih dahulu dan jangan lanjut menyalakan layanan. |
| `api /readyz check failed` | Aplikasi API belum siap atau bermasalah | Periksa `docker compose --env-file .env -f compose.prod.yml logs api`, atau lakukan *rollback* ke image lama. |
| Dashboard tidak bisa dibuka | Kontainer web/nginx atau arah proxy salah | Jalankan `curl 127.0.0.1:8902/nginx-health`; pastikan *reverse proxy* mengarah ke port `8902`, bukan `8080`. |
