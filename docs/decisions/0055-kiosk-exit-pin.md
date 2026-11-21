# ADR 0055: Keluar kiosk dengan PIN admin

**Status:** Diterima (2026-11-21, keputusan pemilik produk: admin yang menyimpan PIN).
Melengkapi design-system §12b ("keluar via logo 5× + PIN").

## Keputusan

1. **Admin menetapkan PIN** (4–8 angka) di editor kebijakan, pada rule `kiosk`. Browser menurunkan
   verifier PBKDF2-HMAC-SHA256 (salt acak 16 byte, 120.000 iterasi, 32 byte) dengan WebCrypto.
   Yang disimpan di kebijakan hanya `exit_pin: {salt, hash, iterations}`; PIN mentah tidak pernah
   sampai ke server, kebijakan, atau perangkat. Server memvalidasi bentuknya (iterasi
   100.000–2.000.000). Editor tidak bisa menampilkan PIN lagi, hanya mengganti atau menghapusnya.
   Kiosk Builder mempertahankan `exit_pin` saat daftar aplikasi berubah.
2. **Di perangkat:** lima ketukan dalam tiga detik pada header (label organisasi di launcher
   multi-app, judul layar Shift pada kiosk satu aplikasi) membuka prompt PIN. PIN yang benar
   menjeda penahanan kiosk selama 15 menit (`stopLockTask` + home sistem); resume berikutnya
   setelah jeda berakhir mengunci lagi.
3. **Throttle:** lima PIN salah mengunci prompt lima menit.

## Konsekuensi

- PIN 4–8 angka tetap bisa ditebak offline dari verifier oleh orang yang bisa membaca kebijakan
  (admin dengan akses kebijakan, atau root di perangkat). Verifier mencegah PIN terbaca biasa,
  bukan serangan brute force offline.
- Kiosk satu aplikasi milik aplikasi lain (bukan agent) tidak punya gesture ini; jalur keluar
  di sana tetap dari dashboard (hapus rule kiosk).
- Terbukti di TC22: kiosk terkunci, PIN admin membuka kunci, kiosk dibersihkan lagi.
