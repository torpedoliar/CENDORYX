# Update Linux ke Cendoryx 0.6.0 (dari 0.5.0, 0.4.0, 0.3.0, atau 0.2.9)

> **PENTING:** HP di grup **tanpa kebijakan** bebas dari aturan lama begitu server MDM diperbarui. Periksa grup sebelum update (`../00-Panduan/95-Mengelola-HP-Sehari-hari.md`).

- **Apakah saya perlu dokumen ini?** Ya, jika License Server atau MDM Anda (**0.5.0**, **0.4.0**, **0.3.0**, atau **0.2.9**) dipasang di Linux (Ubuntu 22.04/24.04 atau Debian 12) memakai `install-license-server.sh` dan `install.sh`. Untuk pembaruan lewat dashboard tanpa terminal, buka [63-Update-dari-Web.md](63-Update-dari-Web.md). Untuk pemasangan baru, gunakan `../10-Instalasi-MDM/Linux/20-Instalasi-MDM-Linux.md` atau `../20-License-Server/Linux/41-Instalasi-License-Server-Linux.md`.
- **Cadangan wajib:** (1) Paket Pemulihan Terenkripsi License Server yang disimpan di luar server beserta frasa sandinya, (2) cadangan License Server (`install-license-server.sh backup`), dan (3) arsip `/var/lib/cendoryx/backups` serta `/etc/cendoryx` dari MDM. Salin semua ke luar server.
- **Ruang kosong wajib saat naik dari 0.5.0 atau 0.4.0:** minimal **5 GB**. Jangan mematikan komputer server selama pembaruan berjalan.
- **Berapa layanan yang berhenti:** **1 layanan utama per server** berhenti sementara: `cendoryx-license-server`, lalu `cendoryx` (database tetap menyala).
- **Titik di mana masih bisa mundur:** Lihat bagian 7. Dari 0.2.9, setelah MDM 0.6.0 memeriksa ke License Server 0.6.0, lisensi berformat v3 dan kembali ke 0.2.9 memerlukan pemulihan cadangan di **kedua sisi**.

> **Versi asal 0.2.9?** Baca dulu [Migrasi-Lisensi-0.6.0.md](Migrasi-Lisensi-0.6.0.md): sisa masa tenggang lisensi lama hangus saat konversi. Versi asal 0.3.0 ke atas tidak terdampak.

> **MDM di Linux: pakai paket 0.6.0.** Installer MDM 0.2.9 dan 0.3.0 tidak bisa memasang atau memperbarui server dengan benar. Bila pemeriksaan MDM di bagian 2 gagal karena percobaan lama, lanjutkan saja dengan paket 0.6.0; lihat juga `../10-Instalasi-MDM/Linux/20-Instalasi-MDM-Linux.md` bagian 8.

Catatan status uji 0.6.0: mesin pembaru 0.6.0 sudah diuji di kontainer systemd offline (Ubuntu 24.04 dan Debian 12) lewat berkas API; paket rilis 0.6.0 sudah dibangun (tarball `amd64`/`arm64` online/offline terverifikasi manifest `r1`), tetapi pemasangan dan pembaruan paket akhir ini belum diuji. **Catatan penting:** bila pembaruan 0.5.0 ke 0.6.0 terputus listrik, lihat bagian penyedia di [63-Update-dari-Web.md](63-Update-dari-Web.md). Tidak diuji: `arm64`, paket Linux `online`, layar empat langkah di peramban nyata, pembaruan daring dari daftar rilis License Server, reboot server fisik, dan lisensi resmi. Rincian: [Temuan-Update-0.6.0.md](Temuan-Update-0.6.0.md).

## 1. Prasyarat

- Ubuntu 22.04/24.04 atau Debian 12 (systemd) dengan akses `sudo`.
- **Online:** akses ke repositori paket OS. **Offline:** gunakan arsip `-offline.tar.gz` yang sudah menyertakan paket `.deb` untuk distro Anda.
- Arsitektur server cocok dengan arsip (`uname -m`: `x86_64` berarti `amd64`, `aarch64` berarti `arm64`).
- Ruang disk mencukupi (minimal **5 GB ruang kosong** untuk lompatan dari 0.5.0/0.4.0 ke 0.6.0, dan pastikan volume PostgreSQL bila terpisah juga longgar).
- PostgreSQL 16 aktif dan perintah `psql`, `pg_dump`, serta `pg_restore` tersedia.
- **Urutan wajib:** **License Server dulu, lalu MDM.**
- **Jangan pernah memakai `--purge`** pada server produksi.

## 2. Cek kondisi awal (versi lama)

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
```

Setelah itu buka dashboard MDM, pilih **Pengaturan**, lalu **Lisensi**. Catat versi saat ini, status lisensi (perhatikan bila **Masa tenggang**), **Pemakaian jatah perangkat**, **Edisi**, dan **Masa berlaku**.

## 3. Cocokkan SHA-256 paket 0.6.0

Berkas `SHA256SUMS.txt` berada di folder akar `01-INSTALLER/` dengan jalur relatif seperti `*License-Server/Linux/...` dan `*MDM-Server/Linux/...`. Pindah ke folder `01-INSTALLER/` terlebih dahulu, lalu periksa baris arsip yang Anda pakai (ganti `amd64` dan `online` sesuai varian Anda):

```bash
cd /jalur/ke/paket-0.6.0/01-INSTALLER
grep 'cendoryx-license-server-0.6.0-linux-amd64-online.tar.gz' SHA256SUMS.txt | sha256sum -c -
grep 'cendoryx-0.6.0-linux-amd64-online.tar.gz' SHA256SUMS.txt | sha256sum -c -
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

Ekstrak arsip **0.6.0** ke folder baru (jangan menimpa folder ekstrak versi lama, karena dipakai bila perlu mundur).

### 5a. Langkah 1 — Perbarui License Server lebih dulu

Contoh di bawah untuk **online amd64** (ganti nama berkas ke `-offline.tar.gz` atau `-arm64-` bila memakai varian tersebut):

```bash
tar -xzf cendoryx-license-server-0.6.0-linux-amd64-online.tar.gz
cd cendoryx-license-server-0.6.0-linux-amd64-online
sudo bash install-license-server.sh upgrade
```

Skrip membuat snapshot lokal `/var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-<ts>.local.tar.gz` saat pembaruan berjalan tanpa mengubah kunci otoritas `k1`, menghentikan layanan, menyimpan biner lama (`*.old`), memasang program `0.6.0`, menjalankan perubahan database (sejak 0.5.0: `0017`; dari 0.4.0 juga `0016`; dari 0.2.9 juga `0015`), menyalakan layanan, dan menunggu `/readyz` selama 60 detik (bila gagal, biner lama dikembalikan otomatis).

Tepat setelah pembaruan 0.6.0 selesai, catat nama persis snapshot pra-upgrade yang baru dibuat itu (akan dibutuhkan bila kelak harus *rollback*):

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

Pastikan `/v1/version` mengembalikan `0.6.0`. Masuk ke License Server, buka **Pengaturan**, **Keamanan**, dan pastikan **Sidik jari server lisensi** tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`. Isi **Kontak bantuan: nama** dan **Kontak bantuan: telepon** di formulir pelanggan agar tampil di layar pembaruan MDM mereka.

### 5b. Langkah 2 — Perbarui MDM ke 0.6.0

Jalankan langkah ini **hanya setelah** License Server 0.6.0 sehat pada langkah 5a.

```bash
tar -xzf cendoryx-0.6.0-linux-amd64-online.tar.gz
cd cendoryx-0.6.0-linux-amd64-online
sudo bash install.sh upgrade
```

Skrip membuat cadangan pra-upgrade `/var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts>.tar.gz` saat pembaruan berjalan, menghentikan `cendoryx`, menyimpan biner lama (`*.old`), memasang program `0.6.0`, mempertahankan `/var/lib/cendoryx/maps`, menjalankan perubahan database (sejak 0.5.0: `0073`; dari 0.4.0 ikut `0070`–`0072`; dari 0.3.0 ditambah `0069`), menyalakan layanan, dan menunggu `/readyz` selama 60 detik.

Tepat setelah pembaruan 0.6.0 selesai, catat nama persis cadangan pra-upgrade yang baru dibuat itu (akan dibutuhkan bila kelak harus *rollback*):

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

### 5c. Langkah 3 — Periksa lisensi

1. Buka dashboard MDM, pilih **Pengaturan**, lalu **Lisensi**, dan klik **Periksa sekarang**.
2. Pastikan jatah dan edisi sama seperti sebelum pembaruan, dan tabel **Paket terpasang** muncul di layar yang sama (tanda lisensi sudah memakai format paket yang baru).
3. Jika status menjadi **Kedaluwarsa** dengan pemberitahuan konversi, perpanjang paket **Utama** di License Server lalu klik **Periksa sekarang** (lihat [Migrasi-Lisensi-0.6.0.md](Migrasi-Lisensi-0.6.0.md)).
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

Jika layanan `cendoryx-updater.service` aktif, Anda dapat memperbarui MDM lewat dashboard lama (menu **Pengaturan**, kartu **Pengaturan instalasi**, **Pembaruan**); lihat [63-Update-dari-Web.md](63-Update-dari-Web.md). License Server tetap harus diperbarui lebih dulu.

**Penting untuk Linux (bila pembaruan 0.4.0 ke 0.5.0 lewat dashboard gagal, atau tepat sesudah menekan Rollback ke 0.4.0):** backup di 0.4.0 berhenti bekerja karena izin folder `updater-backups` masih milik `root` (`permission denied`). **Langkah wajib:** jalankan `sudo chown -R cendoryx:cendoryx /var/lib/cendoryx`, lalu tekan **Backup sekarang** dan pastikan berstatus **Berhasil**. Sesudah pembaruan ke 0.5.0 berhasil, 0.5.0 memulihkan izinnya sendiri (sudah terbukti pada paket 0.5.0 di Ubuntu 24.04). Server 0.4.0 yang pernah memakai pembaruan lewat dashboard sebaiknya diperiksa backup terakhirnya.

## 7. Rollback dan pemulihan

**Pastikan versi asal Anda terlebih dahulu** (`0.4.0`, `0.3.0`, atau `0.2.9`) sebelum memilih paket yang akan dipasang ulang.

- **Otomatis:** jika `/readyz` tidak siap dalam 60 detik, skrip mengembalikan program lama (`*.old`). Perubahan database tidak ikut dibatalkan.
- **Manual:** pasang program versi asal **dulu** (tanpa `--purge`), baru jalankan `restore` memakai cadangan yang dibuat **sebelum** pembaruan. Pakai nama persis yang Anda catat pada langkah 5a dan 5b; **jangan** memilih berkas "terbaru", karena memasang ulang program lama bisa membuat cadangan baru berisi data 0.5.0. Data yang masuk sesudah cadangan dibuat akan hilang.

### Jalur utama: kembali ke 0.4.0 (asal 0.4.0)

Perintah dirangkai dengan `&&` agar `restore` tidak jalan bila pemasangan program lama gagal. Saat `restore` berjalan di terminal, layar menanyakan port (misalnya `license server port [18800]:`) dan IP proxy. Tekan **Enter** bila nilainya sama, atau ketik nilai yang benar. **Jangan menutup terminal di tengah pertanyaan itu**, karena layanan License Server akan tertinggal dalam keadaan mati (`inactive`) sampai Anda menjalankannya ulang.

```bash
# License Server: isi nama persis snapshot pra-upgrade dari langkah 5a (bukan yang terbaru nanti!)
LS_BK="/var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-<ts-pra-050>.local.tar.gz"
cd /jalur/paket-license-server-0.4.0 \
  && sudo bash install-license-server.sh upgrade --unattended \
  && sudo bash install-license-server.sh restore "$LS_BK" --use-local-conf

# MDM: installer Linux 0.4.0 sudah diperbaiki; isi nama persis cadangan dari langkah 5b
MDM_BK="/var/lib/cendoryx/backups/cendoryx-pre-upgrade-<ts-pra-050>.tar.gz"
cd /jalur/paket-cendoryx-0.4.0 \
  && sudo bash install.sh upgrade \
  && sudo bash install.sh restore "$MDM_BK"
# bila cendoryx.conf disegel dengan frasa sandi, tambahkan: --passphrase-file /root/backup-passphrase.txt
```

### Kembali ke 0.3.0 atau 0.2.9

**MDM Linux tidak diturunkan dengan installer 0.3.0 atau 0.2.9.** Installer MDM 0.2.9 dan 0.3.0 bermasalah, jadi jangan menjalankannya pada server MDM. Bila MDM asal `0.3.0` atau `0.2.9` harus mundur, hentikan di sini dan hubungi vendor.

Untuk **License Server** kembali ke `0.3.0` (atau ganti `0.3.0` menjadi `0.2.9` bila itu versi asal Anda; dari `0.2.9`, MDM juga wajib dipulihkan ke `0.2.9`):

```bash
# 0. Isi nama persis cadangan yang dicatat tepat setelah langkah 5a (bukan yang terbaru nanti!)
LS_BK="/var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-<ts-pra-050>.local.tar.gz"

# 1. License Server: pasang program lama tanpa --purge, lalu restore
cd /jalur/paket-license-server-0.3.0 \
  && sudo bash install-license-server.sh upgrade --unattended \
  && sudo bash install-license-server.sh restore "$LS_BK" --use-local-conf
```

Status uji rollback License Server: rollback dashboard 0.6.1→0.6.0 dan 0.6.0→0.5.0 lulus pada uji mesin pembaru Linux offline; rollback paket rilis 0.6.0 **belum diuji**. Rincian: `../00-Panduan/91-Rollback-dan-Pemulihan.md` dan [Migrasi-Lisensi-0.6.0.md](Migrasi-Lisensi-0.6.0.md).

## 8. Masalah umum

| Gejala | Penyebab | Tindakan |
|---|---|---|
| `no installation found (...cendoryx.conf missing)` | Belum pernah dipasang sebelumnya | Gunakan `install.sh`, bukan `upgrade` |
| `the package is incomplete` | Ekstraksi arsip tidak lengkap | Ekstrak ulang tarball |
| `run as root` | Perintah dijalankan tanpa `sudo` | Tambahkan `sudo bash ...` |
| `rolling the binaries back` | Versi baru belum siap dalam 60 detik | Periksa `journalctl -u cendoryx`; lakukan restore cadangan bila DB sudah berubah |
| Peta berubah `invalid` | `/var/lib/cendoryx` kurang dari 2,4 GB kosong | Kosongkan minimal 2,4 GB lalu `sudo systemctl restart cendoryx` |
| Lisensi ditolak | License Server sempat dihapus bersih (`--purge`) | Pulihkan Paket Pemulihan `k1` (`53e39545...`) lewat wizard awal, **Sudah punya paket pemulihan lama? Pulihkan di sini** |
