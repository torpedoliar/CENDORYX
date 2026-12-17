# Instalasi MDM di Linux

Berlaku untuk `cendoryx-0.2.8-linux-<arch>-<online|offline>.tar.gz` dari `01-INSTALLER/MDM-Server/Linux/` di paket
standar ini, untuk **online** dan **offline**, **amd64** dan **arm64**. Sumber:
`deploy/linux/install.sh`, `deploy/linux/README.md`.

> Status uji: pola `install.sh` pernah diuji harness lifecycle dengan versi lain; instalasi 0.2.8
> di VM belum dijalankan. Semua langkah di bawah `[Dari skrip]` kecuali yang ditandai.

## 1. Pilih satu paket

| Pilihan | Pakai bila |
|---|---|
| `amd64` | `uname -m` = `x86_64` |
| `arm64` | `uname -m` = `aarch64` |
| `online` | server bisa mengakses repositori OS (PostgreSQL dari apt/dnf) |
| `offline` | jaringan tertutup; tarball membawa `.deb` PostgreSQL 16 untuk Ubuntu 22.04/24.04, Debian 12 |

Jangan memasang dua paket sekaligus. Distro didukung: Ubuntu 22.04/24.04, Debian 12 (systemd); RHEL-family best effort.

## 2. Prasyarat

- Akun `sudo`/root.
- Disk: data + database + backup + **peta (~2,4 GB)**.
- Port 8080/8443 (atau pilihan Anda) bebas; PostgreSQL 5432 tidak diperlukan (installer memakai cluster sendiri).
- Formulir data instalasi sudah terisi.

## 3. Cocokkan dan ekstrak `[Terverifikasi]`

Salin tarball ke server, lalu:

```bash
sha256sum cendoryx-0.2.8-linux-amd64-online.tar.gz
# atau, dari folder yang sama dengan paket:
sha256sum -c SHA256SUMS.txt
tar -xzf cendoryx-0.2.8-linux-amd64-online.tar.gz
cd cendoryx-0.2.8-linux-amd64-online
```

Ganti nama berkas sesuai pilihan (arch + online/offline). Jangan mengekstrak di komputer lain lalu menyalin folder.

## 4. Siapkan folder peta (opsional)

Installer mencari paket peta otomatis di folder paket, induknya, folder kerja, dan `/opt/Peta`
(lihat `30-Peta-Indonesia/51-Peta-Linux.md`). Cara paling mudah:

```bash
# tarball di /root/paket, peta di /root/paket/Peta-Indonesia/package
sudo bash install.sh --maps /root/paket/Peta-Indonesia/package
```

## 5. Instal `[Dari skrip]`

```bash
sudo bash install.sh                 # interaktif: port + IP proxy
# atau tanpa pertanyaan:
sudo bash install.sh --unattended --proxy-ip 10.0.0.2 --dashboard-port 8080 --agent-port 8443
# bila dashboard diakses lewat HTTPS reverse proxy:
sudo bash install.sh --dashboard-https
```

Installer menolak port yang dipakai program lain, port di bawah batas unprivileged, port 5432,
dua port yang sama, atau IP proxy bukan IPv4. Ia memasang PostgreSQL, membuat database dan role,
memasang peta (bila ada), menulis unit systemd, dan mengatur firewall (ufw/firewalld).

## 6. Kode setup `[Terverifikasi]`

```bash
sudo cat /var/lib/cendoryx/setup-code.txt
```

Buka dashboard (`http://IP_SERVER:8080` dari LAN, atau tunnel SSH `ssh -L 8080:127.0.0.1:8080 user@server`)
dan lanjutkan di `21-Wizard-Setup-dan-2FA-MDM.md`.

## 7. Verifikasi berhasil `[Terverifikasi]`

```bash
sudo systemctl status cendoryx --no-pager
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version      # 0.2.8
grep -E 'CENDORYX_(LISTEN_ADDR|MAP_DIR)' /etc/cendoryx/cendoryx.conf
sudo journalctl -u cendoryx -n 50 --no-pager
```

Peta: setelah login, dashboard menampilkan peta Indonesia. Bila tidak, cek
`sudo grep -i map /var/lib/cendoryx/... 2>/dev/null; sudo ls /var/lib/cendoryx/maps`.

## 8. Rollback

Lihat `00-Panduan/91-Rollback-dan-Pemulihan.md`. `install.sh upgrade` menyimpan binary lama sebagai
`*.old` dan otomatis kembali bila `/readyz` gagal 60 detik.

## 9. Kalau gagal

| Gejala | Penyebab | Solusi |
|---|---|---|
| `run as root (sudo ./install.sh)` | tanpa sudo | `sudo bash install.sh` |
| port ditolak | dipakai program lain / di bawah 1024 / 5432 | pilih port yang ditawarkan installer |
| Distro offline tidak dikenali | `/etc/os-release` tidak ada di bundel `debs/` | pakai paket online atau distro yang didukung |
| `the package is incomplete` | ekstrak sebagian / salah folder | ekstrak ulang dan jalankan dari folder hasil ekstrak |
| `the server did not become ready` | DB/port/disk | `sudo journalctl -u cendoryx -n 80 --no-pager` |
| Browser luar tidak tersambung, `/readyz` lokal OK | firewall/proxy | periksa `ufw status` dan arah proxy; jangan membuka PostgreSQL |
