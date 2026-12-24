# Instalasi Cendoryx di Linux

Ubuntu 22.04/24.04 dan Debian 12 didukung. Keluarga RHEL (dnf) best effort. Butuh systemd.

Untuk panduan end-to-end mulai dari instalasi hingga pendaftaran perangkat pertama, lihat [`docs/quick-start-id.md`](../../docs/quick-start-id.md). Tersedia juga contoh konfigurasi reverse proxy Caddy di [`deploy/caddy/Caddyfile.example`](../caddy/Caddyfile.example).

Tersedia dua varian paket:

- **Online** (`-online`, lebih kecil): memasang PostgreSQL dari repositori distro (`apt`/`dnf`)
  dan menerima pembaruan keamanan PostgreSQL lewat `apt upgrade` / `dnf upgrade`.
- **Offline** (`-offline`, tanpa akses internet): menyertakan paket `.deb` PostgreSQL 16 beserta
  dependensi dan `SHA256SUMS` untuk Ubuntu 22.04, Ubuntu 24.04, dan Debian 12 di `debs/<distro>/`.
  `install.sh` memverifikasi checksum lalu memasang folder yang cocok dengan `/etc/os-release`
  tanpa jaringan; repositori online hanya dipakai sebagai cadangan bila OS tidak ada di bundel.
  Pembaruan keamanan PostgreSQL pada varian offline mengikuti rilis paket Cendoryx berikutnya.

## Membuat paket

Di mesin build (Windows, butuh Go, pnpm, tar; `-Offline` juga butuh Docker Desktop dan internet
saat build untuk mengunduh `.deb` PostgreSQL 16 ke cache):

```powershell
$env:CENDORYX_EMBEDDED_LICENSE_KEYS = 'k1:<base64-ed25519-pub>'
pwsh -File deploy/build-release.ps1 -Version 0.2.0
# hasil: release/cendoryx-0.2.0-linux-amd64-online.tar.gz dan ...-linux-arm64-online.tar.gz

pwsh -File deploy/build-release.ps1 -Version 0.2.0 -Offline
# hasil: release/cendoryx-0.2.0-linux-amd64-offline.tar.gz dan ...-linux-arm64-offline.tar.gz
```

`CENDORYX_EMBEDDED_LICENSE_KEYS` wajib diisi dan valid (`<key_id>:<base64>` 32-byte Ed25519, dipisah koma untuk rotasi kunci) baik untuk paket `-online` maupun `-offline`. Untuk build dev/uji internal tanpa kunci tertanam, gunakan flag eksplisit `-AllowDevWithoutLicenseKeys` (jangan pernah dikirim ke pelanggan).

Paket berisi `cendoryx` (dashboard sudah ter-embed), `cendoryx-admin` (hanya `license activate`, tanpa `keygen`/`issue`), `cendoryx-updater`,
`install.sh`, `migrate.sh`, `migrations/`, `app-role.sql`, `VERSION`, dan `VARIANT`
(ditambah `debs/<distro>/` pada varian offline). Tool internal `server/cmd/license-dev` tidak pernah dikemas ke tarball rilis.

## Instal

```bash
tar xzf cendoryx-0.2.0-linux-amd64-offline.tar.gz && cd cendoryx-0.2.0-linux-amd64-offline
sudo bash install.sh                                   # menanyakan port dan IP proxy
sudo bash install.sh --unattended --proxy-ip 10.0.0.2 --dashboard-port 8080 --agent-port 8443
```

**Port dipilih saat instal.** Installer menanyakan port dashboard, port perangkat, dan IP reverse
proxy. Port apa pun yang bebas bisa dipakai, dan semuanya mengikuti pilihan itu: file bootstrap,
aturan firewall, dan alamat yang dicetak di akhir. Jawaban dicek dulu:

- port yang sudah dipakai program lain ditolak, lengkap dengan saran port yang bebas;
- port di bawah `net.ipv4.ip_unprivileged_port_start` (biasanya 1024) ditolak karena service
  berjalan tanpa hak root;
- port 5432 (PostgreSQL), dua port yang sama, dan IP proxy yang bukan IPv4 juga ditolak.

Bila default (8080/8443) tidak bisa dipakai, pertanyaan langsung menawarkan port yang bebas. Dengan
`--unattended`, pengaturan yang tidak bisa dipakai menghentikan installer dengan alasannya sebelum
apa pun diubah. Installer yang dijalankan lagi tanpa opsi memakai port di file bootstrap dan IP
proxy yang diingat di `/etc/cendoryx/installer.conf`; opsi yang diberikan mengubahnya (file
bootstrap dan firewall ikut, aturan lama dihapus). Reverse proxy harus diarahkan ke port ini.

Installer memasang PostgreSQL, membuat database `cendoryx` dan role runtime `cendoryx_app`
(kata sandi acak), menjalankan migrasi sebagai `postgres` lewat peer auth, menulis file bootstrap
`/etc/cendoryx/cendoryx.conf` (0640 `root:cendoryx`, berisi URL DB, kedua listener, data dir
`/var/lib/cendoryx`, master key), memasang service `cendoryx` dan timer retensi harian, lalu
membuka kedua port hanya untuk IP proxy (ufw atau firewalld). Kode setup sekali pakai ada di
`/var/lib/cendoryx/setup-code.txt` (0600); installer hanya menunjuk file itu, tidak mencetak
nilainya. Baca sebagai root (`sudo cat /var/lib/cendoryx/setup-code.txt`), lalu buka dashboard
dan jalankan wizard setup.

Paket basemap (peta) disimpan di `/var/lib/cendoryx/maps`, di dalam data dir tetapi
dikecualikan dari arsip `data.tar.gz`. Paket dipertahankan saat `upgrade`, saat `restore`,
dan saat `uninstall` tanpa `--purge`; `uninstall --purge` menghapusnya bersama data dir.
Lokasinya ditulis sebagai `CENDORYX_MAP_DIR` di `/etc/cendoryx/cendoryx.conf`; ubah dengan
`MAP_DIR=/path` saat memasang bila ingin lokasi lain.

Opsi: `--dashboard-port N`, `--agent-port N`, `--proxy-ip A`, `--dashboard-https` (dashboard
diakses lewat https; menulis `CENDORYX_COOKIE_SECURE=1`), `--unattended`, `--purge`
(untuk `uninstall`) (`--listen host:port` tetap diterima). Untuk `restore` arsip terenkripsi
(`cendoryx.conf.enc`), gunakan prompt interaktif atau variabel lingkungan
`CENDORYX_BACKUP_PASSPHRASE` (hindari menempatkan frasa sandi di argumen CLI).

## Paket peta (basemap) otomatis

Peta tidak ada di tarball. `install.sh` (install dan upgrade, online/offline, amd64/arm64) memasangnya sekali bila menemukannya: `--maps <folder>` atau `MAPS_SRC=<folder>`, kalau tidak, otomatis dicari di folder paket, induknya, folder kerja, dan `/opt/Peta` (`Peta-Indonesia/package`, lalu `peta/package`). Manifest dan SHA-256 diverifikasi, disalin ke staging, diverifikasi ulang, lalu `mv` atomik ke `MAP_DIR`; layanan dihentikan hanya saat swap. Paket valid yang sama/lebih baru dilewati. Peta hilang/rusak hanya memberi peringatan. `CENDORYX_MAP_PUBLIC_KEY` ditulis dari kunci yang dibawa installer bila belum ada. Untuk memasang belakangan: `sudo bash install-maps.sh /media/peta/package`.

### Firewall & Reverse Proxy (`:8080` vs `:8443`)

- **Dashboard (`--dashboard-port`, default `8080`):** dibungkus HTTPS oleh reverse proxy (lihat
  [`deploy/caddy/Caddyfile.example`](../caddy/Caddyfile.example)). Hanya izinkan dari IP proxy
  (atau loopback bila proxy berada di host yang sama).
- **Jalur agen (`--agent-port`, default `8443`):** memakai TLS + mTLS + SPKI pin di proses Go
  `cendoryx`; **jangan** diterminasi TLS-nya oleh reverse proxy. Bila `--proxy-ip` diisi,
  `install.sh` membatasi `:8080` dan `:8443` di `ufw`/`firewalld` hanya dari IP proxy tersebut
  (cocok untuk topologi stream proxy L4 passthrough). Jika perangkat terhubung langsung ke `:8443`
  tanpa melalui proxy L4, tambahkan rule firewall untuk mengizinkan `:8443/tcp` dari subnet perangkat:

  ```bash
  # Ubuntu / Debian (ufw):
  sudo ufw allow from <SUBNET_PERANGKAT> to any port 8443 proto tcp

  # RHEL / Fedora / Rocky (firewalld):
  sudo firewall-cmd --permanent --add-rich-rule='rule family="ipv4" source address="<SUBNET_PERANGKAT>" port port="8443" protocol="tcp" accept'
  sudo firewall-cmd --reload
  ```

## Upgrade, restore, uninstall

```bash
sudo bash install.sh upgrade                    # backup dulu, ganti binary, migrasi, cek /readyz
                                                # (port dan proxy tetap, kecuali diberi opsi)
sudo bash install.sh restore <backup.tar.gz>    # DB + data dir (CA, APK) + file bootstrap
                                                # (meminta frasa sandi interaktif bila cendoryx.conf.enc ada,
                                                #  atau baca CENDORYX_BACKUP_PASSPHRASE dari environment)
sudo bash install.sh uninstall                  # data dan database disimpan
sudo bash install.sh uninstall --purge          # hapus semuanya (ketik DELETE; tanpa terminal pakai --unattended)
```

Upgrade menyimpan backup di `/var/lib/cendoryx/backups/cendoryx-pre-upgrade-*.tar.gz` dan
binary lama sebagai `*.old`. Bila versi baru tidak siap dalam 60 detik, binary lama dipulihkan
otomatis. Migrasi bersifat expand-only, jadi binary lama tetap jalan di skema baru; restore
backup bila tetap perlu kembali penuh.

> **PERINGATAN BACKUP OFF-HOST (KUNCI MASTER):**
> Setiap arsip backup (`/var/lib/cendoryx/backups/*.tar.gz`) berisi `db.dump`, `data.tar.gz`
> (kunci & sertifikat CA managed PKI, APK, katalog), serta `/etc/cendoryx/cendoryx.conf`
> (atau `cendoryx.conf.enc`) yang memuat **`CENDORYX_MASTER_KEY`**. Aktifkan
> **Frasa sandi enkripsi bootstrap** di **Pengaturan → Pengaturan instalasi → Backup**
> dan **salin arsip backup secara berkala ke penyimpanan di luar host (off-host)** yang aman.
> Tanpa salinan off-host dan kunci master, identitas CA perangkat dan rahasia instansi tidak
> dapat dipulihkan bila disk server rusak.

## Update dari Dashboard & Rollback

`install.sh` memasang service pendamping `cendoryx-updater.service` (konfigurasi di
`/etc/cendoryx/updater.conf`, loopback `127.0.0.1:18910`, token terpasang otomatis di
`/etc/cendoryx/cendoryx.conf`) sehingga pembaruan dapat dijalankan langsung dari Dashboard
(**Pengaturan instalasi → Pembaruan**):

- **1-klik online:** Pilih rilis yang memenuhi syarat pada daftar **Rilis tersedia** lalu klik
  **Update sekarang** (atau aktifkan **Jendela pembaruan terjadwal** untuk jam maintenance harian).
  `cendoryx-updater` memverifikasi tanda tangan Ed25519 dan SHA-256, membuat dump database di
  `/var/lib/cendoryx/updater-backups/pre-update-<ts>.dump`, mengganti binary dengan menyimpan
  `*.old`, menjalankan migrasi, dan memeriksa `/readyz` + `/v1/version`. Bila gagal, binary
  dan database dipulihkan otomatis (`rolled_back`).
- **Upload offline bundle (*air-gapped*):** Unduh bundle target `linux-amd64` atau `linux-arm64`
  dari License Server (`.tar.gz` bertanda tangan Ed25519), lalu unggah pada bagian **Unggah bundle
  pembaruan offline → Unggah & Terapkan**.
- **Self-update `cendoryx-updater`:** Setelah service `cendoryx` dinyatakan sehat pada versi
  baru, `cendoryx-updater` mengganti binary dirinya sendiri (menyimpan `cendoryx-updater.old`) lalu
  keluar dengan kode `3`; `systemd` (`Restart=always`) otomatis menyalakannya kembali dengan versi baru.
- **Rollback manual ke N-1:** Jika ditemukan masalah setelah update berhasil, klik tombol
  **Rollback ke v\<versi\>** di halaman **Pembaruan** untuk mengembalikan binary `*.old`
  dan me-restart service (migrasi database bersifat *expand-only* sehingga tidak dikembalikan).
- **Fallback CLI:** Jika Dashboard atau `cendoryx-updater` tidak dapat diakses, ekstrak paket
  rilis terbaru dan jalankan:

  ```bash
  sudo bash install.sh upgrade
  ```

## Uji di container

`pwsh -File deploy/linux/test/run.ps1` menjalankan semuanya: membuat paket, container Ubuntu 24.04
dengan systemd sebagai PID 1 (`deploy/linux/test/Dockerfile`) dan ufw aktif, instal interaktif
(jawaban lewat pipe: port terpakai, IP salah, dan port kembar harus ditolak), wizard setup dari host
(Chrome), lalu `deploy/linux/test/lifecycle.sh` (upgrade, rollback, port terpakai ditolak,
uninstall/instal ulang di port baru, purge, restore). Hasil: `release/linux-lifecycle-result.txt`.

Untuk menguji varian offline (`--network none`, cek pesan error distro tidak cocok, serta verifikasi
checksum dan pemasangan `.deb` PostgreSQL 16 di container `ubuntu:22.04` dan `debian:12` tanpa
jaringan):

```powershell
pwsh -File deploy/linux/test/run.ps1 -Variant offline
# hasil: release/linux-offline-result.txt
```

## Lisensi, Trust Anchor & Validasi Pra-Upgrade

Rilis produksi menanam public key authority vendor langsung ke dalam binary saat build (`CENDORYX_EMBEDDED_LICENSE_KEYS`). Pada binary rilis:

- `CENDORYX_LICENSE_PUBLIC_KEY` di `/etc/cendoryx/cendoryx.conf` **diabaikan** (tidak memperluas trust anchor dan tidak menggagalkan startup; server mencatat warning di log serta menandai `override_ignored: true` pada `GET /v1/license`). Jangan tambahkan `CENDORYX_LICENSE_PUBLIC_KEY` pada instalasi produksi.
- `cendoryx-admin license activate` hanya menerima lisensi yang terverifikasi oleh kunci tertanam (`-public` ditolak pada binary rilis), dan `cendoryx-admin` tidak lagi menyertakan `license keygen` atau `license issue`.
- Untuk pengujian lokal/dev tanpa kunci tertanam, gunakan tool internal di repo `server/cmd/license-dev` (`go run ./cmd/license-dev keygen|issue`) pada build dev saja.

### Validasi kepercayaan sebelum upgrade (existing deployments)

Sebelum melakukan `install.sh upgrade` dari versi lama:

1. Periksa `/etc/cendoryx/cendoryx.conf` apakah masih memuat override kustom:
   ```bash
   sudo grep -n '^CENDORYX_LICENSE_PUBLIC_KEY=' /etc/cendoryx/cendoryx.conf || true
   ```
2. Periksa lisensi aktif lewat `GET /v1/license` (atau tabel `instance_license` / `license` di PostgreSQL) untuk memastikan `format_version` (`v2`) dan `key_id` sesuai dengan authority key vendor yang tertanam pada paket rilis target. Jika instalasi memakai kunci dev/kustom atau lisensi `v1` lama, terbitkan dan aktifkan lisensi `v2` bertanda tangan authority vendor sebelum atau segera setelah upgrade, lalu hapus baris `CENDORYX_LICENSE_PUBLIC_KEY` yang usang dari `/etc/cendoryx/cendoryx.conf`.
3. Setelah upgrade, periksa `journalctl -u cendoryx -n 30` memuat `"license verification enabled"` dengan `source=embedded` dan form aktivasi tersedia di **Pengaturan → Lisensi** pada dashboard (pastikan tidak ada warning `override_ignored` tersisa setelah config dibersihkan).
