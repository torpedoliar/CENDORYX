# Mengelola HP sehari-hari

Panduan ini menjelaskan apa yang terjadi di HP sesudah Anda menekan tombol di dashboard MDM.

Semua di bawah ini baru dicoba di emulator Android 15, belum pada paket akhir. **Belum diuji:** HP fisik, scan QR pabrik, reset pabrik sungguhan, pemakaian baterai, dan Android selain 15.

## 1. Sebelum update: periksa grup

**PENTING:** begitu server diperbarui, HP di grup **tanpa kebijakan** bebas dari aturan lamanya. Sebelum update, buka **Grup & Aplikasi**, **Grup**. Grup yang HP-nya masih harus dibatasi wajib punya kebijakan terbit.

Sesudah update, memindahkan HP ke grup tanpa kebijakan juga mencabut aturan lama.

<!-- MENUNGGU-UJI-AKHIR: update dengan grup tanpa kebijakan -->

## 2. Melepas HP

Melepas HP berjalan dua tahap:

1. Anda menekan **Lepas perangkat**. HP langsung keluar dari organisasi dan jatahnya bebas.
2. HP mencabut pembatasan saat tersambung ke server. Selama belum, HP tampil di bagian **Sedang dilepas**.

Bila HP offline, dashboard menampilkan batas tanggalnya. Lewat tanggal itu, HP tetap memakai aturan lama. Jalan keluarnya: daftarkan ulang lewat USB (bagian 9), lalu lepas lagi; atau reset pabrik.

**Jangan pakai ini untuk HP hilang.** Pilih **Hilang / Dicuri** (bagian 8).

**HP yang sudah dilepas dengan 0.4.0 awal atau versi lebih lama** masih memakai aturan lama. Daftarkan ulang HP itu, lalu lepas lagi. Bila USB debugging ikut diblokir, hanya reset pabrik lewat menu pemulihan HP yang bisa.

<!-- MENUNGGU-UJI-AKHIR: lepas HP online, offline, dan lewat batas tanggal -->

## 3. Status Offline

HP baru tertulis **Offline** sesudah 20 menit tidak menghubungi server. HP yang baru dimatikan masih tampil **Online** selama itu.

<!-- MENUNGGU-UJI-AKHIR: batas 20 menit -->

## 4. Kecepatan perintah

Dengan aplikasi Cendoryx terbaru, perintah biasanya sampai dalam hitungan detik. Perintah bisa terlambat bila layar HP sudah lama mati dan HP tidak dicas.

- Di HP, buka aplikasi Cendoryx, tekan **Matikan Optimasi Baterai**, lalu setujui.
- Bila ada proxy di depan server agent (port `8443`), batas waktu koneksinya minimal 300 detik (`../10-Instalasi-MDM/33-Reverse-Proxy.md`).

<!-- MENUNGGU-UJI-AKHIR: kecepatan perintah -->

## 5. Kiosk satu aplikasi

HP benar-benar terkunci ke satu aplikasi. Ini perlu aplikasi Cendoryx terbaru di HP (`versionCode` 28). Urutannya:

1. Perbarui server.
2. Perbarui aplikasi Cendoryx di HP (`../40-Update/64-Update-Android-APK.md`).
3. Baru terbitkan kiosk.

HP dengan aplikasi lama membuat penerbitan ditolak. HP lama yang dipindah ke grup kiosk tampil **Gagal**: **HP belum terkunci ke aplikasi**.

**PIN keluar.** Di HP, tekan Back (atau restart HP) sampai layar kiosk Cendoryx tampil, ketuk judulnya 5 kali, lalu isi PIN. Kiosk dijeda 15 menit; tombol **Lanjutkan kiosk** di dashboard mengunci lagi. Tanpa PIN keluar, kiosk hanya bisa dibuka dari dashboard.

**Aplikasi yang terus crash.** Dashboard menulis **Aplikasi kiosk terus tertutup sendiri**. HP tetap terkunci dan aplikasi dicoba lagi tiap 60 detik. Pasang versi aplikasi yang sudah diperbaiki. Di Android 8, tutup dulu pesan error di layar HP.

<!-- MENUNGGU-UJI-AKHIR: kiosk satu aplikasi, PIN keluar, crash, Android 8 -->

## 6. Kata sandi wajib

Bila kebijakan mewajibkan PIN dan HP belum punya, dashboard menulis **Menunggu**: **HP belum memasang PIN atau sandi kunci layar**. Status itu bertahan sampai pemegang HP membuat PIN lewat notifikasi **Kunci layar wajib dipasang**. Di HP yang sedang kiosk, pakai perintah **Reset kunci layar**.

<!-- MENUNGGU-UJI-AKHIR: status menunggu PIN -->

## 7. Check in dan kirim file

- Check in yang ditolak tampil di HP dengan alasannya, misalnya **Check in ditolak: Employee ID tidak dikenal atau nonaktif**.
- **Kirim file** (di halaman HP) menerima file maksimal 100 MB. HP menyimpannya di folder Download.

<!-- MENUNGGU-UJI-AKHIR: check in ditolak dan kirim file -->

## 8. Hapus isi HP (Hilang / Dicuri)

| Yang tampil | Artinya | Yang dilakukan |
|---|---|---|
| **Diterima HP** | HP sudah menerima perintah. Ini belum berarti datanya terhapus. | Tunggu. |
| **Belum pasti** | HP melaporkan reset gagal, tetapi reset masih bisa jalan. | Periksa HP-nya. |
| Gagal: **HP menghubungi server lagi** | Reset tidak terjadi dan data masih ada. | Kirim ulang hapus data, atau lepas HP. |

Bila HP sudah menerima perintah lalu tidak ada kabar selama 45 menit, HP dilepas otomatis.

**Yang tidak bisa diketahui server:** apakah data benar-benar terhapus. HP yang mati atau kehilangan jaringan sebelum reset selesai juga akan dilepas. Untuk data penting, ganti juga kata sandi akun yang ada di HP itu.

<!-- MENUNGGU-UJI-AKHIR: hapus isi HP, gagal, dan lepas otomatis -->

## 9. Skrip USB

- **SUKSES** hanya tampil bila server benar-benar menerima HP itu. Bila **GAGAL**, baca sebab dan langkahnya di ringkasan skrip.
- Komputer teknisi harus bisa menjangkau server agent (port `8443`), bukan hanya dashboard.
- Skrip yang diunduh sebelum update: hapus, lalu unduh ulang.
- Untuk HP yang sudah pernah didaftarkan, jalankan dengan `-Reprovision` (`.ps1`) atau `--reprovision` (`.sh`).

<!-- MENUNGGU-UJI-AKHIR: skrip USB -->

## 10. Riwayat aktivitas, laporan, dan peringatan

- **Laporan**, **Riwayat aktivitas** berupa kalimat, misalnya "Budi mengirim perintah Bunyikan ke HP Gudang 3". Bisa disaring menurut pelaku, sasaran, dan tanggal. Kode aslinya ada di rincian.

<!-- MENUNGGU-UJI-AKHIR: tampilan Riwayat aktivitas masih dikerjakan -->

- Laporan memakai istilah yang lebih awam, dan judul kolom CSV mengikuti bahasa.
- Email dan Telegram peringatan berbahasa Indonesia, menyebut nama HP dan yang perlu dilakukan. Email pembaruan dan email uji masih berbahasa Inggris.

<!-- MENUNGGU-UJI-AKHIR: laporan, email, dan Telegram -->
