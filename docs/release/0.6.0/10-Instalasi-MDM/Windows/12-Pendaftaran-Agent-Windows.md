# Pendaftaran agen Windows (PC)

Panduan ini disusun untuk teknisi atau petugas IT yang memegang langsung PC Windows yang akan dikelola oleh server MDM Cendoryx. Anda akan memasang berkas installer agen `cendoryx-agent-0.6.0-x64.msi` (dari folder `01-INSTALLER/Agent/Windows/`), lalu mendaftarkan PC tersebut memakai kode pendaftaran sekali pakai (token) dari dashboard MDM. Setelah selesai, PC akan muncul di daftar **Perangkat** dashboard dengan status terhubung.

Peringatan: **agen Windows belum memiliki pembaruan otomatis (*self-update*)**, berbeda dengan agen Android. Untuk memperbarui agen Windows di masa depan, Anda perlu memasang berkas MSI versi baru secara manual atau lewat alat distribusi perusahaan (baca `../../40-Update/65-Update-Windows-Agent.md`).

## 1. Prasyarat

- PC Windows 10, Windows 11, atau Windows Server x64 dengan hak akses **Administrator**.
- PC dapat menjangkau server MDM melalui **port perangkat `8443`** (bukan port dashboard `8080`), baik langsung maupun lewat *reverse proxy* L4 *passthrough*. Jika koneksi gagal, minta tim jaringan membuka jalur ke port `8443`.
- Dashboard MDM sudah terbuka di peramban dan akun Anda memiliki hak untuk menerbitkan token pendaftaran.
- Berkas `cendoryx-agent-0.6.0-x64.msi` di folder `01-INSTALLER/Agent/Windows/` beserta daftar pembanding `01-INSTALLER/SHA256SUMS.txt` (dua folder di atasnya).

## 2. Memeriksa keaslian berkas MSI

1. Di PC Windows yang akan didaftarkan, klik tombol Start, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator** (klik **Yes** bila muncul konfirmasi).
2. Pindah ke folder tempat Anda menyimpan `cendoryx-agent-0.6.0-x64.msi`, misalnya `cd "D:\Cendoryx-Deployment-0.6.0\01-INSTALLER\Agent\Windows"` (ganti huruf drive dan jalur sesuai lokasi Anda).
3. Jalankan perintah berikut:

```powershell
Get-FileHash -Algorithm SHA256 .\cendoryx-agent-0.6.0-x64.msi
Select-String -Path ..\..\SHA256SUMS.txt -Pattern 'cendoryx-agent-0.6.0-x64.msi'
```

Bandingkan nilai pada kolom `Hash` (64 huruf dan angka, abaikan huruf besar atau kecil) dengan baris `Agent/Windows/cendoryx-agent-0.6.0-x64.msi` yang dicetak dari `..\..\SHA256SUMS.txt`. Keduanya harus persis sama. Karena berkas MSI ini belum memiliki tanda tangan digital Windows (Authenticode), pemeriksaan hash adalah pengaman utama untuk memastikan berkas tidak rusak atau diubah.

## 3. Menyiapkan kode pendaftaran di dashboard

1. Di dashboard MDM, buka **Perangkat**, lalu tekan **Tambah HP**.
2. Pada **Jenis perangkat**, pilih **Windows**. Pastikan baris pada **Cek syarat** bertanda **Siap** (tidak perlu APK untuk Windows), lalu tekan **Lanjut**.
3. Pilih grup pada **Masuk ke grup**. Di **Lanjutan**, Anda bisa mengubah **Berlaku selama** (1 jam, 24 jam, atau 7 hari). Tekan **Tampilkan petunjuk**.
4. Pada **Sambungkan komputer Windows**, tekan **Salin perintah PowerShell** atau **Unduh skrip .ps1** (berkas `enroll-windows-<id>.ps1`).

Bila muncul peringatan bahwa pendaftaran Windows belum siap, alamat perangkat atau sidik jari sertifikat belum diatur. Lengkapi di **Pengaturan**, **Server**, **Jaringan**.

Kode pendaftaran hanya tampil **satu kali**. Jangan memuat ulang halaman sebelum Anda menyalin perintah atau mengunduh skrip.

## 4. Memasang dan mendaftarkan agen di PC

Salin berkas `cendoryx-agent-0.6.0-x64.msi` ke satu folder di PC, tanpa mengganti namanya. Perintah dan skrip dari dashboard mencari berkas dengan nama itu di folder tempat Anda menjalankannya, dan memakai versi tertinggi bila ada lebih dari satu. Agen terpasang di `C:\Program Files\Cendoryx Agent\`.

Pilih salah satu cara.

**Cara A — Memakai skrip dari dashboard:** salin berkas `enroll-windows-<id>.ps1` ke folder yang berisi MSI, lalu jalankan (ganti nama berkas sesuai hasil unduhan). Perintah ini melewati kebijakan eksekusi PowerShell hanya untuk satu kali proses ini:

```powershell
powershell -ExecutionPolicy Bypass -File .\enroll-windows-xxxxxxxx.ps1
```

Skrip memuat kode pendaftaran, jadi hapus berkas itu setelah selesai.

**Cara B — Memasang dan mendaftar manual:** ganti `https://mdm-agent.perusahaan.com:8443` dengan alamat perangkat perusahaan Anda, `<TOKEN_DARI_DASHBOARD>` dengan kode pendaftaran, dan `<PIN_SPKI>` dengan **Pin di QR baru** (**Pengaturan**, **Server**, **Jaringan**).

```powershell
& {
  $msi = "cendoryx-agent-0.6.0-x64.msi"
  if (-not (Test-Path -LiteralPath $msi)) { throw "Berkas $msi tidak ada di folder ini. Pindah dulu ke folder berkas itu dengan cd, lalu ulangi." }
  $msi = (Resolve-Path -LiteralPath $msi).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/i `"$msi`" /qn" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Pemasangan agen gagal: $($p.ExitCode)" }
  & "C:\Program Files\Cendoryx Agent\cendoryx-agent-windows.exe" enroll `
    -server 'https://mdm-agent.perusahaan.com:8443' `
    -token '<TOKEN_DARI_DASHBOARD>' `
    -pin '<PIN_SPKI>'
}
```

Arti kode keluar: **`0`** berhasil, **`3010`** berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut**.

Arti tiap opsi perintah:
- `-server`: alamat server khusus perangkat (port `8443`), **bukan** alamat dashboard.
- `-pin`: *SPKI pin* (pengunci identitas sertifikat server agar agen tidak tertipu server palsu) yang terlihat di dashboard (**Pengaturan**, **Server**, **Jaringan**, **Pin di QR baru**). Jangan menggunakan opsi `-allow-insecure-http` atau `-system-trust` di lingkungan produksi.
- `-state <file>`: opsional untuk mengubah lokasi penyimpanan identitas agen (lokasi bawaan adalah `C:\ProgramData\Cendoryx\agent-state.json`).

**Apa yang terlihat di layar saat berhasil:** perintah `enroll` mencetak satu baris dimulai dengan `enrolled: device=... credential=... state=...` (menunjukkan ID perangkat, jenis kredensial, dan lokasi berkas status). Jika gagal, di layar muncul baris `error: ...` beserta alasannya.

## 5. Memastikan pendaftaran berhasil

Masih di PowerShell Administrator, jalankan:

```powershell
Get-Service CendoryxAgent
Get-Content "$env:ProgramData\Cendoryx\agent.log" -Tail 20
```

Arti keluaran yang benar:
- `Get-Service` menampilkan layanan `CendoryxAgent` dengan status `Running`.
- Isi 20 baris terakhir `agent.log` tidak menampilkan kode galat `401` atau `403`. **Jangan mencari *heartbeat* di `agent.log`**, karena agen tidak mencatat *heartbeat* yang berhasil; baris terakhirnya bisa tetap `"not enrolled yet; waiting for ..."` walau PC sudah terdaftar.
- Patokan keberhasilan utama ada di dashboard MDM: buka **Perangkat**, **Daftar HP**, dan pastikan PC Windows baru tersebut berstatus **Online** dengan versi agen `0.5.0-windows`.

## 6. Mendaftar ulang atau menghapus agen

Agen Windows tidak menyimpan data bisnis pengguna; identitas dan kredensialnya hanya disimpan pada berkas `%ProgramData%\Cendoryx\agent-state.json`.
- **Untuk mendaftar ulang:** lebih dulu, di dashboard buka PC tersebut, gulir ke bagian paling bawah, lalu tekan **Lepas perangkat**. Tanpa langkah ini server menolak pendaftaran ulang dengan `403 device_already_enrolled`. Sesudah itu, di PC (PowerShell sebagai Administrator) hapus berkas `agent-state.json` (`Remove-Item "$env:ProgramData\Cendoryx\agent-state.json"`), jalankan ulang perintah `enroll` memakai kode pendaftaran baru dari dashboard, lalu `Restart-Service CendoryxAgent` agar identitas baru langsung dipakai.
- **Untuk menghapus agen:** pindah ke folder yang berisi berkas MSI, lalu jalankan blok di bawah (`0` berhasil, `3010` berhasil tetapi perlu *restart*, selain itu berhenti). Berkas status di `C:\ProgramData\Cendoryx` sengaja tidak ikut terhapus otomatis; hapus manual folder tersebut jika Anda ingin membersihkan seluruh jejak agen.

```powershell
& {
  $msi = "cendoryx-agent-0.6.0-x64.msi"
  if (-not (Test-Path -LiteralPath $msi)) { throw "Berkas $msi tidak ada di folder ini. Pindah dulu ke folder berkas itu dengan cd, lalu ulangi." }
  $msi = (Resolve-Path -LiteralPath $msi).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/x `"$msi`" /qn" -Wait -PassThru
  $p.ExitCode
}
```

## 7. Jika mengalami kegagalan

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| Token ditolak (`enrollment refused`) | Token kedaluwarsa, sudah terpakai, atau dicabut | Terbitkan token baru di dashboard (satu token berlaku untuk satu kali pakai per perangkat). Bila PC ini sudah pernah terdaftar (`device_already_enrolled`), tekan **Lepas perangkat** di dashboard lebih dulu. |
| Gagal TLS atau galat `certificate` | Nilai *pin* salah atau *reverse proxy* memutus TLS di port `8443` | Salin *pin* terbaru dari dashboard; minta tim jaringan memastikan port `8443` memakai *passthrough* L4. |
| Tidak dapat menghubungi server | Port salah (`8080`) atau diblokir firewall | Pastikan alamat memakai `:8443`, lalu uji dengan `Test-NetConnection mdm-agent.perusahaan.com -Port 8443` (`TcpTestSucceeded : True` berarti terbuka). |
| Muncul `401` atau `403` di log | Kredensial perangkat sudah dicabut atau tidak valid | Ikuti **Untuk mendaftar ulang** di bagian 6: **Lepas perangkat** di dashboard, hapus `agent-state.json`, lalu daftarkan ulang dengan token baru. |
| Token tidak dapat diterbitkan | Hak akun kurang atau URL perangkat belum diisi | Minta bantuan administrator dan lengkapi alamat perangkat di **Pengaturan**, **Server**, **Jaringan**. |
