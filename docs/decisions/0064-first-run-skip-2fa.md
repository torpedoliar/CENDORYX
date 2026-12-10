# ADR 0064: Lewati 2FA untuk sekarang pada setup awal owner pertama (MDM #225)

**Status:** Diterima (2026-12-10).

## Konteks

Setup awal License Server mewajibkan owner pertama mendaftarkan 2FA TOTP sebelum wizard
selesai. Operator yang belum siap memakai authenticator langsung (mis. instalasi jarak jauh)
terhambat, padahal penundaan sesaat dapat diterima selama permukaan sensitif tetap tertutup.

## Keputusan

1. Wizard menawarkan **"Lewati untuk sekarang"** (`POST /v1/setup/complete` dengan
   `skip_totp_enrollment: true`, tanpa `totp_secret`/`totp_code`). Rekomendasi tetap
   mengaktifkan TOTP; checkbox 2FA tetap terkunci-aktif sebagai default.
2. **Kode setup DAN paket pemulihan tetap wajib** pada kedua jalur — gate yang sama memeriksa
   keduanya sebelum jalur skip diterima. Material TOTP parsial bersama flag skip ditolak.
3. State skip disimpan di server sebagai `license_operator.totp_deferred` (migrasi expand-only
   `0011_license_operator_totp_deferred.sql`, `operator.totp_deferred` pada payload login/me).
   Hanya `CompleteSetup` yang boleh menulisnya, dalam transaksi yang sama dengan insert owner
   pertama; `GET /v1/setup` mengekspos `totp_skip_available` hanya selama setup belum selesai.
4. Owner yang di-defer dapat masuk dengan password saja dan membuka konsol **read-only**, tetapi
   semua mutasi selain self-enrollment ditolak `403 totp_required` di gate `requireRole`:
   - **Ditolak (fail-closed):** pembuatan/perubahan operator lain (create/PATCH operator, role,
     status, reset), pengelolaan faktor akun lain (setup/enable/disable/reset 2FA operator
     lain), `PUT /v1/settings` (konfigurasi keamanan/jaringan/backup), pembuatan/pencabutan
     release token, unggah rilis via sesi owner, apply/upload self-update, backup manual,
     prepare/activate/retire/revoke/rotate kunci otoritas, rekey instalasi, ekspor paket
     pemulihan, serta mutasi pelanggan/kode aktivasi/lisensi lain yang melewati gate role.
   - **Tetap boleh:** login, logout, `/v1/auth/me`, seluruh GET read-only (role-gated seperti
     biasa), dan `POST /v1/operators/{self}/2fa/{setup,enable}` untuk mendaftarkan faktor milik
     sendiri (wajib password akun; sesi lama dicabut setelah berhasil).
   Release upload dengan **bearer release token** tidak memakai sesi owner dan karenanya tidak
   terpengaruh; token itu sendiri hanya dapat dibuat akun yang sudah enroll.
5. Pengecualian hanya melekat pada baris owner pertama itu: pencabutan terjadi atomik di dalam
   UPDATE yang sama saat TOTP pertama berhasil diaktifkan/diratasikan (`totp_deferred = false`
   bersama secret baru), termasuk jalur reset recovery. Kegagalan simpan membatalkan keduanya;
   flag tidak pernah hidup kembali setelah enroll/reset sukses. `CreateOperator` dan
   `UpdateOperator` generik **tidak pernah** menulis/menghidupkan flag; hanya `CompleteSetup`
   yang menulisnya.
6. Akun yang sudah ada sebelum fitur ini, akun kedua (jalur operator-create tetap mewajibkan
   `enable_2fa`), dan akun pasca-reset tidak pernah menerima pengecualian; mereka tetap pada
   gerbang `totp_enrollment_required`.

## Konsekuensi

- **Keamanan yang dipertaruhkan**: owner password-only selama masa deferral lebih lemah
  terhadap pencurian kredensial, tetapi tidak dapat memakai sesi curiannya untuk operasi
  sensitif (step-up) maupun mengubah faktor akun lain.
- **UI**: wizard menampilkan opsi skip dengan panduan mengaktifkan nanti dari
  **Pengaturan → Keamanan 2FA saya**; login owner yang di-defer tidak menuntut kode.
- **Rollback**: kolom additive `DEFAULT false`; binary lama mengabaikannya (perilaku lama
  untuk pemilik yang terlanjur di-defer: tetap wajib enroll saat login berikutnya).
