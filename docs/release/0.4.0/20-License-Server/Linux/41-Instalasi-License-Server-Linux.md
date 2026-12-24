# Instalasi License Server di Linux (online atau offline, amd64 atau arm64)

Panduan ini **khusus untuk vendor atau operator penerbit lisensi** yang memasang License Server di server Linux menggunakan berkas `cendoryx-license-server-0.4.0-linux-<arch>-<online|offline>.tar.gz` (dari folder `01-INSTALLER/License-Server/Linux/`). Arsip `.tar.gz` mirip berkas `.zip`: ganti `<arch>` dengan `amd64` (prosesor server umum Intel atau AMD) atau `arm64`, lalu ganti `<online|offline>` sesuai apakah server memiliki akses internet saat pemasangan.

Langkah di bawah diturunkan dari skrip installer dan belum dijalankan langsung untuk rilis 0.4.0, jadi pastikan Anda memeriksa hasil pemasangan pada bagian 6.

Peringatan wajib tentang kunci License Server: saat pertama kali menyala di database kosong, License Server membuat kunci otoritas acak. Padahal MDM hanya mempercayai kunci yang tertanam saat program dibuat (sidik jari paket ini `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`). Segera setelah setup selesai, ekspor **Paket Pemulihan Terenkripsi** dan simpan secara *offline* (terpisah dari frasa sandinya); **kehilangan Paket Pemulihan berarti semua MDM harus dibangun ulang**. Untuk server cadangan atau pengganti, pulihkan paket lama di wizard awal sebelum setup selesai. **Jangan menghapus bersih (*wipe* atau *purge*) License Server produksi** karena kunci baru membuat semua MDM tidak cocok. Baca rinciannya di `../../00-Panduan/Memahami-Kunci.md`.

## 1. Prasyarat

- Server Ubuntu 22.04, Ubuntu 24.04, atau Debian 12 dengan `systemd` (pengelola layanan Linux) dan hak akses `sudo`.
- Port `18800` kosong (atau siapkan port pengganti).
- **Server baru:** tidak memerlukan Paket Pemulihan sebelumnya. **Server pengganti atau cadangan (DR):** siapkan berkas Paket Pemulihan dan frasa sandinya dari penyimpanan offline.
- Jika Anda tidak mengelola *reverse proxy*, DNS, atau sertifikat HTTPS, minta tim jaringan meneruskan alamat HTTPS menuju port `18800` dan catat alamat IP internal *reverse proxy* tersebut.

## 2. Memeriksa keaslian dan mengekstrak paket

1. Masuk ke server Linux melalui SSH dari komputer Anda (misalnya ketik `ssh user@alamat-server`; ganti `user` dan `alamat-server` dengan akun serta IP server Anda).
2. Pindah ke folder tempat Anda menyalin berkas paket `.tar.gz` dan `01-INSTALLER/SHA256SUMS.txt` dari dua folder di atasnya (misalnya memakai WinSCP atau `scp`).
3. Jalankan perintah berikut (ganti nama berkas jika Anda memakai `arm64` atau `offline`):

```bash
sha256sum cendoryx-license-server-0.4.0-linux-amd64-online.tar.gz
grep cendoryx-license-server-0.4.0-linux-amd64-online.tar.gz SHA256SUMS.txt
tar -xzf cendoryx-license-server-0.4.0-linux-amd64-online.tar.gz
cd cendoryx-license-server-0.4.0-linux-amd64-online
```

*(Catatan: `sha256sum -c SHA256SUMS.txt` hanya berjalan bila susunan folder `License-Server/Linux/` ikut dipertahankan dari dalam folder `01-INSTALLER/`.)* Bandingkan deretan 64 huruf dan angka dari perintah pertama dengan baris hasil `grep`. Keduanya harus persis sama; jika berbeda, jangan melanjutkan dan salin ulang berkas dari media rilis asli. Perintah terakhir memindahkan terminal Anda ke dalam folder hasil ekstraksi tempat skrip installer berada.

## 3. Memasang License Server

Dari dalam folder hasil ekstraksi tadi, jalankan salah satu perintah berikut. Gunakan perintah pertama untuk mode interaktif (wizard menanyakan port dan IP *reverse proxy*), atau perintah kedua untuk pemasangan otomatis (ganti `10.0.0.2` dengan IP *reverse proxy* Anda):

```bash
sudo bash install-license-server.sh                 # interaktif: port + IP proxy
# atau:
sudo bash install-license-server.sh --unattended --proxy-ip 10.0.0.2 --port 18800
```

Tunggu sampai skrip selesai dan kembali ke baris perintah tanpa pesan kesalahan merah atau kata `error`.

## 4. Membaca kode setup awal

Kode setup dipakai satu kali untuk membuka wizard konfigurasi di peramban. Jalankan:

```bash
sudo cat /var/lib/cendoryx-license-server/setup-code.txt
```

Salin kode yang tampil di layar dan simpan sementara secara pribadi.

## 5. Setup awal di peramban

Buka antarmuka web License Server melalui jaringan lokal (LAN) atau terowongan SSH (*SSH tunnel*), lalu:

1. Buka alamat License Server. Halaman **Setup awal License Server** tampil. Isi **Kode setup (sekali pakai)**, lalu tekan **Periksa kode setup**.
2. **Langkah 1 Akun Pemilik:** isi **Email Pemilik**, **Nama Anda**, dan **Kata sandi** (minimal 12 karakter). Pindai kode QR dengan aplikasi pengaman, lalu isi **Kode 6 angka yang tampil sekarang** (lihat `../2FA-License-Server.md`). Isi **Alamat publik License Server** dengan alamat `https://`; tanpa itu **Kode Koneksi** tidak bisa dibuat. **Lanjutan** hanya untuk alamat komputer perantara.
3. **Langkah 2 Paket pemulihan (wajib):**
   - **Server baru:** buat frasa sandi (minimal 12 karakter), tekan **Unduh paket pemulihan**, simpan berkasnya di luar server dan frasa sandinya di tempat terpisah. **Kehilangan paket ini berarti semua MDM harus dibangun ulang.**
   - **Server pengganti atau cadangan:** buka **Sudah punya paket pemulihan lama? Pulihkan di sini**, tempel isi paket, isi frasa sandinya, lalu tekan **Pulihkan kunci**. Ini hanya bisa dilakukan sebelum setup selesai.
4. Tekan **Selesaikan setup**, lalu masuk. Jadwal backup boleh diisi nanti dari **Beranda** (kotak **Lengkapi nanti**). Isian email dan Telegram belum mengirim pemberitahuan apa pun.

## 6. Memastikan pemasangan berhasil

Jalankan perintah berikut di terminal SSH (ganti `18800` bila Anda memakai port lain):

```bash
sudo systemctl status cendoryx-license-server --no-pager
curl -fsS http://127.0.0.1:18800/readyz
curl -fsS http://127.0.0.1:18800/v1/version
sudo journalctl -u cendoryx-license-server -n 50 --no-pager
```

Arti hasil yang benar:
- `systemctl status` menampilkan `active (running)` berwarna hijau. Jika tertulis `failed` atau `inactive`, layanan bermasalah.
- `curl` ke `/readyz` selesai tanpa pesan galat.
- `curl` ke `/v1/version` menampilkan versi `0.4.0`.
- `journalctl` menampilkan 50 baris log terbaru tanpa pesan `error` atau `panic` berulang di bagian bawah.

Setelah itu, masuk ke dashboard web, buka **Pengaturan**, **Keamanan**, lalu pastikan **Sidik jari server lisensi** berawalan `53e39545...` (juga tampil di `/v1/authority/info`). Buka **Pengaturan**, **Rilis**, untuk memastikan daftar rilis terbaca.

## 7. Rollback dan pemulihan

Perintah `install-license-server.sh upgrade` otomatis membuat *snapshot* lokal sebelum pembaruan dan mengembalikan versi lama jika pemeriksaan `/readyz` gagal. Untuk pemulihan manual (ganti `<ts>` dengan stempel waktu pada nama berkas cadangan Anda):

```bash
sudo bash install-license-server.sh restore /var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-<ts>.local.tar.gz --use-local-conf
```

## 8. Jika mengalami kegagalan

| Gejala | Tindakan |
|---|---|
| `PostgreSQL service is not active` | Nyalakan layanan PostgreSQL terlebih dahulu sebelum menjalankan ulang skrip. |
| Ruang disk kurang (minimal 32 MB) | Kosongkan ruang penyimpanan pada server lalu ulangi pemasangan. |
| Kunci otoritas tidak cocok | Pulihkan Paket Pemulihan yang benar di wizard awal (**Sudah punya paket pemulihan lama? Pulihkan di sini**) sebelum setup selesai. Jangan menghapus bersih (*wipe* atau *purge*) server produksi. |
| Layanan tidak siap | Jalankan `journalctl -u cendoryx-license-server -n 80` untuk membaca baris kesalahan terakhir. |
