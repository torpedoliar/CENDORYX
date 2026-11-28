# ADR 0020: Throttling sign-in — kunci per alamat dan kuota per klien

**Status:** Diterima (2026-10-31). Melengkapi ADR 0019: login kini punya batas laju dan kunci sementara. Tidak mengubah keputusan lain ADR 0019.

## Masalah
argon2id memakai ~19 MiB dan dua putaran per percobaan. Tanpa pembatas, beberapa ratus permintaan per detik sudah cukup untuk menghabiskan CPU — jadi pembatasan adalah pertahanan ketersediaan **dan** anti brute force, bukan pengerasan tambahan. ADR 0019 secara eksplisit menyebut ketiadaan ini sebagai penghalang sebelum dibuka ke jaringan.

## Keputusan
1. **Dua lapis yang saling melengkapi.**
   | Lapis | Kunci | Lokasi | Tujuan |
   |---|---|---|---|
   | Kuota per klien | alamat IP pemanggil | memori proses (token bucket) | menghentikan satu sumber yang menyemprot banyak akun |
   | Kunci per alamat | SHA-256(email huruf kecil) | tabel `login_throttle` | menghentikan tebakan pada satu akun, bertahan setelah restart |
   Kuota klien **hanya memakai token saat percobaan gagal**; login sukses menghapus bucket. Kantor di belakang satu NAT tidak saling mengunci karena salah ketik, dan pengguna yang keliru mengetik lalu benar tidak dihukum.
2. **Tangga kunci, bukan satu angka.** Kegagalan ke-5 mengunci 1 menit, lalu 2, 4, 8, maksimum 15 menit. Jendela hitung 1 jam: kegagalan yang lebih lama dari itu memulai hitungan baru, sehingga salah ketik yang berjauhan tidak pernah menumpuk jadi kunci. Login sukses menghapus barisnya.
3. **Tanpa kaitan ke `admin_user`.** Baris throttle hanya menyimpan hash alamat, bukan id akun. Akibatnya alamat yang tidak terdaftar menumpuk kegagalan dan menerima 429 **persis** seperti alamat yang terdaftar, sehingga status 429 tidak bisa dipakai menebak email mana yang ada. Tabel juga tidak bisa dibaca sebagai daftar "siapa yang mencoba masuk".
4. **Kebijakan di Go, aritmetika di SQL.** `auth.LoginPolicy.Lockout` adalah fungsi murni yang diuji tanpa database. Penghitung kegagalan bertambah atomik lewat satu `INSERT … ON CONFLICT … RETURNING` (jendela diterapkan di sana), lalu kunci dipasang lewat `UPDATE … GREATEST(...)` sehingga dua percobaan yang berbarengan tidak pernah **memendekkan** kunci. Karena durasi dihitung dari angka yang dikembalikan penyimpanan, hitungan yang sudah kedaluwarsa tidak bisa menghasilkan kunci.
5. **Diperiksa sebelum kredensial.** Kunci dibaca sebelum `FindAdminByEmail`, argon2, dan TOTP. Alamat terkunci tidak menyentuh pekerjaan mahal maupun tabel akun — dan itu diuji dengan menghitung pemanggilan store.
6. **Jawaban.** Kegagalan kredensial tetap **401** dengan pesan generik. Saat terkunci: **429** dengan header `Retry-After` dan `retry_after_seconds` di body. Percobaan yang **memicu** kunci tetap 401, tetapi membawa `retry_after_seconds` supaya orang tahu harus menunggu, bukan mencoba password keenam.
7. **Proxy.** `X-Forwarded-For` hanya dibaca bila proxy dinyatakan tepercaya: `CENDORYX_TRUST_PROXY=<jumlah proxy>` (atau daftar proxy tepercaya di Pengaturan → Jaringan). Jumlahnya harus sama dengan banyak proxy yang benar-benar APPEND ke header, dihitung dari kanan; entri di kirinya diabaikan karena bisa dikarang klien. Tanpa pernyataan itu setiap klien bisa mengarang alamat baru per permintaan dan kuota menjadi tak berarti.
8. **Fail-closed pada pembacaan, longgar pada pencatatan.** Gagal membaca throttle → **500**, tanpa verifikasi kredensial. Gagal mencatat kegagalan → tetap **401** (percobaan sudah ditolak; kegagalan pencatatan hanya dilaporkan ke log) karena lapis kuota klien tetap berjalan.

## Konfigurasi
| Variabel | Default | Rentang | Arti |
|---|---|---|---|
| `CENDORYX_LOGIN_MAX_ATTEMPTS` | 5 | 1–20 | kegagalan berurutan yang memicu kunci pertama |
| `CENDORYX_LOGIN_LOCK_SECONDS` | 60 | 1–3600 | durasi kunci pertama |
| `CENDORYX_LOGIN_LOCK_MAX_SECONDS` | 900 | 1–86400, ≥ durasi dasar | batas atas kunci |
| `CENDORYX_LOGIN_IP_BURST` | 10 | 1–10000 | kegagalan yang ditoleransi sekaligus per klien |
| `CENDORYX_LOGIN_IP_PER_MINUTE` | 20 | 1–100000 | pengisian ulang kuota per menit |
| `CENDORYX_TRUST_PROXY` | mati | jumlah proxy | ambil entri ke-N dari kanan `X-Forwarded-For` (bundled nginx saja = 1; host proxy + bundled nginx = 2) |
Nilai di luar rentang menggagalkan start proses, bukan diam-diam dijepit.

## Konsekuensi & batasan yang disengaja
- **Kunci adalah vektor DoS.** Siapa pun yang tahu sebuah email bisa mengunci akun itu hingga 15 menit. Ini diterima untuk Fase 0 karena kuncinya sementara dan bertahap; alternatif yang lebih tahan DoS (delay progresif tanpa penolakan total, atau kunci hanya per pasangan alamat+IP) belum diadopsi. Belum ada notifikasi ke pemilik akun saat terkunci, dan belum ada jalur buka-kunci oleh admin — keduanya perlu sebelum produksi.
- **Kuota klien bersifat per proses.** Ia hilang saat restart dan tidak dibagi antar replika, jadi N replika berarti N kali anggaran. Sebelum scale-out, lapis ini harus memakai penyimpanan bersama (Redis/PostgreSQL). Kunci per alamat sudah persisten sehingga tidak terpengaruh.
- **Di belakang proxy tanpa pernyataan proxy tepercaya** semua klien berbagi satu bucket (alamat proxy) dan bisa saling mengunci. Itu pilihan aman sebagai default karena header bisa dipalsukan; deployment wajib menyatakan jumlah proxy yang benar dan memastikan hanya proxy itu yang bisa APPEND ke header.
- **Belum ada:** pemulihan akun, reset MFA, rotasi sesi, batas idle, dan aliran audit keamanan append-only. Baris `login_throttle` hanya menyimpan hash + penghitung + waktu; ia bukan catatan audit yang bisa dibaca operator. Klaim "tidak bisa dibaca sebagai daftar" harus dibaca apa adanya: tabel tidak memuat alamat, tetapi karena alamat berentropi rendah, pembaca yang punya daftar kandidat masih bisa mengonfirmasi satu alamat. Kunci ber-HMAC dengan rahasia server adalah perbaikan yang mungkin, belum diadopsi (lihat [open-questions](../open-questions.md)).
- Baris throttle lebih tua dari 24 jam dibersihkan saat login berikutnya berhasil, bersama pembersihan sesi kedaluwarsa. Role runtime karena itu butuh `SELECT, INSERT, UPDATE, DELETE` pada `login_throttle`.

## Verifikasi
- **Unit:** tangga kunci (5→1m, 6→2m, …, 9→15m, 500 tidak overflow), kebijakan tidak valid tidak pernah mengunci, kunci email stabil dan ternormalisasi; limiter (burst, isi ulang, isolasi kunci, hapus, tidak pernah negatif, batas memori, jam mundur tidak memberi token, nilai tidak masuk akal dinaikkan ke 1).
- **HTTP:** 4 kegagalan tanpa kunci → ke-5 memicu kunci 60 detik → password benar tetap 429 tanpa lookup akun dan tanpa cookie; 429 untuk alamat tak dikenal identik byte-per-byte dengan alamat dikenal; sukses mereset penghitung dan kuota; kunci kedaluwarsa; kegagalan basi tidak menumpuk; kuota klien menghentikan semprotan lintas alamat; `X-Forwarded-For` diabaikan kecuali proxy dinyatakan; gagal baca throttle → 500 tanpa verifikasi; gagal catat → 401; body rusak memakai kuota.
- **Integrasi PostgreSQL 16 sebagai `cendoryx_app`:** baris kosong terbaca sebagai tanpa kegagalan, hitungan bertambah, kunci hanya memanjang, jendela mereset hitungan, hapus membersihkan baris — sekaligus membuktikan grant `login_throttle`.
- **End-to-end** (`server/dev/e2e-throttle.ps1`, 21 pemeriksaan): kunci mengalahkan password benar, kunci kedaluwarsa lalu login berhasil dan `/v1/devices` 200, kuota klien memotong alamat ketiga dan juga memblokir login valid dari klien yang sama, serta empat ejaan alamat berbagi satu penghitung (ADR 0021).

## Amandemen (2026-11-01, setelah review kode)
1. **Ukuran kunci dibatasi, bukan hanya jumlahnya.** Entri pertama `X-Forwarded-For` kini hanya dipakai bila bisa di-parse sebagai alamat IP; nilai lain jatuh ke alamat peer. Ini menutup dua hal: header bisa mencapai 1 MiB sehingga 4.096 kunci berarti memori raksasa, dan dua ejaan IPv6 untuk satu klien sempat menghasilkan dua anggaran. `MaxHeaderBytes` diset 32 KiB sebagai lapis kedua.
2. **Kuota klien memakai satu operasi atomik** (`Take`: periksa dan potong dalam satu kunci mutex). Sebelumnya `Allowed` dan `Spend` terpisah, sehingga hingga `burst` permintaan bersamaan bisa lolos melebihi sisa anggaran. Arti "hanya kegagalan memakai token" berubah menjadi "setiap percobaan memakai token, dihapus saat berhasil"; perilaku bagi pengguna sama karena login sukses memang selalu menghapus bucket.
3. **Jam TOTP yang meleset dihitung sebagai kegagalan kredensial.** Pengguna sah dengan jam perangkat yang menyimpang bisa terkunci sendiri setelah lima percobaan. Belum ada jalur buka-kunci; panduan operasi untuk sementara: sinkronkan jam (NTP) sebelum melapor.
