# Menelusuri masalah umum (semua jenis installer)

Panduan ini membantu administrator IT mendiagnosis gangguan yang paling sering ditemui pada server Cendoryx versi 0.5.0, baik di Windows, Linux, maupun Docker. Tujuannya agar Anda dapat menemukan penyebab masalah dengan aman tanpa mengubah database atau hak akses terlebih dahulu. Sebelum mulai mengubah konfigurasi, siapkan akses administrator ke server. Di Windows, klik Start, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator**. Di Linux atau Docker, masuk ke server lewat SSH (program terminal dari komputer Anda, misalnya dengan mengetik `ssh user@alamat-server` lalu mengganti `user` dan `alamat-server` dengan akun serta IP server Anda). Saat menyelidiki gangguan, lakukan pemeriksaan berurutan: pastikan layanan berjalan, uji endpoint `/readyz` (alamat pengecekan kesiapan server), periksa versi yang terpasang, lalu baca log terbaru. Langkah perbaikan di bawah baru dilakukan setelah penyebabnya terlihat.

## A. Dashboard tidak bisa dibuka

| Gejala | Yang perlu diperiksa | Tindakan |
|---|---|---|
| Muncul `ERR_CONNECTION_REFUSED` | Jalankan `Get-Service Cendoryx` (Windows) atau `systemctl status cendoryx` (Linux). | Nyalakan layanan yang berhenti, lalu periksa log di bawah untuk mencari alasan berhentinya proses. |
| Halaman kosong atau kode `502` dari *reverse proxy* (server perantara HTTPS di depan MDM) | Periksa port tujuan di konfigurasi *reverse proxy*. | Arahkan ke port dashboard `8080` (atau `8902` untuk kontainer web Docker), atau sesuaikan dengan port yang Anda pilih saat instalasi. |
| Sesi login langsung keluar berulang kali | Periksa pengaturan cookie aman dan kepercayaan proxy. | Isi alamat IP atau subnet di bagian **Proxy tepercaya** dan pastikan *reverse proxy* melayani akses melalui HTTPS. |
| Fitur lihat layar gagal terhubung (WebSocket) | Periksa apakah *reverse proxy* meneruskan koneksi WebSocket. | Aktifkan dukungan WebSocket pada konfigurasi *reverse proxy*. |

Perintah untuk membaca 50 sampai 80 baris log terbaru sesuai platform (untuk Docker, pindah dulu ke folder yang berisi berkas `.env` dan `compose.prod.yml`). Keluaran normal hanya menampilkan catatan aktivitas rutin; jika ada masalah, cari kata seperti `error`, `failed`, atau `denied` di baris paling bawah:

Windows PowerShell:

```powershell
Get-Content "$env:ProgramData\Cendoryx\logs\cendoryx.log" -Tail 50
```

Linux dan Docker:

```bash
sudo journalctl -u cendoryx -n 80 --no-pager
docker compose --env-file .env -f compose.prod.yml logs --tail 50 api
```

## B. Pemeriksaan `/readyz` tidak mengembalikan 200

Jalankan perintah berikut dari terminal server (ganti `8080` bila Anda memakai port dashboard lain) untuk memeriksa apakah proses MDM siap menerima permintaan:

```bash
curl -i http://127.0.0.1:8080/readyz
```

Keluaran yang benar dimulai dengan `HTTP/1.1 200 OK`. Jika muncul pesan tidak bisa terhubung atau `503`, lihat tabel berikut:

| Respons | Arti | Tindakan |
|---|---|---|
| Koneksi ditolak | Proses MDM sedang mati atau mendengarkan port lain. | Nyalakan layanan MDM dan pastikan port yang dipakai sama dengan port pada perintah. Bila Windows baru dinyalakan ulang, tunggu dulu sekitar 1 sampai 3 menit karena layanan belum siap. |
| `503 not_ready` | Komponen penyimpan (database, autentikasi, atau gateway agen) belum siap saat proses mulai. | Periksa konfigurasi dan status database, lalu mulai ulang layanan. |
| `200` | Proses hidup dan siap menerima trafik. | `/readyz` hanya memeriksa kesiapan proses dan tidak menguji kesesuaian skema database. |

## C. Lisensi ditolak

| Pesan atau kondisi | Arti | Tindakan |
|---|---|---|
| `license key_id is not trusted by this binary` atau pesan "kunci otoritas tidak dipercaya" saat registrasi | Kunci publik milik License Server berbeda dari kunci `k1` yang tertanam di biner MDM. *Fingerprint* (sidik jari SHA-256 penanda keaslian kunci) untuk paket ini adalah `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`. | Bandingkan keluaran `GET /v1/authority/info` pada License Server dengan nilai *fingerprint* tersebut dan dengan kunci tertanam di MDM. Jika berbeda, pulihkan Paket Pemulihan yang benar (di wizard awal, **Sudah punya paket pemulihan lama? Pulihkan di sini**, sebelum setup selesai) atau bangun ulang MDM. Jangan hapus bersih (*wipe* atau *purge*) License Server produksi; rujuk `00-Panduan/Memahami-Kunci.md`. |
| `license is expired` | Masa berlaku lisensi sudah habis. | Perpanjang lisensi di License Server, lalu ambil ulang dari dashboard MDM. Pada lisensi format v3 (MDM 0.3.0 ke atas), tidak ada masa tenggang setelah tanggal berakhir. |
| Di MDM, **Pengaturan**, **Lisensi** muncul peringatan `CENDORYX_LICENSE_PUBLIC_KEY diabaikan` | Berkas konfigurasi masih memuat baris `CENDORYX_LICENSE_PUBLIC_KEY` yang kini diabaikan. | Hapus baris tersebut dari `cendoryx.conf`, lalu mulai ulang layanan. |
| Layar MDM menulis lisensi **sudah berakhir**, padahal lisensinya dibatalkan | Pada 0.4.0 dan 0.5.0, pesan untuk lisensi yang dibatalkan sama dengan pesan habis masa berlaku. | Tanyakan kepada operator License Server apakah lisensinya dibatalkan atau habis, lalu minta lisensi baru atau perpanjangan. |
| **Kode Koneksi** ditolak atau sudah tidak berlaku | Kode hanya sekali pakai dan berlaku 30 menit (bawaan). | Buat kode baru di halaman pelanggan. |
| Jendela kode di License Server hanya menawarkan **Buat kode registrasi saja (isi manual)** | Alamat publik License Server belum diisi atau bukan `https`. | Isi di **Pengaturan**, **Server & pemberitahuan**, lalu buat ulang. |

Anda dapat memeriksa identitas kunci tanpa membuka berkas rahasia dengan melihat **Sidik jari server lisensi** di **Pengaturan**, **Keamanan** pada License Server. Di MDM, buka **Pengaturan**, **Lisensi**: status **Aktif** berarti lisensi lolos diperiksa dengan kunci yang tertanam di MDM.

## D. Kendala autentikasi dua faktor (2FA)

| Gejala | Tindakan |
|---|---|
| Kode 6 digit selalu ditolak | Sinkronkan jam server dan jam ponsel melalui NTP, masukkan kode terbaru, dan pastikan *secret* TOTP dimasukkan utuh. |
| Kode QR tidak terbaca kamera | Pilih opsi input manual dan ketik *secret* yang ditampilkan. |
| Ponsel autentikator hilang | Pada License Server, minta akun Pemilik lain menekan **Reset kode pengaman** di **Pengaturan**, **Keamanan**, **Daftar Operator**. Pada MDM, pulihkan dari cadangan atau hubungi vendor. |
| Aksi ditolak karena "2FA belum aktif" | Aktifkan 2FA terlebih dahulu karena License Server mewajibkannya untuk tindakan sensitif. |

## E. Peta Indonesia tidak tampil

| Gejala | Yang perlu diperiksa | Tindakan |
|---|---|---|
| Dashboard berjalan tanpa peta Indonesia | Cari kata kunci `map` di `setup.log` atau `journalctl`. | Pasang paket peta mengikuti panduan di `30-Peta-Indonesia/`. |
| Paket peta sudah ada tetapi tidak muncul | Periksa nilai `CENDORYX_MAP_DIR` dan `CENDORYX_MAP_PUBLIC_KEY`. | Pastikan folder peta benar dan kunci publik peta `m1` terisi. |
| Nilai `state` bukan `ready` | Verifikasi tanda tangan `manifest.json` gagal. | Gunakan paket peta resmi yang ditandatangani dengan kunci `m1`. |
| Peta hilang setelah pemulihan atau pindah mesin virtual | Paket peta tidak ikut tersimpan di dalam arsip cadangan. | Salin ulang paket peta dari media rilis. |
| Dashboard menampilkan status "sedang diverifikasi" (`state` bernilai `verifying`) | Layanan memverifikasi hash seluruh berkas paket (sekitar 2,4 GB) dan menyalin *snapshot* (salinan lokal siap pakai) ke folder `maps-cache` di dalam `DATA_DIR`. | Tunggu 1 sampai 4 menit (bisa lebih lama pada disk lambat). Dashboard menampilkan persentase progres, `GET /v1/maps/config` memuat `progress_bytes` dan `total_bytes`, serta log mencatat `map package verification progress` hingga `verification finished`. Pastikan tersedia minimal 2,4 GB ruang bebas pada drive data (`C:\ProgramData\Cendoryx\data` di Windows, atau nilai `CENDORYX_DATA_DIR` di Linux dan Docker); jika ruang kurang, status menjadi `invalid`. Jangan hapus atau ganti berkas peta selama verifikasi berlangsung. |
| Status terus mengulang `verifying` atau folder `maps-cache` terbaca `0 byte` padahal log mencatat `finished state=ready` | Masalah ini pernah terjadi pada build 0.2.9 sebelum perbaikan di Windows akibat perhitungan penanda paket yang tidak konsisten dan pembacaan ukuran berkas sebelum pegangan tulis ditutup. | Pastikan Anda sudah memakai rilis 0.3.0 atau lebih baru. Jika masih terjadi, jalankan `30-Peta-Indonesia\Cek-Peta.ps1` untuk memeriksa peringatan ukuran `0 byte` atau pengulangan verifikasi, lalu klik **Periksa ulang peta** di dashboard. |
| Peta hanya menampilkan siluet daratan tanpa jalan atau nama tempat, atau pin menumpuk jauh di luar Indonesia | Masalah konfigurasi style peta, protokol PMTiles, dan pengelompokan pin pada build 0.2.9 sebelumnya. | Perbarui server ke versi terbaru tanpa perlu memasang ulang paket peta. Untuk memastikannya, buka tampilan peta lalu perbesar ke **Surabaya**; jalan dan nama tempat seharusnya tampil jelas. Bila belum, jalankan `powershell -ExecutionPolicy Bypass -File .\Cek-Peta.ps1` sebagai Administrator dan kirim `C:\Cendoryx-Cek-Peta.txt` ke vendor. |
| Status berubah menjadi `invalid` setelah verifikasi lama | Verifikasi memiliki batas waktu 30 menit dan selalu berakhir ke status akhir agar tidak menggantung di `verifying`. | Bebaskan minimal 2,4 GB ruang di drive data atau tambahkan pengecualian antivirus untuk folder peta, lalu klik **Periksa ulang peta** di dashboard (atau mulai ulang layanan). *Snapshot* lama yang rusak di `maps-cache` dibersihkan otomatis saat layanan dimulai ulang. |

### Mengambil laporan diagnosis peta di Windows (`Cek-Peta.ps1`)

Skrip `Cek-Peta.ps1` hanya membaca status sistem, tidak mengubah konfigurasi, dan tidak mencetak rahasia.

1. Klik Start, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator**.
2. Pindah ke folder `30-Peta-Indonesia` di dalam paket rilis (ganti `D:\` dengan huruf drive atau lokasi folder tempat Anda mengekstrak paket):

```powershell
cd "D:\Cendoryx-Deployment-0.6.0\30-Peta-Indonesia"
```

3. Izinkan eksekusi skrip hanya untuk sesi PowerShell ini:

```powershell
Set-ExecutionPolicy -Scope Process Bypass
```

4. Jalankan skrip diagnosis:

```powershell
.\Cek-Peta.ps1
```

5. Periksa hasil laporan di `C:\Cendoryx-Cek-Peta.txt`, lalu kirimkan berkas tersebut ke vendor.

Jika vendor meminta data tambahan secara manual, lampirkan hal berikut tanpa menyertakan kunci, token, atau kata sandi:

1. Nilai `state`, `reason`, `progress_bytes`, dan `total_bytes` dari `GET /v1/maps/config` (memerlukan sesi login).
2. Baris log yang memuat `map package verification` (`started`, `progress`, `finished` atau `failed`, beserta `elapsed`).
3. Ruang disk kosong pada drive `DATA_DIR` serta daftar nama dan ukuran berkas di dalam folder `maps-cache`.
4. Jenis installer, keluaran `/v1/version`, jenis disk (SSD, HDD, atau penyimpanan jaringan), serta status antivirus pada folder peta.
5. Versi paket pada `manifest.json` paket peta yang terpasang dan hasil `sha256sum -c` dari media asal.

## F. Perangkat tidak bisa mendaftar

| Gejala | Tindakan |
|---|---|
| Perangkat tidak dapat menjangkau port `8443` | Minta tim jaringan memeriksa firewall dan router agar port `8443` dibuka ke server. Di sisi server, periksa `CENDORYX_AGENT_BIND`, lalu uji dari komputer lain dengan `Test-NetConnection host -Port 8443` (ganti `host` dengan nama domain atau IP server; keluaran benar menampilkan `TcpTestSucceeded : True`, keluaran salah `False`). |
| Sertifikat perangkat ditolak | *Reverse proxy* kemungkinan membuka dan memutus enkripsi TLS di port `8443`. Minta tim jaringan mengubah port `8443` ke mode *passthrough* L4 (meneruskan trafik terenkripsi apa adanya) agar sertifikat keamanan perangkat (*mTLS*) sampai utuh ke proses MDM. |
| Token pendaftaran ditolak | Terbitkan token baru di dashboard karena token bersifat sekali pakai dan memiliki batas kedaluwarsa. |
| Muncul `401/403` setelah perangkat sempat terdaftar | Daftarkan ulang perangkat menggunakan token baru. |

## Pemasangan atau pembaruan server gagal

| Gejala | Tindakan |
|---|---|
| MDM Windows: pembaruan berhenti dengan kode `1603`, dan `C:\ProgramData\Cendoryx\logs\setup.log` memuat `ERROR the update was stopped` | Backup sebelum pembaruan gagal, jadi program lama tidak diganti. Baca baris di atasnya, perbaiki penyebabnya, lalu jalankan MSI lagi (`../40-Update/60-Update-Windows-MSI.md`). |
| MDM Linux: `permission denied for table instance_settings` sesudah memakai installer 0.2.9 atau 0.3.0 | Jalankan installer 0.5.0 (`../10-Instalasi-MDM/Linux/20-Instalasi-MDM-Linux.md` bagian 8). |
| MDM Windows: perbaikan (*repair*) MSI gagal dengan kode `1603`, dan log MSI memuat `Error 1706`. Terjadi bila berkas MSI sumber pemasangan hilang, misalnya sesudah restore dengan rakitan 0.4.0 sebelum paket akhir 0.4.0 | Siapkan MSI yang **versinya sama dengan yang terpasang**. **Salin dulu ke disk lokal yang tetap ada** (misalnya `C:\Cendoryx-Installer\`), jangan jalankan dari DVD, USB, atau folder sementara: Windows mencatat lokasi itu sebagai sumber, sehingga perbaikan berikutnya gagal `1603` lagi bila lokasinya hilang. Lalu buka PowerShell sebagai Administrator dan jalankan `$p = Start-Process msiexec -ArgumentList '/fav "<jalur penuh berkas MSI>" /qn /norestart /l*v C:\Windows\Temp\cendoryx-repair.log' -Wait -PassThru; $p.ExitCode`. Kode `0` berhasil, `3010` berhasil tetapi server perlu di-*restart*; selain itu gagal, lihat `C:\Windows\Temp\cendoryx-repair.log`. Sumber pemasangan pindah ke berkas itu, jadi jangan hapus atau pindahkan sesudahnya. |
| Backup dari layar gagal atau tidak bisa dipulihkan | Lihat `92-Backup-dan-Restore.md`. |

## G. Ruang disk dan database

| Gejala | Tindakan |
|---|---|
| `insufficient disk space` | Kosongkan ruang disk atau bersihkan arsip lama di `updater-backups` atau `backups`. |
| `pre-existing shared memory block is still in use` | Masih ada proses `postgres.exe` lama yang tersisa. Skrip `setup.ps1` mencoba menanganinya otomatis; jika pesan tetap muncul, mulai ulang server Windows. |
| `postgres did not become healthy` | Kata sandi database di berkas env tidak cocok dengan volume data lama. Gunakan berkas env yang sesuai dengan volume tersebut. |

## H. Bentrokan port

Periksa port yang dicadangkan atau sedang dipakai sebelum mengganti konfigurasi:

- Windows (di PowerShell Administrator): jalankan `netsh int ipv4 show excludedportrange protocol=tcp`. Jika port pilihan Anda masuk dalam rentang `Start Port` sampai `End Port` yang muncul, port itu sedang dicadangkan Windows dan tidak dapat dipakai.
- Linux (di terminal SSH): jalankan `ss -ltnp | grep :8080`. Jika tidak ada baris yang muncul, port `8080` kosong. Jika ada baris yang muncul, program pada kolom paling kanan sedang memakai port tersebut.

Pilih port yang bebas di wizard atau opsi instalasi, lalu perbarui port tujuan di *reverse proxy* Anda.

## I. Data yang perlu disiapkan saat melapor ke vendor

Sertakan versi dari `/v1/version`, jenis installer yang digunakan, teks pesan kesalahan, serta berkas log terkait (`install.log`, `setup.log`, `cendoryx.log`, atau `updater.log`). Sebelum mengirim log, periksa isinya dan hapus kunci, token, atau kata sandi bila ada.
