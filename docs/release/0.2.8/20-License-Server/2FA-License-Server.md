# 2FA dengan QR di License Server

Berlaku untuk ketiga cara pemasangan (Windows MSI, Linux, Docker). Sumber:
`server/internal/licenseserver/ui/index.html`, `server/internal/licenseserver/ui/app.js`
(diff 2FA QR 0.2.8), `server/internal/licenseserver/a2_security_test.go`.

Konsol License Server mewajibkan 2FA TOTP untuk owner dan operator. Di 0.2.8 setiap panel yang
menampilkan secret juga menampilkan **QR** di sampingnya (dibuat offline di browser; server tanpa
internet tetap bisa).

## 1. Di mana QR muncul

| Panel | Kapan |
|---|---|
| Wizard setup pertama | saat mendaftarkan 2FA TOTP owner |
| Pendaftaran mandiri | akun lama yang belum 2FA, saat login |
| Pengaturan → Keamanan 2FA saya | owner mengaktifkan 2FA untuk akunnya |
| Keamanan → aktivasi 2FA | saat mengaktifkan 2FA operator yang ada |
| Keamanan → operator baru | saat membuat operator baru dengan 2FA |

## 2. Langkah pindai QR

1. Buka aplikasi authenticator di ponsel.
2. Pilih **Scan QR code** / **Pindai kode QR** dan arahkan ke QR di layar.
3. Bila kamera tidak tersedia, ketik **secret** teks di bawah QR secara manual.
4. Ketik kode 6 digit yang muncul ke kolom verifikasi, lalu klik tombol verifikasi/aktifkan.
5. Setelah aktif, sesi dicabut dan Anda login ulang memakai kode.

Cadangan: simpan secret teks di tempat aman (perangkat 2FA hilang). Jangan simpan di server.

## 3. Wizard setup pertama

1. Buat akun owner (email + kata sandi).
2. Panel **2FA TOTP Wajib untuk akun Owner** menampilkan QR + secret.
3. Pindai, masukkan kode, lanjutkan.
4. Di langkah berikutnya selesaikan kunci: server baru = unduh Paket Pemulihan dan simpan offline; server pengganti = **Opsi B: Pulihkan Paket Pemulihan** (lihat `../00-Panduan/Memahami-Kunci.md`).
5. Boleh memilih **Lewati untuk sekarang** (tidak disarankan): operasi sensitif tetap tertutup
   sampai 2FA aktif.

## 4. Operator

- Owner membuat operator baru: QR untuk operator itu ditampilkan sekali; operator memindainya saat login pertama.
- Operator yang kehilangan 2FA: owner lain me-reset dari menu **Keamanan** (daftar **Operator**, aksi `reset_2fa`, butuh step-up owner). Secret tidak pernah dikirim ke pemanggil.

## 5. Verifikasi berhasil

- Login berikutnya meminta kode 6 digit.
- Menu **Keamanan** (daftar **Operator**) menampilkan status 2FA aktif untuk akun itu.
- Audit berisi entri `operator.2fa_reset` bila pernah di-reset.

## 6. Kalau gagal

| Gejala | Solusi |
|---|---|
| QR tidak terbaca | ketik secret manual; perbesar layar |
| Kode ditolak | sinkronkan jam ponsel; pakai kode terbaru |
| 2FA hilang total | owner lain reset; atau restore dari backup + recovery pack |
| Operasi sensitif tertutup | aktifkan 2FA dulu (pesan di UI menjelaskan) |
