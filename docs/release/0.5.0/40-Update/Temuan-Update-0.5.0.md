# Catatan rilis dan temuan update 0.5.0 (MDM dan License Server)

Catatan rilis ini dibuat pada 2026-12-28 berdasarkan perubahan sejak rilis 0.4.0. Pembacanya adalah admin kantor, operator License Server, staf penjualan, dan admin IT yang merencanakan pembaruan ke versi 0.5.0.

Untuk daftar perubahan letak tombol dan tampilan, buka [Menu lama ke menu baru](../00-Panduan/Menu-Lama-ke-Baru.md). Untuk panduan harian, buka [Mengelola HP sehari-hari](../00-Panduan/95-Mengelola-HP-Sehari-hari.md) dan [Panduan operasional lisensi](../00-Panduan/Operasional-Lisensi.md). Catatan versi sebelumnya ada di [Temuan update 0.4.0](../../0.4.0/40-Update/Temuan-Update-0.4.0.md).

## Yang baru di 0.5.0

- **Notifikasi berkelompok di MDM dan License Server.** Kedua aplikasi kini punya ikon lonceng **Notifikasi** di bagian kanan atas. Masalah yang sama dikelompokkan jadi satu kartu agar tidak memenuhi layar. Setiap akun punya tanda **dibaca** sendiri. Ada kotak ringkasan, tab kategori, pencarian, dan daftar **Lihat yang sudah selesai (7 hari)**.
- **Tampilan baru yang seragam.** Dashboard MDM dan License Server memakai tata letak baru yang lebih rapi dan mudah dibaca di layar lebar maupun sempit. Di License Server, **Beranda** dikelompokkan menurut jenis masalah, server dengan lisensi format baru (v3) yang sudah habis kini ikut tampil di **Beranda**, dan status di kiri atas kini menunjukkan waktu nyata data berhasil dimuat (**Data dimuat** beserta jam dan menitnya, atau **Belum bisa diperiksa** bila gagal).
- **Letak tombol dan istilah lebih ramah.** Di dashboard MDM, tombol **Lepas perangkat** kini berada di bagian bawah halaman Detail HP, tidak lagi di bagian atas. Pesan perintah HP, waktu pengaturan, dan versi agen memakai bahasa sehari-hari tanpa kode HTTP atau istilah teknis. Penulisan **Android** diseragamkan berhuruf besar, tabel backup tidak lagi terjepit, dan pilihan **Kebijakan** turun baris dengan rapi di layar sempit.
- **Dashboard tetap lancar saat banyak HP melapor serentak, dengan jeda singkat di puncak lonjakan.** Permintaan HP kini memakai antrean sendiri agar terpisah dari pekerjaan admin. Dalam hasil simulasi saat 5.000 HP check-in serentak, dashboard tersendat paling lama sekitar 0,3 detik (1,1 detik bila semuanya juga mengirim hasil perintah), sedangkan perintah ke satu HP bisa baru terkirim setelah sekitar 4 detik selama lonjakan itu.
- **Aturan baru dikirim bertahap.** Saat kebijakan baru diterbitkan untuk satu grup, server membangunkan HP secara bertahap agar tidak menumpuk bersamaan. Dalam hasil simulasi, HP terakhir menerima kabar sekitar 15 detik pada grup berisi 3.000 HP, dan sekitar 25 detik pada grup berisi 5.000 HP.
- **Unduhan di HP lebih tahan putus dan dilanjutkan bila dikirim ulang.** Bila jaringan putus sebentar (sampai sekitar 2 menit) di tengah unduhan aplikasi atau berkas, HP tetap mencoba melanjutkan dari bagian yang sudah masuk. Jika tetap berhenti karena putus lebih lama, kirim ulang perintahnya agar unduhan dilanjutkan dari sisa bagian yang sudah tersimpan (maksimal 24 jam). Di sisi server, unduhan dibatasi total 2 jam bila macet.
- **Perintah kunci, hapus data, dan ganti sandi tidak lagi menunggu unduhan.** Perintah darurat ini langsung dijalankan meskipun HP sedang mengunduh aplikasi atau berkas besar.
- **Filter web tidak lagi menguras baterai.** Masalah pemakaian baterai berlebih saat filter web aktif sudah ada di versi 0.4.0 dan kini diperbaiki. Karena itu, Anda disarankan memperbarui aplikasi HP ke versi 0.5.0.
- **Lokasi menampilkan jam titik sebenarnya.** Waktu yang tampil adalah jam saat lokasi diambil di HP, bukan jam saat data dikirim ke server.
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

## Batas yang diketahui

- **HP ber-PIN yang di-restart.** Sesudah restart, HP yang memakai PIN atau sandi baru menerima perintah kunci atau hapus data setelah PIN diketik. Jangan me-restart HP yang hilang.
- **Unduhan besar dengan layar mati.** Di jaringan yang sangat lambat dengan layar mati, unduhan besar bisa berhenti sesudah 30 menit. Kirim ulang perintahnya untuk melanjutkan dari bagian yang sudah masuk.
- **Situs yang baru diblokir.** Situs yang baru saja diakses sebelum diblokir masih bisa terbuka selama beberapa menit sampai ingatan alamat di HP diperbarui atau jaringan berganti.
- **Linux native (pembaruan 0.4.0 ke 0.5.0 lewat dashboard gagal, atau tepat sesudah Rollback ke 0.4.0).** Backup di 0.4.0 berhenti bekerja (`permission denied` karena `updater-backups` milik `root`). **Langkah wajib:** jalankan `sudo chown -R cendoryx:cendoryx /var/lib/cendoryx`, lalu tekan **Backup sekarang** dan pastikan berstatus **Berhasil**. Sesudah pembaruan ke 0.5.0 berhasil, 0.5.0 memulihkan izinnya sendiri (sudah terbukti pada paket 0.5.0 di Ubuntu 24.04). Server 0.4.0 yang pernah memakai pembaruan lewat dashboard sebaiknya diperiksa backup terakhirnya.
- **Sesudah kembali ke 0.4.0 (halaman riwayat 0.4.0).** Bila pembaruan gagal lalu pulih otomatis ke 0.4.0, halaman 0.4.0 masih menulis **"Perlu pemulihan manual"** walaupun data sudah pulih otomatis. Jangan memulihkan cadangan sebelum memeriksa data Anda terlebih dahulu.
- **Windows (pembaruan 0.4.0 ke 0.5.0 lewat dashboard gagal).** Pesan gagal bisa menyebut cadangan gagal padahal cadangan berhasil; periksa **Pesan pemasang**, `setup.log`, dan folder `backups` (rincian di [63-Update-dari-Web.md](63-Update-dari-Web.md)). Selain itu, tombol **Rollback** tidak muncul bila versi lama dulu dipasang lewat MSI (gunakan langkah manual di [60-Update-Windows-MSI.md](60-Update-Windows-MSI.md) bagian 7).

## Hasil uji dan yang belum diuji

**Hasil simulasi (bukan uji HP fisik):**

| Hal | Angka simulasi |
|---|---|
| Jeda dashboard saat 5.000 HP check-in serentak | Paling lama sekitar 0,3 detik |
| Jeda dashboard saat 5.000 HP check-in dan mengirim hasil perintah | Paling lama sekitar 1,1 detik |
| Jeda kirim perintah ke satu HP saat lonjakan 5.000 HP | Bisa baru terkirim setelah sekitar 4 detik |
| Pengiriman aturan baru bertahap | HP terakhir menerima kabar setelah sekitar 15 detik pada 3.000 HP |
| Pengiriman aturan baru bertahap | HP terakhir menerima kabar setelah sekitar 25 detik pada 5.000 HP |

- **Uji kestabilan memori (3.000 HP simulasi, 24 jam pada kode akhir):** selesai tanpa galat dan tanpa server mati. Memori server naik bertahap dari sekitar 307 ke 368 MiB, lalu turun ke 58 MiB saat beban dihentikan, sehingga hanya ditahan sementara dan bukan bocor. Perkiraan pemakaian pada server 8 GB adalah **280–400 MiB** saat tenang dan sekitar **600–650 MiB** saat semua HP check-in serentak. Dasarnya 24 jam nyata dan uji dipercepat, bukan pengamatan 30 atau 90 hari.

**Belum diuji:**

- **HP fisik:** belum pernah diuji.
- **Kapasitas 10.000 HP:** belum diuji di 0.5.0. Pada simulasi 0.4.0, satu server 4 vCPU dan 8 GB tidak mampu menampung 10.000 HP.
- **Paket installer akhir 0.5.0:** **Docker** (Ubuntu 24.04, Docker 29.1.3) dan **Linux** (Ubuntu 22.04, Ubuntu 24.04, Debian 12) **diuji pada paket 0.5.0** dalam container offline (bukan server fisik): pasang baru, pembaruan dari 0.4.0 dan 0.3.0, backup/restore, serta rollback ke 0.4.0 lulus. Manifest dan `SHA256SUMS` terverifikasi (857 entri, 0 gagal; 15 artefak `cendoryx` dan 9 artefak `cendoryx-license-server`, `key_id=r1`). **Windows (VM Windows 11, bukan Windows Server):** pasang baru License Server dan MDM (+ peta), pembaruan MSI License Server dan MDM 0.4.0 ke 0.5.0, backup/restore 0.5.0, pembaruan dashboard tanpa internet, tombol Rollback (setelah MSI 0.4.0 ada di `updater-cache`), rollback manual License Server dan MDM 0.5.0 ke 0.4.0, serta pasang baru/update/rollback/pencopotan agen Windows lulus (pesan gagal 0.4.0 tetap keliru menyebut cadangan gagal; lihat [63-Update-dari-Web.md](63-Update-dari-Web.md)). Belum diuji: dashboard update di Docker (compose standar tanpa updater), `arm64`, paket Linux `online`, peta saat pembaruan, reboot server, Windows Server, asal 0.3.0/0.2.9 di Windows, PC fisik, lisensi aktif dan Kode Koneksi yang diterima dengan program resmi (hanya build uji/simulasi), serta email dan Telegram ke penerima sungguhan. **APK rilis (0.5.0, `versionCode 29`):** diuji pada **emulator Android 15** (bukan HP fisik) dengan image paket Docker 0.5.0 (naik dari APK rilis 0.4.0 lewat rollout 30% lalu 100%, kunci saat unduhan 80 MB, lanjut unduhan 60 MB sesudah jaringan putus, filter web dan CPU menganggur, jam lokasi, hapus data ditolak, restart + PIN, serta lepas dan daftar ulang lulus). **HP fisik, pendaftaran QR, HTTPS publik, dan pembaruan banyak HP sekaligus belum diuji.**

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
