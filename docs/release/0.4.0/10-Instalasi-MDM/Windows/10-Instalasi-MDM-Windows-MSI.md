# Instalasi server MDM di Windows (MSI)

Panduan ini ditujukan bagi administrator Windows yang akan memasang server Cendoryx MDM versi 0.4.0 menggunakan berkas `cendoryx-server-0.4.0-x64.msi` dari folder `01-INSTALLER/MDM-Server/Windows/`. Setelah menyelesaikan semua langkah, Anda akan memiliki tiga layanan Cendoryx yang berjalan, port dashboard yang merespons pemeriksaan kesehatan, dan kode setup sekali pakai untuk melanjutkan ke wizard web. Pemasangan baru sudah dicoba di VM Windows 11 dengan paket akhir 0.4.0; Windows Server belum diuji. Periksa hasil setiap langkah verifikasi di bawah ini sebelum mendaftarkan perangkat.

<!-- MENUNGGU-TAHAP-F: catatan uji Windows merujuk rakitan sebelum perbaikan simulasi -->

## Yang harus disiapkan

Sebelum menjalankan installer, pastikan server memenuhi syarat berikut:

- Sistem operasi Windows Server 2019, 2022, atau 2025 x64 (Windows 10 atau 11 x64 dapat dipakai untuk pengujian) dengan PowerShell 5.1.
- Akun **Administrator** lokal pada server tersebut.
- Ruang disk yang cukup untuk aplikasi, database PostgreSQL bawaan, data, cadangan, serta paket peta Indonesia sekitar 2,4 GB bila dipasang.
- Port TCP 8080 (dashboard) dan 8443 (perangkat) belum dipakai program lain, atau Anda sudah menyiapkan port pengganti beserta catatan dari formulir data instalasi.
- Akses ke folder `01-INSTALLER/MDM-Server/Windows/` yang berisi `cendoryx-server-0.4.0-x64.msi`, serta berkas `01-INSTALLER/SHA256SUMS.txt` (dua folder di atasnya).

## 1. Periksa keutuhan berkas MSI

Karena installer Windows pada rilis ini belum memakai tanda tangan Authenticode (`NotSigned`), pemeriksaan hash SHA-256 adalah cara utama untuk memastikan berkas tidak rusak atau berubah saat disalin.

1. Klik tombol Start di pojok kiri bawah Windows, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator** (klik **Yes** bila muncul jendela konfirmasi).
2. Pindah ke folder tempat Anda menyimpan `cendoryx-server-0.4.0-x64.msi` menggunakan perintah `cd`, misalnya `cd "D:\Cendoryx-Deployment-0.4.0\01-INSTALLER\MDM-Server\Windows"` (ganti jalur Drive dan folder sesuai lokasi Anda).
3. Jalankan perintah berikut untuk menghitung hash (deretan huruf dan angka penanda isi berkas) dan membaca daftar pembandingnya:

```powershell
Get-FileHash -Algorithm SHA256 .\cendoryx-server-0.4.0-x64.msi
Select-String -Path ..\..\SHA256SUMS.txt -Pattern 'cendoryx-server-0.4.0-x64.msi'
```

Perintah pertama menampilkan kolom `Hash` berisi 64 karakter huruf dan angka. Bandingkan deretan itu (abaikan perbedaan huruf besar dan kecil) dengan baris `MDM-Server/Windows/cendoryx-server-0.4.0-x64.msi` yang dicetak dari `..\..\SHA256SUMS.txt` (atau pada `50-Manifest/cendoryx-0.4.0.manifest.json` bila Anda ingin memvalidasi manifest rilis). Keduanya harus persis sama. Jika ada satu karakter saja yang berbeda atau berkas tidak ditemukan, jangan jalankan installer; salin ulang berkas dari media rilis asli lalu periksa kembali.

## 2. Siapkan folder peta Indonesia (opsional)

Jika Anda ingin dashboard langsung menampilkan peta Indonesia setelah instalasi, letakkan paket peta di samping berkas MSI sebelum menjalankan pemasangan. Installer akan mendeteksi susunan folder berikut secara otomatis:

```text
D:\Peta\
├── cendoryx-server-0.4.0-x64.msi
└── Peta-Indonesia\
    └── package\            (manifest.json, basemap.pmtiles, style.json, glyphs\)
```

Anda juga dapat menaruhnya di `D:\Peta\peta\package\`, langsung di `D:\Peta\package\`, atau di drive `C:\Peta\...`. Rincian pemasangan peta tersedia di `30-Peta-Indonesia/50-Peta-Windows-MSI.md`. Jika Anda melewati langkah ini, instalasi tetap berhasil dan dashboard akan menampilkan peta dasar 2D sampai paket peta dipasang belakangan.

## 3. Jalankan installer

Sebelum menjalankan installer, tambahkan pengecualian untuk folder `C:\Program Files\Cendoryx\` pada perangkat lunak antivirus atau EDR server Anda. Jika folder ini diblokir saat pemasangan berlangsung, Windows Installer akan berhenti dengan kode kesalahan 1603 dan layanan tidak terpasang.

Anda dapat memasang melalui tampilan wizard atau lewat baris perintah senyap.

### Pilihan A: menggunakan wizard

1. Klik dua kali `cendoryx-server-0.4.0-x64.msi` dan ikuti alur layar dari **Welcome** ke halaman **Network**.
2. Pada halaman **Network**, isi tiga kolom berikut:
   - **Dashboard port**: port untuk akses dashboard web (bawaan 8080; *reverse proxy*, yaitu server perantara HTTPS di depan MDM, akan meneruskan trafik HTTPS ke port ini).
   - **Device port**: port untuk koneksi agen perangkat (bawaan 8443; trafik TLS perangkat diteruskan langsung ke port ini).
   - **Proxy address**: alamat IP *reverse proxy*. Jika Anda tidak mengelola *reverse proxy*, DNS, sertifikat HTTPS, atau router, tanyakan alamat IP internal *reverse proxy* tersebut kepada tim jaringan dan minta mereka meneruskan HTTPS ke port dashboard serta meneruskan koneksi TLS perangkat (tanpa memutus enkripsi) ke port perangkat. Jika diisi, firewall Windows hanya membuka kedua port itu untuk IP tersebut. Jika dikosongkan, akses dibuka untuk seluruh jaringan lokal (`LocalSubnet`, yaitu satu segmen jaringan tempat server berada).
3. Klik **Next**. Installer memeriksa apakah kedua port benar-benar bebas di server. Jika sebuah port sudah dipakai aplikasi lain atau dicadangkan Windows (misalnya oleh Hyper-V, WSL 2, atau Docker Desktop), wizard akan menampilkan pesan beserta saran port bebas. Ubah ke port yang disarankan, lalu sesuaikan konfigurasi *reverse proxy* Anda nanti.
4. Di halaman **Network** tidak tersedia kolom pemilihan folder peta. Bila paket peta tidak diletakkan di lokasi auto-deteksi pada langkah 2, pasang peta setelah instalasi selesai menggunakan `C:\Program Files\Cendoryx\Pasang-Peta.cmd`.
5. Lanjutkan dari **Ready** hingga proses selesai dan layar **Finish** muncul.

### Pilihan B: instalasi senyap lewat PowerShell

Gunakan opsi ini jika Anda ingin menetapkan jalur peta secara eksplisit atau menyimpan log pemasangan terperinci untuk pemeriksaan. Sebelum menjalankan, ganti `D:\Peta\package` dengan folder paket peta Anda dan `10.0.0.2` dengan alamat IP *reverse proxy* Anda (atau hapus bagian `PROXYIP=10.0.0.2` bila ingin membiarkan akses jaringan lokal).

```powershell
& {
  $msi = "cendoryx-server-0.4.0-x64.msi"
  if (-not (Test-Path -LiteralPath $msi)) { throw "Berkas $msi tidak ada di folder ini. Pindah dulu ke folder berkas itu dengan cd, lalu ulangi." }
  $msi = (Resolve-Path -LiteralPath $msi).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/i `"$msi`" MAPSOURCE=`"D:\Peta\package`" PROXYIP=10.0.0.2 /qn /l*v `"install.log`"" -Wait -PassThru
  $p.ExitCode
}
```

| Opsi | Fungsi |
|---|---|
| `MAPSOURCE` | Jalur folder paket peta secara eksplisit. Kosongkan bila mengandalkan auto-deteksi. |
| `PROXYIP` | Alamat IP *reverse proxy* yang diizinkan mengakses port dashboard dan perangkat. Kosong berarti `LocalSubnet`. |
| `DASHBOARDPORT` / `AGENTPORT` | Mengganti port bawaan 8080 atau 8443. |
| `PURGE=1` | Khusus saat uninstall: menghapus seluruh data aplikasi beserta database. |

Arti kode keluar: **`0`** berhasil, **`3010`** berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut** (misalnya `1603`). Jika gagal, lompat ke bagian 7 di bawah.

Bila server dinyalakan ulang, layanan Cendoryx baru siap setelah sekitar 1 sampai 3 menit. Selama itu layanan bisa masih berstatus `Stopped` dan dashboard belum terbuka. Itu wajar: tunggu 3 menit, lalu periksa lagi.

## 4. Ambil kode setup sekali pakai

Layar selesai wizard menyebut `C:\ProgramData\Cendoryx\logs\setup.log`, yang mencatat baris `SETUP REQUIRED` berisi lokasi kode setup. Baca kode tersebut langsung dari berkas terbatasnya dengan PowerShell Administrator:

```powershell
Get-Content "$env:ProgramData\Cendoryx\data\setup-code.txt"
```

Hasilnya adalah satu kode acak sekali pakai. Jangan kirim kode ini lewat obrolan atau tangkapan layar. Jika berkas tidak ditemukan, kemungkinan wizard setup sudah pernah diselesaikan; periksa baris `SETUP REQUIRED` pada `C:\ProgramData\Cendoryx\logs\setup.log`. Setelah mendapat kode, lanjutkan konfigurasi awal melalui `11-Wizard-Setup-dan-2FA-MDM.md`.

## 5. Pastikan server berjalan dengan benar

1. Jalankan perintah berikut untuk memeriksa status ketiga layanan, endpoint kesiapan, dan versi yang terpasang:

```powershell
Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater | Format-Table Name, Status
Invoke-WebRequest http://localhost:8080/readyz -UseBasicParsing | Select-Object StatusCode
Invoke-RestMethod http://localhost:8080/v1/version
Get-Content "C:\Program Files\Cendoryx\VERSION"
```

Ganti `8080` bila Anda memilih port dashboard lain. Periksa keluaran masing-masing perintah:
- `Get-Service` harus menampilkan tiga baris (`Cendoryx`, `CendoryxPostgreSQL`, `CendoryxUpdater`) dengan kolom `Status` tertulis `Running`. Jika tertulis `Stopped` atau muncul galat merah layanan tidak ditemukan, periksa bagian 7.
- `Invoke-WebRequest` harus menampilkan `StatusCode` bernilai `200`. Jika muncul pesan tidak dapat terhubung atau nilai `503`, layanan belum siap atau port salah.
- `Invoke-RestMethod` dan `Get-Content` harus menampilkan versi `0.4.0`. Jika angkanya berbeda, berkas lama masih terpasang atau belum diperbarui.

2. Buka `http://localhost:8080` di peramban server, selesaikan wizard awal, lalu masuk ke dashboard.
3. Buka menu **Pengaturan**. Di **Lisensi**, lihat status lisensinya (belum terhubung, menunggu, atau aktif). Di **Organisasi**, ada kartu **Autentikasi dua faktor** (2FA). Untuk menyambungkan lisensi dan menambah HP pertama, ikuti `../../01-MULAI-CEPAT.md` mulai bagian B.
4. Jika Anda menyertakan paket peta pada langkah 2 atau 3, periksa log pemasangan peta dengan perintah berikut:

```powershell
Get-Content "$env:ProgramData\Cendoryx\logs\setup.log" -Tail 40 | Select-String 'map|peta|basemap'
```

Setelah verifikasi awal peta di latar belakang selesai, peta Indonesia akan tampil pada halaman peta dashboard.

## 6. Mengembalikan ke versi sebelumnya

Jika Anda perlu membatalkan pembaruan, buka `00-Panduan/91-Rollback-dan-Pemulihan.md`. Secara garis besar, uninstall versi ini tanpa opsi `PURGE=1`, lalu pasang kembali MSI lama atau pulihkan cadangan database. Perubahan skema database tidak dibatalkan otomatis saat biner diturunkan.

## 7. Jika terjadi kegagalan

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| MSI berhenti dengan kode 1603 | Antivirus atau EDR memblokir `cendoryx.exe` (Event Log System 7000, error 5) | Tambahkan pengecualian untuk `C:\Program Files\Cendoryx\`, lalu periksa detailnya dengan `Get-Content install.log -Encoding Unicode \| Select-String 'WixQuietExec:'`. |
| Halaman **Network** menolak port | Port sudah dipakai aplikasi lain atau dicadangkan Windows | Gunakan port bebas yang disarankan wizard. |
| Setelah server dimulai ulang muncul `bind: An attempt was made to access a socket ... forbidden` | Windows memilih ulang blok port cadangan yang bertabrakan | Jalankan ulang MSI dengan nilai `DASHBOARDPORT` atau `AGENTPORT` baru. |
| PostgreSQL menampilkan `pre-existing shared memory block is still in use` | Proses `postgres.exe` lama masih tersisa | Installer akan mencoba menghentikannya otomatis; jika masih terjadi, mulai ulang server Windows. |
| Dashboard tidak bisa dibuka | Layanan berhenti atau belum siap | Jalankan `Get-Service Cendoryx` dan periksa `Get-Content "$env:ProgramData\Cendoryx\logs\cendoryx.log" -Tail 50`. |
| Dashboard berjalan tetapi peta tidak muncul | Paket peta tidak ditemukan atau berkas rusak | Ikuti `30-Peta-Indonesia/50-Peta-Windows-MSI.md` dan jalankan `C:\Program Files\Cendoryx\Pasang-Peta.cmd`. |
| Kode setup tidak ada | Setup sudah selesai atau instalasi dijalankan ulang | Periksa baris `SETUP REQUIRED` pada `C:\ProgramData\Cendoryx\logs\setup.log`. |

Jika masalah belum selesai, kirimkan laporan ke vendor disertai `install.log`, `setup.log`, dan `cendoryx.log`. Periksa isi berkas log sebelum mengirimnya karena log dapat memuat informasi sensitif; hapus kata sandi, token, atau kunci bila ada.
