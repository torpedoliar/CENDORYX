# Pendaftaran agen Windows (PC)

Untuk PC Windows yang akan dikelola MDM. Agen Windows dipasang dengan MSI
`cendoryx-agent-0.2.8-x64.msi` (folder `01-INSTALLER/Agent/Windows/`), lalu didaftarkan dengan token
sekali pakai dari dashboard. Sumber: `web/src/pages/enrollment/WindowsEnrollmentTab.tsx`,
`web/src/lib/windowsEnrollment.ts`, `agent-windows/main.go`, `agent-windows/installer/agent.wxs`.

> **Agen Windows tidak punya self-update** (tidak ada jalur `agent_update` di `agent-windows/*.go`,
> berbeda dengan agen Android). Update = pasang MSI baru secara manual/lewat alat deploy.
> Lihat `40-Update/65-Update-Windows-Agent.md`.

## 1. Prasyarat

- PC Windows 10/11 atau Windows Server x64, PowerShell **Administrator**.
- PC bisa menjangkau server pada **port perangkat 8443** (bukan 8080) lewat reverse proxy L4
  atau langsung.
- Dashboard MDM terbuka dan Anda punya peran yang boleh menerbitkan token.
- MSI agen 0.2.8 dan SHA-256-nya dari `SHA256SUMS.txt`.

## 2. Cocokkan berkas

```powershell
Get-FileHash -Algorithm SHA256 .\cendoryx-agent-0.2.8-x64.msi
```

Bandingkan dengan `SHA256SUMS.txt` di folder installer (`01-INSTALLER/Agent/Windows/`). MSI belum ditandatangani Authenticode:
hash adalah pemeriksaan utama.

## 3. Terbitkan token di dashboard

1. Buka halaman **Pendaftaran** MDM, tab **Windows** (agen Windows).
2. Pilih **Grup tujuan**, masa berlaku token (1 jam/24 jam/7 hari), lalu **Terbitkan token**.
3. Bila ada peringatan kesiapan (URL perangkat belum diisi, pin belum tersedia), perbaiki dulu di
   **Pengaturan → Jaringan**.
4. Salin perintah yang ditampilkan, atau unduh skrip `enroll-windows-<id>.ps1`.

Token ditampilkan sekali; memuat ulang halaman membuangnya.

## 4. Pasang dan daftarkan

Jalankan dari PowerShell Administrator, di folder berisi MSI:

```powershell
msiexec /i cendoryx-agent-0.2.8-x64.msi /qn | Out-Null
& "C:\Program Files\Cendoryx Agent\cendoryx-agent-windows.exe" enroll `
  -server 'https://mdm-agent.perusahaan.com:8443' `
  -token '<TOKEN_DARI_DASHBOARD>' `
  -pin '<PIN_SPKI>'
```

Atau pakai skrip dari dashboard (sudah berisi token + pin + server):

```powershell
.\enroll-windows-xxxxxxxx.ps1
```

- `-server`: alamat perangkat (port 8443), bukan alamat dashboard.
- `-pin`: SPKI pin dari dashboard (**Pengaturan → Jaringan → pin di QR baru**). Jangan memakai
  `-allow-insecure-http` atau `-system-trust` di produksi.
- `-state <file>`: opsional, lokasi berkas state (bawaan
  `%ProgramData%\Cendoryx\agent-state.json`).

## 5. Verifikasi berhasil

```powershell
Get-Service CendoryxAgent
Get-Content "$env:ProgramData\Cendoryx\agent.log" -Tail 20
```

- Layanan `CendoryxAgent` berjalan.
- Log tidak memuat `401`/`403`; heartbeat terkirim.
- Dashboard **Perangkat**: perangkat Windows baru muncul, status terhubung, heartbeat terbaru.

## 6. Rollback / pemulihan

Agen tidak menyimpan data bisnis yang perlu di-backup; konfigurasi (server + kredensial) ada di
`%ProgramData%\Cendoryx\agent-state.json`.

- Daftar ulang: hapus state lalu jalankan `enroll` lagi dengan token baru.
- Hapus agen: `msiexec /x cendoryx-agent-0.2.8-x64.msi /qn` (state tetap; tambahkan pembersihan manual
  folder `%ProgramData%\Cendoryx` bila ingin bersih total).

## 7. Kalau gagal

| Gejala | Penyebab | Solusi |
|---|---|---|
| Token ditolak (`enrollment refused`) | token kedaluwarsa/habis dipakai/dicabut | terbitkan token baru (1 pemakaian per perangkat) |
| Gagal TLS / `certificate` | pin salah atau proxy memutus TLS | salin pin terbaru dari dashboard; pastikan proxy passthrough L4 |
| Tidak bisa menghubungi server | port salah (8080) atau firewall | pakai `:8443`; uji `Test-NetConnection mdm-agent.perusahaan.com -Port 8443` |
| `401/403` di log | kredensial tidak valid | daftar ulang perangkat |
| Token tidak bisa diterbitkan | peran kurang atau URL perangkat belum diisi | minta admin; lengkapi Pengaturan → Jaringan |
