# Alur lengkap lisensi: sambungkan, beri, ambil, batalkan, dan periksa

Panduan ini untuk operator **License Server** (penjual lisensi) dan admin **MDM** (pelanggan). Hasil akhirnya: server MDM pelanggan tersambung dan berlisensi. Siapkan akun License Server dengan aplikasi pengaman di ponsel, akun admin MDM, dan alamat HTTPS License Server yang bisa dibuka dari server MDM.

MDM yang selalu mengambil lisensi; License Server tidak pernah mengirim sendiri. Jalur utama lewat internet dengan **Kode Koneksi**. Berkas lisensi hanya dipakai bila MDM tidak bisa menjangkau License Server.

Alur utama dan alur tanpa internet sudah dicoba pada server uji di satu komputer. Keduanya belum dicoba pada dua mesin terpisah lewat jaringan nyata, dan belum dicoba dengan paket rilis melawan License Server vendor (uji memakai program MDM uji dengan kunci uji).

## Istilah

- **Jatah perangkat:** jumlah HP yang boleh dikelola.
- **Kode Koneksi:** satu teks yang berawalan `CDX1.`, berisi alamat License Server, kode sekali pakai, dan sidik jari.
- **Sidik jari:** deretan huruf dan angka penanda kunci License Server.
- **Kode 6 angka:** kode dari aplikasi pengaman di ponsel. Satu kode hanya bisa dipakai sekali.
- **Status penyaluran:** **Belum terbit** (belum ada lisensi), **Belum diambil MDM** (sudah dibuat, menunggu MDM), **Terpasang di MDM** (sudah dipakai), dan **Dibatalkan**.

Terbiasa dengan menu lama? Lihat [Menu lama ke menu baru](Menu-Lama-ke-Baru.md).

## 1. Tambah pelanggan

1. Masuk ke License Server dengan peramban (Chrome atau Edge).
2. Buka **Pelanggan**, tekan **Tambah Pelanggan**, isi **Nama pelanggan**. **Nama kontak**, **Email kontak**, dan **Catatan** boleh kosong. Tekan **Simpan Pelanggan**.
3. Klik nama pelanggan untuk membuka halamannya.

## 2. Buat Kode Koneksi

1. Di halaman pelanggan, tekan **Buat Kode Koneksi**.
2. **Nama server MDM** boleh diisi, misalnya nama pabrik. Masa berlaku bawaan 30 menit; di **Lanjutan** bisa diubah antara 5 sampai 1440 menit.
3. Tekan **Buat Kode Koneksi**, lalu **Salin Kode Koneksi**. Kode hanya tampil sekali.
4. Kirim lewat jalur yang Anda percaya, misalnya telepon atau chat yang sudah dikenal. Siapa pun yang memegang kode ini bisa menyambungkan server atas nama pelanggan.

Bila tombolnya bertuliskan **Buat kode registrasi saja (isi manual)**, alamat publik License Server belum diisi atau bukan `https`. Isi di **Pengaturan**, **Server & pemberitahuan**, lalu buat ulang.

## 3. Sambungkan MDM

1. Masuk ke MDM, buka **Pengaturan**, lalu **Lisensi**.
2. Tempel kode di kolom **Kode Koneksi**, tekan **Periksa kode**.
3. Pada **Cek dulu sebelum tersambung**, periksa **Alamat License Server**. Bila tidak Anda kenal, tekan **Bukan, batal** dan tanyakan ke penjual lewat telepon.
4. Bila benar, centang pernyataannya, lalu tekan **Ya, sambungkan**.
5. MDM menampilkan **Menunggu lisensi**, dan memeriksa sendiri tiap 15 menit.

**Isian manual** (dipakai bila MDM tidak punya kolom Kode Koneksi, misalnya MDM versi lama):

1. Di License Server, pada jendela kode, buka **Lanjutan: isi manual di MDM**. Ada **Alamat**, **Kode registrasi**, dan **Sidik jari server lisensi**.
2. Di MDM, buka **Cara lain**, tekan **Hubungkan ke License Server**, lalu pada tab **Kode registrasi** isi alamat, kode, dan sidik jari, sambil menekan **Lanjut** di tiap langkah. Centang persetujuan, lalu tekan **Hubungkan**. Pada MDM 0.3.0 atau lebih lama, tombol **Hubungkan ke License Server** ada langsung di kartu **Lisensi**.

**Kode aktivasi** adalah jalur lain bagi MDM yang bisa menjangkau License Server. Di License Server, buka **Beri lisensi**, **Cara lain**, **Buat kode aktivasi**, isi jatah, edisi, dan masa berlaku, lalu salin kodenya. **Salin alamat** di layar yang sama menyalin alamat License Server; MDM memerlukan keduanya. Di MDM, buka **Cara lain**, lalu **Punya kode aktivasi? Aktifkan dengan kode**. Kode aktivasi ditolak MDM yang sudah berlisensi format v3, dan lisensi lamanya tidak berubah.

## 4. Beri lisensi

1. Di License Server, muat ulang halaman pelanggan (tombol `F5`). Server baru tampil di kotak **Server MDM** dengan status **Belum terbit**.
2. Tekan **Beri lisensi** di baris server itu. Bisa juga memakai tombol **Beri lisensi** di kanan atas, lalu memilih pelanggan dan server.
3. Pilih jenis. Pilihan yang tidak berlaku tidak ditampilkan; alasannya ada di **Kenapa pilihan lain tidak ada?**

| Jenis | Kapan dipakai |
|---|---|
| **Baru** | lisensi pertama, atau setelah lisensi lama dibatalkan atau habis |
| **Perpanjang** | memperlama masa berlaku; jatah dan edisi bisa disesuaikan |
| **Tambah jatah perangkat** | menambah jumlah HP |
| **Tambah edisi** | menaikkan edisi |
| **Ganti (MDM<0.3.0)** | mengganti lisensi pada MDM lama |
| **Uji coba 1 bulan** | sekali saja, untuk server yang belum pernah berlisensi |

4. Isi **Jatah perangkat**, **Edisi** (Essential, Profesional, atau Enterprise), dan **Masa berlaku**.
5. Periksa tabel **Yang akan terjadi**, yang muncul sendiri. Bandingkan kolom **Sekarang** dengan **Sesudah**. Bila diminta, centang persetujuan penurunan jatah atau edisi.
6. Isi **Kata sandi Anda** dan **Kode 6 angka dari aplikasi pengaman**, lalu tekan **Beri lisensi**. Bila muncul pesan untuk menekan sekali lagi, periksa ringkasan dan tekan lagi.
7. Layar selesai menampilkan status **Belum diambil MDM**, tombol untuk melihat detail server, dan tombol mengunduh berkas.

## 5. MDM mengambil lisensi

- Tekan **Periksa lagi** (atau **Periksa sekarang**) di halaman **Lisensi** MDM, atau tunggu. MDM memeriksa tiap 15 menit saat menunggu lisensi dan tiap 24 jam setelah aktif.
- Hasil yang benar: **Lisensi aktif**, jumlah jatah, edisi, dan masa berlaku sesuai.
- Di License Server, status server berubah menjadi **Terpasang di MDM** dan **Terakhir terhubung** terisi waktu terbaru. Halaman tidak berubah sendiri; muat ulang dengan `F5`.
- MDM menolak lisensi dengan tanda tangan salah, untuk server lain, atau lebih lama daripada yang sudah terpasang. Lisensi lama tetap berlaku.

Setelah aktif, tombol **Tambah HP pertama** membawa Anda ke langkah menambah HP. Lihat [Mulai cepat](../01-MULAI-CEPAT.md).

## 6. Batalkan lisensi

Peringatan: **pembatalan tidak bisa diurungkan.**

1. Di License Server, buka halaman pelanggan, klik server, lalu pilih tab **Lisensi**.
2. Pada paket yang dimaksud, tekan **Batalkan**.
3. Isi **Alasan pembatalan**, **Kata sandi Anda**, dan **Kode 6 angka dari aplikasi pengaman**, centang konfirmasi, lalu tekan **Batalkan lisensi**.

Setelah MDM memeriksa lagi:

- MDM 0.3.0 ke atas: bila ada paket lain, jatah berkurang. Bila tidak ada lagi, status **Kedaluwarsa** dan dashboard hanya bisa dibaca.
- MDM sebelum 0.3.0: status **Dicabut**, dengan alasan dan tanggalnya.
- HP yang sudah terdaftar tetap terhubung. HP baru tidak bisa ditambah sampai ada lisensi baru.

## 7. Halaman Lisensi

Menu **Lisensi** berisi tab **Semua lisensi**, **Segera habis**, dan **Kode**. Daftar bisa dicari dengan nomor lisensi atau nama pelanggan, serta disaring menurut status penyaluran dan masa berlaku. Klik satu baris untuk melihat rinciannya, termasuk **Salin nomor lisensi**, **Unduh berkas lisensi**, dan **Batalkan lisensi…**. Tab **Kode** memuat kode aktivasi.

## 8. Bila MDM tidak bisa menjangkau License Server

1. Di MDM, buka **Pengaturan**, **Lisensi**, **Cara lain**, **Tidak ada jaringan? Gunakan mode offline (unggah berkas)**, lalu **Unduh permintaan offline**.
2. Pindahkan berkas itu ke komputer yang bisa membuka License Server.
3. Di License Server, tekan **Beri lisensi**, pilih pelanggan, lalu **Tanpa internet (pakai file)** (di dalam **Cara lain** bila server sudah pernah tersambung). Pilih pelanggan, masukkan berkas permintaan, lalu isi jatah, edisi, jenis, dan durasi.
4. Tekan **Periksa isian**. Belum ada yang ditandatangani. Baca ringkasannya; untuk server yang sudah tercatat, jatah yang Anda isi hanya untuk paket utama dan bulan ditambahkan ke sisa masanya.
5. Isi kata sandi dan kode 6 angka, centang persetujuan bila turun, lalu tekan **Beri lisensi (buat file)** dan **Unduh lisensi**.
6. Di MDM, unggah berkas itu lewat **Unggah berkas lisensi bertanda tangan digital**.

Untuk server yang databasenya baru dipulihkan, baca dulu bagian 3E pada [Panduan operasional lisensi](Operasional-Lisensi.md).

## 9. Kendala umum

| Yang terjadi | Kemungkinan penyebab | Yang dilakukan |
|---|---|---|
| MDM tetap **Menunggu lisensi** | lisensi belum diberikan untuk server itu | Beri lisensi (bagian 4), lalu tekan **Periksa lagi**. |
| Status **Belum diambil MDM** lama | server MDM mati atau terputus | Lihat **Terakhir terhubung**, lalu tekan **Periksa sekarang** di MDM. |
| MDM tidak bisa menghubungi License Server | alamat, jaringan, atau sertifikat HTTPS bermasalah | Minta tim jaringan memeriksa DNS, firewall, *reverse proxy* (server perantara HTTPS), dan sertifikat. |
| Lisensi ditolak MDM | sidik jari atau kunci tidak cocok, atau berkas lebih lama | Lihat [Memahami kunci](Memahami-Kunci.md), atau beri lisensi baru. |
| MDM **Dicabut** atau **Kedaluwarsa** setelah pembatalan | paket dibatalkan | Beri lisensi baru, lalu tekan **Periksa sekarang**. |
