# Update Linux ke Cendoryx 0.2.8

Berlaku untuk paket MDM (`install.sh`) dan License Server (`install-license-server.sh`), online/offline,
amd64/arm64. Sumber: `deploy/linux/install.sh`, `deploy/linux/install-license-server.sh`,
`deploy/linux/README.md`.

> **Belum diuji:** upgrade ke 0.2.8 di VM. Pola `install.sh upgrade` (backup, ganti binary, migrasi,
> cek `/readyz`, rollback otomatis) pernah diuji harness lifecycle dengan versi lain.

## 1. Prasyarat `[Dari skrip]`

- Ubuntu 22.04/24.04 atau Debian 12 (systemd), `sudo`.
- Online: akses repositori OS. Offline: `debs/<distro>/` di tarball.
- Arsitektur cocok (`uname -m`).
- Disk: minimal 2x ukuran data dir + database (backup pra-upgrade dibuat di `/var/lib/cendoryx/backups`).
- PostgreSQL 16 aktif; `psql`, `pg_dump`, `pg_restore` tersedia.

## 2. Cek versi saat ini `[Terverifikasi]`

```bash
sudo systemctl status cendoryx --no-pager
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version
sudo grep CENDORYX_LISTEN_ADDR /etc/cendoryx/cendoryx.conf
curl -fsS http://127.0.0.1:8080/v1/license | head -c 400   # key_id lisensi aktif
```

License Server: `sudo systemctl status cendoryx-license-server --no-pager` dan `curl -fsS http://127.0.0.1:18800/readyz`.

## 3. Cocokkan paket `[Terverifikasi]`

```bash
sha256sum cendoryx-0.2.8-linux-amd64-online.tar.gz
# atau: sha256sum -c SHA256SUMS.txt
```

## 4. Backup

### 4a. Otomatis oleh upgrade `[Dari skrip]`

`install.sh upgrade` menjalankan `backup pre-upgrade` -> `/var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts>.tar.gz`
(`db.dump`, `cendoryx.conf`, `data.tar.gz` tanpa `backups/` dan `maps/`).

### 4b. Tambahan sebelum mulai `[Terverifikasi]`

```bash
sudo install -d -m 0700 /var/backups/cendoryx
sudo tar -C /var/lib/cendoryx -czf /var/backups/cendoryx/backups-$(date -u +%Y%m%dT%H%M%SZ).tar.gz backups
sudo cp -a /etc/cendoryx /var/backups/cendoryx/etc-cendoryx-$(date -u +%Y%m%dT%H%M%SZ)
sudo cp -a /var/lib/cendoryx/maps /var/backups/cendoryx/maps 2>/dev/null || true
```

Salin ke off-host. Paket peta sengaja tidak ikut backup; simpan media paketnya.

### 4c. License Server `[Dari skrip]`

```bash
sudo bash install-license-server.sh backup --passphrase-file /root/ls-passphrase.txt
# -> /var/lib/cendoryx-license-server/backups/cendoryx-license-manual-<ts>.tar.gz
```

## 5. Update berurutan

Ekstrak paket **baru** di folder baru; jangan menimpa folder lama.

### 5a. License Server dulu

```bash
tar -xzf cendoryx-license-server-0.2.8-linux-amd64-online.tar.gz
cd cendoryx-license-server-0.2.8-linux-amd64-online
sudo bash install-license-server.sh upgrade
```

`[Dari skrip]` `do_upgrade`: pre-validasi, cek disk >= 32 MB, PostgreSQL aktif, snapshot lokal
`/var/lib/cendoryx-license-server/snapshots/*.local.tar.gz`, simpan konfigurasi/unit lama, hentikan layanan,
pasang binary baru (`*.old`), migrasi, tulis unit, start, tunggu `/readyz` 60 detik. Gagal -> rollback otomatis.

Verifikasi:

```bash
sudo systemctl status cendoryx-license-server --no-pager
curl -fsS http://127.0.0.1:18800/readyz
curl -fsS http://127.0.0.1:18800/v1/version
sudo journalctl -u cendoryx-license-server -n 50 --no-pager
```

### 5b. MDM

```bash
tar -xzf cendoryx-0.2.8-linux-amd64-online.tar.gz
cd cendoryx-0.2.8-linux-amd64-online
sudo bash install.sh upgrade
```

`[Dari skrip]` `do_upgrade`: wajib `/etc/cendoryx/cendoryx.conf`, backup pra-upgrade, hentikan `cendoryx`,
pasang binary baru (`*.old`), pastikan folder maps, pasang peta bila ada yang lebih baru, migrasi,
sinkronkan bootstrap, tulis unit, start, tunggu `/readyz` 60 detik. Gagal -> binary lama dipulihkan
(database tetap termigrasi; pesan menyebut arsip backup untuk restore).

Port/proxy tersimpan di `/etc/cendoryx/installer.conf` dipakai ulang; berikan `--dashboard-port`,
`--agent-port`, `--proxy-ip` hanya untuk mengubahnya.

Verifikasi:

```bash
sudo systemctl status cendoryx --no-pager
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version      # 0.2.8
sudo journalctl -u cendoryx -n 50 --no-pager
```

Login dashboard: cek **Lisensi**, 2FA, peta tampil, satu perangkat heartbeat.

### 5c. Peta saat upgrade

Bila paket peta yang ditemukan lebih baru, `install.sh upgrade` memasangnya; bila sama/lebih baru sudah terpasang,
dilewati. Untuk memberi lokasi eksplisit: `sudo bash install.sh upgrade --maps /media/peta/package`
(lihat `30-Peta-Indonesia/51-Peta-Linux.md`).

### 5d. Offline dan arm64

Prosedurnya identik, hanya nama berkas berbeda:

```bash
tar -xzf cendoryx-0.2.8-linux-arm64-offline.tar.gz
cd cendoryx-0.2.8-linux-arm64-offline
sudo bash install.sh upgrade
```

## 6. Update dari dashboard (alternatif)

Bila updater aktif: **Pengaturan instalasi → Pembaruan**. Lihat [63-Update-dari-Web.md](63-Update-dari-Web.md).

## 7. Rollback / pemulihan

- Otomatis saat upgrade gagal (binary lama dipulihkan).
- Manual (MDM):

```bash
sudo systemctl stop cendoryx
sudo cp -a /opt/cendoryx/bin/cendoryx.old /opt/cendoryx/bin/cendoryx
sudo cp -a /opt/cendoryx/bin/cendoryx-admin.old /opt/cendoryx/bin/cendoryx-admin
sudo systemctl start cendoryx
curl -fsS http://127.0.0.1:8080/readyz
```

- Restore backup penuh:

```bash
sudo bash install.sh restore /var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts>.tar.gz
# bila cendoryx.conf disegel: --passphrase-file /root/backup-passphrase.txt
```

- Restore License Server:

```bash
sudo bash install-license-server.sh restore /var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-<ts>.local.tar.gz --use-local-conf
```

Rincian: `00-Panduan/91-Rollback-dan-Pemulihan.md`.

## 8. Masalah umum

| Gejala | Penyebab | Solusi |
|---|---|---|
| `no installation found (...cendoryx.conf missing)` | belum pernah dipasang | jalankan `install.sh`, bukan upgrade |
| `the package is incomplete` | ekstrak sebagian | ekstrak ulang |
| `run as root` | tanpa sudo | `sudo bash install.sh upgrade` |
| PostgreSQL tidak menjawab | layanan mati/port bentrok | `sudo systemctl status postgresql` |
| `rolling the binaries back` | versi baru tidak siap 60 detik | `journalctl -u cendoryx`; database termigrasi -> restore bila perlu |
| Distro offline tidak dikenali | `debs/` tidak memuat distro | pakai online atau distro didukung |
| Port dipakai saat upgrade | opsi port menunjuk port terpakai | tanpa opsi, port lama dipertahankan |
| Lisensi ditolak | kunci MDM dan License Server tidak satu lini | pakai License Server dari rilis yang sama (`00-Panduan/Memahami-Kunci.md`) |
