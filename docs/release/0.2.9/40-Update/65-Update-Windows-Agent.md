# Update agen Windows dari 0.2.8 ke Cendoryx 0.2.9

Agen Windows (`CendoryxAgent`, `agent-windows/`) **tidak** punya self-update: tidak ada jalur
`agent_update` di `agent-windows/*.go`, berbeda dengan agen Android. Update berarti menjalankan MSI
baru secara manual atau lewat alat deploy organisasi.

Sumber: `agent-windows/installer/agent.wxs`, `agent-windows/main.go`,
`web/src/pages/enrollment/WindowsEnrollmentTab.tsx`.

## 1. Prasyarat

- MSI agen 0.2.9 (`cendoryx-agent-0.2.9-x64.msi`) dan `SHA256SUMS.txt`.
- PC Windows yang sudah terdaftar, PowerShell Administrator.
- MSI memakai `MajorUpgrade` dengan `UpgradeCode` tetap: versi baru menimpa versi lama, data di
  `%ProgramData%\Cendoryx\agent-state.json` tetap.

## 2. Cocokkan berkas

```powershell
Get-FileHash -Algorithm SHA256 .\cendoryx-agent-0.2.9-x64.msi
```

## 3. Pasang MSI baru `[Dari skrip]`

```powershell
msiexec /i cendoryx-agent-0.2.9-x64.msi /qn
Get-Service CendoryxAgent
Get-Content "$env:ProgramData\Cendoryx\agent.log" -Tail 20
```

Layanan berhenti selama instalasi lalu menyala lagi. Perangkat tetap terdaftar (state tidak dihapus).

## 4. Verifikasi berhasil

- `Get-Service CendoryxAgent` = Running.
- `agent.log` menampilkan `Cendoryx agent 0.2.9-windows starting as a service` tanpa error.
- Dashboard **Perangkat**: versi agen 0.2.9 (`0.2.9-windows`) dan heartbeat terbaru.

## 5. Rollback

```powershell
msiexec /i cendoryx-agent-0.2.8-x64.msi /qn
```

Bila MSI lama tidak ada, daftar ulang perangkat dengan token baru setelah versi diperbaiki.
State agen tidak dihapus oleh uninstall biasa; hapus `%ProgramData%\Cendoryx\agent-state.json` hanya bila ingin daftar ulang.

## 6. Kalau gagal

| Gejala | Solusi |
|---|---|
| 1603 | izinkan folder di EDR; baca log MSI `/l*v` |
| Layanan tidak Running | `Get-Content ...\agent.log -Tail 50`; periksa koneksi ke port 8443 |
| `401/403` | kredensial tidak valid: daftar ulang (`10-Instalasi-MDM/Windows/12-Pendaftaran-Agent-Windows.md`) |
| Versi tidak berubah | MSI yang dijalankan bukan 0.2.9, atau instalasi lain di folder lain |
