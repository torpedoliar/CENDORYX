# ADR 0023: Pemulihan akun admin lewat CLI offline

**Status:** Diterima (2026-11-01). Melengkapi ADR 0019 (sesi) dan ADR 0020 (kunci login).

## Masalah
Sejak ADR 0020 sebuah alamat terkunci hingga 15 menit setelah lima kegagalan, dan ADR 0019 tidak punya jalur pemulihan sama sekali. Tiga kejadian membuat tenant tidak bisa dipakai: password lupa, perangkat TOTP hilang, dan alamat yang terkunci saat orangnya sedang butuh masuk. Fase 0 belum punya pengiriman email atau kanal undangan, jadi "kirim tautan reset" belum bisa dibangun.

## Keputusan
1. **Pemulihan adalah CLI di server**, bukan endpoint HTTP (dan sejak ADR 0025 setiap aksinya tercatat di jejak audit): `cendoryx-admin list | unlock | set-password | reset-totp`. Endpoint reset tanpa kanal kedua (email, token undangan) hanya akan menjadi pintu belakang; menambahkannya sekarang berarti menambah permukaan serangan tanpa menambah keamanan.
2. **Wajib role yang boleh menulis `admin_user`.** Role runtime (`cendoryx_app`) hanya punya `SELECT` (ADR 0021), jadi CLI ini hanya bisa dijalankan oleh yang memang memegang akses database — operator on-prem atau engineer platform. Itu memang batas kepercayaannya, bukan kebetulan.
3. **Reset mencabut sesi secara atomik.** `SetAdminPassword` dan `SetAdminTOTPSecret` memperbarui kredensial dan menandai semua sesi hidup `revoked_at` dalam satu transaksi. Reset yang meninggalkan sesi lama berarti orang yang diganti kredensialnya tetap di dalam.
4. **Unlock menghapus baris throttle**, bukan menaikkan batas: `ClearLoginFailures` memakai jalur yang sama dengan login sukses.
5. **Alamat dinormalkan seperti login** (`auth.NormalizeEmail`), sehingga salah ketik gagal keras, bukan mencocokkan alamat lain.
6. **Secret TOTP baru dicetak sekali** ke stdout, sama seperti seed; tidak disimpan di tempat lain.

## Konsekuensi & batasan yang disengaja
- **Pemulihan membutuhkan akses server.** Untuk pelanggan on-prem itu wajar; untuk Cloud berarti tiket ke operator platform. Ini harus masuk SLA/support runbook sebelum pelanggan pertama.
- **Belum ada pemulihan mandiri.** Perlu email + token sekali pakai (atau undangan admin) sebelum bisa; dicatat di [open-questions](../open-questions.md).
- **Belum ada jejak audit khusus admin.** Aksi CLI hanya tercatat di shell operator; aliran audit admin append-only masih pekerjaan tersendiri (roadmap).
- CLI tidak meminta konfirmasi interaktif: ia berjalan non-interaktif agar bisa dipakai dari runbook/otomasi. Bahayanya dikurangi dengan mencetak langkah yang berhasil, dan password hanya dibaca dari environment.

## Verifikasi
- **Integrasi PostgreSQL:** admin sekali-pakai dibuat, kunci muncul di `list`, `unlock` membersihkannya, reset password mengganti hash dan mencabut sesi hidup, reset TOTP mengganti secret dan mencabut sesi.
- **End-to-end** (`server/dev/e2e-recovery.ps1`, 16 pemeriksaan): 5 kegagalan mengunci → `list` menampilkan "locked until" → `unlock` → login berhasil; reset password → sesi lama 401, password lama 401, password baru 200; reset TOTP → authenticator lama 401, secret baru 200.
