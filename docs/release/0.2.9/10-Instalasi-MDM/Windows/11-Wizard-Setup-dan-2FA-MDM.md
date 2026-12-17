# Wizard setup pertama dan 2FA dengan QR (MDM, Windows)

Dijalankan setelah MSI selesai (`10-Instalasi-MDM-Windows-MSI.md`). Sumber:
`web/src/pages/setup/SetupPage.tsx`, `web/src/pages/settings/SecurityCard.tsx`,
`web/src/components/QrCode.tsx`, `server/internal/httpapi/setup.go`,
`server/internal/httpapi/account_security.go`.

> Status: alur wizard dibaca dari kode; 2FA QR tersedia sejak 0.2.8. Menjalankan wizard pada
> instalasi nyata belum dilakukan di mesin ini.

## 1. Buka dashboard

Dari server: `http://localhost:8080` (ganti port bila berbeda). Dari komputer lain, lewat
reverse proxy HTTPS (`https://mdm.perusahaan.com`) atau tunnel SSH
(`ssh -L 8080:127.0.0.1:8080 user@server`).

## 2. Langkah wizard

1. **Kode setup**: tempel kode dari `setup-code.txt` (Windows:
   `Get-Content "$env:ProgramData\Cendoryx\data\setup-code.txt"`). Kode hilang setelah setup.
2. **Organisasi**: nama organisasi, lokasi pertama, zona waktu (mis. `Asia/Jakarta`),
   grup perangkat pertama.
3. **Admin pertama**: nama, email (untuk login), kata sandi (**minimal 12 karakter**), ulangi.
4. **2FA (opsional, bisa dinyalakan sekarang)**: centang **Nyalakan login dua faktor sekarang**.
   QR muncul (lihat bagian 3).
5. **Alamat**: URL dashboard (mis. `https://mdm.perusahaan.com`) dan alamat perangkat
   (`host:port`, mis. `mdm-agent.perusahaan.com:8443`). Alamat perangkat tidak boleh localhost.
6. **Periksa** lalu **Selesaikan setup**.
7. Login dengan akun baru. Bila 2FA dinyalakan, login meminta kode 6 digit setelah kata sandi.

## 3. 2FA dengan QR

Tampilan: kotak QR di kiri, **secret** teks di kanan, lalu kolom kode 6 digit.

1. Buka aplikasi authenticator di ponsel (Google Authenticator, Microsoft Authenticator,
   atau yang kompatibel TOTP).
2. Pilih **Scan QR code** / **Pindai kode QR**, arahkan kamera ke QR di layar.
3. Bila kamera tidak bisa (layar jarak jauh, QR buram): pilih **Enter setup key** /
   **Masukkan kunci secara manual** dan ketik secret teks yang ditampilkan di bawah QR.
4. Aplikasi menampilkan entri `Cendoryx (<email>)`. Ketik kode 6 digit yang tampil ke kolom
   **Kode 6 digit saat ini**, lalu lanjut/simpan.

Catatan:

- QR berisi URI `otpauth://` yang sama dengan isi secret. Kode QR dibuat offline oleh dashboard
  (tidak ada permintaan ke internet), jadi tetap jalan di server tanpa internet.
- Jam ponsel dan server harus benar: kode TOTP hanya cocok dalam ±30 detik. Bila kode ditolak,
  sinkronkan jam aplikasi authenticator.
- **Simpan kunci teks** (secret) di tempat aman sebagai cadangan bila ponsel hilang. Jangan
  simpan di server atau di formulir instalasi.

## 4. Mengaktifkan/menonaktifkan 2FA setelah setup

**Pengaturan → Autentikasi dua faktor** (kartu di halaman Pengaturan):

- **Aktifkan 2FA**: masukkan kata sandi saat ini -> QR + secret muncul -> pindai -> masukkan kode 6 digit -> Aktifkan.
  Sesi berakhir setelah 2FA aktif; login lagi dengan kode.
- **Nonaktifkan 2FA**: konfirmasi dengan kata sandi saat ini. Sesi juga berakhir.

2FA bersifat opt-in untuk admin MDM; setiap akun mengaktifkannya sendiri.

## 5. Verifikasi berhasil

- Login ulang: diminta kode 6 digit.
- **Pengaturan → Autentikasi dua faktor** menampilkan badge **Aktif**.
- `Cendoryx` log tidak menampilkan error 500 saat login.

## 6. Kalau gagal

| Gejala | Solusi |
|---|---|
| Kode setup ditolak | Pastikan membaca berkas terbaru; kode hilang setelah setup sukses. Jalankan ulang wizard dari halaman login |
| QR tidak terbaca kamera | Perbesar layar, atau ketik secret manual |
| Kode 6 digit ditolak | Periksa jam ponsel/server; tunggu kode berikutnya; pastikan secret tersalin lengkap |
| Lupa kata sandi admin | Lihat `00-Panduan/91-Rollback-dan-Pemulihan.md` (restore backup adalah cara paling aman) |

## 7. Rollback

2FA tidak mengubah data; menonaktifkannya cukup dari kartu yang sama. Bila akun terkunci total,
pulihkan dari backup pra-perubahan atau hubungi vendor.
