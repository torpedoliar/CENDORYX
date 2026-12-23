# Update Cendoryx 0.2.9 ke 0.3.0: indeks

- **Apakah saya perlu dokumen ini?** Ya, jika Anda sudah menjalankan Cendoryx **0.2.9** (Windows MSI, Linux, Docker, atau agen perangkat) dan akan menaikkan ke **0.3.0**. Untuk pemasangan baru, mulai dari `00-MULAI-DI-SINI.md`.
- **Cadangan wajib:** Simpan **Paket Pemulihan Terenkripsi** License Server secara *offline* beserta frasa sandinya, serta buat cadangan (*backup*) terbaru License Server dan MDM sebelum memulai. Salin cadangan ke luar server.
- **Berapa layanan yang berhenti:** Tergantung jenis pemasangan; tiap panduan di bawah menyebutkan daftar layanan yang berhenti sementara saat pembaruan.
- **Titik di mana masih bisa mundur:** Selama Anda belum menaikkan MDM ke 0.3.0 (dan belum ada konversi lisensi ke v3), rollback jauh lebih sederhana. Setelah MDM 0.3.0 terhubung ke License Server 0.3.0, kembali bersih ke 0.2.9 memerlukan *restore* cadangan pra-update di **kedua** sisi (License Server dan MDM).

> **Baca lebih dulu: [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md).** Pembaruan ke 0.3.0 mengubah format lisensi dari v2 ke v3 pada *check-in* pertama MDM 0.3.0 ke License Server 0.3.0, dan **sisa masa tenggang 14 hari pada lisensi v2 langsung hangus**. Periksa instalasi berstatus *Masa tenggang* sebelum memperbarui MDM.

## Pilih dokumen sesuai cara server dipasang

| Server atau agen yang diperbarui | Dokumen | Siapa yang menjalankan |
|---|---|---|
| Windows (MSI) — License Server dan MDM | [60-Update-Windows-MSI.md](60-Update-Windows-MSI.md) | Operator penerbit / Administrator server |
| Linux (`install-license-server.sh` dan `install.sh`) | [61-Update-Linux.md](61-Update-Linux.md) | Operator penerbit / Admin server (`sudo`) |
| Docker Compose (License Server dan MDM) | [62-Update-Docker.md](62-Update-Docker.md) | Admin host Docker |
| Dashboard web (**Pengaturan instalasi → Pembaruan**) | [63-Update-dari-Web.md](63-Update-dari-Web.md) | Admin instansi |
| Agen Android (APK) | [64-Update-Android-APK.md](64-Update-Android-APK.md) | Admin instansi |
| Agen Windows (MSI) | [65-Update-Windows-Agent.md](65-Update-Windows-Agent.md) | Admin IT |
| Dampak lisensi bertumpuk (v2 ke v3), contoh seat, dan rollback | [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md) | Operator License Server & admin MDM |

Jika Anda tidak yakin cara pemasangan server saat ini, cek dengan salah satu perintah berikut:
- Windows: `Get-Service Cendoryx` (MDM) atau `Get-Service CendoryxLicenseServer` (License Server)
- Linux: `systemctl status cendoryx` atau `systemctl status cendoryx-license-server`
- Docker: `docker compose --env-file .env -f compose.prod.yml ps` di folder *deployment* MDM (atau `--env-file .env.license-server -f compose.license-server.yml` untuk License Server)

## Perubahan utama dari 0.2.9 ke 0.3.0

- **Lisensi bertumpuk (format v3):** satu set bertanda tangan berisi beberapa paket (paket dasar `base`, tambahan `seats`, `edition`, atau `trial`). Operator dapat menambah paket, memperpanjang, atau mencabut (*void*) satu paket; penurunan jumlah *seat* atau edisi memerlukan konfirmasi tambahan. **Paket v3 tidak memiliki masa tenggang.** Sebagai gantinya, muncul pengingat 60, 30, 14, 7, dan 1 hari sebelum kedaluwarsa. Kelebihan perangkat dibanding jumlah *seat* membuat dashboard menjadi hanya-baca (hapus/pensiun perangkat tetap diizinkan).
- **Dashboard MDM:** kartu paket lisensi, banner pengingat, dan pemberitahuan konversi v2 ke v3 di menu **Pengaturan → Lisensi**.
- **Kompatibilitas:** MDM 0.2.9 tetap dapat terhubung ke License Server 0.3.0 (menerima format v2 satu paket). MDM 0.3.0 yang terhubung ke License Server 0.2.9 tetap memakai format v2 lama.
- **Agen Android:** `versionCode` 21 (`0.3.0`), ditandatangani sertifikat rilis yang sama sehingga dapat menimpa versi 0.2.9.
- **Database:** migrasi bersifat menambah saja (*expand-only*): License Server `0015`, MDM `0067` dan `0068`.

## Urutan yang selalu berlaku

1. **License Server dulu ke 0.3.0, baru MDM ke 0.3.0.** Pastikan License Server sehat (`/readyz`, versi `0.3.0`, dan sidik jari kunci otoritas `k1` tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`) sebelum menaikkan MDM. Jangan dibalik.
2. **Periksa instalasi berstatus *Masa tenggang*** sebelum menaikkan MDM ([Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md)).
3. **Buat cadangan terlebih dahulu dan simpan di luar server**, termasuk Paket Pemulihan Terenkripsi License Server.
4. **Jangan menghapus bersih (*wipe* atau *purge*)** database, volume Docker (`down -v`), atau folder data pada server produksi.
5. **Satu pembaruan pada satu waktu.** Jangan menjalankan dua installer atau skrip pembaruan bersamaan.

## Batas rollback dari 0.3.0 ke 0.2.9

Migrasi database 0.3.0 tidak dibatalkan otomatis saat program diturunkan, dan perintah `restore` menjalankan ulang migrasi dari program yang terpasang. Untuk kembali bersih ke 0.2.9, **pasang ulang program 0.2.9 terlebih dahulu tanpa `PURGE`/`--purge` (khusus License Server Windows wajib *uninstall* dulu karena MSI menolak *downgrade*), baru *restore* cadangan pra-update di kedua sisi** (MDM dan License Server). Sisa masa tenggang v2 yang hangus tidak kembali karena rollback. Jika terpaksa menjalankan biner MDM 0.2.9 di atas data yang sudah v3 dengan lebih dari satu paket aktif, jalur mundur sementara adalah mencabut (*void*) semua paket selain `base` di License Server sehingga MDM lama kembali menerima v2 dari paket `base` (paket tambahan hilang). MDM 0.3.0 yang sudah memasang set v3 menolak turun ke v2. Langkah *rollback* 0.3.0 ke 0.2.9 ini **belum diuji di mesin nyata**. Rincian lengkap ada di `../00-Panduan/91-Rollback-dan-Pemulihan.md`.

## Pemeriksaan prasyarat (Windows)

Dari folder `40-Update\`, jalankan skrip *read-only* berikut di PowerShell (tidak mengubah server):

```powershell
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product license-server
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product mdm -Msi ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.3.0-x64.msi -MinFreeMB 2560
```

Kode keluar `0` berarti pemeriksaan prasyarat (termasuk ruang kosong minimal **2,4 GB** untuk verifikasi peta Indonesia) lulus. Skrip ini **hanya mencetak** nilai SHA-256 berkas MSI dan **tidak** membandingkannya otomatis — Anda tetap wajib mencocokkan nilai tersebut secara manual dengan `..\01-INSTALLER\SHA256SUMS.txt`.

## Kunci lisensi dan peta Indonesia

- **Kunci otoritas (`k1`):** paket 0.3.0 menanam kunci publik `k1` yang sama persis dengan 0.2.9 (`53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`). Selama License Server tidak dihapus bersih, semua lisensi pelanggan 0.2.9 tetap valid.
- **Peta Indonesia (`2026.12.16-z15`):** tidak berubah dari 0.2.9 dan **tidak perlu dipasang ulang**. Saat MDM menyala, sistem memverifikasi ulang peta di latar belakang dan membutuhkan ruang kosong minimal **2,4 GB** di drive data untuk `maps-cache`.

## Isi folder `01-INSTALLER/` pada paket 0.3.0

| Folder | Isi |
|---|---|
| `01-INSTALLER/MDM-Server/Windows/` | MSI server MDM Windows x64 (`cendoryx-server-0.3.0-x64.msi`) |
| `01-INSTALLER/MDM-Server/Linux/` | Tarball MDM Linux online dan offline (`amd64` dan `arm64`) |
| `01-INSTALLER/MDM-Server/Docker/` | Arsip image Docker MDM `amd64` (`api`, `web`, `migrate`, `updater`), arsip `postgres-16-linux-amd64.tar.gz`, `compose.prod.yml`, `.env.example`, `map-public-key.txt`, dan skrip operasi (lihat catatan perakitan akhir di dokumen 30 dan 62) |
| `01-INSTALLER/License-Server/` | Installer License Server untuk Windows MSI, Linux online/offline (`amd64`/`arm64`), serta Docker `amd64` (`license-server`, `migrate-central`, `postgres-16-linux-amd64.tar.gz`, compose, dan skrip operasi) |
| `01-INSTALLER/Agent/Windows/` | MSI agen Windows (`cendoryx-agent-0.3.0-x64.msi`) |
| `01-INSTALLER/Agent/Android/` | APK agen Android (`cendoryx-agent-0.3.0.apk`, `versionCode` 21) |

Catatan status uji: proses pembaruan penuh **0.2.9 ke 0.3.0** lewat installer Windows MSI dan Linux di mesin nyata/VM belum diuji; lihat `Temuan-Update-0.3.0.md` untuk cakupan pengujian yang sudah dijalankan.
