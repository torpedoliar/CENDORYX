# Instalasi License Server di Windows (MSI)

Panduan ini **khusus untuk vendor atau operator penerbit lisensi** yang memasang License Server di Windows menggunakan berkas installer `cendoryx-license-server-0.3.0-x64.msi` (dari folder `01-INSTALLER/License-Server/Windows/`). Server MDM milik pelanggan tidak memerlukan pemasangan License Server. Setelah selesai, Anda memiliki layanan License Server yang aktif, terlindungi 2FA, dan siap menerbitkan lisensi.

Langkah pemasangan di bawah diturunkan dari skrip installer dan belum diuji langsung di mesin atau mesin virtual Windows nyata untuk rilis 0.3.0, jadi pastikan Anda menjalankan langkah verifikasi di bagian 6.

## 1. Prasyarat

- Komputer atau server Windows x64 dengan PowerShell 5.1 dan akun **Administrator**.
- Port `18800` kosong (atau siapkan port pengganti yang belum dipakai program lain).
- **Jika ini server baru pertama kali (produksi):** wizard akan membuat kunci otoritas acak. Kunci tersebut hanya cocok dengan paket MDM 0.3.0 (sidik jari `53e39545...`) bila ini memang License Server vendor yang sama.
- **Jika ini server pengganti atau pemulihan bencana (DR):** siapkan **Paket Pemulihan Terenkripsi** beserta frasa sandinya dari penyimpanan offline. Jangan membuat kunci baru.
- Formulir pada `../../00-Panduan/01-Persiapan-Server-dan-Jaringan.md` (bagian License Server) sudah terisi. Jika Anda tidak mengelola *reverse proxy*, DNS, atau sertifikat HTTPS, minta bantuan tim jaringan untuk menyiapkan alamat HTTPS menuju port `18800` dan catat alamat IP internal *reverse proxy* tersebut.

## 2. Memeriksa keaslian berkas installer

1. Klik tombol Start Windows, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator** (klik **Yes** bila muncul jendela konfirmasi).
2. Pindah ke folder tempat Anda menyimpan `cendoryx-license-server-0.3.0-x64.msi`, misalnya `cd "D:\Cendoryx-Deployment-0.3.0\01-INSTALLER\License-Server\Windows"` (ganti huruf drive dan jalur folder sesuai lokasi Anda).
3. Jalankan perintah berikut untuk menghitung hash (deretan 64 huruf dan angka penanda keaslian isi berkas):

```powershell
Get-FileHash -Algorithm SHA256 .\cendoryx-license-server-0.3.0-x64.msi
Select-String -Path ..\..\SHA256SUMS.txt -Pattern 'cendoryx-license-server-0.3.0-x64.msi'
```

Bandingkan nilai pada kolom `Hash` (abaikan huruf besar atau kecil) dengan baris `License-Server/Windows/cendoryx-license-server-0.3.0-x64.msi` yang dicetak dari `01-INSTALLER/SHA256SUMS.txt` (`..\..\SHA256SUMS.txt` dari folder MSI) serta `cendoryx-license-server-0.3.0.manifest.json` di folder `50-Manifest/` bila ada. Keduanya harus persis sama. Jika berbeda, jangan jalankan installer dan salin ulang berkas dari media rilis.

## 3. Memasang License Server

Sebelum menjalankan perintah, ganti `10.0.0.2` dengan alamat IP *reverse proxy* perusahaan Anda (atau ganti `18800` bila memakai port lain). Pada PowerShell Administrator yang sama, jalankan:

```powershell
$p = Start-Process msiexec -ArgumentList '/i "cendoryx-license-server-0.3.0-x64.msi" PROXYIP=10.0.0.2 PORT=18800 /qn /l*v "ls-install.log"' -Wait -PassThru
$p.ExitCode
```

Perintah `/qn` memasang secara senyap tanpa jendela wizard, sedangkan `/l*v "ls-install.log"` menyimpan catatan pemasangan terperinci ke berkas `ls-install.log` di folder saat ini. Jika Anda memilih menjalankan berkas `.msi` dengan klik ganda, wizard hanya menanyakan nomor port (bawaan `18800`) dan alamat IP *reverse proxy*.

Arti kode keluar: **`0`** berhasil, **`3010`** berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut** (periksa bagian akhir berkas `ls-install.log`).

## 4. Membaca kode setup awal

Kode setup adalah kode sekali pakai untuk membuka wizard konfigurasi pertama kali. Di PowerShell Administrator, jalankan:

```powershell
Get-Content "$env:ProgramData\CendoryxLicenseServer\data\setup-code.txt"
```

Salin kode yang tampil di layar. Jangan membagikan kode ini ke luar tim operator.

## 5. Menjalankan wizard pertama, 2FA, dan Paket Pemulihan

1. Buka peramban di server, lalu kunjungi `http://localhost:18800`.
2. Ikuti panduan `../2FA-License-Server.md`: buat akun pemilik (*owner*), lalu pindai kode QR untuk mengaktifkan 2FA (opsi **Lewati untuk sekarang** tersedia, tetapi mengunci operasi sensitif sampai 2FA aktif).
3. Pada tahap kunci otoritas:
   - **Untuk server baru:** pilih **Opsi A: Unduh Paket Pemulihan Baru**, buat frasa sandi yang kuat, unduh berkasnya, lalu segera simpan secara *offline* (terpisah dari frasa sandinya). **Kehilangan Paket Pemulihan berarti semua MDM yang sudah terpasang harus dibangun ulang.**
   - **Untuk server cadangan atau pengganti:** pilih **Opsi B: Pulihkan dari Paket Pemulihan Lama (DR)** dan tempel berkas beserta frasa sandinya. Opsi B **hanya muncul sebelum wizard selesai**.

## 6. Memastikan pemasangan berhasil

Di PowerShell Administrator, jalankan ketiga perintah berikut (ganti `18800` bila Anda memakai port lain):

```powershell
Get-Service CendoryxLicenseServer, CendoryxLicenseServerPG, CendoryxLicenseUpdater | Format-Table Name, Status
Invoke-RestMethod http://localhost:18800/readyz
Invoke-RestMethod http://localhost:18800/v1/version
```

Arti hasil yang benar:
- `Get-Service` menampilkan ketiga layanan (`CendoryxLicenseServer`, `CendoryxLicenseServerPG`, dan `CendoryxLicenseUpdater`) berstatus `Running`. Jika tertulis `Stopped`, layanan gagal menyala.
- `Invoke-RestMethod` ke `/readyz` menjawab berhasil tanpa pesan galat koneksi.
- `Invoke-RestMethod` ke `/v1/version` menampilkan versi `0.3.0`.

Setelah itu, masuk ke dashboard License Server:
1. Buka menu **Keamanan**, lalu pastikan sidik jari (*fingerprint*) otoritas cocok dengan `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152` (nilai yang sama juga tampil pada `/v1/authority/info`).
2. Buka menu **Rilis** untuk memastikan katalog rilis terbaca.

## 7. Rollback dan cadangan

Ikuti panduan `../../00-Panduan/91-Rollback-dan-Pemulihan.md`. Salinan cadangan (*snapshot*) sebelum pembaruan tersimpan otomatis di `C:\ProgramData\CendoryxLicenseServer\snapshots\`.

## 8. Jika mengalami kegagalan

| Gejala | Tindakan |
|---|---|
| Kode kesalahan `1603` saat instalasi | Tambahkan pengecualian untuk folder program pada antivirus atau EDR server, lalu baca `ls-install.log` untuk melihat baris penyebabnya. |
| Port ditolak | Pilih port lain yang belum terpakai program lain pada halaman Network atau parameter `PORT=`. |
| Kunci otoritas tidak cocok dengan MDM | Pulihkan Paket Pemulihan yang benar lewat **Opsi B: Pulihkan dari Paket Pemulihan Lama (DR)** sebelum wizard setup selesai. Jangan membuat kunci baru. **Setelah setup selesai, jangan menghapus bersih (*wipe* atau `PURGE=1`) server produksi** karena database kosong menghasilkan kunci baru sehingga semua MDM tidak cocok lagi. |
| Akses 2FA hilang | Minta pemilik lain mereset 2FA dari menu **Keamanan** (bagian Operator), atau pulihkan server memakai Paket Pemulihan. |
