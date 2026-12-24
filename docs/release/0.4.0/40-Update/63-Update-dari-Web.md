# Update dari web (dashboard) dari 0.2.9 ke Cendoryx 0.3.0

- **Apakah saya perlu dokumen ini?** Ya, jika server MDM **0.2.9** Anda memiliki layanan pembaru (*updater*) aktif dan Anda ingin menaikkan ke **0.3.0** lewat antarmuka dashboard (**Pengaturan instalasi → tab Pembaruan**). Untuk Docker Compose standar (tanpa layanan `updater`), gunakan [62-Update-Docker.md](62-Update-Docker.md).
- **Cadangan wajib:** (1) Simpan **Paket Pemulihan Terenkripsi** License Server secara *offline*, (2) pastikan License Server sudah dicadangkan dan diperbarui ke **0.3.0** terlebih dahulu, dan (3) buat cadangan manual MDM sebelum menekan tombol pembaruan (updater juga membuat cadangan otomatis).
- **Berapa layanan yang berhenti:** **1 layanan aplikasi MDM** berhenti sebentar saat pertukaran biner (`Cendoryx` pada Windows atau `cendoryx` pada Linux; pada Windows, MSI juga menghentikan sementara `CendoryxPostgreSQL` dan `CendoryxUpdater` saat pemasangan).
- **Titik di mana masih bisa mundur:** Bila verifikasi berkas gagal sebelum pertukaran, tidak ada yang berubah. Setelah MDM 0.3.0 aktif dan melakukan *check-in* ke License Server 0.3.0 (konversi lisensi v2 ke v3), kembali bersih ke 0.2.9 memerlukan *restore* cadangan pra-update di **kedua sisi** (License Server dan MDM).

> **Prasyarat wajib:** perbarui **License Server ke 0.3.0 lebih dulu** dan baca [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md). *Check-in* pertama MDM 0.3.0 mengonversi lisensi v2 ke v3 dan **menghanguskan sisa masa tenggang v2**.

Catatan status uji: alur pembaruan dashboard **0.2.9 ke 0.3.0** disusun dari kode dan tes unit, serta **belum diuji di mesin nyata atau VM**.

## 1. Prasyarat

- Layanan updater berjalan:
  - Windows: `CendoryxUpdater` (alamat lokal `127.0.0.1:18910`, konfigurasi di `C:\ProgramData\Cendoryx\updater.conf`).
  - Linux: `cendoryx-updater.service` (alamat lokal `127.0.0.1:18910`, konfigurasi di `/etc/cendoryx/updater.conf`).
  - Docker: hanya bila stack menyertakan layanan `updater` bermode `docker` (compose standar tidak menyertakannya).
- License Server sudah versi **0.3.0** dengan sidik jari kunci otoritas `k1` tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`.
- MDM terhubung ke License Server, lisensi aktif, dan masa pemeliharaan mencakup rilis 0.3.0.
- Ruang kosong minimal **128 MiB** untuk updater, ditambah minimal **2,4 GB** di drive data bila peta Indonesia terpasang.
- Masuk sebagai **admin instansi**, dan pastikan tidak ada pembaruan lain yang sedang berjalan.

## 2. Cek kondisi awal

Buka dashboard MDM → **Pengaturan instalasi → tab Pembaruan**. Kartu paling atas menampilkan versi terpasang, status updater (**Updater aktif** / **Updater tidak menjawab** / **Updater belum dikonfigurasi**), masa lisensi, daftar rilis tersedia, dan riwayat pembaruan. Anda juga dapat memeriksa lewat terminal:

```bash
curl -fsS http://127.0.0.1:8080/v1/version
```

## 3. Pemeriksaan otomatis sebelum pembaruan

Sebelum mengubah berkas apa pun, sistem memeriksa tanda tangan digital rilis, kesesuaian SHA-256 tiap berkas, masa pemeliharaan lisensi, ruang kosong disk (minimal 128 MiB), koneksi database, serta memastikan tidak ada `msiexec` lain yang berjalan di Windows.

| Pesan kesalahan | Penyebab | Tindakan |
|---|---|---|
| `target version is not newer than current version` | Versi paket tidak lebih baru dari versi aktif | Pilih rilis yang lebih baru |
| `current version is below min_from_version` | Lompatan versi terlalu jauh | Perbarui secara bertahap |
| `license maintenance window does not cover this release` | Masa pemeliharaan lisensi tidak mencakup rilis ini | Perpanjang lisensi |
| `license is expired` / `license is required` | Lisensi habis atau belum terpasang | Aktifkan atau perpanjang lisensi |
| `release signature verification failed` / `checksum` | Berkas bundel rusak atau tidak resmi | Unduh ulang bundel resmi |
| `insufficient disk space` | Ruang kosong kurang dari 128 MiB | Kosongkan ruang disk |
| `another update is already running` | Ada proses pembaruan lain berjalan | Tunggu hingga selesai |
| `license key_id is not trusted by this binary` | Kunci License Server tidak cocok dengan `k1` | Cocokkan sidik jari `53e39545...` (lihat `../00-Panduan/Memahami-Kunci.md`) |

## 4. Cadangan otomatis updater

Sebagai langkah pertama, updater membuat cadangan otomatis:
- **Windows:** dump database di `updater-backups\` dan cache MSI versi lama/baru di `updater-cache\`.
- **Linux:** dump database di `/var/lib/cendoryx/updater-backups/` dan biner lama `*.old`.
- **Docker:** catatan image sebelumnya di `prev-images.env`.

Paket peta Indonesia tidak ikut masuk ke cadangan. Cadangan manual tetap disarankan sebelum memperbarui server produksi.

## 5. Langkah pembaruan

### 5a. Online (1 klik)

1. Pastikan badge berstatus **Updater aktif**.
2. Pada daftar **Rilis tersedia**, temukan baris `0.3.0`.
3. Klik **Update sekarang**.
4. Tunggu pesan dimulainya pembaruan hingga halaman menampilkan hasil akhir (halaman memantau hingga 90 detik).

### 5b. Offline (unggah bundel bertanda tangan)

1. Dari dashboard License Server → tab **Rilis**, pilih target (`windows-x64`, `linux-amd64`, `linux-arm64`, `docker-amd64`, atau `docker-arm64`), lalu unduh **Bundle offline** (maksimal 1 GiB).
2. Di dashboard MDM → bagian **Unggah bundle pembaruan offline**, pilih berkas tersebut lalu klik **Unggah & Terapkan**.

### 5c. Jendela pembaruan terjadwal

Anda dapat mencentang **Aktifkan pembaruan otomatis saat maintenance window**, mengisi jam (HH:MM), memilih kanal, lalu menyimpan. Server memeriksa tiap 30 detik dan menerapkan rilis terbaru yang layak sekali per hari.

## 6. Verifikasi keberhasilan

```bash
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version
```

- Pastikan `/v1/version` mengembalikan `0.3.0`.
- Periksa layanan: `Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater` (Windows) atau `systemctl status cendoryx cendoryx-updater` (Linux).
- Di dashboard, riwayat pembaruan menampilkan `0.2.9 -> 0.3.0` dengan status `succeeded`.
- Buka **Pengaturan → Lisensi**, klik **Periksa sekarang**, dan pastikan `GET /v1/license` menampilkan `format_version: 3` serta `set_sequence >= 1` (jika status menjadi `expired` disertai pemberitahuan konversi, perpanjang paket `base` di License Server lalu klik **Periksa sekarang**).
- Pastikan peta Indonesia selesai diverifikasi di latar belakang (ruang kosong minimal **2,4 GB** di drive data) dan minimal satu perangkat mengirim *heartbeat*.

## 7. Bila pembaruan gagal

- **Gagal saat verifikasi awal:** tidak ada berkas yang diubah; riwayat mencatat `failed` beserta alasannya.
- **Gagal setelah penggantian berkas (`/readyz` tidak sehat dalam 45 detik):** Windows mengembalikan versi lama (`rolled_back`), atau menandai `failed` bila perlu pemulihan manual. Linux/Docker mengembalikan biner/image lama dan memulihkan database dari dump bila migrasi sudah berjalan.
- **Gagal memulihkan database:** muncul pesan `also DB restore failed`; lakukan pemulihan manual dari cadangan pra-update.

## 8. Rollback manual dan batas 0.3.0 ke 0.2.9

Tombol **Rollback ke v\<versi\>** muncul bila pembaruan terakhir sukses dan versi aktif sama dengan versi tersebut. Namun, **migrasi database 0.3.0 (`0067`, `0068`) bersifat menambah saja (*expand-only*) dan tidak dibatalkan oleh tombol rollback**. Untuk kembali bersih ke 0.2.9, **pasang ulang program 0.2.9 terlebih dahulu tanpa `PURGE`/`--purge` (khusus License Server Windows wajib *uninstall* dulu), baru *restore* cadangan pra-update di kedua sisi** (MDM dan License Server). Langkah *rollback* 0.3.0 ke 0.2.9 ini **belum diuji di mesin nyata**. Lihat `../00-Panduan/91-Rollback-dan-Pemulihan.md` dan [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md).
