# Instalasi License Server dengan Docker

**Khusus vendor/operator penerbit lisensi.** Stack `compose.license-server.yml` (terpisah dari MDM).
Sumber: `deploy/compose.license-server.yml`, `deploy/.env.license-server.example`,
`deploy/docker-update-license-server.sh`, `deploy/backup-license-server.sh`,
`deploy/restore-license-server.sh`.

> Status: `[Dari skrip]`.

> **Kunci License Server (wajib dipahami):** License Server baru membuat kunci otoritas acak saat start
> pertama di database kosong; MDM hanya mempercayai kunci yang tertanam saat build (fingerprint paket ini
> `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`). Segera setelah setup, ekspor
> **Paket Pemulihan** (Pengaturan -> Paket Pemulihan Terenkripsi) dan simpan offline; kehilangannya = semua
> MDM harus dibangun ulang. Server cadangan/pengganti: wizard **Opsi B: Pulihkan Paket Pemulihan** (hanya
> sebelum setup selesai). **Jangan wipe/Purge** License Server produksi (kunci baru = MDM tidak cocok).
> Rincian dan langkah bila registrasi ditolak: `../00-Panduan/Memahami-Kunci.md`.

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

## 5. Wizard + 2FA + Paket Pemulihan

Buka UI di balik proxy HTTPS dan ikuti `2FA-License-Server.md` (2FA boleh dilewati saat setup,
tapi operasi sensitif tetap tertutup sampai 2FA aktif). Langkah kunci: server baru = **Opsi A** (unduh Paket Pemulihan, simpan offline); server pengganti = **Opsi B: Pulihkan Paket Pemulihan** (hanya sebelum wizard selesai). Jangan menghapus volume/database License Server produksi (`down -v`): kunci baru = MDM tidak cocok.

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
| 2FA hilang | operator lain reset dari menu **Keamanan** (Operator), atau Paket Pemulihan |
| Kunci otoritas tidak cocok dengan MDM | pulihkan Paket Pemulihan yang benar (Opsi B, hanya sebelum setup selesai); jangan `down -v`/wipe server produksi |
