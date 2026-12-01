# Pertanyaan Terbuka — Cendoryx

Hal-hal yang belum diputuskan. Hapus dari daftar setelah dibuat ADR / masuk dokumen.

## A. Keputusan pemilik produk (diputuskan 2026-10-30)
1. ~~Kanal alert~~ → Email + Telegram (ADR 0010).
2. ~~Role admin~~ → Owner, Admin, Operator Manager, Helpdesk, Viewer.
3. ~~Retensi~~ → default 5 tahun, maks 7 tahun, per kategori (ADR 0010).
4. ~~Region~~ → Cloud di Indonesia + On-Premises (ADR 0010).
5. **Perangkat uji: belum ada.** Pengembangan awal memakai Android Emulator (API 26 & 34). Perlu minimal 1 perangkat Zebra (mis. seri TC) sebelum Fase 2 (OEMConfig/StageNow).
6. ~~Legal~~ → ditangani pemilik.
7. Identitas visual → **menyusul.** Arah visual sudah final (design system v1.0); yang belum: logo final, favicon, ikon aplikasi agent.

## B. Desain teknis
1. ~~Alur enrollment detail~~ → kontrak token + payload provisioning ada (ADR 0014, 0017). Re-enrollment setelah wipe belum diputuskan.
2. ~~Model Policy~~ → draft/publish + revision token (proto v1, ADR 0014/0017). **Belum diputuskan:** pewarisan Tenant → Group → Device dan resolusi konflik.
3. ~~Identitas & keamanan perangkat~~ → dirancang di ADR 0032 (kunci EC P-256 di Keystore + attestation, sertifikat klien 30 hari dengan rotasi, pinning CA privat, revokasi saat wipe). **Masih terbuka:** pencarian tenant dari sertifikat sebelum konteks tenant ada (butuh `SECURITY DEFINER` atau tabel pemetaan global — bertabrakan dengan ADR 0017), dan FRP/enterprise reset di Zebra/Honeywell.
4. **Kunci signing APK agent:** wajib dijaga & dibackup (kehilangan = factory reset massal).
5. ~~Update agent~~ → kanal Pilot/Stabil dan rollout bertahap (ADR 0015); versi protokol dan penanda `agent_update_required` ada di [agent-v1.md](protocol/agent-v1.md). Mekanisme self-update agent sendiri belum dirancang.
6. ~~Perilaku offline~~ → idempotency key pada command & `client_event_id` pada shift session (skema 0001). TTL antrian, batas outbox (30 hari / 50.000 event), dan backoff ditetapkan di [agent-v1.md](protocol/agent-v1.md) §6 dan §8.
7. **Operasional on-prem:** backup/restore, upgrade, monitoring, spesifikasi minimum — **belum dirancang**; kunci CA dan backup-nya masuk runbook ini (ADR 0032).
8. ~~Kebijakan sesi & pembatasan login~~ → TOTP wajib, sesi 8 jam, kunci bertahap + kuota klien (ADR 0019, 0020). **Belum diputuskan:** WebAuthn sebagai faktor kedua alternatif dan **pemulihan mandiri** (butuh pengiriman email + token sekali pakai). Buka-kunci dan reset kredensial sudah ada lewat CLI offline (ADR 0023).
9. **Bootstrap tenant:** jalur istimewa teraudit untuk membuat Partner/Tenant pertama (ADR 0017) — perlu CLI/runbook.
10. ~~Token CSRF~~ → guard origin + `SameSite=Strict` + allowlist cukup untuk operasi tulis JSON saat ini; token CSRF eksplisit dipertimbangkan lagi bila penulisan menerima `Content-Type` non-JSON atau permukaan tulis tumbuh (ADR 0024).
11. **Alamat email internasional (EAI):** migrasi 0004 membatasi alamat admin ke ASCII huruf kecil, karena normalisasi Unicode penuh belum diputuskan (ADR 0021). Bila pelanggan butuh `josé@…`, perlu NFKC + case folding eksplisit di satu tempat.
12. **Kunci throttle ber-HMAC:** tabel `login_throttle` menyimpan SHA-256 alamat; entropi alamat rendah, jadi pembaca database dengan daftar kandidat bisa mengonfirmasi satu alamat (ADR 0020). Perlu rahasia server dan rotasinya bila ini dipandang penting.
13. **Kuota sign-in multi-replika:** kuota per klien saat ini hanya di memori proses, jadi N replika = N kali anggaran (ADR 0020). Perlu penyimpanan bersama (Redis/PostgreSQL) sebelum menjalankan lebih dari satu instans.
14. **Jalur pemulihan APK agent (2026-12-01):** Android menolak downgrade in-place, jadi TC22 yang sudah di vc8 lab (`0.2.7-lab.a52a248`) tidak bisa kembali ke vc7. Satu-satunya jalur adalah APK bertanda tangan sama dengan versionCode ≥ 9. Owner perlu memutuskan apakah build pemulihan vc9 dibuat dan bagaimana versionCode lab dipisahkan dari urutan rilis resmi ([handoff-2026-12-01](plans/handoff-2026-12-01.md)).
15. **Rollback agent Samsung SM-T515:** tablet masih memakai agent debug `0.2.0-agent-loop` vc2 dan belum ada APK rollback tervalidasi. Perlu keputusan jalur upgrade/pulang (dan endpoint lab tujuan) sebelum APK di tablet diganti.

## C. Desain (diputuskan 2026-10-30, ADR 0013)
1. ~~Peta site~~ → **peta geografis** (MapLibre; on-prem offline memakai PMTiles Indonesia).
2. ~~Kiosk launcher~~ → **grid tile besar berlabel** + header logo + status strip.
3. ~~Custody Report~~ → **pencarian "siapa pegang?" → Timeline (Gantt) → Tabel/export**.
4. ~~Bahasa agent~~ → **policy per Group** (default ikut perangkat) + preferensi bahasa per operator.
14. **Bucket hari pada laporan pemakaian custody:** `GET /v1/reports/usage` memakai hari kalender **UTC** (satu jam untuk semua site, dinyatakan eksplisit di API dan UI). Default konservatif dipilih karena satu tenant bisa memegang site di beberapa zona waktu; jika kelak ada tenant yang butuh agregasi per zona site, bucket per `site.time_zone` bisa ditambahkan tanpa mengubah kontrak (tambahkan parameter `bucket=site_zone`).
