# Mulai di sini: paket deployment Cendoryx 0.6.0

Panduan ini disusun untuk administrator IT yang memasang atau memperbarui Cendoryx versi **0.6.0**. Setelah membacanya, Anda dapat memilih berkas installer yang tepat, mengikuti urutan pemasangan, dan membuka panduan lanjutan sesuai platform server. Sebelum memulai, ekstrak seluruh isi paket rilis ini ke penyimpanan lokal yang dapat diakses oleh server tujuan.

Paket 0.6.0 hadir sebagai satu paket standar berisi installer Linux online dan offline (`amd64` dan `arm64`), installer Windows (MSI), installer agen Windows, APK agen Android, arsip image Docker khusus `amd64`, serta paket peta Indonesia `2026.12.16-z15` (`id-basemap-indonesia`) yang tetap valid dengan kunci peta `m1`.

> **Status paket 0.6.0:** paket rilis 0.6.0 **sudah dibangun** (APK `versionCode` 30, manifest `r1` 15 dan 9 artefak terverifikasi, `SHA256SUMS.txt` tiap folder lulus). Ukuran dan hash SHA-256 tiap berkas ada di `01-INSTALLER/RINGKASAN-ARTEFAK.md` dan `SHA256SUMS.txt`.

**Batas pengujian:** mesin pembaru dan alur dashboard 0.6.0 (jalur berkas) sudah diuji di server Linux offline, termasuk pengiriman laporan gagal ke License Server 0.6.0 uji. Di VM Windows 11, jalur utama, gagal migrasi, gagal sehat sesudah mulai (`503`), listrik padam saat `verify`/`backup`/`install`/`migrate`/`check`/`RunSetup`, rollback dashboard, jadwal, berkas palsu, dan pembaruan daring dari License Server uji **lulus** sesudah perbaikan pemulih boot (paket salah identitas atau berkas rusak tanpa salinan sah tetap menampilkan layar bantuan untuk menghubungi penyedia; perlindungan ini hanya berlaku untuk pembaruan yang dijalankan pembaru 0.6.0, bukan saat naik dari 0.5.0). Disk penuh tepat saat `pg_dump` Windows, layar K9 penuh di Windows nyata, laporan ke License Server resmi dari Windows nyata, **Windows Server**, **HP fisik**, **pendaftaran QR**, **lisensi resmi**, `arm64`/Linux `online`, dan **paket akhir 0.6.0** (pasang baru, pembaruan, rollback) **belum diuji**. Rincian lengkap dan masalah yang diketahui ada di `40-Update/Temuan-Update-0.6.0.md`.

## Panduan berdasarkan tugas

| Jika Anda ingin | Buka dokumen |
|---|---|
| Mengikuti jalur terpendek, dari License Server kosong sampai HP pertama terdaftar | `01-MULAI-CEPAT.md` |
| **Memperbarui server lewat dashboard (staf kantor / non-IT, empat langkah)** | `40-Update/63-Update-dari-Web.md` |
| Melepas HP, kiosk, hapus isi HP, dan perilaku HP lainnya | `00-Panduan/95-Mengelola-HP-Sehari-hari.md` |
| Mencari menu yang dulu ada di tempat lain | `00-Panduan/Menu-Lama-ke-Baru.md` |
| Membuat backup dari layar dan memulihkannya | `00-Panduan/92-Backup-dan-Restore.md` |
| Menghapus aplikasi dari grup, atau menerima tugas dari License Server | `00-Panduan/93-Aplikasi-Grup-dan-Tugas-Pusat.md` |
| Memasang server MDM di Windows (MSI) | `10-Instalasi-MDM/Windows/10-Instalasi-MDM-Windows-MSI.md` |
| Memasang server MDM di Linux (tar.gz) | `10-Instalasi-MDM/Linux/20-Instalasi-MDM-Linux.md` |
| Memasang server MDM di Docker | `10-Instalasi-MDM/Docker/30-Instalasi-MDM-Docker.md` |
| Memasang License Server untuk menerbitkan lisensi (vendor) | `20-License-Server/Docker/42-Instalasi-License-Server-Docker.md` |
| Mengisi kontak bantuan, mencari nomor pemasangan, dan mengoperasikan lisensi | `00-Panduan/Operasional-Lisensi.md` |
| Mendaftarkan MDM, menerbitkan lisensi, dan memeriksa sinkronisasinya | `00-Panduan/Alur-Lisensi-Lengkap.md` |
| Memasang atau memperbarui peta Indonesia secara terpisah | `30-Peta-Indonesia/00-BACA-SAYA.md` |
| Memperbarui server yang sudah berjalan ke 0.6.0 (indeks semua jalur) | `40-Update/00-README.md` |
| Mendaftarkan perangkat Android ke MDM | `10-Instalasi-MDM/Linux/22-Daftar-Agent-Android.md` atau `10-Instalasi-MDM/Docker/32-Daftar-Agent-Android.md` |
| Mendaftarkan komputer Windows ke MDM | `10-Instalasi-MDM/Windows/12-Pendaftaran-Agent-Windows.md` |
| Menyiapkan *reverse proxy* (server perantara HTTPS di depan MDM) | `10-Instalasi-MDM/33-Reverse-Proxy.md` |
| Memeriksa keaslian berkas, manifest, dan format catatan rilis penyedia | `50-Manifest/70-Memahami-Manifest-dan-Tanda-Tangan.md` dan `80-Verifikasi/71-Memverifikasi-Paket.md` |
| Menelusuri gangguan saat instalasi atau operasional | `00-Panduan/90-Masalah-Umum.md` |
| Mengembalikan sistem ke versi lama atau memulihkan cadangan | `00-Panduan/91-Rollback-dan-Pemulihan.md` |

## Pelanggan edisi Essential

Fitur Professional terkunci di Essential. Baca `00-Panduan/94-Edisi-Essential.md` sebelum memperbarui pelanggan Essential.

## Lokasi berkas installer

| Komponen | Jalur berkas dari akar paket | Panduan terkait |
|---|---|---|
| Server MDM di Windows | `01-INSTALLER/MDM-Server/Windows/cendoryx-server-0.6.0-x64.msi` | `10-Instalasi-MDM/Windows/10-Instalasi-MDM-Windows-MSI.md` |
| Server MDM di Linux | `01-INSTALLER/MDM-Server/Linux/cendoryx-0.6.0-linux-<arch>-<online\|offline>.tar.gz` | `10-Instalasi-MDM/Linux/20-Instalasi-MDM-Linux.md` |
| Server MDM di Docker | `01-INSTALLER/MDM-Server/Docker/` (arsip image `*.tar.gz`) | `10-Instalasi-MDM/Docker/30-Instalasi-MDM-Docker.md` |
| License Server di Windows | `01-INSTALLER/License-Server/Windows/cendoryx-license-server-0.6.0-x64.msi` | `20-License-Server/Windows/40-Instalasi-License-Server-Windows.md` |
| License Server di Linux | `01-INSTALLER/License-Server/Linux/cendoryx-license-server-0.6.0-linux-<arch>-<online\|offline>.tar.gz` | `20-License-Server/Linux/41-Instalasi-License-Server-Linux.md` |
| License Server di Docker | `01-INSTALLER/License-Server/Docker/` (arsip image `*.tar.gz`) | `20-License-Server/Docker/42-Instalasi-License-Server-Docker.md` |
| Agen Windows untuk komputer klien | `01-INSTALLER/Agent/Windows/cendoryx-agent-0.6.0-x64.msi` | `10-Instalasi-MDM/Windows/12-Pendaftaran-Agent-Windows.md` |
| Agen Android untuk ponsel klien | `01-INSTALLER/Agent/Android/*.apk` | `10-Instalasi-MDM/Linux/22-Daftar-Agent-Android.md` |
| Peta Indonesia (opsional) | `30-Peta-Indonesia/Peta-Indonesia/package/` | `30-Peta-Indonesia/00-BACA-SAYA.md` |

Ukuran dan hash SHA-256 tiap installer tercantum di `01-INSTALLER/RINGKASAN-ARTEFAK.md` dan `01-INSTALLER/SHA256SUMS.txt`.

## Urutan pemasangan yang disarankan

1. **Siapkan data dan jaringan.** Buka `00-Panduan/01-Persiapan-Server-dan-Jaringan.md`. Saran kapasitas berdasarkan uji simulasi adalah **5.000 HP per server 4 vCPU / 8 GB** (untuk 10.000 HP, dua server 4 vCPU / 8 GB sudah terukur; 8 vCPU / 16 GB belum terbukti).
2. **Pasang atau perbarui License Server 0.6.0 terlebih dahulu** bila Anda penyedia/operator lisensi. Gunakan panduan di `20-License-Server/`.
3. **Pasang server MDM.** Buka panduan di `10-Instalasi-MDM/` sesuai platform Anda.
4. **Selesaikan wizard pengaturan awal dan 2FA.** Mulai 0.6.0, kode 2FA diperiksa langsung pada langkah Admin.
5. **Simpan Paket Pemulihan Terenkripsi License Server** di luar server dan frasa sandinya di tempat terpisah.
6. **Pastikan peta Indonesia tersedia** bila diperlukan (`30-Peta-Indonesia/00-BACA-SAYA.md`).
7. **Hubungkan dan aktifkan lisensi** (lihat `00-Panduan/Alur-Lisensi-Lengkap.md`). Kunci otoritas `k1` tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`.
8. **Daftarkan satu perangkat uji** sebelum mendaftarkan seluruh perangkat.

## Versi komponen dalam rilis 0.6.0

| Komponen | Versi pada rilis 0.6.0 |
|---|---|
| APK agen Android | `versionCode` 30, `versionName` 0.6.0 |
| Installer agen Windows | MSI 0.6.0.0 (`cendoryx-agent-0.6.0-x64.msi`) |
| Paket peta Indonesia | Terpisah dari MSI dan tarball; `id-basemap-indonesia` versi `2026.12.16-z15` |

## Perubahan utama ke 0.6.0

- **Pembaruan dipandu empat langkah di dashboard** (**Periksa**, **Pilih waktu**, **Berjalan**, **Selesai**) tanpa terminal. Baca `40-Update/63-Update-dari-Web.md`.
- **Pasang otomatis tiap malam dihapus.** Setiap versi selalu membutuhkan persetujuan admin.
- **Lompatan dari 0.5.0 atau 0.4.0 ke 0.6.0** masih memakai mesin pembaru lama: buat cadangan penuh dulu, sisakan ruang disk kosong minimal **5 GB**, dan jangan matikan server.
- **Perbaikan bug cadangan Windows (0.2.6–0.5.0)** untuk sandi peran database cadangan yang berisi `/`.
- **Tombol Rollback Windows (`Rollback ke v<versi>`)** menyimpan MSI lama dari cache Windows Installer ke `updater-cache\` saat naik versi (bila cache masih ada dan folder aman).
- **Kontak bantuan per pelanggan, pencarian `CDX-XXXX-XXXX`, laporan pembaruan gagal, dan catatan rilis `[id]`/`[en]` + `-security`** di License Server.
- **Docker** hanya menampilkan info versi baru dan kontak penyedia di dashboard.

Migrasi database baru sejak 0.5.0 (dijalankan otomatis, hanya menambah): MDM `0073` dan License Server `0017`. Perbarui License Server 0.6.0 lebih dulu, baru MDM. Bila naik dari 0.2.9, baca `40-Update/Migrasi-Lisensi-0.6.0.md` dulu.
