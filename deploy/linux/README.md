# Instalasi Cendoryx di Linux

Ubuntu 22.04/24.04 dan Debian 12 didukung. Keluarga RHEL (dnf) best effort. Butuh systemd dan
akses internet untuk memasang PostgreSQL dari repositori distro.

## Membuat paket

Di mesin build (Windows, butuh Go, pnpm, tar):

```powershell
pwsh -File deploy/build-release.ps1 -Version 0.2.0
# hasil: release/cendoryx-0.2.0-linux-amd64.tar.gz dan ...-linux-arm64.tar.gz
```

Paket berisi `cendoryx` (dashboard sudah ter-embed), `cendoryx-admin`, `install.sh`,
`migrate.sh`, `migrations/`, `app-role.sql`, dan `VERSION`.

## Instal

```bash
tar xzf cendoryx-0.2.0-linux-amd64.tar.gz && cd cendoryx-0.2.0-linux-amd64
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
membuka kedua port hanya untuk IP proxy (ufw atau firewalld). Di akhir, installer mencetak
**kode setup sekali pakai**. Buka dashboard dan jalankan wizard setup.

Opsi: `--dashboard-port N`, `--agent-port N`, `--proxy-ip A` (`--listen host:port` tetap diterima).

## Upgrade, restore, uninstall

```bash
sudo bash install.sh upgrade                    # backup dulu, ganti binary, migrasi, cek /readyz
                                                # (port dan proxy tetap, kecuali diberi opsi)
sudo bash install.sh restore <backup.tar.gz>    # DB + data dir (CA, APK) + file bootstrap
sudo bash install.sh uninstall                  # data dan database disimpan
sudo bash install.sh uninstall --purge          # hapus semuanya (ketik DELETE)
```

Upgrade menyimpan backup di `/var/lib/cendoryx/backups/cendoryx-pre-upgrade-*.tar.gz` dan
binary lama sebagai `*.old`. Bila versi baru tidak siap dalam 60 detik, binary lama dipulihkan
otomatis. Migrasi bersifat expand-only, jadi binary lama tetap jalan di skema baru; restore
backup bila tetap perlu kembali penuh.

## Uji di container

`pwsh -File deploy/linux/test/run.ps1` menjalankan semuanya: membuat paket, container Ubuntu 24.04
dengan systemd sebagai PID 1 (`deploy/linux/test/Dockerfile`) dan ufw aktif, instal interaktif
(jawaban lewat pipe: port terpakai, IP salah, dan port kembar harus ditolak), wizard setup dari host
(Chrome), lalu `deploy/linux/test/lifecycle.sh` (upgrade, rollback, port terpakai ditolak,
uninstall/instal ulang di port baru, purge, restore). Hasil: `release/linux-lifecycle-result.txt`.
