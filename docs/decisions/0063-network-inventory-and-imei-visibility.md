# ADR 0063: Inventaris jaringan dan visibilitas IMEI

**Status:** Diterima (2026-11-24). Bagian dari [rencana pilot](../plans/2026-11-pilot-plan.md) Task 19.

## Konteks
Admin perlu menemukan perangkat dari IMEI (tertera di kardus dan label) dan melihat kondisi jaringannya. IMEI dan MEID adalah pengenal perangkat keras permanen; ADR 0046/0047 sudah menetapkan bahwa data yang lebih sensitif dari sekadar status hanya muncul untuk peran yang memerlukannya.

## Keputusan
1. Heartbeat membawa `imei`, `meid`, `wifi_mac`, `wifi_ssid`, `ip_address`, `carrier`, `signal_dbm` (migrasi 0048). Semuanya opsional; nilai yang tidak dikirim tidak menghapus nilai terakhir. Server memvalidasi bentuknya (IMEI 14–16 digit, MEID 14 heksadesimal, MAC enam oktet huruf kecil, SSID ≤ 32 byte, IP valid, sinyal −150..0 dBm) dan menolak heartbeat bila salah.
2. SSID memerlukan izin lokasi, yang diatur policy. Bila lokasi tidak diizinkan, agent mengirim penanda `<unknown ssid>`, bukan nama lama atau kosong. MAC acak bawaan Android (`02:00:00:00:00:00`) tidak dilaporkan.
3. IMEI dan MEID hanya dikirim API ke peran yang memegang `devices.manage` (owner, admin, helpdesk), baik di daftar maupun detail.
4. Pencarian `?q=` mencocokkan IMEI/MEID hanya untuk peran yang sama. Tanpa itu, hasil yang cocok akan membocorkan pengenal yang disembunyikan. MAC Wi-Fi dicari oleh semua peran pembaca perangkat.

## Ditolak
- Indeks `pg_trgm` belum ditambahkan: menambah dependensi ekstensi ke installer. Daftar 4.000 perangkat pada Task 18 sekitar 90 ms, tetapi bukan benchmark pencarian substring; ukur pencarian sebelum menambah indeks.
