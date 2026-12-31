# Update Cendoryx ke 0.6.0: indeks

- **Apakah saya perlu dokumen ini?** Ya, jika Anda sudah menjalankan Cendoryx **0.5.0**, **0.4.0**, **0.3.0**, atau **0.2.9** dan akan naik ke **0.6.0**. Untuk pemasangan baru, mulai dari `../00-MULAI-DI-SINI.md`.
- **Cadangan wajib:** Simpan **Paket Pemulihan Terenkripsi** License Server di luar server beserta frasa sandinya, lalu buat cadangan penuh License Server dan MDM. Salin cadangan ke luar server.
- **Ruang kosong wajib saat naik dari 0.5.0 atau 0.4.0:** minimal **5 GB** (lompatan ini masih memakai pembaru lama). Jangan mematikan komputer server selama pembaruan berjalan.
- **Berapa layanan yang berhenti:** tergantung cara pasang; tiap panduan menyebut layanan yang berhenti sementara. Lamanya dashboard mati bergantung pada besar database dan kecepatan disk server.

> **Versi asal 0.2.9?** Baca dulu [Migrasi-Lisensi-0.6.0.md](Migrasi-Lisensi-0.6.0.md). Sisa masa tenggang 14 hari pada lisensi lama langsung hangus saat konversi.

> **HP di grup tanpa kebijakan:** periksa grup sebelum update (`../00-Panduan/95-Mengelola-HP-Sehari-hari.md`).

## Pilih dokumen sesuai cara server dipasang

| Yang diperbarui | Dokumen | Siapa yang menjalankan |
|---|---|---|
| **Dashboard web (cara utama, mulai 0.6.0 tanpa terminal)** | [63-Update-dari-Web.md](63-Update-dari-Web.md) | Admin server (non-IT) |
| Windows (MSI): License Server dan MDM | [60-Update-Windows-MSI.md](60-Update-Windows-MSI.md) | Operator / admin server |
| Linux | [61-Update-Linux.md](61-Update-Linux.md) | Operator / admin server (`sudo`) |
| Docker Compose | [62-Update-Docker.md](62-Update-Docker.md) | Admin host Docker / penyedia layanan |
| Agen Android (APK) | [64-Update-Android-APK.md](64-Update-Android-APK.md) | Admin server |
| Agen Windows (MSI) | [65-Update-Windows-Agent.md](65-Update-Windows-Agent.md) | Admin IT |
| Dampak pada lisensi dan cara mundur | [Migrasi-Lisensi-0.6.0.md](Migrasi-Lisensi-0.6.0.md) | Operator License Server dan admin MDM |
| Catatan rilis, hasil uji, dan masalah yang diketahui | [Temuan-Update-0.6.0.md](Temuan-Update-0.6.0.md) | Operator / admin IT |

## Yang berubah di 0.6.0

- **Pembaruan dipandu empat langkah di dashboard:** **Periksa**, **Pilih waktu**, **Berjalan**, dan **Selesai** tanpa membuka terminal ([63-Update-dari-Web.md](63-Update-dari-Web.md)).
- **Pasang otomatis tiap malam dihapus.** Setiap versi baru selalu memerlukan persetujuan admin. Pilihan **Malam ini** memakai **Jam pembaruan** (bawaan 01.00–04.00 zona waktu lokal, misalnya WIB).
- **Pemulihan lebih aman saat gagal atau listrik padam** (mulai mesin pembaru 0.6.0): catatan langkah di disk, server berhenti dulu sebelum cadangan Linux, perbaikan penggantian biner yang gagal, pemeriksaan sehat sebelum `rolled_back`, dan laporan kegagalan yang aman diunduh tanpa data HP atau karyawan.
- **Perbaikan bug cadangan Windows (0.2.6–0.5.0):** sandi peran database cadangan yang berisi `/` membuat cadangan dashboard dan terjadwal gagal di Windows versi lama; otomatis diperbaiki saat naik ke 0.6.0.
- **Tombol Rollback Windows (`Rollback ke v<versi>`):** installer baru menyalin MSI versi terpasang dari cache Windows Installer ke `updater-cache\` agar tombol tetap tersedia sesudah pembaruan dari dashboard (bila cache masih ada dan folder aman).
- **Verifikasi kode 2FA di awal wizard** dan **unduhan daring khusus platform** (tidak mengunduh semua OS).
- **Kontak bantuan per pelanggan dan catatan rilis terstruktur** di License Server ([Operasional-Lisensi.md](../00-Panduan/Operasional-Lisensi.md) dan [70-Memahami-Manifest-dan-Tanda-Tangan.md](../50-Manifest/70-Memahami-Manifest-dan-Tanda-Tangan.md)).
- **Kapasitas server:** berdasarkan uji simulasi 10.000 HP, saran pemakaian adalah **5.000 HP per server 4 vCPU / 8 GB**. Untuk 10.000 HP, yang sudah terukur adalah **dua server 4 vCPU / 8 GB** (masing-masing ≤ 5.000 HP); 8 vCPU / 16 GB belum terbukti secara sah.
- **Database:** sejak 0.5.0 hanya ada migrasi tambahan MDM `0073` dan License Server `0017` (dijalankan otomatis). Dari 0.4.0 ikut menjalankan `0070`–`0072` dan `0016`; dari 0.3.0 ikut `0069`; dari 0.2.9 ikut `0015`, `0067`, dan `0068`.

## Urutan yang selalu berlaku

1. **License Server 0.6.0 dulu, baru MDM 0.6.0.** Pastikan License Server sehat (`/readyz`, versi `0.6.0`, sidik jari kunci `k1` tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`).
2. **Isi kontak bantuan per pelanggan** di License Server agar tampil di layar pembaruan dashboard MDM.
3. **Buat cadangan penuh dulu** dan simpan di luar server. Pastikan ruang kosong disk minimal **5 GB** untuk lompatan dari 0.5.0/0.4.0.
4. **Jangan menghapus bersih** database, volume Docker (`down -v`), atau folder data server produksi.
5. **Satu pembaruan pada satu waktu.** Jangan mematikan server di tengah pembaruan.

## Kembali ke versi lama

Pasang program versi lama **dulu**, baru pulihkan cadangan yang dibuat **sebelum** pembaruan (catat nama persisnya; jangan memilih yang "terbaru"). Data yang masuk sesudah cadangan dibuat akan hilang. License Server Windows harus di-*uninstall* dulu tanpa `PURGE=1`. MDM Linux tidak diturunkan dengan installer `0.3.0` atau `0.2.9`; hubungi penyedia layanan. Rincian: `../00-Panduan/91-Rollback-dan-Pemulihan.md`.

## Pemeriksaan prasyarat (Windows)

Dari folder `40-Update\`, jalankan skrip yang hanya membaca ini di PowerShell (server tidak diubah):

```powershell
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product license-server
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product mdm -Msi ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.6.0-x64.msi -MinFreeMB 5120
```

Kode keluar `0` berarti lulus (contoh di atas memakai batas 5 GB untuk lompatan dari 0.5.0/0.4.0). Skrip hanya mencetak SHA-256 berkas MSI; cocokkan sendiri dengan `..\01-INSTALLER\SHA256SUMS.txt`.

## Isi folder `01-INSTALLER/` pada paket 0.6.0

| Folder | Isi |
|---|---|
| `01-INSTALLER/MDM-Server/Windows/` | `cendoryx-server-0.6.0-x64.msi` (42.882.609 byte) |
| `01-INSTALLER/MDM-Server/Linux/` | Tarball MDM Linux online dan offline (`amd64` dan `arm64`; `amd64-offline` 299.594.287 byte, `amd64-online` 16.062.647 byte) |
| `01-INSTALLER/MDM-Server/Docker/` | Arsip image Docker MDM `amd64`, `postgres-16-linux-amd64.tar.gz`, compose, contoh `.env`, skrip operasi (arsip image `api`, `web`, `migrate`, `updater`) |
| `01-INSTALLER/License-Server/` | Installer License Server untuk Windows, Linux, dan Docker (`cendoryx-license-server-0.6.0-x64.msi` 37.286.600 byte; tarball `amd64-offline` 293.308.362 byte) |
| `01-INSTALLER/Agent/Windows/` | `cendoryx-agent-0.6.0-x64.msi` (2.392.064 byte, MSI 0.6.0.0) |
| `01-INSTALLER/Agent/Android/` | `cendoryx-agent-0.6.0.apk` (`versionCode` 30, 3.744.743 byte) |

**Status uji:** alur pembaruan dashboard 0.6.0 lulus di peramban Chrome terhadap server Linux offline (jalur berkas sukses, gagal migrasi, cek cadangan, unduh laporan, lanjut dari hasil lama) dan laporan gagal ke License Server uji lulus di Linux. Di VM Windows 11, jalur utama, gagal sehat sesudah mulai (`503`), listrik padam saat `verify`/`backup`/`install`/`migrate`/`check`/`RunSetup`, dan pembaruan daring **lulus** sesudah perbaikan pemulih boot (paket salah identitas atau berkas rusak tanpa salinan sah tetap meminta bantuan penyedia; perlindungan hanya berlaku setelah pembaru 0.6.0 terpasang). Paket rilis 0.6.0 sudah dibangun (manifest `r1` 15 dan 9 artefak terverifikasi), tetapi pemasangan dan pembaruan paket akhir 0.6.0 belum diuji. Disk penuh tepat saat `pg_dump` Windows, layar K9 penuh di Windows nyata, laporan ke License Server resmi dari Windows nyata, Windows Server, HP fisik, pendaftaran QR, lisensi resmi, dan `arm64`/Linux `online` **belum diuji**. Lihat [Temuan-Update-0.6.0.md](Temuan-Update-0.6.0.md).
