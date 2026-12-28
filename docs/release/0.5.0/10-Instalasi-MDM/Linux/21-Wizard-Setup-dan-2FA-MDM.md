# Wizard setup pertama dan 2FA dengan QR (MDM, Linux)

Panduan ini dijalankan setelah pemasangan installer Linux selesai (`20-Instalasi-MDM-Linux.md`). Anda akan membuat organisasi pertama, akun administrator utama, dan mengaktifkan autentikasi dua faktor (2FA, kode keamanan 6 digit dari aplikasi di ponsel). Wizard ini belum dijalankan pada instalasi nyata 0.4.0.

## 1. Membuka dashboard dan membaca kode setup

1. Dari jaringan lokal (LAN), buka peramban lalu kunjungi `http://IP_SERVER:8080` (ganti `IP_SERVER` dengan IP server Linux dan `8080` bila Anda memilih port lain). Dari komputer lain, buka alamat *reverse proxy* HTTPS (misalnya `https://mdm.perusahaan.com`) atau gunakan terowongan SSH (`ssh -L 8080:127.0.0.1:8080 USER@IP_SERVER` lalu buka `http://localhost:8080`).
2. Untuk membaca kode setup (kode sekali pakai untuk membuka wizard), masuk ke server Linux lewat SSH (misalnya `ssh user@alamat-server`; ganti sesuai akun dan IP server Anda), lalu jalankan perintah berikut:

```bash
sudo cat /var/lib/cendoryx/setup-code.txt
```

Salin kode yang tampil di layar. Berkas kode ini otomatis dihapus setelah wizard setup selesai.

## 2. Langkah wizard setup

1. **Kode setup:** tempel kode yang Anda baca dari berkas `setup-code.txt`.
2. **Organisasi:** isi nama organisasi, lokasi (*site*) pertama, zona waktu (misalnya `Asia/Jakarta`), dan nama grup perangkat pertama.
3. **Admin pertama:** isi nama lengkap, email (dipakai untuk masuk dashboard), kata sandi (**minimal 12 karakter**), lalu ulangi kata sandi.
4. **2FA (opsional, bisa dinyalakan sekarang):** centang **Nyalakan login dua faktor sekarang**. Kode QR akan tampil di layar (lihat bagian 3).
5. **Alamat:** (bisa diubah nanti di **Pengaturan**, **Server**, lalu **Jaringan**, walau layar wizard masih menyebut "Pengaturan → Jaringan") isi URL dashboard (misalnya `https://mdm.perusahaan.com`) dan alamat perangkat dalam format `host:port` (misalnya `mdm-agent.perusahaan.com:8443`). Alamat perangkat **tidak boleh** memakai `localhost`. Alamat perangkat boleh dikosongkan dan diisi nanti, tetapi HP baru bisa ditambahkan sesudah alamat itu terisi.
6. **Periksa** ringkasan isian Anda, lalu klik **Selesaikan setup**. Kode 6 digit 2FA baru diperiksa pada langkah terakhir ini; bila muncul "Kode 6 digit tidak cocok" karena lewat sekitar 30 detik, kembali ke langkah 2FA, ketik kode terbaru, lalu ulangi.
7. Masuk menggunakan akun administrator baru tersebut. Jika 2FA sudah dinyalakan, sistem akan meminta kode 6 digit setelah kata sandi.

## 3. Menyiapkan 2FA dengan kode QR

Di layar tampil kotak kode QR di sebelah kiri, teks **secret** (kunci cadangan) di sebelah kanan, dan kolom **Kode 6 digit saat ini**.

1. Buka aplikasi autentikator di ponsel Anda (Google Authenticator, Microsoft Authenticator, atau aplikasi TOTP sejenis).
2. Pilih **Scan QR code** / **Pindai kode QR**, lalu arahkan kamera ke kode QR di layar komputer.
3. Jika kamera tidak dapat membaca layar (misalnya melalui koneksi layar jarak jauh atau QR terlihat buram), pilih **Enter setup key** / **Masukkan kunci secara manual**, lalu ketik teks **secret** yang tampil di samping atau bawah kode QR.
4. Aplikasi akan menampilkan entri `Cendoryx (<email>)` dengan kode 6 digit yang berganti setiap 30 detik. Ketik kode tersebut ke kolom **Kode 6 digit saat ini**, lalu lanjutkan atau simpan.

Catatan penting:
- Kode QR berisi tautan `otpauth://` yang sama dengan teks *secret*. Kode QR dibuat langsung di dalam peramban (*offline*, tanpa internet), sehingga tetap berfungsi di server tertutup.
- Jam ponsel dan jam server harus akurat karena kode hanya cocok dalam rentang sekitar 30 detik. Jika kode selalu ditolak, sinkronkan tanggal dan waktu otomatis pada ponsel Anda.
- **Simpan teks secret di tempat aman** (di luar server dan bukan di formulir instalasi) sebagai cadangan bila ponsel hilang.

## 4. Mengaktifkan atau menonaktifkan 2FA setelah setup

Autentikasi dua faktor bersifat pilihan (*opt-in*) bagi admin MDM; setiap akun mengaturnya sendiri. Buka menu **Pengaturan**, pilih **Organisasi**, lalu cari kartu **Autentikasi dua faktor**:

- **Aktifkan 2FA:** masukkan kata sandi saat ini, tunggu kode QR dan teks *secret* muncul, pindai dengan ponsel, masukkan kode 6 digit, lalu konfirmasi. Sesi Anda akan diakhiri dan Anda diminta masuk ulang menggunakan kode 6 digit.
- **Nonaktifkan 2FA:** masukkan kata sandi saat ini untuk konfirmasi. Sesi Anda juga akan diakhiri setelah perubahan.

## 5. Cara memastikan berhasil

- Saat masuk ulang, sistem meminta kode 6 digit (bila 2FA diaktifkan).
- Kartu **Autentikasi dua faktor** di **Pengaturan**, **Organisasi** menampilkan status **Aktif**.
- Perintah `curl -fsS http://127.0.0.1:8080/readyz` berhasil tanpa pesan kesalahan (kode HTTP `200`).

## 6. Jika mengalami kegagalan

| Gejala | Tindakan |
|---|---|
| Kode setup ditolak | Pastikan Anda membaca isi berkas terbaru; kode bersifat sekali pakai dan hilang setelah setup selesai. Muat ulang halaman login jika perlu. |
| Kode QR tidak terbaca kamera | Perbesar tampilan peramban, atau ketik teks **secret** secara manual di aplikasi autentikator. |
| Kode 6 digit selalu ditolak | Periksa jam ponsel dan server, tunggu kode baru muncul, dan pastikan teks *secret* disalin utuh. |
| Lupa kata sandi admin | Pulihkan server dari berkas cadangan mengikuti `../../00-Panduan/91-Rollback-dan-Pemulihan.md`, atau hubungi vendor. |

## 7. Rollback

Mengaktifkan 2FA tidak mengubah data perangkat; Anda cukup mematikannya dari kartu yang sama bila diperlukan. Jika akun terkunci total, pulihkan dari cadangan pra-perubahan atau hubungi vendor.
