# ADR 0034: Lingkaran agent — heartbeat dan pengantaran perintah berbasis tarik

**Status:** Diterima (2026-11-02). Memakai transport ADR 0031 dan kredensial ADR 0033.

## Masalah
Setelah ADR 0033 perangkat bisa mendaftar, dan setelah ADR 0028 admin bisa mengantre perintah — tetapi tidak ada yang mengantar perintah ke perangkat, dan tidak ada tanda perangkat masih hidup. `last_seen_at` tidak pernah diisi, sehingga semua perangkat selamanya "offline".

## Keputusan
1. **Heartbeat adalah satu-satunya sumber "hidup".** `POST /v1/agent/heartbeat` memperbarui `last_seen_at` plus fakta yang dilaporkan (baterai, ruang kosong, versi agent). Status online tetap **diturunkan** saat baca (ambang 5 menit), bukan disimpan: tidak ada job yang harus berjalan agar status benar.
2. **Fakta yang tidak dilaporkan tidak menimpa nilai lama.** Kolom baterai/storage memakai `COALESCE`, versi agent memakai `NULLIF`. Perangkat yang tidak bisa membaca baterainya tidak menghapus angka terakhir yang diketahui.
3. **Perintah ditarik, bukan didorong.** `GET /v1/agent/commands` mengambil perintah `queued` dan menandainya `sent` **dalam satu pernyataan** (`UPDATE … WHERE id IN (SELECT … FOR UPDATE SKIP LOCKED)`). Polling kedua tidak mengantar ulang pekerjaan yang sedang dieksekusi, dan dua poller tidak saling menunggu.
4. **Perintah kedaluwarsa tidak pernah diantar**: syarat `expires_at > now()` ada di dalam klaim, jadi tidak perlu penyapu agar perangkat tidak menerima perintah basi.
5. **Hasil dilaporkan sekali.** `POST /v1/agent/commands/{id}/ack` hanya menerima perintah berstatus `sent` milik perangkat itu, lalu menulis `acknowledged_at` dan `finished_at` sekaligus dengan status `succeeded`/`failed`. Ack kedua dijawab `404`, bukan menulis ulang sejarah.
6. **Autentikasi perangkat, bukan sesi.** Ketiga endpoint memakai `requireDevice` (kredensial perangkat dari ADR 0033) dan menjawab `401` yang identik untuk kredensial tak dikenal maupun dicabut.

## Konsekuensi & batasan
- **Belum ada penyapu kedaluwarsa.** Perintah `sent` yang tidak pernah di-ack akan tetap `sent` selamanya; status `expired` (sudah ada di CHECK 0006) belum pernah ditulis. Job berkala menyusul bersama operasional.
- **Belum ada `GET /v1/agent/policy`** dan belum ada outbox event perangkat; keduanya bagian Gelombang 2 berikutnya.
- **Batas klaim 50** per permintaan; agent yang tertinggal jauh akan melakukan beberapa putaran.
- **Tidak ada kuota** pada heartbeat/klaim karena sudah terautentikasi kredensial; penyalahgunaan oleh perangkat yang sah adalah masalah operasional, bukan permukaan serangan.

## Verifikasi
- **Integrasi (role `cendoryx_app`)**: heartbeat membuat perangkat muncul `online` dengan baterai 88; heartbeat tanpa fakta mempertahankan baterai; perangkat tak dikenal → `ErrDeviceNotFound`; dua perintah diklaim tepat sekali dan klaim kedua kosong; payload `message` sampai utuh; ack menulis `succeeded` + `finished_at`; ack kedua → `ErrCommandNotFound`; hasil tak dikenal → `ErrCommandResult`; perintah kedaluwarsa tidak pernah diantar; tenant B tidak bisa mengklaim/ack milik tenant A.
- **Handler**: ketiga endpoint `401` tanpa kredensial dan dengan kredensial basi; heartbeat menyimpan yang dilaporkan dan menolak baterai di luar 0..100; heartbeat tanpa body tetap mencatat kehadiran; `limit` di-clamp ke 50 dan `limit=0` ditolak; ack memetakan `200`/`400`/`404`.
