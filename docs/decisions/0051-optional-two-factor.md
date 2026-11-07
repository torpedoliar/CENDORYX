# ADR 0051: Autentikasi dua faktor opsional per akun

**Status:** Diterima (2026-11-07). **Mengubah** ADR 0019 pada satu titik: TOTP yang semula
wajib menjadi **opt-in**.

## Konteks

ADR 0019 menetapkan TOTP wajib untuk setiap login admin. Itu masuk akal untuk instalasi yang
membawa akun penguasa tunggal, tetapi menjadi friksi yang tidak perlu untuk tenant kecil dan
untuk coba-coba lokal: tiap akun diwajibkan mengelola app authenticator sejak pendaftaran,
padahal tidak semua operator menginginkannya dan kehilangan ponsel langsung mengunci akun.

## Keputusan

1. `admin_user.totp_secret` menjadi **nullable** (migrasi 0035). `NULL`/string kosong berarti
   "belum ada faktor kedua": login berhenti setelah password.
2. Login tetap dua langkah secara UX tetapi adaptif: klien mengirim password dulu; bila akun
   memegang secret, server menjawab `401 {status:"totp_required"}` dan klien baru menampilkan
   langkah kode. Menjawab begitu **setelah** password benar tidak membocorkan apa-apa kepada
   pihak yang tidak punya password, dan menjaga jawaban 401 yang seragam saat password salah /
   kode salah.
3. Akun yang memegang secret tetap wajib kode (perilaku ADR 0019 tidak berubah untuk mereka).
4. **Self-service** (hanya sesi login + password saat ini): `GET/POST /v1/auth/2fa/*`
   — baca status, mulai (cetak secret + otpauth, belum tersimpan), konfirmasi (verifikasi satu
   kode lalu simpan), nonaktifkan. Enable/disable memverifikasi password dan **mencabut semua
   sesi** sehingga login berikutnya adalah yang pertama memakai postur baru; oleh karena itu
   UI mengeluarkan sesi setelah konfirmasi.
5. **Jalur pemulihan offline** (doktrin ADR 0023): `cendoryx-admin enable-2fa|disable-2fa`
   (peran berprivilese). `reset-totp` tetap untuk rotasi.
6. **Seed dev** menghormati `CENDORYX_SEED_ADMIN_2FA=off` untuk membuat admin demo tanpa faktor
   kedua; default tetap membuat secret acak (perilaku lama).

## Konskuensi

- **Keamanan yang dipertaruhkan**: akun password-only lebih lemah terhadap pencurian
  kredensial. Risiko diterima untuk ranah ini karena (a) password tetap diperiksa argon2id +
  throttling (ADR 0020), (b) enable/disable semuanya ber-audit (`admin.totp_enabled`/
  `admin.totp_disabled`), (c) akun berprivilese disarankan tetap 2FA aktif, (d) pemulihan
  offline tetap lewat CLI berprivilese.
- **Entri audit baru** di `audit_event` (aksi `admin.totp_enabled`, `admin.totp_disabled`,
  target email, jumlah sesi dicabut) — sesuai ADR 0025.
- **UI**: kartu "Two-factor authentication" di Settings; halaman login tidak lagi memaksa
  langkah kode saat akun tidak memegang faktor kedua.
- **Kepatuhan lisensi**: fitur ini tidak digerbangi edisi (kontrol keamanan dasar).