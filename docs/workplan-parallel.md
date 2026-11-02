# Rencana Kerja Paralel — Cendoryx

Disusun 2026-11-02. Tujuan: menjalankan beberapa aliran kerja sekaligus, bukan satu increment kecil per giliran.

## Mengapa sekarang lambat

| Penyebab | Dampak | Perbaikan |
|---|---|---|
| Satu increment kecil → satu putaran review penuh | Banyak waktu habis di review berulang atas perubahan kecil | **Review per gelombang**, bukan per commit |
| Satu agen, satu working tree | Tidak ada pekerjaan lain berjalan saat menunggu tes/Docker | **Git worktree per aliran** + sub-agen |
| `handler.go`, `rbac.go`, i18n, nomor migrasi dipakai semua fitur | Paralel pasti bentrok saat merge | **Gelombang 0**: pecah titik panas dulu |
| Keputusan produk muncul di tengah jalan | Kerja berhenti menunggu jawaban | **Daftar keputusan** dijawab sekali di depan |

## Prinsip

1. **Satu aliran = satu worktree = satu branch** (`ws/<nama>`), dikerjakan sub-agen sendiri.
2. **Kepemilikan file eksklusif.** Aliran hanya menyentuh file miliknya; file bersama hanya lewat titik ekstensi yang disiapkan di Gelombang 0.
3. **Kontrak dulu.** Bentuk JSON/proto disepakati sebelum backend dan frontend berjalan bersamaan.
4. **Integrator tunggal** (agen utama) merge berurutan, menjalankan suite penuh setelah tiap merge.
5. **Definition of Done per aliran**: `go vet` + tes unit + integrasi PostgreSQL + (bila UI) `tsc` + e2e + ADR/README. Tanpa itu, tidak di-merge.

## Gelombang 0 — Persiapan anti-bentrok (agen utama, ±½ hari)

| Tugas | Hasil |
|---|---|
| Pecah pendaftaran rute | `handler.go` memanggil `registerAlertRoutes`, `registerAuditRoutes`, … di file domainnya; aliran baru cukup menambah satu baris + file sendiri |
| Reservasi nomor migrasi | `0006` perintah perangkat · `0007` policy & enrollment · `0008` heartbeat agent |
| Reservasi kapabilitas | `devices.command`, `policies.publish`, `enrollment.issue` ditambahkan sekaligus ke `rbac.go` + matriks glossary |
| Namespace i18n per aliran | `commands.*`, `policyPublish.*`, `enrollLive.*` — tiap aliran hanya menambah kuncinya sendiri |
| Port & data tes per worktree | API `1878x`, Vite `517x`, satu Postgres dengan data probe unik per aliran |

## Gelombang 1 — Lima aliran sekaligus (±1–1,5 minggu)

| Aliran | Isi | Milik file | Bergantung pada |
|---|---|---|---|
| **A · Platform** | GitHub Actions: `go vet`/`go test` + Postgres service + semua migrasi + `tsc`/build web + paritas i18n; Dockerfile + compose produksi; skrip backup | `.github/`, `deploy/` | — |
| **B · Perintah perangkat** | Proto `CommandService` (dispatch/list/cancel), migrasi 0006, store atomik + audit, `POST /v1/devices/{id}/commands`, idempoten via key | `server/internal/*/command*`, `proto/.../command*`, `0006_*` | Gelombang 0 |
| **C · Policy & enrollment** | Publish revisi policy, terbitkan/cabut token enrollment (TTL, sekali pakai), audit, endpoint | `server/internal/*/policy*`, `*enroll*`, `0007_*` | Gelombang 0 |
| **D · Agent Android (kerangka)** | Proyek Kotlin `agent-android/`: Device Owner receiver, layar provisioning QR, klien HTTP enrollment, unit test | `agent-android/` | JDK 17 |
| **F · Protokol agent↔server** | ADR: transport, identitas perangkat (mTLS/sertifikat per device), heartbeat, antrean perintah, offline/outbox | `docs/decisions/0027+` | — |

A, D, F benar-benar independen. B dan C hanya bersinggungan di titik ekstensi Gelombang 0.

## Status Gelombang 1 (2026-11-02) — selesai, terverifikasi

| Aliran | Branch | Hasil |
|---|---|---|
| A · Platform | `ws/a-platform` | CI GitHub Actions (server+Postgres, web, proto), Dockerfile multi-stage (12 MB, non-root), compose produksi + migrate job + backup. **CI hijau di GitHub pada percobaan pertama** (139 s). |
| B · Perintah | `ws/b-commands` | Migrasi 0006, dispatch idempoten + audit, wipe dengan konfirmasi server, cancel. |
| C · Policy & enrollment | `ws/c-policy` | Migrasi 0007, publish revisi immutable (trigger), token sekali pakai (hanya hash), redeem atomik. |
| D · Android | `ws/d-android` | Kerangka Kotlin Device Owner, provisioning QR, klien enrollment, 18 tes JVM; `assembleDebug` + `lint` lulus. |
| F · Protokol | `ws/f-protocol` | ADR 0031/0032 + katalog pesan v1 + proto `cendoryx.agent.v1`; `buf lint/build/breaking` lulus. |

Konflik merge (5 file) semuanya "keep both" dan sudah diselesaikan. Setelah merge: `go vet` bersih, seluruh paket + tes integrasi PostgreSQL lulus, paritas i18n 1.171 kunci.

## Gelombang 1.5 — Enrollment tuntas (2026-11-02)

- `POST /v1/agent/enroll`: token → perangkat + kredensial dalam satu transaksi, idempoten per (token, `device_key`), semua penolakan identik, berkuota (ADR 0033, migrasi 0008).
- Lookup kredensial sebelum konteks tenant memakai policy RLS sempit — celah yang ditandai stream F terjawab untuk jalur bearer.
- Prosedur pengerasan (Doze Zebra, kunci signing, latensi) di [runbooks/agent-hardening.md](runbooks/agent-hardening.md).

## Gelombang 2 — Menyambung (±1–2 minggu)

| Aliran | Isi | Bergantung pada |
|---|---|---|
| **E · UI live** | Kirim perintah dari halaman perangkat, publish policy, terbitkan QR enrollment nyata | B, C |
| **D2 · Agent tersambung** | Enrollment memakai token C, heartbeat sesuai protokol F | C, F |
| **G · Heartbeat/online** | Server menerima heartbeat, status online nyata, alert offline otomatis | F |


### Progress lanjutan A/B/C (2026-11-02)

| Aliran | Hasil terverifikasi |
|---|---|
| A · Agent policy | Android mengambil policy published, menyimpan snapshot secara durable sebelum heartbeat, dan mengirim `policy_version_seen`. Ini bukan bukti enforcement (ADR 0038). |
| B · Device detail | `GET /v1/devices/{id}` memakai tenant dari sesi; dashboard live menampilkan fakta API dan ringkasan perintah tenant. Browser E2E lulus. |
| C · Emulator | AVD Device Owner menjalani enrollment, heartbeat, fetch policy dan message command/ack; [hasil serta harness](runbooks/android-emulator-agent-loop.md). |

## Gelombang 3 — Perangkat nyata (±2–3 minggu)

Agent menjalankan `lock`/`reboot`/`pesan` end-to-end di emulator API 26 & 34, hasil kembali ke server dan tercatat di audit. Ini titik **pilot pertama**.

## Estimasi dampak (jujur)

| | Serial (sekarang) | Paralel |
|---|---|---|
| Sisa Fase 0 | 3–5 minggu | **±1–1,5 minggu** |
| Sampai perintah jalan di emulator | ±3–4 bulan | **±5–7 minggu** |

Batasnya: integrasi tetap serial, satu Docker/Postgres dipakai bersama, dan Fase 2 (Zebra) tetap menunggu perangkat fisik. Paralel mempercepat ±2–3×, bukan 5×.

## Status Gelombang 0 (2026-11-02) — selesai

- Rute dipecah ke `server/internal/httpapi/routes.go` (`registerXRoutes`), dengan helper `requireCap`. Aliran baru menambah fungsi register di filenya sendiri + satu baris di `New`.
- Kapabilitas dipesan di `rbac.go` + matriks glossary: `devices.command` (owner, admin, helpdesk), `policies.publish`, `enrollment.issue` (owner, admin).
- Migrasi dipesan: `0006` perintah (aliran B), `0007` policy publish & enrollment (aliran C), `0008` heartbeat (Gelombang 2).
- JDK 17 portabel: `%LOCALAPPDATA%\cendoryx-tools\jdk-17.0.20.1+1`.
- Remote: `https://github.com/torpedoliar/CENDORYX` (publik).

## Keputusan (dijawab 2026-11-02)

1. JDK 17 → dipasang portabel. 2. Remote → `torpedoliar/CENDORYX`. 3. Perintah MVP → `lock`, `reboot`, `message`, `wipe` (wipe dengan konfirmasi ganda). 4. Transport → "best practice", diputuskan di ADR aliran F. 5. Review per gelombang.

## Keputusan yang perlu dijawab sebelum Gelombang 1 (arsip)

1. **Pasang JDK 17** (sekarang hanya Java 8; Android Gradle Plugin butuh 17)?
2. **Remote GitHub** untuk CI: repo mana, privat?
3. **Perintah MVP**: `lock`, `reboot`, `message`, `wipe`? (`wipe` butuh konfirmasi ganda di UI.)
4. **Transport MVP**: MQTT via NATS seperti roadmap, atau HTTP long-poll dulu lalu MQTT?
5. **Ritme review**: per gelombang, bukan per commit?
