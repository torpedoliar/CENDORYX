# Wizard setup pertama dan 2FA dengan QR (MDM, Linux)

Sama seperti Windows (`10-Instalasi-MDM/Windows/11-Wizard-Setup-dan-2FA-MDM.md`), hanya lokasi kode setup dan cara membuka dashboard yang berbeda. Sumber:
`web/src/pages/setup/SetupPage.tsx`, `web/src/pages/settings/SecurityCard.tsx`,
`server/internal/httpapi/setup.go`, `server/internal/httpapi/account_security.go`.

## 1. Buka dashboard

Dari LAN: `http://IP_SERVER:8080`. Dari komputer lain yang tidak sejaringan:
`ssh -L 8080:127.0.0.1:8080 USER@IP_SERVER` lalu buka `http://localhost:8080`. Lewat reverse proxy:
`https://mdm.perusahaan.com`.

## 2. Kode setup

```bash
sudo cat /var/lib/cendoryx/setup-code.txt
```

Tempel di langkah pertama wizard. Berkas hilang setelah setup selesai.

## 3. Langkah wizard

1. **Kode setup**
2. **Organisasi**: nama org, lokasi, zona waktu, grup pertama
3. **Admin pertama**: nama, email, kata sandi (min. 12 karakter)
4. **2FA** (opsional sekarang)
5. **Alamat**: URL dashboard + alamat perangkat `host:8443`
6. **Periksa** -> **Selesaikan setup** -> login

## 4. 2FA dengan QR

Di langkah admin, centang **Nyalakan login dua faktor sekarang**. Kotak menampilkan:

- **QR** (svg, dibuat offline oleh dashboard),
- **secret** teks di samping QR,
- kolom **Kode 6 digit saat ini**.

1. Buka authenticator di ponsel -> **Scan QR code**.
2. Kamera tidak bisa? Pilih entri manual dan ketik secret.
3. Masukkan kode 6 digit -> lanjut.

Setelah setup, aktifkan/nonaktifkan dari **Pengaturan → Autentikasi dua faktor** (perlu kata sandi
saat ini; sesi berakhir setelah perubahan).

Simpan secret teks di tempat aman (cadangan bila ponsel hilang). Jangan menyimpannya di server.

## 5. Verifikasi berhasil

- Login ulang meminta kode 6 digit (bila 2FA aktif).
- Kartu 2FA menampilkan **Aktif**.
- `curl -fsS http://127.0.0.1:8080/readyz` = 200.

## 6. Kalau gagal

| Gejala | Solusi |
|---|---|
| Kode setup ditolak | baca ulang berkas; kode sekali pakai dan hilang setelah sukses |
| QR tidak terbaca | ketik secret manual; perbesar tampilan |
| Kode 6 digit ditolak | sinkronkan jam ponsel; pastikan secret tersalin utuh |
| Lupa kata sandi admin | restore backup (`00-Panduan/91-Rollback-dan-Pemulihan.md`) atau hubungi vendor |
