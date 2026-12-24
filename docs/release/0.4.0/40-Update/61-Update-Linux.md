# Update Linux dari 0.2.9 ke Cendoryx 0.3.0

- **Apakah saya perlu dokumen ini?** Ya, jika server License Server atau MDM **0.2.9** Anda dipasang di Linux (Ubuntu 22.04/24.04 atau Debian 12) memakai `install-license-server.sh` dan `install.sh` (baik online maupun offline, `amd64` maupun `arm64`). Untuk pemasangan baru, gunakan `../10-Instalasi-MDM/Linux/20-Instalasi-MDM-Linux.md` atau `../20-License-Server/Linux/41-Instalasi-License-Server-Linux.md`.
- **Cadangan wajib:** (1) Paket Pemulihan Terenkripsi License Server yang disimpan *offline* beserta frasa sandinya, (2) cadangan terenkripsi License Server (`install-license-server.sh backup`), dan (3) arsip `/var/lib/cendoryx/backups` serta `/etc/cendoryx` dari MDM. Salin semua ke luar server.
- **Berapa layanan yang berhenti:** **1 layanan utama per server** berhenti sementara saat pembaruan dijalankan: `cendoryx-license-server` pada License Server, lalu `cendoryx` pada MDM (database PostgreSQL tetap menyala untuk menjalankan migrasi).
- **Titik di mana masih bisa mundur:** Selama MDM belum dinaikkan ke 0.3.0, rollback cukup mengembalikan snapshot License Server. Setelah MDM 0.3.0 terhubung ke License Server 0.3.0 (konversi v2 ke v3), kembali bersih ke 0.2.9 mengharuskan *restore* cadangan pra-update di **kedua sisi** (License Server dan MDM).

> **Prasyarat lisensi:** sebelum menaikkan MDM, baca [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md). *Check-in* pertama MDM 0.3.0 mengonversi lisensi v2 ke v3 dan **menghanguskan sisa masa tenggang v2**. Periksa instalasi berstatus *Masa tenggang* terlebih dahulu.

Catatan status uji: prosedur pembaruan Linux **0.2.9 ke 0.3.0** di bawah **belum diuji di mesin Linux nyata atau VM**.

## 1. Prasyarat

- Ubuntu 22.04/24.04 atau Debian 12 (systemd) dengan akses `sudo`.
- **Online:** akses ke repositori paket OS. **Offline:** gunakan arsip `-offline.tar.gz` yang sudah menyertakan paket `.deb` untuk distro Anda.
- Arsitektur server cocok dengan arsip (`uname -m`: `x86_64` berarti `amd64`, `aarch64` berarti `arm64`).
- Ruang disk mencukupi (minimal 2 kali ukuran folder data + database), ditambah minimal **2,4 GB ruang kosong** pada partisi `/var/lib/cendoryx` untuk snapshot `maps-cache` peta Indonesia.
- PostgreSQL 16 aktif dan perintah `psql`, `pg_dump`, serta `pg_restore` tersedia.
- **Urutan wajib:** **License Server dulu, lalu MDM.**
- **Jangan pernah memakai `--purge`** pada server produksi.

## 2. Cek kondisi awal (0.2.9)

Periksa License Server:

```bash
sudo systemctl status cendoryx-license-server --no-pager
curl -fsS http://127.0.0.1:18800/readyz
curl -fsS http://127.0.0.1:18800/v1/version
```

Periksa MDM:

```bash
sudo systemctl status cendoryx --no-pager
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version
sudo grep CENDORYX_LISTEN_ADDR /etc/cendoryx/cendoryx.conf
curl -fsS http://127.0.0.1:8080/v1/license | head -c 400
```

Catat versi saat ini, `key_id`, dan `state` lisensi (perhatikan bila masih `grace`).

## 3. Cocokkan SHA-256 paket 0.3.0

Berkas `SHA256SUMS.txt` berada di folder akar `01-INSTALLER/` dengan jalur relatif seperti `*License-Server/Linux/...` dan `*MDM-Server/Linux/...`. Pindah ke folder `01-INSTALLER/` terlebih dahulu, lalu periksa baris arsip yang Anda pakai (ganti `amd64` dan `online` sesuai varian Anda):

```bash
cd /jalur/ke/paket-0.3.0/01-INSTALLER
grep 'cendoryx-license-server-0.3.0-linux-amd64-online.tar.gz' SHA256SUMS.txt | sha256sum -c -
grep 'cendoryx-0.3.0-linux-amd64-online.tar.gz' SHA256SUMS.txt | sha256sum -c -
```

Keluaran yang benar menampilkan `: OK` untuk masing-masing berkas. Untuk verifikasi tanda tangan manifest `r1`, ikuti `../80-Verifikasi/71-Memverifikasi-Paket.md`.

## 4. Buat cadangan wajib sebelum mulai

### 4a. License Server

1. Pastikan **Paket Pemulihan Terenkripsi** License Server beserta frasa sandinya tersimpan di luar server.
2. Siapkan berkas frasa sandi (minimal 12 karakter) dengan izin `0600` (aman diulang dan **tidak** menimpa berkas yang sudah ada), lalu buat cadangan terenkripsi dari folder installer License Server:

```bash
sudo bash -c 'f=/root/ls-passphrase.txt; if [ -e "$f" ]; then echo "BERKAS SUDAH ADA: $f — tidak ditimpa"; else umask 077; read -r -s -p "Frasa sandi backup LS (min 12 karakter): " p; echo; [ "${#p}" -ge 12 ] || { echo "Minimal 12 karakter"; exit 1; }; printf "%s\n" "$p" > "$f"; chmod 600 "$f"; fi'
sudo bash install-license-server.sh backup --passphrase-file /root/ls-passphrase.txt
```

Hasil cadangan berada di `/var/lib/cendoryx-license-server/backups/cendoryx-license-manual-<ts>.tar.gz`. Salin ke penyimpanan di luar server.

### 4b. MDM

```bash
sudo install -d -m 0700 /var/backups/cendoryx
sudo tar -C /var/lib/cendoryx -czf /var/backups/cendoryx/backups-$(date -u +%Y%m%dT%H%M%SZ).tar.gz backups
sudo cp -a /etc/cendoryx /var/backups/cendoryx/etc-cendoryx-$(date -u +%Y%m%dT%H%M%SZ)
```

*(Saat `install.sh upgrade` berjalan, skrip juga membuat `/var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts>.tar.gz` otomatis tanpa menyertakan paket peta.)* Salin isi `/var/backups/cendoryx/` ke luar server.

## 5. Langkah pembaruan berurutan

Ekstrak arsip **0.3.0** ke folder baru (jangan menimpa folder ekstrak 0.2.9).

### 5a. Langkah 1 — Perbarui License Server lebih dulu

Contoh di bawah untuk **online amd64** (ganti nama berkas ke `-offline.tar.gz` atau `-arm64-` bila memakai varian tersebut):

```bash
tar -xzf cendoryx-license-server-0.3.0-linux-amd64-online.tar.gz
cd cendoryx-license-server-0.3.0-linux-amd64-online
sudo bash install-license-server.sh upgrade
```

Skrip membuat snapshot lokal `/var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-<ts>.local.tar.gz` saat pembaruan berjalan tanpa mengubah kunci otoritas `k1`, menghentikan layanan, menyimpan biner lama (`*.old`), memasang biner `0.3.0`, menjalankan migrasi `0015`, menyalakan layanan, dan menunggu `/readyz` selama 60 detik (bila gagal, biner lama dikembalikan otomatis).

Tepat setelah pembaruan 0.3.0 selesai, catat nama persis snapshot pra-upgrade yang baru dibuat itu (akan dibutuhkan bila kelak harus *rollback*):

```bash
sudo sh -c 'ls -1t /var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-*.local.tar.gz | head -n 1'
```

Verifikasi License Server:

```bash
sudo systemctl status cendoryx-license-server --no-pager
curl -fsS http://127.0.0.1:18800/readyz
curl -fsS http://127.0.0.1:18800/v1/version
sudo journalctl -u cendoryx-license-server -n 50 --no-pager
```

Pastikan `/v1/version` mengembalikan `0.3.0`. Masuk ke UI License Server, buka menu **Keamanan**, dan pastikan sidik jari kunci otoritas tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`.

### 5b. Langkah 2 — Perbarui MDM ke 0.3.0

Jalankan langkah ini **hanya setelah** License Server 0.3.0 sehat pada langkah 5a.

```bash
tar -xzf cendoryx-0.3.0-linux-amd64-online.tar.gz
cd cendoryx-0.3.0-linux-amd64-online
sudo bash install.sh upgrade
```

Skrip membuat cadangan pra-upgrade `/var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts>.tar.gz` saat pembaruan berjalan, menghentikan `cendoryx`, menyimpan biner lama (`*.old`), memasang biner `0.3.0`, mempertahankan `/var/lib/cendoryx/maps`, menjalankan migrasi `0067` dan `0068`, menyalakan layanan, dan menunggu `/readyz` selama 60 detik.

Tepat setelah pembaruan 0.3.0 selesai, catat nama persis cadangan pra-upgrade yang baru dibuat itu (akan dibutuhkan bila kelak harus *rollback*):

```bash
sudo sh -c 'ls -1t /var/lib/cendoryx/backups/cendoryx-pre-upgrade-*.tar.gz | head -n 1'
```

Verifikasi MDM:

```bash
sudo systemctl status cendoryx --no-pager
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version
sudo journalctl -u cendoryx -n 50 --no-pager
```

### 5c. Langkah 3 — Periksa lisensi dan klik Periksa sekarang

1. Buka dashboard MDM → **Pengaturan → Lisensi**, lalu klik **Periksa sekarang**.
2. Pastikan `GET /v1/license` menampilkan `format_version: 3`, `set_sequence >= 1`, `key_id: "k1"`, dan jumlah *seat*/edisi sesuai sebelum pembaruan (bila v2 belum kedaluwarsa).
3. Jika status menjadi **Kedaluwarsa** dengan pemberitahuan konversi, perpanjang paket `base` di License Server lalu klik **Periksa sekarang** (lihat [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md)).
4. Pastikan di License Server status penyaluran instalasi terbaca **Terpasang di MDM**.

### 5d. Langkah 4 — Verifikasi peta Indonesia di latar belakang

- **Peta tidak perlu dipasang ulang.** Folder `/var/lib/cendoryx/maps` dipertahankan.
- Saat `cendoryx` menyala, verifikasi peta berjalan di latar belakang dan menulis snapshot ke `/var/lib/cendoryx/data/maps-cache` (butuh ruang kosong **≥ 2,4 GB** pada `/var/lib/cendoryx`).
- Pantau log dengan:

```bash
sudo journalctl -u cendoryx | grep "map package verification"
```

Jika macet lebih dari 30 menit atau berubah menjadi `invalid`, siapkan output `GET /v1/maps/config`, baris log di atas, `df -h /var/lib/cendoryx`, isi `/var/lib/cendoryx/data/maps-cache`, dan `/var/lib/cendoryx/maps/manifest.json` untuk tim dukungan.

## 6. Alternatif lewat dashboard

Jika layanan `cendoryx-updater.service` aktif, Anda dapat memperbarui MDM lewat dashboard (**Pengaturan instalasi → Pembaruan**); lihat [63-Update-dari-Web.md](63-Update-dari-Web.md). License Server tetap harus diperbarui lebih dulu.

## 7. Rollback dan pemulihan

- **Otomatis:** jika `/readyz` tidak siap dalam 60 detik, skrip mengembalikan biner `*.old`, tetapi migrasi database (`0015`, `0067`, `0068`) tidak ikut dibatalkan.
- **Kembali bersih ke 0.2.9:** perintah `restore` selalu menjalankan ulang migrasi milik program yang sedang terpasang, sedangkan menjalankan `install*.sh upgrade` 0.2.9 akan membuat *snapshot* baru berisi data 0.3.0. **Gunakan nama persis kedua berkas cadangan/snapshot pra-upgrade yang Anda catat tepat setelah upgrade 0.3.0 selesai pada langkah 5a dan 5b — jangan memilih berkas "terbaru".** Setelah itu, **pasang ulang program 0.2.9 terlebih dahulu (tanpa `--purge`), baru jalankan `restore` memakai cadangan pra-upgrade tersebut di kedua sisi** (dirangkai dengan `&&` agar `restore` tidak jalan jika pemasangan 0.2.9 gagal):

```bash
# 0. Isi nama persis cadangan/snapshot yang dicatat tepat setelah langkah 5a dan 5b (bukan yang terbaru nanti!)
LS_BK="/var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-<ts-pra-030>.local.tar.gz"
MDM_BK="/var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts-pra-030>.tar.gz"

# 1. License Server: ekstrak paket 0.2.9, pasang ulang program 0.2.9 tanpa --purge, lalu restore
cd /jalur/paket-license-server-0.2.9 \
  && sudo bash install-license-server.sh upgrade --unattended \
  && sudo bash install-license-server.sh restore "$LS_BK" --use-local-conf

# 2. MDM: ekstrak paket 0.2.9, pasang ulang program 0.2.9 tanpa --purge, lalu restore
#    (tambahkan --passphrase-file /root/backup-passphrase.txt bila konfigurasi terenkripsi)
cd /jalur/paket-mdm-0.2.9 \
  && sudo bash install.sh upgrade --unattended \
  && sudo bash install.sh restore "$MDM_BK"
```

Langkah *rollback* 0.3.0 ke 0.2.9 di atas **belum diuji di mesin Linux nyata**. Rincian batas rollback lisensi bertumpuk dan prosedur lengkap ada di `../00-Panduan/91-Rollback-dan-Pemulihan.md` dan [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md).

## 8. Masalah umum

| Gejala | Penyebab | Tindakan |
|---|---|---|
| `no installation found (...cendoryx.conf missing)` | Belum pernah dipasang sebelumnya | Gunakan `install.sh`, bukan `upgrade` |
| `the package is incomplete` | Ekstraksi arsip tidak lengkap | Ekstrak ulang tarball |
| `run as root` | Perintah dijalankan tanpa `sudo` | Tambahkan `sudo bash ...` |
| `rolling the binaries back` | Versi baru belum siap dalam 60 detik | Periksa `journalctl -u cendoryx`; lakukan restore cadangan bila DB sudah berubah |
| Peta berubah `invalid` | `/var/lib/cendoryx` kurang dari 2,4 GB kosong | Kosongkan minimal 2,4 GB lalu `sudo systemctl restart cendoryx` |
| Lisensi ditolak | License Server sempat dihapus bersih (`--purge`) | Pulihkan Paket Pemulihan `k1` (`53e39545...`) lewat **Opsi B: Pulihkan dari Paket Pemulihan Lama (DR)** |
