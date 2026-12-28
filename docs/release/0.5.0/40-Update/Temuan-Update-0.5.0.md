# Catatan rilis dan temuan update 0.5.0 (MDM dan License Server)

Catatan rilis ini dibuat pada 2026-12-28 berdasarkan perubahan sejak rilis 0.4.0. Pembacanya adalah admin kantor, operator License Server, staf penjualan, dan admin IT yang merencanakan pembaruan ke versi 0.5.0.

Untuk daftar perubahan letak tombol dan tampilan, buka [Menu lama ke menu baru](../00-Panduan/Menu-Lama-ke-Baru.md). Untuk panduan harian, buka [Mengelola HP sehari-hari](../00-Panduan/95-Mengelola-HP-Sehari-hari.md) dan [Panduan operasional lisensi](../00-Panduan/Operasional-Lisensi.md). Catatan versi sebelumnya ada di [Temuan update 0.4.0](../../0.4.0/40-Update/Temuan-Update-0.4.0.md).

## Yang baru di 0.5.0

- **Notifikasi berkelompok di MDM dan License Server.** Kedua aplikasi kini punya ikon lonceng **Notifikasi** di bagian kanan atas. Masalah yang sama dikelompokkan jadi satu kartu agar tidak memenuhi layar. Setiap akun punya tanda **dibaca** sendiri. Ada kotak ringkasan, tab kategori, pencarian, dan daftar **Lihat yang sudah selesai (7 hari)**.
- **Tampilan baru yang seragam.** Dashboard MDM dan License Server memakai tata letak baru yang lebih rapi dan mudah dibaca di layar lebar maupun sempit. Di License Server, **Beranda** dikelompokkan menurut jenis masalah, server dengan lisensi format baru (v3) yang sudah habis kini ikut tampil di **Beranda**, dan status di kiri atas kini menunjukkan waktu nyata data berhasil dimuat (**Data dimuat** beserta jam dan menitnya, atau **Belum bisa diperiksa** bila gagal).
- **Letak tombol dan istilah lebih ramah.** Di dashboard MDM, tombol **Lepas perangkat** kini berada di bagian bawah halaman Detail HP, tidak lagi di bagian atas. Pesan perintah HP, waktu pengaturan, dan versi agen memakai bahasa sehari-hari tanpa kode HTTP atau istilah teknis. Penulisan **Android** diseragamkan berhuruf besar, tabel backup tidak lagi terjepit, dan pilihan **Kebijakan** turun baris dengan rapi di layar sempit.
- **Dashboard tetap lancar saat banyak HP melapor serentak.** Dalam hasil simulasi, dashboard MDM tetap lancar digunakan dan perintah admin tidak ikut tersendat saat 5.000 HP check-in serentak. Permintaan HP kini memakai antrean sendiri sehingga tidak menghalangi pekerjaan admin.
- **Aturan baru dikirim bertahap.** Saat kebijakan baru diterbitkan untuk satu grup, server membangunkan HP secara bertahap agar tidak menumpuk bersamaan. Dalam hasil simulasi, HP terakhir menerima kabar sekitar 15 detik pada grup berisi 3.000 HP, dan sekitar 25 detik pada grup berisi 5.000 HP. Perintah untuk satu HP tetap dikirim seketika.
- **Unduhan di HP dilanjutkan saat terputus.** Bila sambungan putus di tengah unduhan aplikasi atau berkas, HP melanjutkan dari bagian yang sudah masuk tanpa mengulang dari awal. Unduhan hanya diputus bila macet, dengan batas waktu total 2 jam.
- **Status backup lebih jujur.** Proses **Backup sekarang** yang berlangsung lama kini tampil sebagai **Sedang berjalan** dan layar mengikuti hasil sebenarnya, bukan pesan gagal. Jika ada backup lain yang sedang berjalan, proses yang menunggu tidak lagi tampil sebagai gagal.
- **Hitungan HP per lokasi benar di atas 1.000 HP.** Hitungan sekarang dilakukan langsung oleh server, sehingga tidak lagi berhenti di 1.000 HP pertama.
- **Peringatan terkonfirmasi selesai sendiri.** Bila penyebab masalah sudah beres, peringatan yang sudah **Dikonfirmasi** ikut berpindah ke **Terselesaikan** otomatis. Jika masalah yang sama terulang lagi nanti, peringatan baru akan muncul. Peringatan paket lisensi tetap aktif selama paketnya masih habis atau hampir habis.
- **Kebocoran memori diperbaiki.** Sambungan tunggu HP yang sudah selesai tidak lagi meninggalkan sisa antrean atau pengatur waktu di memori server.
- **Nomor karyawan lebih terlindungi.** Nomor karyawan pada peringatan hanya ditampilkan kepada peran yang berhak melihat data pemegang perangkat.

## Yang perlu diperhatikan saat pembaruan

- **Penerima email dan Telegram pada server multi-perusahaan.** Jika satu server MDM berisi lebih dari satu perusahaan, server berhenti mengirim email dan Telegram memakai penerima bawaan server untuk perusahaan yang belum mengisi penerimanya sendiri. Sebelum atau sesudah pembaruan, pastikan setiap perusahaan sudah mengisi penerima email dan Telegram masing-masing di pengaturannya.
- **Susunan yang disarankan tetap satu server per perusahaan.** Jangan menggabungkan banyak perusahaan dalam satu server bila tidak diperlukan.
- **Migrasi database baru.** Pembaruan menjalankan migrasi otomatis berikut:
  - MDM: migrasi `0070` (indeks pencarian kredensial HP), `0071` (status dibaca notifikasi per admin), dan `0072` (indeks peringatan selesai untuk tab selesai di lonceng).
  - License Server (pusat): migrasi `0016` (status dibaca notifikasi per operator).
  - Jalankan cadangan sebelum memperbarui server. Jangan menghapus database atau folder data produksi.

## Hasil uji dan yang belum selesai diuji

**Hasil simulasi (bukan uji HP fisik):**

| Hal | Angka simulasi |
|---|---|
| Kelancaran dashboard saat check-in serentak | Tetap lancar pada 5.000 HP check-in serentak |
| Pengiriman aturan baru bertahap | HP terakhir menerima kabar setelah sekitar 15 detik pada 3.000 HP |
| Pengiriman aturan baru bertahap | HP terakhir menerima kabar setelah sekitar 25 detik pada 5.000 HP |

**Belum selesai / masih berjalan:**

- Uji pada **HP fisik** masih berjalan.
- Uji kapasitas **10.000 HP** masih berjalan.
- Uji kestabilan **memori selama 24 jam** masih berjalan.
- Dokumen ini disusun dari kode cabang 0.5.0 sebelum paket installer akhir dirakit. Status uji installer lintas platform, pemulihan cadangan paket akhir, dan pengiriman email serta Telegram ke penerima sungguhan akan diperbarui setelah uji selesai.

## Perbaikan kecil lain

- Waktu cadangan untuk tugas yang gagal di License Server kini dicatat seragam.
- Tautan dalam dashboard dengan parameter tetap berjalan benar saat berpindah halaman.
- Baris peringatan yang gagal dibaca di **Beranda** MDM menampilkan rincian kendalanya kembali.
- **Beranda** MDM menampilkan semua peringatan lisensi yang belum memiliki baris sendiri.
- Muat ulang lonceng MDM membatalkan permintaan lama yang belum selesai agar tanda **dibaca** tidak kembali berubah.
- Kartu di lonceng MDM dan License Server tidak mengarahkan pengguna ke halaman yang tidak boleh dibukanya.
- Lonceng MDM hanya menghitung tugas persetujuan milik server ini, sama seperti isi panelnya.
- Daftar **Lihat yang sudah selesai (7 hari)** tidak menampilkan tab **Perlu tindakan**.
- Sorotan tujuan dari kartu lonceng tetap terlihat di layar setelah kartu lain selesai dimuat.
