# ADR 0018: Irisan vertikal pertama — read API demo dan role aplikasi least-privilege

**Status:** Diterima (2026-10-31). Ini **bukan** autentikasi dan bukan fitur produksi.

## Konteks
Fondasi backend (ADR 0017) sudah punya kontrak, skema, dan proses fail-closed. Belum ada bukti bahwa kontrak, RLS, dan UI benar-benar cocok.

## Keputusan
1. **Endpoint `GET /v1/devices`** hanya dipasang bila `CENDORYX_DEMO_READ_API=1`. Syarat lain: alamat listen **loopback**, `CENDORYX_DEMO_TENANT_ID` berupa UUID tenant, dan `CENDORYX_DATABASE_URL` tersedia. Tanpa itu, endpoint tetap 404 seperti sebelumnya.
2. **Tenant tidak pernah diambil dari request.** Header/param yang dikirim klien diabaikan; tenant berasal dari konfigurasi server. Ini mencegah API demo terlihat seperti multi-tenant yang sudah aman.
3. **Setiap respons diberi header `X-Cendoryx-Mode: demo-unauthenticated`** dan field `mode` di body, plus peringatan log saat start. `/readyz` mengembalikan 200 dengan alasan eksplisit “authentication is not implemented”.
4. **Store membaca lewat transaksi read-only dengan `SET LOCAL app.tenant_id`**, sehingga RLS menegakkan isolasi per request dan tidak bocor antar koneksi pool. Token halaman berupa offset ter-encode base64 yang opaque, ukuran halaman dibatasi 100, error storage tidak diteruskan ke klien.
5. **CORS hanya mengizinkan origin loopback** (http/https localhost/127.0.0.1) dan tanpa credentials, agar dashboard dev bisa memanggil API. Origin lain ditolak.
6. **Role aplikasi least-privilege wajib.** `server/dev/app-role.sql` membuat `cendoryx_app` (NOSUPERUSER, NOBYPASSRLS) dengan SELECT terbatas. Server dijalankan dengan role ini, bukan superuser.
7. **Seed dev dipisah** ke `server/cmd/seed` karena pembuatan Partner/Tenant sengaja tidak diizinkan bagi role runtime (lihat ADR 0017).
8. **Dashboard punya sakelar sumber data.** Tanpa `?api=…` (atau `VITE_API_BASE`), halaman Devices tetap memakai data contoh; dengan API, panel “Live read API” menampilkan data nyata dan menyembunyikan tabel contoh.

## Temuan selama implementasi
- Menguji isolasi dengan role **superuser** memberi hasil palsu: superuser melewati RLS, dan tenant B sempat “melihat” device tenant A. Setelah memakai `cendoryx_app` (NOBYPASSRLS), isolasi terbukti benar. Ini menegaskan catatan ADR 0017 bahwa koneksi API tidak boleh memakai pemilik tabel/superuser.
- Kolom yang belum ada di backend (baterai, versi kebijakan, kepatuhan) **tidak dikarang** di UI; panel menampilkan catatan eksplisit bahwa field itu belum tersedia.

## Konsekuensi
- Belum ada autentikasi, otorisasi, maupun operasi tulis. API demo hanya untuk pengembangan lokal.
- Endpoint ini tidak boleh diaktifkan di lingkungan bersama; konfigurasi menolak bind non-loopback.
- Langkah berikutnya: autentikasi admin (argon2id + TOTP), middleware otorisasi per operasi, lalu endpoint baca untuk site/group agar UI tidak perlu menampilkan UUID pendek.
