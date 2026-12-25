# Temuan update 0.3.0 dan 0.2.9 ke 0.4.0 (apa yang diuji, apa yang belum)

Catatan teknis, diperbarui 2026-12-25. Nilai SHA-256 dan ukuran berkas ada di `01-INSTALLER/SHA256SUMS.txt` dan `RINGKASAN-ARTEFAK.md`.

**Cara membaca catatan ini.** Paket 0.4.0 dirakit beberapa kali. Tiap baris menyebut rakitan yang diuji:

- **Terakhir:** commit `e7f1611`, APK `versionCode` 24. Ini paket yang Anda pegang.
- **Sebelumnya:** rakitan perbaikan sebelum `e7f1611`.
- **Pertama:** commit `f3d785c`, 2026-12-24.

Semua uji dilakukan di lingkungan uji: kontainer, Docker, mesin virtual, dan emulator.

## Diuji dan berhasil pada paket terakhir

| Hal | Lingkungan |
|---|---|
| License Server dan MDM: pasang baru, wizard, login 2FA, backup dari layar | Docker |
| Update MDM dari 0.3.0, data dan login utuh | Docker |
| License Server dan MDM `amd64` offline: pasang baru, wizard, login 2FA | kontainer systemd Ubuntu 24.04 tanpa jaringan |
| Update MSI License Server dari 0.3.0, data pelanggan utuh | VM Windows 11 |
| Update MDM dari dashboard 0.3.0: backup diblokir tercatat `rolled_back`, unggah ulang berhasil | VM Windows 11 |
| Dialog **Lepas perangkat** untuk PC Windows tanpa wipe, QR, atau ADB | VM Windows 11 |
| PC dengan agen 0.3.0 tetap tampil terhubung di server 0.4.0 (dipantau 22 menit) | VM Windows 11 |

<!-- MENUNGGU-TAHAP-D -->

## Diuji dan berhasil pada rakitan sebelumnya

| Hal | Lingkungan dan rakitan |
|---|---|
| MDM Linux: pulih dari pemasangan 0.3.0 yang gagal, `uninstall` dan `--purge`, `upgrade` di atas 0.4.0, `upgrade` gagal kembali otomatis | kontainer Ubuntu 24.04; sebelumnya |
| License Server Linux: update dari 0.3.0, backup dari layar, `--purge` lalu pasang baru | kontainer Ubuntu 24.04; sebelumnya |
| Peta Indonesia dipasang dengan skrip (PowerShell 5.1, PowerShell 7, Git Bash) dan ubinnya tersaji | Docker; sebelumnya |
| Arsip layar MDM dipulihkan ke server baru yang kosong; arsip layar License Server dipulihkan | Docker; sebelumnya |
| Restart `api` tidak lagi membuat `web` menjawab `502` | Docker; sebelumnya |
| Update License Server dari 0.3.0, mundur kedua produk ke 0.3.0, penolakan arsip rusak atau frasa sandi salah | Docker; pertama |
| License Server Linux: mundur ke 0.3.0 | kontainer Ubuntu 24.04; pertama |
| MSI: pasang baru, reboot (layanan siap dalam 3 menit), update, mundur dengan pemulihan, copot, `PURGE=1` | VM Windows 11; sebelumnya <!-- MENUNGGU-TAHAP-D --> |
| MDM MSI: update berhenti dengan `1603` bila backup gagal | VM Windows 11; sebelumnya <!-- MENUNGGU-TAHAP-D --> |
| Agen Windows: update dari 0.3.0 dan dari paket 32-bit, mundur, pendaftaran lewat skrip, perintah dashboard, dan manual | VM Windows 11; sebelumnya <!-- MENUNGGU-TAHAP-D --> |
| Peta lewat `Pasang-Peta.cmd`; backup dari layar lalu `restore` di server yang sama | VM Windows 11; sebelumnya <!-- MENUNGGU-TAHAP-D --> |
| Agen Android: pendaftaran lewat ADB, kebijakan, perintah, kiosk, update dari 0.3.0 | emulator Android 15, APK rilis versi 22; pertama |
| Agen Android: status perintah perbarui aplikasi dan restart | emulator Android 15, APK uji (bukan APK rilis); sebelumnya |
| Lisensi sampai aktif di MDM, tambah jatah, kedaluwarsa, pencabutan, jalur tanpa internet | program MDM **uji** dengan kunci License Server uji, bukan program rilis; pertama |
| Notifikasi email dan Telegram | penerima palsu lokal, program MDM uji; pertama |

## Belum diuji

| Hal | Catatan |
|---|---|
| HP Android fisik dan QR pada HP reset pabrik | perlu perangkat dan alamat HTTPS publik |
| APK rilis versi 24 di perangkat atau emulator | |
| Windows Server, PC Windows fisik | uji Windows memakai VM Windows 11 |
| Server Linux fisik, `arm64`, arsip `online`, Debian | |
| Lisensi dari License Server vendor pada paket rilis | paket rilis hanya mempercayai kunci vendor |
| Pengiriman email dan Telegram ke penerima sungguhan | |
| Update dari 0.2.9 | |
| Update dashboard online 1 klik, jendela terjadwal, tombol **Rollback**; update mandiri License Server; ganti identitas server | |
| Perbaikan MSI (`msiexec /f`) tidak lagi me-restart server sendiri | sudah diperbaiki di kode <!-- MENUNGGU-TAHAP-D --> |

## Batasan yang diketahui

- Riwayat pembaruan dashboard yang berhasil bisa tampil dua baris untuk satu pembaruan.
- Tugas **Backup server ini** dan **Perbarui versi server** dari License Server belum bisa disetujui dari layar MDM.
- Setelah mengganti versi peta di Docker, kontainer `api` perlu dimulai ulang.

## Kegagalan yang ditemukan dan diperbaiki

Sudah diuji ulang pada paket rilis:

- **MDM Linux** (0.2.9, 0.3.0, dan rakitan pertama 0.4.0): installer tidak menyiapkan hak akses database, sehingga server tidak menyala. Menjalankan installer 0.4.0 lagi memperbaikinya.
- **Docker:** pemasang peta gagal untuk paket di atas 2 GB; dashboard `502` sesudah `api` dibuat ulang; backup dari layar License Server tidak bisa dibuat; backup MDM gagal bila peta terpasang, dan arsipnya tidak memuat kunci utama.
- **Windows:** MSI agen berupa paket 32-bit; update MSI MDM tetap jalan walau backup gagal; update dashboard yang gagal tertulis berjalan terus dan tidak bisa diulang; PC Windows yang sehat tampil terputus (baru diuji dengan agen 0.3.0). <!-- MENUNGGU-TAHAP-D -->

Diperbaiki di kode, belum diuji ulang pada paket rilis:

- **Lisensi:** membatalkan satu lisensi format lama mencabut semua paket; tugas sinkron lisensi gagal; daftar "Semua lisensi" kosong untuk server berpaket; kesiapan rotasi kunci salah hitung.
- **Dashboard:** layar tugas konsol pusat tidak bisa menyetujui atau menolak; hapus aplikasi grup tanpa konfirmasi.
- **Backup:** arsip dari layar MDM Docker tidak memuat katalog APK.
- **Android:** status perintah perbarui aplikasi dan restart tertahan. Perbaikannya sudah dibuktikan dengan APK uji di emulator, belum dengan APK rilis.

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
