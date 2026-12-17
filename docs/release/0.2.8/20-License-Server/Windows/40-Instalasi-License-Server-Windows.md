# Instalasi License Server di Windows (MSI)

**Khusus vendor/operator penerbit lisensi.** Server MDM pelanggan tidak memerlukannya.
Berlaku untuk `cendoryx-license-server-0.2.8-x64.msi` dari `01-INSTALLER/License-Server/Windows/` di paket standar ini.
Sumber: `deploy/windows/setup-license-server.ps1`,
`deploy/windows/cendoryx-license-server.wxs`, `deploy/windows/ls-ui.wxs`.

> Status: lifecycle MSI License Server 0.2.8 belum dijalankan di VM ini. `[Dari skrip]` diturunkan
> dari membaca skrip.

## 1. Prasyarat

- Windows Server x64, PowerShell 5.1, Administrator.
- Port 18800 bebas (atau pilihan Anda).
- **Recovery pack yang cocok dengan k1 MDM** sudah disiapkan operator (jangan buat kunci baru untuk menggantikan k1).
- Formulir data instalasi terisi (bagian License Server).

## 2. Cocokkan berkas

```powershell
Get-FileHash -Algorithm SHA256 .\cendoryx-license-server-0.2.8-x64.msi
```

Bandingkan dengan `SHA256SUMS.txt` dan, bila ada, `cendoryx-license-server-0.2.8.manifest.json` di
`50-Manifest/`.

## 3. Instal `[Dari skrip]`

```powershell
msiexec /i cendoryx-license-server-0.2.8-x64.msi PROXYIP=10.0.0.2 PORT=18800 /qn /l*v ls-install.log
```

Wizard hanya menanyakan port (halaman Network versi License Server) dan IP proxy. Default port 18800.

## 4. Baca kode setup

```powershell
Get-Content "$env:ProgramData\CendoryxLicenseServer\data\setup-code.txt"
```

## 5. Wizard pertama + 2FA

Buka `http://localhost:18800` dan ikuti `2FA-License-Server.md`: buat akun owner, pindai QR 2FA
(atau **Lewati untuk sekarang**), dan **pulihkan recovery pack** yang cocok dengan MDM.

## 6. Verifikasi berhasil

```powershell
Get-Service CendoryxLicenseServer, CendoryxLicenseServerPG, CendoryxLicenseUpdater | Format-Table Name, Status
Invoke-RestMethod http://localhost:18800/readyz
Invoke-RestMethod http://localhost:18800/v1/version
```

Login UI -> tab **Kunci Otoritas** menampilkan Key ID yang cocok dengan k1 MDM -> tab **Rilis** berisi katalog.

## 7. Rollback

`00-Panduan/91-Rollback-dan-Pemulihan.md`; snapshot pra-upgrade ada di
`C:\ProgramData\CendoryxLicenseServer\snapshots\`.

## 8. Kalau gagal

| Gejala | Solusi |
|---|---|
| 1603 | izinkan folder program di EDR; baca `ls-install.log` |
| Port ditolak | ganti port di halaman Network |
| Kunci otoritas tidak cocok dengan MDM | pulihkan recovery pack yang benar; jangan membuat kunci baru |
| 2FA hilang | owner lain me-reset dari tab Operator; atau recovery pack |
