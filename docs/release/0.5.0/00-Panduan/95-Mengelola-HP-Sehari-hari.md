# Mengelola HP sehari-hari (0.5.0)

Panduan ini untuk admin kantor dan petugas harian yang memakai dashboard MDM Cendoryx. Anda akan tahu cara memakai lonceng **Notifikasi**, beda **dibaca** dan **Konfirmasi**, letak tombol **Lepas perangkat**, serta perilaku HP di versi 0.5.0.

Perubahan rilis dan status pengujian ada di [Catatan rilis 0.5.0](../40-Update/Temuan-Update-0.5.0.md). **HP fisik** belum pernah diuji. **10.000 HP** belum diuji di 0.5.0 (pada simulasi 0.4.0 satu server 4 vCPU dan 8 GB tidak mampu). Uji **memori 24 jam** (3.000 HP simulasi) selesai tanpa galat dan tanpa server mati; memori naik bertahap sekitar 307 ke 368 MiB lalu turun ke 58 MiB saat beban dihentikan (ditahan sementara, bukan bocor). Perkiraan pemakaian 280–400 MiB saat tenang dan sekitar 600–650 MiB saat semua HP check-in serentak (berdasar 24 jam nyata dan uji dipercepat, bukan pengamatan 30 atau 90 hari).

## 1. Notifikasi (lonceng di kanan atas)

Ikon lonceng **Notifikasi** berada di pojok kanan atas bilah atas dashboard MDM, menggantikan tampilan jam pada versi 0.4.0. Angka merah di lonceng menunjukkan jumlah kelompok notifikasi yang belum Anda baca. Tanda `?` berarti server belum bisa diperiksa.

### Arti kartu notifikasi

Agar daftar tidak penuh, masalah serupa dikelompokkan menjadi satu kartu (misalnya menurut jenis masalah dan lokasi).

- **Titik biru di sisi kiri kartu** berarti kelompok itu belum Anda baca.
- **Judul dan rincian** menyebut jenis masalah dan ringkasannya.
- **Label Kritis** muncul pada masalah mendesak yang perlu segera ditangani.
- **Label kategori** menandai kelompok masalah (**HP**, **Orang & shift**, **Lisensi**, **Server**, atau **Peringatan**).
- **Tombol tujuan** di bawah kartu membuka layar terkait langsung, misalnya **Buka HP**, **Lihat … HP**, **Buka Lisensi**, **Buka Server**, **Buka Operator**, **Buka Tambah HP**, atau **Buka Peringatan**. Jika kartu mengarah ke HP yang sudah dilepas, tertulis **HP ini sudah dilepas**.
- **Waktu** di kanan atas kartu menunjukkan waktu kejadian terbaru.

### Menggunakan kotak hitungan dan tab

1. Klik ikon lonceng **Notifikasi** di pojok kanan atas.
2. Di bagian atas panel ada tiga kotak ringkasan: **perlu tindakan**, **HP**, dan **lisensi & server**. Klik salah satu kotak untuk menyaring cepat.
3. Di bawahnya ada lima tab: **Semua**, **Perlu tindakan**, **HP**, **Lisensi**, dan **Server**. Pilih tab sesuai jenis masalah yang ingin diperiksa.
4. Untuk mencari nama HP, lokasi, atau judul, klik tombol **Cari notifikasi** (ikon kaca pembesar) lalu ketik kata kunci.
5. Untuk melihat masalah yang baru saja beres, klik **Lihat yang sudah selesai (7 hari)** di bagian bawah panel. Di tampilan selesai, tab **Perlu tindakan** tidak ditampilkan. Klik **Kembali ke notifikasi aktif** untuk kembali.

### Status dibaca

- Klik sebuah kartu untuk membukanya sekaligus menandainya **dibaca**.
- Klik tombol **Tandai semua dibaca** (ikon centang ganda di kepala panel) untuk menandai seluruh kelompok yang sedang tampil sebagai **dibaca**.
- Status **dibaca** bersifat pribadi untuk akun Anda. Admin lain tetap melihat status bacanya sendiri.

### Bedanya dibaca dengan Konfirmasi

| Tindakan | Di mana | Artinya | Tercatat di riwayat? |
|---|---|---|---|
| **dibaca** | Panel lonceng **Notifikasi** | Anda sudah melihat pemberitahuan itu. Masalahnya **belum** dinyatakan ditangani. | Tidak |
| **Konfirmasi** | Menu **Beranda**, lalu **Semua peringatan** | Anda menyatakan masalah sedang diketahui atau ditangani. Status berubah dari **Terbuka** menjadi **Dikonfirmasi**. | Ya |

Di versi 0.5.0, peringatan yang sudah **Dikonfirmasi** akan berubah menjadi **Terselesaikan** secara otomatis saat penyebab masalahnya hilang. Bila masalah yang sama terulang kembali nanti, peringatan baru akan muncul.

## 2. Melepas HP

Tombol **Lepas perangkat** sekarang berada di kartu bagian **bawah halaman Detail HP**, tidak lagi di bagian atas.

1. Buka menu **Perangkat**, lalu **Daftar HP**.
2. Klik nama HP yang ingin dilepas untuk membuka halaman Detail HP.
3. Gulir ke bagian paling bawah halaman ke kotak **Lepas perangkat**.
4. Tekan tombol **Lepas perangkat**, lalu pilih tindakan yang sesuai.

Melepas HP berjalan dua tahap:

1. Setelah Anda menyelesaikan konfirmasi pada **Lepas perangkat**, HP langsung keluar dari organisasi dan jatahnya bebas.
2. HP mencabut pembatasan saat kembali tersambung ke server. Selama belum, HP tampil di bagian **Sedang dilepas**.

Bila HP offline dan melewati batas tanggalnya, HP tetap memakai aturan lama. Daftarkan ulang lewat USB lalu lepas lagi, atau lakukan reset pabrik.

**Jangan pakai pilihan lepas biasa untuk HP hilang.** Pilih **Hilang / Dicuri — Hapus semua data HP & lepas** (bagian 7).

HP yang sudah dilepas dengan 0.4.0 awal atau versi lebih lama masih memakai aturan lama. Daftarkan ulang HP itu lalu lepas lagi. Bila USB debugging ikut diblokir, reset pabrik lewat menu pemulihan HP.

## 3. Sebelum update: periksa grup dan penerima notifikasi

- **Periksa grup tanpa kebijakan.** HP di grup **tanpa kebijakan** bebas dari aturan lamanya begitu server diperbarui. Buka **Grup & Aplikasi**, lalu **Grup**. Pastikan grup yang masih perlu dibatasi sudah memiliki kebijakan terbit.
- **Periksa penerima email dan Telegram.** Mulai 0.5.0, jika satu server MDM berisi lebih dari satu perusahaan, perusahaan yang belum mengisi penerima email dan Telegram sendiri berhenti menerima kiriman memakai penerima bawaan server. Isi penerima tiap perusahaan di pengaturan masing-masing. Susunan yang disarankan tetap satu server per perusahaan.

## 4. Kecepatan aturan, check-in, dan unduhan di HP

- **Aturan baru dikirim bertahap.** Saat Anda menerbitkan kebijakan baru untuk satu grup, HP menerimanya secara bergiliran agar server tetap lancar. Dalam hasil simulasi, HP terakhir menerima kabar setelah sekitar 15 detik pada 3.000 HP dan 25 detik pada 5.000 HP.
- **Dashboard dan perintah saat ramai.** Dalam hasil simulasi saat 5.000 HP check-in serentak, dashboard tersendat paling lama sekitar 0,3 detik (1,1 detik bila semuanya juga mengirim hasil perintah). Selama lonjakan itu, perintah ke satu HP bisa baru terkirim setelah sekitar 4 detik.
- **Unduhan di HP lebih tahan putus dan dilanjutkan bila dikirim ulang.** Saat memasang aplikasi atau mengirim berkas ke HP (maksimal 100 MB), unduhan bertahan saat jaringan putus sebentar (sampai sekitar 2 menit). Bila berhenti karena putus lebih lama, kirim ulang perintahnya agar dilanjutkan dari bagian terakhir yang sudah masuk (sisa unduhan disimpan sampai 24 jam). Pada jaringan yang sangat lambat dengan layar mati, unduhan besar bisa berhenti sesudah 30 menit; kirim ulang untuk melanjutkan. Server membatasi unduhan total 2 jam bila macet.
- **Perintah penting tidak menunggu unduhan.** Perintah kunci perangkat, hapus data, dan ganti sandi langsung dijalankan tanpa menunggu unduhan selesai.
- **Filter web dan baterai.** Filter web tidak lagi menguras baterai. Masalah ini ada di versi 0.4.0, jadi Anda disarankan memperbarui aplikasi HP. Situs yang baru diblokir bisa masih terbuka beberapa menit bila baru saja diakses.
- **Optimasi baterai.** Agar perintah cepat sampai saat layar HP mati, buka aplikasi Cendoryx di HP, tekan **Matikan Optimasi Baterai**, lalu setujui. Bila ada server perantara di depan jalur perangkat (port `8443`), lihat panduan [Reverse proxy](../10-Instalasi-MDM/33-Reverse-Proxy.md).

## 5. Status Offline, lokasi, dan hitungan lokasi

- HP baru tertulis **Offline** setelah 20 menit tidak menghubungi server.
- Lokasi menampilkan jam titik diambil sebenarnya di HP, bukan jam saat data dikirim ke server.
- Hitungan jumlah HP per lokasi kini dihitung langsung oleh server, sehingga tetap benar meskipun sebuah lokasi memiliki lebih dari 1.000 HP.

## 6. Kiosk satu aplikasi dan kata sandi wajib

Untuk kiosk satu aplikasi, perbarui server lebih dulu, lalu perbarui aplikasi Cendoryx di HP ([Update APK Android](../40-Update/64-Update-Android-APK.md)), baru terbitkan aturan kiosk.

- **PIN keluar kiosk:** di HP, tekan Back (atau restart HP) sampai layar kiosk Cendoryx tampil, ketuk judulnya 5 kali, lalu isi PIN. Kiosk dijeda 15 menit. Tombol **Lanjutkan kiosk** di dashboard mengunci lagi.
- **Kata sandi wajib:** bila kebijakan mewajibkan PIN dan HP belum punya, statusnya **Menunggu** sampai pemegang HP memasang PIN lewat notifikasi **Kunci layar wajib dipasang**.

## 7. Hapus isi HP (Hilang / Dicuri)

| Yang tampil | Artinya | Yang dilakukan |
|---|---|---|
| **Diterima HP** | HP sudah menerima perintah. Belum berarti datanya terhapus. | Tunggu. |
| **Belum pasti** | HP melaporkan reset gagal, tetapi reset masih bisa berjalan. | Periksa HP-nya. |
| Gagal: **HP menghubungi server lagi** | Reset tidak terjadi dan data masih ada. | Kirim ulang hapus data, atau lepas HP. |

Bila HP sudah menerima perintah lalu tidak ada kabar selama 45 menit, HP dilepas otomatis. Untuk data penting, ganti juga kata sandi akun yang ada di HP itu.

**Jangan me-restart HP yang hilang.** Sesudah restart, HP yang memakai PIN atau sandi baru bisa menerima perintah kunci atau hapus data setelah PIN diketik. Selama HP tetap menyala, perintah kunci dan hapus data tidak lagi menunggu unduhan selesai.

## 8. Backup, riwayat aktivitas, dan hak lihat nomor karyawan

- **Backup sekarang** yang berlangsung lama kini tampil **Sedang berjalan** dan layar mengikuti hasil akhirnya, bukan menampilkan pesan gagal. Bila ada backup lain yang sedang berjalan, backup kedua tidak lagi tertulis gagal.
- **Riwayat aktivitas** (buka **Laporan**, lalu **Riwayat aktivitas**) memakai kalimat biasa yang mudah dibaca, misalnya siapa mengirim perintah apa ke HP mana. Pesan hasil perintah HP juga tidak lagi menampilkan kode HTTP.
- **Nomor karyawan** pada peringatan hanya terlihat oleh akun yang memiliki hak melihat data pemegang perangkat. Akun tanpa hak tersebut tidak melihat nomor karyawan.
- Email dan Telegram peringatan dikirim dalam bahasa Indonesia.

## Dokumen terkait

- [Catatan rilis 0.5.0](../40-Update/Temuan-Update-0.5.0.md)
- [Menu lama ke menu baru](Menu-Lama-ke-Baru.md)
- [Panduan operasional lisensi](Operasional-Lisensi.md)
