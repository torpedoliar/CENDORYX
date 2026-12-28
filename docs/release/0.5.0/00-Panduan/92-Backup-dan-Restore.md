# Backup dari layar dan memulihkannya

Panduan ini untuk admin yang ingin membuat cadangan (*backup*) MDM atau License Server lewat tombol di dashboard, lalu memulihkannya (*restore*) bila server rusak atau diganti. Siapkan akses ke dashboard sebagai admin instansi (MDM) atau Pemilik (License Server), akses terminal ke server, dan tempat penyimpanan di luar server.

Cara membuka terminal: di Linux dan Docker, masuk ke server lewat SSH (misalnya `ssh user@alamat-server`). Di Windows, klik tombol Start, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator**.

## 1. Membuat backup MDM

1. Di dashboard MDM, buka **Pengaturan**, **Server**, lalu pilih **Backup**.
2. Isi **Kata sandi backup** dan tekan **Simpan**. Pakai minimal 12 karakter, lalu catat di tempat terpisah dari arsip. Tanpa kata sandi ini, backup di Docker tidak memuat kunci utama (*master key*, kunci yang membuka data rahasia server) dan tidak bisa dipakai di server baru.
3. Tekan **Backup sekarang**. Di **Riwayat backup terbaru**, statusnya harus **Berhasil**. Catat nama arsipnya.
4. Salin arsip ke luar server. Di server Docker, dari folder berisi `.env` dan `compose.prod.yml` (ganti `<nama-arsip>`; layar Backup juga menampilkan perintah ini lengkap dengan nama berkasnya):

```bash
docker compose --env-file .env -f compose.prod.yml cp "api:/var/lib/cendoryx/data/backups/<nama-arsip>" .
```

| Ikut di arsip | Tidak ikut |
|---|---|
| Database (perangkat, pengguna, pengaturan, lisensi) | Paket peta Indonesia |
| Folder data: sertifikat dan APK agen | Berkas unduhan pembaruan dan backup lama |
| Katalog APK organisasi | Kata sandi database dan alamat image (server Docker) |
| Pengaturan server dan kunci utama | |

Di Docker, baris terakhir di kolom kiri hanya berlaku bila kata sandi backup diisi. Di Linux dan Windows, tanpa kata sandi, kunci utama tersimpan tanpa dikunci. Bila layar menulis bahwa kunci utama tidak ikut, ikuti pesannya lalu buat backup baru.

Simpan arsip seperti menyimpan rahasia. Kata sandi backup mengunci pengaturan server dan kunci utama, bukan seluruh isi database.

## 2. Memulihkan backup layar ke server Docker baru

Berlaku untuk arsip `.tar.gz` yang dibuat dari layar MDM 0.5.0 (atau 0.4.0) di Docker atau Linux. Arsip `.zip` dari server Windows tidak bisa dipulihkan ke Docker.

Pemulihan mengganti data server tujuan dengan isi arsip. Perubahan sesudah arsip dibuat akan hilang.

1. Pasang server MDM 0.5.0 baru mengikuti `../10-Instalasi-MDM/Docker/30-Instalasi-MDM-Docker.md` sampai layanan menyala. Wizard setup tidak perlu diisi.
2. Salin arsip ke folder berisi `compose.prod.yml` di server baru.
3. Jalankan, lalu ketik kata sandi backup saat diminta `Passphrase` (huruf tidak tampil di layar):

```bash
sudo bash restore.sh "<nama-arsip>" \
  && sudo chown "$USER" .env
```

Berhasil bila baris terakhir skrip menulis `Restore completed and verified`. Skrip menyalin pengaturan dan kunci utama dari arsip ke `.env` server baru; kata sandi database dan baris image milik server baru tetap.

4. Buka `.env` (`nano .env`) dan periksa `CENDORYX_TRUSTED_PROXIES` (alamat *reverse proxy* yang dipercaya) serta `CENDORYX_ALLOWED_ORIGINS`. Bila arsip berasal dari server Linux, alamat proxy yang terlihat oleh Docker biasanya berbeda; minta alamatnya kepada tim jaringan. Setelah mengubahnya, jalankan:

```bash
docker compose --env-file .env -f compose.prod.yml up -d api
```

5. Pasang paket peta lagi (`../30-Peta-Indonesia/52-Peta-Docker.md`).
6. Arahkan DNS atau *reverse proxy* ke server baru, masuk ke dashboard, lalu pastikan daftar perangkat, lisensi, dan katalog APK sama seperti sebelumnya.

## 3. Memulihkan arsip `backup.sh` atau arsip lama 0.3.0

Dua jenis arsip ini dipulihkan dengan `.env` **asli** dari server lama:

- arsip buatan skrip `backup.sh`;
- arsip yang dibuat dari layar MDM 0.3.0 (tidak memuat kunci utama).

Tanpa `.env` asli, jangan lanjutkan; hubungi vendor.

1. Di server baru, muat image 0.5.0 (bagian 2 panduan instalasi Docker).
2. Salin `.env` server lama ke folder berisi `compose.prod.yml`. Ganti tiga baris `CENDORYX_API_IMAGE`, `CENDORYX_WEB_IMAGE`, dan `CENDORYX_MIGRATE_IMAGE` dengan nilai 0.5.0, lalu jalankan `chmod 600 .env`.
3. Nyalakan stack (bagian 4 panduan instalasi Docker). Database baru dibuat memakai kata sandi dari `.env` itu.
4. Jalankan:

```bash
sudo bash restore.sh "<nama-arsip>" --use-local-env
```

5. Arsip layar 0.3.0 dari Docker tidak memuat katalog APK. Unggah ulang APK agen di **Pengaturan**, **Server**, **APK Agent**, dan aplikasi lain di **Grup & Aplikasi**, **Katalog aplikasi**.
6. Periksa `CENDORYX_TRUSTED_PROXIES`, lalu pasang paket peta seperti bagian 2.

## 4. Memulihkan di server Linux atau Windows

Salin arsip ke server, lalu ikuti `91-Rollback-dan-Pemulihan.md` bagian 3 dengan jalur lengkap arsip Anda. Arsip yang dibuat dari layar di server itu sendiri ada di `C:\ProgramData\Cendoryx\data\backups\` (Windows) atau `/var/lib/cendoryx/backups/` (Linux), kecuali folder backup diubah di layar; layar Backup menampilkan perintah restore lengkap dengan jalurnya. Di Linux, jalankan `install.sh` dari paket 0.5.0 (bila sedang mundur ke `0.4.0`, pasang program `0.4.0` dulu mengikuti `91-Rollback-dan-Pemulihan.md` bagian 7); installer menanyakan kata sandi backup bila arsipnya terkunci. Paket peta perlu dipasang lagi di server baru.

Di Windows, perintah dari layar selalu memuat bagian `-Passphrase <kata sandi backup>`. Ganti `<kata sandi backup>` dengan sandi yang Anda setel di layar. Bila Anda tidak menyetelnya, hapus seluruh bagian itu, karena PowerShell menolak tanda `<`.

## 5. Backup License Server di Docker

1. Di License Server, buka **Pengaturan**, **Backup**.
2. Pada **Jadwal Backup Otomatis**, isi **Frasa Sandi Enkripsi Bootstrap Backup (wajib min 12 karakter)**, lalu tekan **Simpan Pengaturan**.
3. Tekan **Backup Sekarang**. Statusnya harus berhasil; catat nama berkas `.zip`.
4. Di server, dari folder berisi `.env.license-server`, salin berkas itu keluar:

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml cp "central:/var/lib/cendoryx-license-server/backups/<nama-arsip>.zip" .
```

Arsip `.zip` ini hanya berisi database dan **tidak dikunci** frasa sandi, jadi simpan di tempat yang hanya bisa dibuka operator. `.env.license-server`, berkas rilis, dan Paket Pemulihan tidak ikut.

Untuk memulihkannya di **host yang sama**, pasang alat `unzip` bila belum ada (`sudo apt-get install unzip`), lalu jalankan:

```bash
sudo bash restore-license-server.sh "<nama-arsip>.zip" --use-local-env
```

Berhasil bila muncul `License Server restore completed and verified`.

**Memindahkan License Server Docker ke server baru:** pakai arsip dari `backup-license-server.sh`, yang juga memuat pengaturan terkunci dan data. Di server baru, muat image dan salin folder skrip. **Jangan** buat `.env.license-server` dan **jangan** jalankan `docker compose up` (volume harus tetap kosong). Lalu jalankan:

```bash
sudo bash restore-license-server.sh <arsip>.tar.gz --passphrase-file /root/cdx-passphrase --image <cendoryx-license-server@sha256:...>
```

*(Untuk operator non-root yang memakai `docker compose` sesudahnya, jalankan `sudo chown "$USER" .env.license-server`; izin berkas tetap ketat `0600`.)*

## 6. Memulihkan backup layar License Server di Windows

Berlaku untuk arsip `.zip` yang dibuat dari layar License Server di Windows, dipulihkan di server yang sama. Layar License Server tidak menampilkan perintahnya, jadi pakai langkah di bawah.

Pemulihan mengganti data License Server dengan isi arsip. Perubahan sesudah arsip dibuat akan hilang.

1. Siapkan arsipnya. Arsip dibuat lewat **Pengaturan**, **Backup**, **Backup Sekarang**, dan tersimpan di `C:\ProgramData\CendoryxLicenseServer\data\backups\` dengan nama `cendoryx-license-manual-<waktu>.zip`.
2. Saat akan memulihkan, buka PowerShell sebagai Administrator.
3. Ganti `<waktu>` dengan nama arsip Anda, lalu jalankan blok di bawah. Saat diminta, ketik frasa sandi backup yang diisi di layar (huruf tidak tampil).

```powershell
& {
  $arsip = "C:\ProgramData\CendoryxLicenseServer\data\backups\cendoryx-license-manual-<waktu>.zip"
  if (-not (Test-Path -LiteralPath $arsip)) { throw "Arsip tidak ditemukan: $arsip" }
  $sec = Read-Host -Prompt "Frasa sandi backup" -AsSecureString
  $env:CENDORYX_BACKUP_PASSPHRASE = [Net.NetworkCredential]::new('', $sec).Password
  try {
    powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode restore -Backup $arsip
  } finally { Remove-Item Env:CENDORYX_BACKUP_PASSPHRASE -ErrorAction SilentlyContinue }
}
```

Berhasil bila muncul `restore complete`. Sesudahnya masuk ke License Server dan pastikan daftar pelanggan sama seperti saat arsip dibuat.

## 7. Bila gagal

| Pesan | Tindakan |
|---|---|
| `this backup has no MASTER_KEY` | Arsip dibuat tanpa kata sandi backup atau oleh versi lama. Ikuti bagian 3. |
| `TCP authentication failed for role 'cendoryx_migrator'` | Kata sandi database di `.env` tidak cocok dengan volume server tujuan. Di server baru yang belum berisi data, ulangi dari server bersih atau hubungi vendor. Jangan menghapus volume server produksi. |
| `not enough free space on the volume` | Kosongkan ruang disk, lalu ulangi. Data lama belum disentuh. |
| `a dashboard .zip backup carries no env file` | Tambahkan `--use-local-env`. |
| `Backup gagal: alat pg_dump tidak ada di server ini.` | License Server masih memakai image lama. Perbarui ke 0.5.0. |

Status uji: **Docker** (Ubuntu 24.04, Docker 29.1.3) dan **Linux** (Ubuntu 22.04, Ubuntu 24.04, Debian 12) **diuji pada paket 0.5.0** dalam container offline (bukan server fisik), termasuk restore backup dari pembaruan 0.5.0 ke server baru. **Windows (VM Windows 11, bukan Windows Server):** backup dan restore MDM (backup layar) serta License Server (`-Mode backup -PassphraseFile`) di 0.5.0 lulus; **Windows Server** `MENUNGGU-UJI-050`. Di Linux native, bila pembaruan 0.4.0 ke 0.5.0 lewat dashboard **gagal** atau tepat sesudah menekan **Rollback** ke 0.4.0, backup di 0.4.0 berhenti bekerja (`permission denied` karena `updater-backups` milik `root`); jalankan langkah wajib `sudo chown -R cendoryx:cendoryx /var/lib/cendoryx` lalu tekan **Backup sekarang** sampai berstatus **Berhasil**. Sesudah pembaruan ke 0.5.0 berhasil, 0.5.0 memulihkan izinnya sendiri (sudah terbukti pada paket 0.5.0 di Ubuntu 24.04). Uji pemulihan Anda di server cadangan sebelum benar-benar membutuhkannya.
