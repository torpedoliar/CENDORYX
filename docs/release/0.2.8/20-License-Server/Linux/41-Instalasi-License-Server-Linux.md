# Instalasi License Server di Linux (online/offline, amd64/arm64)

**Khusus vendor/operator penerbit lisensi.** Paket:
`cendoryx-license-server-0.2.8-linux-<arch>-<online|offline>.tar.gz` dari `01-INSTALLER/License-Server/Linux/` di
paket standar ini. Sumber:
`deploy/linux/install-license-server.sh`, `deploy/linux/README.md`.

> Status: `[Dari skrip]`, belum dijalankan untuk 0.2.8.

## 1. Prasyarat

- Ubuntu 22.04/24.04 atau Debian 12, systemd, `sudo`.
- Port 18800 bebas.
- Recovery pack yang cocok dengan k1 MDM.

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

## 5. Wizard + 2FA + recovery pack

Buka UI (LAN atau tunnel SSH) dan ikuti `2FA-License-Server.md`.

## 6. Verifikasi berhasil

```bash
sudo systemctl status cendoryx-license-server --no-pager
curl -fsS http://127.0.0.1:18800/readyz
curl -fsS http://127.0.0.1:18800/v1/version
sudo journalctl -u cendoryx-license-server -n 50 --no-pager
```

Login UI, cek tab **Kunci Otoritas** dan **Rilis**.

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
| Kunci otoritas tidak cocok | pulihkan recovery pack yang benar |
| Layanan tidak siap | `journalctl -u cendoryx-license-server -n 80` |
