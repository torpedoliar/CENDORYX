# Peta Indonesia: panduan utama

Panduan ini menjelaskan fungsi, isi, dan cara merawat paket peta Indonesia pada Cendoryx 0.3.0. Anda tidak perlu membongkar isi folder peta; cukup mengetahui di mana ia disimpan, kapan perlu dipasang ulang, dan cara menjalankan skrip pemeriksaan cepat jika peta tidak tampil di dashboard.

Paket peta adalah **folder terpisah** berisi berkas peta (*PMTiles*), gaya tampilan (*style*), dan font label (*glyphs*). Keasliannya ditandatangani menggunakan kunci peta **`m1`** (berbeda dari kunci rilis `r1` dan kunci lisensi `k1`). Kunci publik peta dibawa oleh installer, bukan oleh folder paket peta, agar peta palsu tidak bisa lolos.

Paket peta pada rilis ini adalah `id-basemap-indonesia` versi `2026.12.16-z15` (tingkat perbesaran/zoom 0 sampai 15, lisensi ODbL-1.0, © OpenStreetMap contributors), berisi **771 berkas** dengan ukuran sekitar **2,4 GB**.

## 1. Isi folder paket peta

```text
package/
├── manifest.json      daftar aset + SHA-256 tiap aset + versi + tanda tangan
├── basemap.pmtiles    ubin peta
├── style.json         gaya tampilan
└── glyphs/            font PBF (768 berkas)
```

Folder dianggap sah hanya jika `manifest.json` tersedia dan setiap berkas di dalamnya cocok nilai SHA-256-nya (deretan huruf dan angka penanda keaslian isi berkas). Folder yang tidak lengkap akan ditolak oleh installer dengan catatan peringatan saja, sementara pemasangan server tetap berlanjut.

## 2. Pemasangan otomatis saat instalasi pertama

Installer akan mencoba memasang peta satu kali saat server pertama kali dipasang:
- Pada Windows MSI, Linux (`install.sh`), dan Docker, installer mencari paket peta di sekitar lokasi installer, atau memakai jalur yang Anda berikan secara eksplisit (`MAPSOURCE`, `--maps` / `MAPS_SRC`, atau argumen skrip Docker).
- Pada pembaruan (*upgrade*) berikutnya, installer melewati penyalinan jika folder peta sudah berisi paket yang sah dengan versi sama atau lebih baru.
- Jika peta hilang atau rusak, instalasi server **tidak gagal**; dashboard tetap bisa dibuka dengan latar peta 2D dasar.
- Berkas peta **tidak** dibundel di dalam MSI, tarball Linux, maupun image Docker, dan **tidak** ikut masuk ke dalam cadangan (*backup*).

## 3. Kapan Anda perlu memasang ulang peta

| Situasi | Perlu pasang ulang? |
|---|---|
| Instalasi server pertama kali | Otomatis bila paket ditemukan di samping installer; bila tidak, pasang manual mengikuti tabel di bagian 4. |
| Pembaruan (*upgrade*) versi server | Tidak (peta yang ada tetap dipertahankan). |
| Tersedia versi paket peta yang lebih baru | Ya, ikuti panduan pemasangan sesuai platform. |
| Uninstall bersih (`uninstall --purge` atau `PURGE=1`) | Ya (pada Linux, folder peta ikut terhapus; pasang ulang setelah instalasi baru). |
| Server baru atau disk data baru | Ya. |
| Memulihkan cadangan (*restore backup*) | Tidak ikut di dalam *backup*; salin ulang dari media rilis bila dipulihkan ke server baru. |
| Peta tampil rusak atau status bukan `ready` | Ya, pasang ulang paket peta yang utuh. |

## 4. Panduan pemasangan per jenis server

| Jenis server | Panduan yang dibuka |
|---|---|
| Windows MSI | `50-Peta-Windows-MSI.md` |
| Linux | `51-Peta-Linux.md` |
| Docker | `52-Peta-Docker.md` |

## 5. Cara kerja verifikasi peta di latar belakang (0.3.0)

Setiap kali layanan server Cendoryx menyala, paket peta diperiksa ulang di latar belakang (menghitung hash seluruh berkas lalu menyiapkan salinan arsip):
- Selama status masih `verifying`, proses memerlukan waktu sekitar 1 sampai 4 menit. Dashboard menampilkan **persentase kemajuan**, dan alamat `GET /v1/maps/config` memuat nilai `progress_bytes` serta `total_bytes`. Log server mencatat baris `map package verification started`, `... progress`, lalu `... finished` atau `... failed` beserta durasinya (`elapsed`).
- Salinan kerja disimpan di folder **`maps-cache` di dalam `DATA_DIR`** (bukan folder sementara sistem). Pastikan drive data memiliki **ruang kosong minimal 2,4 GB**; jika kurang, status menjadi `invalid` dengan alasan ruang disk tidak cukup. Sisa salinan lama dibersihkan otomatis saat server menyala.
- Pemeriksaan selalu memiliki batas waktu paling lama **30 menit**. Kegagalan sementara (kehabisan waktu, disk penuh, atau dikunci antivirus) otomatis dicoba ulang secara bertahap; dashboard juga menyediakan tombol **Periksa ulang peta** saat gagal.

## 6. Diagnosis cepat saat peta macet di Windows (`Cek-Peta.ps1`)

Skrip `Cek-Peta.ps1` di folder ini hanya membaca status sistem (tidak mengubah berkas, layanan, atau pengaturan, dan tidak mencetak kunci maupun kata sandi), lalu menyimpan laporan beserta dugaan penyebab ke `C:\Cendoryx-Cek-Peta.txt`.

1. Klik tombol Start Windows, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator** (klik **Yes** bila muncul konfirmasi).
2. Pindah ke folder `30-Peta-Indonesia` di paket rilis (ganti `D:\` sesuai huruf drive atau lokasi folder paket Anda):

```powershell
cd "D:\Cendoryx-Deployment-0.3.0\30-Peta-Indonesia"
```

3. Jalankan skrip diagnosis dengan melewati kebijakan eksekusi PowerShell untuk satu kali proses ini saja (tidak mengubah kebijakan komputer secara permanen):

```powershell
powershell -ExecutionPolicy Bypass -File .\Cek-Peta.ps1
```

4. Setelah selesai, kirimkan berkas **`C:\Cendoryx-Cek-Peta.txt`** kepada vendor untuk diperiksa.

## 7. Memastikan peta sudah tampil dengan benar

- Buka dashboard MDM dan muat ulang halaman: peta Indonesia harus tampil.
- Alamat `GET /v1/maps/config` (membutuhkan sesi login) mengembalikan `"state":"ready"`.
- **Di Windows** (PowerShell Administrator): `Get-Content "C:\ProgramData\Cendoryx\logs\setup.log" -Tail 60 | Select-String 'map|peta'`.
- **Di Linux** (terminal SSH): `sudo ls /var/lib/cendoryx/maps` dan `sudo grep CENDORYX_MAP /etc/cendoryx/cendoryx.conf`.
- **Di Docker** (terminal SSH, dari folder Compose): `docker volume inspect <proyek>_cendoryx_maps` dan `grep CENDORYX_MAP .env`.

## 8. Hal yang dilarang

- Jangan meletakkan kunci privat peta (`map-signing.key`) di dalam folder paket atau server.
- Jangan menyalin hanya sebagian isi folder paket (misalnya hanya `basemap.pmtiles`); seluruh berkas beserta `manifest.json` harus utuh.
- Jangan memakai folder peta sebagai lokasi penyimpanan cadangan (*backup*). Peta cukup disimpan di media rilis asli.
