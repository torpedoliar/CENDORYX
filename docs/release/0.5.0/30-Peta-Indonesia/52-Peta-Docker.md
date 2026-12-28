# Pemasangan peta Indonesia: Docker

Panduan ini menjelaskan cara memasang atau memperbarui paket peta Indonesia pada server Cendoryx MDM yang berjalan di Docker. Berkas peta disimpan di dalam volume Docker `cendoryx_maps` dan dipasang dalam mode **hanya-baca** (*read-only*) ke layanan `api` di `/var/lib/cendoryx/maps`. Peta tidak pernah dibundel ke dalam image Docker atau arsip tarball. Stack License Server tidak memerlukan peta sama sekali.

## 1. Prasyarat

- Stack MDM Docker sudah berjalan (`docker compose --env-file .env -f compose.prod.yml ps` menampilkan layanan `api` dalam keadaan aktif).
- Berkas `.env` sudah memuat nilai `CENDORYX_API_IMAGE` (skrip memanfaatkan image `api` tersebut untuk menyalin peta ke volume).
- Folder paket peta Indonesia sudah tersalin utuh di server atau media lokal.

## 2. Memasang paket peta

**Dari Linux (terminal SSH):** masuk ke server lewat SSH (misalnya `ssh user@alamat-server`; ganti sesuai akun dan IP server Anda), pindah ke folder Docker (tempat `compose.prod.yml`, `.env`, dan `docker-install-maps.sh` berada — disalin dari `01-INSTALLER/MDM-Server/Docker/`), lalu jalankan (ganti `/media/peta/package` dengan lokasi folder paket peta Anda):

```bash
bash docker-install-maps.sh /media/peta/package
# atau:
MAPS_SRC=/media/peta/package bash docker-install-maps.sh
```

**Dari Windows (PowerShell Administrator pada host Docker):** buka PowerShell, pindah ke folder Docker tersebut (tempat `compose.prod.yml`, `.env`, dan `docker-install-maps.ps1` berada), lalu jalankan perintah dengan melewati kebijakan eksekusi untuk satu kali perintah saja (ganti `E:\Peta\package` sesuai lokasi Anda):

```powershell
powershell -ExecutionPolicy Bypass -File .\docker-install-maps.ps1 -Path E:\Peta\package
```

Perintah ini berjalan di Windows PowerShell bawaan. Menyalin paket sekitar 2,4 GB memakan waktu beberapa menit; jangan tutup jendelanya. Tanpa argumen jalur, skrip mencari otomatis di folder Docker saat ini (`Peta-Indonesia/package`, lalu `peta/package`).

Ringkasan yang dilakukan skrip: memeriksa keutuhan paket peta, membandingkan dengan versi yang sudah ada di volume (versi sama atau lebih baru dilewati), menyalin ke folder sementara lalu memeriksa ulang, memasukkan isi ke volume sebagai `root`, mengubah pemilik ke `10001:10001` dengan izin `u=rwX,go=rX`, mengisi `CENDORYX_MAP_PUBLIC_KEY` di `.env` dari `map-public-key.txt` bila masih kosong, lalu menjalankan ulang kontainer `api`.

## 3. Pembaruan berikutnya

Gunakan skrip yang sama ketika Anda memperoleh paket peta versi baru. Jika volume sudah berisi paket yang sama atau lebih baru, skrip langsung keluar tanpa mengubah apa pun. Skrip pembaruan server (`docker-update.sh`) tidak menyentuh volume peta.

## 4. Memastikan peta berhasil terpasang

Dari folder Docker (tempat `.env` dan `compose.prod.yml` berada), jalankan perintah berikut:

```bash
docker compose --env-file .env -f compose.prod.yml ps api
grep CENDORYX_MAP .env
docker run --rm -v "$(docker volume ls -q | grep cendoryx_maps | head -1):/maps:ro" --entrypoint sh "$(grep '^CENDORYX_API_IMAGE=' .env | cut -d= -f2)" -c 'head -c 300 /maps/manifest.json'
curl -fsS http://127.0.0.1:8080/readyz
```

Arti keluaran yang benar:
- `ps api` menampilkan status `running` atau `healthy`.
- `grep CENDORYX_MAP .env` menampilkan baris `CENDORYX_MAP_PUBLIC_KEY` yang sudah terisi.
- Perintah `docker run` mencetak awalan isi JSON `manifest.json` dari dalam volume peta.
- `curl` ke `/readyz` selesai tanpa pesan kesalahan.

Setelah itu, masuk ke dashboard MDM dan muat ulang halaman: peta Indonesia harus tampil dan `GET /v1/maps/config` menjawab `ready`.

## 5. Jika mengalami kegagalan

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| `no api container found; start the stack first` | Stack Docker belum berjalan | Jalankan `docker compose --env-file .env -f compose.prod.yml up -d` terlebih dahulu. |
| `CENDORYX_API_IMAGE is not set` | Variabel image API di `.env` masih kosong | Isi `CENDORYX_API_IMAGE` di dalam `.env` mengikuti panduan instalasi Docker. |
| `CENDORYX_MAP_PUBLIC_KEY is empty` | Berkas `map-public-key.txt` belum ada di folder `deploy/` | Salin `map-public-key.txt` dari paket rilis Linux, atau isi manual dari vendor. |
| `copying the package into the volume ... failed` | Ruang disk Docker penuh atau penyalinan terputus | Kosongkan ruang disk Docker, lalu jalankan skrip yang sama lagi. |
| `staged copy does not match the manifest` | Ruang disk penuh atau paket peta rusak | Periksa sisa ruang disk server, lalu salin ulang seluruh folder paket peta. |
| Peta tidak tampil di dashboard | Kunci publik peta kosong atau tanda tangan tidak cocok | Pastikan kunci publik peta `m1` benar, lalu jalankan ulang kontainer `api`. |
| `env file permissions ... too open` | Izin berkas `.env` terlalu longgar (misalnya `644`) | Jalankan `chmod 600 .env` di dalam folder deployment Docker. |

Setelah mengganti versi peta, mulai ulang kontainer `api` sendiri, lalu muat ulang halaman dashboard. Skrip tidak selalu memulai ulang kontainer itu:

```bash
docker compose --env-file .env -f compose.prod.yml restart api
```
