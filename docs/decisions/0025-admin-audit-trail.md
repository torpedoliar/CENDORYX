# ADR 0025: Jejak audit admin — append-only dan atomik dengan mutasi

**Status:** Diterima (2026-11-02). Menyertai operasi tulis pertama (acknowledge alert).

## Masalah
Glossarium sudah menjanjikan "Audit Log: catatan tak dapat diubah atas setiap aksi Admin", dan tabel `audit_event` sudah ada sejak migrasi 0001 — tetapi tanpa grant untuk role runtime dan tanpa pemanggil. Operasi tulis pertama (acknowledge) karena itu tidak meninggalkan jejak sama sekali.

## Keputusan
1. **Satu jejak per mutasi, dalam transaksi yang sama.** `AcknowledgeAlert` menulis baris `audit_event` di transaksi yang sama dengan `UPDATE alert`, sehingga tidak ada jendela "mutasi sukses tapi jejak hilang". Helper `recordAudit` sengaja tidak diekspor: tidak boleh ada pemanggil yang mengaudit dari transaksi kedua.
2. **Aktor dari sesi, bukan dari klien.** `actor_type = "admin"`, `actor_identifier = email` dari sesi yang ditegakkan server. Tidak ada input klien yang menentukan "siapa". Karena email bisa berubah, `details.actor_id` menyimpan **id admin yang immutable**, sehingga perubahan email kelak tidak menulis ulang sejarah.
3. **Jejak hanya untuk transisi nyata**, bukan no-op. Acknowledge idempoten (sudah `acknowledged`) tidak menulis baris lagi, supaya double-click tidak menggelembungkan log yang tak bisa dihapus.
4. **Append-only ditegakkan rangkap.** Role runtime tidak pernah mendapat `UPDATE`/`DELETE` pada `audit_event`, dan RLS tidak punya policy untuk keduanya; baris sekali masuk tidak bisa diubah lewat API. (`SELECT` awalnya ditahan, lalu dibuka saat endpoint baca dibangun — lihat [ADR 0026](0026-audit-read-endpoint.md).)
5. **Aksi CLI istimewa ikut teraudit.** `cendoryx-admin unlock|set-password|reset-totp` menulis jejak (`admin.unlock`, `admin.password_reset`, `admin.totp_reset`) di transaksi yang sama dengan perubahannya, dengan `actor_type = "cli"` dan `actor_identifier = "cendoryx-admin:<OS user>"`. Unlock yang tidak menemukan apa pun untuk dibersihkan tidak menulis jejak (aturan transisi).
6. **Membaca dibatasi, belum lewat API.** Untuk saat ini jejak hanya bisa dibaca role istimewa (psql/migrator); endpoint baca + halaman Audit log menyusul. Pemisahan baca/tulis ini disengaja.
7. **Membaca pun butuh tenant eksplisit.** Karena `audit_event` memakai `FORCE ROW LEVEL SECURITY`, `SELECT` tanpa `app.tenant_id` mengembalikan **0 baris — bukan error**, bahkan bagi pemilik tabel. Resep yang benar:

```sql
SELECT set_config('app.tenant_id', '<tenant uuid>', false);
SELECT occurred_at, actor_type, actor_identifier, action, details
  FROM audit_event ORDER BY occurred_at DESC LIMIT 50;
```

Di dev hal ini tidak terasa karena `docker-compose.yml` mengeset `POSTGRES_USER=cendoryx_migrator`, yang menjadikannya **superuser** (superuser melewati RLS). Di produksi role istimewa tidak boleh superuser (lihat komentar migrasi 0001), sehingga resep di atas wajib. Endpoint baca nanti memakai `withTenant` yang sudah menyetel GUC, jadi ia tidak terkena jebakan ini.

## Konsekuensi & batasan
- Awalnya role runtime **tidak bisa membaca** log yang ditulisnya; keputusan itu dibalik saat endpoint baca dibangun agar dashboard bisa menampilkannya (lihat [ADR 0026](0026-audit-read-endpoint.md)). Yang tidak pernah diberikan: `UPDATE`/`DELETE`.
- Belum ada hash-chain / segel tamper-evident (`chain_seal` yang disebut mockup audit). Integritas kini mengandalkan append-only + kepemilikan tabel terpisah; ekspor tamper-evident eksternal tetap pekerjaan tersendiri (lihat komentar `audit_event` di 0001).
- `details` menyimpan `alert_id`, `alert_type`, dan `actor_id` untuk kejadian acknowledge; skema tindakan akan bertambah seiring operasi tulis berikutnya.
- **`audit_event.device_id` memakai `ON DELETE RESTRICT`** sementara `alert.device_id` memakai `CASCADE`. Ketika penghapusan perangkat dibangun, perangkat yang punya riwayat audit akan **menolak** dihapus — memang sesuai semangat log, tetapi harus diputuskan sadar (blokir, atau NULL-kan referensi) sebelum fitur itu ada.

## Verifikasi
- **Integrasi PostgreSQL:** acknowledge pertama → tepat 1 baris audit dengan `details.alert_id` dan `details.actor_id` benar; acknowledge ulang (idempoten) → tetap 1 baris; role runtime **gagal** `SELECT` dari `audit_event`; alert ber-perangkat mencatat `device_id` di baris audit.
- **Pemulihan CLI:** unlock, reset kata sandi, dan reset TOTP masing-masing menulis satu baris; unlock kedua yang tidak mengubah apa pun tidak menambah baris.
