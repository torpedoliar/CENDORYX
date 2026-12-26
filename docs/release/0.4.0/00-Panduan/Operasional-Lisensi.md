# Panduan operasional lisensi (0.4.0)

Panduan ini untuk operator **License Server** dan admin **MDM** yang mengurus lisensi sehari-hari. Isinya jadwal pemeriksaan otomatis, tindakan saat lisensi dibatalkan atau habis, pasang ulang, pemulihan database, lisensi tanpa internet, dan aturan paket bertumpuk. Siapkan akun License Server (dengan aplikasi pengaman di ponsel) dan akun admin MDM.

Dua istilah yang sering muncul: **jatah perangkat** adalah jumlah HP yang boleh dikelola, dan **sidik jari** adalah deretan huruf dan angka penanda kunci, seperti sidik jari orang.

Jangan membagikan frasa sandi paket pemulihan, kunci, atau berkas lisensi secara terbuka. Cocokkan sidik jari lewat jalur terpisah yang Anda percaya, misalnya telepon, bukan email biasa.

## 1. Alur biasa

1. Di License Server, buka halaman pelanggan, lalu tekan **Buat Kode Koneksi**.
2. Di MDM, buka **Pengaturan**, pilih **Lisensi**, tempel kode di **Kode Koneksi**, tekan **Periksa kode**, lalu **Ya, sambungkan**.
3. Di License Server, tekan **Beri lisensi** pada baris server itu.
4. Di MDM, tekan **Periksa lagi**.

Rincian tiap layar ada di [Alur lisensi lengkap](Alur-Lisensi-Lengkap.md). Bila MDM tidak bisa menjangkau License Server, lihat bagian 3G.

## 2. Jadwal pemeriksaan

MDM yang menghubungi License Server; License Server tidak pernah mengirim sendiri.

| Keadaan MDM | Jadwal pemeriksaan otomatis |
|---|---|
| Lisensi aktif | tiap 24 jam |
| Menunggu lisensi atau dicabut | tiap 15 menit; membuka halaman **Lisensi** juga memeriksa bila percobaan terakhir sudah lewat 1 menit |
| License Server tidak terjangkau atau ditolak | tiap 1 jam |

Untuk memeriksa sekarang juga, tekan **Periksa sekarang** (atau **Periksa lagi** saat menunggu lisensi) di halaman **Lisensi** MDM. Jeda antar penekanan minimal 10 detik.

**Masa tenggang** (waktu tambahan setelah tanggal habis) hanya berlaku untuk lisensi format lama (v2), yaitu 14 hari. Ini terjadi pada MDM sebelum 0.3.0, atau MDM 0.3.0 ke atas yang masih tersambung ke License Server 0.2.9. Paket format baru (v3, MDM 0.3.0 ke atas) tidak punya masa tenggang: begitu lewat tanggalnya, paket tidak dihitung.

MDM juga menolak lisensi yang tanggal terbitnya lebih lama daripada yang sudah terpasang.

## 3. Tindakan menurut keadaan

### A. Lisensi dibatalkan

Di License Server, membatalkan lisensi dilakukan dengan tombol **Batalkan** pada paket (klik server, pilih tab **Lisensi**). Anda diminta alasan, kata sandi, dan kode 6 angka. **Pembatalan tidak bisa diurungkan.** Sebelum Anda membatalkan atau menurunkan paket, jendela konfirmasi menyebut akibatnya: edisi, jumlah HP, dan fitur yang akan terkunci. Baca dulu.

<!-- MENUNGGU-UJI-AKHIR: dialog batal dan turun paket -->

Akibatnya di MDM:

- MDM 0.3.0 ke atas: bila masih ada paket lain, jatah berkurang. Bila semua paket dibatalkan, status menjadi **Kedaluwarsa** dan dashboard hanya bisa dibaca.
- MDM sebelum 0.3.0: status menjadi **Dicabut** dan dashboard hanya bisa dibaca.

HP yang sudah terdaftar tetap terhubung, tetapi HP baru tidak bisa ditambah. Untuk memulihkan:

1. Di License Server, tekan **Beri lisensi** pada server itu, pilih jenis **Baru**, lalu selesaikan.
2. Di MDM, tekan **Periksa sekarang**, atau tunggu paling lama 15 menit (bila dicabut) atau 24 jam (bila tidak).

Bila paket Anda habis pada tanggal berbeda-beda, tanggal yang tampil adalah milik paket yang habis **paling dulu**. License Server dan MDM menyebutnya, jadi perpanjangan paket lain tidak berarti gagal.

<!-- MENUNGGU-UJI-AKHIR: tanggal berakhir gabungan -->

### B. MDM dipasang ulang atau dipindah ke komputer lain

- Bila data MDM lama ikut dipindah, identitasnya sama dan tidak perlu apa-apa.
- Bila dipasang dari awal, buat **Kode Koneksi** baru di halaman pelanggan dan tempel di MDM baru. MDM itu muncul sebagai server baru; beri lisensi untuk server tersebut.
- Bila MDM menolak dengan pesan bahwa server sudah terdaftar dengan kunci atau pelanggan berbeda, ikuti bagian 3F.

### C. Kunci tidak cocok

- **Kunci License Server tidak dipercaya** (pesan menyebut "tidak dipercaya" atau `untrusted_authority`): License Server dipasang ulang tanpa paket pemulihan, atau paket MDM bukan paket resmi. Pulihkan License Server dengan paket pemulihan yang benar. Jangan membuat kunci baru.
- **Kunci MDM berbeda** dari yang tercatat (`key_mismatch`): ikuti bagian 3F.

### D. Lisensi habis

MDM menampilkan **Kedaluwarsa** dan dashboard hanya bisa dibaca (MDM sebelum 0.3.0 baru terkunci setelah masa tenggang 14 hari).

1. Di License Server, buka halaman pelanggan, klik server itu, pilih tab **Lisensi**, lalu tekan **Perpanjang** pada paket **Utama**. Untuk server lama (MDM sebelum 0.3.0), tekan **Beri lisensi** dan pilih **Perpanjang**.
2. Isi **Tambah masa berlaku**, periksa ringkasan, masukkan kata sandi dan kode, lalu tekan **Beri lisensi**. Paket yang sudah habis dihitung lagi mulai saat ini.
3. Di MDM, tekan **Periksa sekarang**.

**Uji coba 1 bulan** hanya bisa dipakai sekali untuk server yang belum pernah berlisensi.

### E. Memulihkan database License Server

Dilakukan saat komputer License Server diganti atau rusak. Anda memerlukan cadangan database dan **Paket Pemulihan Terenkripsi** beserta frasa sandinya. Langkah pemulihan programnya ada di [Rollback dan pemulihan](91-Rollback-dan-Pemulihan.md).

Bila kunci License Server tetap sama, semua MDM yang sudah tersambung lanjut memeriksa sendiri. Bila License Server dipasang dengan kunci baru, MDM lama menolaknya; jangan lakukan itu.

**MDM tanpa internet setelah database hilang atau dipulihkan (MDM 0.3.0 ke atas).** Bila pelanggan tidak butuh perubahan apa pun, jangan membuat file apa pun: lisensi yang terpasang tetap berlaku.

1. Perbarui License Server ke 0.4.0 dulu. Perbaikan ini ada di License Server; MDM tidak perlu diperbarui.
2. Pastikan jam License Server benar. MDM menolak file yang tanggalnya lebih dari 5 menit di depan jam MDM.
3. Minta pelanggan mengunduh **file permintaan baru** dari MDM (**Pengaturan**, **Lisensi**, **Mode offline…**, **Unduh permintaan offline**).
4. Di License Server, tekan **Beri lisensi**, pilih pelanggan itu, lalu **Tanpa internet (pakai file)**. Bila servernya sudah pernah tersambung, tombol ini ada di dalam **Cara lain**.
5. Pilih **Pelanggan**, masukkan **File permintaan lisensi dari MDM**, isi formulir sesuai keadaan di bawah, lalu tekan **Periksa isian**. Belum ada yang ditandatangani. Baca kalimat pertama di layar.

**Keadaan A, "Server ini BELUM tercatat"** (biasanya database kosong):

- Isi **total** jatah semua paket dan edisi tertinggi menurut kontrak. Durasi dihitung dari hari ini, jadi isi bulan sampai akhir kontrak.
- Sebelum melanjutkan, cocokkan sidik jari kunci MDM lewat jalur terpisah. File pertama yang dibuat mengikat kunci itu.
- File ini menggantikan seluruh paket di MDM.

**Keadaan B, "Server ini sudah tercatat"** (biasanya database dari cadangan lama):

- **Jangan isi total.** Isian hanya mengubah paket utama. Isi jatah paket utama saja, yaitu total kontrak dikurangi tambahan jatah yang tertulis di layar. Contoh: tercatat utama 40 dan tambahan 10, kontrak 50, isi **40**. Mengisi 50 menghasilkan 60.
- Isi edisi paket utama. Paket tambahan edisi tetap berlaku.
- **Durasi (bulan)** ditambahkan ke sisa masa paket utama. Isian bawaannya 12 dan minimal 1, jadi membuat file selalu memperpanjang.
- Cocokkan **Setelah file dibuat** dengan kontrak dan halaman **Lisensi** di MDM pelanggan. Bila MDM punya paket yang tidak tertulis di **Tercatat sekarang**, jangan buat file dulu. Terbitkan ulang paket itu lewat **Beri lisensi** pada server tersebut, lalu tekan **Periksa isian** lagi. Tanpa itu, paket tersebut terhapus dari MDM.
- Bila layar menyebut paket utama **diganti** (misalnya pindah antara berjangka dan permanen), durasi dihitung dari hari ini.

Selesai: bila hasilnya sesuai, isi **Kata sandi Anda** dan **Kode 6 angka dari aplikasi pengaman**, centang persetujuan bila jatah atau edisi turun, lalu tekan **Beri lisensi (buat file)**. Tekan **Unduh lisensi** dan serahkan berkasnya ke pelanggan. Bila layar menyebut format lama (v2), file permintaan itu berasal dari MDM sebelum 0.3.0; unduh ulang dari MDM yang benar. Jangan memakai kode aktivasi untuk MDM yang sudah berformat v3.

### F. Ganti identitas server

Dipakai bila kunci identitas MDM hilang atau dibuat ulang, atau server dipindah ke pelanggan lain. Hanya akun **Pemilik**.

1. Di License Server, buka halaman pelanggan, klik server itu, lalu buka **Lanjutan** dan pilih **Ganti identitas server…**.
2. Pilih **Pelanggan**, masukkan file permintaan lisensi yang baru dari MDM pada **File permintaan lisensi baru (opsional)**, dan tulis **Alasan**. Cocokkan sidik jari kunci yang baru dengan yang tampil di MDM. Isi kata sandi dan kode 6 angka, centang persetujuan, lalu tekan **Ganti identitas server**.
3. Beri lisensi untuk server itu, lalu tekan **Periksa sekarang** di MDM. Lisensi lama tidak berlaku untuk identitas baru.

### G. Jaringan terputus atau tanpa internet

**Gangguan sementara:** minta tim jaringan memperbaiki rute, DNS, atau sertifikat ke License Server. Lisensi aktif tetap berlaku sampai tanggal habisnya.

**MDM memang tidak pernah online:**

1. Di MDM, buka **Pengaturan**, **Lisensi**. Buka **Cara lain**, lalu **Mode offline…** (atau **Tidak ada jaringan? Gunakan mode offline (unggah berkas)** bila belum tersambung). Tekan **Unduh permintaan offline**.
2. Pindahkan berkas itu ke komputer yang bisa membuka License Server.
3. Di License Server, tekan **Beri lisensi**, pilih pelanggan, lalu **Tanpa internet (pakai file)** (di dalam **Cara lain** bila server sudah pernah tersambung). Pilih **Pelanggan**, masukkan berkas permintaan, isi jatah, edisi, jenis, dan durasi.
4. **Klik pertama:** tekan **Periksa isian**. Tampil **Periksa sebelum membuat file**. Bandingkan bagian **Setelah file dibuat** dengan yang Anda maksud.
5. **Klik kedua:** isi **Kata sandi Anda** dan kode 6 angka, centang persetujuan bila jatah atau edisi turun, lalu tekan **Beri lisensi (buat file)**. Tekan **Unduh lisensi**.
6. Di MDM, buka jendela mode offline tadi, tekan **Unggah berkas lisensi bertanda tangan digital**, lalu pilih berkas itu. Bila MDM sebelumnya tersambung ke License Server, muncul pertanyaan **Alihkan ke mode lisensi offline?**; tekan **Konfirmasi**. Setelah itu MDM tidak lagi memeriksa sendiri. Ini juga berlaku bila isi berkas sama dengan lisensi yang sudah terpasang.

**MDM bermode offline yang kini punya jaringan:** di halaman **Lisensi**, tekan **Hubungkan ke License Server**, lalu tempel **Kode Koneksi**.

<!-- MENUNGGU-UJI-AKHIR: Kode Koneksi dari mode offline -->

**Tanpa Kode Koneksi:** MDM yang bisa menjangkau License Server juga bisa memakai **kode aktivasi** (**Beri lisensi**, **Cara lain**, **Buat kode aktivasi**; di MDM **Punya kode aktivasi? Aktifkan dengan kode**). Kode ini ditolak oleh MDM yang sudah berlisensi v3.

## 4. Paket bertumpuk (format v3)

Sejak 0.3.0, satu server MDM memegang satu set lisensi bernomor urut yang bisa berisi beberapa paket.

| Hal | Aturan |
|---|---|
| Jenis paket | **Utama**, **Tambahan jatah**, **Tambahan edisi**, **Uji coba** |
| Total jatah dan edisi | dihitung dari semua paket yang masih berlaku |
| Menambah jatah atau edisi | **Beri lisensi**, jenis **Tambah jatah perangkat** atau **Tambah edisi**; butuh paket utama yang aktif |
| Perpanjang | pilih paket, tambah masa berlaku; boleh sekaligus mengubah jatah atau edisi. Penurunan harus dicentang |
| Batalkan | per paket; langsung berlaku saat MDM menerimanya |
| Masa tenggang | tidak ada; bila paket utama habis, dashboard hanya bisa dibaca |
| HP melebihi jatah | dashboard hanya bisa dibaca (melepas HP tetap boleh) sampai jatah ditambah atau HP dilepas |
| Pengingat | muncul di dashboard 60, 30, 14, 7, dan 1 hari sebelum habis serta pada hari habis |

MDM sebelum 0.3.0 hanya bisa menerima satu paket. License Server menolak paket kedua untuk server seperti itu.

Saat MDM diperbarui dari versi sebelum 0.3.0, lisensi v2 langsung dikonversi ke v3 dan sisa masa tenggang hangus. Baca `../40-Update/Migrasi-Lisensi-0.4.0.md` sebelum memperbarui.

## Dokumen terkait

- [Alur lisensi lengkap](Alur-Lisensi-Lengkap.md)
- [Memahami kunci dan paket pemulihan](Memahami-Kunci.md)
- [Rollback dan pemulihan](91-Rollback-dan-Pemulihan.md)
- [Masalah umum](90-Masalah-Umum.md)
