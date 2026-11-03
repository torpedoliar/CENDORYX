# ADR 0044: Doorbell long-poll dan pipeline outbox event (MVP)

Tanggal: 2026-11-04 · Status: Accepted · Menerapkan [ADR 0031](0031-agent-server-transport.md) (doorbell) dan agent-v1 §5/§8.

## Konteks

Hingga kini agent hanya sinkron berkala (WorkManager), sehingga perintah baru tertunda
hingga 15 menit. [ADR 0031](0031-agent-server-transport.md) sudah memutuskan polanya:
push hanyalah "bel pintu" tanpa otoritas, kebenaran selalu diambil lewat kanal data yang
terautentikasi, `LISTEN/NOTIFY` untuk fan-out antar replika. Fase D workplan meminta
implementasi MVP: `WaitForSignal` (hold adaptif) dan `UploadEvents` (outbox).

## Keputusan

1. **`POST /v1/agent/signal` (mTLS, `requireDevice`)**. Kursor opaque server-side
   (`v1|seq|policy|group`, base64url): seq = `command.signal_seq` global-monotonic
   (migrasi 0015; untuk pertanyaan "ada perintah lebih baru?", monotonik global cukup),
   policy = versi terbit group, group = group perangkat. Server menjawab langsung bila
   kursor usang; jika tidak, menahan hingga `min(hold, 270 s)` di
   [SignalHub](../../server/internal/store/signalhub.go) — satu koneksi `LISTEN agent_signal`
   per proses dengan reconnect backoff, waiter per (tenant,device) dan per (tenant,group).
   `pg_notify` dikirim **dalam transaksi yang sama** dengan dispatch/publish, jadi sinyal
   tidak pernah berbohong; catatan yang hilang tertutup kursor + timeout hold. Hub yang
   gagal tersambung tidak pernah merusak: `Wait` jatuh ke timeout, handler menjawab dari
   kursor.
2. **Hold adaptif di agent** sesuai agent-v1 §5: mulai 60 s, +30 s per hold selesai hingga
   270 s; koneksi yang putus sebelum hold selesai kembali ke nilai sukses terakhir dan
   dikunci 6 jam (disimpan di `AgentStore`). Loop doorbell berjalan **di dalam** pass
   sinkron, dibatasi 3 menit per pass (WorkManager), dan **berakhir setelah satu wake
   ber-alasan + sinkron ulang** supaya pekerjaan lain tidak mengantre di belakang hold.
   Refinement per-SSID belum dilakukan (SSID butuh izin lokasi); dicatat sebagai keterbatasan.
3. **`POST /v1/agent/events` (mTLS, `requireDevice`)** menerima batch ≤ 100 event urut
   `sequence` per perangkat. Tabel `device_event` (migrasi 0015) menyimpannya dengan
   `UNIQUE (tenant_id, device_id, client_event_id)` — replay menjawab `DUPLICATE`. Urutan
   ditegakkan lewat watermark `device.event_seq` yang dikunci `FOR UPDATE` dalam transaksi
   upload; sequence lama menjawab `RETRY (out_of_order)`. Server adalah sumber bentuk:
   kind & payload di-whitelist (`policy_applied` {version, state},
   `agent_lifecycle` {event, count?} — dinormalisasi sebelum disimpan), sisanya `REJECTED`.
   RLS FORCE dengan GUC tenant yang sama; role runtime hanya `INSERT/SELECT`
   (append-only seperti audit).
4. **Outbox agent**: file JSONL append-only di penyimpanan privat, terenkripsi AES-GCM
   dengan kunci Keystore **terpisah** (`cendoryx_agent_outbox_v1`), penulisan atomik
   (tmp + rename) sehingga crash paling kehilangan satu append, tidak pernah event yang
   sudah di-ack. Nomor sequence diturunkan dari isi file, jadi crash tidak melompati
   angka. Batas MVP 50.000 event / 30 hari (agent-v1 §8); trimming membuang lifecycle
   telemetry tertua lebih dulu. Event yang dibuat MVP: `policy_applied` (setelah laporan
   penerapan tersimpan), `agent_lifecycle` (`enrolled`, `rekeyed`).
5. **Kompatibilitas**: semua endpoint baru di belakang `requireDevice`; tanpa kursor
   (perangkat baru) long-poll pertama menjawab langsung. Tanpa hub (uji/degraded),
   `WaitForSignal` tidak menahan — properti lain tetap.

## Konsekuensi

- Latensi perintah saat perangkat aktif turun dari menit (poll berkala) ke detik —
  terukur 3 detik di TC22 fisik (runbook).
- Satu koneksi LISTEN per proses; replika on-prem tidak butuh komponen baru. FCM/MQTT
  (ADR 0031) tetap pilihan masa depan; jalur data tidak berubah.
- Event shift/custody (ADR 0009) menyusul saat Shift Mode dibangun; pipeline, batas
  idempotensi, dan disposition sudah final sehingga penambahannya hanya memperluas
  whitelist kind.

## Keterbatasan jujur

- Revocation/re-enroll tidak membangunkan long-poll yang sedang menahan: latency maksimum
  = sisa hold (≤ 270 s) — diizinkan protokol (doorbell non-otoritatif).
- Hold adaptif global (bukan per-SSID).
- Event overflow belum menghasilkan `agent_lifecycle` "outbox_overflow" (trimming jalan,
  catatannya menyusul).
- Kunci outbox terpisah tapi belum terikat attestation (mengikuti model SecureStore).
