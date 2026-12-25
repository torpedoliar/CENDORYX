# Pemasangan peta Indonesia: Windows MSI

Panduan ini menjelaskan cara memasang atau memperbarui paket peta Indonesia pada server Cendoryx MDM yang berjalan di Windows. Anda dapat membiarkan installer memasangnya secara otomatis saat instalasi pertama, atau memasangnya secara manual setelah server aktif.

Folder penyimpanan akhir peta di Windows adalah `C:\ProgramData\Cendoryx\maps\` (diatur melalui `CENDORYX_MAP_DIR` di dalam `cendoryx.conf`). Folder ini sengaja diletakkan di luar `data\` agar tidak memperbesar ukuran *backup* dan tidak ikut terhapus saat uninstall biasa (tanpa opsi `-Purge`).

## 1. Pemasangan otomatis saat instalasi MSI (cara utama)

Installer mencari dan memasang peta secara otomatis saat instalasi pertama dengan urutan pencarian berikut:
1. Nilai `MAPSOURCE` jika Anda mengisinya pada perintah pemasangan senyap.
2. Folder tempat berkas `.msi` berada, lalu satu folder di atasnya, lalu `C:\Peta`.
3. Di setiap lokasi tersebut, installer memeriksa apakah folder itu langsung berisi `manifest.json`, lalu subfolder `Peta-Indonesia\package`, lalu `peta\package`.

Contoh susunan folder yang langsung dikenali tanpa opsi tambahan:

```text
D:\Peta\
├── cendoryx-server-0.4.0-x64.msi
└── Peta-Indonesia\
    └── package\           <- manifest.json, basemap.pmtiles, style.json, glyphs\
```

Jika Anda ingin menentukan lokasi peta secara eksplisit lewat perintah senyap (ganti `D:\Peta\package` dengan folder paket peta Anda dan `10.0.0.2` dengan IP *reverse proxy* Anda):

1. Klik tombol Start Windows, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator**.
2. Pindah ke folder tempat berkas `cendoryx-server-0.4.0-x64.msi` disimpan, lalu jalankan:

```powershell
& {
  $msi = "cendoryx-server-0.4.0-x64.msi"
  if (-not (Test-Path -LiteralPath $msi)) { throw "Berkas $msi tidak ada di folder ini. Pindah dulu ke folder berkas itu dengan cd, lalu ulangi." }
  $msi = (Resolve-Path -LiteralPath $msi).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/i `"$msi`" MAPSOURCE=`"D:\Peta\package`" PROXYIP=10.0.0.2 /qn /l*v `"install.log`"" -Wait -PassThru
  $p.ExitCode
}
```

Arti kode keluar: **`0`** berhasil, **`3010`** berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut**.

Wizard tampilan grafis MSI **tidak** menyediakan kolom atau tombol pilih lokasi peta. Gunakan `MAPSOURCE`, susunan folder otomatis di atas, atau skrip manual pada bagian 2.

Perilaku installer:
- Jika peta yang sah dengan versi sama atau lebih baru sudah terpasang, penyalinan dilewati (`map package X is already installed ...`).
- Jika folder peta tidak ditemukan, `setup.log` mencatat peringatan tetapi instalasi server tetap berhasil.
- Jika isi folder peta rusak atau hash-nya tidak cocok, installer menampilkan peringatan tanpa menyentuh peta lama dan instalasi tetap berhasil.

## 2. Pemasangan manual setelah instalasi

Anda dapat memilih salah satu cara berikut:

**Cara A — Menggunakan `Pasang-Peta.cmd` (paling mudah):** buka File Explorer ke folder `C:\Program Files\Cendoryx\`, lalu klik dua kali:

```text
C:\Program Files\Cendoryx\Pasang-Peta.cmd
```

Program akan meminta hak **Administrator**, membuka jendela pemilihan folder untuk memilih folder `package` peta Anda, lalu menjalankan pemasangan secara otomatis.

**Cara B — Lewat PowerShell dengan jalur eksplisit** (ganti `D:\Peta\package` dengan lokasi folder paket peta Anda):

```powershell
& "C:\Program Files\Cendoryx\Pasang-Peta.cmd" -Path "D:\Peta\package"
$LASTEXITCODE
```

Tanda kutip dan `&` wajib karena jalur `Program Files` berisi spasi. Skrip menunggu jendela Administrator selesai; `$LASTEXITCODE` berisi kode keluarnya (`0` berarti peta terpasang).

Atau jalankan `setup.ps1` langsung dari PowerShell Administrator dengan melewati kebijakan eksekusi untuk satu kali perintah saja:

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode install-basemap -BasemapPath "D:\Peta\package"
# tanpa -BasemapPath: dicari otomatis di sekitar setup.ps1
```

Proses impor akan memeriksa `manifest.json` dan hash SHA-256 setiap berkas, hanya menyalin berkas yang terdaftar (menolak tautan simbolik atau *reparse point*), menyalin ke folder sementara lalu memeriksa ulang, menghentikan layanan `Cendoryx` sesaat ketika menukar folder, mengatur izin baca layanan, lalu menyalakan kembali layanan.

## 3. Saat memperbarui versi MSI

Pembaruan MSI memakai perilaku yang sama. Peta dilewati bila sudah valid dan sama atau lebih baru, serta hanya diperbarui jika ditemukan paket peta yang lebih baru di samping MSI. Kunci publik peta ditambahkan ke `cendoryx.conf` hanya bila nilainya belum ada (pengaturan pemilik server tidak ditimpa).

## 4. Memastikan peta berhasil terpasang

Di PowerShell Administrator, jalankan keempat perintah berikut:

```powershell
Get-ChildItem "C:\ProgramData\Cendoryx\maps" | Select-Object Name, Length
Get-Content "C:\ProgramData\Cendoryx\logs\setup.log" -Tail 80 | Select-String 'map|peta|basemap'
Get-Content "C:\ProgramData\Cendoryx\cendoryx.conf" | Select-String 'CENDORYX_MAP'
Get-Service Cendoryx
```

Arti keluaran yang benar:
- `Get-ChildItem` menampilkan berkas `basemap.pmtiles`, `manifest.json`, `style.json`, dan folder `glyphs`.
- `setup.log` tidak memuat peringatan gagal impor di baris terakhir.
- `cendoryx.conf` memuat baris `CENDORYX_MAP_DIR` dan `CENDORYX_MAP_PUBLIC_KEY`.
- `Get-Service Cendoryx` menampilkan status `Running`.

Setelah itu, masuk ke dashboard MDM dan muat ulang halaman: peta Indonesia harus tampil dan `GET /v1/maps/config` menjawab `ready`.

## 5. Jika mengalami kegagalan

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| Peta tidak tampil, tetapi dashboard berjalan normal | Paket peta tidak ditemukan saat instalasi | Jalankan `Pasang-Peta.cmd` mengikuti bagian 2. |
| Muncul `warning: ... incomplete or does not match its manifest` | Paket peta rusak atau belum tersalin utuh | Salin ulang seluruh folder paket peta dari media rilis asli. |
| Muncul `no map package given (MAPSOURCE) or found beside the MSI` | Lokasi folder peta tidak sesuai urutan pencarian | Pindahkan ke pola folder pada bagian 1 atau isi `MAPSOURCE`. |
| Status peta bukan `ready` dan peta tidak tersedia | Tanda tangan manifest tidak cocok dengan kunci `m1` | Pastikan Anda memakai paket peta resmi yang ditandatangani kunci `m1`. |
| Impor gagal karena layanan tidak dapat dihentikan | Layanan sedang sibuk | Jalankan ulang sebagai Administrator lalu periksa `setup.log`. |
| Versi peta lama tidak turun ke versi lebih rendah | Sengaja tidak ada penurunan versi otomatis | Impor manual paket peta yang diinginkan memakai `-BasemapPath`. |

Catatan: installer hanya memeriksa hash SHA-256 dan keamanan jalur berkas; pemeriksaan tanda tangan digital `m1` dilakukan oleh server Cendoryx saat berjalan memakai `CENDORYX_MAP_PUBLIC_KEY`.
