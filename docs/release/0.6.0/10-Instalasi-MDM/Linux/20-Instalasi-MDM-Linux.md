# Instalasi MDM di Linux

Panduan ini disusun untuk administrator IT yang memasang server MDM Cendoryx 0.6.0 di server Linux menggunakan berkas paket `cendoryx-0.6.0-linux-<arch>-<online|offline>.tar.gz` dari folder `01-INSTALLER/MDM-Server/Linux/`. Arsip `.tar.gz` adalah berkas terkompresi mirip `.zip`. Ganti teks `<arch>` dan `<online|offline>` sesuai jenis server Anda.

Status uji: **paket Linux 0.6.0 sudah dibangun (tarball `amd64`/`arm64` online/offline, terverifikasi manifest `r1`), tetapi pemasangan, pembaruan, dan rollback paket Linux 0.6.0 belum diuji.** Mesin pembaru 0.6.0 sudah diuji di kontainer systemd offline (Ubuntu 24.04 dan Debian 12); `arm64`, paket Linux `online`, dan server Linux fisik belum diuji.

Pakai paket 0.6.0. Installer MDM Linux 0.2.9 dan 0.3.0 tidak bisa memasang atau memperbarui server dengan benar. Bila Anda sudah telanjur mencobanya, lihat bagian 8.

## 1. Memilih satu paket yang sesuai

Untuk mengetahui jenis prosesor server Linux Anda, masuk lewat SSH (program terminal, misalnya `ssh user@alamat-server`; ganti `user` dan `alamat-server` dengan akun serta IP server Anda), lalu ketik `uname -m`.

| Pilihan | Dipakai jika |
|---|---|
| `amd64` | Hasil `uname -m` adalah `x86_64` (server Intel atau AMD umum) |
| `arm64` | Hasil `uname -m` adalah `aarch64` (server berbasis ARM) |
| `online` | Server memiliki akses internet ke repositori OS untuk mengunduh PostgreSQL |
| `offline` | Server tidak terhubung ke internet; arsip sudah membawa paket `.deb` PostgreSQL 16 untuk Ubuntu 22.04/24.04 dan Debian 12 |

Jangan memasang dua paket berbeda secara bersamaan. Distro yang didukung penuh adalah Ubuntu 22.04, Ubuntu 24.04, dan Debian 12 (memakai `systemd` sebagai pengelola layanan); distro keluarga RHEL bersifat *best effort*.

## 2. Prasyarat

- Akun Linux dengan hak `sudo` atau `root` (hak administrator penuh).
- Ruang disk mencukupi untuk data aplikasi, database, cadangan (*backup*), serta paket peta Indonesia (sekitar **2,4 GB**).
- Port `8080` dan `8443` kosong (atau siapkan port pengganti). Port PostgreSQL bawaan `5432` tidak dibutuhkan karena installer membuat instance database sendiri.
- Formulir `../../00-Panduan/01-Persiapan-Server-dan-Jaringan.md` sudah terisi. Jika Anda tidak mengelola DNS, *reverse proxy*, atau sertifikat HTTPS, minta tim jaringan menyiapkan domain dan alamat IP internal *reverse proxy* terlebih dahulu.

## 3. Memeriksa keaslian dan mengekstrak paket

Salin berkas `.tar.gz` pilihan Anda (beserta `01-INSTALLER/SHA256SUMS.txt` dari dua folder di atasnya) ke server Linux menggunakan WinSCP atau perintah `scp`. Di terminal SSH, pindah ke folder tempat berkas itu disimpan, lalu jalankan (ganti nama berkas sesuai pilihan Anda):

```bash
sha256sum cendoryx-0.6.0-linux-amd64-online.tar.gz
grep cendoryx-0.6.0-linux-amd64-online.tar.gz SHA256SUMS.txt
tar -xzf cendoryx-0.6.0-linux-amd64-online.tar.gz
cd cendoryx-0.6.0-linux-amd64-online
```

*(Catatan: `sha256sum -c SHA256SUMS.txt` hanya berjalan bila susunan folder `MDM-Server/Linux/` ikut dipertahankan dari dalam folder `01-INSTALLER/`.)* Bandingkan deretan 64 huruf dan angka dari perintah pertama dengan baris hasil `grep`. Keduanya harus persis sama; jika berbeda, jangan melanjutkan pemasangan dan salin ulang berkas dari media rilis asli. Perintah `tar` mengekstrak isi arsip, lalu `cd` memindahkan Anda ke dalam folder hasil ekstraksi. Jangan mengekstrak di komputer lain lalu menyalin folder hasilnya karena izin eksekusi berkas bisa berubah.

## 4. Menyiapkan folder peta Indonesia (opsional)

Installer otomatis mencari paket peta di dalam folder paket, folder induknya, folder kerja saat ini, dan `/opt/Peta` (baca `../../30-Peta-Indonesia/51-Peta-Linux.md`). Jika Anda meletakkan peta di lokasi lain, jalankan installer dengan parameter `--maps`:

```bash
# tarball di /root/paket, peta di /root/paket/Peta-Indonesia/package
sudo bash install.sh --maps /root/paket/Peta-Indonesia/package
```

## 5. Menjalankan installer

Dari dalam folder hasil ekstraksi (langkah 3), jalankan salah satu perintah berikut. Gunakan perintah pertama untuk mode interaktif (installer akan menanyakan port dan IP *reverse proxy*), atau perintah kedua untuk pemasangan otomatis (ganti `10.0.0.2` dengan IP *reverse proxy* Anda):

```bash
sudo bash install.sh                 # interaktif: port + IP proxy
# atau tanpa pertanyaan:
sudo bash install.sh --unattended --proxy-ip 10.0.0.2 --dashboard-port 8080 --agent-port 8443
# bila dashboard diakses lewat HTTPS reverse proxy:
sudo bash install.sh --dashboard-https
```

Installer otomatis menolak port yang sedang dipakai program lain, port di bawah batas aman (`1024`), port `5432`, dua port yang sama, atau IP proxy selain IPv4 yang valid. Selama berjalan, installer memasang PostgreSQL, membuat database dan akunnya, menyalin peta (bila tersedia), mendaftarkan layanan `systemd`, serta mengatur aturan firewall (`ufw` atau `firewalld`). Tunggu sampai proses selesai tanpa pesan galat merah.

## 6. Membaca kode setup dan membuka wizard awal

Kode setup adalah kode sekali pakai untuk membuka wizard konfigurasi pertama kali di peramban. Jalankan:

```bash
sudo cat /var/lib/cendoryx/setup-code.txt
```

Salin kode yang tampil di layar. Buka dashboard melalui alamat `http://IP_SERVER:8080` dari jaringan lokal (ganti `IP_SERVER` dengan IP server Anda), atau buat terowongan SSH (*SSH tunnel*) dari terminal laptop Anda dengan `ssh -L 8080:127.0.0.1:8080 user@server` lalu buka `http://127.0.0.1:8080` di peramban. Selanjutnya ikuti panduan `21-Wizard-Setup-dan-2FA-MDM.md`.

## 7. Memastikan pemasangan berhasil

Jalankan perintah berikut di terminal SSH (ganti `8080` bila Anda memilih port dashboard lain):

```bash
sudo systemctl status cendoryx --no-pager
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version      # 0.6.0
grep -E 'CENDORYX_(LISTEN_ADDR|MAP_DIR)' /etc/cendoryx/cendoryx.conf
sudo journalctl -u cendoryx -n 50 --no-pager
```

Arti keluaran yang benar:
- `systemctl status` menampilkan status `active (running)`. Jika tertulis `failed` atau `inactive`, layanan gagal berjalan.
- `curl` ke `/readyz` selesai tanpa pesan kesalahan.
- `curl` ke `/v1/version` menampilkan versi `0.6.0`.
- `grep` menampilkan baris alamat dengar (`CENDORYX_LISTEN_ADDR`) dan folder peta (`CENDORYX_MAP_DIR`).
- `journalctl` menampilkan 50 baris log terbaru tanpa pesan galat berulang di bagian akhir.

Untuk memastikan peta, masuk ke dashboard dan lihat apakah peta Indonesia tampil. Jika kosong, periksa dengan perintah berikut (folder `/var/lib/cendoryx/maps` harus berisi berkas peta):

```bash
sudo ls /var/lib/cendoryx/maps
```

## 8. Memperbaiki pemasangan versi lama yang gagal

Gejalanya: installer 0.2.9 atau 0.3.0 berakhir dengan `the server did not become ready`, atau layanan `cendoryx` terus menyala ulang dan log memuat `permission denied for table instance_settings`.

Ekstrak paket 0.6.0 (langkah 3), masuk ke foldernya. Hentikan layanan lebih dulu supaya port-nya bebas, lalu jalankan installer lagi. Jangan memakai `--purge`. Bila port dashboard Anda bukan 8080, ganti angkanya pada perintah `curl`.

```bash
sudo systemctl stop cendoryx
sudo bash install.sh --unattended
curl -fsS http://127.0.0.1:8080/readyz
```

Installer mempertahankan database, berkas `/etc/cendoryx/cendoryx.conf` beserta kunci utamanya, dan port yang sudah dipakai, lalu memperbaiki hak akses database. Bila `curl` selesai tanpa galat, lanjutkan ke langkah 6 (bila wizard belum pernah diisi) atau masuk ke dashboard.

## 9. Rollback dan pemulihan

Lihat `../../00-Panduan/91-Rollback-dan-Pemulihan.md`. Saat pembaruan, `install.sh upgrade` menyimpan program lama sebagai `*.old` dan otomatis mengembalikannya jika pemeriksaan `/readyz` gagal selama 60 detik.

## 10. Jika mengalami kegagalan

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| `run as root (sudo ./install.sh)` | Dijalankan tanpa hak administrator | Tambahkan `sudo` di depan perintah: `sudo bash install.sh`. |
| Port ditolak | Dipakai program lain, di bawah `1024`, atau `5432` | Pilih port kosong lain yang ditawarkan installer. |
| Distro offline tidak dikenali | Isi `/etc/os-release` tidak tersedia pada bundel `debs/` | Gunakan paket `online` atau sistem operasi yang didukung penuh. |
| `the package is incomplete` | Ekstraksi terpotong atau perintah dijalankan di luar folder hasil ekstraksi | Ekstrak ulang arsip dan masuk ke folder hasil ekstraksi sebelum menjalankan skrip. |
| `the server did not become ready` | Masalah database, port, atau ruang disk penuh | Periksa penyebab di baris akhir `sudo journalctl -u cendoryx -n 80 --no-pager`. |
| Peramban luar gagal tersambung, tetapi `/readyz` lokal berhasil | Diblokir firewall atau arah *reverse proxy* keliru | Periksa `ufw status` bersama tim jaringan dan pastikan arah *reverse proxy* benar. Jangan membuka port PostgreSQL keluar. |
