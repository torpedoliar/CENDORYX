# ADR 0033: Penyelesaian enrollment — token menjadi perangkat + kredensial, atomik dan idempoten

**Status:** Diterima (2026-11-02). Melengkapi ADR 0029 (token) dan menyiapkan ADR 0032 (identitas perangkat).

## Masalah
ADR 0029 hanya memakai satu penggunaan token; perangkatnya belum dibuat. Pada 1.000 perangkat itu berbahaya: jaringan pabrik putus setelah token terpakai, perangkat mengulang, token sudah habis, dan handset tidak pernah muncul di dashboard. Operator lalu menerbitkan token baru dan mencoba lagi — berulang.

## Keputusan
1. **Satu transaksi**: pakai-token → buat `device` → terbitkan kredensial → tulis jejak audit. Gagal di langkah mana pun membatalkan semuanya, termasuk pemakaian token.
2. **Idempoten per (token, device_key)**: `device_key` adalah identitas perangkat yang dibuat agent sekali (serial hardware turunan). Bila perangkat dengan `device_key` yang sama mengulang dengan token yang sama, server **merotasi** kredensial (yang lama dicabut) dan **tidak** memakai jatah token lagi. Bila `device_key` sudah terdaftar lewat token lain, permintaan ditolak (`403`) — token yang dicuri tidak bisa mengambil alih handset yang sudah terdaftar.
3. **`uses_count` hanya naik**; trigger 0007 tetap berlaku. Karena itu urutannya: periksa token → tangani perangkat yang sudah ada → baru pakai jatah.
4. **Kredensial interim**: bearer 256-bit, disimpan sebagai SHA-256 saja, berlaku 90 hari, satu kredensial hidup per perangkat (indeks unik parsial). Tabelnya bernama `device_credential` dengan kolom `kind` supaya sertifikat mTLS ADR 0032 bisa masuk tanpa tabel kedua.
5. **Lookup sebelum konteks tenant** (celah yang ditandai stream F): policy RLS sempit `device_credential_hash_lookup` memakai GUC `app.device_credential_hash`, bentuk yang sama dengan policy token di 0007. Lookup dua langkah: kredensial dulu (menemukan tenant), lalu set `app.tenant_id`, lalu baca `device`.
6. **Endpoint `POST /v1/agent/enroll`** adalah satu-satunya endpoint produk tanpa sesi. Semua penolakan menjawab `403` dengan **body identik**, supaya status token tidak bisa ditebak; detail sebenarnya hanya masuk log. Kuota per klien (10 burst, 6/menit) mencegah tebakan kasual.

7. **Dua bentuk body diterima.** Bentuk kanonik datar, dan bentuk bersarang `{"device": {…}}` yang sudah dikirim agent Android (stream D). Menolak salah satunya berarti dua bagian produk ini tidak pernah bisa bicara. Bila agent belum bisa menghasilkan `device_key`, serial hardware dipakai sebagai identitas sementara — dan itu harus diganti sebelum pilot.

## Konsekuensi & batasan
- **Belum mTLS.** Kredensial bearer adalah jembatan; ADR 0032 tetap target akhirnya. Rotasi bergantung pada agent yang mendaftar ulang (belum ada endpoint rotasi khusus).
- **Belum ada endpoint unenroll.** Untuk sekarang, mencabut kredensial hanya lewat SQL istimewa; endpoint `POST /v1/devices/{id}/enroll/revoke` menyusul bersama alur wipe.
- **`device_key` belum diikat ke sertifikat/serial.** Agent memilih nilainya; server hanya memvalidasi bentuknya. Pengikatan ke serial hardware + attestation menyusul di ADR 0032.
- **Tidak ada pembatasan jumlah perangkat per tenant.** Kuota lisensi (Fase 3) yang akan menanganinya.
- **Kuota per klien sengaja longgar** (30 burst, 120/menit). Token 256 bit membuat penebakan mustahil, jadi kuota ini soal kebisingan, bukan autentikasi; kuota ketat akan menghukum operator yang mem-provision banyak perangkat dari satu alamat NAT pabrik.
- **Serial duplikat** dijawab sebagai penolakan biasa (`403` generik), bukan `500`: dua handset dengan serial sama adalah masalah data yang harus diselesaikan operator.
- **90 hari** dipilih supaya belum perlu mekanisme perpanjangan; akan turun ke 30 hari saat sertifikat mTLS dengan perpanjangan otomatis tersedia.

## Verifikasi
- **Integrasi PostgreSQL (role `cendoryx_app`)**: pendaftaran membuat tepat 1 perangkat, 1 kredensial hidup, dan 1 baris audit `device.enroll`; kredensial bisa diautentikasi; ulangan dengan token sama merotasi (kredensial lama langsung mati, jumlah perangkat tetap 1, `uses_count` tetap 1); token lain tidak bisa mengambil alih; kredensial yang dicabut berhenti bekerja; token sekali pakai menolak perangkat kedua dan tidak meninggalkan baris; token asing ditolak; `device_key` rusak ditolak **sebelum** jatah terpakai; perangkat hanya muncul di tenant token.
- **Handler**: `201` dengan kredensial; enam alasan penolakan menghasilkan body **byte-identik**; body/token tidak valid tidak memanggil store; kuota → `429` + `Retry-After`; kegagalan penyimpanan → `500` tanpa membocorkan pesan database.
