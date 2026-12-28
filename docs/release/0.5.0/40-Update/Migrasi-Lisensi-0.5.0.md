# Lisensi saat memperbarui ke 0.5.0: baca sebelum memperbarui

- **Apakah saya perlu dokumen ini?** Ya, untuk operator License Server dan admin MDM yang akan memperbarui ke **0.5.0**. Dari **0.3.0**, format lisensi tidak berubah (database MDM hanya bertambah dua kolom); baca bagian 1 lalu 4. Dari **0.2.9**, baca semuanya.
- **Cadangan wajib:** Simpan **Paket Pemulihan Terenkripsi** License Server di luar server beserta frasa sandinya, dan buat cadangan License Server serta MDM sebelum pembaruan.
- **Berapa layanan yang berhenti:** Dokumen ini tidak menjalankan pembaruan sendiri; lihat dokumen pembaruan yang Anda pakai (`60`, `61`, `62`, atau `63`).
- **Titik di mana masih bisa mundur:** Dari 0.2.9, begitu MDM 0.5.0 memeriksa ke License Server 0.5.0, lisensi berubah ke format v3; kembali ke 0.2.9 memerlukan pemulihan cadangan di kedua sisi (bagian 7).

## 1. Apa yang berubah untuk lisensi

**Dari 0.3.0:** lisensi yang terpasang tetap berlaku tanpa diubah. Yang baru:

- **Kode Koneksi** menggantikan pengetikan alamat, kode, dan sidik jari satu per satu.
- Tampilan dan nama tombol berubah ([Menu lama ke menu baru](../00-Panduan/Menu-Lama-ke-Baru.md)). **Void** kini bernama **Batalkan**.
- Lisensi tanpa internet setelah License Server dipulihkan kini ditandatangani format v3 dan diperiksa dulu sebelum dibuat ([Operasional lisensi](../00-Panduan/Operasional-Lisensi.md), bagian 3E).
- Di server MDM, perintah `cendoryx-admin license activate` menolak berkas format v2 bila set v3 sudah terpasang, dan tidak mengubah apa pun. Ambil berkas baru dari License Server, lalu unggah di dashboard.

**Dari 0.2.9:** selain yang di atas, lisensi berubah dari format lama (v2) ke format bertumpuk (v3):

- **v2:** satu lisensi per server, dengan masa tenggang **14 hari** setelah tanggal berakhir.
- **v3:** satu set bertanda tangan berisi beberapa paket: **Utama**, **Tambahan jatah**, **Tambahan edisi**, dan **Uji coba**. Edisi tertinggi yang aktif berlaku.
- **v3 tidak punya masa tenggang.** Paket dihitung sampai tanggal berakhirnya. Pengingat muncul **60, 30, 14, 7, dan 1 hari** sebelumnya serta pada hari berakhir.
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

**Konversi v2 ke v3 terjadi otomatis pada pemeriksaan pertama MDM 0.5.0 ke License Server 0.5.0.** Sisa masa tenggang 14 hari pada lisensi v2 **langsung hangus** dan tidak dapat ditunda dari dalam dashboard.

| Keadaan lisensi v2 saat pemeriksaan pertama | Hasil setelah konversi ke v3 |
|---|---|
| Masih berlaku (`expires_at` di masa depan) | Menjadi v3 **`valid`** dengan jumlah *seat* dan edisi yang sama; tidak ada pemberitahuan konversi. |
| Sudah lewat `expires_at`, tetapi masih dalam masa tenggang 14 hari | Langsung menjadi v3 **`expired`**, dashboard hanya-baca, dan kartu lisensi menampilkan pemberitahuan konversi. |
| Sudah lewat masa tenggang 14 hari | Tetap **`expired`** (tidak ada sisa tenggang yang hangus), disertai pemberitahuan konversi. |

### Langkah wajib sebelum memperbarui MDM 0.2.9

1. Di License Server, sebelum atau sesudah diperbarui, cari server pelanggan yang lisensinya berstatus **Masa tenggang** atau hampir habis.
2. Di MDM 0.2.9, periksa menu **Pengaturan**, kartu **Lisensi**. Cari status **Masa tenggang**.
3. Untuk server yang sudah lewat `expires_at` atau jatuh tempo dalam beberapa hari ke depan, pilih salah satu:
   - **(a) Disarankan:** perpanjang lisensi v2 di License Server **sebelum** memperbarui MDM. Pastikan MDM sudah menerimanya (tombol **Periksa sekarang**), baru perbarui MDM.
   - **(b)** Tunda pembaruan MDM server tersebut sampai masa tenggang v2 selesai sepenuhnya.
   - **(c)** Terima status **Kedaluwarsa** sesaat setelah pembaruan, lalu **Perpanjang** paket **Utama** di License Server 0.5.0; masa berlaku baru dihitung dari saat perpanjangan dan MDM pulih pada *check-in* berikutnya.
4. Kabari admin MDM sebelum jadwal pembaruan.

## 4. Urutan dan keadaan campuran

Urutannya: **License Server dulu ke 0.5.0, baru MDM.** Bila hanya satu sisi yang diperbarui:

| Keadaan | Yang terjadi |
|---|---|
| License Server 0.5.0, MDM 0.3.0 | Lisensi berjalan seperti biasa. MDM 0.3.0 tidak punya kolom **Kode Koneksi**; untuk menyambungkan server baru, pakai **Lanjutan: isi manual di MDM** di jendela kode. |
| License Server 0.5.0, MDM 0.2.9 | MDM menerima satu paket format v2. Penambahan paket kedua ditolak. |
| License Server 0.3.0, MDM 0.5.0 | Sambungan yang sudah ada tetap berjalan. License Server 0.3.0 tidak bisa membuat Kode Koneksi; di MDM buka **Cara lain**, **Hubungkan ke License Server**, lalu isi manual. Perbaikan lisensi tanpa internet setelah pemulihan belum ada. |
| License Server 0.2.9, MDM 0.5.0 | Lisensi tetap format v2 dengan masa tenggang 14 hari, belum dikonversi. |

Aktivasi pertama dengan kode aktivasi selalu menghasilkan v2; set v3 pertama dikirim pada pemeriksaan berikutnya. MDM yang sudah berformat v3 menolak kode aktivasi tanpa menghabiskannya. Setelah memperbarui MDM, tekan **Periksa sekarang** di **Pengaturan**, **Lisensi** agar tidak menunggu jadwal.

## 5. Verifikasi setelah pembaruan

1. **License Server:** `/readyz` siap, versi `0.5.0`, dan sidik jari di **Pengaturan**, **Keamanan** tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`.
2. **MDM:** status **Lisensi aktif**, jatah, edisi, dan masa berlaku sama seperti sebelumnya. Dari 0.2.9, di halaman **Lisensi** yang sama kini muncul tabel **Paket terpasang** (tanda lisensi sudah memakai format paket yang baru).
3. **Status penyaluran:** server di License Server menampilkan **Terpasang di MDM**.
4. Bila muncul pemberitahuan konversi di halaman **Lisensi** MDM, menutupnya hanya menyembunyikan pesan.

## 6. Operasi harian di 0.5.0

Lihat [Operasional lisensi](../00-Panduan/Operasional-Lisensi.md) untuk menambah jatah, memperpanjang, membatalkan paket, dan lisensi tanpa internet.

## 7. Batas kembali ke versi lama

**Pastikan versi asal Anda terlebih dahulu** (`0.4.0`, `0.3.0`, atau `0.2.9`).

- **Ke 0.4.0 (asal 0.4.0):** format lisensi sama di 0.4.0 dan 0.5.0; database bertambah migrasi MDM `0070`, `0071`, `0072` dan License Server `0016`. Pasang program `0.4.0` dulu (License Server Windows di-*uninstall* dulu tanpa `PURGE=1`), baru pulihkan cadangan sebelum pembaruan. Perubahan setelah cadangan dibuat akan hilang.
- **Ke 0.3.0 (asal 0.3.0):** format lisensi sama di 0.3.0 dan 0.5.0; sejak 0.3.0 database juga bertambah MDM `0069`. Tetap pasang program `0.3.0` dulu, baru pulihkan cadangan sebelum pembaruan. MDM di Linux dikecualikan: jangan menurunkannya dengan installer `0.3.0`, hubungi vendor. Perubahan setelah cadangan dibuat akan hilang.
- **Ke 0.2.9 (bila versi asal Anda 0.2.9):** pasang program 0.2.9 dulu, baru pulihkan cadangan sebelum pembaruan **di License Server dan MDM**. Memulihkan satu sisi saja tidak cukup. Sisa masa tenggang v2 yang hangus tidak kembali.
- **MDM 0.2.9 di atas data yang sudah v3:** MDM lama tidak memahami format v3. Bila ada lebih dari satu paket aktif, License Server tidak mengirim lisensi dan MDM menjadi hanya-baca. Jalur darurat: batalkan semua paket selain **Utama** di License Server, sehingga MDM lama menerima v2 dari paket utama. Paket tambahan hilang.
- Jangan pernah menghapus bersih (*wipe* atau *purge*) License Server atau MDM; kunci `k1` ikut hilang.

Catatan status uji: pembaruan lewat installer sudah diuji pada paket 0.5.0 di container **Docker** (Ubuntu 24.04) dan **Linux** (Ubuntu 22.04, Ubuntu 24.04, Debian 12), serta di **VM Windows 11 (bukan Windows Server)** dari 0.4.0. Lisensi aktif melewati pembaruan dengan biner resmi belum diuji (hanya build uji di Docker); **Windows Server dan asal 0.3.0/0.2.9 di Windows:** `MENUNGGU-UJI-050`. Lihat [Temuan update](Temuan-Update-0.5.0.md).
