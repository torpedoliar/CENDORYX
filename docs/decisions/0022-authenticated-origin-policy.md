# ADR 0022: Kebijakan origin API terautentikasi dan login dashboard

**Status:** Diterima (2026-11-01). Melengkapi ADR 0018 (CORS demo) dan ADR 0019 (sesi).

## Masalah
Sesi disimpan di cookie `HttpOnly` dengan `SameSite=Strict` (ADR 0019). Dua akibatnya baru terasa saat dashboard hendak memakainya:
1. Halaman di origin lain tidak boleh membaca respons API, jadi perlu CORS **dengan** credentials — sementara satu-satunya aturan yang ada (ADR 0018) adalah "origin loopback apa pun, tanpa credentials" untuk API demo.
2. Bila halaman berada di **situs** lain (domain registrable berbeda), browser tidak mengirim cookie `Strict` sama sekali, sekeras apa pun CORS-nya.

## Keputusan
1. **Allowlist eksplisit.** `CENDORYX_ALLOWED_ORIGINS` berisi daftar origin persis (`skema://host[:port]`). Hanya origin di daftar yang menerima `Access-Control-Allow-Credentials: true`. Wildcard, path, query, atau kredensial di URL **ditolak saat start**, bukan diabaikan.
2. **Default aman: same-origin.** Daftar kosong berarti tidak ada cross-origin ber-credentials; API tetap bisa dipakai dari origin yang sama (mis. dashboard dilayani reverse proxy yang sama).
3. **API demo tidak berubah.** Origin loopback tetap dilayani, tetapi **tanpa** credentials, sehingga halaman lokal yang iseng tidak bisa menempelkan cookie ke endpoint tanpa autentikasi itu.
4. **Preflight dijawab terpusat.** `OPTIONS` dari origin yang diizinkan → 204 dengan metode/header yang diizinkan; dari origin lain → 403. Tidak ada lagi rute `OPTIONS` khusus per endpoint.
5. **Cookie tetap `SameSite=Strict`.** Cross-origin yang masih **satu situs** (mis. `localhost:5173` → `localhost:18778`, atau `app.example.com` → `api.example.com`) bekerja. Lintas situs tidak, dan itu memang tujuannya: perlindungan CSRF berasal dari `Strict` + allowlist + `Content-Type: application/json`, bukan dari token CSRF yang belum ada.
6. **Mode aplikasi ditemukan, bukan dikonfigurasi.** Dashboard memanggil `GET /v1/auth/me` **tanpa** credentials lebih dulu: `404` berarti server tanpa endpoint auth (API demo) → mode demo dengan data langsung; `401` berarti auth aktif → panggil ulang dengan cookie. Tanpa urutan ini, API demo akan salah dianggap "butuh login" karena CORS-nya menolak credentials.
7. **Credentials hanya dikirim saat sesi aktif.** Panel data mengirim `credentials: "include"` hanya di mode sesi; di mode demo ia memakai `omit` sesuai aturan ADR 0018.

## Konsekuensi & batasan yang disengaja
- Dashboard **lintas situs** tidak didukung tanpa mengubah kebijakan cookie. Untuk produksi, tempatkan dashboard dan API di belakang origin/host yang satu situs (dan sediakan TLS di reverse proxy).
- Belum ada token CSRF. Sebelum operasi tulis pertama, keputusan ini harus ditinjau: `Strict` + allowlist melindungi, tetapi `POST` dari subdomain bersaudara yang rentan XSS tetap mungkin.
- Dashboard kini menampilkan identitas **nyata** (nama, peran, tenant sebagai id pendek). Nama tenant dan kuota kursi masih berasal dari data contoh, jadi blok kursi **disembunyikan** di mode sesi sampai ada endpoint lisensi/tenant.
- `SameSite=Strict` berarti klik tautan dari aplikasi lain ke dashboard akan mendarat tanpa cookie; pengguna akan melihat halaman login sekali. Dapat diterima untuk alat operasional.
- Belum ada penyegaran sesi otomatis dan tidak ada pengalihan saat sesi kedaluwarsa di tengah pemakaian: permintaan berikutnya gagal (panel menampilkan pesan "belum punya sesi") dan pengguna kembali ke halaman login saat memuat ulang. Sesi 8 jam.

## Verifikasi
- **Unit:** origin di daftar → `Allow-Origin` persis + `Allow-Credentials: true`; origin lain → tanpa header dan preflight 403; daftar kosong → tidak ada cross-origin ber-credentials; parsing allowlist menolak wildcard/path/query/kredensial dan menormalkan garis miring akhir.
- **Browser (Chrome headless):** dashboard di `localhost:5173` + API di `localhost:18778` → halaman login muncul, login nyata berhasil, 5 perangkat tampil, badge "Authenticated", nama admin dari sesi, metrik kursi tersembunyi; muat ulang mempertahankan sesi lewat `/v1/auth/me`; sign-out mengembalikan ke login dan sesi tetap hilang setelah muat ulang.
- **Regresi mode demo:** `?api=` menunjuk API demo (tanpa endpoint auth) → tidak ada halaman login, 5 baris tampil, badge `demo-unauthenticated` dan metrik kursi tetap ada.
