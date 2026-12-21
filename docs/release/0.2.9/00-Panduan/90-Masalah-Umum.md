# Masalah umum (semua jenis installer)

Urutan yang disarankan saat ada masalah: (1) cek layanan, (2) `/readyz`, (3) versi, (4) log terbaru,
(5) baru ubah sesuatu. Jangan mengubah database atau hak akses sebagai percobaan pertama.

## A. Dashboard tidak terbuka

| Gejala | Periksa | Solusi |
|---|---|---|
| `ERR_CONNECTION_REFUSED` | `Get-Service Cendoryx` / `systemctl status cendoryx` | nyalakan layanan; lihat log |
| Halaman kosong/502 dari proxy | proxy menunjuk port salah | arahkan ke 8080 (atau 8902 untuk Docker web) |
| Login terus logout | cookie secure / proxy tidak dipercaya | isi **Proxy tepercaya** & pakai HTTPS di proxy |
| WebSocket gagal (lihat layar) | proxy tanpa dukungan WS | aktifkan WebSocket |

Log:

```powershell
Get-Content "$env:ProgramData\Cendoryx\logs\cendoryx.log" -Tail 50     # Windows
```

```bash
sudo journalctl -u cendoryx -n 80 --no-pager                            # Linux
docker compose --env-file .env -f compose.prod.yml logs --tail 50 api   # Docker
```

## B. `/readyz` tidak 200

| Jawaban | Arti | Solusi |
|---|---|---|
| koneksi ditolak | proses mati | nyalakan layanan |
| `503 not_ready` | store (DB/auth/agent gateway) tidak terpasang saat start | periksa konfigurasi database, lalu restart |
| 200 | proses hidup | catatan: `/readyz` bukan uji skema database |

```bash
curl -i http://127.0.0.1:8080/readyz
```

## C. Lisensi ditolak

| Pesan | Arti | Solusi |
|---|---|---|
| `license key_id is not trusted by this binary` / "kunci otoritas tidak dipercaya" saat registrasi | kunci License Server berbeda dari k1 tertanam di MDM (fingerprint paket ini `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`) | bandingkan `GET /v1/authority/info` License Server dengan fingerprint itu dan dengan kunci tertanam di biner MDM; bila berbeda, pulihkan Paket Pemulihan yang benar (wizard Opsi B, hanya sebelum setup selesai) atau bangun ulang MDM. Jangan wipe/Purge License Server produksi (`00-Panduan/Memahami-Kunci.md`) |
| `license is expired` | lisensi kedaluwarsa | perpanjang |
| `override_ignored` di `GET /v1/license` | ada `CENDORYX_LICENSE_PUBLIC_KEY` di conf yang diabaikan | hapus baris itu dari `cendoryx.conf`, restart |

Periksa tanpa membuka rahasia: menu **Keamanan** (`Kunci Publik Otoritas`) License Server dan `key_id` di `GET /v1/license`.

## D. 2FA

| Gejala | Solusi |
|---|---|
| Kode 6 digit ditolak | sinkronkan jam ponsel; pakai kode terbaru; pastikan secret utuh |
| QR tidak terbaca | ketik secret manual |
| Ponsel hilang | License Server: owner lain reset dari menu **Keamanan** (daftar Operator). MDM: restore backup atau hubungi vendor |
| Operasi tertutup ("2FA belum aktif") | aktifkan 2FA dulu (License Server mewajibkannya untuk aksi sensitif) |

## E. Peta tidak tampil

| Gejala | Periksa | Solusi |
|---|---|---|
| dashboard jalan tanpa peta | `setup.log`/`journalctl` kata kunci map | pasang paket (`30-Peta-Indonesia/`) |
| paket ada, peta tidak muncul | `CENDORYX_MAP_DIR`, `CENDORYX_MAP_PUBLIC_KEY` | pastikan kunci m1 terisi dan folder benar |
| `state` bukan ready | tanda tangan manifest tidak cocok | pakai paket resmi yang ditandatangani |
| setelah restore/VM baru | peta tidak ikut backup | salin paket lagi dari media |
| baru memasang peta, dashboard menulis "sedang diverifikasi" (`state` = `verifying`) | layanan memverifikasi paket di latar belakang setiap start (hash seluruh berkas, termasuk arsip 2,4 GB, lalu menyalinnya sebagai snapshot ke `maps-cache` di dalam `DATA_DIR`) | tunggu 1-4 menit (disk lambat lebih lama); dashboard menampilkan persen, `GET /v1/maps/config` memuat `progress_bytes`/`total_bytes`, dan log mencatat `map package verification progress` (persen) lalu `verification finished`. Peta muncul sendiri; muat ulang halaman bila perlu. Jangan hapus atau ganti berkas peta selama verifikasi. Butuh ruang bebas minimal 2,4 GB di drive tempat `DATA_DIR` berada (Windows: `C:\ProgramData\Cendoryx\data`; Linux/Docker: nilai `CENDORYX_DATA_DIR`). Bila ruang kurang, status menjadi `invalid` dengan alasan ruang disk tidak cukup |
| `state` terus mengulang `verifying` (looping) atau `maps-cache` menampilkan snapshot `0 byte` padahal log mencatat `finished state=ready` | bug pada **build 0.2.9 pertama, kedua, dan ketiga** (`bfb67cc1...`, `bdc6df5e...`, `81ae01b0...`) di Windows: urutan iterasi map glif tidak deterministik membuat *stamp* paket berubah di setiap panggilan `GET /v1/maps/config` sehingga verifikasi diulang terus, dan handle tulis snapshot yang belum ditutup membuat ukuran direktori NTFS terbaca `0 byte` | perbarui MDM ke **build perbaikan 0.2.9 terbaru (build keempat, commit `08c84e3`, MSI MDM `52f45385...`)** yang membawa *stamp* deterministik, sinkronisasi & pembukaan ulang snapshot read-only `FILE_SHARE_DELETE`, coba ulang otomatis, tombol **Periksa ulang peta**, dan log diagnostik. `Cek-Peta.ps1` langsung memberi peringatan TINGGI bila snapshot `0 byte` atau verifikasi berulang terus, dan tidak menyalahkan antivirus bila verifikasi selesai cepat |
| peta hanya tampil siluet daratan, tanpa jalan/nama/detail (zoom ke Surabaya tetap polos), atau pin menumpuk/kamera jauh di luar Indonesia | bug pada **build 0.2.9 pertama, kedua, dan ketiga** (`bfb67cc1...`, `bdc6df5e...`, `81ae01b0...`): style paket memuat layer `buildings-3d` ganda, protokol PMTiles/ETag/CORS Range belum benar, label tidak tampil, koordinat `0,0` ikut dihitung dan padding fit-bounds/klaster pin belum dikalibrasi | perbarui MDM ke **build keempat (`08c84e3`, MSI MDM `52f45385...`)**; paket peta TIDAK perlu dipasang ulang. **Cara memastikan peta benar:** buka tampilan Peta, zoom ke **Surabaya** — **jalan dan nama jalan/tempat harus muncul**. Bila belum, jalankan `30-Peta-Indonesia\Cek-Peta.ps1` (Windows PowerShell Administrator: `powershell -ExecutionPolicy Bypass -File .\Cek-Peta.ps1`) dan kirim `C:\Cendoryx-Cek-Peta.txt` ke vendor. Fungsi `Cek-Peta.ps1`: memeriksa status `GET /v1/maps/config`, ukuran snapshot `maps-cache`, log verifikasi/tile, dan memberi peringatan bila snapshot `0 byte` atau verifikasi berulang terus |
| `state` = `invalid` setelah verifikasi lama | verifikasi selalu berakhir di status akhir: batas 30 menit, panik/kegagalan baca dicatat sebagai `invalid`, tidak lagi menggantung di `verifying` | bebaskan ruang di drive data (min. 2,4 GB) atau tambahkan pengecualian antivirus, lalu klik **Periksa ulang peta** di dashboard (atau tunggu coba ulang otomatis / restart layanan); snapshot basi di `maps-cache` dibersihkan otomatis saat start |

### Peta macet: jalankan `Cek-Peta.ps1` dan kirim laporan ke vendor

Cara tercepat di Windows Server (hanya membaca, tidak mengubah sistem, dan tidak mencetak rahasia):

1. Buka **Windows PowerShell** sebagai **Administrator** (*Run as administrator*).
2. Pindah ke folder `30-Peta-Indonesia` pada paket rilis (sesuaikan huruf drive bila perlu):
   ```powershell
   cd "D:\Cendoryx-Deployment-0.2.9\30-Peta-Indonesia"
   ```
3. Izinkan eksekusi skrip sementara untuk sesi ini saja:
   ```powershell
   Set-ExecutionPolicy -Scope Process Bypass
   ```
4. Jalankan skrip diagnosis:
   ```powershell
   .\Cek-Peta.ps1
   ```
5. Kirim berkas **`C:\Cendoryx-Cek-Peta.txt`** ke vendor.

Bila perlu melampirkan data tambahan secara manual (tanpa kunci, token, atau kata sandi):

1. Isi `GET /v1/maps/config` (butuh sesi login): `state`, `reason`, `progress_bytes`, `total_bytes`.
2. Baris log yang memuat `map package verification` (`started`, `progress`, `finished`/`failed`, beserta `elapsed`).
3. Ruang kosong drive `DATA_DIR` dan isi folder `maps-cache` (nama dan ukuran berkas saja).
4. Jenis installer, versi (`/v1/version`), jenis disk (SSD/HDD/jaringan), dan ada tidaknya antivirus yang memindai folder peta.
5. Isi `manifest.json` paket peta yang terpasang (versi paket) dan hasil `sha256sum -c` paket di media asal.

## F. Perangkat tidak bisa mendaftar

| Gejala | Solusi |
|---|---|
| Perangkat tidak bisa menghubungi 8443 | cek firewall dan bind (`CENDORYX_AGENT_BIND`); uji `Test-NetConnection host -Port 8443` |
| Sertifikat ditolak | proxy memutus TLS di 8443: ubah ke passthrough L4 |
| Token ditolak | terbitkan token baru; token sekali pakai/kedaluwarsa |
| `401/403` setelah terdaftar | daftar ulang |

## G. Disk dan database

| Gejala | Solusi |
|---|---|
| `insufficient disk space` | kosongkan disk, hapus arsip lama `updater-backups`/`backups` |
| `pre-existing shared memory block is still in use` | `postgres.exe` sisa; setup.ps1 menanganinya; restart bila tetap |
| `postgres did not become healthy` | password env tidak cocok dengan volume lama: pakai env lokal yang cocok |

## H. Port

Windows: `netsh int ipv4 show excludedportrange protocol=tcp`. Linux: `ss -ltnp | grep :8080`.
Pilih port bebas di wizard/opsi, lalu arahkan proxy ke port itu.

## I. Saat melapor ke vendor

Sertakan: versi (`/v1/version`), jenis installer, teks pesan, dan log terkait
(`install.log`, `setup.log`, `cendoryx.log`, `updater.log`). Periksa dulu isi log: bisa memuat data sensitif;
jangan sertakan kunci, token, atau kata sandi.
