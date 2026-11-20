# ADR 0019: Autentikasi admin — argon2id, TOTP, sesi server-side, dan RBAC

**Status:** Diterima (2026-10-31). Membuka jalan masuk **terautentikasi** untuk data perangkat; operasi tulis belum ada. Catatan "belum ada rate limiting / lockout" pada Konsekuensi kini digantikan [ADR 0020](0020-login-throttling.md); keputusan lain tetap berlaku. **§2 "2FA wajib" diubah oleh [ADR 0051](0051-optional-two-factor.md)**: TOTP kini opsional per akun (self-service), password tetap argon2id.

## Keputusan
1. **Password**: argon2id dengan parameter OWASP minimum (19 MiB, t=2, p=1, salt 16 byte, key 32 byte) dalam format PHC. Panjang minimum 12 karakter. Verifikasi memakai perbandingan waktu-konstan.
2. **2FA wajib**: TOTP RFC 6238 (SHA-1, 6 digit, langkah 30 detik) dengan toleransi ±1 langkah untuk skew jam. Secret disimpan sebagai base32; seed dev mencetaknya sekali.
3. **Sesi server-side**: token acak 256-bit dikirim sebagai cookie `HttpOnly`, `SameSite=Strict`, `Path=/`, `Secure` bila TLS; hanya **SHA-256 token** yang disimpan, sehingga dump database tidak bisa diputar ulang sebagai sesi. TTL default 8 jam (1–72 jam).
4. **Login generik**: email tidak dikenal, password salah, TOTP salah, dan akun nonaktif semuanya menjawab **401** dengan pesan yang sama, untuk mencegah enumerasi akun. Hash palsu dipakai saat email tidak ada agar waktu respons serupa.
5. **Tenant berasal dari sesi.** Endpoint perangkat memakai `tenant_id` milik sesi; header/kueri klien diabaikan. Mode demo tetap ada hanya bila auth dimatikan (ADR 0018).
6. **RBAC fail-closed**: peran Owner, Admin, Operator Manager, Helpdesk, Viewer memetakan kapabilitas; peran tak dikenal tidak mendapat apa pun dan ditolak **403**.
7. **Logout** mencabut sesi di database dan menghapus cookie.

## Konsekuensi & batasan yang disengaja
- Tabel `admin_user` dan `admin_session` **tidak** memakai RLS: login harus menemukan akun sebelum konteks tenant ada, dan sesi adalah kapabilitas bearer ber-hash. Keduanya tidak menyimpan data perangkat/operator/custody, dan tidak ada endpoint yang bisa mendaftarnya. Semua tabel data tetap ber-RLS (migrasi 0001).
- Email admin unik **lintas platform** pada Fase 0 agar login tidak butuh pemilih tenant. Ini harus ditinjau ulang sebelum onboarding partner. Sejak [ADR 0021](0021-admin-email-normalisation.md) alamat tersimpan wajib lowercase ASCII dan pencarian memakai perbandingan eksak.
- ~~Belum ada rate limiting / lockout~~ — *ditambahkan pada ADR 0020; pemulihan akun dan rotasi sesi masih belum ada.* Jangan aktifkan di jaringan terbuka sebelum keduanya ada.
- ~~Frontend masih memakai halaman login demo~~ — *layar login kini memanggil `/v1/auth/*` dan sesi dipulihkan lewat `/v1/auth/me`; kebijakan origin-nya ada di [ADR 0022](0022-authenticated-origin-policy.md).*
- Cookie `Secure` diset bila koneksi TLS **atau** `X-Forwarded-Proto: https` dari reverse proxy; proxy wajib menimpa header itu dan menolak nilai dari klien.
- Sesi kedaluwarsa dibersihkan saat login berikutnya (butuh izin `DELETE` pada `admin_session`).
- `gen_random_uuid()` dipakai untuk id sesi; bila PostgreSQL target tidak menyediakan `pgcrypto`, gunakan UUID dari aplikasi.

## Verifikasi
Uji unit: hash/verify argon2id (termasuk salt acak dan penolakan hash rusak), TOTP dengan skew dan kode kedaluwarsa, token sesi acak dan ter-hash, serta matriks peran. Uji HTTP: 401 untuk anonim/password salah/TOTP salah, cookie `HttpOnly`+`SameSite`, tenant dari sesi (bukan config), 403 untuk peran tak dikenal, dan 401 setelah logout. Uji end-to-end pada PostgreSQL 16 memakai role `cendoryx_app`: login 200 → `/me` → `/v1/devices` 200 tanpa header demo → logout 204 → 401.
