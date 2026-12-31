# Lisensi saat memperbarui ke 0.6.0: baca sebelum memperbarui

- **Apakah saya perlu dokumen ini?** Ya, untuk operator License Server dan admin MDM yang akan memperbarui ke **0.6.0**. Dari **0.5.0**, **0.4.0**, atau **0.3.0**, format lisensi tidak berubah (baca bagian 1 dan 4). Dari **0.2.9**, baca semuanya.
- **Cadangan wajib:** Simpan **Paket Pemulihan Terenkripsi** License Server di luar server beserta frasa sandinya, dan buat cadangan License Server serta MDM sebelum pembaruan.
- **Berapa layanan yang berhenti:** Dokumen ini tidak menjalankan pembaruan sendiri; lihat dokumen pembaruan yang Anda pakai (`60`, `61`, `62`, atau `63`).
- **Titik di mana masih bisa mundur:** Dari 0.5.0, 0.4.0, dan 0.3.0, format lisensi sama. Dari 0.2.9, begitu MDM 0.6.0 memeriksa ke License Server 0.6.0, lisensi berubah ke format v3; kembali ke 0.2.9 memerlukan pemulihan cadangan di kedua sisi (bagian 7).

## 1. Apa yang berubah untuk lisensi

**Dari 0.5.0 atau 0.4.0:** lisensi yang terpasang tetap berlaku tanpa diubah. Yang baru di 0.6.0:

- **Kontak bantuan per pelanggan** di License Server (**Kontak bantuan: nama** dan **Kontak bantuan: telepon**) dikirim lewat jawaban daftar rilis dan ditampilkan di layar pembaruan MDM (termasuk saat License Server sedang tidak terjangkau).
- **Laporan kegagalan pembaruan** dikirim MDM ke License Server memakai tanda tangan kunci instalasi, tanpa data HP maupun karyawan.
- Pencarian License Server kini mengenali **nomor pemasangan** (`CDX-XXXX-XXXX`) yang dibacakan pelanggan lewat telepon.

**Dari 0.3.0:** selain yang di atas, **Kode Koneksi** menggantikan pengetikan alamat, kode, dan sidik jari satu per satu; **Void** kini bernama **Batalkan**; dan lisensi tanpa internet setelah pemulihan License Server memakai format v3.

**Dari 0.2.9:** lisensi berubah dari format lama (v2) ke format bertumpuk (v3):

- **v2:** satu lisensi per server, dengan masa tenggang **14 hari** setelah tanggal berakhir.
- **v3:** satu set bertanda tangan berisi beberapa paket: **Utama**, **Tambahan jatah**, **Tambahan edisi**, dan **Uji coba**. Edisi tertinggi yang aktif berlaku.
- **v3 tidak punya masa tenggang.** Pengingat muncul **60, 30, 14, 7, dan 1 hari** sebelumnya serta pada hari berakhir.
- **HP melebihi jatah:** di v2 hanya peringatan; di v3 dashboard menjadi **hanya-baca** sampai HP dilepas atau jatah ditambah.

## 2. Contoh perhitungan jatah (dari 0.2.9)

Bayangkan sebuah kantor memiliki dua paket di dalam satu set lisensi v3:
1. Paket **Utama**: **10 perangkat**, berlaku sampai **31 Desember 2026**.
2. Paket **Tambahan jatah**: **5 perangkat**, berlaku sampai **30 Juni 2026**.

| Tanggal | Yang masih dihitung | Total jatah | Bila terdaftar **10** HP | Bila terdaftar **12** HP |
|---|---|---|---|---|
| 1 Juni 2026 | Utama (10) dan Tambahan (5) | **15** | Normal | Normal |
| 1 Juli 2026 | Utama (10) saja | **10** | Masih bisa diubah; HP ke-11 ditolak | Kelebihan: **hanya-baca** sampai 2 HP dilepas atau jatah ditambah |
| 1 Januari 2027 | Tidak ada | **0** | **Kedaluwarsa**, hanya-baca | **Kedaluwarsa**, hanya-baca |

HP yang sudah terdaftar tetap berjalan walau dashboard hanya-baca; yang dikunci adalah perubahan pengaturan dan penambahan HP.

## 3. Masa tenggang v2 saat naik dari 0.2.9

**Konversi v2 ke v3 terjadi otomatis pada pemeriksaan pertama MDM 0.6.0 ke License Server 0.6.0.** Sisa masa tenggang 14 hari pada lisensi v2 **langsung hangus** dan tidak dapat ditunda dari dalam dashboard.

| Keadaan lisensi v2 saat pemeriksaan pertama | Hasil setelah konversi ke v3 |
|---|---|
| Masih berlaku (`expires_at` di masa depan) | Menjadi v3 **`valid`** dengan jumlah *seat* dan edisi yang sama; tidak ada pemberitahuan konversi. |
| Sudah lewat `expires_at`, tetapi masih dalam masa tenggang 14 hari | Langsung menjadi v3 **`expired`**, dashboard hanya-baca, dan kartu lisensi menampilkan pemberitahuan konversi. |
| Sudah lewat masa tenggang 14 hari | Tetap **`expired`** (tidak ada sisa tenggang yang hangus), disertai pemberitahuan konversi. |

### Langkah wajib sebelum memperbarui MDM 0.2.9

1. Di License Server, cari server pelanggan yang lisensinya berstatus **Masa tenggang** atau hampir habis.
2. Di MDM 0.2.9, periksa menu **Pengaturan**, kartu **Lisensi**. Cari status **Masa tenggang**.
3. Untuk server yang sudah lewat `expires_at` atau jatuh tempo dalam beberapa hari ke depan, perpanjang lisensi v2 dulu (disarankan), tunda pembaruan sampai masa tenggang selesai, atau perpanjang paket **Utama** sesudah pembaruan.
4. Kabari admin MDM sebelum jadwal pembaruan.

## 4. Urutan dan keadaan campuran

Urutannya: **License Server dulu ke 0.6.0, baru MDM.** Bila hanya satu sisi yang diperbarui:

| Keadaan | Yang terjadi |
|---|---|
| License Server 0.6.0, MDM 0.5.0 | Berjalan seperti biasa. Kontak bantuan diabaikan MDM 0.5.0; tanda `[security]` di catatan rilis tampil sebagai teks biasa. |
| License Server 0.5.0, MDM 0.6.0 | Pembaruan MDM tetap jalan, tetapi unduhan daring berisi semua platform (lebih besar), kontak bantuan tidak tampil, dan laporan gagal berstatus belum terkirim (masih bisa diunduh). |
| License Server 0.6.0, MDM 0.3.0 | Lisensi berjalan seperti biasa. MDM 0.3.0 tidak punya kolom **Kode Koneksi**; pakai **Lanjutan: isi manual di MDM**. |
| License Server 0.6.0, MDM 0.2.9 | MDM menerima satu paket format v2. Penambahan paket kedua ditolak. |
| License Server 0.2.9, MDM 0.6.0 | Lisensi tetap format v2 dengan masa tenggang 14 hari, belum dikonversi. |

Setelah memperbarui MDM, tekan **Periksa sekarang** di **Pengaturan**, **Lisensi** agar tidak menunggu jadwal.

## 5. Verifikasi setelah pembaruan

1. **License Server:** `/readyz` siap, versi `0.6.0`, dan sidik jari di **Pengaturan**, **Keamanan** tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`.
2. **MDM:** status **Lisensi aktif**, jatah, edisi, dan masa berlaku sama seperti sebelumnya.
3. **Status penyaluran:** server di License Server menampilkan **Terpasang di MDM**.
4. Bila muncul pemberitahuan konversi (dari 0.2.9) di halaman **Lisensi** MDM, menutupnya hanya menyembunyikan pesan.

## 6. Operasi harian di 0.6.0

Lihat [Operasional lisensi](../00-Panduan/Operasional-Lisensi.md) untuk kontak bantuan, catatan rilis, pencarian kode pemasangan, laporan pembaruan gagal, menambah jatah, memperpanjang, membatalkan paket, dan lisensi tanpa internet.

## 7. Batas kembali ke versi lama

**Pastikan versi asal Anda terlebih dahulu** (`0.5.0`, `0.4.0`, `0.3.0`, atau `0.2.9`).

- **Ke 0.5.0, 0.4.0, atau 0.3.0:** format lisensi sama; database hanya bertambah migrasi MDM `0073` dan License Server `0017` dibanding 0.5.0 (sejak 0.4.0 ditambah `0070`–`0072` dan `0016`; sejak 0.3.0 ditambah `0069`). Pasang program versi asal dulu (License Server Windows di-*uninstall* dulu tanpa `PURGE=1`), baru pulihkan cadangan sebelum pembaruan. MDM di Linux tidak diturunkan dengan installer `0.3.0` atau `0.2.9`; hubungi vendor. Perubahan setelah cadangan dibuat akan hilang.
- **Ke 0.2.9 (bila versi asal Anda 0.2.9):** pasang program 0.2.9 dulu, baru pulihkan cadangan sebelum pembaruan **di License Server dan MDM**. Memulihkan satu sisi saja tidak cukup. Sisa masa tenggang v2 yang hangus tidak kembali.
- Jangan pernah menghapus bersih (*wipe* atau *purge*) License Server atau MDM; kunci `k1` ikut hilang.

Catatan status uji: pembaruan daring dari License Server uji (Windows) dan laporan gagal ke License Server uji (Linux) sudah diuji memakai kunci uji; **paket rilis akhir 0.6.0 sudah dibangun (manifest `r1` terverifikasi) tetapi laporan gagal di Windows, Windows Server, dan lisensi resmi belum diuji**; pembaruan memakai paket akhir belum diuji. Lihat [Temuan update 0.6.0](Temuan-Update-0.6.0.md).
