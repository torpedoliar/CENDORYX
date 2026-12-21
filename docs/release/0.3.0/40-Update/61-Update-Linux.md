# Update Linux dari 0.2.9 ke Cendoryx 0.3.0

Berlaku untuk paket MDM (`install.sh`) dan License Server (`install-license-server.sh`), **online** dan
**offline**, **amd64** dan **arm64**, bagi pemilik yang **sudah menjalankan 0.2.9**.
Sumber: `deploy/linux/install.sh`, `deploy/linux/install-license-server.sh`,
`deploy/linux/README.md`, `server/migrations/`, `server/migrations-central/`.

> **Belum diuji:** update **0.2.9 -> 0.3.0** di mesin nyata / VM. Pola `install.sh upgrade`
> (backup, ganti binary, migrasi, cek `/readyz`, rollback otomatis) pernah diuji harness lifecycle
> dengan versi lain; langkah runtime tetap ditandai `[Dari skrip]`.

> **Prasyarat lisensi (0.3.0):** sebelum menaikkan MDM, baca [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md).
> Check-in pertama MDM 0.3.0 mengonversi lisensi v2 ke v3 dan **menghanguskan sisa masa tenggang v2**:
> lisensi yang sudah lewat `expires_at` (walau masih dalam 14 hari) langsung `expired` dan dashboard hanya-baca.
> Periksa instalasi berstatus *Masa tenggang* di License Server, lalu perpanjang atau tunda sesuai bagian 2 dokumen itu.

## 1. Prasyarat `[Dari skrip]`

- Ubuntu 22.04/24.04 atau Debian 12 (systemd), akun `sudo`.
- **Online:** akses repositori OS. **Offline:** gunakan tarball `-offline.tar.gz` yang membawa `debs/<distro>/`.
- Arsitektur cocok (`uname -m`: `x86_64` = `amd64`, `aarch64` = `arm64`).
- Disk: minimal 2x ukuran data dir + database, ditambah minimal **2,4 GB ruang kosong** di drive `/var/lib/cendoryx` (untuk snapshot `maps-cache` saat verifikasi peta).
- PostgreSQL 16 aktif; `psql`, `pg_dump`, `pg_restore` tersedia.
- **Urutan wajib:** **License Server DULU, lalu MDM.**
- **Jangan pernah memakai `--purge`** pada server produksi.

## 2. Cek versi saat ini (0.2.9) `[Terverifikasi]`

License Server:

```bash
sudo systemctl status cendoryx-license-server --no-pager
curl -fsS http://127.0.0.1:18800/readyz
curl -fsS http://127.0.0.1:18800/v1/version
```

MDM:

```bash
sudo systemctl status cendoryx --no-pager
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version
sudo grep CENDORYX_LISTEN_ADDR /etc/cendoryx/cendoryx.conf
curl -fsS http://127.0.0.1:8080/v1/license | head -c 400   # key_id lisensi aktif
```

## 3. Cocokkan paket 0.3.0 `[Terverifikasi]`

Dari folder `01-INSTALLER/License-Server/Linux/` dan `01-INSTALLER/MDM-Server/Linux/`:

```bash
sha256sum -c SHA256SUMS.txt
# atau per berkas (ganti <arch> dan <online|offline>):
sha256sum cendoryx-license-server-0.3.0-linux-amd64-online.tar.gz
sha256sum cendoryx-0.3.0-linux-amd64-online.tar.gz
```

## 4. Backup sebelum mulai

### 4a. License Server: Paket Pemulihan + Backup manual `[Dari skrip]`

1. Pastikan **Paket Pemulihan Terenkripsi** License Server sudah disimpan **offline**.
2. Buat backup terenkripsi sebelum upgrade (dari folder installer License Server):

```bash
sudo bash install-license-server.sh backup --passphrase-file /root/ls-passphrase.txt
# -> /var/lib/cendoryx-license-server/backups/cendoryx-license-manual-<ts>.tar.gz
```

### 4b. MDM: Salin backup & konfigurasi ke off-host `[Terverifikasi]`

```bash
sudo install -d -m 0700 /var/backups/cendoryx
sudo tar -C /var/lib/cendoryx -czf /var/backups/cendoryx/backups-$(date -u +%Y%m%dT%H%M%SZ).tar.gz backups
sudo cp -a /etc/cendoryx /var/backups/cendoryx/etc-cendoryx-$(date -u +%Y%m%dT%H%M%SZ)
```

*(Catatan: `install.sh upgrade` juga membuat `/var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts>.tar.gz` otomatis; paket peta sengaja tidak ikut ke arsip.)* Salin `/var/backups/cendoryx/` ke penyimpanan off-host.

## 5. Langkah update berurutan

Ekstrak tarball **0.3.0** ke folder baru (jangan menimpa folder ekstrak 0.2.9).

### 5a. Langkah 1 — Update License Server DULU `[Dari skrip]`

Contoh **online amd64** (untuk **offline** atau **arm64**, ganti nama berkas tarball menjadi `-offline.tar.gz` / `-arm64-`):

```bash
tar -xzf cendoryx-license-server-0.3.0-linux-amd64-online.tar.gz
cd cendoryx-license-server-0.3.0-linux-amd64-online
sudo bash install-license-server.sh upgrade
```

Yang dilakukan `do_upgrade`:
- Pre-validasi PostgreSQL & disk (min 32 MB), membuat snapshot lokal `/var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-<ts>.local.tar.gz` tanpa mengubah kunci otoritas `k1`.
- Menghentikan layanan, menyimpan binary lama (`*.old`), memasang binary `0.3.0`, menjalankan seluruh migrasi `migrations-central/` **secara otomatis** (yang baru di 0.3.0: `0015_license_packages.sql`, tabel paket/set lisensi beserta backfill idempoten dari lisensi v2), menyalakan layanan, dan menunggu `/readyz` 60 detik (gagal -> rollback otomatis).

Verifikasi License Server:

```bash
sudo systemctl status cendoryx-license-server --no-pager
curl -fsS http://127.0.0.1:18800/readyz
curl -fsS http://127.0.0.1:18800/v1/version      # harus 0.3.0
sudo journalctl -u cendoryx-license-server -n 50 --no-pager
```

Login UI License Server, periksa menu **Keamanan** (fingerprint `53e39545...`).

### 5b. Langkah 2 — Update MDM ke 0.3.0 `[Dari skrip]`

> Jalankan langkah ini **hanya setelah** License Server 0.3.0 sehat pada langkah 5a.

Contoh **online amd64** (atau ganti ke `cendoryx-0.3.0-linux-<amd64|arm64>-offline.tar.gz` untuk server tanpa internet):

```bash
tar -xzf cendoryx-0.3.0-linux-amd64-online.tar.gz
cd cendoryx-0.3.0-linux-amd64-online
sudo bash install.sh upgrade
```

Yang dilakukan `do_upgrade`:
- Memastikan `/etc/cendoryx/cendoryx.conf` ada, membuat backup pra-upgrade `/var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts>.tar.gz`.
- Menghentikan `cendoryx`, menyimpan binary lama (`*.old`), memasang binary `0.3.0`, mempertahankan `/var/lib/cendoryx/maps`, menjalankan seluruh migrasi `migrations/` **secara otomatis** (yang baru di 0.3.0: `0067_license_sets.sql` dan `0068_license_reminders.sql`), mempertahankan port/proxy dari `/etc/cendoryx/installer.conf`, menyalakan layanan, dan menunggu `/readyz` 60 detik.

Verifikasi MDM:

```bash
sudo systemctl status cendoryx --no-pager
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version      # harus 0.3.0
sudo journalctl -u cendoryx -n 50 --no-pager
```

### 5c. Langkah 3 — Verifikasi lisensi tetap valid & Periksa sekarang `[Terverifikasi]`

Setelah check-in pertama, `GET /v1/license` harus menampilkan `format_version: 3` dan `set_sequence >= 1` dengan seat/edisi yang sama (bila v2 masih berlaku). Bila `state` menjadi `expired` dengan notice konversi, itu akibat konversi (bagian 2 Migrasi-Lisensi-0.3.0.md): perpanjang paket `base` di License Server, lalu **Periksa sekarang**.

- Paket MDM 0.3.0 menanam kunci otoritas `k1` yang sama (`53e39545...`) dengan 0.2.9. Selama License Server tidak di-wipe, lisensi tetap valid.
- Login dashboard MDM → **Pengaturan → Lisensi**: pastikan status **Aktif**, lalu klik **Periksa sekarang** (`POST /v1/instance/license/check-now`). Pastikan hasilnya **Berhasil** dan status penyaluran di License Server terbaca **Terpasang di MDM**.

### 5d. Langkah 4 — Peta saat upgrade & verifikasi latar belakang `[Dari skrip + kode]`

- **Peta tidak perlu dipasang ulang:** `install.sh upgrade` mempertahankan `/var/lib/cendoryx/maps` bila paket peta yang sama/lebih baru sudah terpasang.
- Saat layanan `cendoryx` start, verifikasi peta berjalan di latar belakang:
  - Dashboard menampilkan progres **%** (`GET /v1/maps/config` memuat `progress_bytes` dan `total_bytes`).
  - Log (`sudo journalctl -u cendoryx | grep "map package verification"`) mencatat `started`, `progress`, lalu `finished`/`failed`.
  - Snapshot ditulis ke `/var/lib/cendoryx/data/maps-cache` (`DATA_DIR/maps-cache`): butuh ruang kosong **≥ 2,4 GB** di drive `/var/lib/cendoryx`.
- **Jika macet** (> 30 menit di `verifying` atau `invalid` padahal ruang cukup), kirim ke vendor (tanpa kunci/kata sandi):
  1. Output `GET /v1/maps/config` (`state`, `reason`, `progress_bytes`, `total_bytes`).
  2. Output `sudo journalctl -u cendoryx -n 200 --no-pager | grep "map package verification"`.
  3. Output `df -h /var/lib/cendoryx` dan `ls -lh /var/lib/cendoryx/data/maps-cache`.
  4. Jenis installer (`Linux online/offline`), `/v1/version`, jenis disk (SSD/HDD/NFS), dan status antivirus/AppArmor/SELinux.
  5. Isi `/var/lib/cendoryx/maps/manifest.json` dan hasil `sha256sum -c` paket asal.

### 5e. Varian offline dan arm64

Prosedur identik; pakai berkas yang sesuai:

```bash
tar -xzf cendoryx-license-server-0.3.0-linux-arm64-offline.tar.gz
cd cendoryx-license-server-0.3.0-linux-arm64-offline
sudo bash install-license-server.sh upgrade

tar -xzf cendoryx-0.3.0-linux-arm64-offline.tar.gz
cd cendoryx-0.3.0-linux-arm64-offline
sudo bash install.sh upgrade
```

## 6. Update dari dashboard (alternatif)

Bila `cendoryx-updater.service` aktif: **Pengaturan instalasi → Pembaruan**. Lihat [63-Update-dari-Web.md](63-Update-dari-Web.md).

## 7. Rollback / pemulihan

- **Otomatis:** jika `/readyz` gagal dalam 60 detik, `install.sh upgrade` mengembalikan binary `*.old` (database sudah termigrasi; lakukan restore backup bila perlu mundur penuh).
- **Restore penuh MDM (backup pra-upgrade):**

```bash
sudo bash install.sh restore /var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts>.tar.gz
# jika cendoryx.conf terenkripsi: tambahkan --passphrase-file /root/backup-passphrase.txt
```

- **Restore penuh License Server (snapshot pra-upgrade):**

```bash
sudo bash install-license-server.sh restore /var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-<ts>.local.tar.gz --use-local-conf
```

Rincian: `00-Panduan/91-Rollback-dan-Pemulihan.md`.

## 8. Masalah umum

| Gejala | Penyebab | Solusi |
|---|---|---|
| `no installation found (...cendoryx.conf missing)` | belum pernah dipasang | jalankan `install.sh`, bukan `upgrade` |
| `the package is incomplete` | ekstrak sebagian | ekstrak ulang tarball |
| `run as root` | tanpa sudo | jalankan dengan `sudo bash ...` |
| `rolling the binaries back` | versi baru tidak siap 60 detik | cek `journalctl -u cendoryx`; restore backup bila DB sudah termigrasi |
| Peta `invalid` karena ruang disk | `/var/lib/cendoryx` < 2,4 GB bebas | kosongkan minimal 2,4 GB lalu `sudo systemctl restart cendoryx` |
| Lisensi ditolak | License Server sempat di-wipe/Purge | pulihkan Paket Pemulihan `k1` (`53e39545...`); `00-Panduan/Memahami-Kunci.md` |
