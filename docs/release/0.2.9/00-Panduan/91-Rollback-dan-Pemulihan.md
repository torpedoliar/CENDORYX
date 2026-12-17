# Rollback dan pemulihan

Dua hal berbeda, jangan dicampur:

| | Rollback binary | Restore database/data |
|---|---|---|
| Mengembalikan | program versi lama | isi database, data dir, konfigurasi |
| Cepat | ya | lebih lama |
| Menangani migrasi DB | **tidak** (expand-only) | ya |
| Kapan | versi baru gagal start setelah swap | update gagal sebagian, data rusak, server baru |

Migrasi database bersifat *expand-only* dan tidak dibatalkan otomatis oleh rollback binary. Bila
skema sudah berubah, rollback penuh berarti restore backup pra-update.

## 1. Rollback otomatis (bawaan installer)

- Windows MSI: MSI rollback berkas + `setup.ps1 -Mode start`; updater web mencatat `rolled_back`.
- Linux: `install.sh upgrade` mengembalikan `*.old` bila `/readyz` gagal 60 detik.
- Docker: `docker-update.sh` mengembalikan image, DB, dan volume dari snapshot.
- License Server (Windows/Linux/Docker): snapshot pra-upgrade + rollback otomatis.

Bila otomatis berhasil, tetap periksa `/readyz`, versi, login, dan satu perangkat.

## 2. Rollback manual

### Windows

```powershell
msiexec /i "%ProgramData%\Cendoryx\data\updater-cache\cendoryx-server-<versi-sebelumnya>-x64.msi" /qn /l*v rollback.log
```

atau tombol **Rollback ke v<versi>** di dashboard (bila tersedia).

### Linux

```bash
sudo systemctl stop cendoryx
sudo cp -a /opt/cendoryx/bin/cendoryx.old /opt/cendoryx/bin/cendoryx
sudo cp -a /opt/cendoryx/bin/cendoryx-admin.old /opt/cendoryx/bin/cendoryx-admin
sudo systemctl start cendoryx
curl -fsS http://127.0.0.1:8080/readyz
```

### Docker

```bash
# catat image lama, lalu jalankan skrip dengan digest lama
docker inspect --format '{{.Config.Image}}' $(docker compose ps -q api)
bash docker-update.sh --api-image <digest-lama> --web-image <digest-lama> --migrate-image <digest-lama> --env-file .env
```

## 3. Restore backup penuh

Prasyarat: arsip backup pra-update dan (bila disegel) frasa sandi.

### Windows

```powershell
$sec = Read-Host -Prompt "Passphrase backup" -AsSecureString
$env:CENDORYX_BACKUP_PASSPHRASE = [Net.NetworkCredential]::new('', $sec).Password
try {
  powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode restore -Backup "C:\ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-<ts>.zip"
} finally { Remove-Item Env:CENDORYX_BACKUP_PASSPHRASE -ErrorAction SilentlyContinue }
```

### Linux

```bash
sudo bash install.sh restore /var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts>.tar.gz
# bila cendoryx.conf disegel: --passphrase-file /root/backup-passphrase.txt
```

### Docker

```bash
bash restore.sh backups/cendoryx-docker-<ts>.tar.gz --passphrase-file /root/cdx-passphrase
```

Setelah restore: pasang ulang paket peta (tidak ikut backup), cek `/readyz`, versi, login,
**Lisensi**, 2FA, dan satu perangkat.

## 4. License Server

```powershell
# Windows
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode restore -Backup "C:\ProgramData\CendoryxLicenseServer\snapshots\<snapshot>.local.zip" -UseLocalConf
```

```bash
# Linux
sudo bash install-license-server.sh restore /var/lib/cendoryx-license-server/snapshots/<snapshot>.local.tar.gz --use-local-conf
# Docker
bash restore-license-server.sh backups/cendoryx-license-docker-<ts>.tar.gz --passphrase-file /root/cdx-passphrase
```

Bila kunci otoritas harus ikut dipulihkan, siapkan recovery pack + frasa sandinya (hanya dipegang operator).

## 5. Server baru dari backup

1. Pasang versi Cendoryx yang **sama atau lebih baru** di mesin baru.
2. Restore arsip backup.
3. Pasang ulang peta dari media.
4. Perbarui reverse proxy/DNS ke server baru.
5. Daftarkan ulang agen bila kredensial perangkat dicabut.

## 6. Kalau pemulihan gagal

| Gejala | Solusi |
|---|---|
| `postgres did not become healthy` saat restore Docker | `--use-local-env` atau reset volume |
| Frasa sandi ditolak | cek frasa asli; tanpa passphrase arsip tidak bisa dibuka |
| Versi binary lebih lama dari skema DB | restore juga database dari arsip yang sama |
| Kunci otoritas berbeda setelah restore | pulihkan Paket Pemulihan License Server yang benar (wizard Opsi B, hanya sebelum setup selesai); jangan wipe/Purge License Server produksi |
