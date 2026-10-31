# ADR 0021: Satu aturan normalisasi email admin

**Status:** Diterima (2026-11-01). Melengkapi ADR 0019 dan ADR 0020; tidak mengubah keputusan lain di keduanya.

## Masalah
Identitas login ditentukan oleh **dua** penerapan "huruf kecil": `strings.ToLower` di Go (dipakai untuk kunci throttle dan untuk menyiapkan nilai pencarian) dan `lower()` di SQL (dipakai di query akun dan di indeks unik). Keduanya tidak dispesifikasikan setara, dan `lower()` bergantung pada locale database. Selisih sekecil apa pun berarti salah satu dari dua kegagalan: satu akun punya dua kunci throttle (batas login bisa dilewati), atau akun tidak bisa dijangkau sama sekali.

Di mesin dev (PostgreSQL `en_US.utf8`) keduanya kebetulan sepakat: `lower('ΣΣ')` = `σσ` dan `lower('İ@x.com')` = `i@x.com`, sama seperti Go. Kesamaan itu hasil konfigurasi, bukan jaminan — locale Turki, collation ICU, atau aturan full-case-mapping pada PostgreSQL lain dapat memetakan karakter yang sama secara berbeda.

## Keputusan
1. **Satu aturan.** `auth.NormalizeEmail` (trim + lowercase) adalah satu-satunya normalisasi. Handler menghitungnya sekali per permintaan, lalu memakai nilai yang sama untuk pencarian akun **dan** kunci throttle, sehingga keduanya tidak mungkin berbeda pendapat tentang akun mana yang sedang dicoba.
2. **Perbandingan eksak.** `FindAdminByEmail` memakai `WHERE email = $1`, bukan `lower(email) = lower($1)`. Database tidak lagi ikut menentukan identitas. Pemanggil yang lupa menormalkan mendapat `ErrAdminNotFound` — gagal tertutup, bukan akun yang salah.
3. **Aturan yang bisa ditegakkan.** Migrasi 0004 menambahkan `CHECK (email = lower(email) AND email ~ $$^[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}$$)` dan mengganti indeks unik ekspresi `lower(email)` menjadi indeks biasa pada `email`. Dengan alamat tersimpan yang sudah lowercase ASCII, kedua sisi tidak mungkin menyimpang.
4. **Gagal keras saat migrasi.** Baris lama yang tidak memenuhi CHECK menggagalkan migrasi, bukan diam-diam menjadi tidak bisa login.

## Konsekuensi & batasan yang disengaja
- **Alamat internasional (EAI) ditolak**, misalnya `josé@perusahaan.co.id`. Fase 0 belum mendukungnya; bila nanti dibutuhkan, perlu normalisasi Unicode eksplisit (NFKC + case folding) yang tetap dijalankan di satu tempat. Dicatat di [open-questions](../open-questions.md).
- Pola regex adalah pemeriksaan kewajaran, bukan RFC 5322 lengkap. Validasi penuh bukan tujuan; tujuannya memastikan bentuk kanonik.
- Seed menulis alamat lowercase. Jalur pembuatan admin lain (nanti: undangan) wajib memakai bentuk ternormalisasi; CHECK akan menolak yang lain.
- Login tidak lagi toleran terhadap huruf besar di sisi penyimpanan. Itu disengaja: toleransi semacam itu harus datang dari satu aturan, bukan dari dua implementasi yang bisa berbeda.

## Verifikasi
- **Unit:** `NormalizeEmail` (trim, lowercase, idempoten) dan `EmailKey` yang identik untuk variasi huruf/spasi.
- **Integrasi PostgreSQL:** `INSERT` alamat `Owner@Example.com`, ` owner@…`, `josé@…`, dan `owner@example` (tanpa TLD) ditolak database; pencarian bentuk tak ternormalisasi mengembalikan `ErrAdminNotFound`; alamat hasil seed tetap ditemukan.
- **End-to-end:** empat ejaan berbeda (`owner@…`, `OWNER@…`, dengan spasi, `Owner@Sinarlogam.Example`) berbagi satu penghitung — kegagalan ke-5 mengunci, dan ejaan kanonik ikut terkunci.
