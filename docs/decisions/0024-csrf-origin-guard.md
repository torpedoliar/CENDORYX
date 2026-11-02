# ADR 0024: Perlindungan CSRF pada rute yang mengubah state

**Status:** Diterima (2026-11-02). Menyertai operasi tulis pertama (acknowledge alert).

## Masalah
Sebuah cookie `HttpOnly; SameSite=Strict` tidak bisa dibaca JavaScript, tetapi tetap dikirim otomatis oleh browser ke origin tempatnya berlaku. Dua celah yang tersisa untuk rute penulisan:
1. Halaman **sama-situs tapi beda origin** (mis. subdomain saudara `evil.example.com` ke `api.example.com`) masih mendapat cookie `Strict`, karena hitungan situs memakai domain registrable.
2. Permintaan tanpa preflight (form `text/plain`, dsb.) tidak lewat aturan CORS, jadi blokir preflight saja belum cukup.

## Keputusan
1. **Setiap rute yang mengubah state dibungkus `requireWriteOrigin`**: bila header `Origin` ada, nilainya harus sama origin dengan `Host` permintaan **atau** ada di `CENDORYX_ALLOWED_ORIGINS`. Selain itu → `403`. Ini di atas preflight CORS dan `SameSite=Strict`, bukan penggantinya.
2. **Ketiadaan `Origin` tidak ditolak.** Klien non-browser (curl, agent) tidak membawa otoritas ambien — tidak ada cookie yang ditempel otomatis — dan akan disaring oleh pemeriksaan sesi di belakangnya. Menolaknya akan mematikan otomasi sah.
3. **Perbandingan memaafkan port default** (`:80`/`:443`), karena browser menghilangkannya dari `Origin` namun `Host` bisa mencantumkannya.
4. **Tidak ada token CSRF per permintaan.** Untuk Fase 0, layer di atas cukup karena setiap penulisan JSON melewati preflight (yang menolak origin tak terdaftar) dan setiap penulisan form akan gagal decode. Token CSRF dipertimbangkan lagi bila penulisan menerima `Content-Type` non-JSON atau bila permukaan tulis tumbuh (ADR 0022 sudah menandainya).

## Konsekuensi & batasan
- **Same-origin dashboard** (rute untuk `CENDORYX_WEB_DIR`) bekerja tanpa daftar origin: `Origin` akan cocok dengan `Host`. Rute ini belum dibangun, tetapi guard tidak menghalanginya.
- **Proksi harus meneruskan `Host` dan `Origin` apa adanya**; proksi yang menulis ulang `Origin` tanpa menambahkan origin dashboard ke allowlist akan mematikan semua penulisan. Dideklarasikan di runbook, bukan disimpulkan diam-diam.
- Guard hanya berlaku untuk rute tulis yang diberi label; rute baca tidak berubah.

## Verifikasi
- **Unit:** `sameOrigin` (cocok, port default, origin asing, origin rusak) dan `requireWriteOrigin` (Origin terdaftar → lanjut, asing → 403, tanpa Origin → lanjut).
- **Handler:** acknowledge dikawal sesi + kapabilitas + origin; viewer → 403; origin asing → 403 sebelum sesi dibaca; resolved → 409.
- **Integrasi:** siklus alert sebagai role runtime — list, acknowledge idempoten, resolved ditolak, tenant B tidak melihat alert tenant A, tenant salah → `ErrInvalidTenant`.
