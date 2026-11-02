# ADR 0029: Publish policy dan token enrollment — revisi optimistis, versi immutable, token sekali tampil

**Status:** Diterima (2026-11-02). Aliran C Gelombang 1 ([rencana kerja paralel](../workplan-parallel.md)). Melanjutkan [ADR 0014](0014-enrollment-policy-model.md) (model policy & token) dan [ADR 0017](0017-backend-foundation.md) (skema 0001), serta mengikuti aturan audit [ADR 0025](0025-admin-audit-trail.md).

## Masalah
Migrasi 0001 sudah punya tabel `policy`, `policy_version` (satu draft per policy) dan `enrollment_token` (hash, kedaluwarsa, batas pemakaian) dengan RLS, tetapi tidak ada jalur tulis. Tiga hal belum terjawab: (1) bagaimana dua admin yang menyunting draft yang sama tidak saling menimpa diam-diam, (2) bagaimana versi yang sudah terbit dijamin tidak berubah padahal role runtime perlu `UPDATE` untuk menerbitkan draft, dan (3) bagaimana token bearer enrollment diterbitkan tanpa pernah tersimpan dalam bentuk mentah, lalu ditukar agent secara atomik tanpa sesi admin.

## Keputusan

### Policy
1. **Token revisi pada `policy.revision`** (migrasi 0007). Setiap simpan draft dan setiap publish menaikkan revisi. Klien wajib mengirim revisi yang terakhir ia baca; `UPDATE policy ... WHERE revision = $n` sekaligus memeriksa revisi dan mengambil kunci baris, sehingga dua penulis dengan revisi sama terserialisasi: satu berhasil, yang lain mendapat **409**. Policy yang tidak terlihat (tidak ada atau milik tenant lain) dibaca sebagai **404**, tidak dapat dibedakan.
2. **Endpoint.**
   - `GET /v1/policies` dan `GET /v1/policies/{id}` (beserta versi, terbaru dulu, maks. 100) — kapabilitas `devices.read`.
   - `PUT /v1/policies/{id}/draft` body `{"revision": n, "rules": {...}}` — `policies.write`. `rules` wajib objek JSON (sesuai CHECK jsonb), maks. 64 KiB, field tak dikenal ditolak. Bila belum ada draft, dibuat sebagai versi berikutnya; bila ada, isinya diganti.
   - `POST /v1/policies/{id}/publish` body `{"revision": n}` — `policies.publish` (owner, admin). Draft berubah menjadi `published` dengan `published_at`; tanpa draft → **409**.
3. **Versi terbit immutable, ditegakkan trigger.** Role runtime memegang `UPDATE` hanya pada kolom `rules, state, published_at` (grant per kolom). Trigger `policy_version_guard` menolak `UPDATE` apa pun pada baris yang sudah `published` dan melarang kolom identitas berpindah. `DELETE` tidak diberikan. Jadi versi lama selalu dapat direkonstruksi persis seperti saat diterbitkan.
4. **Audit dalam transaksi yang sama.** `policy.draft_save` (setiap simpan adalah transisi isi) dan `policy.publish` (dengan `version_id`, `version_number`, `revision`). Penolakan (409/404) tidak menulis jejak.
5. **Membuat policy baru belum lewat API.** Satu policy per grup (UNIQUE di 0001); pembuatannya ikut alur pembuatan grup yang belum ada. Role runtime karena itu tidak diberi `INSERT` pada `policy`.

### Token enrollment
6. **Token mentah tampil sekali.** `POST /v1/enrollment-tokens` (`enrollment.issue`, owner/admin) membuat 256 bit acak (base64url, aman untuk QR), menyimpan **hanya SHA-256-nya**, dan mengembalikan token mentah di respons **201** itu saja. `GET /v1/enrollment-tokens` tidak punya field token maupun hash. Server tidak pernah mencatat token mentah ke log.
7. **Masa berlaku & pemakaian.** Default 24 jam, rentang 60 detik – **7 hari**; `max_uses` default **1**, maks. 10.000. Ini menyempitkan ADR 0014 (yang menawarkan 30/90 hari dan "tanpa batas"): QR berisi rahasia bearer yang dicetak di kertas, jadi umurnya dibatasi. Token untuk staging massal tetap mungkin dengan `max_uses` besar dan diterbitkan ulang mingguan.
8. **Grup divalidasi di bawah RLS.** Grup tenant lain dibaca "tidak ditemukan" (400), bukan bocor sebagai pelanggaran FK.
9. **Cabut sekali, final.** `POST /v1/enrollment-tokens/{id}/revoke` idempoten: cabut kedua mengembalikan token apa adanya tanpa jejak kedua. Trigger `enrollment_token_guard` membuat pencabutan final dan semua kolom saat-terbit (hash, grup, alamat server, kedaluwarsa, batas) tidak bisa diubah; `uses_count` hanya bisa naik. Perangkat yang sudah terdaftar tidak terpengaruh (ADR 0014).
10. **Penukaran atomik tanpa sesi** — `RedeemEnrollmentToken(ctx, rawToken, now)` di store, **belum ada rute HTTP**. Agent tidak punya sesi, jadi tidak punya tenant. Migrasi 0007 menambah policy RLS sempit: baris `enrollment_token` terlihat/dapat diubah bila `token_hash` sama dengan GUC `app.enrollment_token_hash`. Pemanggil hanya bisa menunjuk satu baris dengan mengetahui hash rahasia 256 bit; tanpa GUC tidak ada baris yang terlihat. Satu `UPDATE ... SET uses_count = uses_count + 1 WHERE revoked_at IS NULL AND expires_at > now AND uses_count < max_uses` memeriksa dan menaikkan sekaligus; dua penukaran serentak token sekali pakai terserialisasi pada kunci baris dan **tepat satu** berhasil. Tenant diambil dari baris token, lalu jejak `enrollment.redeem` (aktor `agent`, `enrollment-token:<id>`) ditulis di transaksi yang sama.
11. **Alasan penolakan dibedakan hanya di dalam.** Store mengembalikan `ErrEnrollmentExpired/Revoked/Exhausted/NotFound` untuk log dan tes. Endpoint agent nanti **wajib** menjawab semuanya dengan satu status generik agar status token tidak bisa diintip.
12. **`server_address`** diturunkan dari host permintaan admin (skema mengikuti aturan `X-Forwarded-Proto` yang sama dengan cookie). Ini sementara sampai deployment menetapkan URL publik terkonfigurasi.

### Bersama
13. Semua tulis: `requireWriteOrigin` (ADR 0024) di depan sesi, tenant dari sesi, aktor dari sesi (email + `actor_id` immutable), `writeStoreError` untuk kegagalan penyimpanan tanpa membocorkan pesan database. Paginasi `page_size` di-clamp 100.

## Grant role runtime (`dev/app-role.sql`)
`SELECT` pada ketiga tabel; `UPDATE (revision, updated_at)` pada `policy`; `INSERT` + `UPDATE (rules, state, published_at)` pada `policy_version`; `INSERT` + `UPDATE (uses_count, revoked_at)` pada `enrollment_token`. Tidak ada `DELETE`.

## Yang dikorbankan / batasan (jujur)
- **GUC hash bukan pertahanan terhadap SQL arbitrer** (sama seperti `app.tenant_id`, ADR 0017): klien yang bisa menjalankan SQL pada koneksi aplikasi bisa menyetelnya. Tetapi ia tetap harus tahu hash token, yang tidak pernah keluar dari database lewat API.
- **Penukaran belum membuat device.** `RedeemEnrollmentToken` hanya mengonsumsi pemakaian dan mengembalikan tenant+grup. Penyisipan `device` (dan grant `INSERT` pada `device`) dikerjakan saat jalur agent (Gelombang 2, D2) dibangun, sebaiknya di transaksi yang sama — fungsi ini perlu diperluas, bukan dipanggil terpisah.
- **Tidak ada rate limit** pada penukaran karena rutenya belum ada; endpoint agent wajib menambahkannya.
- **Wi-Fi di QR** (kolom `wifi_ssid`, `wifi_password_ciphertext`) belum diisi: enkripsi aplikasi dan pengelolaan kunci belum diputuskan.
- **Validasi isi `rules`** baru sebatas "objek JSON". Skema per bagian (keamanan, aplikasi, web, kiosk, lokasi, pembaruan — ADR 0014) dan ringkasan kalimat biasa menyusul bersama editor UI.
- **Draft bisa disimpan setiap ketukan** dan setiap simpan menulis jejak. UI sebaiknya menyimpan saat pengguna menekan Simpan, bukan autosave per tombol.
- **CORS** kini mengizinkan metode `PUT` untuk origin terdaftar (dibutuhkan `PUT .../draft` dari dashboard lintas-origin).

## Verifikasi
- **Integrasi PostgreSQL sebagai `cendoryx_app`:** publish tanpa draft ditolak; simpan draft → revisi 1, versi 1 draft; simpan kedua mengubah baris yang sama; revisi basi ditolak untuk simpan dan publish tanpa jejak tambahan; publish → versi 1 `published`, satu jejak `policy.publish` dengan aktor benar; `UPDATE`/`DELETE` versi terbit oleh role runtime gagal; versi 2 terbit tanpa mengubah versi 1; tenant B tidak bisa membaca/menyimpan/menerbitkan policy A; dua simpan serentak dengan revisi sama → tepat satu sukses, satu konflik.
- **Token:** terbit menyimpan hash yang cocok; grup tenant lain ditolak; dua penukaran sukses lalu `exhausted`; token tak dikenal `not found`; kedaluwarsa dan dicabut ditolak; cabut tenant lain `not found`, cabut kedua idempoten dengan satu jejak; daftar terisolasi per tenant; tanpa GUC role runtime melihat 0 token; menurunkan `uses_count` dan membatalkan pencabutan ditolak trigger; **lima putaran dua penukaran serentak token sekali pakai → tepat satu sukses tiap putaran**.
- **Handler:** semua role bisa membaca policy; draft/publish hanya owner/admin, role lain 403 tanpa menyentuh store; validasi body (bukan JSON, revisi hilang/negatif, rules bukan objek, field tak dikenal, nilai tambahan, body > 64 KiB) → 400; revisi basi dan publish tanpa draft → 409; origin asing → 403 sebelum store; token mentah hanya di respons terbit, hash yang diterima store cocok, default 24 jam / 1 pemakaian, daftar tanpa field token; TTL di luar 60 s–7 hari dan `max_uses` 0 → 400; role selain owner/admin → 403.
