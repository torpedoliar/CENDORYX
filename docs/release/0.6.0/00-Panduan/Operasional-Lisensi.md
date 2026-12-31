# Panduan operasional lisensi (0.6.0)

Panduan ini untuk staf penjualan, operator **License Server**, dan admin **MDM** yang mengurus lisensi sehari-hari. Anda akan tahu cara membaca status data di License Server, mengisi kontak bantuan pelanggan, memakai lonceng **Notifikasi**, serta menangani lisensi yang habis, dibatalkan, atau berjalan tanpa internet.

Perubahan rilis dan status uji ada di [Catatan rilis 0.6.0](../40-Update/Temuan-Update-0.6.0.md). Untuk rincian perpindahan menu sejak versi lama, buka [Menu lama ke menu baru](Menu-Lama-ke-Baru.md).

## 1. Tampilan License Server di 0.6.0

- **Kontak bantuan per pelanggan.** Pada formulir pelanggan (menu **Pelanggan**), tersedia dua isian baru: **Kontak bantuan: nama** (maksimal 100 huruf) dan **Kontak bantuan: telepon** (maksimal 40 huruf). Isian ini terpisah dari **Nama kontak** dan **Email kontak** milik pelanggan, dan tampil di layar pembaruan dashboard MDM mereka. Jika dibiarkan kosong, MDM hanya menulis "penyedia layanan Anda".
- **Cari dengan nomor pemasangan.** Kotak pencarian pelanggan kini mengenali **nomor pemasangan** berformat `CDX-XXXX-XXXX` yang dibacakan pelanggan lewat telepon.
- **Pemberitahuan pembaruan gagal.** Bila server MDM pelanggan mengirim laporan pembaruan gagal, muncul notifikasi baru di lonceng **Notifikasi** dengan pesan **Server belum memakai versi baru. Hubungi pelanggan.** (Belum tampil di ringkasan **Beranda**; hanya di lonceng.)
- **Catatan rilis terstruktur.** Saat menandatangani rilis, penyedia dapat menyertakan catatan `[id]` dan `[en]` serta penanda keamanan (`-security`). Lihat [Memahami manifest dan tanda tangan](../50-Manifest/70-Memahami-Manifest-dan-Tanda-Tangan.md).
- **Status waktu data.** Di pojok kiri atas (atau di baris akun pada layar sempit), tampil tulisan **Data dimuat** diikuti jam dan menit (misalnya `Data dimuat 09:15`). Angka ini menunjukkan kapan data terakhir berhasil diambil dari server. Jika muncul **Belum bisa diperiksa**, periksa sambungan lalu muat ulang halaman.
- **Beranda dikelompokkan.** Daftar masalah di **Beranda** dikelompokkan agar lebih cepat dibaca. Server berlisensi format baru (v3) yang lisensinya sudah habis kini juga muncul di **Beranda**.
- **Tombol Backup.** Tombol **Backup Sekarang** berada di menu **Pengaturan**, lalu **Backup** (khusus akun Pemilik).
- **Lonceng Notifikasi.** Ikon lonceng berada di pojok kanan atas, tepat di samping kolom pencarian.

## 2. Notifikasi (lonceng di kanan atas License Server)

Angka merah di ikon lonceng menunjukkan jumlah kelompok notifikasi yang belum Anda baca. Tanda `?` berarti data belum bisa diperiksa.

### Arti kartu notifikasi

Setiap jenis masalah dikelompokkan menjadi satu kartu. Jadi, bila ada beberapa pelanggan dengan lisensi segera habis, semuanya tampil dalam satu kartu agar daftar tetap ringkas.

- **Titik biru di sisi kiri kartu** menandakan kartu belum Anda baca.
- **Judul dan rincian** menyebut jenis masalahnya, misalnya lisensi sudah habis, lisensi segera habis, lisensi belum diambil, identitas ganda, server terputus, tugas gagal, tugas tidak jalan, Kode Koneksi kedaluwarsa, pelanggan belum punya server MDM, backup server lisensi gagal, atau pembaruan server lisensi gagal.
- **Label Kritis** menandai masalah mendesak yang perlu segera ditindaklanjuti.
- **Label kategori** menunjukkan asal masalah: **Lisensi**, **Server pelanggan**, **Pelanggan**, atau **Server lisensi**.
- **Tombol tujuan** membuka halaman yang relevan: **Buka pelanggan**, **Lihat pelanggan**, **Lihat lisensi**, **Lihat kode**, **Buka Backup**, **Buka Pembaruan**, atau **Buka Beranda**. Halaman **Backup** dan **Pembaruan** hanya bisa dibuka oleh akun **Pemilik**.

### Menggunakan kotak hitungan dan tab

1. Klik ikon lonceng **Notifikasi** di pojok kanan atas.
2. Di bagian atas panel terdapat tiga kotak ringkasan: **perlu tindakan**, **server pelanggan**, dan **lisensi**. Klik salah satu untuk menyaring daftar.
3. Di bawahnya terdapat tab **Semua**, **Perlu tindakan**, **Lisensi**, **Server pelanggan**, dan **Server lisensi** (khusus **Pemilik**).
4. Untuk mencari nama pelanggan atau jenis masalah, klik tombol **Cari notifikasi** lalu ketik kata kunci.
5. Untuk melihat masalah yang sudah selesai, klik **Lihat yang sudah selesai (7 hari)** di bawah panel. Tab **Perlu tindakan** disembunyikan di tampilan selesai. Klik **Kembali ke yang masih berlaku** untuk kembali.

### Status dibaca

- Klik satu kartu untuk membuka halamannya sekaligus menandainya **dibaca**.
- Klik tombol **Tandai semua dibaca** untuk menandai semua kelompok aktif yang tampil sebagai **dibaca**.
- Status **dibaca** disimpan untuk akun Anda sendiri. Operator lain tetap melihat status bacanya sendiri.

### Bedanya dibaca dengan Konfirmasi

- Di **License Server**, tidak ada tombol **Konfirmasi** seperti di MDM. Menandai **dibaca** hanya berarti Anda sudah melihat pemberitahuannya. Kartu baru hilang dari daftar aktif setelah penyebab masalahnya selesai (misalnya lisensi diperpanjang atau backup berhasil).
- Di **MDM**, tombol **Konfirmasi** ada di menu **Beranda**, lalu **Semua peringatan**. Tombol itu mengubah status peringatan menjadi **Dikonfirmasi** dan mencatatnya di riwayat aktivitas. Lihat penjelasan lengkapnya di [Mengelola HP sehari-hari](95-Mengelola-HP-Sehari-hari.md).

## 3. Alur biasa menghubungkan lisensi

1. Di License Server, buka halaman pelanggan, lalu tekan **Buat Kode Koneksi**.
2. Di MDM, buka **Pengaturan**, pilih **Lisensi**, tempel kode di **Kode Koneksi**, tekan **Periksa kode**, lalu **Ya, sambungkan**.
3. Di License Server, tekan **Beri lisensi** pada baris server itu.
4. Di MDM, tekan **Periksa lagi**.

Rincian tiap layar ada di [Alur lisensi lengkap](Alur-Lisensi-Lengkap.md).

## 4. Jadwal pemeriksaan otomatis

MDM yang menghubungi License Server; License Server tidak pernah mengirim sendiri.

| Keadaan MDM | Jadwal pemeriksaan otomatis |
|---|---|
| Lisensi aktif | tiap 24 jam |
| Menunggu lisensi atau dicabut | tiap 15 menit; membuka halaman **Lisensi** juga memeriksa bila sudah lewat 1 menit |
| License Server tidak terjangkau atau ditolak | tiap 1 jam |

Untuk memeriksa langsung, tekan **Periksa sekarang** (atau **Periksa lagi** saat menunggu lisensi) di halaman **Lisensi** MDM. Jeda antar penekanan minimal 10 detik.

**Masa tenggang** 14 hari hanya berlaku untuk lisensi format lama (v2). Paket format baru (v3) tidak punya masa tenggang: begitu lewat tanggalnya, paket tidak dihitung lagi.

## 5. Tindakan yang sering dilakukan

### A. Memperpanjang lisensi yang habis

1. Di License Server, buka halaman pelanggan, klik server itu, pilih tab **Lisensi**, lalu tekan **Perpanjang** pada paket **Utama**.
2. Isi **Tambah masa berlaku**, periksa ringkasan, masukkan kata sandi dan kode 6 angka, lalu tekan **Beri lisensi**.
3. Di MDM, tekan **Periksa sekarang**.

### B. Membatalkan lisensi

Di halaman server pelanggan, pilih tab **Lisensi**, lalu tekan **Batalkan** pada paket yang ingin dibatalkan. Anda diminta alasan, kata sandi, dan kode 6 angka. **Pembatalan tidak bisa diurungkan.** Baca jendela konfirmasi sebelum menyetujui.

Bila masih ada paket lain yang aktif, jatah berkurang. Bila semua paket dibatalkan, dashboard MDM menjadi hanya bisa dibaca dan HP baru tidak bisa ditambah.

### C. Lisensi tanpa internet (offline)

1. Di MDM, buka **Pengaturan**, lalu **Lisensi**. Buka **Cara lain**, pilih **Tidak ada jaringan? Gunakan mode offline (unggah berkas)**, lalu tekan **Unduh permintaan offline**.
2. Di License Server, tekan **Beri lisensi**, pilih pelanggan, lalu **Tanpa internet (pakai file)** (ada di dalam **Cara lain** bila server sudah pernah tersambung).
3. Masukkan file permintaan, isi jatah, edisi, jenis, dan durasi, lalu tekan **Periksa isian**.
4. Periksa ringkasan **Setelah file dibuat**. Jika sudah sesuai, isi **Kata sandi Anda** dan **Kode 6 angka dari aplikasi pengaman**, lalu tekan **Beri lisensi (buat file)** dan **Unduh lisensi**.
5. Di MDM, unggah berkas itu lewat **Unggah berkas lisensi bertanda tangan digital**. Bila muncul pertanyaan **Alihkan ke mode lisensi offline?**, tekan **Konfirmasi**.

Jika database License Server baru dipulihkan dari cadangan lama, perbarui License Server dulu, pastikan jam server benar, lalu minta file permintaan baru dari MDM (**Tidak ada jaringan? Gunakan mode offline (unggah berkas)**, **Unduh permintaan offline**). Pada layar **Periksa isian**, perhatikan apakah tertulis server **BELUM tercatat** (isi total kontrak) atau **sudah tercatat** (isi jatah paket utama saja, bukan total). Langkah pemulihan servernya ada di [Rollback dan pemulihan](91-Rollback-dan-Pemulihan.md).

## 6. Paket bertumpuk (format v3)

| Hal | Aturan |
|---|---|
| Jenis paket | **Utama**, **Tambahan jatah**, **Tambahan edisi**, **Uji coba** |
| Total jatah dan edisi | Dihitung dari semua paket yang masih berlaku |
| Menambah jatah atau edisi | Tekan **Beri lisensi**, pilih **Tambah jatah perangkat** atau **Tambah edisi** (butuh paket utama aktif) |
| Masa tenggang | Tidak ada; bila paket utama habis, dashboard MDM hanya bisa dibaca |
| HP melebihi jatah | Dashboard hanya bisa dibaca (melepas perangkat tetap boleh) sampai jatah ditambah atau HP dilepas |
| Pengingat | Muncul 60, 30, 14, 7, dan 1 hari sebelum habis serta pada hari habis |

## Dokumen terkait

- [Catatan rilis 0.6.0](../40-Update/Temuan-Update-0.6.0.md)
- [Mengelola HP sehari-hari (0.6.0)](95-Mengelola-HP-Sehari-hari.md)
- [Menu lama ke menu baru](Menu-Lama-ke-Baru.md)
- [Alur lisensi lengkap](Alur-Lisensi-Lengkap.md)
- [Memahami kunci dan paket pemulihan](Memahami-Kunci.md)
- [Rollback dan pemulihan](91-Rollback-dan-Pemulihan.md)
- [Masalah umum](90-Masalah-Umum.md)
- [Migrasi lisensi 0.6.0](../40-Update/Migrasi-Lisensi-0.6.0.md)
