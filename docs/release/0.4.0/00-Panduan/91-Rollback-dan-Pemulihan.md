# Rollback dan pemulihan sistem

Panduan ini membantu administrator IT mengembalikan server Cendoryx ke versi sebelumnya atau memulihkan data dari berkas cadangan (*backup*). Anda perlu memilih salah satu jalur yang tepat: *rollback* program (mengganti berkas aplikasi ke versi lama) atau *restore* penuh (mengembalikan isi database, data, dan konfigurasi dari cadangan). Siapkan berkas cadangan sebelum pembaruan beserta frasa sandinya (*passphrase*) bila cadangan disegel, serta akses administrator ke server.

| Aspek | Rollback biner (program) | Restore database dan data |
|---|---|---|
| Yang dikembalikan | Program aplikasi versi lama | Isi database, folder data, dan konfigurasi |
| Waktu proses | Lebih cepat | Lebih lama |
| Menangani migrasi database | **Tidak** (*expand-only*, tabel baru tetap ada) | Ya (kembali ke kondisi saat cadangan dibuat) |
| Kapan dipakai | Versi baru gagal menyala setelah berkas diganti | Pembaruan gagal sebagian, data rusak, atau pindah ke server baru |

Perubahan skema database pada Cendoryx bersifat *expand-only* (hanya menambah tabel atau kolom baru) dan tidak dibatalkan otomatis saat program diturunkan. Bila skema database sudah berubah, pemulihan penuh mengharuskan Anda melakukan *restore* dari cadangan sebelum pembaruan.

## Cara membuka terminal

- **Di Windows:** klik tombol Start, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator**.
- **Di Linux:** masuk ke server lewat SSH (misalnya `ssh user@alamat-server`; ganti `user` dan `alamat-server` dengan akun serta IP server Anda).
- **Di Docker:** masuk lewat SSH, lalu pindah ke folder tempat berkas `.env` dan `compose.prod.yml` disimpan sebelum menjalankan perintah `docker` atau `bash`.

## 1. Rollback otomatis bawaan installer

Installer mencoba memulihkan sistem sendiri bila pembaruan gagal:
- **Windows MSI:** MSI mengembalikan berkas lama dan menjalankan `setup.ps1 -Mode start`; pembaru web mencatat status `rolled_back`.
- **Linux:** perintah `install.sh upgrade` mengembalikan berkas `*.old` jika pemeriksaan `/readyz` (alamat pengecekan kesiapan server) gagal selama 60 detik.
- **Docker:** `docker-update.sh` mengembalikan image, database, dan volume dari *snapshot* (salinan sementara sebelum pembaruan).
- **License Server (Windows, Linux, Docker):** memakai *snapshot* sebelum pembaruan dan *rollback* otomatis.

Meskipun *rollback* otomatis berhasil, tetap periksa `/readyz`, versi aplikasi, login dashboard, dan koneksi satu perangkat uji.

## 2. Rollback manual

Gunakan langkah ini hanya jika *rollback* otomatis gagal atau Anda sengaja ingin mengembalikan program ke versi sebelumnya.

### Windows

Buka PowerShell sebagai Administrator, ganti `<versi-sebelumnya>` dengan angka versi lama (misalnya `0.2.9`), lalu jalankan:

```powershell
$p = Start-Process msiexec -ArgumentList "/i `"$env:ProgramData\Cendoryx\data\updater-cache\cendoryx-server-<versi-sebelumnya>-x64.msi`" /qn /l*v `"rollback.log`"" -Wait -PassThru
$p.ExitCode
```

Arti kode keluar: **`0`** berhasil, **`3010`** berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut**.

Sebagai alternatif tanpa perintah, Anda dapat mengklik tombol **Rollback ke v\<versi\>** di dashboard MDM jika tombol tersebut tersedia.

### Linux

Masuk ke server lewat SSH, lalu jalankan perintah berikut satu per satu untuk menghentikan layanan, mengembalikan berkas biner cadangan (`.old`), menyalakan kembali layanan, dan memeriksa kesiapannya:

```bash
sudo systemctl stop cendoryx
sudo cp -a /opt/cendoryx/bin/cendoryx.old /opt/cendoryx/bin/cendoryx
sudo cp -a /opt/cendoryx/bin/cendoryx-admin.old /opt/cendoryx/bin/cendoryx-admin
sudo systemctl start cendoryx
curl -fsS http://127.0.0.1:8080/readyz
```

Jika perintah terakhir berhasil, tidak muncul pesan kesalahan (atau muncul jawaban siap dari server). Jika muncul galat koneksi, periksa status layanan dengan `systemctl status cendoryx`.

### Docker

Masuk ke folder Docker (berisi `compose.prod.yml` dan `.env`). Catat dulu *digest* (kode pengenal unik) image lama sebelum pembaruan, lalu jalankan skrip dengan mengganti `<digest-lama>` sesuai catatan Anda:

```bash
# catat masing-masing digest image lama, lalu jalankan skrip dengan digest yang sesuai
docker inspect --format '{{.Config.Image}}' $(docker compose --env-file .env -f compose.prod.yml ps -q api)
docker inspect --format '{{.Config.Image}}' $(docker compose --env-file .env -f compose.prod.yml ps -q web)
bash docker-update.sh --api-image <digest-api-lama> --web-image <digest-web-lama> --migrate-image <digest-migrate-lama> --env-file .env --skip-pull
```

*(Opsi `--skip-pull` dipakai bila image lama berasal dari `docker load`; hapus opsi ini bila menarik dari *registry*.)*

Jika Anda tidak mengetahui *digest* image lama, jangan menebak nilainya; gunakan jalur *restore* penuh pada bagian 3.

## 3. Restore backup penuh (server MDM)

Peringatan: proses *restore* akan menimpa data dan database saat ini dengan isi berkas cadangan. Perubahan yang masuk setelah waktu cadangan tersebut akan hilang. Pastikan berkas cadangan pra-update tersedia dan Anda mengetahui frasa sandinya bila cadangan terenkripsi.

### Windows

Di PowerShell sebagai Administrator, ganti `<ts-pra-030>` dengan nama persis berkas cadangan yang dibuat **sebelum** pembaruan (catat namanya sebelum memasang ulang versi lama, jangan memilih yang "terbaru"). Saat diminta `Passphrase backup`, ketik frasa sandinya (karakter tidak akan tampil di layar, itu normal):

```powershell
$sec = Read-Host -Prompt "Passphrase backup" -AsSecureString
$env:CENDORYX_BACKUP_PASSPHRASE = [Net.NetworkCredential]::new('', $sec).Password
try {
  powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode restore -Backup "C:\ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-<ts-pra-030>.zip"
} finally { Remove-Item Env:CENDORYX_BACKUP_PASSPHRASE -ErrorAction SilentlyContinue }
```

### Linux

Di terminal SSH pada folder tempat `install.sh` berada, ganti `<ts-pra-030>` dengan nama persis berkas cadangan **sebelum** pembaruan (jangan memilih yang "terbaru"). Jika `cendoryx.conf` disegel dengan frasa sandi, tambahkan `--passphrase-file /root/backup-passphrase.txt`:

```bash
sudo bash install.sh restore /var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts-pra-030>.tar.gz
# bila cendoryx.conf disegel: --passphrase-file /root/backup-passphrase.txt
```

### Docker

Di folder Docker Anda, ganti `<ts-pra-030>` dan sesuaikan lokasi `/root/cdx-passphrase` dengan berkas frasa sandi Anda (pakai `sudo` karena skrip membaca berkas di `/root`):

```bash
sudo bash restore.sh backups/cendoryx-docker-<ts-pra-030>.tar.gz --passphrase-file /root/cdx-passphrase \
  && sudo chown "$USER" .env
```

*(Perintah `sudo chown "$USER" .env` mengembalikan kepemilikan agar `docker compose` tanpa `sudo` tetap dapat membaca `.env`; izin tetap `0600`.)*

Setelah *restore* selesai:
1. Pasang ulang paket peta Indonesia karena peta tidak ikut tersimpan di dalam cadangan.
2. Periksa `/readyz` dan versi aplikasi.
3. Masuk ke dashboard, lalu periksa bagian **Lisensi** di menu **Pengaturan**, status 2FA, dan koneksi satu perangkat uji.

## 4. Restore License Server

Ganti `<snapshot>` atau `<ts>` sesuai nama berkas cadangan License Server Anda.

Di Windows (PowerShell sebagai Administrator):

```powershell
# Windows
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode restore -Backup "C:\ProgramData\CendoryxLicenseServer\snapshots\<snapshot>.local.zip" -UseLocalConf
```

Di Linux atau Docker (terminal SSH):

```bash
# Linux
sudo bash install-license-server.sh restore /var/lib/cendoryx-license-server/snapshots/<snapshot-pra-030>.local.tar.gz --use-local-conf
# Docker (pakai sudo karena membaca berkas di /root; chown menjaga akses tanpa sudo dengan izin tetap 0600)
sudo bash restore-license-server.sh backups/cendoryx-license-docker-<ts-pra-030>.tar.gz --passphrase-file /root/cdx-passphrase \
  && sudo chown "$USER" .env.license-server
```

Jika kunci otoritas ikut perlu dipulihkan, siapkan Paket Pemulihan Terenkripsi (*recovery pack*) beserta frasa sandinya yang dipegang oleh operator berwenang.

## 5. Memindahkan ke server baru dari backup

1. Pasang Cendoryx versi yang sama atau lebih baru pada server baru (jangan pasang versi lebih lama dari cadangan).
2. Lakukan *restore* arsip cadangan mengikuti bagian 3 atau 4.
3. Pasang ulang paket peta Indonesia dari media rilis.
4. Minta tim jaringan mengarahkan *reverse proxy* dan DNS ke alamat IP server baru.
5. Daftarkan ulang agen perangkat bila kredensial perangkat pernah dicabut.

## 6. Jika pemulihan gagal

| Gejala | Tindakan |
|---|---|
| Muncul `postgres did not become healthy` saat restore Docker | Tambahkan opsi `--use-local-env` atau (khusus **MDM**) periksa/reset volume database sesuai petunjuk operator. **Jangan pernah mereset volume database pada License Server produksi** karena kunci otoritas `k1` akan hilang. |
| Frasa sandi ditolak | Periksa kembali frasa sandi asli. Tanpa frasa sandi yang benar, arsip terenkripsi tidak dapat dibuka. |
| Versi program lebih lama daripada skema database | Pulihkan juga database dari arsip cadangan yang sama, jangan hanya mengganti biner. |
| Kunci otoritas berbeda setelah restore | Pulihkan Paket Pemulihan License Server yang benar melalui **Opsi B: Pulihkan dari Paket Pemulihan Lama (DR)** saat wizard awal sebelum setup selesai. Jangan hapus bersih (*wipe* atau *purge*) License Server produksi. |

## 7. Batas rollback dari 0.3.0 ke 0.2.9 (lisensi bertumpuk)

Perubahan migrasi 0.3.0 (migrasi License Server `0015` serta migrasi MDM `0067` dan `0068`) hanya menambah tabel dan kolom, dan perintah `restore` selalu menjalankan ulang migrasi milik program yang sedang terpasang. Karena itu, **jangan** langsung menjalankan `restore` saat program masih 0.3.0. **Catat nama persis berkas cadangan yang dibuat sebelum naik ke 0.3.0 terlebih dahulu** (memasang ulang 0.2.9 dapat membuat *snapshot* baru yang berisi data 0.3.0 — jangan memilih berkas "terbaru"). Jika Anda perlu kembali ke kondisi 0.2.9 secara bersih, **pasang ulang program 0.2.9 terlebih dahulu tanpa `PURGE`/`--purge` (atau aktifkan kembali *image* Docker 0.2.9 tanpa `down -v`), baru lakukan *restore* memakai cadangan pra-update tersebut (bagian 3 dan 4) pada keduanya**, yakni MDM dan License Server:
- **License Server Windows:** *uninstall* 0.3.0 dulu tanpa `PURGE=1` (MSI License Server menolak *downgrade* langsung), pasang MSI 0.2.9 tanpa `PURGE=1`, lalu jalankan `restore`.
- **MDM Windows:** boleh langsung pasang MSI 0.2.9 tanpa `PURGE=1`, lalu jalankan `restore`.
- **Linux & Docker:** pasang ulang paket atau aktifkan *digest* image 0.2.9 terlebih dahulu tanpa menghapus data/volume, lalu jalankan `restore`.

Konversi lisensi v2 ke v3 terjadi di kedua sisi sekaligus: License Server mencatat set v3 dan MDM memasangnya. Memulihkan cadangan MDM saja tidak mengembalikan catatan di License Server, begitu pula sebaliknya. Sisa masa tenggang v2 yang sudah hangus tidak akan kembali hanya karena *rollback*; bila lisensi sudah melewati `expires_at`, perpanjang lisensi di License Server.

Jika biner MDM 0.2.9 dijalankan di atas data instalasi yang sudah v3, MDM lama tidak dapat memverifikasi set v3. Bila ada lebih dari satu paket aktif, License Server tidak mengirim lisensi dan menandai `legacy_mdm_on_v3`, sehingga MDM lama berubah menjadi `invalid` (hanya-baca). Jalur mundur sementara bila terpaksa memakai MDM lama: **void** semua paket selain `base` di License Server. Pada pemeriksaan lisensi (*check-in*) berikutnya, MDM lama akan menerima format v2 dari paket `base` dan kembali `valid`, tetapi semua paket tambahan hilang.

MDM 0.3.0 yang sudah memasang set v3 menolak menerima format v2, jadi jangan mencoba menurunkan lisensinya di MDM 0.3.0. Jalur *restore* cadangan MDM ditambah biner 0.2.9 setelah License Server 0.3.0 sempat memegang set v3, serta *rollback* melalui installer MSI, Docker, dan Linux di mesin nyata, belum diuji langsung.
