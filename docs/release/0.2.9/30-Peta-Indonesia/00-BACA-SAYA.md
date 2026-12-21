# Peta Indonesia: baca dulu

Cendoryx menampilkan peta Indonesia di dashboard. Paket peta adalah **folder terpisah** berisi
PMTiles, style, dan glif, ditandatangani kunci peta **m1** (beda dari kunci rilis r1 dan kunci lisensi k1).
Kunci publik peta dibawa oleh installer, bukan oleh folder paket.

Contoh paket: `id-basemap-indonesia` versi `2026.12.16-z15` (zoom 0–15, ODbL-1.0,
© OpenStreetMap contributors), 771 berkas, sekitar 2,4 GB.

## Isi folder paket

```text
package/
├── manifest.json      daftar aset + SHA-256 tiap aset + versi + tanda tangan
├── basemap.pmtiles    ubin peta
├── style.json         gaya tampilan
└── glyphs/            font PBF (768 berkas)
```

Folder yang sah hanya bila `manifest.json` ada dan setiap aset yang disebutnya cocok SHA-256-nya.
Folder yang tidak lengkap ditolak installer (hanya peringatan; instalasi tetap berhasil).

## Pemasangan otomatis saat instalasi

Installer memasang peta **sekali** pada instalasi pertama:

- Windows MSI, Linux `install.sh`, dan Docker: peta dicari di samping installer, atau diberikan
  eksplisit (`MAPSOURCE`, `--maps`/`MAPS_SRC`, argumen skrip docker).
- Update berikutnya **melewatinya** bila `maps` sudah berisi paket valid versi sama/lebih baru.
- Peta hilang/rusak **tidak menggagalkan** instalasi; dashboard tampil dengan peta 2D dasar.
- Peta **tidak** ada di MSI/tarball/image dan **tidak** masuk backup.

## Kapan perlu memasang ulang peta

| Kejadian | Perlu? |
|---|---|
| Instalasi pertama | otomatis bila paket ditemukan; kalau tidak, pasang manual |
| Update versi server | tidak (peta dipertahankan) |
| Paket peta baru (versi lebih baru) | ya, pasang dengan cara di bawah |
| `uninstall --purge` / `PURGE=1` | ya (peta ikut terhapus di Linux; pasang ulang setelah instal) |
| Server baru / disk baru | ya |
| Restore backup | tidak perlu khusus: peta tidak ikut backup, jadi salin lagi dari media bila server baru |
| Peta tampil rusak / `state` bukan `ready` | ya, pasang ulang paket yang benar |

## Cara memasang per jenis installer

| Installer | Dokumen |
|---|---|
| Windows MSI | `50-Peta-Windows-MSI.md` |
| Linux | `51-Peta-Linux.md` |
| Docker | `52-Peta-Docker.md` |

## Verifikasi di latar belakang (0.2.9)

Setiap layanan start, paket diverifikasi di latar belakang (hash semua berkas, lalu snapshot arsip):

- Status `verifying` bisa 1-4 menit; dashboard menampilkan **persen**, dan `GET /v1/maps/config`
  memuat `progress_bytes` dan `total_bytes`. Log mencatat `map package verification started`,
  `... progress` (persen), lalu `... finished` atau `... failed` beserta `elapsed`.
- Snapshot disimpan di **`maps-cache` di dalam `DATA_DIR`** (bukan folder temp sistem). Drive data
  butuh **ruang kosong minimal 2,4 GB**; bila kurang, status `invalid` dengan alasan ruang disk.
  Sisa snapshot lama dibersihkan otomatis saat start.
- Verifikasi **selalu berakhir**: batas 30 menit; kegagalan atau panik dicatat sebagai `invalid`
  dan kegagalan sementara (timeout, ruang disk, kunci antivirus) otomatis dicoba ulang dengan
  backoff; dashboard juga menyediakan tombol **Periksa ulang peta** saat gagal.
- Peta macet: jalankan `Cek-Peta.ps1` di folder ini (lihat langkah di bawah atau di
  `00-Panduan/90-Masalah-Umum.md` bagian E).

## Diagnosis cepat saat peta macet/gagal (`Cek-Peta.ps1`)

Skrip `Cek-Peta.ps1` (di folder `30-Peta-Indonesia/`) hanya membaca status sistem (tanpa mengubah
berkas, layanan, atau konfigurasi, dan tanpa mencetak kunci/kata sandi) lalu menulis laporan
ringkas beserta dugaan penyebab berperingkat ke `C:\Cendoryx-Cek-Peta.txt`.

1. Buka **Windows PowerShell** sebagai **Administrator** (klik kanan ikon PowerShell → *Run as administrator*).
2. Masuk ke folder `30-Peta-Indonesia` di paket rilis (atau folder tempat `Cek-Peta.ps1` disalin):
   ```powershell
   cd "D:\Cendoryx-Deployment-0.2.9\30-Peta-Indonesia"
   ```
3. Izinkan eksekusi skrip hanya untuk sesi PowerShell ini:
   ```powershell
   Set-ExecutionPolicy -Scope Process Bypass
   ```
4. Jalankan skrip diagnosis:
   ```powershell
   .\Cek-Peta.ps1
   ```
5. Kirim berkas hasil **`C:\Cendoryx-Cek-Peta.txt`** ke vendor untuk ditindaklanjuti.

## Verifikasi peta tampil

- Dashboard menampilkan peta Indonesia setelah halaman dimuat ulang.
- `GET /v1/maps/config` menjawab `"state":"ready"` (butuh sesi login).
- Windows: `Get-Content "C:\ProgramData\Cendoryx\logs\setup.log" -Tail 60 | Select-String 'map|peta'`.
- Linux: `sudo ls /var/lib/cendoryx/maps` dan `sudo grep CENDORYX_MAP /etc/cendoryx/cendoryx.conf`.
- Docker: `docker volume inspect <proyek>_cendoryx_maps` dan `grep CENDORYX_MAP .env`.

## Jangan

- Jangan menaruh kunci privat peta (`map-signing.key`) di folder paket atau server.
- Jangan menyalin sebagian folder paket (mis. hanya `basemap.pmtiles`): manifest dan hash harus utuh.
- Jangan menjadikan folder peta sebagai lokasi backup: peta tidak perlu di-backup, cukup disimpan di media.
