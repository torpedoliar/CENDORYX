# Temuan update 0.3.0 dan 0.2.9 ke 0.4.0 (apa yang diuji, apa yang belum)

Catatan teknis. Ditulis saat panduan 0.4.0 disusun (2026-12-24), dari kode pada commit `e3e647f` dan uji di server uji lokal. Bukti dipisahkan dari asumsi. Nilai SHA-256 dan ukuran berkas ada di `01-INSTALLER/SHA256SUMS.txt` dan `RINGKASAN-ARTEFAK.md`.

## Ringkasan status

| Hal | Status |
|---|---|
| Alur di `01-MULAI-CEPAT.md` pada server uji (Docker, satu komputer, program dibangun dari `e3e647f` dan berlabel versi `0.3.0-uji`): setup awal License Server pada database kosong, tambah pelanggan, Kode Koneksi, sambungkan MDM, beri lisensi, lisensi aktif, Tambah HP sampai kode QR | **Dicoba lewat peramban otomatis, berhasil** |
| Lisensi tanpa internet (periksa, buat file, unggah di MDM) pada server uji, untuk server yang sudah tercatat | **Dicoba, berhasil** |
| Tambah HP langkah 4 (HP benar-benar terdaftar) | **Belum diuji** (tidak ada HP yang bisa menjangkau server uji) |
| Keadaan "server belum tercatat" pada lisensi tanpa internet, kode aktivasi, isian manual, dan pembatalan paket lewat layar 0.4.0 | **Tidak dicoba** saat panduan disusun |
| Installer 0.4.0 di mesin atau VM nyata; pembaruan dari 0.3.0 dan 0.2.9 (Windows, Linux, Docker, dashboard); langkah mundur | **Belum diuji** |
| Agen Android `versionCode` 22 dan agen Windows `0.4.0.0` di perangkat nyata | **Belum diuji** |
| Perakitan paket, tanda tangan manifest, dan kunci yang tertanam pada program 0.4.0 | **Sudah diperiksa** pada paket rakitan: semua hash cocok, kedua manifest `VERIFIED`, MDM hanya menanam `k1` |

## Temuan A: tidak ada perubahan database sejak 0.3.0

`server/migrations`, `server/migrations-central`, `server/dev/app-role.sql`, `deploy/`, dan `proto/` tidak berubah antara rilis 0.3.0 (`68c77db`) dan `e3e647f`. Sesudah itu, `deploy/` hanya berubah pada nomor versi, daftar berkas perakitan, dan skrip diagnosis `Cek-Peta.ps1`. Daftar terakhir: License Server `0015`, MDM `0067` dan `0068`. Format lisensi tetap v2 dan v3. Kode `agent-android` dan `agent-windows` hanya berubah nomor versinya (`versionCode` 22, `0.4.0`).

## Temuan B: perubahan perilaku yang menyentuh update

- License Server 0.4.0 membuat Kode Koneksi hanya bila URL publiknya `https`. MDM sebelum 0.4.0 tidak punya kolom Kode Koneksi.
- Penandatanganan tanpa internet menghasilkan v3 untuk MDM 0.3.0 ke atas, juga bila database License Server tidak lagi mencatat servernya; layar memperlihatkan hasil sebelum menandatangani.
- `cendoryx-admin license activate` menolak berkas v2 bila set v3 sudah terpasang.
- MDM yang sudah berlisensi v3 menolak kode aktivasi tanpa menghabiskannya.

## Temuan C: rilis lewat dashboard

Manifest 0.4.0 yang ditemukan saat panduan disusun memakai `channel: pilot` dan `min_from_version: 0.1.0`. Rilis harus terlihat pada saluran yang dipilih MDM sebelum tombol **Update sekarang** menawarkannya.
