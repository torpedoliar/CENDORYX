# Temuan & hal yang perlu keputusan saat menyusun dokumentasi 0.2.9

Disusun dari membaca kode, skrip, dan catatan rilis 0.2.8 -> 0.2.9. Semua perbaikan produk butuh
keputusan pemilik; tidak ada yang diubah diam-diam pada instalasi berjalan.

## Temuan A: `compose.prod.yml` tidak memuat layanan `updater` (mode Docker dari web)

- **Bukti:** `deploy/compose.prod.yml` dan `deploy/compose.license-server.yml` hanya berisi
  `postgres`, `migrate`, `api`, `web` (`migrate-central`, `central` untuk License Server); komentar di
  berkas itu menyebut eksplisit *"No docker.sock, no docker-socket-proxy, no container self-updater"*.
  Sementara `server/internal/updater/updater.go` dan `server/internal/httpapi/updates.go` mendukung
  `CENDORYX_UPDATER_MODE=docker`.
- **Dampak:** di stack Docker standar badge dashboard berbunyi "Updater belum dikonfigurasi" dan tombol
  update web tidak bisa dipakai; dokumen Docker mengarahkan ke `docker-update.sh`.
- **Keputusan:** dukung resmi mode Docker dari web (lengkapi compose) atau hapus dari runbook.

## Temuan B: `docker-update.sh --migrate-image` tidak ada di `.env.example`

- **Bukti:** skrip memperbarui `CENDORYX_MIGRATE_IMAGE`, tetapi `deploy/.env.example` tidak memuat baris itu.
- **Dampak:** kecil (variabel hanya dipakai image layanan `migrate`), tetapi membingungkan.
- **Keputusan:** tambahkan baris contoh atau dokumentasikan sebagai opsional.

## Temuan C: `versionCode` APK naik ke 20 (dari 19 pada 0.2.8)

- **Bukti:** `agent-android/app/build.gradle.kts` dan `deploy/build-signed-release.ps1` kini memakai
  default `versionCode = 20` dan `versionName = "0.2.9"` (naik dari `versionCode = 19` pada 0.2.8).
- **Dampak:** perangkat dengan APK 0.2.8 (vc19) dapat langsung menerima update ke 0.2.9 (vc20) karena
  memakai keystore rilis yang sama (`CN=Cendoryx Release...`, SHA-256 `5a239e5e...`).

## Temuan D: agen Windows tidak punya self-update

- **Bukti:** `agent-windows/*.go` tidak menangani `agent_update`; `agent.wxs` hanya `MajorUpgrade`.
- **Dampak:** update agen Windows selalu manual (`40-Update/65-Update-Windows-Agent.md`), versi `0.2.9.0` (`0.2.9-windows`).
- **Keputusan:** apakah perlu jalur update otomatis di rilis berikutnya.

## Temuan E: label jendela pembaruan mudah tertukar

- **Bukti:** **Jendela pembaruan terjadwal** (update server otomatis) vs **jendela maintenance konsol
  pusat** (`central_maintenance_window_*`, untuk tugas dari License Server) vs rollout persen APK.
- **Saran:** nama UI yang lebih eksplisit; dokumen 0.2.9 menjelaskan perbedaannya.

## Temuan F: Update 0.2.8 -> 0.2.9 belum diuji di mesin nyata / VM

- **Bukti:** rilis 0.2.9 dibangun dan diverifikasi dari HEAD repo (uji unit Go/UI serta verifikasi hash/biner/manifest),
  namun uji upgrade langsung dari 0.2.8 ke 0.2.9 di mesin nyata/VM belum dijalankan.
- **Dampak:** dokumen menandai `[Terverifikasi]` hanya untuk berkas, skrip, dan hash yang benar-benar diperiksa;
  langkah runtime upgrade ditandai `[Dari skrip]`.
- **Keputusan:** bila nanti diuji di VM, perbarui tanda status di dokumen.

## Temuan G: satu varian & kunci otoritas `k1` tetap

- **Bukti:** paket standar 0.2.9 tetap menanam satu kunci otoritas `k1` milik License Server vendor
  (fingerprint `53e39545...`). Selama License Server tidak di-wipe/Purge saat update, kunci `k1` tidak
  berubah dan seluruh lisensi 0.2.8 tetap valid di 0.2.9.
- **Catatan:** Paket Pemulihan License Server wajib tetap disimpan offline; jangan pernah wipe/Purge
  License Server produksi (`00-Panduan/Memahami-Kunci.md`).
