# Protokol agent ↔ server v1 (`cendoryx.agent.v1`)

**Status:** Draf normatif untuk Gelombang 2 (aliran D2 agent, G heartbeat). Keputusan: [ADR 0031](../decisions/0031-agent-protocol.md) (transport), [ADR 0032](../decisions/0032-device-identity.md) (identitas). Kontrak: [`proto/cendoryx/agent/v1/agent.proto`](../../proto/cendoryx/agent/v1/agent.proto). Kata **WAJIB / TIDAK BOLEH / SEBAIKNYA** mengikuti makna [RFC 2119](https://www.rfc-editor.org/rfc/rfc2119).

## 1. Ringkasan

| Layanan | RPC | Autentikasi | Idempoten oleh |
|---|---|---|---|
| `EnrollmentService` | `BeginEnrollment` | TLS server ter-pin + token | tidak mengubah state (token tidak dipakai) |
| | `CompleteEnrollment` | TLS ter-pin + token + nonce | token + nonce + kunci publik |
| `CredentialService` | `RenewCertificate` | mTLS (sertifikat kedaluwarsa ≤ 180 hari diterima) | challenge sekali pakai |
| `AgentService` | `Heartbeat` | mTLS | aman diulang (laporan state terakhir menang) |
| | `WaitForSignal` | mTLS | baca saja |
| | `FetchCommands` | mTLS | baca saja |
| | `ReportCommandStatus` | mTLS | `(command_id, status)` |
| | `GetPolicy` | mTLS | baca saja |
| | `UploadEvents` | mTLS | `client_event_id` |

- Transport: **Connect protocol unary**, `POST https://<agent-host>/cendoryx.agent.v1.<Service>/<Method>`, `Content-Type: application/proto`, kompresi `gzip` bila body > 1 KiB ([Connect protocol](https://connectrpc.com/docs/protocol/)). HTTP/1.1 dan HTTP/2 sama-sama WAJIB didukung server.
- **Tenant dan device TIDAK PERNAH dikirim agent sebagai field otoritatif.** Server menurunkannya dari sertifikat klien (ADR 0032 §5). Field `device_id`/`tenant_id` di respons enrollment hanya informasi.
- Setiap request membawa `ClientContext`; setiap respons membawa `ServerContext`.
- Error memakai kode Connect standar + detail `AgentError` (§9).

## 2. Siklus hidup agent

```
QR provisioning ─▶ BeginEnrollment ─▶ (Keystore keygen + attestation(nonce)) ─▶ CompleteEnrollment
      │                                                                       │
      │                       sertifikat 30 hari + trust anchor + policy version
      ▼                                                                       ▼
 ┌──────────── loop online (foreground service) ──────────────────────────────────────┐
 │ Heartbeat ─▶ GetPolicy (bila desired ≠ applied) ─▶ FetchCommands (bila pending)    │
 │     ▲             ▲                                  │                              │
 │     │             └────────── Signal ◀── WaitForSignal (long-poll ≤ 270 s) ◀───────┤
 │     └── UploadEvents (outbox) ◀── ReportCommandStatus ◀── eksekusi perintah        │
 └────────────────────────────────────────────────────────────────────────────────────┘
      │ renew_after tercapai → RenewCertificate (kunci baru)
      │ state = RETIRED → hapus kredensial, keluar dari mode terkelola
```

Urutan saat koneksi pulih (boot, jaringan kembali, setelah sinyal): **Heartbeat → GetPolicy (bila perlu) → FetchCommands (bila perlu) → ReportCommandStatus (status tertunda) → UploadEvents → WaitForSignal**. Heartbeat dulu karena responsnya memberi tahu state perangkat (mis. `RETIRED`) dan apa yang perlu diambil.

## 3. Enrollment

1. Agent membaca dari `ADMIN_EXTRAS_BUNDLE`: `server` (URL dasar agent), `token`, `server_spki_pins` (≥ 2 pin base64 SHA-256 SPKI). Tanpa pin → enrollment **ditolak oleh agent** (tidak ada TOFU).
2. `BeginEnrollment{token}` → `enrollment_nonce` (32 byte, berlaku 10 menit, sekali pakai), `hardware_attestation_required`.
3. Agent membuat kunci EC P-256 alias `cdx_device_<n>` dengan `setAttestationChallenge(nonce)` (StrongBox dulu pada API 28+, lalu TEE), membangun CSR PKCS#10, mengirim `CompleteEnrollment{token, nonce, csr_der, attestation_chain_der, facts}`.
4. Server (satu transaksi): validasi token (FOR UPDATE, revoked/expired/uses), validasi CSR (P-256, tanda tangan benar, kunci publik = kunci di leaf attestation bila ada), verifikasi nonce, `uses_count+1`, insert `device` + `device_credential`, audit `device.enrolled`, terbitkan sertifikat.
5. **Retry**: bila respons hilang, agent WAJIB mengulang `CompleteEnrollment` dengan **nonce dan CSR yang sama** sampai nonce kedaluwarsa. Server mengembalikan sertifikat yang sama tanpa memakai kuota lagi. Setelah nonce kedaluwarsa, ulang dari langkah 2 dengan kunci baru (token mungkin sudah terpakai 1× — itu diterima sebagai biaya; batas pemakaian token sebaiknya diberi kelonggaran).
6. Kegagalan permanen (`ENROLLMENT_TOKEN_*`, `ENROLLMENT_LIMIT_REACHED`, `ATTESTATION_REQUIRED`) → agent menampilkan layar "hubungi admin" dengan kode, tidak retry otomatis.

**Hasil pendaftaran (untuk skrip USB)**: `POST /v1/agent/enroll/result` dengan `Authorization: Bearer <token>` dan `{"serial_number":"..."}` menjawab `{"result":"accepted"}`, `{"result":"refused","category":"token|device|license"}`, atau `{"result":"pending"}` (termasuk token tak dikenal). `refused` hanya untuk penolakan yang menyebut nomor seri HP itu; penolakan tanpa nomor seri (bisa milik HP lain pada token batch) menjadi `{"result":"pending","possible":"token|device|license"}`, yang oleh skrip disebut sebagai kemungkinan sebab sesudah batas tunggu habis. Tidak memberi lebih banyak daripada jawaban enroll yang ditolak. Skrip menulis SUKSES hanya bila `accepted` untuk tiap HP; menunggu paling lama 90 detik (`CENDORYX_ENROLL_WAIT_SECONDS`, maks 600), selain itu GAGAL dengan exit bukan 0.

## 4. Heartbeat

**Interval**: default **900 s** (15 menit) dari `AgentSettings.heartbeat_interval_seconds` atau `HeartbeatResponse.next_heartbeat_seconds` (yang terbaru menang), di-*clamp* ke [60, 3600]. Jitter ±10 %. Heartbeat tambahan (maks 1 per 60 s) pada `trigger`: boot, jaringan kembali, charger dicolok, baterai < 15 %, sinyal `HEARTBEAT_REQUESTED`.

**Field** (`HeartbeatRequest`):

| Field | Sumber Android | Catatan |
|---|---|---|
| `battery.percent`, `charging`, `health`, `temperature_deci_celsius` | `BatteryManager` / `ACTION_BATTERY_CHANGED` | mengisi `Device.battery_percent`/`charging` (proto v1) |
| `battery.cycle_count`, `health_percent` | API 34 `EXTRA_CYCLE_COUNT` atau intent OEM Zebra/Honeywell | opsional |
| `storage.*` | `StatFs`, `ActivityManager.MemoryInfo` | → alasan atensi `STORAGE_LOW` |
| `network.*` | `ConnectivityManager`, `WifiManager` | SSID/BSSID hanya bila policy mengizinkan (BSSID ≈ lokasi, UU PDP). Butuh izin lokasi untuk SSID pada API 27+ |
| `policy_version_seen`, `applied_policy_version`, `policy_apply_state`, `policy_rule_status` (ADR 0041) | state lokal agent | → `Device.policy_version_seen` (diterima) dan kolom enforcement (`applied`/`partial` + hasil per rule); applied hanya setelah semua rule berkeadaan terminal |
| `context.agent.version_code` | `PackageInfo` | → atensi `AGENT_OUTDATED` |
| `os.*` | `Build`, `Settings.Global` | developer options / ADB → atensi |
| `outbox_pending_count`, `outbox_oldest_occurred_at` | outbox lokal | dashboard: "N event antre" |
| `current_session_client_event_id` | sesi shift aktif | rekonsiliasi custody |

**Server**: memperbarui `device.last_seen_at` (waktu server) dan snapshot terakhir; **tidak** menyimpan riwayat penuh (ADR 0010 — hanya ringkasan harian). Respons: `state`, `desired_policy_version`, `commands_pending`, `next_heartbeat_seconds`, `renewal_challenge`, `trust_anchors`, `signal_transports`, `agent_update_required`, `device_mode` (mode custody grup perangkat, ADR 0009 — agent hanya menawarkan Check In bernama saat nilainya `shared_login`; tidak ada/hilang berarti tertutup).

**Online/offline** (ADR 0067): perangkat semua platform **online** bila `last_seen_at` berumur paling lama **20 menit** (satu interval 15 menit plus kelonggaran); selain itu **offline**. `last_seen_at` diperbarui oleh heartbeat dan oleh `POST /v1/agent/signal` (paling sering sekali per menit). Alert offline dan system health memakai ambang per tenant (bawaan 1 jam) dengan lantai 20 menit yang sama.

## 5. Doorbell (MVP: long-poll)

- `WaitForSignal{cursor, hold_seconds}`. Server **langsung** menjawab bila cursor usang (ada perintah dengan `sequence` > cursor, versi policy diinginkan berubah, state device berubah, renewal diperlukan). Bila tidak, server menahan hingga sinyal (via PostgreSQL `LISTEN agent_signal`) atau `min(hold_seconds, 270)` lalu menjawab dengan `reasons` kosong + cursor baru.
- Cursor bersifat opaque bagi agent (server mengkodekan mis. `seq:policy:state`).
- **Hold adaptif agent**: mulai 60 s; tiap long-poll selesai normal → +30 s hingga 270 s; putus sebelum waktunya → kembali ke nilai sukses terakhir dan kunci 6 jam. Simpan per SSID jaringan.
- Timeout HTTP klien = `hold + 30 s`. Setelah balasan, agent menjalankan sinkron (§2) lalu segera membuka long-poll baru.
- Long-poll hanya berjalan saat foreground service aktif dan jaringan tersedia. Saat Doze, agent bergantung pada heartbeat ber-jadwal (WorkManager) — latensi menit-jam diterima (ADR 0031).

## 6. Perintah (at-least-once, idempoten)

**Pengiriman**: server mengembalikan semua perintah yang **belum final dan belum kedaluwarsa** untuk perangkat itu, urut `sequence`, maks 20. Perintah yang sudah dikirim tetapi belum dilaporkan **dikirim ulang** — inilah at-least-once.

**Pemetaan status** (kolom `command.status` migrasi 0001):

| Kejadian | Status server |
|---|---|
| Admin dispatch | `queued` |
| Muncul di respons `FetchCommands` | `sent` (+ `sent_at`, hanya transisi pertama) |
| `RECEIVED` | `acknowledged` |
| `SUCCEEDED` | `succeeded` (final) |
| `FAILED` / `UNSUPPORTED` / `EXPIRED` | `failed` (final) dengan `failure_reason` = error_code / `unsupported` / `expired` |
| Kedaluwarsa di server tanpa laporan | `failed` / `expired` oleh job server |

Transisi hanya maju (queued → sent → acknowledged → succeeded|failed). Laporan yang mundur atau duplikat **diterima (masuk `accepted_command_ids`) tetapi tidak mengubah apa pun** dan tidak menulis audit (ADR 0025: transisi saja).

**Aturan agent:**
1. Saat perintah diterima: tulis ke DB lokal (Room) dengan `command_id` sebagai primary key **sebelum** eksekusi. Bila `command_id` sudah ada → jangan eksekusi lagi; laporkan ulang status terakhir yang tersimpan.
2. Bila `now_server_estimate > expires_at` → laporkan `EXPIRED`, jangan eksekusi.
3. Payload `oneof` kosong/tidak dikenal → `UNSUPPORTED`.
4. Laporkan `RECEIVED` (boleh digabung dengan hasil bila eksekusi cepat), lalu hasil final. Laporan tertunda disimpan di DB lokal dan dikirim ulang dengan backoff hingga ada di `accepted_command_ids`.
5. Catatan perintah selesai disimpan ≥ 30 hari (lebih lama dari TTL perintah maksimum) agar duplikat lambat tetap terdeteksi.

**Perintah destruktif / tidak bisa dilaporkan setelah selesai:**
- `reboot`: tulis status `SUCCEEDED` pending ke DB lokal **sebelum** `DevicePolicyManager.reboot`; dilaporkan setelah boot. Bila reboot gagal dipanggil → `FAILED`.
- `wipe`: laporkan `RECEIVED` dan tunggu `accepted_command_ids` (maks 10 s), lalu `wipeData`. Server menganggap `acknowledged` `wipe` sebagai "terkirim"; kredensial dicabut (ADR 0032 §5). Hasil final ditandai server sebagai `succeeded` bila perangkat tidak muncul lagi dengan sertifikat itu.
  - **Implementasi JSON (ADR 0053):** agent meng-ack `succeeded` **sebelum** reset, jadi `succeeded` berarti "perintah diterima HP", bukan "data sudah terhapus". Bila reset ternyata tidak jalan, agent mengirim `POST /v1/agent/commands/{id}/ack` `{"result":"failed","reason":"..."}`, juga sesudah ack `succeeded` untuk perintah yang sama (200; hanya `wipe`, hanya dari HP pemilik perintah; jenis lain tetap 409). Status menjadi `failed` dengan `failure_reason` berawalan `not confirmed: ` (reset masih bisa jalan beberapa detik kemudian). Bila pendaftaran yang sama masih menghubungi lebih dari 1 menit sesudah ack, server memastikan `failed` (tanpa awalan itu), baik sebelumnya `succeeded` maupun belum pasti. Keduanya memunculkan alert kritis `device.wipe_failed` (satu yang terbuka per HP), membatalkan `retire_on_wipe`, dan admin bisa mengirim wipe lagi atau melepas HP. `retire_on_wipe` melepas otomatis HP yang diam 45 menit sesudah ack `succeeded`.
- `unenroll`: laporkan `SUCCEEDED`, lalu hapus kunci Keystore, hentikan service, `clearDeviceOwnerApp` (atau `wipeData` bila policy group mengharuskan).

**TTL default perintah** (ditetapkan server saat dispatch, bisa diatur admin):

| Perintah | TTL default | Alasan |
|---|---|---|
| `lock` | 24 jam | kunci basi setelah sehari membingungkan |
| `reboot` | 24 jam | |
| `message` | 72 jam | |
| `wipe` | 30 hari | perangkat hilang mungkin baru online lama kemudian |
| `unenroll` | 30 hari | |
| `sync` | 1 jam | |

## 7. Policy

- Satu sumber skema: `AgentPolicy.contents` adalah `cendoryx.v1.PolicyContents` yang sama dengan dashboard.
- `GetPolicy{known_version}`: bila `known_version == desired_version` → `policy` kosong (murah). Bila berbeda → policy lengkap versi diinginkan (bukan diff — ukuran kecil dan menghindari kesalahan penerapan berantai).
- Versi diinginkan = versi terbit terbaru group perangkat (ADR 0014). **Tidak ada penurunan versi oleh agent**: agent hanya menerapkan `version > applied`, kecuali server secara eksplisit memindahkan perangkat ke group lain (versi group baru boleh lebih kecil; agent mendeteksi via `group_id` berubah).
- **Enforcement (ADR 0041):** agent menerapkan tiap rule yang didukung skema secara idempoten, mencatat hasil per item (applied/unsupported/failed) tahan-crash, lalu mengirim `applied_policy_version` + `policy_apply_state` + `policy_rule_status` lewat heartbeat. `policy_version_seen` tetap berarti versi yang baru diterima, bukan bukti penerapan. Rule di luar skema dilaporkan `unsupported`, tidak dieksekusi setengah jalan.
- Policy terakhir **tetap berlaku offline** dan setelah reboot (disimpan terenkripsi lokal).
- **Tanpa kebijakan (ADR 0067):** bila grup perangkat tidak punya versi terbit, `GET /v1/agent/policy` menjawab `200 {"policy_id":"00000000-0000-0000-0000-000000000000","version":2147483647,"published_at":"<RFC3339>","rules":{}}` (bukan 204): `rules` kosong mencabut semua pembatasan yang pernah diterapkan. `2147483647` adalah penanda (agent lama menolak versi 0); agent melaporkannya apa adanya dan server menyimpannya sebagai `0`. Kesalahan baca, grup tidak sah, atau grup yang tidak terlihat oleh tenant dijawab 5xx, tidak pernah kebijakan kosong.
- **Pelepasan dua tahap (ADR 0067):** `DELETE /v1/devices/{id}` pada HP Android dengan kredensial hidup tidak mencabut kredensial. Selama pelepasan, kredensial itu hanya boleh ke `GET /v1/agent/policy` (selalu kebijakan kosong), `POST /v1/agent/heartbeat` (tanpa `agent_update`), `POST /v1/agent/signal`, dan `GET /v1/agent/commands` (selalu kosong); endpoint perangkat lain menjawab **409** (401/403/404/410 akan mematikan agent sebelum aturan dicabut). Pelepasan selesai hanya oleh heartbeat yang dalam laporan itu juga berisi `applied_policy_version: 2147483647` dan `policy_apply_state: "applied"`; kredensial dicabut dalam transaksi yang sama. `partial` tetap menunggu.

## 8. Outbox event

**Penyimpanan**: tabel Room `outbox` (append-only), terenkripsi dengan kunci Keystore AES terpisah. Setiap event: `client_event_id` (UUIDv4 baru, dibuat **saat kejadian**, tidak pernah dipakai ulang), `sequence` (penghitung persisten monoton per perangkat), `occurred_at` (jam perangkat), `boot_id`, `elapsed_realtime_ms`, `clock_offset_ms` (bila tahu).

**Kaitan shift session (migrasi 0001):**
- `ShiftLoginEvent.client_event_id` → `shift_session.client_event_id`; `UNIQUE(tenant_id, device_id, client_event_id)` membuat replay aman: insert kedua → `DUPLICATE`.
- `ShiftLogoutEvent.session_client_event_id` merujuk login pembukanya; server mengisi `ended_at` + `close_reason`.
- **Urutan**: server memproses event per perangkat urut `sequence`. Logout yang tiba sebelum login-nya (tidak terjadi bila agent mengirim urut; tetap ditangani) → `RETRY` hingga login ada, maks 24 jam lalu `REJECTED`.
- **Konflik "satu operator = satu perangkat"** (ADR 0009, index `shift_session_active_operator`): login operator X di perangkat B saat X aktif di A → server menutup sesi A dengan `close_reason = replaced_on_other_device` (nilai khusus server; tidak ada di enum agent karena perangkat A tidak tahu) di transaksi yang sama, `ended_at` = `started_at` sesi B (waktu ter-koreksi). Login offline yang lebih tua dari sesi aktif yang lebih baru **tidak** membuka ulang sesi: dicatat sebagai sesi tertutup (`started_at`..login berikutnya) atau `REJECTED` bila tidak masuk akal — index unik parsial di 0001 menjadi pagar terakhir.
- `employee_id` yang tidak dikenal server (mis. operator dihapus setelah agent memvalidasinya offline) → `REJECTED` dengan `error_code=unknown_operator` + alert ke admin, karena `shift_session.operator_id` wajib NOT NULL. Ini celah yang terlihat di laporan custody (perangkat tanpa pemegang tercatat), bukan data yang dikarang.

**Pengiriman**: batch ≤ 100 event / 256 KiB, urut `sequence` — batch yang tidak monoton
menurun atau berisi `sequence` ganda ditolak utuh dengan HTTP 400 dan tidak ada event yang
mendarat; agent yang benar selalu mengirim menaik karena outbox diurutkan. Per event server menjawab `ACCEPTED` / `DUPLICATE` (hapus dari outbox) / `REJECTED` (hapus, log lokal) / `RETRY` (simpan). Event `RETRY` tidak memblokir event lain kecuali pasangan login/logout sesi yang sama. Respons upload membawa `watermark` = `sequence` tertinggi yang sudah diterima server untuk perangkat itu; bila watermark lebih tinggi dari event yang masih antre (identitas sama, penghitung lokal reset), agent menomori ulang event yang belum terlihat melewatinya — `client_event_id` dan urutan relatif dipertahankan — lalu mencoba lagi pada pass sinkron berikutnya.

**Batas offline (TTL)**:

| Batas | Default | Diatur via |
|---|---|---|
| Umur maksimum event | **30 hari** | `AgentSettings.outbox_max_age_days` |
| Jumlah maksimum | **50.000** event (±25 MB) | `outbox_max_events` |
| Prioritas saat penuh | event shift/custody & audit kiosk **tidak pernah dibuang** sebelum event telemetri (`policy_applied`, lifecycle) | tetap |

Saat batas tercapai: buang event prioritas rendah tertua, lalu catat satu `AGENT_LIFECYCLE_KIND_OUTBOX_OVERFLOW` dengan jumlahnya. Event custody yang melewati umur maks tetap dikirim (ditandai lambat), karena laporan custody adalah fitur inti.

## 9. Error, retry, backoff, jitter

**Klasifikasi** (kode Connect → perilaku agent):

| Kode Connect | Contoh `AgentErrorReason` | Perilaku |
|---|---|---|
| `unavailable`, `deadline_exceeded`, `internal`, error jaringan/TLS sementara | `SERVER_UNAVAILABLE` | retry dengan backoff |
| `resource_exhausted` | `RATE_LIMITED`, `BATCH_TOO_LARGE` | tunggu `retry_after_seconds`; perkecil batch |
| `unauthenticated` | `CERTIFICATE_EXPIRED` | `RenewCertificate` sekali, lalu ulang |
| `unauthenticated` | `CERTIFICATE_UNKNOWN` | berhenti; tampilkan "perlu enroll ulang" |
| `permission_denied` | `DEVICE_RETIRED` | jalankan alur unenroll lokal |
| `failed_precondition` | `DEVICE_PENDING_APPROVAL`, `AGENT_TOO_OLD` | heartbeat saja / self-update |
| `invalid_argument` | `CSR_INVALID` dsb. | jangan retry tanpa perubahan; log |
| Kegagalan pin/sertifikat server | — | **jangan** fallback ke trust store sistem; retry dengan backoff maksimum, tampilkan "jaringan memblokir koneksi aman" |

**Backoff**: *full jitter* eksponensial ([AWS Architecture Blog](https://aws.amazon.com/blogs/architecture/exponential-backoff-and-jitter/)):
```
sleep = random_uniform(0, min(cap, base * 2^attempt))
base = 2 s, cap = 300 s (sinkron) / 900 s (enrollment & renew)
sleep = max(sleep, retry_after_seconds dari server)
```
- Reset `attempt` setelah satu request sukses.
- **Thundering herd**: setelah server pulih atau jaringan pabrik kembali, 1.000 perangkat bisa menyerbu sekaligus. Karena itu: (1) sinkron dipicu `NETWORK_RESTORED` ditunda acak 0–30 s; (2) heartbeat terjadwal ber-jitter ±10 %; (3) server boleh mengembalikan `resource_exhausted` + `retry_after_seconds` ber-jitter saat beban tinggi.
- HTTP `Retry-After` ([RFC 9110 §10.2.3](https://www.rfc-editor.org/rfc/rfc9110#section-10.2.3)) dihormati juga bila ada perantara yang mengembalikan 503.
- **Antrean server**: hanya sebagian kolam database (3/5) yang boleh dipakai permintaan perangkat sekaligus. Yang tidak mendapat giliran dalam 5 s dijawab 503 + `Retry-After: 5` tanpa diproses, jadi aman diulang; `POST /v1/agent/commands/{id}/ack` tidak pernah ditolak. Long-poll yang menunggu dan unduhan tidak memegang giliran.
- Timeout per request: 30 s (kecuali long-poll: hold + 30 s). Connect deadline dikirim via header `Connect-Timeout-Ms`.

## 10. Jam & clock skew

Prinsip: **waktu server otoritatif untuk keputusan; waktu perangkat hanya dicatat.**
1. Setiap respons membawa `server_time`. Agent menghitung `offset = server_time − (t_send + t_recv)/2` (dengan `elapsedRealtime` untuk RTT) dan menyimpannya per `boot_id`.
2. Keputusan berbasis waktu di agent (TTL perintah `expires_at`, `renew_after`, umur outbox) memakai **perkiraan waktu server** = `now_device + offset` bila offset diketahui; bila belum pernah sinkron di boot ini, pakai jam perangkat.
3. Event membawa `occurred_at` (jam perangkat), `boot_id`, `elapsed_realtime_ms`, dan `clock_offset_ms`. Server menghitung **waktu terkoreksi**:
   - bila `clock_offset_ms` ada → `occurred_at + offset`;
   - bila tidak, tetapi request yang sama memuat `boot_id` yang sama → `server_time_request − (elapsed_realtime_request − elapsed_realtime_event)` (monoton, kebal salah jam);
   - selain itu → `occurred_at` apa adanya, ditandai `clock_unverified`.
   Server menyimpan **keduanya** (waktu perangkat asli dan terkoreksi) untuk audit custody.
4. Skew |offset| > **5 menit** → atensi "jam perangkat salah" di dashboard; > 24 jam → event diberi tanda dan laporan custody menampilkan peringatan.
5. TLS: sertifikat diterbitkan dengan `notBefore` mundur (klien −5 menit, server −1 hari) agar skew kecil tidak memutus koneksi. Policy dasar mewajibkan waktu otomatis (ADR 0032 §4).
6. Perangkat dengan jam rusak parah (TLS gagal karena "not yet valid"/"expired") tidak dapat menghubungi server — agent menampilkan diagnosa "periksa tanggal & jam".

## 11. Versi & kompatibilitas

- **Paket** `cendoryx.agent.v1` hanya berubah **aditif**: field/enum/RPC/kasus `oneof` baru boleh; menghapus, mengganti nomor atau tipe field TIDAK BOLEH. Field yang ditinggalkan → `reserved`. Ditegakkan oleh `buf breaking` (ADR 0003) di CI aliran A.
- **`protocol_revision`** (minor, mulai 1) di `AgentInfo` dan `ServerContext`: perilaku baru yang bukan sekadar field (mis. semantik cursor baru) dinaikkan di sini; server WAJIB tetap melayani revisi lama yang masih ≥ `min_supported_version_code`.
- **`capabilities`**: server mengirim jenis perintah/fitur hanya bila agent mengiklankan kemampuan (`command.lock`, `command.wipe`, `signal.longpoll`, `signal.mqtt`, …). Perintah tanpa kemampuan tetap boleh dikirim (agent menjawab `UNSUPPORTED`), tetapi dashboard SEBAIKNYA menonaktifkan tombolnya.
- **Kapabilitas kiosk yang menolak terbit (422):** `kiosk_categories_v1` (kiosk kategori), `kiosk_prereq_install_v1` (pemasangan APK prasyarat), dan `kiosk_single_v1` (kiosk satu aplikasi). Server menolak terbit (422 `kiosk_preflight_failed`, `publish_blocked_reason: agent_upgrade_required`) bila ada perangkat target yang belum melaporkan kapabilitas yang dibutuhkan bentuk kiosk itu. `kiosk_single_v1` wajib untuk kiosk yang menahan tepat satu aplikasi selain agent itu sendiri: agent lama hanya mengisi daftar izin lalu menunggu aplikasi itu memanggil `startLockTask`, tidak terjadi, dan melaporkan "diterapkan" tanpa mengunci — termasuk APK 0.4.0 lama. Kiosk yang menargetkan agent sendiri atau kategori tidak memerlukannya. Menerbitkan ulang isi kiosk satu aplikasi yang **sudah terbit** dengan isi sama tidak ditolak: perangkat tanpa kapabilitas itu tetap dicantumkan di `unmet_devices` (peringatan) tetapi tidak memblokir, sehingga `ready` tetap `true` dan terbit berjalan; mengubah aplikasi atau bentuknya kembali ditolak sampai agent diperbarui. 422 memuat `unmet_devices[].device_id` dan `device_name` perangkat yang menghalangi.
- **Koreksi laporan penerapan saat dibaca:** agent tanpa `kiosk_single_v1` melaporkan rule kiosk satu aplikasi sebagai `applied` padahal perangkat tidak terkunci. Server mengoreksinya di jalur baca (detail perangkat, daftar/ringkasan grup, ringkasan): bila kiosk terbit grup menahan tepat satu aplikasi selain agent, perangkat belum melaporkan `kiosk_single_v1`, dan `applied_policy_version` perangkat sama dengan versi terbit itu, maka `policy_apply_state` menjadi `failed` dan `policy_rule_status` memuat `{"rule":"kiosk","state":"failed","reason":"kiosk_not_locked"}`. Ini berlaku untuk perangkat yang sudah ada, baru mendaftar, atau dipindah ke grup itu, tanpa menolak pendaftaran/perpindahan. Setelah agent melapor `kiosk_single_v1` pada heartbeat berikutnya, koreksi berhenti dan laporan agent dipakai apa adanya (pulih sendiri). Laporan tersimpan tidak diubah; koreksi hanya pada hasil baca.
- **Enum tidak dikenal**: proto3 mempertahankan nilai numerik; agent/server WAJIB memperlakukan nilai tidak dikenal sebagai `UNSPECIFIED`/"tidak didukung", tidak crash.
- **Agent lama**: server mendukung **N−2 minor versi agent** atau 12 bulan, mana yang lebih panjang. Di bawah `min_supported_version_code`: hanya `Heartbeat` + jalur update (ADR 0015) dilayani, RPC lain → `failed_precondition / AGENT_TOO_OLD`.
- **v2** = paket baru `cendoryx.agent.v2` di path baru; server melayani v1 dan v2 berdampingan selama masa transisi.

## 12. Batas & ukuran (server menegakkan)

| Batas | Nilai |
|---|---|
| Body request maks | 1 MiB (enrollment: 64 KiB) |
| `FetchCommands.max_commands` | ≤ 20 |
| `ReportCommandStatus.updates` | ≤ 50 |
| `UploadEvents.events` | ≤ 100 / 256 KiB |
| Rate limit per sertifikat | 120 request/menit (burst 30), di luar long-poll aktif |
| Long-poll bersamaan per sertifikat | 1 (yang baru menggantikan yang lama) |
| Rate limit enrollment per token | 60/menit; per IP 300/menit |

## 13. Perkiraan beban (1.000 perangkat/tenant)

- Heartbeat 15 menit: ±1,1 req/s. Long-poll 270 s: ±3,7 req/s + ±1.000 koneksi tertahan (goroutine + soket, ±10–50 MB RAM). Sinkron setelah sinyal: lonjakan pendek.
- Total rata-rata < 10 req/s per tenant — jauh di bawah kemampuan satu proses Go + PostgreSQL. Penulisan DB dominan: `last_seen_at` + snapshot heartbeat (SEBAIKNYA di-*batch* atau dibatasi 1 tulis/menit per perangkat).

## 14. Yang sengaja di luar v1
Inventaris aplikasi terpasang, lokasi GPS, pembaruan APK (ADR 0015), cache daftar operator untuk login offline (ADR 0009), remote view. Semua akan menjadi RPC/event aditif di `agent.v1`.
