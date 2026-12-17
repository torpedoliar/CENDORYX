# Instalasi License Server di Linux (online/offline, amd64/arm64)

**Khusus vendor/operator penerbit lisensi.** Paket:
`cendoryx-license-server-0.2.8-linux-<arch>-<online|offline>.tar.gz` dari `01-INSTALLER/License-Server/Linux/` di
paket standar ini. Sumber:
`deploy/linux/install-license-server.sh`, `deploy/linux/README.md`.

> Status: `[Dari skrip]`, belum dijalankan untuk 0.2.8.

> **Kunci License Server (wajib dipahami):** License Server baru membuat kunci otoritas acak saat start
> pertama di database kosong; MDM hanya mempercayai kunci yang tertanam saat build (fingerprint paket ini
> `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`). Segera setelah setup, ekspor
> **Paket Pemulihan** (Pengaturan -> Paket Pemulihan Terenkripsi) dan simpan offline; kehilangannya = semua
> MDM harus dibangun ulang. Server cadangan/pengganti: wizard **Opsi B: Pulihkan Paket Pemulihan** (hanya
> sebelum setup selesai). **Jangan wipe/Purge** License Server produksi (kunci baru = MDM tidak cocok).
> Rincian dan langkah bila registrasi ditolak: `../00-Panduan/Memahami-Kunci.md`.

## 1. Prasyarat

- Ubuntu 22.04/24.04 atau Debian 12, systemd, `sudo`.
- Port 18800 bebas.
- Server baru: tidak ada prasyarat kunci. Server pengganti/cadangan: Paket Pemulihan + frasa sandinya (dari penyimpanan offline).

## 2. Cocokkan dan ekstrak

```bash
sha256sum cendoryx-license-server-0.2.8-linux-amd64-online.tar.gz
sha256sum -c SHA256SUMS.txt
tar -xzf cendoryx-license-server-0.2.8-linux-amd64-online.tar.gz
cd cendoryx-license-server-0.2.8-linux-amd64-online
```

## 3. Instal `[Dari skrip]`

```bash
sudo bash install-license-server.sh                 # interaktif: port + IP proxy
# atau:
sudo bash install-license-server.sh --unattended --proxy-ip 10.0.0.2 --port 18800
```

## 4. Kode setup

```bash
sudo cat /var/lib/cendoryx-license-server/setup-code.txt
```

## 5. Wizard + 2FA + Paket Pemulihan

Buka UI (LAN atau tunnel SSH) dan ikuti `2FA-License-Server.md`. Langkah kunci: server baru = **Opsi A** (unduh Paket Pemulihan dan simpan offline); server pengganti = **Opsi B: Pulihkan Paket Pemulihan** (hanya sebelum wizard selesai).

## 6. Verifikasi berhasil

```bash
sudo systemctl status cendoryx-license-server --no-pager
curl -fsS http://127.0.0.1:18800/readyz
curl -fsS http://127.0.0.1:18800/v1/version
sudo journalctl -u cendoryx-license-server -n 50 --no-pager
```

Login UI, cek tab **Kunci Otoritas** (fingerprint `53e39545...`, juga di `/v1/authority/info`) dan **Rilis**.

## 7. Rollback

`install-license-server.sh upgrade` membuat snapshot lokal pra-upgrade dan rollback otomatis bila
`/readyz` gagal. Restore manual:

```bash
sudo bash install-license-server.sh restore /var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-<ts>.local.tar.gz --use-local-conf
```

## 8. Kalau gagal

| Gejala | Solusi |
|---|---|
| `PostgreSQL service is not active` | nyalakan PostgreSQL dulu |
| Ruang disk kurang (min 32 MB) | kosongkan disk |
| Kunci otoritas tidak cocok | pulihkan Paket Pemulihan yang benar (Opsi B, hanya sebelum setup selesai); jangan wipe/Purge server produksi |
| Layanan tidak siap | `journalctl -u cendoryx-license-server -n 80` |
