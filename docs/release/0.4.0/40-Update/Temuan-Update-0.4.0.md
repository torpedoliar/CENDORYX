# Temuan update 0.3.0 dan 0.2.9 ke 0.4.0 (apa yang diuji, apa yang belum)

Catatan teknis, diperbarui 2026-12-25. Nilai SHA-256 dan ukuran berkas ada di `01-INSTALLER/SHA256SUMS.txt` dan `RINGKASAN-ARTEFAK.md`.

**Cara membaca catatan ini.** Paket 0.4.0 dirakit beberapa kali. Tiap baris menyebut rakitan yang diuji:

- **Uji terakhir:** commit `e7f1611`, APK `versionCode` 24.
- **Sebelumnya:** rakitan perbaikan sebelum `e7f1611`.
- **Pertama:** commit `f3d785c`, 2026-12-24.

Semua uji dilakukan di lingkungan uji: kontainer, Docker, mesin virtual, dan emulator. Perbaikan yang masuk sesudah `e7f1611` belum diuji; daftarnya ada di bagian perbaikan di bawah.

## Diuji dan berhasil pada uji terakhir

| Hal | Lingkungan |
|---|---|
| License Server dan MDM: pasang baru, wizard, login 2FA, backup dari layar | Docker |
| Update MDM dari 0.3.0, data dan login utuh | Docker |
| License Server dan MDM `amd64` offline: pasang baru, wizard, login 2FA | kontainer systemd Ubuntu 24.04 tanpa jaringan |
| Update MSI License Server dan MDM dari 0.3.0, lalu mundur ke 0.3.0 dengan pemulihan cadangan | VM Windows 11 |
| Update MDM dari dashboard 0.3.0: backup diblokir menghentikan update dan tercatat `rolled_back`, unggah ulang berhasil | VM Windows 11 |
| Update agen dari 0.3.0 ke 64-bit, daftar ulang PC sesudah **Lepas perangkat** | VM Windows 11 |
| Dialog **Lepas perangkat** untuk PC Windows tanpa wipe, QR, atau ADB | VM Windows 11 |
| Agen 0.3.0 dan 0.4.0 tetap tampil terhubung; agen yang dimatikan tampil terputus sekitar 20 menit kemudian | VM Windows 11 |
| Perbaikan (*repair*) MSI agen, License Server, dan MDM tanpa restart sendiri | VM Windows 11 |
| Perintah restore dari layar Backup | VM Windows 11 |
| License Server: daftar **Semua lisensi**, kesiapan kunci pengganti, backup dari layar dan terjadwal, restore arsip layar, pemulihan dengan paket pemulihan | Docker |
| Tugas dari License Server (setujui, tolak, sinkronkan lisensi), membatalkan lisensi format lama tanpa mencabut paket, lisensi tanpa internet | Docker, program MDM **uji** dengan kunci License Server uji |
| Konfirmasi hapus aplikasi grup (PC Windows dilewati); backup MDM berisi katalog APK dan kunci utama, juga saat peta terpasang | Docker, program MDM **uji** |

## Diuji dan berhasil pada rakitan sebelumnya

| Hal | Lingkungan dan rakitan |
|---|---|
| MDM Linux: pulih dari pemasangan 0.3.0 yang gagal, `uninstall` dan `--purge`, `upgrade` di atas 0.4.0, `upgrade` gagal kembali otomatis | kontainer Ubuntu 24.04; sebelumnya |
| License Server Linux: update dari 0.3.0, backup dari layar, `--purge` lalu pasang baru | kontainer Ubuntu 24.04; sebelumnya |
| Peta Indonesia dipasang dengan skrip (PowerShell 5.1, PowerShell 7, Git Bash) dan ubinnya tersaji | Docker; sebelumnya |
| Arsip layar MDM dipulihkan ke server baru yang kosong | Docker; sebelumnya |
| Restart `api` tidak lagi membuat `web` menjawab `502` | Docker; sebelumnya |
| Update License Server dari 0.3.0, mundur kedua produk ke 0.3.0, penolakan arsip rusak atau frasa sandi salah | Docker; pertama |
| License Server Linux: mundur ke 0.3.0 | kontainer Ubuntu 24.04; pertama |
| MSI: pasang baru, reboot (layanan siap dalam 3 menit), copot, `PURGE=1` | VM Windows 11; sebelumnya |
| Agen Windows: update dari paket 32-bit, mundur, pendaftaran lewat skrip, perintah dashboard, dan manual | VM Windows 11; sebelumnya |
| Peta lewat `Pasang-Peta.cmd` | VM Windows 11; sebelumnya |
| Agen Android: pendaftaran lewat ADB, kebijakan, perintah, kiosk, update dari 0.3.0 | emulator Android 15, APK rilis versi 22; pertama |
| Agen Android: status perintah perbarui aplikasi dan restart | emulator Android 15, APK uji (bukan APK rilis); sebelumnya |
| Lisensi sampai aktif di MDM, tambah jatah, kedaluwarsa, pencabutan | program MDM **uji** dengan kunci License Server uji; pertama |
| Notifikasi email dan Telegram | penerima palsu lokal, program MDM uji; pertama |

## Belum diuji

| Hal | Catatan |
|---|---|
| HP Android fisik dan QR pada HP reset pabrik | perlu perangkat dan alamat HTTPS publik |
| APK rilis versi 24 dan 25 di perangkat atau emulator | |
| Windows Server, PC Windows fisik | uji Windows memakai VM Windows 11 |
| Server Linux fisik, `arm64`, arsip `online`, Debian | |
| Lisensi dari License Server vendor pada paket rilis | paket rilis hanya mempercayai kunci vendor |
| Pengiriman email dan Telegram ke penerima sungguhan | |
| Update dari 0.2.9 | |
| Update dashboard online 1 klik, jendela terjadwal, tombol **Rollback**; update mandiri License Server; ganti identitas server | |

## Batasan yang diketahui

- Pada uji terakhir, riwayat pembaruan dashboard yang berhasil tampil dua baris untuk satu pembaruan. Sudah diperbaiki di kode (lihat daftar di bawah).
- Tugas **Backup server ini** dan **Perbarui versi server** dari License Server belum bisa disetujui dari layar MDM.
- Bila jawaban License Server hilang tepat saat MDM memulai tugas, tugas itu berhenti dan perlu dibatalkan lalu dibuat ulang. Layar License Server tidak menampilkan tombol **Batalkan** pada status **Sedang dijalankan**, jadi tunggu sampai tugas **Kedaluwarsa**.
- Sebab gagal tugas **Sinkronkan lisensi** belum tampil di License Server.
- Setelah mengganti versi peta di Docker, kontainer `api` perlu dimulai ulang.

## Kegagalan yang ditemukan dan diperbaiki

Sudah diuji ulang:

- **MDM Linux** (0.2.9, 0.3.0, dan rakitan pertama 0.4.0): installer tidak menyiapkan hak akses database, sehingga server tidak menyala. Menjalankan installer 0.4.0 lagi memperbaikinya.
- **Docker:** pemasang peta gagal untuk paket di atas 2 GB; dashboard `502` sesudah `api` dibuat ulang; backup dari layar License Server tidak bisa dibuat; backup MDM gagal bila peta terpasang.
- **Windows:** MSI agen berupa paket 32-bit; update MSI MDM tetap jalan walau backup gagal; update dashboard yang gagal tertulis berjalan terus dan tidak bisa diulang; PC yang sehat tampil terputus; perbaikan MSI me-restart server sendiri.
- **Lisensi dan dashboard** (dengan program MDM uji, kecuali yang di License Server): membatalkan lisensi format lama mencabut semua paket; tugas sinkron lisensi gagal; daftar "Semua lisensi" kosong; kesiapan rotasi kunci salah hitung; tugas pusat tidak bisa disetujui atau ditolak; hapus aplikasi grup tanpa konfirmasi; arsip backup tidak memuat katalog APK dan kunci utama.
- **Android** (dengan APK uji): status perintah perbarui aplikasi dan restart tertahan.

Diperbaiki sesudah `e7f1611`, belum diuji:

- Perbaikan (*repair*) MSI MDM sesudah update dari dashboard lalu restore gagal `1603`. Jalan keluarnya ada di `../00-Panduan/90-Masalah-Umum.md`. <!-- MENUNGGU-UJI-AKHIR -->
- Riwayat pembaruan tampil dua baris, dan alasan gagal dari installer tidak tampil di layar. <!-- MENUNGGU-UJI-AKHIR -->
- Fitur Professional belum terkunci di edisi Essential (`../00-Panduan/94-Edisi-Essential.md`). <!-- MENUNGGU-UJI-AKHIR -->
- Helpdesk bisa menghapus isi HP (wipe) lewat API; sekarang hanya pemilik dan admin. <!-- MENUNGGU-UJI-AKHIR -->
- Peran tanpa izin masih bisa membuka **Tambah HP** lalu ditolak. <!-- MENUNGGU-UJI-AKHIR -->
- Tugas yang disetujui saat License Server terputus tidak pernah dijalankan. Sekarang persetujuan dikirim ulang, dan lewat tenggat tugas menjadi **Kedaluwarsa**. <!-- MENUNGGU-UJI-AKHIR -->
- Mengimpor berkas lisensi yang isinya sama dengan yang terpasang tidak mengalihkan MDM ke mode offline. <!-- MENUNGGU-UJI-AKHIR -->
- Layar tugas License Server tidak menampilkan sebab tugas gagal. Sekarang tampil bila MDM mengirimnya. <!-- MENUNGGU-UJI-AKHIR -->

## Database dan format

Tidak ada migrasi baru sejak 0.3.0 (terakhir License Server `0015`, MDM `0067` dan `0068`). Hak akses database (`app-role.sql`, `license-server-role.sql`) bertambah. Format lisensi tetap v2 dan v3.

## Perubahan perilaku yang menyentuh update

- License Server 0.4.0 membuat Kode Koneksi hanya bila URL publiknya `https`. MDM sebelum 0.4.0 tidak punya kolom Kode Koneksi.
- Penandatanganan tanpa internet menghasilkan v3 untuk MDM 0.3.0 ke atas, juga bila database License Server tidak lagi mencatat servernya.
- `cendoryx-admin license activate` menolak berkas v2 bila set v3 sudah terpasang.
- MDM yang sudah berlisensi v3 menolak kode aktivasi tanpa menghabiskannya.
- Update MSI MDM berhenti dengan `1603` bila backup sebelum update gagal. Folder data kosong pada server 0.3.0 atau 0.2.9 memicunya; lihat `60-Update-Windows-MSI.md`.

## Rilis lewat dashboard

Manifest 0.4.0 rakitan pertama memakai `channel: pilot` dan `min_from_version: 0.1.0`. Rilis harus terlihat pada saluran yang dipilih MDM sebelum tombol **Update sekarang** menawarkannya.
