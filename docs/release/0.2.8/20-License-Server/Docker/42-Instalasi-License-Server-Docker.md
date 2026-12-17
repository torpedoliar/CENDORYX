# Instalasi License Server dengan Docker

**Khusus vendor/operator penerbit lisensi.** Stack `compose.license-server.yml` (terpisah dari MDM).
Sumber: `deploy/compose.license-server.yml`, `deploy/.env.license-server.example`,
`deploy/docker-update-license-server.sh`, `deploy/backup-license-server.sh`,
`deploy/restore-license-server.sh`.

> Status: `[Dari skrip]`.

## 1. Prasyarat

- Host Docker Linux dengan `docker compose` v2.
- Image `cendoryx-license-server` dan `cendoryx-migrate-central` (`repo@sha256:...`).
- Port 18800 untuk UI.

## 2. Siapkan env

```bash
cd /opt/cendoryx-license/deploy
cp .env.license-server.example .env.license-server
chmod 600 .env.license-server
```

Isi: `CENDORYX_CENTRAL_IMAGE`, `CENDORYX_CENTRAL_MIGRATE_IMAGE` (immutable digest),
kata sandi database, dan master key.

## 3. Jalankan stack

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml up -d
curl -fsS http://127.0.0.1:18800/readyz
```

## 4. Kode setup

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml exec central cat /var/lib/cendoryx-license-server/setup-code.txt
```

(`/var/lib/cendoryx-license-server` adalah `CENDORYX_CENTRAL_DATA_DIR` di `compose.license-server.yml`.)

## 5. Wizard + 2FA

Buka UI di balik proxy HTTPS dan ikuti `2FA-License-Server.md` (2FA boleh dilewati saat setup,
tapi operasi sensitif tetap tertutup sampai 2FA aktif).

## 6. Verifikasi

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml ps
curl -fsS http://127.0.0.1:18800/v1/version
docker compose --env-file .env.license-server -f compose.license-server.yml logs --tail 50 central
```

## 7. Backup, update, rollback

```bash
bash backup-license-server.sh --passphrase-file /root/cdx-passphrase
bash docker-update-license-server.sh --image <ref> --migrate-image <ref> --env-file .env.license-server
bash restore-license-server.sh backups/cendoryx-license-docker-<ts>.tar.gz --passphrase-file /root/cdx-passphrase
```

Rollback otomatis terjadi bila health check gagal setelah update.

## 8. Kalau gagal

| Gejala | Solusi |
|---|---|
| `set CENDORYX_CENTRAL_IMAGE ... in deploy/.env.license-server` | isi variabel wajib |
| `.env` terlalu terbuka | `chmod 600` |
| UI kosong/502 | cek `logs central`; arahkan proxy ke 18800 |
| 2FA hilang | operator lain reset dari tab Operator, atau recovery pack |
