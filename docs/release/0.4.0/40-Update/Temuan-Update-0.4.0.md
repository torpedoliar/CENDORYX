# Temuan update 0.3.0 dan 0.2.9 ke 0.4.0 (apa yang diuji, apa yang belum)

Catatan teknis, diperbarui 2026-12-25. Nilai SHA-256 dan ukuran berkas ada di `01-INSTALLER/SHA256SUMS.txt` dan `RINGKASAN-ARTEFAK.md`.

**Cara membaca catatan ini.** Uji pada 2026-12-24 memakai paket 0.4.0 rakitan pertama (commit `f3d785c`). Uji itu menemukan kegagalan yang kemudian diperbaiki di kode (sampai `293d7cf`). Saat catatan ini ditulis, **perbaikannya belum diuji ulang pada paket rilis rakitan ulang**. "Berhasil" di bawah berlaku untuk paket pertama.

## Diuji dan berhasil

| Hal | Cara |
|---|---|
| License Server dan MDM Docker: pasang baru tanpa internet, wizard, 2FA, data bertahan sesudah restart | arsip image paket |
| `backup-license-server.sh` dan `backup.sh`, pemulihannya, serta penolakan arsip rusak atau frasa sandi salah | Docker |
| Update 0.3.0 ke 0.4.0 dan mundur ke 0.3.0, kedua produk | Docker |
| License Server Linux `amd64` offline: pasang baru, update 0.3.0 ke 0.4.0, mundur ke 0.3.0 | kontainer systemd Ubuntu 24.04 tanpa jaringan |
| Peta Indonesia tampil sesudah disalin ke volume secara manual | Docker |
| Agen Android: pendaftaran lewat USB, kebijakan, perintah, kiosk, update 0.3.0 ke 0.4.0 | emulator Android 15 |
| Dashboard MDM dan License Server: alur utama di layar, peran, riwayat aktivitas | peramban, HP dan PC tiruan |
| Lisensi sampai aktif di MDM, tambah jatah, kedaluwarsa, pencabutan, jalur tanpa internet | program MDM **uji** dengan kunci License Server uji, bukan program rilis |
| MSI: hash, isi paket, ekstraksi tanpa memasang | pemeriksaan berkas di Windows |

## Belum diuji

| Hal | Sebab |
|---|---|
| **Pemasangan, update, mundur, dan penghapusan MSI di Windows** (License Server, MDM, agen), layanan Windows, serta pemasang peta MSI | Uji pasang di Windows **belum selesai**: mesin virtual disiapkan, tetapi Windows belum terpasang karena RAM komputer uji tidak cukup |
| Semua perbaikan pada daftar berikutnya, dijalankan dari paket rilis | paket rakitan ulang belum diuji |
| Aktivasi lisensi dari ujung ke ujung dengan program MDM rilis | MDM rilis hanya mempercayai kunci vendor |
| HP fisik, PC Windows nyata, QR pada HP reset pabrik | tidak ada perangkat dan alamat HTTPS publik |
| Linux `arm64`, arsip `online`, Debian; update dari 0.2.9 | tidak dijalankan |
| Update dari dashboard, update mandiri License Server, ganti identitas server | tidak ada pembaru di lingkungan uji |

## Kegagalan yang ditemukan dan diperbaiki di kode

- **MDM Linux** (0.2.9, 0.3.0, dan 0.4.0 pertama): installer tidak menyiapkan hak akses database, sehingga server tidak menyala. Sandi peran backup tidak dikirim ke langkah migrasi dan kegagalannya tertelan. Menjalankan installer 0.4.0 lagi memperbaikinya.
- **Backup:** License Server Docker tidak bisa membuat backup dari layar; backup MDM Docker gagal bila peta terpasang, dan arsipnya tidak memuat katalog APK serta kunci utama.
- **Lisensi:** membatalkan satu lisensi format lama mencabut semua paket; tugas sinkron lisensi gagal; daftar "Semua lisensi" kosong untuk server berpaket; kesiapan rotasi kunci salah hitung.
- **Dashboard:** layar tugas konsol pusat tidak bisa menyetujui atau menolak; hapus aplikasi grup tanpa konfirmasi.
- **Windows:** MSI agen berupa paket 32-bit; update MSI MDM tetap jalan walau backup gagal.
- **Docker:** pemasang peta di Windows gagal untuk paket di atas 2 GB; dashboard `502` sesudah `api` dibuat ulang.
- **Android:** status perintah perbarui aplikasi dan restart tertahan.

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
