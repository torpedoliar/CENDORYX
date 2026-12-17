# Temuan & hal yang perlu keputusan saat menyusun dokumentasi 0.2.8

Disusun dari membaca kode dan skrip. Semua perbaikan produk butuh keputusan pemilik; tidak ada yang
diperbaiki diam-diam.

## Temuan A: `compose.prod.yml` tidak memuat layanan `updater` (mode Docker dari web)

- **Bukti:** `deploy/compose.prod.yml` dan `deploy/compose.license-server.yml` hanya berisi
  `postgres`, `migrate`, `api`, `web` (`migrate-central`, `central` untuk License Server); komentar di
  berkas itu menyebut eksplisit *"No docker.sock, no docker-socket-proxy, no container self-updater"*.
  Sementara `server/internal/updater/updater.go` dan `server/internal/httpapi/updates.go` mendukung
  `CENDORYX_UPDATER_MODE=docker`, dan `docs/runbooks/release-and-update.md` menggambarkan sidecar updater.
- **Dampak:** di stack Docker standar badge dashboard berbunyi "Updater belum dikonfigurasi" dan tombol
  update web tidak bisa dipakai; dokumen Docker mengarahkan ke `docker-update.sh`.
- **Keputusan:** dukung resmi mode Docker dari web (lengkapi compose) atau hapus dari runbook.

## Temuan B: `docker-update.sh --migrate-image` tidak ada di `.env.example`

- **Bukti:** skrip memperbarui `CENDORYX_MIGRATE_IMAGE`, tetapi `deploy/.env.example` tidak memuat baris itu.
- **Dampak:** kecil (variabel hanya dipakai image layanan `migrate`), tetapi membingungkan.
- **Keputusan:** tambahkan baris contoh atau dokumentasikan sebagai opsional.

## Temuan C: dokumentasi 0.2.6 menyebut versionCode APK berbeda dari manifest

- **Bukti:** `00-MULAI-DI-SINI.md` 0.2.6 menyebut vc14 untuk APK update, manifest menyebut 17, folder
  baseline berisi `0.2.1-vc5`. 0.2.8 memakai vc19 (`agent-android/app/build.gradle.kts`,
  `deploy/build-signed-release.ps1` default `AndroidVersionCode = 19`).
- **Dampak:** admin bisa salah memilih APK baseline vs update.
- **Keputusan:** dokumen 0.2.8 sudah menegaskan perbedaannya; 0.2.6 dibiarkan (folder lama tidak diubah).

## Temuan D: agen Windows tidak punya self-update

- **Bukti:** `agent-windows/*.go` tidak menangani `agent_update`; `agent.wxs` hanya `MajorUpgrade`.
- **Dampak:** update agen Windows selalu manual (`40-Update/65-Update-Windows-Agent.md`).
- **Keputusan:** apakah perlu jalur update otomatis di rilis berikutnya.

## Temuan E: label jendela pembaruan mudah tertukar

- **Bukti:** **Jendela pembaruan terjadwal** (update server otomatis) vs **jendela maintenance konsol
  pusat** (`central_maintenance_window_*`, untuk tugas dari License Server) vs rollout persen APK.
- **Saran:** nama UI yang lebih eksplisit; dokumen 0.2.8 menjelaskan perbedaannya.

## Temuan F: Upgrade 0.2.6 -> 0.2.8 belum diuji di VM

- **Bukti:** pemilik memilih melewati uji VM untuk server existing. Harness lifecycle MSI di repo hanya pernah menguji pola lama -> baru dengan versi lain.
- **Dampak:** dokumen menandai `[Terverifikasi]` hanya untuk yang benar-benar diperiksa; langkah runtime tetap `[Dari skrip]`.
- **Keputusan:** bila nanti diuji, perbarui tanda di dokumen.

## Temuan G: keputusan satu varian

- **Bukti:** keputusan pemilik (2026-12-16): hanya satu varian, kunci otoritas k1 milik License Server vendor (fingerprint 53e39545...; paket standar);
  folder dan dokumen PILOT/PRODUKSI dihapus.
- **Dampak:** perakit menghasilkan satu pohon folder, tanpa cabang varian. Seluruh MDM dan License Server
  harus dari rilis yang sama.
- **Catatan:** kunci tidak diubah oleh dokumentasi ini. Pembaruan 2026-12-17: License Server pilot lama sudah
  tidak ada; paket dibangun ulang dengan kunci otoritas License Server baru milik pemilik.

## Temuan G: alat verifikasi versi perangkat tidak seragam

- **Bukti:** versionCode 0.2.8 ada di `agent-android/app/build.gradle.kts` dan default `build-signed-release.ps1`;
  agen Windows di `agent-windows/agent.go` (`0.2.8-windows`) dan `agent.wxs` (`0.2.8.0`).
- **Dampak:** build yang menimpa parameter bisa menghasilkan versi berbeda dari yang didokumentasikan.
- **Saran:** catat versi aktual di dokumen rilis dari artefak (perakit sudah menulis tabel checksum dari berkas nyata).

## Catatan kompatibilitas kunci (bukan temuan baru)

Peringatan kunci (k1 = kunci otoritas License Server vendor, fingerprint 53e39545..., pada paket standar; Paket Pemulihan wajib disimpan offline) ada di
`00-Panduan/Memahami-Kunci.md` dan README indeks. Setelah keputusan pemilik (satu varian, tanpa
PILOT/PRODUKSI), dokumen tidak lagi membahas pencampuran antar varian. Dokumen hanya menyebut
awalan/`key_id`; nilai kunci tidak pernah dibaca atau dicetak.
