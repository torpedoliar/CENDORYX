# Pemasangan peta Indonesia: Windows MSI

Sumber: `deploy/windows/setup.ps1` (`InstallBasemapIfNeeded`, `ImportBasemap`, `MapSearchRoots`),
`deploy/windows/map-package.ps1`, `deploy/windows/Pasang-Peta.ps1/.cmd`,
`deploy/windows/cendoryx-server.wxs`, `deploy/windows/README.md`.

Folder peta akhir: `C:\ProgramData\Cendoryx\maps\` (diatur `CENDORYX_MAP_DIR` di `cendoryx.conf`;
di luar `data\` sehingga tidak ikut backup dan tidak dihapus saat uninstall tanpa `-Purge`).

## 1. Otomatis saat instalasi (cara utama)

Installer memasang peta sekali saat instalasi pertama, dari paket yang diberikan atau ditemukan.

**Urutan pencarian** (`[Dari skrip]`, cocok dengan `map-package.ps1`):

1. `MAPSOURCE` bila diisi (properti MSI).
2. Folder MSI (`[SourceDir]`), lalu induknya, lalu `C:\Peta`.
3. Di tiap lokasi: folder itu sendiri bila berisi `manifest.json`, lalu `Peta-Indonesia\package`,
   lalu `peta\package`.

Contoh tata letak yang dikenali tanpa opsi apa pun:

```text
D:\Peta\
├── cendoryx-server-0.2.9-x64.msi
└── Peta-Indonesia\
    └── package\           <- manifest.json, basemap.pmtiles, style.json, glyphs\
```

Perintah senyap dengan lokasi eksplisit:

```powershell
msiexec /i cendoryx-server-0.2.9-x64.msi MAPSOURCE="D:\Peta\package" PROXYIP=10.0.0.2 /qn /l*v install.log
```

Wizard MSI **tidak** punya kolom lokasi peta (tidak ada tombol Browse). Pakai `MAPSOURCE`,
auto-deteksi, atau `Pasang-Peta.cmd`.

Perilaku:

- Peta valid yang sudah terpasang dengan versi sama/lebih baru: dilewati
  (`map package X is already installed ...`).
- Peta tidak ada: `setup.log` mencatat peringatan, instalasi sukses.
- Peta rusak/tidak cocok hash: peringatan, peta lama tidak disentuh, instalasi sukses.

## 2. Manual setelah instalasi

Klik dua kali:

```text
C:\Program Files\Cendoryx\Pasang-Peta.cmd
```

Meminta hak admin sendiri, membuka pemilih folder, lalu memanggil
`setup.ps1 -Mode install-basemap -BasemapPath <folder>`. Dengan argumen, tanpa dialog:

```powershell
C:\Program Files\Cendoryx\Pasang-Peta.cmd -Path D:\Peta\package
```

Atau langsung (PowerShell Administrator):

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode install-basemap -BasemapPath "D:\Peta\package"
# tanpa -BasemapPath: dicari otomatis di sekitar setup.ps1
```

Yang dilakukan impor: verifikasi manifest dan setiap SHA-256, hanya menyalin berkas yang disebut
manifest, menolak link/reparse point, menyalin ke staging, verifikasi ulang, menghentikan layanan
Cendoryx hanya saat swap, menukar folder secara atomik, mengatur ACL baca untuk akun layanan, lalu
menyalakan layanan kembali.

## 3. Saat update MSI

Update memakai perintah yang sama. Peta dilewati bila sudah valid dan sama/lebih baru; dipasang bila
paket di samping MSI lebih baru. Kunci peta ditambahkan ke `cendoryx.conf` hanya bila belum ada
(nilai pemilik tidak ditimpa).

## 4. Verifikasi berhasil

```powershell
Get-ChildItem "C:\ProgramData\Cendoryx\maps" | Select-Object Name, Length
Get-Content "C:\ProgramData\Cendoryx\logs\setup.log" -Tail 80 | Select-String 'map|peta|basemap'
Get-Content "C:\ProgramData\Cendoryx\cendoryx.conf" | Select-String 'CENDORYX_MAP'
Get-Service Cendoryx
```

Lalu login dashboard: peta Indonesia tampil setelah muat ulang. `GET /v1/maps/config` = `ready`.

## 5. Kalau gagal

| Gejala | Penyebab | Solusi |
|---|---|---|
| Peta tidak tampil, dashboard jalan | paket tidak ditemukan saat instal | jalankan `Pasang-Peta.cmd` |
| `warning: ... incomplete or does not match its manifest` | paket rusak/tersalin sebagian | salin ulang paket utuh dari media |
| `no map package given (MAPSOURCE) or found beside the MSI` | lokasi salah | pindahkan ke pola di atas atau isi `MAPSOURCE` |
| `state` bukan ready, peta tidak tersedia | tanda tangan manifest tidak cocok kunci m1 | paket harus yang ditandatangani kunci peta resmi |
| Impor gagal: layanan tidak bisa dihentikan | layanan sibuk | jalankan ulang sebagai Administrator; lihat `setup.log` |
| Peta lama tidak turun versi | desain: tidak ada downgrade otomatis | impor manual paket yang diinginkan dengan `-BasemapPath` |

Catatan: manifest diverifikasi installer hanya untuk hash dan path aman; tanda tangan diverifikasi
server saat berjalan dengan `CENDORYX_MAP_PUBLIC_KEY`.
