# Wizard setup pertama dan 2FA dengan QR (MDM, Docker)

Setelah stack Docker berjalan (`30-Instalasi-MDM-Docker.md`). Isi wizard sama dengan Windows/Linux;
yang berbeda hanya cara membaca kode setup.

## 1. Buka dashboard

`http://127.0.0.1:8902` (layanan web) atau `http://127.0.0.1:8080` (API langsung), atau lewat reverse
proxy HTTPS.

## 2. Kode setup

```bash
docker compose --env-file .env -f compose.prod.yml exec api cat /var/lib/cendoryx/data/setup-code.txt
```

## 3. Langkah wizard

1. Kode setup
2. Organisasi (nama, lokasi, zona waktu, grup pertama)
3. Admin pertama (email, kata sandi min. 12 karakter)
4. 2FA opsional (lihat bagian 4)
5. Alamat: URL dashboard + `host:8443` untuk perangkat
6. Periksa -> Selesaikan setup -> login

## 4. 2FA dengan QR

Centang **Nyalakan login dua faktor sekarang** di langkah admin:

1. QR muncul di layar (dibuat offline oleh dashboard), secret teks di sampingnya.
2. Pindai QR dengan authenticator, atau ketik secret manual.
3. Masukkan kode 6 digit untuk konfirmasi.

Setelah setup: **Pengaturan → Autentikasi dua faktor** untuk mengaktifkan/menonaktifkan
(perlu kata sandi saat ini; sesi berakhir setelah perubahan). Simpan secret teks sebagai cadangan.

## 5. Verifikasi berhasil

- `curl -fsS http://127.0.0.1:8080/readyz` = 200.
- Login meminta kode 6 digit bila 2FA aktif.
- Dashboard menampilkan peta (bila paket peta sudah dipasang) dan status lisensi.

## 6. Kalau gagal

| Gejala | Solusi |
|---|---|
| Kode setup ditolak | berkas dibaca dari container yang benar; kode sekali pakai |
| QR tidak terbaca | ketik secret manual |
| Kode 6 digit ditolak | sinkronkan jam ponsel |
| Lupa kata sandi admin | restore dari backup Docker (`deploy/restore.sh`) atau hubungi vendor |
