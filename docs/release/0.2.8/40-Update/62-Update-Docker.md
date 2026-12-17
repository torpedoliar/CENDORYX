# Update Docker Compose ke Cendoryx 0.2.8

Untuk stack MDM (`compose.prod.yml`) dan License Server (`compose.license-server.yml`) di satu host Docker.
Sumber: `deploy/docker-update.sh`, `deploy/docker-update-license-server.sh`,
`deploy/lib/docker-common.sh`, `deploy/compose.prod.yml`, `deploy/compose.license-server.yml`,
`deploy/backup.sh`, `deploy/restore.sh`.

> **Belum diuji:** upgrade ke 0.2.8 di VM. `docker-update.sh` dan `docker-update-license-server.sh`
> tidak dijalankan CI dan tidak punya tes otomatis; prosedur diturunkan dari membaca skrip.
>
> **Arsip image 0.2.8:** setelah build selesai, image diekspor sebagai tar lokal di `01-INSTALLER/MDM-Server/Docker/`
> dan `01-INSTALLER/License-Server/Docker/` di paket standar ini. Isinya image lokal hasil build,
> bukan image registry `@sha256`; jalur web updater (butuh digest) belum bisa memakainya tanpa digest registry.

## 1. Prasyarat `[Dari skrip]`

- Docker Engine + `docker compose` v2, `bash`, `curl`, `tar`, `awk`.
- Image 0.2.8 tersedia: tarik dari registry atau `docker load -i` arsip offline.
  Skrip menerima **hanya** `<repo>@sha256:<64 hex>` (`cdx_require_digest_ref`).
- `deploy/.env` dan/atau `deploy/.env.license-server` ada, mode 0600, bukan symlink.
- Disk untuk dump database + snapshot volume di `deploy/backups/`.
- Stack berjalan (`postgres`, `api`, `web`).

## 2. Cek versi saat ini `[Terverifikasi]`

```bash
cd /opt/cendoryx/deploy
docker compose --env-file .env -f compose.prod.yml ps
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version
grep -E 'CENDORYX_(API|WEB|MIGRATE)_IMAGE' .env
```

License Server: `compose.license-server.yml`, `.env.license-server`, port 18800.

## 3. Cocokkan image/arsip `[Terverifikasi]`

```bash
sha256sum cendoryx-api-0.2.8-linux-amd64.tar.gz
```

Digest registry yang benar ada di manifest bertanda tangan (`50-Manifest/`). Verifikasi manifest offline:

```bash
cd server
go run ./cmd/release verify -manifest ../cendoryx-0.2.8.manifest.json -dir ../bundle-cendoryx-0.2.8 -pub ../release-signing.pub
```

## 4. Backup

### 4a. Otomatis oleh `docker-update.sh` `[Dari skrip]`

`deploy/backups/`: `pre-update-mdm-<ts>.dump` (pg_dump + verifikasi `pg_restore -l`),
`pre-update-mdm-data-<ts>.tar.gz`, `pre-update-mdm-apk-<ts>.tar.gz`.

### 4b. Manual terenkripsi `[Terverifikasi]`

```bash
CENDORYX_BACKUP_PASSPHRASE_FILE=/root/cdx-passphrase bash backup.sh
bash backup-license-server.sh --passphrase-file /root/cdx-passphrase
```

Salin `deploy/backups/` ke off-host. `.env.enc` memuat master key. Peta **tidak** ikut backup.

## 5. Update berurutan

### 5a. License Server dulu `[Dari skrip]`

```bash
cd /opt/cendoryx/deploy
docker load -i cendoryx-license-server-0.2.8-linux-amd64.tar.gz
docker load -i cendoryx-migrate-central-0.2.8-linux-amd64.tar.gz
bash docker-update-license-server.sh \
  --image <ref>@sha256:<digest> \
  --migrate-image <ref>@sha256:<digest> \
  --env-file .env.license-server
```

Skrip: verifikasi digest, dump `cendoryx_central`, snapshot volume `central_data`, catat image lama,
tulis digest baru, `migrate-central`, `up central`, cek `/readyz`. Gagal -> rollback image + DB + volume.

Verifikasi:

```bash
docker compose --env-file .env.license-server -f compose.license-server.yml ps
curl -fsS http://127.0.0.1:18800/readyz
curl -fsS http://127.0.0.1:18800/v1/version
```

### 5b. MDM `[Dari skrip]`

```bash
docker load -i cendoryx-api-0.2.8-linux-amd64.tar.gz
docker load -i cendoryx-web-0.2.8-linux-amd64.tar.gz
docker load -i cendoryx-migrate-0.2.8-linux-amd64.tar.gz

bash docker-update.sh \
  --api-image <ref>@sha256:<digest> \
  --web-image <ref>@sha256:<digest> \
  --migrate-image <ref>@sha256:<digest> \
  --env-file .env
```

Skrip: snapshot image lama, verifikasi digest, dump DB + snapshot volume, tulis digest baru,
`migrate`, `up -d api web`, cek `/readyz` (API) dan `/nginx-health` (web, default 8902). Gagal -> rollback penuh.

Verifikasi:

```bash
docker compose --env-file .env -f compose.prod.yml ps
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8902/nginx-health
curl -fsS http://127.0.0.1:8080/v1/version    # 0.2.8
docker compose --env-file .env -f compose.prod.yml logs --tail 50 api
```

### 5c. Peta saat update

Volume `cendoryx_maps` dipertahankan; `docker-update.sh` tidak menyentuhnya. Untuk peta baru:
`30-Peta-Indonesia/52-Peta-Docker.md`.

### 5d. Dari web updater

Hanya bila stack punya layanan updater dengan `CENDORYX_UPDATER_MODE=docker` dan variabel terkait
di `updater.conf`. `compose.prod.yml` 0.2.8 **tidak** memuat layanan `updater`: badge dashboard
berbunyi "Updater belum dikonfigurasi" dan tombol update web tidak bisa dipakai; pakai skrip.

## 6. Rollback / pemulihan

- Otomatis oleh skrip bila migrasi/up/health check gagal.
- Manual: jalankan lagi skrip dengan digest lama (`docker inspect --format '{{.Config.Image}}' <container>`).
- Restore penuh MDM: `bash restore.sh backups/cendoryx-docker-<ts>.tar.gz --passphrase-file /root/cdx-passphrase`.
- Restore License Server: `bash restore-license-server.sh backups/cendoryx-license-docker-<ts>.tar.gz --passphrase-file /root/cdx-passphrase`
  (opsi `--use-local-env`, `--recovery-pack <file>` bila kunci authority harus dipulihkan).
- Setelah restore, peta tidak ikut kembali: pasang ulang dari media bila volume hilang.

## 7. Masalah umum

| Gejala | Penyebab | Solusi |
|---|---|---|
| `env file permissions (644) are too open` | `.env` | `chmod 600` |
| `image must be pinned by immutable ... digest` | memakai tag | pakai digest |
| `digest mismatch for <ref>` | image lokal beda | tarik/muat yang benar |
| `postgres did not become healthy` (restore) | password tidak cocok volume lama | `--use-local-env` atau reset |
| `api /readyz check failed` -> rollback | aplikasi baru tidak siap | rollback otomatis; baca log api |
| `web /nginx-health check failed` -> rollback | web tidak siap | sama |
| `migrate exited non-zero` -> rollback | migrasi gagal | laporkan log migrate ke vendor |
| `no existing api container found; skipping ... snapshot` | stack belum jalan | `up -d` dulu |
