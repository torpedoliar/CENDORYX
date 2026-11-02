# ADR 0039: Baca satu perangkat secara tenant-scoped

**Status:** Diterima (2026-11-02).

## Konteks dan keputusan
Daftar perangkat saja tidak cukup untuk layar detail: ia butuh satu operasi `GetDevice` yang membaca satu UUID di bawah tenant dari sesi. `GET /v1/devices/{id}` memakai `devices.read`, menjalankan query di `withTenant`, dan mengembalikan 404 untuk UUID rusak, perangkat tak ada, atau perangkat tenant lain. Kesamaan 404 menghindari oracle lintas-tenant.

Read model hanya mengembalikan fakta yang skemanya benar-benar punya: nama turunan serial/UUID, platform, status koneksi turunan `last_seen_at` (ambang 5 menit), serial, baterai, agent version, policy version seen. Model fisik, IMEI, jaringan, lokasi dan fakta contoh tidak dipalsukan di mode live.

## Konsekuensi
Halaman detail live sekarang jujur dan bermanfaat, tetapi masih tidak menampilkan model karena kolom model belum ada di skema. Kepatuhan tetap `unspecified` sampai evaluator policy tersedia.
