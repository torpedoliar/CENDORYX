# ADR 0028: Perintah perangkat — dispatch, idempotensi, dan pengaman wipe

**Status:** Diterima (2026-11-02). Aliran B, Gelombang 1 ([rencana kerja paralel](../workplan-parallel.md)). **§4 (konfirmasi wipe di perangkat) digantikan oleh [ADR 0053](0053-remote-wipe-without-operator.md)** (2026-11-21): wipe kini berjalan tanpa operator; pengaman di dashboard tetap.

## Masalah
Admin perlu mengirim perintah satu kali ke sebuah perangkat. Perintah MVP yang sudah diputuskan: `lock`, `reboot`, `message`, dan `wipe`. Tabel `command` sudah ada sejak migrasi 0001 (dengan kunci idempotensi dan RLS `command_tenant_isolation`), tetapi tipe, isi payload, status pembatalan/kedaluwarsa, dan pembuat perintah belum dibatasi. Selain itu belum ada jalur tulis apa pun. `wipe` tidak bisa dibatalkan, jadi harus ada pengaman yang ditegakkan server, bukan cuma UI.

## Keputusan

### 1. Memperluas tabel, bukan membuat ulang (migrasi 0006)
`0006_device_command.sql` hanya `ALTER TABLE`. RLS `command_tenant_isolation` dan `UNIQUE (tenant_id, device_id, idempotency_key)` dari 0001 tetap berlaku. Yang ditambahkan:
- `command_type IN ('lock','reboot','message','wipe')`.
- Bentuk payload per tipe: `message` hanya berisi `{"text": ...}` dengan teks yang tidak kosong dan **maksimal 500 karakter** (dihitung per karakter, bukan byte). Semua tipe lain harus `{}`. Ekspresinya dibungkus `COALESCE(..., false)`, karena CHECK yang bernilai NULL dianggap lolos; tes skema menemukan celah ini.
- Kolom `expires_at` (NOT NULL, `> created_at`; server memakai TTL 24 jam), `cancelled_at`, `failure_reason`, `created_by_type`, `created_by_identifier`, dan `created_by_admin_id`.
- CHECK siklus hidup yang mengikat setiap status ke stempel waktunya (lihat §2), CHECK urutan waktu, dan `failure_reason` yang hanya boleh ada pada `failed`.
- Indeks `(tenant_id, device_id, created_at DESC, id DESC)` untuk riwayat per perangkat.

### 2. Mesin status
```
queued ──► sent ──► acknowledged ──► succeeded
  │          │            │      └──► failed
  │          └────────────┴──► expired      (pipeline pengiriman, belum ada)
  ├──► expired
  └──► cancelled   (admin, hanya dari queued)
```
| Status | Stempel waktu wajib | Dilarang |
|---|---|---|
| queued | — | sent, acknowledged, finished, cancelled |
| sent | sent_at | acknowledged, finished, cancelled |
| acknowledged | sent_at, acknowledged_at | finished, cancelled |
| succeeded / failed | sent_at, finished_at | cancelled |
| cancelled | cancelled_at | sent, acknowledged, finished |
| expired | finished_at | cancelled |

Status `cancelled` tidak pernah punya `sent_at`: perintah yang sudah diserahkan ke agent tidak bisa ditarik kembali, jadi pembatalan setelah itu akan menipu admin. Pembatalan juga ditolak bila `expires_at` sudah lewat. Dalam dua kasus itu API menjawab `409`.

Store di aliran ini hanya menulis dua transisi: **→ queued** (dispatch) dan **queued → cancelled** (cancel). Masing-masing menulis tepat satu baris audit (`device.command.dispatch` / `device.command.cancel`) di transaksi yang sama, sesuai ADR 0025. `UPDATE ... WHERE status = 'queued'` dievaluasi ulang setelah kunci baris dilepas. Akibatnya dua klik batal yang bersamaan menghasilkan satu transisi dan satu baris audit.

### 3. Idempotensi
- Header `Idempotency-Key` **wajib** pada `POST /v1/devices/{id}/commands`: 1–128 karakter ASCII terlihat. Tanpa header itu API menjawab `400`. Dengan begitu tombol yang tertekan dua kali atau retry jaringan tidak bisa mengunci/menghapus dua kali.
- Cakupan kunci adalah `(tenant, perangkat)`, mengikuti constraint unik dari 0001. Insert memakai `ON CONFLICT DO NOTHING`, lalu membaca ulang. Replay yang **identik** (tipe + payload sama) mengembalikan perintah asli dengan `200` (bukan `201`), tanpa baris baru dan tanpa audit baru.
- Kunci yang sama untuk permintaan **berbeda** ditolak dengan `409`. Mengembalikan perintah lain diam-diam berarti klien mengira `wipe`-nya diterima padahal yang tersimpan `lock`.
- Kunci tidak kedaluwarsa. Selama baris perintah ada, kunci itu terpakai.

### 4. Pengaman wipe
- Body `wipe` wajib membawa `confirm`. Server membandingkannya dengan baris perangkat yang dibaca **di bawah RLS dalam transaksi dispatch**: harus sama persis dengan `serial_number`, atau sama dengan id perangkat (UUID tanpa beda huruf besar/kecil). Bila tidak cocok, jawabannya `400`, dan tidak ada baris maupun audit yang tertulis.
- `confirm` tidak disimpan di payload dan tidak dikirim ke agent. Ia bukti niat saat dispatch, bukan argumen eksekusi.
- Untuk perangkat tenant lain, jawabannya selalu `404` sebelum `confirm` diperiksa, jadi tanggapan tidak bisa dipakai menebak serial.
- Konfirmasi ganda di UI (Gelombang 2, aliran E) adalah lapisan tambahan, bukan pengganti.

### 5. Akses
- Dispatch dan cancel: `devices.command` (owner, admin, helpdesk), di belakang `requireWriteOrigin` (ADR 0024). `viewer` dan `operator_manager` mendapat `403`.
- Riwayat (`GET /v1/devices/{id}/commands`): `devices.read`. Perangkat asing atau yang tidak dikenal mendapat `404`.
- Tenant selalu diambil dari sesi. Role runtime mendapat `SELECT, INSERT, UPDATE` pada `command`, **tanpa DELETE**. Riwayat perintah, seperti audit, tidak bisa dihapus lewat API.
- Teks `message` tidak disalin ke audit. Audit hanya mencatat `text_length`, id perintah, tipe, dan kunci idempotensi.

## Yang BELUM dikerjakan (jujur)
- **Pengiriman ke agent tidak ada.** Tidak ada kode yang memindahkan perintah dari `queued` ke `sent`/`acknowledged`/`succeeded`/`failed`. Transport, identitas perangkat, antrean, dan laporan hasil adalah wilayah aliran F (ADR protokol) dan Gelombang 2. Sampai itu jadi, setiap perintah akan tetap `queued` sampai dibatalkan.
- **Tidak ada penanda kedaluwarsa otomatis.** `expires_at` sudah disimpan dan cancel menghormatinya, tetapi belum ada job yang mengubah status menjadi `expired`. Pembaca harus memperlakukan `queued` dengan `expires_at` yang sudah lewat sebagai kedaluwarsa.
- **Tidak ada `GET /v1/commands/{id}`** di HTTP, meski RPC `GetCommand` ada di proto.
- **Tidak ada kode hasil generate dari proto.** `buf`/`protoc` tidak terpasang di mesin pengembangan ini, jadi `buf lint` belum dijalankan.
- Belum ada kuota/rate limit per admin untuk dispatch.

## Alternatif yang ditolak
- **Kunci idempotensi opsional:** retry tanpa kunci bisa menggandakan `wipe`.
- **Kunci global per tenant (bukan per perangkat):** butuh constraint baru dan mengubah 0001, padahal tidak menambah keamanan.
- **Wipe cukup dikonfirmasi di UI:** klien lain (curl, skrip) bisa melewatinya.
- **Tabel status terpisah / event sourcing:** belum perlu. CHECK per status sudah menolak keadaan mustahil, termasuk dari penulis berikutnya (pipeline pengiriman).

## Verifikasi
- **Integrasi PostgreSQL sebagai `cendoryx_app`:** dispatch yang diulang dengan kunci sama menghasilkan 1 baris + 1 audit, dan kunci sama dengan tipe lain ditolak. `confirm` wipe yang salah (serial lain, id lain, huruf kecil, "yes") ditolak tanpa baris maupun audit, sedangkan serial atau id yang benar diterima. Untuk cancel: queued → cancelled menulis 1 audit, cancel kedua ditolak, `sent` dan yang kedaluwarsa ditolak tanpa audit, dan `DELETE` ditolak. Tenant B tidak bisa dispatch/wipe/list/cancel pada perangkat tenant A (semuanya not found), dan insert SQL mentah lintas tenant ditolak oleh RLS `WITH CHECK`. CHECK skema menolak tipe tak dikenal, message tanpa teks atau lebih dari 500 karakter, payload pada lock, dan status yang tidak cocok dengan stempel waktunya.
- **Handler:** validasi body/header (`400`), replay `200` vs baru `201`, `404`/`409`/`500` tanpa membocorkan pesan database, `403` untuk viewer/operator_manager, `403` untuk origin asing (store tidak tersentuh), dan clamp `page_size` ke 100.
