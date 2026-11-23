# ADR 0059: Lisensi v2 terikat identitas instalasi
**Status:** Diterima (2026-11-23). Bagian dari [rencana pilot](../plans/2026-11-pilot-plan.md) Task 11.

## Konteks
Lisensi v1 ([ADR 0008](0008-licensing.md)) menggunakan satu kunci publik otoritas dari variabel lingkungan dan menyimpan satu baris lisensi per tenant di tabel `license`, dengan `instance_id` acak yang belum terikat pada mesin tertentu. Menjelang Server Lisensi dan distribusi komersial, model tersebut punya tiga celah:
1. File lisensi bisa disalin ke instalasi lain jika `instance_id` dan kunci publik instalasi tidak dicocokkan saat aktivasi.
2. Satu kunci publik tunggal tanpa `key_id` menyulitkan rotasi kunci otoritas saat rilis baru menggantikan kunci lama.
3. Tabel `license` per tenant membuat batas seat tidak mencerminkan seluruh perangkat aktif di satu instalasi ketika terdapat lebih dari satu tenant.

## Keputusan
1. **Daftar kunci publik otoritas tertanam dengan rotasi (`key_id`).** Biner server mendukung daftar pasangan `key_id:base64` yang ditanam saat build melalui `-ldflags` (`license.EmbeddedAuthorityKeys`). Variabel `CENDORYX_LICENSE_PUBLIC_KEY` dipertahankan sebagai override pengembangan/uji (mendukung satu base64 mentah sebagai `default` maupun daftar `key_id:base64`). Setiap `key_id` tak dikenal langsung ditolak saat verifikasi.
2. **Payload v2 terikat identitas instalasi.** `license.Payload` menambah field opsional (`omitempty` agar kanonik JSON v1 tetap identik):
   - `format_version`: `2` untuk lisensi v2 (`0`/`1` untuk v1).
   - `instance_key_fingerprint`: hex SHA-256 (64 karakter) dari kunci publik Ed25519 instalasi ([Task 10](0058-first-run-setup.md)).
   - `key_id`: pengenal kunci penandatangan otoritas.
   Saat aktivasi lisensi v2, `instance_id` dan `instance_key_fingerprint` wajib cocok dengan `instance_settings` milik instalasi. Kunci instalasi tetap sah walaupun Server Lisensi di-restore/ganti di kemudian hari karena otoritas menandatangani terhadap kunci publik otoritas (bukan kunci server sementara).
3. **Kompatibilitas transisi v1.** Lisensi v1 tanpa `format_version: 2` tetap diterima selama masa transisi bila tanda tangannya sah terhadap salah satu kunci di keyring.
4. **Lisensi instalasi tunggal & penghitungan seat seluruh instalasi.** Migrasi `0046_instance_license.sql` menambah tabel singleton `instance_license` (satu baris untuk seluruh instalasi) dan memigrasikan baris `license` yang sudah ada. Role runtime `cendoryx_app` tetap hanya memiliki hak `SELECT`. Penghitungan seat saat enrollment (`checkSeat`) dan dashboard (`GET /v1/license`) membaca `instance_license` dan menghitung seluruh perangkat aktif melalui fungsi `SECURITY DEFINER` `cendoryx_installation_device_count()`, memakai advisory lock instalasi `cendoryx.seat:instance` agar pembatasan seat lintas tenant tetap atomik tanpa melonggarkan RLS tabel `device`.

## Ditolak
- Menyimpan daftar seat secara terpisah per tenant: pengguna multi-tenant dapat melampaui kapasitas lisensi satu server.
- Membuka `SELECT` lintas-tenant pada tabel `device` untuk `cendoryx_app`: merusak isolasi RLS tenant; fungsi `SECURITY DEFINER` membatasi kebocoran hanya pada satu angka integer jumlah perangkat aktif.
- Menolak langsung lisensi v1: mematahkan instalasi pilot yang sudah mengaktifkan lisensi sebelum Task 11.
