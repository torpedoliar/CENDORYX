# Mengelola HP sehari-hari

Panduan ini menjelaskan apa yang terjadi di HP sesudah Anda menekan tombol di dashboard MDM.

Perilaku di bawah dicoba dengan paket akhir di emulator Android 15 saja, kecuali disebut lain; pada uji itu `api` MDM memakai build uji. **Belum diuji:** HP fisik, scan QR pabrik, reset pabrik sungguhan, pemakaian baterai, dan Android selain 15.

## 1. Sebelum update: periksa grup

**PENTING:** begitu server diperbarui, HP di grup **tanpa kebijakan** bebas dari aturan lamanya. Sebelum update, buka **Grup & Aplikasi**, **Grup**. Grup yang HP-nya masih harus dibatasi wajib punya kebijakan terbit.

Sesudah update, memindahkan HP ke grup tanpa kebijakan juga mencabut aturan lama.

Pindah HP ke grup tanpa kebijakan sudah diuji. Update server saat HP sudah berada di grup seperti itu belum diuji.

## 2. Melepas HP

Melepas HP berjalan dua tahap:

1. Anda menekan **Lepas perangkat**. HP langsung keluar dari organisasi dan jatahnya bebas.
2. HP mencabut pembatasan saat tersambung ke server. Selama belum, HP tampil di bagian **Sedang dilepas**.

Bila HP offline, dashboard menampilkan batas tanggalnya. Lewat tanggal itu, HP tetap memakai aturan lama. Jalan keluarnya: daftarkan ulang lewat USB (bagian 9), lalu lepas lagi; atau reset pabrik.

**Jangan pakai ini untuk HP hilang.** Pilih **Hilang / Dicuri** (bagian 8).

**HP yang sudah dilepas dengan 0.4.0 awal atau versi lebih lama** masih memakai aturan lama. Daftarkan ulang HP itu, lalu lepas lagi. Bila USB debugging ikut diblokir, hanya reset pabrik lewat menu pemulihan HP yang bisa.

Sesudah dilepas, layar aplikasi Cendoryx di HP masih bisa menulis "Device Owner: yes" dan "HTTP 401"; itu tidak berarti HP masih dikelola. Lepas HP offline diuji dengan aplikasi versi uji sebelumnya; lewat batas tanggal belum diuji.

## 3. Status Offline

HP baru tertulis **Offline** sesudah 20 menit tidak menghubungi server. HP yang baru dimatikan masih tampil **Online** selama itu.

Batas 20 menit diuji pada rakitan perbaikan sebelumnya, belum diulang pada paket akhir.

## 4. Kecepatan perintah

Dengan aplikasi Cendoryx terbaru, perintah biasanya sampai dalam hitungan detik. Perintah bisa terlambat bila layar HP sudah lama mati dan HP tidak dicas. Lokasi tidak ikut secepat itu: titik baru dikirim mengikuti sinkron berkala, sekitar 15 menit.

- Di HP, buka aplikasi Cendoryx, tekan **Matikan Optimasi Baterai**, lalu setujui.
- Bila ada proxy di depan server agent (port `8443`), batas waktu koneksinya minimal 300 detik (`../10-Instalasi-MDM/33-Reverse-Proxy.md`).

Di emulator, 20 pesan berurutan sampai dalam 2 detik.

## 5. Kiosk satu aplikasi

HP benar-benar terkunci ke satu aplikasi. Ini perlu aplikasi Cendoryx terbaru di HP (`versionCode` 28). Urutannya:

1. Perbarui server.
2. Perbarui aplikasi Cendoryx di HP (`../40-Update/64-Update-Android-APK.md`).
3. Baru terbitkan kiosk.

HP dengan aplikasi lama membuat penerbitan ditolak. HP lama yang dipindah ke grup kiosk tampil **Gagal**: **HP belum terkunci ke aplikasi**.

**PIN keluar.** Di HP, tekan Back (atau restart HP) sampai layar kiosk Cendoryx tampil, ketuk judulnya 5 kali, lalu isi PIN. Kiosk dijeda 15 menit; tombol **Lanjutkan kiosk** di dashboard mengunci lagi. Tanpa PIN keluar, kiosk hanya bisa dibuka dari dashboard.

**Aplikasi yang terus crash.** Dashboard menulis **Aplikasi kiosk terus tertutup sendiri**. HP tetap terkunci dan aplikasi dicoba lagi tiap 60 detik. Pasang versi aplikasi yang sudah diperbaiki. Di Android 8, tutup dulu pesan error di layar HP.

PIN keluar diuji pada rakitan perbaikan sebelumnya. Android 8 belum diuji.

## 6. Kata sandi wajib

Bila kebijakan mewajibkan PIN dan HP belum punya, dashboard menulis **Menunggu**: **HP belum memasang PIN atau sandi kunci layar**. Status itu bertahan sampai pemegang HP membuat PIN lewat notifikasi **Kunci layar wajib dipasang**. Di HP yang sedang kiosk, pakai perintah **Reset kunci layar**.

## 7. Check in dan kirim file

- Check in yang ditolak tampil di HP dengan alasannya, misalnya **Check in ditolak: Employee ID tidak dikenal atau nonaktif**.
- **Kirim file** (di halaman HP) menerima file maksimal 100 MB. HP menyimpannya di folder Download.

## 8. Hapus isi HP (Hilang / Dicuri)

| Yang tampil | Artinya | Yang dilakukan |
|---|---|---|
| **Diterima HP** | HP sudah menerima perintah. Ini belum berarti datanya terhapus. | Tunggu. |
| **Belum pasti** | HP melaporkan reset gagal, tetapi reset masih bisa jalan. | Periksa HP-nya. |
| Gagal: **HP menghubungi server lagi** | Reset tidak terjadi dan data masih ada. | Kirim ulang hapus data, atau lepas HP. |

Bila HP sudah menerima perintah lalu tidak ada kabar selama 45 menit, HP dilepas otomatis.

**Yang tidak bisa diketahui server:** apakah data benar-benar terhapus. HP yang mati atau kehilangan jaringan sebelum reset selesai juga akan dilepas. Untuk data penting, ganti juga kata sandi akun yang ada di HP itu.

Diuji: reset yang ditolak Android ditandai gagal, muncul peringatan **Hapus data HP perlu diperiksa**, dan HP tidak dilepas. Reset yang berhasil dan lepas otomatis 45 menit belum diuji.

## 9. Skrip USB

- **SUKSES** hanya tampil bila server benar-benar menerima HP itu. Bila **GAGAL**, baca sebab dan langkahnya di ringkasan skrip.
- Komputer teknisi harus bisa menjangkau server agent (port `8443`), bukan hanya dashboard. Bila tidak bisa, skrip menulis **GAGAL** walaupun HP mungkin sudah terdaftar; periksa menu **Perangkat**.
- HP yang ditolak karena jatah penuh bisa mendaftar sendiri sesudah jatah ditambah. Periksa menu **Perangkat** sebelum menjalankan skrip lagi.
- Skrip yang diunduh sebelum update: hapus, lalu unduh ulang.
- Untuk HP yang sudah dilepas dan akan didaftarkan lagi, jalankan dengan `-Reprovision` (`.ps1`) atau `--reprovision` (`.sh`). HP yang masih terdaftar ditolak; lepas dulu.

Yang diuji skrip `.ps1`; skrip `.sh` belum.

## 10. Riwayat aktivitas, laporan, dan peringatan

- **Laporan**, **Riwayat aktivitas** berupa kalimat, misalnya "Budi mengirim perintah Bunyikan ke HP Gudang 3". Bisa disaring menurut **Orang**, **HP**, serta **Dari tanggal** dan **Sampai tanggal**. Kode aslinya ada di **Rincian**.

- Laporan memakai istilah yang lebih awam, dan judul kolom CSV mengikuti bahasa.
- Email dan Telegram peringatan berbahasa Indonesia, menyebut nama HP dan yang perlu dilakukan. Email pembaruan dan email uji masih berbahasa Inggris.

Email peringatan diuji ke penerima palsu lokal. Telegram belum diuji.
