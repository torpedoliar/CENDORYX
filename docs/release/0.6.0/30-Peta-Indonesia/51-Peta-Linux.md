# Pemasangan peta Indonesia: Linux

Panduan ini menjelaskan cara memasang atau memperbarui paket peta Indonesia pada server Cendoryx MDM yang berjalan di Linux. Pemasangan dapat dilakukan otomatis bersamaan dengan instalasi server, atau secara manual kapan saja setelah server aktif.

Folder penyimpanan akhir peta di Linux adalah `/var/lib/cendoryx/maps` (diatur melalui `CENDORYX_MAP_DIR` di dalam `/etc/cendoryx/cendoryx.conf`; dapat diubah memakai `MAP_DIR=/path` saat memasang). Walaupun berada di dalam folder data, peta sengaja **dikecualikan** dari berkas cadangan (`data.tar.gz`).

## 1. Pemasangan otomatis saat instalasi atau pembaruan

Masuk ke server Linux melalui SSH (misalnya `ssh user@alamat-server`; ganti `user` dan `alamat-server` dengan akun serta IP server Anda), pindah ke folder hasil ekstraksi paket installer Linux, lalu jalankan (ganti `/media/peta/package` dengan lokasi folder paket peta Anda):

```bash
sudo bash install.sh --maps /media/peta/package
# atau:
MAPS_SRC=/media/peta/package sudo -E bash install.sh
```

Jika Anda tidak menyertakan opsi jalur peta, installer mencari otomatis dengan urutan berikut:
1. Nilai `--maps` atau `MAPS_SRC` bila diberikan.
2. Folder tempat `install.sh` berada, satu folder di atasnya, folder kerja saat ini (`$PWD`), lalu `/opt/Peta`.
3. Di tiap lokasi tersebut, installer memeriksa folder langsung (jika berisi `manifest.json`), lalu `Peta-Indonesia/package`, lalu `peta/package`.

Aturan ini berlaku untuk instalasi baru maupun pembaruan (*upgrade*), baik paket `online`/`offline` maupun `amd64`/`arm64`. Saat pembaruan, peta hanya diganti bila ditemukan paket yang lebih baru, dan kunci publik peta ditambahkan hanya jika belum ada. Paket peta yang hilang atau rusak hanya menimbulkan peringatan dan tidak membatalkan instalasi server.

## 2. Pemasangan manual kapan saja

Dari folder hasil ekstraksi paket installer Linux (di dalam terminal SSH), jalankan (ganti `/media/peta/package` sesuai lokasi paket peta Anda):

```bash
sudo bash install-maps.sh /media/peta/package
# tanpa argumen: cari otomatis di sekitar skrip
sudo bash install-maps.sh
# lokasi peta lain:
sudo MAP_DIR=/srv/cendoryx-maps bash install-maps.sh /media/peta/package
```

Skrip `install-maps.sh` membutuhkan berkas `map-package.sh` di folder yang sama (keduanya sudah ada di dalam arsip tarball rilis).

## 3. Yang dilakukan oleh skrip

Skrip akan memeriksa `manifest.json` dan hash SHA-256 setiap berkas, menyalinnya ke folder sementara (`.maps-stage.*`), memeriksa ulang hasil salinan, mengubah kepemilikan ke `cendoryx` dengan izin `u=rwX,go=rX`, menghentikan layanan sesaat hanya ketika menukar folder, menyalakan kembali layanan bila sebelumnya aktif, lalu menambahkan `CENDORYX_MAP_PUBLIC_KEY` bila belum ada. Jika proses penukaran folder gagal, paket peta lama dikembalikan otomatis.

## 4. Memastikan peta berhasil terpasang

Di terminal SSH, jalankan perintah berikut:

```bash
sudo ls -la /var/lib/cendoryx/maps | head
sudo grep 'CENDORYX_MAP' /etc/cendoryx/cendoryx.conf
sudo systemctl status cendoryx --no-pager
curl -fsS http://127.0.0.1:8080/readyz
sudo journalctl -u cendoryx -n 50 --no-pager | grep -i map
```

Arti keluaran yang benar:
- `ls -la` menampilkan berkas `basemap.pmtiles`, `manifest.json`, `style.json`, dan folder `glyphs` dimiliki akun `cendoryx`.
- `grep` menampilkan baris `CENDORYX_MAP_DIR` dan `CENDORYX_MAP_PUBLIC_KEY`.
- `systemctl status` menampilkan status `active (running)`.
- `curl` ke `/readyz` selesai tanpa pesan kesalahan.

Setelah itu, masuk ke dashboard MDM dan muat ulang halaman: peta Indonesia harus tampil dan `GET /v1/maps/config` menjawab `ready`.

## 5. Jika mengalami kegagalan

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| `no map package found; pass the package folder` | Lokasi folder peta tidak sesuai urutan pencarian | Cantumkan jalur folder `package` secara eksplisit sebagai argumen skrip. |
| `the map package in ... is incomplete or does not match its manifest` | Paket peta rusak atau tersalin sebagian | Salin ulang seluruh folder paket peta dari media rilis asli. |
| `run as root` | Perintah dijalankan tanpa hak administrator | Tambahkan `sudo` di depan perintah: `sudo bash install-maps.sh ...`. |
| `map-package.sh is missing next to install-maps.sh` | Isi folder hasil ekstraksi tidak lengkap | Ekstrak ulang arsip tarball Linux Anda. |
| Peta tidak tampil padahal folder ada | Izin berkas salah atau kunci peta kosong | Periksa `ls -la /var/lib/cendoryx/maps`, pastikan `CENDORYX_MAP_PUBLIC_KEY` terisi, lalu jalankan `systemctl restart cendoryx`. |
| Versi peta lama tidak turun ke versi lebih rendah | Sengaja tidak ada penurunan versi otomatis | Hapus isi folder `maps` terlebih dahulu lalu pasang ulang versi yang diinginkan (layanan berhenti sesaat). |
