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

**Sebelum mundur:** bila ada HP di bagian **Sedang dilepas**, selesaikan dulu (nyalakan dan sambungkan HP sampai bagian itu kosong). Server lama menolak HP tersebut, sehingga pembatasannya tidak tercabut.

Langkah **Sedang dilepas** ini belum diuji.

Gunakan langkah ini hanya jika *rollback* otomatis gagal atau Anda sengaja ingin mengembalikan program ke versi sebelumnya.

### Windows

Buka PowerShell sebagai Administrator, ganti `<versi-sebelumnya>` dengan angka versi lama (misalnya `0.3.0`), lalu jalankan. Perintah ini untuk server MDM; License Server menolak pemasangan versi lama di atas versi baru, jadi ikuti bagian 7:

```powershell
& {
  $msi = "$env:ProgramData\Cendoryx\data\updater-cache\cendoryx-server-<versi-sebelumnya>-x64.msi"
  if (-not (Test-Path -LiteralPath $msi)) { throw "Berkas tidak ditemukan: $msi" }
  $p = Start-Process msiexec -ArgumentList "/i `"$msi`" /qn /l*v `"rollback.log`"" -Wait -PassThru
  $p.ExitCode
}
```

Arti kode keluar: **`0`** berhasil, **`3010`** berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut**.

Sebagai alternatif tanpa perintah, Anda dapat mengklik tombol **Pasang lagi v\<versi\>** di bagian **Riwayat pembaruan** pada dashboard MDM jika tombol tersebut tersedia. Mulai 0.6.0 di Windows, installer baru menyalin paket MSI versi lama dari cache Windows Installer ke `updater-cache\` saat naik versi (selama cache masih ada dan folder aman). Bila tidak tersedia, gunakan cara mundur manual di `../40-Update/60-Update-Windows-MSI.md` bagian 7. **Di Linux native, tepat sesudah kembali ke 0.4.0**, periksa backup dashboard; bila gagal `permission denied`, jalankan `sudo chown -R cendoryx:cendoryx /var/lib/cendoryx`, lalu tekan **Backup sekarang**.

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

Bila Anda sedang mundur versi, pasang program lama **dulu** (bagian 7), baru jalankan *restore*.

Untuk backup yang dibuat dari tombol di dashboard, atau pindah ke server Docker baru, ikuti `92-Backup-dan-Restore.md`. Di Windows, arsip dari tombol dashboard tersimpan di `C:\ProgramData\Cendoryx\data\backups\`; folder `C:\ProgramData\Cendoryx\backups\` pada contoh di bawah hanya berisi cadangan pra-update dan hasil `-Mode backup`.

Peringatan: proses *restore* akan menimpa data dan database saat ini dengan isi berkas cadangan. Perubahan yang masuk setelah waktu cadangan tersebut akan hilang. Pastikan berkas cadangan pra-update tersedia dan Anda mengetahui frasa sandinya bila cadangan terenkripsi.

### Windows

Di PowerShell sebagai Administrator, ganti `<ts-pra-060>` dengan nama persis berkas cadangan yang dibuat **sebelum** pembaruan (catat namanya sebelum memasang ulang versi lama, jangan memilih yang "terbaru"). Saat diminta `Passphrase backup`, ketik frasa sandinya (karakter tidak akan tampil di layar, itu normal):

```powershell
$sec = Read-Host -Prompt "Passphrase backup" -AsSecureString
$env:CENDORYX_BACKUP_PASSPHRASE = [Net.NetworkCredential]::new('', $sec).Password
try {
  powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode restore -Backup "C:\ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-<ts-pra-060>.zip"
} finally { Remove-Item Env:CENDORYX_BACKUP_PASSPHRASE -ErrorAction SilentlyContinue }
```

### Linux

Di terminal SSH pada folder tempat `install.sh` berada, ganti `<ts-pra-060>` dengan nama persis berkas cadangan **sebelum** pembaruan (jangan memilih yang "terbaru"). Jika `cendoryx.conf` disegel dengan frasa sandi, tambahkan `--passphrase-file /root/backup-passphrase.txt`:

```bash
sudo bash install.sh restore /var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts-pra-060>.tar.gz
# bila cendoryx.conf disegel: --passphrase-file /root/backup-passphrase.txt
```

### Docker

Di folder Docker Anda, ganti `<ts-pra-060>` dan sesuaikan lokasi `/root/cdx-passphrase` dengan berkas frasa sandi Anda (pakai `sudo` karena skrip membaca berkas di `/root`):

```bash
sudo bash restore.sh backups/cendoryx-docker-<ts-pra-060>.tar.gz --passphrase-file /root/cdx-passphrase \
  && sudo chown "$USER" .env
```

*(Perintah `sudo chown "$USER" .env` mengembalikan kepemilikan agar `docker compose` tanpa `sudo` tetap dapat membaca `.env`; izin tetap `0600`.)*

Setelah *restore* selesai:
1. Pasang ulang paket peta Indonesia karena peta tidak ikut tersimpan di dalam cadangan.
2. Periksa `/readyz` dan versi aplikasi.
3. Masuk ke dashboard, buka **Pengaturan**, **Lisensi**, lalu periksa juga status 2FA dan koneksi satu perangkat uji.

## 4. Restore License Server

Ganti `<snapshot>` atau `<ts>` sesuai nama berkas cadangan License Server Anda.

Di Windows (PowerShell sebagai Administrator):

```powershell
# Memulihkan snapshot lokal pra-upgrade (.local.zip)
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode restore -Backup "C:\ProgramData\CendoryxLicenseServer\snapshots\<snapshot>.local.zip" -UseLocalConf

# Memulihkan arsip .zip hasil -Mode backup (memakai -PassphraseFile)
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode restore -Backup <zip> -PassphraseFile C:\aman\frasa-ls.txt
```

Di Linux atau Docker (terminal SSH):

```bash
# Linux
sudo bash install-license-server.sh restore /var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-<ts-pra-060>.local.tar.gz --use-local-conf
# Docker di server yang sama (pakai sudo karena membaca berkas di /root; chown menjaga akses tanpa sudo dengan izin tetap 0600)
sudo bash restore-license-server.sh backups/cendoryx-license-docker-<ts-pra-060>.tar.gz --passphrase-file /root/cdx-passphrase \
  && sudo chown "$USER" .env.license-server
```

Untuk **memindahkan License Server Docker ke server baru**: muat image lalu salin folder skrip, **jangan** buat `.env.license-server` dan **jangan** jalankan `docker compose up` (biarkan volume kosong), lalu jalankan:

```bash
sudo bash restore-license-server.sh <arsip>.tar.gz --passphrase-file /root/cdx-passphrase --image <cendoryx-license-server@sha256:...>
```

*(Untuk operator non-root yang memakai `docker compose` sesudahnya, jalankan `sudo chown "$USER" .env.license-server`; izin berkas tetap ketat `0600`.)*

Jika kunci otoritas ikut perlu dipulihkan, siapkan Paket Pemulihan Terenkripsi (*recovery pack*) beserta frasa sandinya yang dipegang oleh operator berwenang.

## 5. Memindahkan ke server baru dari backup

1. Untuk **MDM** atau **License Server Linux/Windows**: pasang Cendoryx versi yang sama atau lebih baru pada server baru (jangan pasang versi lebih lama dari cadangan), lalu lakukan *restore* mengikuti bagian 3 atau 4.
2. Untuk **License Server Docker**: jangan membuat `.env.license-server` dan jangan menjalankan `docker compose up` di server baru. Muat image, salin folder skrip (volume tetap kosong), lalu jalankan perintah `restore-license-server.sh ... --image <cendoryx-license-server@sha256:...>` di bagian 4.
3. Pasang ulang paket peta Indonesia dari media rilis.
4. Minta tim jaringan mengarahkan *reverse proxy* dan DNS ke alamat IP server baru.
5. Daftarkan ulang agen perangkat bila kredensial perangkat pernah dicabut.

## 6. Jika pemulihan gagal

| Gejala | Tindakan |
|---|---|
| Muncul `postgres did not become healthy` saat restore Docker | Tambahkan opsi `--use-local-env` atau (khusus **MDM**) periksa/reset volume database sesuai petunjuk operator. **Jangan pernah mereset volume database pada License Server produksi** karena kunci otoritas `k1` akan hilang. |
| Frasa sandi ditolak | Periksa kembali frasa sandi asli. Tanpa frasa sandi yang benar, arsip terenkripsi tidak dapat dibuka. |
| Versi program lebih lama daripada skema database | Pulihkan juga database dari arsip cadangan yang sama, jangan hanya mengganti biner. |
| Kunci otoritas berbeda setelah restore | Pulihkan Paket Pemulihan License Server yang benar lewat wizard awal (**Sudah punya paket pemulihan lama? Pulihkan di sini**) sebelum setup selesai. Jangan hapus bersih (*wipe* atau *purge*) License Server produksi. |

## 7. Kembali dari 0.6.0 ke 0.5.0, 0.4.0, atau 0.3.0

**Pastikan versi asal Anda terlebih dahulu** (`0.5.0`, `0.4.0`, `0.3.0`, atau `0.2.9`) sebelum memilih installer dan cadangan.

Versi 0.6.0 hanya menambah migrasi MDM `0073` dan License Server `0017` dibanding 0.5.0 (sejak 0.4.0 ikut `0070`–`0072` dan `0016`; sejak 0.3.0 ikut `0069`), dan tidak mengubah format lisensi dibanding 0.5.0, 0.4.0, atau 0.3.0. Urutannya tetap sama: **catat nama persis cadangan yang dibuat sebelum pembaruan**, pasang program versi asal tanpa `PURGE`/`--purge` (atau aktifkan lagi *image* versi asal tanpa `down -v`), baru jalankan `restore`. Data yang masuk sesudah cadangan itu dibuat akan hilang.

- **License Server Windows:** *uninstall* 0.6.0 dulu tanpa `PURGE=1` (MSI License Server menolak *downgrade* langsung), pasang MSI versi asal, lalu `restore`.
- **MDM Windows:** pasang MSI versi asal langsung tanpa `PURGE=1`, lalu `restore`.
- **License Server Linux dan semua Docker:** pasang paket atau *image* versi asal, lalu `restore`.
- **MDM Linux:** kembali ke `0.5.0` atau `0.4.0` bisa memakai `install.sh` dari paket tersebut (ikuti `../40-Update/61-Update-Linux.md`). Jangan diturunkan dengan installer `0.3.0` atau `0.2.9` karena bermasalah; hubungi penyedia layanan.

**Pemulihan bila lompatan 0.5.0/0.4.0 ke 0.6.0 terputus listrik:** ikuti bagian khusus penyedia layanan di `../40-Update/63-Update-dari-Web.md` (bersihkan entri `running` yatim di `updater-history.json` bila muncul `409 update_running`, dan jalankan ulang installer/skrip upgrade bila migrasi belum lengkap atau backup gagal `permission denied for table update_approval`).

Perintah lengkapnya ada di `../40-Update/60-Update-Windows-MSI.md`, `../40-Update/61-Update-Linux.md`, dan `../40-Update/62-Update-Docker.md`. Status uji rollback: **rollback dari 0.6.1 ke 0.6.0 dan 0.6.0 ke 0.5.0 di Linux offline** lulus pada uji mesin pembaru; rollback paket rilis 0.6.0 di Windows, Docker, dan Windows Server **belum diuji** (`MENUNGGU-060`).

## 8. Batas rollback ke 0.2.9 (lisensi bertumpuk)

Bagian ini berlaku bila versi asal Anda 0.2.9. Migrasi yang masuk di 0.3.0 (License Server `0015`, MDM `0067` dan `0068`) hanya menambah tabel dan kolom, dan `restore` selalu menjalankan ulang migrasi milik program yang sedang terpasang. Karena itu **jangan** menjalankan `restore` saat program masih 0.3.0, 0.4.0, atau 0.5.0. Catat nama persis cadangan yang dibuat sebelum naik dari 0.2.9 (memasang ulang program lama dapat membuat *snapshot* baru berisi data versi baru, jadi jangan memilih berkas "terbaru"). Pasang dulu program 0.2.9 tanpa `PURGE`/`--purge`, baru pulihkan **kedua sisi**:

- **License Server Windows:** *uninstall* dulu tanpa `PURGE=1`, pasang MSI 0.2.9, lalu `restore`.
- **MDM Windows:** pasang MSI 0.2.9 langsung tanpa `PURGE=1`, lalu `restore`.
- **License Server Linux dan semua Docker:** pasang paket atau aktifkan *digest* image 0.2.9 tanpa menghapus data atau volume, lalu `restore`. MDM Linux tidak diturunkan dengan installer lama (bagian 7).

Konversi lisensi v2 ke v3 terjadi di kedua sisi sekaligus: License Server mencatat set v3 dan MDM memasangnya. Memulihkan cadangan MDM saja tidak mengembalikan catatan di License Server, begitu pula sebaliknya. Sisa masa tenggang v2 yang sudah hangus tidak akan kembali hanya karena *rollback*; bila lisensi sudah melewati `expires_at`, perpanjang lisensi di License Server.

Jika biner MDM 0.2.9 dijalankan di atas data instalasi yang sudah v3, MDM lama tidak dapat memverifikasi set v3. Bila ada lebih dari satu paket aktif, License Server tidak mengirim lisensi dan menandai `legacy_mdm_on_v3`, sehingga MDM lama berubah menjadi `invalid` (hanya-baca). Jalur mundur sementara bila terpaksa memakai MDM lama: batalkan semua paket selain paket Utama di License Server (tombol **Batalkan lisensi**). Pada pemeriksaan lisensi (*check-in*) berikutnya, MDM lama akan menerima format v2 dari paket `base` dan kembali `valid`, tetapi semua paket tambahan hilang.

MDM 0.3.0, 0.4.0, dan 0.5.0 yang sudah memasang set v3 menolak format v2, jadi jangan mencoba menurunkan lisensinya di sana. Jalur *restore* cadangan MDM ditambah biner 0.2.9 setelah License Server sempat memegang set v3, belum diuji. *Rollback* melalui MSI, Docker, dan Linux baru dicoba di VM dan kontainer, belum di mesin fisik.
