# Temuan update 0.3.0 dan 0.2.9 ke 0.4.0 (apa yang diuji, apa yang belum)

Catatan teknis, diperbarui 2026-12-26.

**Paket ini** (APK `versionCode` 28) berisi perbaikan hasil simulasi pengguna. Perilaku HP dicoba di emulator Android 15 saja. Pada uji lisensi, `api` MDM memakai build uji. Belum diuji: HP fisik, scan QR pabrik, reset pabrik sungguhan, dan baterai.

Nilai SHA-256 dan ukuran berkas ada di `01-INSTALLER/SHA256SUMS.txt` dan `RINGKASAN-ARTEFAK.md`.

**Cara membaca catatan ini.** Paket 0.4.0 dirakit beberapa kali. Tiap baris menyebut rakitan yang diuji:

- **Paket akhir:** commit `bc41b9d`, APK `versionCode` 28. Ini paket yang Anda pegang.
- **Rakitan `09d4357`:** APK `versionCode` 25, sebelum perbaikan simulasi.
- **Rakitan uji:** commit `e7f1611`, APK `versionCode` 24.
- **Sebelumnya:** rakitan perbaikan sebelum `e7f1611`.
- **Pertama:** commit `f3d785c`, 2026-12-24.

Semua uji dilakukan di lingkungan uji: kontainer, Docker, mesin virtual, dan emulator. Aktivasi lisensi dan semua perilaku MDM yang membutuhkan lisensi diuji memakai image `api` uji (kunci License Server uji), bukan image rilis. Tes otomatis pada kode paket akhir sebelum nomor versi APK dinaikkan (`2f66246`): 0 gagal (server, agen Windows, web, Android, installer).

## Diuji dan berhasil pada paket akhir

| Hal | Lingkungan |
|---|---|
| License Server dan MDM: pasang baru, wizard, login 2FA, backup dari layar | Docker |
| Update MDM dari 0.3.0 (migrasi `0069`), data dan login utuh | Docker |
| License Server dan MDM `amd64` offline: pasang baru, wizard, login 2FA | kontainer systemd Ubuntu 24.04 tanpa jaringan |
| Update MDM dari 0.3.0 (migrasi `0069`), data dan login utuh | kontainer systemd Ubuntu 24.04 tanpa jaringan |
| APK naik dari versi 25 ke 28 lewat server tanpa daftar ulang; perintah cepat; kiosk satu aplikasi (termasuk restart dan crash); PIN wajib; check in; kirim file; filter web; lihat layar; pindah ke grup tanpa kebijakan; lepas HP | emulator Android 15, `api` build uji |
| Hapus isi HP yang ditolak Android: ditandai gagal, ada peringatan, HP tidak dilepas | emulator Android 15, `api` build uji |
| Skrip USB `.ps1`: berhasil, jatah penuh, token habis, HP masih terdaftar | emulator Android 15, `api` build uji |
| License Server: tanggal paket yang habis lebih dulu, akibat pembatalan, Kode Koneksi dan kode aktivasi, Kode Koneksi dari mode offline | image License Server paket, `api` build uji |
| Email peringatan berbahasa Indonesia, laporan dan CSV, Riwayat aktivitas | penerima email palsu lokal, `api` build uji |
| License Server, MDM, dan agen Windows: pasang baru, wizard, pendaftaran lewat perintah dari layar; melepas PC | VM Windows 11 |
| Update dari 0.3.0 lewat MSI (License Server dulu, lalu MDM, migrasi `0069`), data utuh | VM Windows 11 |
| Update MDM dari 0.3.0 lewat dashboard (unggah bundel) | VM Windows 11 |
| Mundur MDM ke 0.3.0, restore arsip layar MDM | VM Windows 11 |
| Perbaikan (*repair*) MSI MDM dan License Server tanpa restart | VM Windows 11 |

## Diuji dan berhasil pada rakitan `09d4357`

| Hal | Lingkungan |
|---|---|
| License Server dan MDM: pasang baru, wizard, login 2FA, backup dari layar | Docker |
| Update MDM dari 0.3.0, data dan login utuh | Docker |
| License Server dan MDM `amd64` offline: pasang baru, wizard, login 2FA | kontainer systemd Ubuntu 24.04 tanpa jaringan |
| License Server, MDM, dan agen: pasang baru, wizard, pendaftaran agen lewat **Tambah HP** | VM Windows 11 |
| Update MDM dari dashboard: satu percobaan gagal (`rolled_back`, sebab terbaca) lalu berhasil, masing-masing satu baris | VM Windows 11 |
| Restore arsip layar MDM, lalu perbaikan (*repair*) MSI tetap berhasil | VM Windows 11 |
| Restore arsip layar License Server (`92-Backup-dan-Restore.md` bagian 6), arsip yang berisi nama berbahaya ditolak | VM Windows 11 |
| Jalan keluar `msiexec /fav` dengan MSI di disk lokal | VM Windows 11 |
| Kode aktivasi, ganti edisi, batalkan paket, impor berkas yang sama beralih ke offline | Docker, License Server rakitan `09d4357`, program MDM **uji** |
| Edisi Essential: fitur Professional terkunci di layar dan server, terbuka lagi di Professional | Docker, program MDM **uji** |
| Helpdesk tidak bisa hapus isi HP (satuan); peran tanpa izin tidak melihat **Tambah HP** | Docker, program MDM **uji** |
| Tugas yang disetujui saat License Server mati jalan tepat satu kali sesudah hidup lagi | Docker, program MDM **uji** |

## Diuji dan berhasil pada rakitan uji (`e7f1611`)

| Hal | Lingkungan |
|---|---|
| Update MSI License Server dan MDM dari 0.3.0, lalu mundur ke 0.3.0 dengan pemulihan cadangan | VM Windows 11 |
| Update agen dari 0.3.0 ke 64-bit, daftar ulang PC sesudah **Lepas perangkat**, dialognya tanpa wipe, QR, atau ADB | VM Windows 11 |
| Agen 0.3.0 dan 0.4.0 tetap tampil terhubung; agen yang dimatikan tampil terputus sekitar 20 menit kemudian | VM Windows 11 |
| Perbaikan (*repair*) MSI agen dan License Server tanpa restart sendiri | VM Windows 11 |
| License Server: daftar **Semua lisensi**, kesiapan kunci pengganti, backup dari layar dan terjadwal, restore arsip layar, pemulihan dengan paket pemulihan | Docker |
| Tugas dari License Server (setujui, tolak, sinkronkan lisensi), membatalkan lisensi format lama tanpa mencabut paket, lisensi tanpa internet | Docker, program MDM **uji** |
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
| Reset pabrik sungguhan, pemakaian baterai, Android selain 15 | |
| Pada paket akhir: restore dan mundur di Docker dan Linux; restore dan mundur License Server; update License Server di Docker dan Linux | |
| Pada paket akhir: update agen Windows, dan update dashboard yang sengaja digagalkan | |
| Pada paket akhir: dialog turun paket, lepas otomatis 45 menit, batas Offline 20 menit, PIN keluar kiosk, Telegram | |
| Windows Server, PC Windows fisik | uji Windows memakai VM Windows 11 |
| Server Linux fisik, `arm64`, arsip `online`, Debian | |
| Lisensi dari License Server vendor pada paket rilis | paket rilis hanya mempercayai kunci vendor |
| Pengiriman email dan Telegram ke penerima sungguhan | |
| Update dari 0.2.9 | |
| Lisensi habis karena lewat tanggal, tugas lewat tenggat, hapus isi HP massal | tidak diuji pada paket akhir |
| Update dashboard online 1 klik, jendela terjadwal, tombol **Rollback**; update mandiri License Server; ganti identitas server | |

## Batasan yang diketahui

- Skrip USB menulis **GAGAL** bila komputer teknisi tidak bisa menjangkau server agent, walaupun HP mungkin sudah terdaftar.
- HP yang ditolak karena jatah penuh bisa mendaftar sendiri sesudah jatah ditambah.
- Lokasi dikirim mengikuti sinkron berkala, sekitar 15 menit.
- Kosmetik: halaman PC Windows berlabel **Android** (misalnya "Android: Windows 10.0.26200"), dan Riwayat aktivitas menyebut PC sebagai **HP**.
- Lisensi yang dibatalkan tertulis **sudah berakhir** di layar MDM.
- Sebab gagal tugas **Sinkronkan lisensi** tidak tampil di License Server; lihat di layar MDM.
- Menyetujui tugas saat License Server mati menampilkan **gagal**, padahal persetujuan tercatat dan tugas jalan sendiri.
- Update dashboard License Server 0.3.0 yang gagal bisa tercatat **Berhasil** setelah License Server dipasang lewat MSI.
- Bila jawaban License Server hilang tepat saat MDM memulai tugas, tugas itu berhenti dan perlu dibatalkan lalu dibuat ulang. Layar License Server tidak menampilkan tombol **Batalkan** pada status **Sedang dijalankan**, jadi tunggu sampai tugas **Kedaluwarsa**.
- Tugas **Backup server ini** dan **Perbarui versi server** dari License Server belum bisa disetujui dari layar MDM.
- `msiexec /fav` harus memakai MSI di disk lokal; dari DVD atau USB, perbaikan berikutnya tetap gagal.
- Setelah mengganti versi peta di Docker, kontainer `api` perlu dimulai ulang.

## Kegagalan yang ditemukan dan diperbaiki

Sudah diuji ulang (rakitan dan lingkungan ada di tabel di atas):

- **MDM Linux** (0.2.9, 0.3.0, dan rakitan pertama 0.4.0): installer tidak menyiapkan hak akses database, sehingga server tidak menyala. Menjalankan installer 0.4.0 lagi memperbaikinya.
- **Docker:** pemasang peta gagal untuk paket di atas 2 GB; dashboard `502` sesudah `api` dibuat ulang; backup dari layar License Server tidak bisa dibuat; backup MDM gagal bila peta terpasang.
- **Windows:** MSI agen berupa paket 32-bit; update MSI MDM tetap jalan walau backup gagal; update dashboard yang gagal tertulis berjalan terus dan tidak bisa diulang; riwayat update tampil dua baris; PC yang sehat tampil terputus; perbaikan MSI me-restart server sendiri atau gagal `1603` sesudah restore.
- **Lisensi dan dashboard:** membatalkan lisensi format lama mencabut semua paket; tugas sinkron lisensi gagal; daftar "Semua lisensi" kosong; kesiapan rotasi kunci salah hitung; tugas pusat tidak bisa disetujui atau ditolak; persetujuan saat License Server mati tidak pernah dijalankan; impor berkas yang sama tidak beralih ke offline; fitur Professional tidak terkunci di Essential; helpdesk bisa hapus isi HP lewat API; peran tanpa izin bisa membuka **Tambah HP**; hapus aplikasi grup tanpa konfirmasi; arsip backup tidak memuat katalog APK dan kunci utama.
- **Android** (dengan APK uji): status perintah perbarui aplikasi dan restart tertahan.

## Database dan format

Tidak ada migrasi baru sejak 0.3.0 (terakhir License Server `0015`, MDM `0067` dan `0068`), kecuali MDM `0069` (dua kolom untuk lepas HP dua tahap). Hak akses database (`app-role.sql`, `license-server-role.sql`) bertambah. Format lisensi tetap v2 dan v3.

## Perubahan perilaku yang menyentuh update

- License Server 0.4.0 membuat Kode Koneksi hanya bila URL publiknya `https`. MDM sebelum 0.4.0 tidak punya kolom Kode Koneksi.
- Penandatanganan tanpa internet menghasilkan v3 untuk MDM 0.3.0 ke atas, juga bila database License Server tidak lagi mencatat servernya.
- `cendoryx-admin license activate` menolak berkas v2 bila set v3 sudah terpasang.
- MDM yang sudah berlisensi v3 menolak kode aktivasi tanpa menghabiskannya.
- Update MSI MDM berhenti dengan `1603` bila backup sebelum update gagal. Folder data kosong pada server 0.3.0 atau 0.2.9 memicunya; lihat `60-Update-Windows-MSI.md`.

## Rilis lewat dashboard

Manifest 0.4.0 rakitan pertama memakai `channel: pilot` dan `min_from_version: 0.1.0`. Rilis harus terlihat pada saluran yang dipilih MDM sebelum tombol **Update sekarang** menawarkannya.
