# 00 - Mulai di sini: paket deployment Cendoryx 0.2.8

Satu jalur: paket ini disebut **paket standar**. Semua instalasi memakai lini kunci yang sama.

> **Catatan kunci (baca sebelum memasang License Server):** binary MDM pada rilis ini hanya mempercayai
> satu kunci, yaitu **kunci otoritas k1 milik License Server vendor (fingerprint 53e39545...)**.
> - License Server baru membuat kunci acak saat start pertama di database kosong. **Segera setelah setup,
>   ekspor Paket Pemulihan (Pengaturan -> Paket Pemulihan Terenkripsi) dan simpan offline.** Kehilangan
>   kunci = semua MDM harus dibangun ulang.
> - License Server cadangan/pengganti: wizard **Opsi B: Pulihkan Paket Pemulihan** (hanya sebelum setup selesai).
> - **Jangan wipe/Purge License Server produksi** (kunci baru = MDM tidak cocok).
> - Registrasi ditolak "kunci otoritas tidak dipercaya": bandingkan fingerprint dan kunci tertanam
>   (`00-Panduan/Memahami-Kunci.md`, aturan 4).

## Saya harus membuka folder yang mana?

| Kalau Anda... | Buka |
|---|---|
| memasang MDM di **Windows** (MSI) | `10-Instalasi-MDM/Windows/10-Instalasi-MDM-Windows-MSI.md` |
| memasang MDM di **Linux** (tar.gz) | `10-Instalasi-MDM/Linux/20-Instalasi-MDM-Linux.md` |
| memasang MDM dengan **Docker** | `10-Instalasi-MDM/Docker/30-Instalasi-MDM-Docker.md` |
| menerbitkan lisensi (vendor) | `20-License-Server/Docker/42-Instalasi-License-Server-Docker.md` |
| mendaftarkan MDM, **menerbitkan lisensi**, memastikan MDM mengambilnya, dan **memaksa check-in** | `00-Panduan/Alur-Lisensi-Lengkap.md` |
| perlu memasang/memperbarui **peta Indonesia** | `30-Peta-Indonesia/00-BACA-SAYA.md` |
| **memperbarui** server yang sudah jalan | `40-Update/00-README.md` |
| mendaftarkan **perangkat Android** | `22-Daftar-Agent-Android.md` (Linux) atau `32-Daftar-Agent-Android.md` (Docker) |
| mendaftarkan **PC Windows** | `10-Instalasi-MDM/Windows/12-Pendaftaran-Agent-Windows.md` |
| menyiapkan **reverse proxy** | `10-Instalasi-MDM/33-Reverse-Proxy.md` |
| memeriksa berkas rilis (manifest, hash) | `50-Manifest/` dan `80-Verifikasi/` |
| ada yang gagal | `00-Panduan/90-Masalah-Umum.md` |
| perlu kembali ke versi lama | `00-Panduan/91-Rollback-dan-Pemulihan.md` |

## Mau pasang apa, ambil berkas yang mana

Semua installer ada di satu tempat: `01-INSTALLER/`. Panduan langkahnya ada di folder `10-`/`20-`.
`<arch>` = `amd64` atau `arm64`; pilih `online` (butuh internet) atau `offline` (semua sudah termasuk).

| Mau pasang | Ambil berkas (jalur penuh dari akar paket) | Panduan |
|---|---|---|
| MDM di **Windows** | `01-INSTALLER/MDM-Server/Windows/cendoryx-server-0.2.8-x64.msi` | `10-Instalasi-MDM/Windows/10-Instalasi-MDM-Windows-MSI.md` |
| MDM di **Linux** | `01-INSTALLER/MDM-Server/Linux/cendoryx-0.2.8-linux-<arch>-<online\|offline>.tar.gz` | `10-Instalasi-MDM/Linux/20-Instalasi-MDM-Linux.md` |
| MDM dengan **Docker** | `01-INSTALLER/MDM-Server/Docker/` (arsip image `*.tar.gz` + `build.log`) | `10-Instalasi-MDM/Docker/30-Instalasi-MDM-Docker.md` |
| License Server di **Windows** | `01-INSTALLER/License-Server/Windows/cendoryx-license-server-0.2.8-x64.msi` | `20-License-Server/Windows/40-Instalasi-License-Server-Windows.md` |
| License Server di **Linux** | `01-INSTALLER/License-Server/Linux/cendoryx-license-server-0.2.8-linux-<arch>-<online\|offline>.tar.gz` | `20-License-Server/Linux/41-Instalasi-License-Server-Linux.md` |
| License Server dengan **Docker** | `01-INSTALLER/License-Server/Docker/` (arsip image `*.tar.gz`) | `20-License-Server/Docker/42-Instalasi-License-Server-Docker.md` |
| Agent **Windows** (PC) | `01-INSTALLER/Agent/Windows/cendoryx-agent-0.2.8-x64.msi` | `10-Instalasi-MDM/Windows/12-Pendaftaran-Agent-Windows.md` |
| Agent **Android** | `01-INSTALLER/Agent/Android/*.apk` | `10-Instalasi-MDM/Linux/22-Daftar-Agent-Android.md` |
| **Peta Indonesia** (opsional) | `30-Peta-Indonesia/Peta-Indonesia/package/` | `30-Peta-Indonesia/00-BACA-SAYA.md` |

Ringkasan hash semua installer: `01-INSTALLER/RINGKASAN-ARTEFAK.md` dan `01-INSTALLER/SHA256SUMS.txt`.

## Urutan yang disarankan

1. **Persiapan**: isi formulir data dan checklist server (`00-Panduan/01-Persiapan-Server-dan-Jaringan.md`).
2. **Pasang server** sesuai installernya. License Server dulu bila Anda operator penerbit,
   lalu MDM (`20-License-Server/`, lalu `10-Instalasi-MDM/`).
3. **Setup wizard + 2FA dengan QR** (`10-Instalasi-MDM/Windows/11-Wizard-Setup-dan-2FA-MDM.md`,
   `.../Linux/21-...`, `.../Docker/31-...`, dan `20-License-Server/2FA-License-Server.md`).
4. **Peta Indonesia**: otomatis bila paket ada di samping installer; bila tidak,
   `30-Peta-Indonesia/`.
5. **Aktifkan lisensi** di dashboard MDM: **Pengaturan → Lisensi**. Alur lengkap daftar → terbit → ambil → verifikasi:
   `00-Panduan/Alur-Lisensi-Lengkap.md`.
6. **Daftarkan satu perangkat** sebagai uji sebelum rollout.

## Versi di rilis ini

| Hal | Nilai 0.2.8 |
|---|---|
| APK agent Android | `versionCode` 19, `versionName` 0.2.8 |
| Agen Windows | MSI 0.2.8.0 |
| Paket peta Indonesia | terpisah dari MSI/tarball; contoh `id-basemap-indonesia` versi `2026.12.16-z15` |

> Angka di atas adalah bawaan skrip build (`deploy/build-signed-release.ps1`, `agent.wxs`,
> `build.gradle.kts`). Nilai artefak final (ukuran, SHA-256, versionCode di manifest) ditulis perakit
> dari berkas nyata saat perakitan; dokumen ini tidak menulis checksum sendiri.

> Upgrade 0.2.6 ke 0.2.7/0.2.8 **belum diuji di VM**. Langkah yang hanya diturunkan dari skrip
> diberi tanda `[Dari skrip]`; yang benar-benar dijalankan/diperiksa diberi tanda `[Terverifikasi]`.
