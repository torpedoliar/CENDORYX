# Temuan update 0.2.9 -> 0.3.0 (apa yang diuji, apa yang belum)

Disusun dari build 0.3.0 dan uji yang dijalankan sebelum paket dirakit. Dokumen ini sengaja memisahkan bukti dari asumsi.
Nilai SHA-256 dan ukuran berkas ada di `01-INSTALLER/SHA256SUMS.txt` dan `RINGKASAN-ARTEFAK.md`, tidak ditulis ulang di sini.

## Ringkasan status

| Hal | Status |
|---|---|
| Biner License Server + MDM 0.3.0 dan MDM 0.2.9 dijalankan sebagai proses sungguhan dengan PostgreSQL sementara (kunci uji): aktivasi, konversi v2 -> v3, tambah/perpanjang/void, kapasitas, pengingat, MDM lama pada LS baru, jalur mundur | **Lulus** (19 PASS, 2 SKIP; skrip `server/dev/e2e-stacked-license.cjs`) |
| Tes Go PostgreSQL (migrasi `0015` backfill, balapan sequence, matriks penerimaan T1-T31, kompatibilitas dua arah) | **Lulus** (`go test ./...`; 4 gagal lingkungan non-lisensi, lihat catatan) |
| Kedaluwarsa nyata dan konversi v2 yang sedang dalam tenggang pada biner sungguhan | **Belum diuji di proses nyata** (tidak ada injeksi jam); hanya tes dalam satu proses dengan jam buatan |
| Installer MSI/tarball/Docker 0.3.0 dipasang di mesin atau VM nyata, dan update dari 0.2.9 lewat installer | **Belum diuji** |
| Paket Linux **offline** (amd64, arm64) dan arsip **Docker** (6 image, **amd64 saja**) | **Dibuat** setelah Docker Desktop dinyalakan; arsip Docker diperiksa lengkap (semua layer ada, `docker load` berhasil); arm64 Docker **tidak dibuat**; arsip tidak dijalankan sebagai kontainer |
| Paket peta Indonesia `2026.12.16-z15` | **Disalin tanpa perubahan** dari paket 0.2.9 (hash per berkas diverifikasi saat salin); verifier MDM melaporkan `ready` dengan kunci `m1`; tidak ditandatangani ulang |
| Update APK 0.2.9 -> 0.3.0 di perangkat Android nyata | **Belum diuji** |

## Temuan A: urutan dan konversi lisensi

- Konversi v2 -> v3 terjadi pada check-in pertama MDM 0.3.0 ke License Server 0.3.0. Pada v2 yang masih berlaku hasilnya v3
  `valid` dengan seat/edisi sama dan tanpa notice (uji nyata). Pada v2 yang sudah lewat `expires_at` tetapi masih
  dalam tenggang, sisa tenggang hangus dan lisensi langsung `expired`; ini hanya diuji dalam satu proses.
- Rincian, pemeriksaan sebelum update, dan pilihan (perpanjang dulu / tunda / terima lalu renew `base`):
  [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md).

## Temuan B: kunci

- Biner MDM dan CLI admin hasil build (amd64 dan arm64) menanam satu kunci lisensi
  `k1:39SvOY3/BPNT4wW/Sv1wRk+R+d93yc7E/VEMaL4zBuc=`, **identik** dengan yang tertulis pada paket 0.2.9
  (fingerprint `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`). Diperiksa dengan mencari
  string kunci di dalam biner pada tarball.
- Updater dan License Server menanam kunci rilis `r1:IbT6KHyTIzzUAqpop2zj7W7gV26Ufx4SyXGLy4IEGwc=`.
- Manifest `cendoryx-0.3.0` dan `cendoryx-license-server-0.3.0` diverifikasi dengan `release-cli verify`
  memakai kunci publik `r1` (hasil `VERIFIED`, 4 dan 3 artefak); manifest dengan kunci yang salah ditolak
  (`invalid manifest signature`).
- Tidak ada kunci baru dibuat. Lantai `versionCode` Android naik monoton (20 -> 21).
- Interoperabilitas biner rilis (yang hanya mempercayai `k1` produksi) dengan License Server uji **tidak** diuji,
  karena kunci privat otoritas produksi tidak dipakai. Interoperabilitas diuji dengan biner yang dibangun dari
  kode yang sama dan kunci uji.

## Temuan C: Android

- `versionCode` 21, `versionName` 0.3.0. APK ditandatangani sertifikat rilis yang sama dengan 0.2.9
  (SHA-256 `5a239e5edbe397ae309a80cc63bed510aa07d19cf49acb9a0c6026665283af1a`, diverifikasi `apksigner`),
  sehingga dapat memperbarui APK 0.2.9 yang terpasang. Pembaruan itu sendiri belum diuji di perangkat.

## Temuan D: migrasi database

- License Server `0015_license_packages.sql` terapan bersih pada database kosong bersama 14 migrasi sebelumnya
  (diuji dengan biner License Server 0.3.0 hasil build); server melapor versi `0.3.0` dan `/readyz` 200.
- MDM `0067_license_sets.sql` dan `0068_license_reminders.sql` terapan pada database MDM 0.2.9 yang sudah berisi data
  (uji E2E upgrade biner di atas database yang sama).
- Migrasi hanya menambah tabel/kolom; rollback biner tidak membatalkannya (lihat `00-Panduan/91-Rollback-dan-Pemulihan.md`).
- Manifest ditandatangani ulang dengan kunci `r1` yang sudah ada setelah varian offline, Docker, dan MSI agen ditambahkan (15 artefak MDM, 9 artefak License Server); versi awal hanya-online disimpan di `release/manifests/superseded-online-only/`.
- Skrip penjaga `server/dev/test-expand-contract.ps1` (N-1 terhadap skema N) tidak dijalankan pada rilis ini.

## Temuan E: batas build

- Build dibuat dari commit `c1008ac` ditambah perubahan penaikan versi (yang kemudian di-commit); angka `commit`
  pada `/v1/version` biner menunjuk `c1008ac`.
- MSI belum ditandatangani Authenticode: cocokkan SHA-256 dan manifest.
- Tes Go yang gagal karena lingkungan (bukan lisensi): satu tes skrip pendaftaran PowerShell yang tidak stabil,
  dan tes updater yang butuh `psql`/`pg_dump` di PATH.
