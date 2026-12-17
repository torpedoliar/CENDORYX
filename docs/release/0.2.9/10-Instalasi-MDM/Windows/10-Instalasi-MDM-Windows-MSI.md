# Instalasi MDM di Windows (MSI)

Berlaku untuk `cendoryx-server-0.2.9-x64.msi` dari `01-INSTALLER/MDM-Server/Windows/` di paket standar ini.
Sumber: `deploy/windows/cendoryx-server.wxs`, `deploy/windows/setup.ps1`, `deploy/windows/ui.wxs`.

> **Status uji:** lifecycle MSI 0.2.9 belum dijalankan di VM ini. Langkah `[Terverifikasi]` berarti
> perintahnya diperiksa terhadap skrip/dokumen repo; `[Dari skrip]` berarti diturunkan dari membaca
> skrip dan belum dijalankan.

## 1. Prasyarat

- Windows Server 2019/2022/2025 x64 (atau Windows 10/11 x64 untuk uji), PowerShell 5.1,
  akun **Administrator**.
- Ruang disk: aplikasi + PostgreSQL + data + backup + **paket peta (~2,4 GB)**.
- EDR/AV: izinkan `C:\Program Files\Cendoryx\` sebelum instalasi (kalau tidak: error 1603).
- Port 8080/8443 (atau pilihan Anda) bebas.
- Formulir data instalasi sudah terisi.

## 2. Cocokkan berkas MSI `[Terverifikasi]`

```powershell
Get-FileHash -Algorithm SHA256 .\cendoryx-server-0.2.9-x64.msi
Get-Content .\SHA256SUMS.txt
```

Hash harus sama. MSI belum ditandatangani Authenticode (`NotSigned`) di rilis ini; hash adalah
pemeriksaan utama. Cocokkan juga dengan `50-Manifest/cendoryx-0.2.9.manifest.json` bila berkas itu ada.

## 3. Siapkan folder peta (opsional, tapi disarankan)

Installer mencari paket peta otomatis di samping MSI (lihat `30-Peta-Indonesia/50-Peta-Windows-MSI.md`).
Bentuk folder yang dikenali:

```text
D:\Peta\
├── cendoryx-server-0.2.9-x64.msi
└── Peta-Indonesia\
    └── package\            (manifest.json, basemap.pmtiles, style.json, glyphs\)
```

Boleh juga `D:\Peta\peta\package\`, `D:\Peta\package\` langsung, atau `C:\Peta\...`.
Tanpa peta, instalasi tetap berhasil: dashboard tampil dengan peta 2D dasar.

## 4. Instal `[Dari skrip]`

Klik dua kali MSI, atau senyap:

```powershell
msiexec /i cendoryx-server-0.2.9-x64.msi MAPSOURCE="D:\Peta\package" PROXYIP=10.0.0.2 /qn /l*v install.log
```

| Opsi | Arti |
|---|---|
| `MAPSOURCE` | folder paket peta eksplisit (opsional; auto-deteksi bila kosong) |
| `PROXYIP` | IP reverse proxy; port 8080/8443 hanya dibuka untuk IP itu. Kosong = LocalSubnet |
| `DASHBOARDPORT` / `AGENTPORT` | ganti port bawaan 8080/8443 |
| `PURGE=1` | hanya saat uninstall: hapus juga semua data |

Wizard (klik dua kali) hanya menampilkan halaman **Network**: port dashboard, port perangkat, dan
IP proxy. **Tidak ada kolom lokasi peta di wizard**; pakai `MAPSOURCE`, auto-deteksi, atau
`Pasang-Peta.cmd` setelahnya.

Kalau halaman Network menolak port: port itu dipakai program lain atau dipesan Windows
(Hyper-V/WSL 2/Docker Desktop); pakai port yang ditawarkan wizard dan arahkan proxy ke port itu.

## 5. Baca kode setup `[Terverifikasi]`

Installer menulis kode setup sekali pakai ke berkas terbatas, bukan ke log:

```powershell
Get-Content "$env:ProgramData\Cendoryx\data\setup-code.txt"
```

Jangan kirim kode ke chat atau tangkapan layar. Lanjutkan di
`11-Wizard-Setup-dan-2FA-MDM.md`.

## 6. Verifikasi berhasil `[Terverifikasi]`

```powershell
Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater | Format-Table Name, Status
Invoke-WebRequest http://localhost:8080/readyz -UseBasicParsing | Select-Object StatusCode
Invoke-RestMethod http://localhost:8080/v1/version
Get-Content "C:\Program Files\Cendoryx\VERSION"
```

Harapan: ketiga layanan `Running`, `/readyz` HTTP 200, versi `0.2.9`.

Lalu buka `http://localhost:8080`, selesaikan wizard, login, dan periksa:

- **Pengaturan → Lisensi**: status lisensi (aktif / belum berlisensi).
- **Pengaturan → Autentikasi dua faktor** (2FA): status.
- Peta tampil: dashboard menampilkan peta Indonesia (bila paket terpasang).

Cek peta dari sisi server:

```powershell
Get-Content "$env:ProgramData\Cendoryx\logs\setup.log" -Tail 40 | Select-String 'map|peta|basemap'
```

## 7. Rollback

Lihat `00-Panduan/91-Rollback-dan-Pemulihan.md`. Ringkas: uninstall tanpa purge lalu pasang MSI lama,
atau restore backup. Migrasi database tidak dibatalkan otomatis.

## 8. Kalau gagal

| Gejala | Penyebab | Solusi |
|---|---|---|
| MSI gagal, kode 1603 | EDR memblokir `cendoryx.exe` (Event Log System 7000, error 5) | Izinkan folder program di EDR; lihat `Get-Content install.log -Encoding Unicode \| Select-String 'WixQuietExec:'` |
| Halaman Network menolak port | port dipakai/dipesan Windows | pakai port bebas dari wizard |
| Setelah reboot: `bind: An attempt was made to access a socket ... forbidden` | blok port cadangan dipilih ulang | jalankan ulang MSI dengan `DASHBOARDPORT`/`AGENTPORT` baru |
| PostgreSQL: `pre-existing shared memory block is still in use` | `postgres.exe` sisa | `setup.ps1` menghentikannya otomatis; bila tetap, restart server |
| Dashboard tidak terbuka | layanan mati/belum siap | `Get-Service Cendoryx`; `Get-Content "$env:ProgramData\Cendoryx\logs\cendoryx.log" -Tail 50` |
| Peta tidak tampil, dashboard jalan | paket tidak ditemukan/rusak | lihat `30-Peta-Indonesia/50-Peta-Windows-MSI.md`; jalankan `C:\Program Files\Cendoryx\Pasang-Peta.cmd` |
| Kode setup tidak ditemukan | setup sudah selesai atau dijalankan ulang | cek `C:\ProgramData\Cendoryx\logs\setup.log` baris `SETUP REQUIRED` |

Bug atau perilaku tak terduga: laporkan ke vendor dengan `install.log`, `setup.log`, dan `cendoryx.log`
(setelah memeriksa isinya; log bisa memuat data sensitif).
