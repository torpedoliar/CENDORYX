# Mulai cepat: dari License Server kosong sampai HP pertama terdaftar

Panduan ini untuk orang yang baru pertama kali menyiapkan Cendoryx. Hasil akhirnya: satu HP Android terdaftar dan bisa dikelola. Ada dua program yang Anda pakai:

- **License Server**: dipakai penjual lisensi untuk mencatat pelanggan dan memberi lisensi.
- **MDM**: dipakai pelanggan untuk mengelola HP. **Jatah perangkat** adalah jumlah HP yang boleh dikelola.

Siapkan:

- License Server dan MDM sudah terpasang (lihat `00-MULAI-DI-SINI.md`), dan wizard awal MDM sudah selesai.
- Alamat HTTPS License Server dan alamat HTTPS MDM yang bisa dibuka dari HP. Minta keduanya dari tim jaringan.
- Aplikasi pengaman di ponsel Anda, misalnya Google Authenticator atau Microsoft Authenticator.
- Satu HP Android yang boleh direset pabrik, dan berkas `cendoryx-agent-0.4.0.apk` dari folder `01-INSTALLER/Agent/Android/`.

Buka semua alamat dengan Chrome atau Edge di komputer.

## A. Siapkan License Server (sekali saja)

1. Buka alamat License Server. Halaman **Setup awal License Server** tampil. Isi **Kode setup (sekali pakai)**, lalu tekan **Periksa kode setup**. Kode ini ada di berkas `setup-code.txt` di server; cara membacanya ada di panduan pemasangan pada folder `20-License-Server/`.
2. Di **Langkah 1 Akun Pemilik**, isi **Email Pemilik**, **Nama Anda**, dan kata sandi minimal 12 karakter. Pindai kode QR dengan aplikasi pengaman, lalu ketik kode 6 angka yang tampil.
3. Isi **Alamat publik License Server** dengan alamat yang diawali `https://`. Tanpa alamat ini, Kode Koneksi tidak bisa dibuat.
4. Di **Langkah 2 Paket pemulihan**, isi frasa sandi minimal 12 karakter, lalu tekan **Unduh paket pemulihan**. Simpan berkasnya di luar server dan catat frasa sandinya di tempat terpisah. Tanpa keduanya, server tidak bisa dipulihkan bila komputernya rusak.
5. Tekan **Selesaikan setup**, lalu masuk dengan email, kata sandi, dan kode 6 angka. Satu kode hanya bisa dipakai sekali; bila ditolak, tunggu kode berikutnya.

Di **Beranda**, kotak **Lengkapi nanti** hanya berisi **Jadwal backup**. Tekan **Atur** bila ingin memasangnya sekarang. Isian email dan Telegram di License Server belum mengirim pemberitahuan apa pun.

## B. Sambungkan MDM

6. Di License Server, buka **Pelanggan**, tekan **Tambah Pelanggan**, isi **Nama pelanggan**, lalu **Simpan Pelanggan**. Klik nama pelanggan itu.
7. Tekan **Buat Kode Koneksi**, lalu sekali lagi **Buat Kode Koneksi** di jendela yang muncul. Tekan **Salin Kode Koneksi**. Kode berlaku 30 menit, hanya sekali pakai, dan tidak tampil lagi setelah jendela ditutup.
8. Kirim kode itu ke admin MDM lewat jalur yang Anda percaya, misalnya chat kerja yang sudah dikenal. Siapa pun yang memegangnya bisa menyambungkan server atas nama pelanggan ini.
9. Di MDM, masuk, lalu buka **Pengaturan** dan pilih **Lisensi**. Tempel di kolom **Kode Koneksi**, lalu tekan **Periksa kode**.
10. Periksa **Alamat License Server** yang tampil. Bila benar milik penjual Anda, centang pernyataan di bawahnya, lalu tekan **Ya, sambungkan**. Bila alamatnya tidak Anda kenal, tekan **Bukan, batal**.

Hasil yang benar: MDM menampilkan **Menunggu lisensi**.

## C. Beri lisensi

11. Di License Server, muat ulang halaman pelanggan (tekan `F5`). Server baru tampil dengan status **Belum terbit**. Tekan **Beri lisensi** di baris itu.
12. Isi **Jatah perangkat**, **Edisi**, dan **Masa berlaku**. Jenis **Baru** sudah terpilih. Tabel **Yang akan terjadi** muncul sendiri; bandingkan kolom **Sekarang** dengan **Sesudah**.
13. Isi **Kata sandi Anda** dan **Kode 6 angka dari aplikasi pengaman**, lalu tekan **Beri lisensi**. Bila muncul pesan untuk menekan sekali lagi, periksa ringkasan, lalu tekan lagi.
14. Di MDM, tekan **Periksa lagi**. Hasil yang benar: **Lisensi aktif**.

## D. Tambah HP (4 langkah)

15. Di MDM, tekan **Tambah HP pertama** (atau buka **Perangkat**, lalu **Tambah HP**).
16. **Cek syarat.** Biarkan **Android** terpilih. Semua baris harus **Siap**. Bila **APK agent** masih **Kurang**, tekan **Siapkan APK**, pilih `cendoryx-agent-0.4.0.apk` pada **File APK agent**, tekan **Unggah**, lalu **Kembali ke panduan Tambah HP** dan **Periksa ulang**. Baris lain punya tombol perbaikannya sendiri. Bila alamat server yang kurang, minta bantuan tim jaringan. Setelah itu tekan **Lanjut**.
17. **Pilih perangkat.** Pilih grup pada **Masuk ke grup**. Nama Wi-Fi boleh diisi agar HP tersambung otomatis. Tekan **Tampilkan petunjuk**.
18. **Sambungkan.** Kode QR tampil.

    Peringatan: reset pabrik menghapus semua isi HP. Pindahkan dulu data yang masih diperlukan.

    Di HP: reset pabrik sampai muncul layar Selamat datang, ketuk layar itu 6 kali di tempat yang sama, arahkan kamera ke kode QR, lalu tunggu sampai aplikasi selesai dipasang.
19. **Selesai.** Halaman memeriksa sendiri; bila lama, tekan **Periksa status**. Langkah ini hanya terbuka setelah HP benar-benar terdaftar, lalu HP bisa dilihat lewat **Lihat perangkat**.

## Bila tidak lancar

| Yang terjadi | Yang dilakukan |
|---|---|
| Tombol di jendela Kode Koneksi tertulis **Buat kode registrasi saja (isi manual)** | Alamat publik belum diisi atau bukan `https`. Buka **Pengaturan**, pilih **Server & pemberitahuan**, isi alamatnya, lalu simpan. |
| MDM tidak punya kolom **Kode Koneksi** | MDM masih versi lama. Di License Server, buka **Lanjutan: isi manual di MDM** pada jendela kode, lalu isikan tiga nilainya di MDM. |
| Kode ditolak | Kode sudah dipakai atau lewat 30 menit. Buat kode baru. |
| MDM tidak bisa menjangkau License Server | Pakai lisensi tanpa internet: `00-Panduan/Operasional-Lisensi.md`, bagian "Jaringan terputus atau tanpa internet". |
| Masalah lain | `00-Panduan/90-Masalah-Umum.md` |
