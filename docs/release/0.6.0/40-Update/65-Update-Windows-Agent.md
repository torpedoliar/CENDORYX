# Update agen Windows ke Cendoryx 0.6.0 (dari 0.5.0, 0.4.0, 0.3.0, atau 0.2.9)

- **Apakah saya perlu dokumen ini?** Ya, jika Anda mengelola PC Windows yang sudah terdaftar dengan agen `CendoryxAgent` versi `0.5.0`, `0.4.0`, `0.3.0`, atau `0.2.9` dan ingin memperbaruinya ke **`0.6.0`**. Agen Windows **tidak** memiliki fitur pembaruan otomatis (*self-update*), sehingga pembaruan dilakukan dengan menjalankan MSI baru secara manual atau lewat alat distribusi organisasi.
- **Cadangan wajib:** Data pendaftaran perangkat di `C:\ProgramData\Cendoryx\agent-state.json` dipertahankan oleh installer. Anda tidak perlu membuat cadangan server khusus untuk pembaruan agen, namun disarankan menyalin daftar PC uji dan menyimpan MSI agen versi lama jika perlu kembali.
- **Berapa layanan yang berhenti:** **1 layanan** berhenti sementara di masing-masing PC (`CendoryxAgent`) selama beberapa detik ketika MSI dijalankan, lalu menyala kembali otomatis.
- **Titik di mana masih bisa mundur:** Kapan saja pada masing-masing PC dengan melakukan **uninstall** agen `0.6.0` terlebih dahulu (MSI menolak *downgrade* langsung), lalu memasang ulang MSI agen versi lama. Data pendaftaran di `C:\ProgramData\Cendoryx\agent-state.json` tetap utuh selama *uninstall* biasa.

Catatan status uji 0.6.0: **paket agen Windows 0.6.0 sudah dibangun (`cendoryx-agent-0.6.0-x64.msi`, MSI `0.6.0.0`, Template `x64;1033`, 2.392.064 byte; agen tidak berubah sejak 0.5.0, hanya versi naik), tetapi pemasangan dan pembaruan paket ini belum diuji.** Windows Server dan PC fisik juga belum diuji.

## 1. Prasyarat

- Berkas `01-INSTALLER/Agent/Windows/cendoryx-agent-0.6.0-x64.msi`.
- PC Windows yang sudah terdaftar dan akses PowerShell sebagai **Administrator**.
- Installer menggunakan `MajorUpgrade` sehingga versi baru menimpa versi lama sambil mempertahankan berkas `C:\ProgramData\Cendoryx\agent-state.json`.

## 2. Cocokkan SHA-256 berkas MSI

Berkas `01-INSTALLER\SHA256SUMS.txt` menyimpan jalur relatif dari folder `01-INSTALLER\`. Dari folder `40-Update\`:

```powershell
Get-FileHash -Algorithm SHA256 ..\01-INSTALLER\Agent\Windows\cendoryx-agent-0.6.0-x64.msi
Select-String -Path ..\01-INSTALLER\SHA256SUMS.txt -Pattern 'cendoryx-agent-0.6.0-x64.msi'
```

Pastikan nilai `Hash` cocok persis dengan baris pada `SHA256SUMS.txt`.

## 3. Pasang MSI agen 0.6.0

Jalankan perintah berikut di PowerShell Administrator pada PC target (sesuaikan jalur berkas MSI):

```powershell
& {
  $msi = "cendoryx-agent-0.6.0-x64.msi"
  if (-not (Test-Path -LiteralPath $msi)) { throw "Berkas $msi tidak ada di folder ini. Pindah dulu ke folder berkas itu dengan cd, lalu ulangi." }
  $msi = (Resolve-Path -LiteralPath $msi).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/i `"$msi`" /qn" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Pemasangan agen gagal: $($p.ExitCode)" }
  Get-Service CendoryxAgent
  Get-Content "$env:ProgramData\Cendoryx\agent.log" -Tail 20
}
```

Arti kode keluar: **`0`** berhasil, **`3010`** berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut**. Layanan `CendoryxAgent` akan berhenti sejenak lalu menyala kembali dengan pendaftaran perangkat tetap utuh.

MSI agen 0.3.0 (dan terbitan pertama 0.4.0) adalah paket 32-bit; MSI 0.5.0 adalah paket x64. MSI baru menghapus paket lama lebih dulu, lalu memasang ke `C:\Program Files\Cendoryx Agent\`. Bila agen lama berada di `C:\Program Files (x86)\Cendoryx Agent\`, sesuaikan skrip atau pengecualian antivirus yang menunjuk jalur itu. Pendaftaran di `ProgramData` tidak berubah.

## 4. Verifikasi keberhasilan

- `Get-Service CendoryxAgent` menampilkan status `Running`.
- `(Get-CimInstance Win32_Service -Filter "Name='CendoryxAgent'").PathName` menunjuk `C:\Program Files\Cendoryx Agent\`, bukan `Program Files (x86)`.
- Log `C:\ProgramData\Cendoryx\agent.log` memuat baris `Cendoryx agent 0.6.0-windows starting as a service` tanpa galat baru.
- Di dashboard MDM → **Perangkat**, versi agen tampil sebagai `0.6.0-windows` dengan *heartbeat* terbaru.

## 5. Rollback

**Pastikan versi asal agen pada PC terlebih dahulu** (`0.5.0`, `0.4.0`, `0.3.0`, atau `0.2.9`). Untuk kembali ke versi sebelumnya, **uninstall** agen `0.6.0` terlebih dahulu (karena installer menolak *downgrade* langsung dan opsi `/qn` akan gagal diam tanpa pesan), lalu pasang MSI lama.

### Jalur utama: kembali ke 0.5.0

```powershell
& {
  # 0. Pastikan kedua berkas MSI ada sebelum mengubah apa pun
  $msiBaru = "cendoryx-agent-0.6.0-x64.msi"
  $msiLama = "cendoryx-agent-0.5.0-x64.msi"
  foreach ($f in $msiBaru, $msiLama) { if (-not (Test-Path -LiteralPath $f)) { throw "Berkas $f tidak ada di folder ini. Belum ada yang diubah." } }
  $msiBaru = (Resolve-Path -LiteralPath $msiBaru).ProviderPath
  $msiLama = (Resolve-Path -LiteralPath $msiLama).ProviderPath
  # 1. Uninstall Cendoryx Agent 0.6.0 (agent-state.json tetap utuh)
  $p = Start-Process msiexec -ArgumentList "/x `"$msiBaru`" /qn" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Uninstall agen 0.6.0 gagal: $($p.ExitCode)" }
  # 2. Pasang MSI agen 0.5.0
  $p = Start-Process msiexec -ArgumentList "/i `"$msiLama`" /qn" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Pasang agen 0.5.0 gagal: $($p.ExitCode)" }
}
```

### Kembali ke 0.4.0, 0.3.0, atau 0.2.9

Ganti `0.3.0` pada `$msiLama` dengan `0.4.0` atau `0.2.9` bila versi asal Anda demikian:

```powershell
& {
  # 0. Pastikan kedua berkas MSI ada sebelum mengubah apa pun
  $msiBaru = "cendoryx-agent-0.6.0-x64.msi"
  $msiLama = "cendoryx-agent-0.4.0-x64.msi"
  foreach ($f in $msiBaru, $msiLama) { if (-not (Test-Path -LiteralPath $f)) { throw "Berkas $f tidak ada di folder ini. Belum ada yang diubah." } }
  $msiBaru = (Resolve-Path -LiteralPath $msiBaru).ProviderPath
  $msiLama = (Resolve-Path -LiteralPath $msiLama).ProviderPath
  # 1. Uninstall Cendoryx Agent 0.6.0 (agent-state.json tetap utuh)
  $p = Start-Process msiexec -ArgumentList "/x `"$msiBaru`" /qn" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Uninstall agen 0.6.0 gagal: $($p.ExitCode)" }
  # 2. Pasang MSI agen versi lama
  $p = Start-Process msiexec -ArgumentList "/i `"$msiLama`" /qn" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Pasang agen lama gagal: $($p.ExitCode)" }
}
```

Arti kode keluar: **`0`** berhasil, **`3010`** berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut**. Status uji rollback agen: 0.5.0 ke 0.4.0 (lalu naik lagi) lulus pada **VM Windows 11 (bukan Windows Server atau PC fisik)**. Asal 0.3.0/0.2.9 dan PC fisik belum diuji. Jika MSI lama tidak tersedia, daftarkan ulang PC tersebut menggunakan token pendaftaran baru. *Uninstall* biasa tidak menghapus `C:\ProgramData\Cendoryx\agent-state.json`; hapus berkas itu hanya jika Anda memang ingin mendaftarkan ulang PC dari nol.

## 6. Masalah umum

| Gejala | Tindakan |
|---|---|
| Kode gagal `1603` | Izinkan folder program di antivirus/EDR, lalu ulangi dengan tambahan `/l*v agent-upgrade.log` untuk membaca rincian |
| Layanan tidak `Running` | Periksa `Get-Content "$env:ProgramData\Cendoryx\agent.log" -Tail 50` dan pastikan koneksi ke port `8443` server MDM terbuka |
| Galat `401/403` | Kredensial perangkat tidak valid; daftarkan ulang (`../10-Instalasi-MDM/Windows/12-Pendaftaran-Agent-Windows.md`) |
| Versi tidak berubah | Pastikan berkas yang dijalankan adalah MSI `0.6.0` dan tidak ada instalasi duplikat di folder lain |
