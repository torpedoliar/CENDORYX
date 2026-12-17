# Pemasangan peta Indonesia: Linux

Sumber: `deploy/linux/install.sh` (`install_map_package`, `ensure_map_dir`, `ensure_map_key`),
`deploy/linux/install-maps.sh`, `deploy/linux/map-package.sh`, `deploy/linux/README.md`.

Folder peta: `/var/lib/cendoryx/maps` (diatur `CENDORYX_MAP_DIR` di `/etc/cendoryx/cendoryx.conf`;
boleh diganti dengan `MAP_DIR=/path` saat memasang). Peta berada di dalam data dir tetapi
**dikecualikan** dari `data.tar.gz` backup.

## 1. Otomatis saat instalasi/upgrade

```bash
sudo bash install.sh --maps /media/peta/package
# atau:
MAPS_SRC=/media/peta/package sudo -E bash install.sh
```

Tanpa opsi, installer mencari otomatis (`[Dari skrip]`):

1. `--maps` / `MAPS_SRC` bila diberikan,
2. folder `install.sh`, induknya, folder kerja (`$PWD`), lalu `/opt/Peta`;
3. di tiap lokasi: folder itu sendiri bila berisi `manifest.json`, lalu `Peta-Indonesia/package`,
   lalu `peta/package`.

Berlaku untuk install **dan** upgrade, online/offline, amd64/arm64. Saat upgrade, peta dipasang bila
ditemukan dan lebih baru, dan kunci peta ditambahkan bila belum ada. Paket valid yang sama/lebih baru
dilewati. Peta hilang/rusak hanya memberi peringatan.

## 2. Manual kapan saja

```bash
sudo bash install-maps.sh /media/peta/package
# tanpa argumen: cari otomatis di sekitar skrip
sudo bash install-maps.sh
# lokasi peta lain:
sudo MAP_DIR=/srv/cendoryx-maps bash install-maps.sh /media/peta/package
```

`install-maps.sh` membutuhkan `map-package.sh` di folder yang sama (ikut tarball rilis).

## 3. Yang dilakukan skrip

Verifikasi manifest + SHA-256 setiap aset -> salin ke staging (`.maps-stage.*`) -> verifikasi ulang ->
`chown cendoryx` + izin `u=rwX,go=rX` -> hentikan layanan hanya saat swap -> `mv` atomik ->
`systemctl start` bila tadinya jalan -> tambahkan `CENDORYX_MAP_PUBLIC_KEY` bila belum ada.
Bila swap gagal, paket lama dikembalikan.

## 4. Verifikasi berhasil

```bash
sudo ls -la /var/lib/cendoryx/maps | head
sudo grep 'CENDORYX_MAP' /etc/cendoryx/cendoryx.conf
sudo systemctl status cendoryx --no-pager
curl -fsS http://127.0.0.1:8080/readyz
sudo journalctl -u cendoryx -n 50 --no-pager | grep -i map
```

Lalu login dashboard: peta Indonesia tampil setelah muat ulang; `GET /v1/maps/config` = `ready`.

## 5. Kalau gagal

| Gejala | Penyebab | Solusi |
|---|---|---|
| `no map package found; pass the package folder` | lokasi salah | berikan path paket eksplisit |
| `the map package in ... is incomplete or does not match its manifest` | paket rusak | salin ulang paket utuh |
| `run as root` | tanpa sudo | `sudo bash install-maps.sh ...` |
| `map-package.sh is missing next to install-maps.sh` | berkas tarball tidak lengkap | ekstrak ulang tarball |
| Peta tidak tampil padahal folder ada | izin/ACL atau kunci kosong | `ls -la /var/lib/cendoryx/maps`; pastikan `CENDORYX_MAP_PUBLIC_KEY` terisi; `systemctl restart cendoryx` |
| Peta lama tidak turun versi | desain | hapus `maps` lalu pasang ulang versi yang diinginkan (layanan berhenti sebentar) |
