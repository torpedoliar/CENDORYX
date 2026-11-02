# ADR 0026: Membaca jejak audit lewat API — SELECT untuk role runtime

**Status:** Diterima (2026-11-02). Mengubah keputusan 4–5 pada [ADR 0025](0025-admin-audit-trail.md).

## Masalah
ADR 0025 sengaja menahan `SELECT` pada `audit_event` untuk role runtime: aplikasi yang diretas tidak boleh membaca jejaknya sendiri. Konsekuensinya, halaman Audit log tidak punya sumber data selain psql. Sekarang jejak sudah lengkap (acknowledge + tiga aksi CLI), dan pemilik/admin perlu melihatnya di dashboard.

## Keputusan
1. **Role runtime mendapat `SELECT`** pada `audit_event` (sebelumnya hanya `INSERT`). RLS `audit_event_select_tenant` tetap memaku baris ke `app.tenant_id` sesi, jadi satu tenant tidak bisa melihat tenant lain meski menebak id.
2. **Kapabilitas baru `audit.read`**, hanya untuk `owner` dan `admin`. Jejak memuat aksi istimewa (reset kredensial, buka kunci), jadi `operator_manager`, `helpdesk`, dan `viewer` tidak memilikinya.
3. **Endpoint `GET /v1/audit-events`**: tenant dari sesi, paginasi `page_size` (clamp 100, sama seperti `/v1/devices` dan `/v1/alerts`) + `page_token`, urutan terbaru dulu.

## Yang tetap terjaga
- **Append-only tidak berubah.** Tidak ada grant `UPDATE`/`DELETE` dan tidak ada policy RLS untuk keduanya. Aplikasi yang diretas tetap **tidak bisa mengubah atau menghapus** jejak; yang ia bisa hanya membacanya.
- Cakupan baca tetap satu tenant (RLS), bukan seluruh platform.

## Yang dikorbankan (jujur)
- **Kerahasiaan jejak terhadap aplikasi yang diretas berkurang**: penyerang yang menguasai proses aplikasi bisa *membaca* aksi admin pada tenant itu (mis. mengetahui kapan kunci dibuka). Ia tidak bisa menghapusnya.
- **Membaca tidak diaudit.** Setiap `GET /v1/audit-events` tidak menulis baris baru; bila suatu saat perlu (mis. kepatuhan), tambahkan aksi `audit.read` — dengan hati-hati agar tidak terjadi loop.

## Alternatif yang ditolak (untuk sekarang)
- **Role/pool baca terpisah** (mis. `cendoryx_audit_reader`) yang hanya boleh `SELECT`: mempertahankan properti "app tidak bisa membaca", tetapi menambah kredensial kedua, konfigurasi, dan siklus hidup pool. Ditunda sampai model ancaman menuntutnya (multi-tenant hosting bersama, atau syarat audit pihak ketiga).

## Verifikasi
- **Integrasi PostgreSQL:** role runtime bisa membaca setelah grant; tenant A hanya melihat barisnya, tenant B hanya barisnya; urutan terbaru dulu; paginasi `page_size=1` memberi token dan halaman kedua tidak mengulang baris; `details` jsonb ter-decode.
- **Handler:** `owner`/`admin` 200, `operator_manager`/`helpdesk`/`viewer` 403, `page_size=0` 400, `page_size=500` di-clamp ke 100, dan kegagalan store menjadi 500 tanpa membocorkan pesan database.
- **Browser:** acknowledge sebuah alert, lalu halaman Audit log menampilkan baris `alert.acknowledge` dengan aktor yang benar (`dev/e2e-audit.cjs`).
