# ADR 0045: Pengerasan hasil audit doorbell, outbox, dan status attestation

Tanggal: 2026-11-04 · Status: Accepted · Menyusul [ADR 0044](0044-doorbell-and-outbox-mvp.md).

## Konteks

Audit setelah implementasi Fase D menemukan lima cacat nyata dan empat fitur yang tertunda.
ADR 0044 sengaja mencatat sebagiannya sebagai keterbatasan; ADR ini merekam keputusan
perbaikannya (ADR 0044 tidak diedit, sesuai aturan repositori).

## Temuan dan keputusan

1. **Off-by-one watermark event (bug tinggi).** Watermark `device.event_seq` dimulai dari 0,
   sedangkan sequence event pertama agent juga 0, sehingga `sequence <= watermark` membuat
   event pertama **selalu** `RETRY out_of_order` — event `agent_lifecycle: enrolled` tidak
   pernah tersimpan dan harness lama tidak melihatnya. Keputusan: sentinel awal **-1**
   (migrasi 0018), reset rotasi re-enroll juga ke -1. Sequence 0 kini sah.
2. **Re-enroll meracuni outbox (bug tinggi).** Rotasi kredensial memakai baris device yang
   sama, tetapi agent yang dipasang ulang memulai sequence dari 0 → semua event baru
   `out_of_order` selamanya. Keputusan: rotasi re-enroll mereset watermark ke -1. Keamanan
   replay tetap di `UNIQUE (tenant_id, device_id, client_event_id)`, bukan sequence.
3. **Batas validasi event belum ditegakkan (bug sedang).** `maxEventPayload` dideklarasikan
   tetapi tidak dipakai; `occurred_at` tak terbatas (jam perangkat bisa jauh di masa depan);
   payload `policy_applied` disimpan mentah (kunci ekstra agent ikut tersimpan); nama
   `agent_lifecycle` bebas. Keputusan: payload ≤ 16 KiB, `occurred_at` dalam
   [−31 hari, +1 jam], kedua kind di-encode ulang dari field whitelist, dan nama lifecycle
   dibatasi himpunan tertutup (`enrolled`, `rekeyed`, `outbox_overflow`, `started`).
4. **Long-poll tak dibatasi per perangkat (bug sedang).** Perangkat terautentikasi bisa
   membuka long-poll tak terbatas. Keputusan: maksimum **2** hold bersamaan per perangkat di
   `SignalHub`; permintaan berikutnya dijawab langsung tanpa ditahan.
5. **Nonce menumpuk (bug rendah) dan policy delete salah rancang (bug sedang).** Tidak ada
   pembersihan nonce kedaluwarsa. Menambahkan policy DELETE saja tidak cukup: DELETE dengan
   RLS tetap membaca baris dan policy SELECT yang ada hanya mengizinkan lookup per hash,
   sehingga penghapusan selalu 0 baris. Keputusan (migrasi 0017): policy DELETE **dan**
   policy SELECT yang dibatasi `expires_at < now()` untuk kedua tabel nonce, plus sapuan
   `SweepNonces` di sweeper (retensi 1 hari). Nonce adalah rahasia operasional ber-hash,
   bukan data tenant, jadi sapuan lintas-tenant disengaja dan aman.
6. **Status attestation basi (fitur kurang).** Daftar CRL hanya diambil sekali saat start.
   Keputusan: `attestation.StatusCache` atomik + `StartStatusRefresher` (fetch awal lalu
   berkala, `CENDORYX_ATTESTATION_STATUS_REFRESH_MINUTES`, default 60, 0 = tanpa refresh
   berkala). Refresh gagal mempertahankan daftar terakhir — blip jaringan tidak boleh
   mematikan pemeriksaan.
7. **Event overflow tidak tercatat (fitur kurang).** Trimming outbox membuang event tanpa
   jejak. Keputusan: satu event `agent_lifecycle: outbox_overflow` dengan `count` dicatat
   setiap kali trim membuang event, dan catatan itu sendiri tidak boleh langsung terbuang.

## Konsekuensi

- Bukti fisik TC22 setelah perbaikan: harness mTLS **30 cek, failures 0**, termasuk
  `enrolled event stored (sequence 0 accepted)` — event yang sebelumnya macet.
- Suite penuh server (9 paket, termasuk tes baru: watermark re-enroll, sapuan nonce +
  policy RLS, cap hold) dan Android (unit + lint) hijau.
- Keterbatasan tersisa: hold adaptif masih global (bukan per-SSID), event shift/custody
  menunggu Shift Mode, dan daftar status tetap bergantung pada koneksi keluar (mode warn
  default melindungi dari snapshot basi).
