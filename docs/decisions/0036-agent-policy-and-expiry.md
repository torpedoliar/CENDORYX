# ADR 0036: Policy untuk agent dan kedaluwarsa perintah

**Status:** Diterima (2026-11-02). Melanjutkan ADR 0034 (heartbeat dan pengantaran perintah) dan ADR 0029 (publish policy).

## Masalah
ADR 0034 menutup separuh lingkaran agent, lalu mencatat dua celah yang disengaja:

1. **Agent tidak bisa mengambil policy.** Admin bisa mem-publish revisi policy (ADR 0029), tetapi tidak ada jalan bagi perangkat untuk membacanya, sehingga policy yang sudah dipublish hanya hidup di database.
2. **Status `expired` tidak pernah ditulis.** CHECK di migrasi 0006 sudah mengizinkan `expired` dan klaim perintah sudah menolak perintah basi (`expires_at > now()`), tetapi perintah `queued`/`sent` yang lewat `expires_at` tetap berstatus begitu selamanya. Dashboard tidak bisa membedakan "belum dikerjakan" dari "sudah mati", dan satu-satunya cara menghitung status adalah memuat seluruh riwayat perintah.

## Keputusan

### 1. Agent membaca policy group-nya sendiri
`GET /v1/agent/policy` memakai `requireDevice` (kredensial perangkat, ADR 0033), lalu membaca `policy` milik `device.group_id` dan versi `published` terbaru milik policy itu. **Tenant dan group datang dari baris perangkat yang sudah terautentikasi**; query atau body yang menyebut `tenant_id`/`group_id` tidak pernah dibaca, sama seperti seluruh API admin mengambil tenant dari sesi. Jawabannya `{"policy_id", "version", "published_at", "rules"}`, dengan `rules` sebagai **objek JSON apa adanya** (bukan string yang harus di-decode dua kali). Bila group belum punya policy, atau policy-nya belum pernah dipublish, jawabannya `204 No Content` — agent terautentikasi, resource-nya saja yang belum ada; `404` akan menyiratkan alamat yang salah. Pembacaan berjalan di bawah RLS tenant perangkat, jadi tenant lain tetap tidak terlihat.

### 2. Policy bersifat hanya-baca bagi agent
Tidak ada — dan tidak akan ada tanpa ADR baru — endpoint agent untuk menulis, mengubah, atau mem-publish policy. Tiga alasan:

- **Satu sumber kebenaran.** Policy adalah turunan keputusan admin yang sudah diaudit (`policy.draft_save`, `policy.publish`). Menerima tulisan dari perangkat akan membuat dua sumber yang bisa berbeda.
- **Riwayat published immutable.** Versi published dijaga trigger 0007; "policy dari perangkat" tidak punya tempat di riwayat itu.
- **Kredensial perangkat bukan identitas admin.** Bearer 90 hari tanpa peran dan tanpa TOTP; menulis lewat jalur itu sama dengan memberi setiap handset hak admin.

Yang belum ada: **laporan versi yang diterapkan**. `applied_policy_version` perangkat masih kosong, jadi server hanya tahu policy apa yang *seharusnya* dipakai, bukan yang *sedang* dipakai. Itu butuh heartbeat/ack policy tersendiri dan menjadi ADR berikutnya.

### 3. Kedaluwarsa = satu UPDATE per tenant
`ExpireCommands(ctx, tenantID, now, limit)` menjalankan satu pernyataan:

```sql
UPDATE command SET status = 'expired', finished_at = GREATEST($2, created_at)
 WHERE id IN (SELECT id FROM command
               WHERE tenant_id = $1 AND status IN ('queued', 'sent')
                 AND expires_at <= $2
               ORDER BY expires_at LIMIT $3)
 RETURNING id
```

Bentuknya ditentukan CHECK 0006: status `expired` **wajib** `finished_at` NOT NULL dan `cancelled_at` NULL, dan `finished_at >= created_at` (karena itu `GREATEST`). `acknowledged` sengaja tidak ikut: ack menulis status akhir dan `finished_at` dalam satu pernyataan, jadi `acknowledged` hanya transien. `succeeded`, `failed`, dan `cancelled` adalah hasil, bukan pekerjaan yang bisa kedaluwarsa. Batas satu panggilan 500 baris (bawaan), maksimum 2000.

### 4. Penyapu berjalan per tenant, karena RLS tidak mengizinkan sebaliknya
Semua tabel memakai `FORCE ROW LEVEL SECURITY` dan role runtime `NOBYPASSRLS`. Satu `UPDATE` tanpa `app.tenant_id` mencocokkan **nol baris — bukan error**, jadi "sapu global" akan tampak berhasil sambil tidak melakukan apa pun. Jalur migrator (superuser) sengaja tidak dipakai proses server: README melarang API tersambung sebagai superuser, dan memberi runtime kredensial superuser hanya untuk membuang perintah basi adalah pertukaran yang buruk.

Karena itu **migrasi 0010** menambah satu policy SELECT sempit di `tenant`, hanya terbuka saat `app.expiry_sweep = 'on'` — GUC yang disetel server **hanya di dalam transaksi penyapu** dan hanya mengembalikan **id tenant** (tanpa nama, tanpa tabel lain). Penyapu lalu menjalankan UPDATE yang sama untuk setiap tenant, di bawah RLS tenant itu, berulang sampai tidak ada lagi yang due (maksimum 20 batch per tenant per menit). Biayanya O(jumlah tenant) per menit, bukan O(baris). Bila tenant menjadi ribuan, langkah berikutnya adalah antrean/partisi — bukan memberi runtime hak lintas tenant.

### 5. Satu baris audit per batch, bukan per perintah
Setiap sapuan yang benar-benar mengubah sesuatu menulis satu `audit_event`: `actor_type = 'system'`, `actor_identifier = 'expiry-sweeper'`, `action = 'device.command.expire'`, `details.expired_count`. ADR 0025 meminta setiap mutasi meninggalkan jejak; untuk operasi massal ini jejaknya per batch karena (a) status tiap perintah sudah tersimpan di barisnya sendiri (`status`, `finished_at`), (b) log append-only tidak boleh dibanjiri ribuan baris per menit tanpa aktor manusia, dan (c) tidak ada keputusan yang bisa diatribusikan ke seseorang. Sapuan yang tidak mengubah apa pun **tidak** menulis baris.

### 6. Ringkasan status menggantikan pemuatan seluruh riwayat
`GET /v1/commands/summary` (sesi + `devices.read`) menjawab satu hitungan per status untuk tenant sesi — `queued`, `sent`, `acknowledged`, `succeeded`, `failed`, `cancelled`, `expired`, plus `total`. Semua kunci selalu ada, termasuk yang bernilai nol, supaya dashboard tidak perlu menebak. Satu `SELECT count(*) FILTER (...)` di bawah RLS; tidak ada parameter yang bisa melebarkan cakupan.

## Yang tidak dilakukan (batas)
- **Tidak ada jaminan pengantaran.** `expired` berarti "tidak ada hasil", bukan "perangkat mencoba lalu gagal". Perintah `sent` yang tidak pernah di-ack tetap menjadi `expired` walau perangkat mungkin sempat menjalankannya; server tidak tahu dan tidak akan berpura-pura tahu.
- **Tidak ada retry atau pengantaran ulang.** Perintah kedaluwarsa tidak dikirim lagi dan tidak "dihidupkan" kembali; mengirim ulang adalah keputusan admin dengan `Idempotency-Key` baru (ADR 0028).
- **Tidak ada notifikasi.** Tidak ada outbox/event ke dashboard atau email; ringkasan hanya berubah saat dipanggil.
- **Tidak menghapus apa pun.** Riwayat perintah dan audit tetap; `expired` hanya status.
- **Tidak menyentuh `acknowledged`,** karena ack menulis status akhir dalam satu tarikan napas.
- **Policy: tidak ada laporan penerapan** dari agent dan tidak ada endpoint tulis.
- **Tidak ada janji ketepatan waktu.** Sapuan berjalan tiap menit, jadi sebuah perintah bisa masih `queued` beberapa saat setelah `expires_at` lewat; klaim sudah menolaknya, jadi perintah itu tidak pernah terkirim.

## Verifikasi
- **Integrasi PostgreSQL (role `cendoryx_app`)**: policy — `ErrNoPublishedPolicy` untuk policy tanpa versi dan untuk draft yang belum dipublish; versi 1 dan 2 tersaji dengan `rules` utuh dan `published_at` benar; draft baru di atas versi 2 tidak mengubah jawaban; tenant B tidak bisa membaca group tenant A (dan sebaliknya); group id yang tidak valid dijawab seperti "tidak ada policy". Expiry — `queued` dan `sent` yang lewat `expires_at` menjadi `expired` dengan `finished_at` dan tanpa `cancelled_at`; `succeeded`, `cancelled`, dan `queued` yang belum due tidak tersentuh; satu baris audit per sapuan berisi, nol baris untuk sapuan kosong; limit 2 → 2, lalu 1, lalu 0; limit 0 memakai batch bawaan; tenant lain tidak tersentuh; tenant tidak valid → `ErrInvalidTenant`. Ringkasan — hitungan tepat per status untuk tenant probe (6 baris) dan nol untuk tenant lain. Penyapu — `ExpiryTenants` mengembalikan kedua tenant probe, satu sapuan mengubah baris di keduanya, dan setelahnya role runtime tetap **tidak bisa** melihat tenant mana pun (GUC-nya lokal transaksi).
- **Handler**: `GET /v1/agent/policy` → `401` tanpa kredensial dan dengan kredensial dicabut (store tidak dipanggil), `204` tanpa body saat belum ada, `200` dengan bentuk yang benar dan `rules` sebagai objek, `500` tanpa membocorkan pesan storage; query `tenant_id`/`group_id` dari klien tidak sampai ke store (dibuktikan lewat argumen yang diterima fake). `GET /v1/commands/summary` → semua status hadir, tenant dari sesi (query `tenant_id` diabaikan), `401` tanpa sesi, `500` tanpa membocorkan detail.

## Konsekuensi
- **Migrasi 0010** menambah index parsial `command_expiry_idx (tenant_id, expires_at) WHERE status IN ('queued','sent')` dan policy `tenant_select_expiry_sweep`.
- **Tidak ada grant baru**: role runtime sudah punya `SELECT` pada `policy`/`policy_version`/`tenant`, `SELECT, UPDATE` pada `command`, dan `INSERT` pada `audit_event` (lihat `dev/app-role.sql`).
- **Penyapu berjalan in-process**, dimulai dari `cmd/cendoryx` saat API terautentikasi aktif, dan berhenti saat SIGINT/SIGTERM. Satu replika bekerja dengan benar; beberapa replika akan menjalankan sapuan yang sama secara bersamaan — `UPDATE` bersyarat status membuatnya idempoten, tetapi kelak perlu kunci/advisory lock bila jumlah replika bertambah.
- **Dashboard** bisa menampilkan `queued`/`sent`/`expired`/`failed` tanpa memuat seluruh riwayat; angka ini adalah potret saat dipanggil, bukan metrik historis.
- **GUC `app.expiry_sweep` tetap dapat disetel oleh siapa pun yang punya koneksi `cendoryx_app`**, seperti semua GUC `app.*` (lihat header migrasi 0001): ia hanya membuka daftar id tenant, dan seluruh baris perintah tetap dibaca di bawah RLS tenant masing-masing. Yang menjaganya tetap API tepercaya.
