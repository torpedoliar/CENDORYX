# Update Cendoryx 0.2.9 ke 0.3.0: indeks

> **BACA DULU: [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md).** Update ke 0.3.0 mengonversi lisensi v2
> ke v3 pada check-in pertama MDM, dan **sisa masa tenggang v2 hangus**. Periksa instalasi berstatus
> *Masa tenggang* sebelum memperbarui.
>
> **Status uji:** installer MSI/tarball/Docker 0.3.0 **belum dipasang di mesin nyata / VM**. Yang sudah dijalankan:
> biner License Server dan MDM 0.2.9 dan 0.3.0 sebagai proses sungguhan dengan PostgreSQL sementara
> (lihat [Temuan-Update-0.3.0.md](Temuan-Update-0.3.0.md)). `[Terverifikasi]` berarti perintah/berkas diperiksa
> langsung; `[Dari skrip]` berarti diturunkan dari skrip dan belum dijalankan di mesin target.

> **Batas paket 0.3.0 ini:** varian Linux **offline** dan arsip image **Docker** **tidak ikut** karena build
> memerlukan Docker daemon yang tidak aktif saat perakitan (hanya Linux **online**, MSI Windows, agen Windows, dan APK
> yang dibuat). Bagian dokumen yang menyebut `offline` atau `Docker` hanya berlaku bila artefaknya dibangun
> terpisah (`deploy/build-signed-release.ps1 -Offline` di mesin ber-Docker). Paket peta tidak disertakan.
> Update/instalasi 0.3.0 lewat installer **belum diuji di mesin nyata / VM**.

## Pilih dokumen sesuai cara server dipasang

| Server dipasang dengan | Dokumen | Siapa yang menjalankan |
|---|---|---|
| MSI Windows MDM | [60-Update-Windows-MSI.md](60-Update-Windows-MSI.md) | Admin server (Administrator) |
| MSI Windows License Server | [60-Update-Windows-MSI.md](60-Update-Windows-MSI.md) bagian License Server | Operator penerbit |
| Paket Linux MDM (`install.sh`) | [61-Update-Linux.md](61-Update-Linux.md) | Admin server (`sudo`) |
| Paket Linux License Server | [61-Update-Linux.md](61-Update-Linux.md) bagian License Server | Operator penerbit |
| Docker Compose | [62-Update-Docker.md](62-Update-Docker.md) | Admin host Docker |
| Dashboard (**Pengaturan instalasi → Pembaruan**) | [63-Update-dari-Web.md](63-Update-dari-Web.md) | Admin instansi |
| APK agent Android | [64-Update-Android-APK.md](64-Update-Android-APK.md) | Admin instansi |
| Agen Windows (MSI) | [65-Update-Windows-Agent.md](65-Update-Windows-Agent.md) | Admin IT |
| **Lisensi bertumpuk**: dampak konversi v2 -> v3, grace, kapasitas, rollback lisensi | [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md) | Operator LS & admin MDM |
| Tidak yakin | cek layanan: `Get-Service Cendoryx` (Windows), `systemctl status cendoryx` (Linux), `docker compose ps` (Docker) | |

## Perubahan utama 0.2.9 -> 0.3.0

- **Lisensi bertumpuk (ADR 0066):** format v3 berupa set bertanda tangan berisi beberapa paket (dasar, tambahan seat, edisi). Operator dapat menambah, memperpanjang, dan void paket; pratinjau dampak + konfirmasi wajib untuk penurunan. **Paket v3 tidak punya masa tenggang**; pengingat 60/30/14/7/1 hari dan saat kedaluwarsa; kapasitas berlebih membuat dashboard hanya-baca. Migrasi baru: License Server `0015_license_packages.sql`, MDM `0067_license_sets.sql` dan `0068_license_reminders.sql` (hanya menambah).
- **MDM:** kartu paket lisensi, banner pengingat, dan notice konversi v2 -> v3 di **Pengaturan -> Lisensi**.
- **Kompatibilitas:** MDM 0.2.9 tetap bisa memakai License Server 0.3.0 (menerima v2 satu paket); MDM 0.3.0 pada License Server 0.2.9 tetap v2 legacy.
- **Android:** `versionCode` 21 / `versionName` 0.3.0, sertifikat rilis yang sama.

## Urutan yang selalu berlaku

1. **License Server dulu, baru MDM.** Perbarui License Server ke **0.3.0**, pastikan `/readyz`, `/v1/version` (`0.3.0`), migrasi `0015`, dan kunci otoritas sehat; **baru** perbarui MDM ke **0.3.0**. Jangan dibalik (MDM 0.3.0 mengirim header kapabilitas v3 saat check-in dan mengharapkan perilaku License Server 0.3.0; konversi v2 -> v3 hanya terjadi bila License Server sudah 0.3.0).
1b. **Periksa instalasi berstatus *Masa tenggang* sebelum menaikkan MDM** ([Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md) bagian 2).
2. **Backup dulu dan simpan Paket Pemulihan offline.** Salin arsip backup ke penyimpanan off-host sebelum upgrade.
3. **Jangan wipe atau Purge** (`PURGE=1`, `--purge`, `down -v`, atau `DROP` database) pada License Server maupun MDM produksi.
4. **Satu update pada satu waktu** (`another update is already running`).
5. **Paket MDM dan License Server dari rilis 0.3.0 yang sama** (`00-Panduan/Memahami-Kunci.md`).

## Sebelum mulai

Jalankan `Cek-Prasyarat-Update.ps1` (Windows PowerShell, read-only):

```powershell
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product license-server
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product mdm -Msi ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.3.0-x64.msi -MinFreeMB 2560
```

Skrip memeriksa layanan, port, `msiexec`, ruang disk (termasuk kebutuhan `maps-cache` ≥ 2,4 GB jika peta terpasang), hash MSI, dan paket peta; ia tidak mengubah apa pun. Kode keluar `0` = semua lulus.

## Isi paket 0.3.0

Satu jalur (paket standar):

| Folder | Isi |
|---|---|
| `01-INSTALLER/MDM-Server/Windows/` | MSI server MDM Windows x64 (`cendoryx-server-0.3.0-x64.msi`) |
| `01-INSTALLER/MDM-Server/Linux/` | Paket server MDM Linux online/offline, amd64/arm64 |
| `01-INSTALLER/MDM-Server/Docker/` | Arsip image Docker MDM (`api`, `web`, `migrate`, `updater`) + `build.log` |
| `01-INSTALLER/Agent/Windows/` | MSI agen Windows (`cendoryx-agent-0.3.0-x64.msi`) |
| `01-INSTALLER/Agent/Android/` | APK agent Android (`cendoryx-agent-0.3.0.apk`, `versionCode` 21) |
| `01-INSTALLER/License-Server/` | Paket License Server (Windows MSI, Linux online/offline, Docker `license-server` + `migrate-central`) |
| `40-Update/` | Panduan update per installer |

## Catatan kunci lisensi (`k1`)

- Paket standar **0.3.0** menanam satu kunci otoritas `k1` yang **sama persis** dengan **0.2.9** (diverifikasi dari biner hasil build, lihat Temuan) (fingerprint `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`).
- **Selama License Server tidak di-wipe/Purge saat update, kunci `k1` tidak berubah dan seluruh lisensi pelanggan dari 0.2.9 tetap valid.**
- Tetap simpan **Paket Pemulihan** License Server offline sebelum menyentuh server produksi (`00-Panduan/Memahami-Kunci.md`).

## Peta Indonesia saat update

- **Peta tidak perlu dipasang ulang** saat update dari 0.2.9 ke 0.3.0; folder/volume peta dipertahankan.
- Setiap layanan MDM start, MDM memverifikasi paket peta di latar belakang (menampilkan progres `%`, mencatat log `map package verification ...`, dan menulis snapshot di `DATA_DIR/maps-cache` yang membutuhkan ruang kosong **≥ 2,4 GB** di drive data).

## Temuan dan keputusan

Lihat [Temuan-Update-0.3.0.md](Temuan-Update-0.3.0.md).
