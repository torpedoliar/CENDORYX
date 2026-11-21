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
sudo bash install.sh --proxy-ip <IP Zoraxy/NPM>        # interaktif bila --proxy-ip kosong
sudo bash install.sh --unattended --proxy-ip 10.0.0.2  # tanpa pertanyaan
```

Installer memasang PostgreSQL, membuat database `cendoryx` dan role runtime `cendoryx_app`
(kata sandi acak), menjalankan migrasi sebagai `postgres` lewat peer auth, menulis file bootstrap
`/etc/cendoryx/cendoryx.conf` (0640 `root:cendoryx`, berisi URL DB, listener `0.0.0.0:8080` dan
`0.0.0.0:8443`, data dir `/var/lib/cendoryx`, master key), memasang service `cendoryx` dan timer
retensi harian, lalu membuka port 8080 dan 8443 hanya untuk IP proxy (ufw atau firewalld). Di
akhir, installer mencetak **kode setup sekali pakai**. Buka dashboard dan jalankan wizard setup.

Opsi: `--listen 0.0.0.0:8080`, `--agent-port 8443`.

## Upgrade, restore, uninstall

```bash
sudo bash install.sh upgrade                    # backup dulu, ganti binary, migrasi, cek /readyz
sudo bash install.sh restore <backup.tar.gz>    # DB + data dir (CA, APK) + file bootstrap
sudo bash install.sh uninstall                  # data dan database disimpan
sudo bash install.sh uninstall --purge          # hapus semuanya (ketik DELETE)
```

Upgrade menyimpan backup di `/var/lib/cendoryx/backups/cendoryx-pre-upgrade-*.tar.gz` dan
binary lama sebagai `*.old`. Bila versi baru tidak siap dalam 60 detik, binary lama dipulihkan
otomatis. Migrasi bersifat expand-only, jadi binary lama tetap jalan di skema baru; restore
backup bila tetap perlu kembali penuh.

## Uji di container

`deploy/linux/test/Dockerfile` membuat Ubuntu 24.04 dengan systemd sebagai PID 1;
`deploy/linux/test/lifecycle.sh` menguji upgrade, rollback, uninstall/instal ulang, dan restore.
