# ADR 0050: Enforcement lisensi di server distribusi — Ed25519, seat, edisi, read-only

**Status:** Diterima (2026-11-06). *Addendum 2026-11-20:* otoritas Central (`server/cmd/central`) kini mewajibkan **token operator** (`CENDORYX_CENTRAL_OPERATOR_TOKEN`, ≥ 32 karakter) untuk registrasi instance, penerbitan lisensi, dan halaman monitoring; kunci registrasi instance hanya bisa mengirim telemetri, sehingga instance tidak bisa menerbitkan lisensinya sendiri. Mengimplementasikan [ADR 0008](0008-licensing.md) di sisi server distribusi; otoritas pusat penerbitnya menyusul (roadmap Fase 3/6, rencana T11).

## Keputusan

### 1. Payload bertanda tangan, diverifikasi sebelum disimpan

Lisensi adalah file JSON: `{license: Payload, signature}` — tanda tangan Ed25519 atas **encoding kanonik** `Payload{instance_id, seats, edition, term, issued_at, expires_at?, maintenance_until?}`. Server distribusi menerima file hanya bila tanda tangan terverifikasi terhadap kunci publik otoritas di `CENDORYX_LICENSE_PUBLIC_KEY` (base64, 32 byte). Kunci privat **tidak pernah** ada di server distribusi. Aktivasi via `cendoryx-admin license activate` adalah satu-satunya jalur tulis ke tabel `license` (peran runtime hanya `SELECT` — proses runtime yang dibajak tidak bisa menempa entitlemen).

### 2. Tanpa lisensi = dev mode yang jujur, bukan blokir

Kunci tidak dikonfigurasi → semua fitur terbuka dan kartu lisensi di dashboard menampilkan "Unlicensed" secara jujur. Lisensi diaktifkan → penegakan hidup:

- **Seat**: enrollment menolak (`ErrSeatLimitReached` → penolakan identik 403) ketika jumlah perangkat tenant sudah mencapai `seats`. Terbukti hidup: harness emulator menolak enroll pada lisensi 50 seat dengan 70 perangkat fixture, lalu normal kembali pada 500 seat.
- **Edisi**: `license.HasFeature(edition, feature)` mengikuti [editions.md](../editions.md); gerbang pertama yang dipasang adalah unggah katalog APK (`app_catalog`, Professional+). Gerbang lain menunggu keputusan harga final.
- **Read-only**: kedaluwarsa + 14 hari grace → seluruh mutasi admin ditolak 403 (`requireSession`, metode non-GET, jalur `/v1/auth/*` dikecualikan agar admin selalu bisa sign out). **Agent tidak pernah terdampak** — policy tetap ditegakkan di perangkat (ADR 0008).
- **Kondisi tepi**: kegagalan baca lisensi atau tenant tanpa lisensi TIDAK PERNAH mengunci dashboard; `perpetual` tidak pernah kedaluwarsa (maintenance_until untuk update).

### 3. State lisensi terbaca, bukan tersembunyi

`GET /v1/license` (`devices.read`) mengembalikan state (`valid|grace|expired|unlicensed`), edisi, term, seat terpakai/total, dan kedaluwarsa; kartu License (live) di halaman Settings menampilkannya. Ini menggantikan "kuota kursi tersembunyi" dari roadmap Fase 0.

## Batas jujur

- Aktivasi masih CLI + file; aktivasi ONLINE dari Central (T11) akan memakai tabel dan fungsi verifikasi yang sama.
- Grace 14 hari adalah konstanta; per-tenant threshold offline/ambang konfigurasi menyusul dengan keputusan pemilik.
- Gerbang edisi baru aktif pada fitur yang memang sudah ada (app_catalog); Shift Mode kini tersedia di Essential secara faktual sampai gerbangnya dipasang — dicatat agar pricing tidak menjanjikan hal yang tidak ditegakkan.
- Tanda tangan memverifikasi payload; jumlah seat dihitung dari DB yang sama yang ditulis enrollment — tidak ada jalur untuk melewati batas selain lewat enroll yang sudah digerbangi.

## Verifikasi

- `internal/license`: 4 tes (tanda tangan sah, tampering/kunci asing ditolak, vocabulary/bounds, Evaluate + matriks edisi).
- Store: `TestLicenseSeatLimit` — unlicensed bebas, aktivasi peran berbeda, seat penuh ditolak, runtime role tak bisa menulis.
- HTTP: `TestLicenseWriteBlockedOnlyWhenExpiredAndConfigured` — valid/grace lolos, expired memblokir mutasi tapi bukan GET atau logout, kegagalan baca tidak pernah mengunci.
- End-to-end di dev: keygen → issue → activate → `GET /v1/license` JSON benar → harness penuh hijau dengan lisensi aktif.
