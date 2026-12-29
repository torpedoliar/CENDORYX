# Update Cendoryx ke 0.5.0: indeks

- **Apakah saya perlu dokumen ini?** Ya, jika Anda sudah menjalankan Cendoryx **0.4.0**, **0.3.0**, atau **0.2.9** dan akan naik ke **0.5.0**. Untuk pemasangan baru, mulai dari `00-MULAI-DI-SINI.md`.
- **Cadangan wajib:** Simpan **Paket Pemulihan Terenkripsi** License Server di luar server beserta frasa sandinya, lalu cadangkan License Server dan MDM. Salin cadangan ke luar server.
- **Berapa layanan yang berhenti:** Tergantung cara pasang; tiap panduan menyebut layanan yang berhenti sementara.
- **Titik di mana masih bisa mundur:** Dari 0.4.0 dan 0.3.0 format lisensi tidak berubah. Dari 0.2.9, begitu MDM 0.5.0 (atau 0.4.0) memeriksa ke License Server 0.5.0, lisensi berubah ke format v3 dan kembali ke 0.2.9 memerlukan pemulihan cadangan di kedua sisi.

> **PENTING sebelum update MDM:** HP di grup **tanpa kebijakan** bebas dari aturan lama begitu server diperbarui. Periksa grup dulu: `../00-Panduan/95-Mengelola-HP-Sehari-hari.md`.

> **Server multi-perusahaan?** Mulai 0.5.0, jika satu server MDM berisi lebih dari satu perusahaan, perusahaan yang belum mengisi penerima email dan Telegram sendiri berhenti menerima kiriman memakai penerima bawaan server. Satu server per perusahaan tetap susunan yang disarankan.
>
> **Versi asal 0.2.9?** Baca dulu [Migrasi-Lisensi-0.5.0.md](Migrasi-Lisensi-0.5.0.md). Sisa masa tenggang 14 hari pada lisensi lama langsung hangus saat konversi.

## Pilih dokumen sesuai cara server dipasang

| Yang diperbarui | Dokumen | Siapa yang menjalankan |
|---|---|---|
| Windows (MSI): License Server dan MDM | [60-Update-Windows-MSI.md](60-Update-Windows-MSI.md) | Operator / admin server |
| Linux | [61-Update-Linux.md](61-Update-Linux.md) | Operator / admin server (`sudo`) |
| Docker Compose | [62-Update-Docker.md](62-Update-Docker.md) | Admin host Docker |
| Dashboard web | [63-Update-dari-Web.md](63-Update-dari-Web.md) | Admin instansi |
| Agen Android (APK) | [64-Update-Android-APK.md](64-Update-Android-APK.md) | Admin instansi |
| Agen Windows (MSI) | [65-Update-Windows-Agent.md](65-Update-Windows-Agent.md) | Admin IT |
| Dampak pada lisensi dan cara mundur | [Migrasi-Lisensi-0.5.0.md](Migrasi-Lisensi-0.5.0.md) | Operator License Server dan admin MDM |

Jika Anda tidak yakin cara pemasangan server saat ini, cek dengan salah satu perintah berikut:

- Windows: `Get-Service Cendoryx` (MDM) atau `Get-Service CendoryxLicenseServer` (License Server)
- Linux: `systemctl status cendoryx` atau `systemctl status cendoryx-license-server`
- Docker: `docker compose --env-file .env -f compose.prod.yml ps` di folder MDM (atau `--env-file .env.license-server -f compose.license-server.yml` untuk License Server)

## Yang berubah di 0.5.0

- **Tampilan baru** di License Server dan MDM. Lihat [Menu lama ke menu baru](../00-Panduan/Menu-Lama-ke-Baru.md).
- **Kode Koneksi:** satu kode dari License Server yang ditempel di MDM.
- **Tambah HP** kini empat langkah: Cek syarat, Pilih perangkat, Sambungkan, Selesai.
- **Lisensi tanpa internet** setelah License Server dipulihkan diperbaiki (format v3, diperiksa dulu sebelum dibuat).
- **Agen Android** `versionCode` 29 (`0.5.0`): perintah kunci, hapus data, dan ganti sandi tidak lagi menunggu unduhan; unduhan bertahan saat jaringan putus sebentar (sampai sekitar 2 menit) dan dilanjutkan bila dikirim ulang; filter web tidak lagi menguras baterai (masalah ini ada di 0.4.0, jadi disarankan memperbarui aplikasi HP); lokasi menampilkan jam titik sebenarnya. **Agen Windows** `0.5.0`: paket 64-bit.
- **Perbaikan server:** backup dari layar, pemulihan ke server Docker baru ([Backup dan restore](../00-Panduan/92-Backup-dan-Restore.md)), installer MDM Linux, dan pembaruan MDM Windows yang kini berhenti bila backup gagal.
- **Database:** sejak 0.4.0 ada migrasi MDM `0070`, `0071`, `0072` dan License Server `0016` (dijalankan otomatis). Dari 0.3.0 ikut menjalankan `0069`; dari 0.2.9 ikut menjalankan `0015`, `0067`, dan `0068`.
- **Perilaku HP** (lepas HP, pindah grup, Offline, kiosk, hapus isi HP, skrip USB): lihat panduan `95` di atas.
- **Peta Indonesia** tetap `2026.12.16-z15` dan tidak perlu dipasang ulang.

## Urutan yang selalu berlaku

1. **License Server dulu, baru MDM.** Sebelum memperbarui MDM, pastikan License Server sehat (`/readyz`, versi `0.5.0`, dan sidik jari kunci `k1` tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`).
2. Dari 0.2.9, periksa lisensi berstatus **Masa tenggang** ([Migrasi-Lisensi-0.5.0.md](Migrasi-Lisensi-0.5.0.md)).
3. **Buat cadangan dulu** dan simpan di luar server.
4. **Jangan menghapus bersih** database, volume Docker (`down -v`), atau folder data server produksi.
5. **Satu pembaruan pada satu waktu.**
6. **Server dulu, lalu aplikasi HP, baru terbitkan kiosk satu aplikasi.**

## Bila hanya satu sisi yang diperbarui

| Keadaan | Yang terjadi |
|---|---|
| Hanya License Server 0.5.0 | MDM lama tetap berjalan. MDM lama tidak punya kolom **Kode Koneksi**; untuk server baru, pakai **Lanjutan: isi manual di MDM** pada jendela kode. |
| Hanya MDM 0.5.0 | Sambungan lama tetap berjalan. License Server lama tidak bisa membuat Kode Koneksi; di MDM buka **Cara lain**, **Hubungkan ke License Server**, lalu isi manual. |

Sesudah memperbarui License Server, buka **Pengaturan**, **Server & pemberitahuan**, dan pastikan **URL Publik Server Lisensi** diawali `https://`. Tanpa itu, **Kode Koneksi** tidak bisa dibuat.

## Kembali ke versi lama

Pasang program versi lama **dulu**, baru pulihkan cadangan yang dibuat **sebelum** pembaruan. Catat nama persis berkasnya; jangan memilih yang "terbaru". Data yang masuk sesudah cadangan dibuat akan hilang. License Server Windows harus di-*uninstall* dulu (tanpa `PURGE=1`) karena installernya menolak diturunkan. MDM Linux tidak diturunkan dengan installer lama; hubungi vendor. Status uji rollback: **Docker** (Ubuntu 24.04, Docker 29.1.3) dan **Linux** (Ubuntu 22.04, Ubuntu 24.04, Debian 12) **diuji pada paket 0.5.0** dalam container offline (bukan server fisik) untuk rollback ke 0.4.0. **Windows (VM Windows 11, bukan Windows Server):** rollback manual License Server dan MDM 0.5.0 ke 0.4.0 serta tombol Rollback (setelah MSI lama ada di `updater-cache`) lulus. Windows Server dan asal 0.3.0/0.2.9 di Windows belum diuji. Rincian: `../00-Panduan/91-Rollback-dan-Pemulihan.md`.

## Pemeriksaan prasyarat (Windows)

Dari folder `40-Update\`, jalankan skrip yang hanya membaca ini di PowerShell (server tidak diubah):

```powershell
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product license-server
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product mdm -Msi ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.5.0-x64.msi -MinFreeMB 2560
```

Kode keluar `0` berarti lulus, termasuk ruang kosong minimal **2,4 GB** untuk memeriksa peta. Skrip hanya **mencetak** SHA-256 berkas MSI; cocokkan sendiri dengan `..\01-INSTALLER\SHA256SUMS.txt`.

## Isi folder `01-INSTALLER/` pada paket 0.5.0

| Folder | Isi |
|---|---|
| `01-INSTALLER/MDM-Server/Windows/` | `cendoryx-server-0.5.0-x64.msi` |
| `01-INSTALLER/MDM-Server/Linux/` | Tarball MDM Linux online dan offline (`amd64` dan `arm64`) |
| `01-INSTALLER/MDM-Server/Docker/` | Arsip image Docker MDM `amd64` (`api`, `web`, `migrate`, `updater`), `postgres-16-linux-amd64.tar.gz`, berkas compose dan contoh `.env`, serta skrip operasi |
| `01-INSTALLER/License-Server/` | Installer License Server untuk Windows, Linux, dan Docker |
| `01-INSTALLER/Agent/Windows/` | `cendoryx-agent-0.5.0-x64.msi` |
| `01-INSTALLER/Agent/Android/` | `cendoryx-agent-0.5.0.apk` (`versionCode` 29) |

Status uji pembaruan: **Docker** (Ubuntu 24.04, Docker 29.1.3) dan **Linux** (Ubuntu 22.04, Ubuntu 24.04, Debian 12) **diuji pada paket 0.5.0** dalam container offline (bukan server fisik). **Windows (VM Windows 11, bukan Windows Server):** pasang baru, pembaruan MSI License Server dan MDM 0.4.0 ke 0.5.0, pembaruan dashboard tanpa internet, tombol Rollback (setelah MSI lama di `updater-cache`), rollback manual License Server dan MDM 0.5.0 ke 0.4.0, serta pasang baru/update/rollback agen Windows lulus. Tidak diuji: dashboard di Docker (tanpa updater), `arm64`, Linux `online`, peta saat pembaruan, reboot server, Windows Server, asal 0.3.0/0.2.9 di Windows, dan lisensi aktif dengan program resmi (hanya build uji). **HP fisik** belum pernah diuji, **10.000 HP** belum diuji di 0.5.0 (pada simulasi 0.4.0 satu server 4 vCPU dan 8 GB tidak mampu). **Uji memori (3.000 HP simulasi, 24 jam pada kode akhir):** selesai tanpa galat dan tanpa server mati. Memori server naik bertahap dari sekitar 307 ke 368 MiB, lalu turun ke 58 MiB saat beban dihentikan (ditahan sementara, bukan bocor). Perkiraan pemakaian 280–400 MiB saat tenang dan sekitar 600–650 MiB saat semua HP check-in serentak. Dasarnya 24 jam nyata dan uji dipercepat, bukan pengamatan 30 atau 90 hari. **APK rilis (0.5.0, `versionCode 29`):** diuji pada **emulator Android 15** (naik dari APK rilis 0.4.0 lewat rollout bertahap, unduhan, kunci, filter web, jam lokasi, hapus data, restart + PIN, dan lepas/daftar ulang lulus). **HP fisik dan pendaftaran QR belum diuji.** Lihat `Temuan-Update-0.5.0.md`.
