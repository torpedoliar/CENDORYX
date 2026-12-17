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
- Verifikasi **selalu berakhir**: batas 30 menit; kegagalan atau panik dicatat sebagai `invalid`.
- Peta macet: kumpulkan data di `00-Panduan/90-Masalah-Umum.md` bagian E ("Peta macet: data yang diminta dari pemilik").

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
