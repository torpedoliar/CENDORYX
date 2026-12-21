# Update Cendoryx 0.2.8 ke 0.2.9: indeks

> **Status uji:** alur update **0.2.8 -> 0.2.9 belum diuji di mesin nyata / VM**. Langkah `[Terverifikasi]`
> berarti perintah, skrip, atau berkasnya diperiksa langsung di repo; `[Dari skrip]` berarti diturunkan
> dari membaca skrip/kode dan belum dijalankan di mesin target. Baca panduan per jenis installer sebelum mulai.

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
| Sudah memakai **build 0.2.9 pertama atau kedua** (update ke build perbaikan 0.2.9) | [Update-0.2.9-ke-build-perbaikan.md](Update-0.2.9-ke-build-perbaikan.md) | Admin server & operator LS |
| Tidak yakin | cek layanan: `Get-Service Cendoryx` (Windows), `systemctl status cendoryx` (Linux), `docker compose ps` (Docker) | |

## Perubahan utama 0.2.8 -> 0.2.9

- **License Server (Stage 2–4 UI & migrasi `0013`/`0014`):** sidebar 7 menu (**Ringkasan**, **Pelanggan**, **Lisensi**, **Keamanan**, **Rilis**, **Pengaturan**, **Log Audit**), detail pelanggan bertab, wizard terbit 4 langkah, **Void** ber-step-up, aturan **Trial 1 bulan** sekali-pakai (`migrations-central/0014_license_issued_kind.sql`), penandaan **Fingerprint Otoritas** di menu **Keamanan**, masa tenggang 14 hari, dan penyembunyian berkas bertanda tangan untuk *viewer*.
- **MDM (Lisensi & Peta):** kartu **Pengaturan → Lisensi** baru (tombol **Periksa sekarang**, alasan & tanggal pencabutan, alur **Kode aktivasi** dan **Ganti server…**); verifikasi peta di latar belakang dengan progres `%` (`progress_bytes`/`total_bytes`), batas 30 menit, dan snapshot `maps-cache` di `DATA_DIR` (butuh ruang kosong ≥ 2,4 GB).

## Urutan yang selalu berlaku

1. **License Server dulu, baru MDM.** Perbarui License Server ke **0.2.9**, pastikan `/readyz`, `/v1/version` (`0.2.9`), migrasi `0013`/`0014`, dan kunci otoritas sehat; **baru** perbarui MDM ke **0.2.9**. Jangan dibalik (MDM 0.2.9 mengirim `installed_issued_at` saat check-in dan mengharapkan endpoint/perilaku License Server 0.2.9).
2. **Backup dulu dan simpan Paket Pemulihan offline.** Salin arsip backup ke penyimpanan off-host sebelum upgrade.
3. **Jangan wipe atau Purge** (`PURGE=1`, `--purge`, `down -v`, atau `DROP` database) pada License Server maupun MDM produksi.
4. **Satu update pada satu waktu** (`another update is already running`).
5. **Paket MDM dan License Server dari rilis 0.2.9 yang sama** (`00-Panduan/Memahami-Kunci.md`).

## Sebelum mulai

Jalankan `Cek-Prasyarat-Update.ps1` (Windows PowerShell, read-only):

```powershell
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product license-server
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product mdm -Msi ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.2.9-x64.msi -MinFreeMB 2560
```

Skrip memeriksa layanan, port, `msiexec`, ruang disk (termasuk kebutuhan `maps-cache` ≥ 2,4 GB jika peta terpasang), hash MSI, dan paket peta; ia tidak mengubah apa pun. Kode keluar `0` = semua lulus.

## Isi paket 0.2.9

Satu jalur (paket standar):

| Folder | Isi |
|---|---|
| `01-INSTALLER/MDM-Server/Windows/` | MSI server MDM Windows x64 (`cendoryx-server-0.2.9-x64.msi`) |
| `01-INSTALLER/MDM-Server/Linux/` | Paket server MDM Linux online/offline, amd64/arm64 |
| `01-INSTALLER/MDM-Server/Docker/` | Arsip image Docker MDM (`api`, `web`, `migrate`, `updater`) + `build.log` |
| `01-INSTALLER/Agent/Windows/` | MSI agen Windows (`cendoryx-agent-0.2.9-x64.msi`) |
| `01-INSTALLER/Agent/Android/` | APK agent Android (`cendoryx-agent-0.2.9.apk`, `versionCode` 20) |
| `01-INSTALLER/License-Server/` | Paket License Server (Windows MSI, Linux online/offline, Docker `license-server` + `migrate-central`) |
| `40-Update/` | Panduan update per installer |

## Catatan kunci lisensi (`k1`)

- Paket standar **0.2.9** menanam satu kunci otoritas `k1` yang **sama persis** dengan **0.2.8** (fingerprint `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`).
- **Selama License Server tidak di-wipe/Purge saat update, kunci `k1` tidak berubah dan seluruh lisensi pelanggan dari 0.2.8 tetap valid.**
- Tetap simpan **Paket Pemulihan** License Server offline sebelum menyentuh server produksi (`00-Panduan/Memahami-Kunci.md`).

## Peta Indonesia saat update

- **Peta tidak perlu dipasang ulang** saat update dari 0.2.8 ke 0.2.9; folder/volume peta dipertahankan.
- Setiap layanan MDM start, MDM memverifikasi paket peta di latar belakang (menampilkan progres `%`, mencatat log `map package verification ...`, dan menulis snapshot di `DATA_DIR/maps-cache` yang membutuhkan ruang kosong **≥ 2,4 GB** di drive data).

## Temuan dan keputusan

Lihat [Temuan-Update-0.2.9.md](Temuan-Update-0.2.9.md).
