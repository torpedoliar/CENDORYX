# Update Cendoryx 0.2.8: indeks

> **Status uji:** alur update 0.2.6/0.2.7 ke 0.2.8 **belum** diuji di VM. Pemilik memilih MSI
> standar untuk update server yang sudah ada dan melewati uji VM. Langkah `[Terverifikasi]` berarti
> perintah/berkasnya diperiksa terhadap skrip dan dokumen repo; `[Dari skrip]` berarti diturunkan
> dari membaca skrip dan belum dijalankan. Baca dokumen platform penuh sebelum mulai.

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
| Tidak yakin | lihat layanan yang berjalan: `Get-Service Cendoryx` (Windows), `systemctl status cendoryx` (Linux), `docker compose ps` (Docker) | |

## Urutan yang selalu berlaku

1. **License Server dulu, baru MDM.** Katalog rilis dan pencatatan versi ada di License Server.
   Untuk 0.2.8 urutan ini **wajib**, bukan sekadar anjuran: MDM 0.2.8 ikut mengirim field
   `installed_issued_at` saat check-in, dan License Server versi lama **menolak** field yang tidak
   dikenalnya, sehingga MDM baru terhadap License Server lama gagal check-in. License Server 0.2.8
   (dengan migrasi `0013_installation_installed_issued_at`) menerima MDM lama maupun baru. Jadi:
   perbarui License Server ke 0.2.8, pastikan sehat, **baru** perbarui MDM. Jangan dibalik.
2. **Backup dulu, verifikasi arsipnya, salin off-host.** Backup otomatis tinggal di server yang sama.
3. **Satu update pada satu waktu** (`another update is already running`).
4. **Paket dan License Server dari rilis yang sama** (`00-Panduan/Memahami-Kunci.md`) agar kunci
   lisensi cocok.

## Sebelum mulai

Jalankan `Cek-Prasyarat-Update.ps1` (Windows PowerShell, read-only):

```powershell
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product mdm -Msi .\cendoryx-server-0.2.8-x64.msi -MinFreeMB 2048
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product license-server
```

Skrip memeriksa layanan, port, msiexec, disk, hash MSI, dan lokasi paket peta (lihat
`docs/release/0.2.8/40-Update/00-README.md`); ia tidak mengubah apa pun. Kode keluar 0 = semua lulus.

## Isi paket 0.2.8

Satu jalur (paket standar):

| Folder | Isi |
|---|---|
| `01-INSTALLER/MDM-Server/Windows/` | MSI server MDM Windows x64 |
| `01-INSTALLER/MDM-Server/Linux/` | Paket server MDM Linux online/offline, amd64/arm64 |
| `01-INSTALLER/MDM-Server/Docker/` | Arsip image Docker + skrip/compose (bila ada) |
| `01-INSTALLER/Agent/Windows/` | MSI agen Windows |
| `01-INSTALLER/Agent/Android/` | APK agent Android |
| `01-INSTALLER/License-Server/` | Paket License Server (Linux, Windows, Docker, manifest) |
| `40-Update/` | Panduan update per installer |

## Catatan kunci lisensi (k1)

MDM hanya menerima lisensi yang ditandatangani License Server yang kunci otoritasnya cocok dengan
key ring `k1` tertanam (`CENDORYX_EMBEDDED_LICENSE_KEYS`, lihat `deploy/lib/license-keys.ps1` dan
`server/internal/license/keyring.go`).

- Paket standar 0.2.8 menanam satu kunci: kunci otoritas k1 milik License Server vendor (fingerprint
  `53e39545...`). Kunci License Server harus dijaga: ekspor Paket Pemulihan segera setelah setup dan
  simpan offline; jangan wipe/Purge License Server produksi (`00-Panduan/Memahami-Kunci.md`).
- Lisensi dari kunci lain ditolak: `license key_id is not trusted by this binary`
  (`server/internal/license/license.go`).
- Periksa tanpa membuka rahasia: menu **Keamanan** (`Kunci Publik Otoritas`) License Server dan `key_id` lisensi aktif
  (`GET /v1/license` di MDM). Rincian: `00-Panduan/Memahami-Kunci.md`.

## Temuan dan keputusan

Lihat [Temuan-Update-0.2.8.md](Temuan-Update-0.2.8.md). Temuan 0.2.7 yang belum ditutup dibawa
ulang dengan bukti 0.2.8.
