# Update dari web (dashboard) ke Cendoryx 0.5.0 (dari 0.4.0, 0.3.0, atau 0.2.9)

> **PENTING:** HP di grup **tanpa kebijakan** bebas dari aturan lama begitu server MDM diperbarui. Periksa grup sebelum update (`../00-Panduan/95-Mengelola-HP-Sehari-hari.md`).

- **Apakah saya perlu dokumen ini?** Ya, jika server MDM Anda (**0.4.0**, **0.3.0**, atau **0.2.9**) punya layanan pembaru (*updater*) aktif dan Anda ingin memperbaruinya dari dashboard. Untuk Docker Compose standar (tanpa layanan `updater`), gunakan [62-Update-Docker.md](62-Update-Docker.md).
- **Cadangan wajib:** (1) Simpan **Paket Pemulihan Terenkripsi** License Server di luar server, (2) License Server sudah dicadangkan dan diperbarui ke **0.5.0**, (3) buat cadangan manual MDM sebelum menekan tombol pembaruan (updater juga membuat cadangan otomatis).
- **Berapa layanan yang berhenti:** **1 layanan aplikasi MDM** berhenti sebentar (`Cendoryx` di Windows atau `cendoryx` di Linux; di Windows, MSI juga menghentikan sementara `CendoryxPostgreSQL` dan `CendoryxUpdater`).
- **Titik di mana masih bisa mundur:** Bila pemeriksaan berkas gagal sebelum pertukaran, tidak ada yang berubah. Sesudah berhasil, lihat bagian 8.

> **Perbarui License Server dulu.** Dari 0.2.9, baca [Migrasi-Lisensi-0.5.0.md](Migrasi-Lisensi-0.5.0.md) dulu.

> **License Server 0.3.0 di Windows: jangan diperbarui lewat dashboard.** Jalankan MSI License Server 0.5.0 langsung di server, lihat [60-Update-Windows-MSI.md](60-Update-Windows-MSI.md) langkah 5a. Bila sudah terlanjur dan gagal, riwayat bisa menulis **Berhasil** sesudah License Server dipasang lewat MSI, jadi periksa versinya, jangan hanya riwayat.

**Letak menu berbeda sebelum dan sesudah pembaruan.** Di dashboard versi lama (yang sedang Anda pakai), buka menu **Pengaturan**, cari kartu **Pengaturan instalasi**, lalu pilih **Pembaruan**. Sesudah 0.5.0 terpasang, letaknya **Pengaturan**, **Server**, lalu **Pengaturan instalasi** dan **Pembaruan**.

Catatan status uji 0.5.0: untuk **Linux**, **diuji pada paket 0.5.0** dalam container Ubuntu 24.04 offline (bukan server fisik): unggah rilis, bundle offline, rollback otomatis saat migrasi gagal, unggah ulang sampai berhasil (backup langsung berhasil), dan tombol Rollback lulus (sesudah Rollback ke 0.4.0, wajib jalankan `chown` di bagian 7 dan 8). **Docker:** compose standar tanpa layanan updater sehingga pembaruan lewat dashboard tidak berlaku. **Windows (VM Windows 11, bukan Windows Server):** pembaruan lewat dashboard 0.4.0 ke 0.5.0 tanpa internet, gagal di migrasi (`rolled_back`, data/kunci utuh; pesan riwayat 0.4.0 tetap keliru menyebut cadangan gagal karena penilainya updater 0.4.0), dan tombol **Rollback** (setelah MSI 0.4.0 disalin ke `updater-cache`) lulus. Windows Server belum diuji.

## 1. Prasyarat

- Layanan updater berjalan:
  - Windows: `CendoryxUpdater` (alamat lokal `127.0.0.1:18910`, konfigurasi di `C:\ProgramData\Cendoryx\updater.conf`).
  - Linux: `cendoryx-updater.service` (alamat lokal `127.0.0.1:18910`, konfigurasi di `/etc/cendoryx/updater.conf`).
  - Docker: hanya bila stack menyertakan layanan `updater` bermode `docker` (compose standar tidak menyertakannya). Tanpa layanan itu, bagian **Pembaruan** menampilkan **Diperbarui lewat skrip (Docker)**; ikuti [62-Update-Docker.md](62-Update-Docker.md).
- License Server sudah versi **0.5.0** dengan sidik jari kunci otoritas `k1` tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`.
- MDM terhubung ke License Server, lisensi aktif, dan masa pemeliharaan mencakup rilis 0.5.0.
- Ruang kosong minimal **128 MiB** untuk updater, ditambah minimal **2,4 GB** di drive data bila peta Indonesia terpasang.
- Masuk sebagai **admin instansi**, dan pastikan tidak ada pembaruan lain yang sedang berjalan.

## 2. Cek kondisi awal

Buka bagian **Pembaruan** (lihat letaknya di atas). Kartu paling atas menampilkan versi terpasang, status updater (**Updater aktif** / **Updater tidak menjawab** / **Updater belum dikonfigurasi**), masa lisensi, daftar rilis tersedia, dan riwayat pembaruan. Anda juga dapat memeriksa lewat terminal:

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
2. Pada daftar **Rilis tersedia**, temukan baris `0.5.0`. Bila belum muncul, minta operator License Server memeriksa saluran rilisnya (**Rilis** di License Server).
3. Klik **Update sekarang**.
4. Tunggu pesan dimulainya pembaruan hingga halaman menampilkan hasil akhir (halaman memantau hingga 90 detik).

### 5b. Offline (unggah bundel bertanda tangan)

1. Di License Server, buka **Pengaturan**, lalu **Rilis**. Pilih target (`windows-x64`, `linux-amd64`, `linux-arm64`, `docker-amd64`, atau `docker-arm64`), lalu unduh **Bundle offline** (maksimal 1 GiB).
2. Di dashboard MDM → bagian **Unggah bundle pembaruan offline**, pilih berkas tersebut lalu klik **Unggah & Terapkan**.

### 5c. Jendela pembaruan terjadwal

Anda dapat mencentang **Aktifkan pembaruan otomatis saat maintenance window**, mengisi jam (HH:MM), memilih kanal, lalu menyimpan. Server memeriksa tiap 30 detik dan menerapkan rilis terbaru yang layak sekali per hari.

## 6. Verifikasi keberhasilan

```bash
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version
```

- Pastikan `/v1/version` mengembalikan `0.5.0`.
- Periksa layanan: `Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater` (Windows) atau `systemctl status cendoryx cendoryx-updater` (Linux).
- Di dashboard, riwayat pembaruan menampilkan versi lama ke `0.5.0` dengan status `succeeded`. Satu percobaan pembaruan tampil satu baris.
- Buka **Pengaturan**, **Lisensi**, klik **Periksa sekarang**, dan pastikan jatah dan masa berlaku sama seperti sebelumnya (bila status **Kedaluwarsa** disertai pemberitahuan konversi, hanya dari 0.2.9, perpanjang paket **Utama** di License Server lalu periksa lagi).
- Pastikan peta Indonesia selesai diverifikasi di latar belakang (ruang kosong minimal **2,4 GB** di drive data) dan minimal satu perangkat mengirim *heartbeat*.

## 7. Bila pembaruan gagal

- **Gagal saat verifikasi awal:** tidak ada berkas yang diubah; riwayat mencatat `failed` beserta alasannya.
- **Gagal setelah penggantian berkas (`/readyz` tidak sehat dalam 45 detik):** Windows mengembalikan versi lama (`rolled_back`), atau menandai `failed` bila perlu pemulihan manual. Linux/Docker mengembalikan biner/image lama dan memulihkan database dari dump bila migrasi sudah berjalan.
- **Gagal memulihkan database:** muncul pesan `also DB restore failed`; lakukan pemulihan manual dari cadangan pra-update.

### Windows (asal 0.4.0): pesan gagal yang membingungkan

Saat memperbarui 0.4.0 ke 0.5.0, pembaruan yang gagal bisa menampilkan 'Cadangan sebelum pembaruan gagal, sehingga tidak ada yang diganti' padahal cadangannya berhasil dan yang gagal adalah langkah sesudahnya; sebab aslinya ada pada 'Pesan pemasang' di dashboard atau baris `FAILED` di `C:\ProgramData\Cendoryx\logs\setup.log`. Cadangan memang ada bila folder `C:\ProgramData\Cendoryx\backups` berisi `cendoryx-pre-upgrade-<yyyyMMddTHHmmssZ>.zip` bertanggal saat pembaruan itu (jam UTC) dan `setup.log` mencatat `backup written:` dengan nama berkas tersebut; bila keduanya tidak ada, anggap tidak ada cadangan baru dan periksa sebabnya sebelum mencoba lagi.

### Linux native: backup berhenti bekerja sesudah pembaruan gagal atau sesudah Rollback ke 0.4.0

Bila pembaruan 0.4.0 ke 0.5.0 lewat dashboard **gagal**, atau tepat sesudah menekan tombol **Rollback** kembali ke 0.4.0, backup di 0.4.0 berhenti bekerja (`permission denied` karena `updater-backups` milik `root`). **Langkah wajib:** jalankan `sudo chown -R cendoryx:cendoryx /var/lib/cendoryx`, lalu tekan **Backup sekarang** dan pastikan berstatus **Berhasil**. Sesudah pembaruan ke 0.5.0 **berhasil**, 0.5.0 memulihkan izinnya sendiri (sudah terbukti pada paket 0.5.0 di Ubuntu 24.04). Server 0.4.0 yang pernah memakai pembaruan lewat dashboard sebaiknya diperiksa backup terakhirnya.

### Sesudah kembali ke 0.4.0: halaman 0.4.0 masih menulis "Perlu pemulihan manual"

Bila pembaruan gagal lalu pulih otomatis ke 0.4.0, halaman riwayat **0.4.0** masih bisa menulis **"Perlu pemulihan manual"** walaupun data sudah pulih otomatis. **Jangan memulihkan cadangan sebelum memeriksa data Anda terlebih dahulu.**

### MDM 0.3.0 di Windows: update tertulis "sedang berjalan" terus

MDM 0.3.0 kadang tidak tahu bahwa update-nya sudah gagal. Riwayat tetap **sedang berjalan**, atau layar menulis **Perlu pemeriksaan manual**. Perilaku gagal dari asal 0.3.0 di Windows belum diuji pada paket 0.5.0 (pada asal 0.4.0 di VM Windows 11, gagal di migrasi kembali ke 0.4.0 dengan data utuh). Bila sudah lebih dari 15 menit, status belum berubah, dan versinya masih 0.3.0:

1. Di server, buka PowerShell sebagai Administrator.
2. Jalankan:

```powershell
Restart-Service CendoryxUpdater
```

3. Lihat alasan gagalnya di `C:\ProgramData\Cendoryx\logs\setup.log` (baris `ERROR` atau `FAILED` paling bawah), lalu perbaiki.
4. Unggah lagi bundel lewat dashboard; bila tetap gagal, jalankan MSI 0.5.0 **langsung di server**, lihat [60-Update-Windows-MSI.md](60-Update-Windows-MSI.md) langkah 5b.

## 8. Rollback manual

Tombol **Rollback ke v\<versi\>** muncul bila pembaruan terakhir sukses dan versi aktif sama dengan versi tersebut. **Di Windows, tombol Rollback tidak muncul bila versi lama dulu dipasang lewat MSI**, karena berkas MSI lama tidak tersimpan di folder updater; gunakan cara mundur manual di [60-Update-Windows-MSI.md](60-Update-Windows-MSI.md) bagian 7. **Di Linux native, tepat sesudah Rollback ke 0.4.0**, jalankan langkah wajib `sudo chown -R cendoryx:cendoryx /var/lib/cendoryx`, lalu tekan **Backup sekarang** dan pastikan berstatus **Berhasil** (tanpa itu backup di 0.4.0 gagal `permission denied`). Tombol ini mengembalikan program, tetapi tidak membatalkan perubahan database (sejak 0.4.0: MDM `0070`, `0071`, `0072` dan License Server `0016`; dari 0.3.0 ditambah MDM `0069`; dari 0.2.9 juga `0015`, `0067`, `0068`). **Pastikan versi asal Anda dulu** (`0.4.0`, `0.3.0`, atau `0.2.9`). Untuk MDM di Linux, kembali ke `0.4.0` bisa mengikuti [61-Update-Linux.md](61-Update-Linux.md), sedangkan ke `0.3.0` atau `0.2.9` jangan memakai installer lama (hubungi vendor). Untuk yang lain, cara yang bersih: pasang program versi asal **dulu** (License Server Windows harus di-*uninstall* dulu, tanpa `PURGE=1`), baru pulihkan cadangan yang dibuat **sebelum** pembaruan. Data yang masuk sesudah cadangan itu akan hilang. Status uji tombol Rollback: **Linux** diuji pada paket 0.5.0 dalam container Ubuntu 24.04 offline (backup sesudah Rollback butuh `chown` di atas); **Windows** lulus pada **VM Windows 11 (bukan Windows Server)** sesudah MSI 0.4.0 ada di `updater-cache`. Windows Server belum diuji. Lihat `../00-Panduan/91-Rollback-dan-Pemulihan.md`, [60-Update-Windows-MSI.md](60-Update-Windows-MSI.md), dan [Migrasi-Lisensi-0.5.0.md](Migrasi-Lisensi-0.5.0.md).
