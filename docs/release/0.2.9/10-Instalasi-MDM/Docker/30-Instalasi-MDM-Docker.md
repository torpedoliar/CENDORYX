# Instalasi MDM dengan Docker Compose

Untuk server yang dipasang dari image Docker, memakai `compose.prod.yml` dan skrip Docker dari
`01-INSTALLER/MDM-Server/Docker/` (arsip image) atau image dari registry. Sumber:
`deploy/compose.prod.yml`, `deploy/.env.example`, `deploy/migrate.sh`, `docs/runbooks/on-prem-upgrade.md`.

> Status: stack 0.2.9 tidak dinaikkan di mesin ini. Langkah `[Dari skrip]` diturunkan dari berkas
> compose dan skrip; `[Terverifikasi]` = berkas/perintah diperiksa langsung.

## 1. Prasyarat

- Host Linux dengan Docker Engine + plugin `docker compose` v2.
- Image 0.2.9: arsip OCI lokal (`docker load -i`) atau referensi `ghcr.io/...@sha256:...`.
- `deploy/.env` berisi nilai wajib. Compose **menolak start** bila variabel `:?` kosong.
- Disk untuk database, backup, dan **peta (~2,4 GB)**.

## 2. Siapkan folder deploy `[Terverifikasi]`

```bash
mkdir -p /opt/cendoryx && cd /opt/cendoryx
# salin dari paket: compose.prod.yml, .env.example, skrip backup/restore/update, lib/, caddy/
cp .env.example .env
chmod 600 .env
```

Isi `.env` minimal:

| Variabel | Isi |
|---|---|
| `CENDORYX_API_IMAGE`, `CENDORYX_WEB_IMAGE`, `CENDORYX_MIGRATE_IMAGE` | `repo@sha256:...` (immutable) |
| `CENDORYX_MASTER_KEY` | `openssl rand -base64 32` — simpan off-host |
| `CENDORYX_MIGRATOR_DB_PASSWORD`, `CENDORYX_APP_DB_PASSWORD`, `CENDORYX_BACKUP_DB_PASSWORD` | kata sandi acak kuat |
| `CENDORYX_ALLOWED_ORIGINS` | origin dashboard, mis. `https://mdm.perusahaan.com` |
| `CENDORYX_TRUSTED_PROXIES` | IP/CIDR reverse proxy |
| `CENDORYX_AGENT_PUBLIC_URL`, `CENDORYX_AGENT_SPKI_PINS` | alamat perangkat + pin |

`CENDORYX_MAP_PUBLIC_KEY` boleh kosong saat start; diisi saat memasang peta
(`30-Peta-Indonesia/52-Peta-Docker.md`).

## 3. Muat image (bila offline) `[Dari skrip]`

```bash
docker load -i cendoryx-docker-api-0.2.9-linux-amd64.tar.gz
docker load -i cendoryx-docker-web-0.2.9-linux-amd64.tar.gz
docker load -i cendoryx-docker-migrate-0.2.9-linux-amd64.tar.gz
docker images | grep cendoryx
```

Tulis referensi hasil `docker load` (tag + digest) ke `.env`. Skrip update hanya menerima
`repo@sha256:<64 hex>`.

## 4. Jalankan stack `[Dari skrip]`

```bash
docker compose --env-file .env -f compose.prod.yml up -d postgres
docker compose --env-file .env -f compose.prod.yml run --rm migrate
docker compose --env-file .env -f compose.prod.yml up -d
```

`api` menunggu `migrate` selesai sukses (`service_completed_successfully`).

## 5. Kode setup `[Terverifikasi]`

Buka dashboard `http://127.0.0.1:8902` (web) atau `http://127.0.0.1:8080` (API), lalu baca kode setup
dari volume data:

```bash
docker compose --env-file .env -f compose.prod.yml exec api cat /var/lib/cendoryx/data/setup-code.txt
```

(`/var/lib/cendoryx/data` adalah `CENDORYX_DATA_DIR` di `compose.prod.yml`; berkas dihapus setelah setup.)

Lanjutkan ke `31-Wizard-Setup-dan-2FA-MDM.md`.

## 6. Verifikasi berhasil `[Terverifikasi]`

```bash
docker compose --env-file .env -f compose.prod.yml ps
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8902/nginx-health
curl -fsS http://127.0.0.1:8080/v1/version      # 0.2.9
```

Lalu login lewat dashboard web, periksa lisensi, 2FA, dan peta.

## 7. Rollback

Lihat `00-Panduan/91-Rollback-dan-Pemulihan.md` dan `40-Update/62-Update-Docker.md` (rollback
otomatis oleh `docker-update.sh` saat health check gagal; restore penuh dengan `restore.sh`).

## 8. Kalau gagal

| Gejala | Penyebab | Solusi |
|---|---|---|
| `set CENDORYX_X_IMAGE ... in deploy/.env` | variabel wajib kosong | isi `.env` |
| `env file permissions (644) are too open` | `.env` terbaca user lain | `chmod 600 .env` |
| `postgres did not become healthy` | password/volume lama tidak cocok | pakai `--use-local-env` saat restore atau reset volume |
| `migrate exited non-zero` | migrasi gagal | baca log migrate; jangan lanjut |
| `api /readyz check failed` | aplikasi tidak siap | `logs api`; rollback ke image lama |
| Dashboard tidak memuat | web/nginx atau proxy | cek `curl 127.0.0.1:8902/nginx-health`; arahkan proxy ke 8902, bukan 8080 |
