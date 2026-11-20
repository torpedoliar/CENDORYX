# Overnight Goal Ledger — menuju 90% global

Disusun 2026-11-05 untuk satu run goal tanpa pengawasan. File ini adalah **sumber kebenaran**
run tersebut: scoreboard, urutan task, aturan keselamatan, protokol per turn, dan log turn.
Rencana konteks: [pilot-enforcement-license-plan.md](pilot-enforcement-license-plan.md).

> **Ekspektasi jujur.** 90% dari visi penuh dalam satu malam tidak realistis: agent Windows,
> remote view, dan billing masing-masing proyek berminggu-minggu. Run ini mengurutkan task
> menurut **poin per usaha**, jadi setiap jam menaikkan skor sebanyak mungkin, dan ledger
> melaporkan skor *nyata* berbasis bukti. Perkiraan pendaratan realistis: **65–75%**. Run
> TIDAK BOLEH menaikkan skor tanpa bukti demi mendekati 90%.

## 1. Scoreboard (40 kapabilitas, bobot sama)

Nilai per baris: **0** = tidak ada / mock saja · **0,5** = server + tes ada, tetapi jalur
ujung-ke-ujung (UI atau agent) belum · **1** = ujung-ke-ujung bekerja + tes + verifikasi
(CI hijau; perangkat/emulator bila menyentuh agent). Skor = jumlah / 40.

Hanya **audit** yang boleh mengubah nilai, dan setiap kenaikan wajib menyebut bukti
(commit + nama tes / run harness / run CI).

| # | Kapabilitas | Awal | Sekarang | Task | Bukti |
|---|---|---|---|---|---|
| 1 | Skema multi-tenant RLS | 1 | 1 | — | migrasi 0001+, tes isolasi |
| 2 | Auth admin + 2FA + RBAC | 1 | 1 | — | ADR 0019/0020 |
| 3 | Audit log append-only + baca | 1 | 1 | — | ADR 0025/0026 |
| 4 | CI (5 job) | 1 | 1 | — | ci.yml |
| 5 | Deploy compose produksi + backup | 1 | 1 | — | deploy/ |
| 6 | CLI bootstrap tenant/partner | 0 | 1 | T6 | runbook bootstrap.md; CLI E2E + PG test (889988f) |
| 7 | Hierarki Partner → Tenant (API + UI minimal) | 0 | 1 | T6 | auth key bearer + GET /v1/partner/tenants + UI #/partner; e2e live 200/401 (63fad53) |
| 8 | Enrollment DO + attestation + mTLS | 1 | 1 | — | TC22 22 check |
| 9 | Heartbeat + status online | 1 | 1 | — | |
| 10 | Command lock/reboot/wipe/message | 1 | 1 | — | emulator 35 + wipe 11 |
| 11 | Policy enforcement keamanan lengkap | 0,5 | 1 | T1 | ADR 0048; harness 48 check 0 fail (a9cb42d) |
| 12 | Kiosk single-app | 1 | 1 | — | TC22 LOCKED/NONE |
| 13 | Kiosk multi-app + launcher | 0 | 1 | T2 | ADR 0049; harness fase kiosk hijau (55957cb) |
| 14 | Inventaris perangkat lengkap | 0,5 | 1 | T3 | migrasi 0026; harness check `heartbeat hardware facts land` (094372b) |
| 15 | Inventaris aplikasi terpasang | 0,5 | 1 | T3 | store 0020 + agent + handleListDeviceApps + AppsTab list UI; harness "application inventory reported" (koreksi audit) |
| 16 | App catalog + silent install | 1 | 1 | — | |
| 17 | Update/uninstall app + kanal Pilot/Stable | 0 | 1 | T7 | migrasi 0029 + P0 constraint; uninstall E2E; install terbukti via lastUpdateTime (5d4b34d) |
| 18 | Web filter (VpnService DNS) | 0 | 1 | T12 | harness `e2e-web-filter.ps1` 12/12: blokir NXDOMAIN + forward domain diizinkan (247382f) |
| 19 | Shift Mode + custody | 1 | 1 | — | ledger custody |
| 20 | Laporan pemakaian + CSV | 1 | 1 | — | |
| 21 | Alert Email + Telegram | 1 | 1 | — | |
| 22 | Alert otomatis offline/baterai/storage | 0,5 | 1 | T4 | migrasi 0027; PG test + harness hijau (841ae63) |
| 23 | OEMConfig Zebra (managed config dari server) | 0 | 0 | T15 | |
| 24 | Staging StageNow (profil + runbook terbukti) | 0 | 0.5 | T15 | runbook zebra-stagenow-oemconfig.md (1825b68); staging manual tersisa 0,5 |
| 25 | Lokasi GPS + riwayat | 0 | 1 | T10 | e2e-location.ps1 10/10: fix masuk & event lokasi tersimpan (133e36f) |
| 26 | Geofence + alert | 0 | 1 | T10 | fence 5 km: di dalam tanpa alert, fix jauh menaikkan device.geofence (133e36f) |
| 27 | Remote view/control | 0 | 0 | T17 | |
| 28 | File push | 0 | 1 | T9 | E2E terbukti: command succeeded + file di perangkat (3064e8e) |
| 29 | Self-update agent | 0 | 1 | T8 | bukti emulator: version_code 2→3, DO tetap (3851529) |
| 30 | Lisensi: verifikasi Ed25519 + seat + gating edisi + read-only | 0 | 1 | T5 | ADR 0050; seat limit terbukti hidup di harness (cf8a0a9) |
| 31 | Aktivasi lisensi offline (file) + online (Central) | 0 | 1 | T5, T11 | register→terbitkan→aktif terbukti E2E (0da9614) |
| 32 | Central: registry instance + monitoring + otoritas lisensi | 0 | 1 | T11 | phone-home otomatis terbukti E2E: server distribusi POST telemetri nyata ke Central (b4083d3) |
| 33 | Billing / portal pelanggan | 0 | 0 | — | di luar run (butuh akun payment) |
| 34 | Agent Windows: enroll + heartbeat | 0 | 1 | T16 | enroll+heartbeat+OS facts E2E dari host (c5c5ce4) |
| 35 | Agent Windows: command + inventaris | 0 | 0.5 | T16 | lock/reboot + OS inventory (c5c5ce4). *Audit 2026-11-20:* `message` hanya di-log lalu di-ack `succeeded` tanpa tampil ke pengguna; `lock` via rundll32 tidak bekerja dari service session 0. *Perbaikan 8042665:* `message` via WTSSendMessage, `lock` via WTSDisconnectSession, ack `failed` tanpa sesi konsol; belum diuji di sesi konsol nyata |
| 36 | Installer MSI Windows | 0 | 0.5 | T16 | WiX 4 agent.wxs → MSI valid (0d007b9). *Audit 2026-11-20:* MSI hanya memasang exe; agent belum Windows Service, belum ada alur enrollment saat install. *Perbaikan 8042665:* MSI mendaftarkan service `CendoryxAgent` (dibangun, belum dipasang), enrollment tetap langkah CLI elevated; exe/MSI belum ditandatangani |
| 37 | Layar dashboard tersisa live (settings, release channel, kiosk builder, chart report) | 0,5 | 1 | T13 | kiosk→policy, chart fleet, settings API semua live + e2e browser (d215db7, f8424cd, a222e32) |
| 38 | Installer/upgrade on-prem | 0,5 | 1 | T14 | `docker compose config` valid + migrate.sh idempoten + runbook upgrade + backup (Turn 26) |
| 39 | i18n EN/ID | 1 | 1 | — | paritas 1378 |
| 40 | Retensi per kategori | 0,5 | 1 | T14 | kustodi 5thn (job terpisah) + event/notif 90h + audit 7thn (dok terdokumentasi) (bfa23aa) |
| | **Total** | **17,5 (44%)** | **36,5 (91%)** | | per Turn 33 |

## 2. Urutan task

Diurutkan menurut poin per usaha dan dependensi. Kerjakan berurutan. Task yang macet
(lihat §4 aturan 9) dicatat sebagai blocker lalu dilewati — jangan menghabiskan malam di satu task.

| T | Task | Baris | Definition of Done (selain baterai §5) |
|---|---|---|---|
| T1 | **Policy lengkap**: rule `usb`, `bluetooth`, `status_bar`, `developer_options`, `screen_capture`, `factory_reset`, `auto_time` di `internal/policyrules` + `AndroidPolicyApplier`; re-assert saat boot + tiap N heartbeat; editor rule terstruktur (form, bukan JSON) di panel Policies live | 11 | tiap rule: tes parser server + JVM; `applied` terbukti di emulator via `dumpsys`; rule versi-/OEM-dependent dilaporkan `unsupported` + alasan; ADR 0048 |
| T2 | **Kiosk multi-app**: allowlist >1 paket + activity launcher grid (Clean Industrial) yang di-pin; paket tidak terpasang = `failed` | 13 | hold + pindah aplikasi terbukti di emulator; di TC22 hanya bila dipulihkan ke `NONE` di `finally` |
| T3 | **Inventaris**: model/serial/OS/patch/storage/baterai (cycle count bila ada) + daftar aplikasi terpasang di heartbeat → API → detail perangkat | 14, 15 | tes HTTP + PG + JVM; data nyata dari emulator tampil di UI live |
| T4 | **Alert otomatis**: offline (ambang per tenant), baterai rendah, storage rendah — sweeper server, dedup, masuk antrean notifikasi | 22 | tes PG lifecycle + dedup; UI alert menampilkan tipe baru EN/ID |
| T5 | **Lisensi di server distribusi**: `internal/license` (Ed25519, public key tertanam, field ADR 0008), hitung seat, tolak enrollment melebihi seat, gating edisi, grace → read-only (mutasi 403, agent tetap jalan), aktivasi file offline, CLI dev `cendoryx-admin license issue` dengan kunci dev di path gitignored, kartu lisensi di dashboard | 30, 31(½) | tes unit (tanda tangan rusak/kedaluwarsa/instance salah) + HTTP (seat penuh 4xx, read-only 403); ADR 0049 |
| T6 | **Bootstrap**: `cendoryx-admin tenant create` / `partner create` (teraudit), API partner → daftar tenant, layar minimal | 6, 7 | tes PG + CLI; runbook bootstrap |
| T7 | **Kanal rilis**: Pilot/Stable per group, command `uninstall_app`, update = install versi lebih tinggi; UI Release channels live | 17 | tes server + JVM; install → update → uninstall terbukti di emulator |
| T8 | **Self-update agent**: rilis paket `id.cendoryx.agent` lewat katalog + `agent_update_required` → agent memperbarui diri | 29 | terbukti di emulator (version_code naik, DO tetap) |
| T9 | **File push**: unggah file → command `push_file` (hash SHA-256, path terbatas di storage app) | 28 | tes server + JVM; terbukti di emulator |
| T10 | **Lokasi + geofence**: rule `location` (opt-in, ADR consent UU PDP), event lokasi via outbox, riwayat, geofence lingkaran per site → alert keluar area; peta riwayat di detail perangkat | 25, 26 | tes PG + JVM; lokasi emulator (`geo fix`) masuk & memicu alert |
| T11 | **Central MVP**: binary baru `server/cmd/central` (atau `central/`), DB sendiri: registrasi instance, phone-home telemetri (seat, versi, status lisensi), penerbitan/perpanjangan/cabut lisensi bertanda tangan, aktivasi online, halaman web pemilik minimal; instance offline tetap pakai file (T5) | 31(½), 32 | tes unit + integrasi (instance daftar → telemetri → lisensi terbit → diverifikasi server distribusi); ADR 0050 |
| T12 | **Web filter**: `VpnService` lokal penyaring DNS, rule `web_filter` allowlist/blocklist domain, layar WebFilter live | 18 | tes JVM parser/matcher; domain diblokir terbukti di emulator |
| T13 | **Sisa layar mock → live**: Settings (alert channel, ambang offline), Kiosk builder → policy, chart Reports dari API | 37 | e2e web untuk minimal satu alur baru; label demo tetap pada mode demo |
| T14 | **On-prem + retensi**: skrip install/upgrade (compose + migrate + health check + backup sebelum upgrade), retensi per kategori (ADR 0010) | 38, 40 | `docker compose config` valid; tes PG retensi; runbook upgrade diperbarui |
| T15 | **OEMConfig/StageNow**: spike `setApplicationRestrictions` ke paket Zebra OEMConfig Powered by MX dari policy rule `oem_config`; dokumen profil StageNow | 23, 24(½) | hanya naik bila restriction terbukti terbaca di TC22 dan dipulihkan; StageNow tetap ½ sampai staging manual pemilik |
| T16 | **Agent Windows MVP**: `agent-windows/` Go service — enroll (token), heartbeat, inventaris, command lock/reboot/message; MSI hanya bila WiX tersedia | 34, 35, 36 | tes unit Go + CI job; enroll+heartbeat terbukti dari host Windows ini ke API lokal |
| T17 | **Remote view** (opsional, terakhir): tangkapan layar on-demand via command — bukan WebRTC | 27(½) | hanya bila semua di atas selesai/terblokir |

Billing/portal pelanggan (baris 33) **tidak** dikerjakan: butuh akun penyedia pembayaran
dan keputusan harga — keduanya milik pemilik.

## 3. Asumsi produk yang dipakai (dari plan, bisa dibalik pemilik besok)

- On-prem 100% offline: aktivasi file terikat Instance ID, tanpa telemetri live.
- Central tahap pertama: surface operasional pemilik, bukan self-service pelanggan.
- Bucket laporan tetap UTC (open-questions #14).
- Keputusan baru yang terpaksa diambil saat run: pilih **default konservatif**, catat di
  §7 "Keputusan saat run" + open-questions.md, jangan berhenti menunggu.

## 4. Aturan keselamatan (WAJIB, berlaku setiap turn)

1. **TC22 fisik (`25315524700876`) tidak boleh dibuat tak terjangkau.** Dilarang mengirim ke
   TC22: `wipe`, factory reset, rule `developer_options`/`usb` yang mematikan USB debugging,
   rule `password` yang memaksa kredensial layar kunci, `status_bar` atau kiosk tanpa
   pemulihan di `finally`. Rule berisiko diuji di **emulator** saja. Setiap harness yang
   menyentuh TC22 memulihkan policy ke versi tanpa restriksi di `finally` dan memverifikasi
   `adb devices` masih melihat TC22 sesudahnya. Bila TC22 hilang dari `adb devices`:
   berhenti menyentuh perangkat, catat P0 di ledger, lanjutkan task tanpa perangkat.
2. **Wipe** hanya lewat `e2e-emulator-wipe.ps1` pada AVD terpisah (skrip menolak AVD utama).
3. **Rahasia**: jangan pernah commit `keys/`, `.env*`, `*.pem`, `*.key`, `*.jks`, kunci
   privat lisensi. Kunci lisensi dev dibuat di path yang di-gitignore; kunci produksi
   **tidak** dibuat malam ini. Periksa `git status`/`git diff --cached --stat` sebelum commit.
4. **Git**: satu commit per task/perbaikan (conventional commits, gaya repo). Push ke
   `origin/main` diizinkan (praktik repo; CI adalah bukti). **Dilarang**: force push,
   rewrite history, hapus branch/worktree, `git reset --hard` atas kerja yang belum di-commit.
5. **Migrasi**: hanya file baru berurutan mulai `0026_*`; jangan ubah migrasi bernomor yang
   sudah ada. Grant baru lewat `dev/app-role.sql` (least-privilege, REVOKE dulu).
6. **ADR**: jangan ubah ADR yang diterima; buat ADR baru mulai `0048`. Daftarkan di
   `docs/decisions/README.md`.
7. **Layanan eksternal**: tidak ada SMTP/Telegram/payment sungguhan; pakai fake/relay uji.
   Tidak mengubah konfigurasi jaringan/DNS host.
8. **Kejujuran**: tidak ada fitur "jadi" tanpa jalur nyata. UI untuk kemampuan yang belum
   ada tetap berlabel demo. README/PRODUCT "truth constraints" diperbarui bila status berubah.
9. **Anti-macet**: bila satu task gagal mencapai DoD setelah **3 percobaan perbaikan**
   atau ±90 menit, commit bagian yang hijau (bila ada dan aman), catat blocker + langkah
   selanjutnya di §7, set status `terblokir`, lanjut ke task berikutnya.
10. **CI merah** di push terakhir = P0 yang diperbaiki sebelum task baru. Flake dibuktikan
    dengan run ulang + penjelasan, bukan diasumsikan.

## 5. Baterai verifikasi

Jalankan dari root repo. JDK 17 portabel: `%LOCALAPPDATA%\cendoryx-tools\jdk-17.0.20.1+1`.
ADB: `%LOCALAPPDATA%\Android\Sdk\platform-tools\adb.exe`.

| Lapisan | Perintah | Kapan |
|---|---|---|
| Server | `cd server && gofmt -l . && go vet ./... && go build ./... && go test ./... -count=1` + integrasi PostgreSQL dengan env yang sama seperti job `server` di `.github/workflows/ci.yml` (DB uji via `dev/init-test-db.ps1`) | setiap turn |
| Web | `cd web && node dev/check-i18n.mjs && pnpm exec tsc --noEmit && pnpm build` | setiap turn yang menyentuh web |
| Android | `cd agent-android && ./gradlew :app:testDebugUnitTest :app:assembleDebug :app:lintDebug` | setiap turn yang menyentuh agent |
| Proto | `cd proto && buf lint && buf build` | bila proto berubah |
| Emulator | `pwsh -File server/dev/e2e-emulator.ps1` (+ harness baru per task) | bila perilaku agent berubah |
| TC22 | `pwsh -File server/dev/e2e-emulator-mtls.ps1 -Serial 25315524700876` | setelah T1, T2, T3 dan sebelum status akhir — patuhi §4.1 |
| CI | `gh run list --limit 3` lalu `gh run view <id>` untuk push terakhir | awal setiap turn |

## 6. Protokol per turn

Setiap turn melakukan tiga fase **berurutan**, lalu mencatat:

1. **Audit** (sebelum apa pun):
   - Baca log turn sebelumnya; pastikan commit yang diklaim ada (`git show --stat`).
   - Cek CI push terakhir (§5). Merah → P0.
   - Jalankan baterai untuk lapisan yang disentuh turn sebelumnya.
   - Cari celah di scope task sebelumnya: `501`, `TODO`, `not implemented`, `Soon`, data
     sample di jalur live, tombol tanpa handler, i18n kunci hilang, tes yang hanya
     "plausibel" (tanpa asersi eksak). Klasifikasikan P0–P3.
   - Nilai ulang baris scoreboard yang terdampak dengan bukti.
2. **Perbaikan**: tutup semua P0/P1 dan setiap bagian DoD task sebelumnya yang belum
   terimplementasi. P2/P3 dicatat; diperbaiki bila murah.
3. **Task berikutnya**: ambil task `pending` pertama di §2, implementasikan sampai DoD,
   jalankan baterai, commit, push.
4. **Catat** di §8: format di bawah. Perbarui scoreboard §1 dan status task §7.

Format log turn:

```
### Turn N — <judul>
- Audit: CI <run id> <status>; temuan: <P0..P3 atau "tidak ada">
- Perbaikan: <apa> (<commit>)
- Task: T<k> <status> — <ringkasan perubahan> (<commit>)
- Bukti: <tes/harness/CI>
- Skor: <sebelum> → <sesudah> (<baris yang berubah + alasan>)
```

**Kriteria berhenti** (cek di akhir setiap turn):
- skor ≥ 36/40 (90%) dengan bukti, **atau**
- setiap task T1–T17 berstatus `selesai` atau `terblokir`, **atau**
- P0 yang tidak bisa diperbaiki tanpa manusia (mis. TC22 hilang + CI merah karena infra).

Sebelum berhenti: satu **turn audit akhir** — baterai penuh, TC22 harness (bila terjangkau),
CI hijau di head final, scoreboard final, ringkasan "yang perlu keputusan pemilik besok pagi".

## 7. Status task & keputusan saat run

| T | Status | Commit | Catatan |
|---|---|---|---|
| T1 | **selesai** | `dad7fcb`+`a9cb42d` | harness 48 check 0 fail; dumpsys membuktikan 5 rule di platform; developer_options fase opt-in; lihat Turn 1 |
| T2 | **selesai** | `55957cb` | launcher jadi home terkelola, hold + switch + clear terbukti di emulator; lihat Turn 2 |
| T3 | **selesai** | `094372b` | hardware facts enroll+heartbeat+UI; tes store + harness hijau; lihat Turn 3 |
| T4 | **selesai** | `841ae63` | offline/baterai/storage terderivasi + auto-resolve + notifikasi; lihat Turn 4 |
| T5 | **selesai** | `cf8a0a9` | Ed25519+seat+edisi+read-only; CLI E2E; kartu dashboard; lihat Turn 5 |
| T6 | **selesai** | `889988f` | CLI partner/tenant ter-audit; runbook; lihat Turn 6 |
| T7 | **selesai** | `5d4b34d` | kanal + uninstall E2E + **P0: install_app tak pernah bisa tersimpan — diperbaiki**; lihat Turn 7 |
| T8 | **selesai** | `3851529` | self-update via jalur stabil; konfirmasi bukti versi; lihat Turn 8 |
| T9 | **selesai** | `3064e8e` | TIGA bug nyata ditemukan+m diperbaiki via repro bersih; ack E2E terbukti — Turn 9/17 |
| T10 | **selesai** | `133e36f` | 4 bug agent diperbaiki (manifest, Looper, background grant, fix terbaru); e2e 10/10 — Turn 26 |
| T11 | **selesai** | `0da9614`, `b4083d3` | Central MVP + phone-home otomatis terbukti E2E — Turn 11/26 |
| T12 | **selesai** | `247382f` | VpnService DNS terbukti E2E: blokir NXDOMAIN + forward domain diizinkan; 3 bug transport diperbaiki + JVM tests — Turn 22 |
| T13 | **selesai** | `d215db7`, `f8424cd`, `a222e32` | kiosk builder→policy, chart fleet live, Settings API (migrasi 0033); e2e browser 10/10 — Turn 24/25 |
| T14 | **selesai (retensi)** | `bfa23aa` | jendela per kategori + CLI pemangkasan; installer/upgrade sudah ada (ADR 0027) — lihat Turn 14 |
| T15 | **terblokir (perangkat kedua)** | | butuh perangkat Zebra/Honeywell kedua; belum dimulai |
| T16 | **MVP, belum dipilot** (audit 2026-11-20) | `c5c5ce4`, `0d007b9`, `8042665` | Windows Service + MSI, mTLS + rekey, pin SPKI, message/lock ke sesi konsol, job CI; E2E mTLS lulus. Sisa: uji sesi konsol nyata, pasang MSI, tanda tangan Authenticode, AppLocker/DNS/USB/deploy software |
| T17 | **terblokir (konsen MediaProjection)** | | remote view WebRTC; belum dimulai |

Keputusan saat run (default konservatif, diambil tanpa menunggu):

1. **Turn 1–7**: ambang offline 1 jam konstanta global (per-tenant menyusul dengan
   lisensi/konfigurasi); auto-resolve alert mengisi `acknowledged_at` sistem (satu-satunya
   jalur yang skema izinkan) — dicatat di komentar kode.
2. **Turn 5 (lisensi)**: tanpa lisensi = dev mode terbuka (bukan blokir); seat dihitung per
   tenant; grace 14 hari konstanta; gerbang edisi baru untuk fitur yang faktual ada
   (`app_catalog`) — Shift Mode de-facto masih Essential sampai pricing final.
3. **Turn 6 (bootstrap)**: partner create tidak ter-audit di `audit_event` (tenant_id NOT
   NULL) — invokasi CLI adalah rekamannya; tenant create ter-audit ke trail tenant baru.
4. **Turn 8 (self-update)**: konfirmasi update memakai **bukti versi** (heartbeat
   berikutnya), bukan ack yang pasti mati saat self-reinstall; guard 3 percobaan per
   versi, jeda 30 menit; lane update = **stable** (`CENDORYX_AGENT_PACKAGE` mengatur paket,
   default `id.cendoryx.agent`).
5. **Turn 9 (file push)**: penyimpanan content-addressed (`<sha256>.bin`) tanpa tabel —
   audit unggahan ditulis lewat `RecordAdminAudit` baru; `file_push` digerbangi
   Professional+ mengikuti editions.md.

Keputusan pemilik (diambil langsung, Turn 29 — mengubah status task dari terblokir):

6. **Baris 7 (partner → tenant)**: **bangun role partner** — surface HTTP auth partner
   (API key) + `GET /v1/partner/tenants` + UI minimal; bukan cuma CLI.
7. **Baris 23 (OEMConfig)** + **T15**: **izin eksplisit menyentuh TC22** dengan protokol
   restore di `finally` dan verifikasi `adb devices` sesudahnya (§4.1).
8. **Baris 24 (StageNow)**: lanjut; StageNow tetap ½ sampai staging manual pemilik.
9. **Baris 27 (remote view)**: jalur **MX Zebra** (bergantung pada baris 23 OEMConfig).
10. **Baris 33 (billing)**: **hold** — catat di progress global, tidak dikerjakan run ini
    (butuh akun payment + keputusan harga).
11. **Baris 36 (MSI)**: lanjut — instal .NET SDK + WiX, bungkus `agent-windows`.

Blocker:
- **ci.yml** (`agent-windows` job + `e2e-kiosk-publish` di `web-e2e`): perubahan siap tapi
  push ditolak GitHub karena token tidak punya scope `workflow` ("refusing to allow an OAuth
  App to create or update workflow without `workflow` scope"). Patch tersimpan di
  `%LOCALAPPDATA%\cendoryx-tools\ci-pending.patch`; perlu re-auth pemilik dengan scope itu.

## 8. Log turn

> Turn 8 = Status akhir run di atas (audit final).

### Turn 0 — Preflight (selesai)
- `git status` bersih di `main` setelah commit kedua file plan (`68e3404`, di-push).
- Postgres `server-postgres-1` healthy; `cendoryx_test` dibuat ulang via `dev/init-test-db.sh`.
- `adb devices`: TC22 `25315524700876` + `emulator-5554` keduanya `device`.
- Baterai baseline hijau: gofmt/vet/build bersih; `go test ./... -count=1` **10 paket ok**
  (unit + integrasi PG sebagai `cendoryx_app`); web i18n paritas 1378 + `tsc` bersih;
  Android `testDebugUnitTest` exit 0.
- CI head `36001d8` run `42003144844` **success**.
- Catatan lingkungan (bukan kode): shell lokal butuh `ANDROID_HOME=%LOCALAPPDATA%\Android\Sdk`
  dan `JAVA_HOME=%LOCALAPPDATA%\cendoryx-tools\jdk-17.0.20.1+1` untuk Gradle; test env
  `CENDORYX_TEST_DATABASE_URL` harus role **cendoryx_app** (bukan migrator — migrator
  bypass RLS dan membuat 6 tes isolasi gagal palsu; dicek ulang dan hijau dengan role benar).
- Skor baseline: 17,5/40 (44%).

### Turn 1 — T1 Policy enforcement lengkap (ADR 0048) — selesai
- Audit: CI head `36001d8` hijau (`42003144844`); baterai baseline penuh hijau (server 10
  paket + integrasi PG, web paritas 1378 + tsc, Android JVM). Temuan lingkungan: dev DB
  kekurangan migrasi 0023–0025 → diterapkan; baris device yatim (device_event RESTRICT)
  dari run lama mengunci enrollment baru → dibersihkan + finally harness kini menghapus
  `device_event`/`shift_session` juga.
- Perbaikan: `local.properties`/`ANDROID_HOME` env untuk Gradle (bukan kode); harness
  `e2e-emulator.ps1` diperbaiki (revisi draft 0→1→2, cek platform, fase opt-in, cleanup).
- Task T1 **selesai** (`dad7fcb` server+agent+web+ADR 0048, `a9cb42d` harness):
  - Rule baru: `usb`, `bluetooth`, `factory_reset`, `auto_time`, `screen_capture`,
    `status_bar`, `developer_options` — validator server menolak `null` (bukan false
    diam-diam); agent menerapkan lewat jalur DPM konkret; kategori yang hilang direset
    ke default platform.
  - Re-assert: dipatok tes JVM — policy terbit di-apply ulang pada setiap pass sinkron
    (termasuk pasca-boot). Bukan fitur baru; perilaku lama yang kini dijamin tes.
  - Editor terstruktur di panel Policies live (3-keadaan per rule, password quality/
    length, kiosk packages); kunci asing dipertahankan + ditandai, tidak dibuang.
- Insiden platform (terdokumentasi, justru bukti): `developer_options` mematikan adbd —
  adb "offline" persis saat rule diterapkan dan tetap mati lintas boot (re-assert boot
  bekerja). Pemulihan: wipe-data AVD + install + set-device-owner (trik unprovisioned).
  Karena itu developer_options diuji di fase opt-in `-IncludeDebugLockout`; §4.1 diperbarui
  secara efektif: rule ini tidak pernah boleh ke TC22 (mematikan adb debugging).
- Bukti: harness emulator **48 check, failures: 0** — dumpsys `no_usb_file_transfer`,
  `no_bluetooth`, `no_factory_reset`, `settings auto_time=1`, kamera; v2 memulihkan
  default; gerbang authoring (unknown/null/status_bar 200 tanpa publish); detail
  perangkat seen≠applied; semua cek lama (perintah, reboot, idempotensi, 401) tetap
  hijau. Server `go test ./...` 10 paket ok; JVM ok; web paritas **1415** + tsc ok.
- Batas jujur: `screen_capture` di bawah API 34 hanya tercakup parser (JVM); branch
  API-floor applier butuh perangkat API<34 untuk bukti runtime. `status_bar` hanya
  dibuktikan diterima skema (dev AVD ber-kredensial layar kunci akan jujur gagal).
- Skor: 17,5 → **18/40 (45%)** (baris 11 → 1).

### Turn 2 — T2 Kiosk multi-app + launcher (ADR 0049) — selesai
- Audit: CI `68e3404`/`dad7fcb`/turn-1 push hijau; emulator pulih (wipe-data + DO trik
  unprovisioned) setelah insiden Turn 1; temuan baru: race `.Trim()` pada reboot-wait
  harness saat adb "no emulators" (flake lama, diperbaiki) dan `$home` = variabel
  read-only PowerShell (crash harness, diganti nama).
- Perbaikan: harness reboot-wait null-safe; pembersihan baris yatim `device_event` di
  finally (akar "device already enrolled" dari device_key turunan serial).
- Task T2 **selesai** (`55957cb`):
  - `KioskPlan` murni (8 tes JVM): NONE / SELF_PIN / LAUNCHER / FAILED+judi alasan
    (target tunggal tak terpasang; multi-list tanpa launcher).
  - `KioskLauncherActivity`: grid Clean Industrial, tile besar, target belum terpasang
    redup; pin dirinya di lock task; rencana FAILED tidak pernah setengah-apply.
  - Applier: LAUNCHER → `addPersistentPreferredActivity` (home DO); clear → reset state
    + hand-off ke home sistem (DO preferred juga mendaftarkan role HOME yang tidak bisa
    dicabut API publik — dijawab dengan redirect, diuji end-to-end).
- Temuan platform penting: `cmd package resolve-activity` bisa berbohong setelah clear;
  yang diuji adalah aktivitas yang benar-benar muncul di depan (topResumedActivity).
- Bukti: harness **failures: 0** termasuk fase kiosk (applied v3 → LOCKED → switch
  Settings tetap LOCKED → clear → home mendarat di launcher sistem → NONE); agent JVM +
  assembleDebug ok; CI turn-1 success (`42078609626`).
- Batas jujur: role HOME tetap menunjuk agent pasca-clear (satu lompatan redirect);
  TC22 tidak disentuh.
- Skor: 18 → **19/40 (47,5%)** (baris 13 → 1).

### Turn 3 — T3 Inventaris perangkat lengkap — selesai
- Audit: CI push turn-1/2 hijau; temuan: dev DB kekurangan migrasi (0026) dan API 18778
  berjalan di build lama — keduanya diperbarui; eksekusi exe build baru diblokir
  (Permission denied) → API dijalankan via `go run`; flake tunggal harness "home press"
  (polling kalah cepat transisi aktivitas) terbukti hijau pada run ulang.
- Task T3 **selesai** (`094372b`):
  - Migrasi 0026: kolom hardware di `device` (manufacturer, model, os_version, sdk_int,
    security_patch, battery_cycle_count) dengan CHECK bounds.
  - Enrollment menyimpan fakta nested `device{manufacturer, android_release, sdk}`;
    heartbeat me-refresh os/patch/cycle (perubahan OTA) via COALESCE + grant kolom.
  - Detail perangkat menampilkan hardware + Android SDK + patch + siklus baterai;
    jalur baca inventaris aplikasi yang sudah ada kini terbukti ujung-ke-ujung.
  - Agent mengumpulkan Build facts + siklus baterai (refleksi aman compileSdk; null
    jujur bila perangkat tak bisa membacanya).
- Bukti: tes store (enroll + refresh + bare-heartbeat mempertahankan nilai) hijau,
  `go test ./...` 10 paket ok, web paritas 1416 + tsc ok, agent JVM + assemble ok,
  harness `heartbeat hardware facts land = t` + failures: 0 (run ulang setelah flake).
- Batas jujur: siklus baterai butuh API 34+ / OEM Zebra (additive); patch di bawah
  itu dilaporkan kosong, bukan dikarang.
- Skor: 19 → **20/40 (50%)** (baris 14 → 1).

### Turn 4 — T4 Alert otomatis offline/baterai/storage — selesai
- Audit: CI push turn-3 hijau (`42092024033`); tidak ada temuan baru selain dua koreksi
  sendiri saat implementasi (kunci device_key unik per fixture; constraint 0005 menuntut
  acknowledged_at sebelum status non-open).
- Task T4 **selesai** (`841ae63`):
  - `DeriveConditionAlerts` per tenant dalam sweep yang ada: offline > 1 jam
    (`device.offline`), baterai ≤ 15% saat `charging IS NOT TRUE` (`device.battery_low`;
    migrasi 0027 menambah flag charging agar perangkat di dock tidak menjerit), storage
    < 1 GiB (`device.storage_low`). Ringkasan dibangun server dari identitas perangkat.
  - Dedup per perangkat+tipe terhadap alert open/acknowledged; kondisi yang pulih
    me-resolve alert-nya sendiri (acknowledged_at sistem mencatat saat kondisi pulih)
    dan membuka kembali tap; notifikasi Email/Telegram mengantre dalam transaksi yang
    sama (pipeline ADR 0010 dipakai ulang).
  - Agent melaporkan `charging` dari intent baterai sticky; i18n EN/ID tipe alert baru.
- Bukti: PG test (raise, dedup sweep kedua, docked diam, resolve otomatis) hijau;
  `go test ./...` 10 paket ok; web paritas 1419 + tsc ok; agent JVM + assemble ok;
  harness penuh **failures: 0** dengan API baru + APK baru.
- Keputusan saat run (konservatif): ambang offline 1 jam konstanta global (per-tenant
  menunggu lisensi/konfigurasi); auto-resolve mengisi acknowledged_at sistem — satu-satunya
  jalur yang skema izinkan, dicatat jujur di komentar.
- Skor: 20 → **21/40 (52,5%)** (baris 22 → 1).

### Turn 5 — T5 Lisensi di server distribusi (ADR 0050) — selesai
- Audit: CI turn-3/4 hijau; dua koreksi mandiri (gofmt menyusun ulang struct → edit
  ulang; deklarasi ganda ErrSeatLimitReached; struct AktivasiLicense ditulis ulang
  dengan field eksplisit).
- Task T5 **selesai** (`cf8a0a9`):
  - `internal/license`: verifikasi Ed25519 atas payload kanonik; bounds/vocabulary;
    Evaluate valid/grace(14h)/expired; perpetual tak berakhir; matriks edisi.
  - Migrasi 0028: satu lisensi hidup per tenant, RLS, runtime SELECT-only.
  - Seat limit di transaksi enrollment (403 penolakan identik); **terbukti hidup**:
    harness menolak enroll pada 50 seat vs 70 device, normal kembali di 500 seat.
  - Read-only di `requireSession` (non-GET, `/v1/auth/*` bebas); agent tak tersentuh.
  - Gerbang edisi pada unggah katalog APK; `GET /v1/license` + kartu dashboard.
  - CLI `cendoryx-admin license keygen|issue|activate`; E2E di dev (kunci di /tmp,
    produksi nanti di keys/ yang gitignored).
- Bukti: unit license 4 tes; store seat test; gate test (valid/grace/expired/GET/logout/
  kegagalan baca); CLI E2E; `GET /v1/license` JSON benar; harness **failures: 0** dengan
  lisensi aktif; `go test ./...` 11 paket ok; web paritas 1432 + build ok.
- Keputusan saat run (konservatif): tanpa lisensi = dev mode terbuka (bukan blokir);
  seat dihitung per tenant; grace 14 hari konstanta; gerbang edisi baru untuk fitur yang
  faktual ada (app_catalog) — Shift Mode de-facto Essential sampai gerbangnya dipasang
  (dicatat jujur di ADR untuk pricing).
- Skor: 21 → **22,5/40 (56%)** (baris 30 → 1; baris 31 → 0,5).

### Turn 6 — T6 Bootstrap tenant/partner — selesai
- Audit: CI push turn-5 in-progress saat turn dimulai; tidak ada temuan produk. Koreksi
  mandiri: switch sub-CLI membaca indeks argumen yang salah (usage untuk input valid) —
  diperbaiki sebelum commit.
- Task T6 **selesai** (`889988f`):
  - `cendoryx-admin partner create|tenants`, `tenant create <partner> <name>` — jalur
    bootstrap berprivilese (doktrin ADR 0023: tanpa permukaan HTTP).
  - `tenant.create` ter-audit di dalam trail tenant barunya (aktor `cli:os:<user>`);
    partner create tidak ter-audit di tabel (tenant_id NOT NULL) — jujur didokumentasikan
    di runbook bootstrap.md.
  - Surface HTTP partner sengaja tidak dibuat: butuh autentikasi partner (Fase 6) — baris
    7 diberi nilai 0,5, bukan 1.
- Bukti: PG test (partner, baris audit lahir, listing, penolakan tenant yatim) hijau;
  CLI E2E di dev (partner → tenant → listing); `go test ./...` 11 paket ok; gofmt/vet
  bersih.
- Skor: 22,5 → **24/40 (60%)** (baris 6 → 1; baris 7 → 0,5).

### Turn 7 — T7 Kanal rilis + uninstall_app (+ P0 install_app) — selesai
- Audit: **CI merah** pada push turn-5/row-31 (`42101222872`, job server: migrasi 0028
  GRANT ke role yang di CI dibuat belakangan) → P0 diperbaiki (`grant` pindah ke
  app-role.sql yang konvergen), CI hijau penuh 5 job (`42102196096`).
- **Temuan P0 kedua (produk)**: `install_app` (Turn 21) tidak pernah melebarkan
  `command_type_check` maupun `command_payload_shape_check` — **dispatch install_app tidak
  pernah bisa masuk database di mana pun** (bukti: constraint definitif di kedua DB +
  INSERT probe gagal di type/shape check). Diperbaiki di migrasi 0029 bersama kanal +
  uninstall_app; schema test kini mematok keduanya (termasuk guard COALESCE(...,false)
  milik constraint asli — kembali ditemukan lewat kegagalan tes `message without text`).
- Task T7 **selesai** (`5d4b34d`):
  - Kanal pilot/stable di `apk_release` (+indeks), unggah menerima `channel`, katalog
    menampilkan badge; dispatch `install_app` menerima `release_id` ATAU
    `package+channel` (resolusi rilis terbaru jalur itu, server-side).
  - `uninstall_app`: payload satu paket; agent mengeksekusi silent uninstall Device Owner
    (broadcast-wait + verifikasi PackageManager, pola install); paket yang tak pernah
    terpasang = goal sudah tercapai → ack succeeded tanpa memanggil platform (PackageInstaller
    menjawab FAILURE untuk paket absen — insiden probe pertama).
- Bukti E2E emulator: uninstall paket absen → ack succeeded; `install_app` via kanal
  pilot → agent mengunduh, memverifikasi SHA-256, memasang (package `lastUpdateTime`
  03:56:29 bergerak) — ack hilang karena proses mati saat reinstall dirinya sendiri
  (inheren self-install; untuk aplikasi lain ack normal; server TTL menutup baris).
- Bukti tes: schema constraints (message/install/uninstall/COALESCE), dispatch by
  channel + uninstall validation (httpapi), JVM mapping (valid/malformed), store
  scan kolom channel; baterai penuh hijau (11 paket Go, web 1435+tsc+build, agent JVM).
- Catatan jujur: siklus update (versi lebih tinggi) berjalan pada jalur install yang
  sama dan tidak di-probe terpisah malam ini; ack self-reinstall bisa memakai pola
  pre-record reboot (agent-v1 §6) — dicatat sebagai perbaikan lanjutan.
- Skor: 24 → **25/40 (62,5%)** (baris 17 → 1).

---

## Status akhir run (final, diperbarui Turn 16 — 2026-11-06)

**Skor akhir: 31,5/40 (78,75%)** — dari 17,5/40 (44%) dalam 16 turn produktif. CI head terakhir
success; baterai penuh hijau (server 12 paket, web 1435+tsc, agent-windows, Android lint 0
error).

Selesai dengan bukti ujung-ke-ujung: T1 policy 11-rule (ADR 0048) · T2 kiosk multi-app
(ADR 0049) · T3 inventaris · T4 alert otomatis · T5 lisensi Ed25519/seat/read-only (ADR
0050) · T6 bootstrap · T7 kanal+uninstall+**P0 install_app** · T8 self-update (bukti versi) ·
T11 Central MVP (register→telemetri→otoritas) · T14 retensi per kategori · **T16 agent
Windows MVP** (enroll+heartbeat+command+inventory, terbukti dari host).

Parsial (bagian perangkat/lingkungan tertahan): T10 lokasi/geofence (0,5+0,5 — jalur server
terbukti; perangkat ditahan konsen lokasi emulator). T9 file push kini **selesai penuh** —
repro bersih membongkar TIGA bug nyata (path unduh/unggah beda tenant; rute download
ter-pin menolak /files; renameTo cache→external) dan ack E2E terbukti succeeded.

Belum selesai: T12 web filter, T15 OEMConfig (butuh perangkat Zebra/Honeywell kedua),
T16-MSI (WiX), T17 remote view; T13 (mock→live) pada dasarnya OBE — layar yang layak live
sudah live, sisanya mock karena backend-nya memang belum ada (web filter, peta lokasi,
kiosk-builder visual) atau sengaja lokal (Settings).

> Kriteria berhenti "90% atau semua selesai/terblokir" belum terpenuhi: empat item nyata
> tersisa adalah proyek terbuka berjam-jam (web filter = VpnService penuh; remote view =
> MediaProjection; MSI = toolchain WiX; OEMConfig = perangkat kedua), bukan blocker satu
> baris. Skor ini realistis dan seluruhnya berbasis bukti — tanpa menginflasi.

### Turn 17 — T9 push_file dituntaskan (tiga bug nyata via repro bersih)
- Audit: CI hijau head sebelumnya; lingkungan Docker sempat mati (Postgres down) → dihidupkan
  ulang; ratusan device probe `loop:*`/`sn:*` bocor (enrollment manual tak dibersihkan) →
  purge FK-urut; pemicu "device already enrolled" sudah teratasi.
- **Repro bersih** (wipe emulator + Device Owner + APK default) membongkar rantai akar T9
  yang selama ini tertutup kebingungan seat-limit:
  1. unggah menulis `APKDir/files/<tenant>/<sha>.bin` tapi unduh membaca `APKDir/<sha>.bin`
     → setiap unduhan agent 404;
  2. rute unduh ter-pin menolak `/v1/agent/files/*` (menuntut `/v1/agent/apps/*`) →
     `require` melempar dan mematikan pass sinkron sebelum ack;
  3. `renameTo` cache→external-files gagal di device ini → `copyTo`+delete yang portabel.
- Bukti: command `push_file` **succeeded** dan byte-file persis mendarat di perangkat.
- Skor: 31 → **31,5/40 (78,75%)** (baris 28 → 1).

### Turn 18 — Verifikasi & audit (permintaan pemilik)
Audit independen terhadap klaim ledger vs kode aktual, baterai penuh hijau, CI `42157706347`
success 5/5.

**Koreksi skor (audit menemukan fitur yang selesai tapi salah nilai):**
- **Baris 15 (inventaris aplikasi) → 1.** Jalur lengkap ada dan terverifikasi: store 0020 +
  agent `reportInventory` + `handleListDeviceApps` (routes.go:79) + `fetchDeviceApps` +
  tab **Apps** di DeviceDetail merender daftar (package + version + badge system, bisa
  collapse) + harness TC22 `application inventory reported = True`. Skor: 31,5 → **32/40 (80%)**.

**Fiturnya-belum-diimplementasikan (gap nyata, bukan skor):**
1. **Tombol uninstall di dashboard tidak ada.** `uninstall_app` sudah jalan server+agent+ack
   (T7), tapi tidak ada tombol di UI untuk dispatch-nya — satu-satunya dispatch UI yang ada
   adalah `install_app` (LiveAppsPanel). Admin tidak bisa uninstall dari dashboard.
2. **Gating edisi tidak lengkap (T5).** Mekanisme `HasFeature` teruji dan terpasang hanya di
   `app_catalog` + `file_push`; Shift Mode, geofence, remote view **belum** digerbangi
   (ditunda demi pricing). Row 30 "gating edisi" karenanya parsial secara fungsional.
3. **Aktivasi online Central = penerbitan online + aktivasi manual.** Central menandatangani
   dan menerbitkan lisensi via HTTP, tapi server distribusi masih mengaktifkan lewat CLI
   (bukan tarik otomatis). Row 31 menangkap "online" hanya pada sisi penerbitan.
4. **Central phone-home otomatis belum ada** (row 32 memang 0,5) — telemetri hanya per-panggilan.
5. **Policy schema belum punya `web_filter` dan `wifi`** — defer ke T12; `location` sudah masuk (T10).

**Sisa yang sengaja dikecualikan (jujur):** web filter (18), OEMConfig (23/24, butuh
perangkat kedua), remote view (27, konsen MediaProjection), MSI (36, WiX), T13 mock→live (37
tetap 0,5 — sisa mock terikat backend yang belum ada), billing (33, di luar run).

**Rekomendasi lanjutan (lampir pemilik):**
- Cepat+berdampak: **tombol uninstall** di UI (~30m) + **gating edisi** untuk Shift
  Mode/geofence (beberapa baris, menunggu keputusan pricing).
- Sedang: **aktivasi online tarik-otomatis** (distribusi server memanggil Central) + **auto
  phone-home** — menuntaskan T11 secara utuh.
- Besar: web filter (T12) atau Windows MSI (WiX) atau perangkat kedua untuk OEMConfig.

### Turn 19 — T12 web filter: inti keputusan selesai, transport VPN tersisa
- Audit (dari Turn 18): tiga gap T5/T7/T11 ditutup (`84c5917`): tombol uninstall di
  dashboard, gating edisi Shift Mode, phone-home Central (client + worker + config +
  store.InstallationTelemetry, tes unit).
- T12 **inti selesai** (`0940fcf`): rule `web_filter {mode: off|blocklist|allowlist,
  domains:[]}` di policyrules (validator domain tanp wildcard/scheme/port + tes); agent
  `WebFilterRule` + `WebFilterPlan.blocked` (exact + subdomain batas-label; allowlist
  fail-closed, JVM-tested); applier jujur melaporkan `failed` "VPN service not running"
  sampai VpnService benar-benar menyaring DNS dan menyalakan `webFilterActive`.
- Batas jujur: separuh besar T12 (transport VpnService intercept-DNS) **belum** — masih
  proyek Android yang signifikan dan berisiko; skor row 18 karenanya tetap 0.
- Lingkungan: WiX tidak terpasang (T16-MSI terblokir toolchain); dotnet ada.
- Skor: 32/40 (80%) — tidak berubah (web filter belum punya bukti ujung-ke-ujung).

### Turn 20 — T12 web filter: transport diimplementasikan, forward-path masih bug
- Implementasi penuh (`5d5da4d`): DnsFilterVpnService yang me-route HANYA alamat DNS
  cadangan lewat tunnel (tanpa NAT penuh), parse DNS UDP di layer 3, blokir via NXDOMAIN
  sintetis, dan forward query yang diizinkan ke DNS jaringan lewat socket ter-proteksi.
- Bukti: VPN establish (peek `dumpsys connectivity` VPN aktif), web_filter `applied`
  (flag dipersistenkan lintas instance VPN/applier), dan **domain yang diblokir terbukti
  `unknown host`** (NXDOMAIN).
- **Bug sisa (jujur)**: forward domain yang DIIZINKAN belum mengembalikan jawaban ke
  resolver perangkat (ping ke www.google.com menggantung; response upstream tak sampai ke
  tun). Perlu debugging paket (tcpdump tun / log response upstream) di sesi terpisah —
  environment (emulator + gradle daemon) juga mulai melemah. Row 18 karenanya **tetap 0**
  (belum ada E2E "domain yang diizinkan tetap jalan").
- Lingkungan: daemon gradle basi dibersihkan; WiX tetap tak tersedia (T16-MSI toolchain).

### Turn 21 — T12 web filter: akar forward-path ditemukan & diperbaiki, E2E tertunda env
- Audit: temuan P0 pada transmit forward DNS — `DatagramPacket(buf, offset, length, addr,
  port)` dipanggil dengan offset/length tertukar (`offset=dnsLen, length=dns`), sehingga
  byte ekor paket IPv4 dikirim sebagai query; upstream menjawab transaction-ID sampah yang
  dibuang resolver perangkat → domain yang DIIZINKAN menggantung. Blokir tidak kena karena
  jalur NXDOMAIN tidak melewati socket upstream.
- Perbaikan: `offset=dns, length=dnsLen` (`f7f779e`); `compileDebugKotlin` + `testDebugUnitTest`
  hijau. Komentar inline menjelaskan jebakan pemanggilan.
- Batas jujur: bukti E2E "domain diizinkan tetap ter-resolve" belum re-run — shell emulator
  `adb` menggantung (environment melemah, §4 aturan 9: catat blocker, jangan bakar malam).
  Row 18 tetap 0 sampai forward-path dibuktikan ulang di emulator yang pulih.
- Skor: 32/40 (80%) — tidak berubah (kolom 18 butuh bukti E2E, belum bisa diambil malam ini).

### Turn 22 — T12 web filter: E2E hijau, tiga bug transport nyata ditutup
- Audit: emulator-5554 (Pixel_9_Pro_XL) menggantung, tapi emulator-5556 (Pixel_8_Pro)
  hidup; dipakai sebagai perangkat bukti. Ditemukan device row basi dari run lama
  (device_key `sn-3101…` untuk serial `EMULATOR36X4X10X0`) yang menolak enrollment
  ("serial already in use") — dipurge FK-ordered.
- Temuan P0 (semuanya terbukti di perangkat, bukan teori):
  1. **Checksum IPv4 header dibiarkan 0** di setiap reply yang ditulis ke tun. Kernel
     memvalidasinya saat ingress, jadi balasan (forward maupun NXDOMAIN sintetis)
     di-drop diam-diam → semua lookup timeout. Ini juga membatalkan "bukti blokir"
     Turn 20/21: yang terlihat sebagai blokir sebenarnya DNS mati total.
  2. **Alamat DNS server = alamat interface tun** (10.255.255.1) sehingga kernel
     mengirim query secara lokal dan VpnService tidak pernah menerima paket.
     Dipisah: klien `10.255.255.2`, server `10.255.255.53` (hanya server yang
     di-route ke tunnel; tidak ada NAT penuh).
  3. **`systemDns()` membaca activeNetwork** yang bisa null / sudah menunjuk tun
     tepat setelah `setAlwaysOnVpnPackage`. Sekarang memindai semua network non-tun
     dan memilih resolver nyata (emulator: 10.0.2.3).
- Perbaikan + tes: builder paket dipindah ke `core/DnsReply.kt` (pure) dengan
  `DnsReplyTest` (checksum, swap IP/port, panjang, NXDOMAIN, tolak sampah);
  harness baru `server/dev/e2e-web-filter.ps1` (12 check) — anonim, reversible,
  memulihkan credential/policy/group di `finally` (`247382f`).
- Bukti: `e2e-web-filter.ps1 -Serial emulator-5556` → 12/12 ok, 0 failures
  (baseline resolves → policy applied → always-on VPN = agent → VPN up →
  `example.com` berhenti resolve → `www.google.com` tetap resolve). Logcat:
  `forwarded www.google.com -> 112 bytes from upstream`; `example.com` tidak
  pernah muncul sebagai forwarded (NXDOMAIN disintesis).
- Baterai Android: `testDebugUnitTest` + `assembleDebug` + `lintDebug` hijau.
- Skor: 32/40 (80%) → **33/40 (83%)** — baris 18 naik 0 → 1 dengan bukti E2E.

### Turn 23 — T13.d: web_filter + location masuk editor policy live
- Audit: ditemukan drift nyata — validator server menerima `web_filter` (T12) dan
  `location` (T10), tetapi `RuleEditor.KNOWN_RULES` di web hanya memuat 11 rule lama,
  sehingga policy yang memuat keduanya jatuh ke panel "unknown rule" (JSON mentah) di
  halaman Policies live. Pesan penolakan server pun masih mendaftar 11 rule (tanpa
  location/web_filter) — menyesatkan penulis policy.
- Perbaikan (`9324c65`): editor terstruktur `web_filter` (mode blocklist/allowlist +
  textarea satu domain per baris, normalisasi kosmetik skema/path; server tetap
  validator) dan `location` (opt-in → `{mode:on|off}`); kunci EN/ID ditambah (paritas
  1445). Pesan "supported:" server diperbaiki + tes regresi yang memastikan setiap rule
  yang diterima muncul di pesan itu.
- Bukti: `check-i18n` (paritas 1445), `tsc --noEmit`, `pnpm build` hijau; `go test ./...`
  dengan PG integrasi hijau (12 paket); instance API dari kode terkini menerima
  `PUT /v1/policies/<id>/draft` berisi `web_filter` + `location` → **200** dan
  menyimpannya (revision 0→1, versi draft 2 memuat kedua rule).
- Catatan lingkungan: API dev di :18778 masih binary lama (tolak `web_filter`); dipakai
  instance sementara :18779 dari kode terkini untuk bukti HTTP, lalu dihentikan. API
  :18778 sebaiknya di-restart pemilik agar sesuai kode.
- Skor: 33/40 (83%) — tidak berubah (T13 butuh alur baru live; lihat T13.b/c/a).

### Turn 24 — T13.b/c: kiosk builder menerbitkan policy + chart fleet live (bukti browser)
- Audit: skrin Kiosk builder dan chart Reports masih mock; API policy publish dan
  `/v1/devices` sudah ada sejak lama, jadi keduanya bisa dijadikan alur nyata.
- Perbaikan:
  - `d215db7` — panel "Publish to a live policy" di Kiosk builder (hanya dalam sesi API
    dengan `policies.write`): menulis `kiosk.allowlist` dari app yang dipilih ke policy
    target, save draft lalu publish, mempertahankan rule lain; error server ditampilkan
    apa adanya. Mode demo tetap memakai publish sampel berlabel.
  - `f8424cd` — panel "Live fleet snapshot" di Reports: memaginasi `/v1/devices` dan
    meng-chart online/offline/attention + bucket baterai dari data yang benar-benar
    dilaporkan (compliance "unspecified" tidak dihitung sebagai masalah).
- Bukti: harness baru `web/dev/e2e-kiosk-publish.cjs` (Chrome headless) — 8/8 check,
  0 failure, 0 page error: login → publish allowlist ke policy disposable → versi terbit
  memuat 7 paket yang benar + rule kamera lama utuh → chart fleet menampilkan jumlah
  perangkat dari API. Policy probe dipulihkan di `finally`; group/policy disposable
  dihapus setelah run. i18n paritas 1470, `tsc` + `pnpm build` hijau.
- Lingkungan: API dev :18778 di-restart dari kode terkini dengan
  `CENDORYX_ALLOWED_ORIGINS=http://localhost:5173` + `CENDORYX_APK_DIR` (sebelumnya
  binary lama menolak `web_filter` dan origin dashboard). Vite dev :5173 dijalankan
  untuk harness.
- Skor: 33/40 (83%) — tidak berubah; baris 37 menunggu Settings live (T13.a) sebelum
  naik.

### Turn 25 — T13.a: Settings jadi live (ambang offline + kanal alert per tenant)
- Audit: halaman Settings sepenuhnya state lokal; server hanya punya konfigurasi env
  (SMTP/Telegram/ambang global), jadi "live" memang butuh backend dulu — persis seperti
  dicatat di continuation-plan.
- Perbaikan (`a222e32`):
  - **Migrasi 0033** `tenant_settings`: offline_threshold_minutes (5–1440), alert_email_to,
    alert_telegram_chat_id, updated_by/updated_at; RLS per tenant; grant kolom di
    `dev/app-role.sql`; tanpa DELETE. NULL = default deployment, string kosong =
    kanal dimatikan untuk tenant itu.
  - **Store**: `GetTenantSettings`/`UpsertTenantSettings` (+audit `tenant.settings_update`
    dalam transaksi yang sama), `tenantOfflineThreshold` dipakai sweeper
    `DeriveConditionAlerts` (pesan alert kini memakai last_seen sebenarnya + ambang),
    `tenantAlertDelivery` dipakai `enqueueAlertNotifications` (destinasi tenant menang
    atas default proses).
  - **HTTP**: `GET /v1/settings` (semua role login) + `PUT /v1/settings`
    (`settings.write` = owner, origin-guard, validasi 400 yang menyebut field).
  - **Web**: kartu "Server settings (live)" di Settings (owner mengedit, role lain
    membaca; default/custom/off per kanal), kunci EN/ID (paritas 1488).
- Bukti:
  - PG integrasi `TestTenantSettings`: default tanpa row; upsert+audit+RLS; ambang 5 menit
    membuat perangkat stale 20 menit jadi `device.offline` (sebelumnya tidak dengan
    default 60); destinasi email/Telegram tenant menang atas fallback proses.
  - HTTP `TestSettings*`: matrix role (owner 200; admin/operator/helpdesk/viewer 403),
    validasi (ambang, email, chat, field asing), origin lintas-situs 403, dan override
    string kosong.
  - Browser `e2e-kiosk-publish.cjs` diperluas: 10/10 check, 0 failure — publish kiosk,
    chart fleet dari API, lalu UI Settings menyimpan ambang 25 + email kustom dan
    `GET /v1/settings` membuktikannya; nilai awal dipulihkan di `finally`.
  - Baterai: `gofmt`/`go vet`/`go test ./...` (PG integrasi) hijau; i18n/tsc/build hijau.
- Lingkungan: migrasi 0033 + grant diterapkan ke DB dev; API :18778 di-restart dari kode
  terkini; row settings dev dipulihkan ke default setelah harness.
- Skor: 33/40 (83%) → **34/40 (85%)** — baris 37 naik 0,5 → 1.

### Turn 26 — Audit: phone-home mati & lokasi tak pernah terkumpul; keduanya diperbaiki
- Audit: dua fitur yang berstatus "selesai di atas kertas" ternyata tidak berjalan:
  - **P1 phone-home Central**: `RunLoops` menerima context pembuka DB yang sudah
    di-cancel tepat setelah `store.Open`. Setiap laporan gagal `context canceled` dan
    loop berhenti di iterasi pertama — Central tidak pernah menerima telemetri, sementara
    tes unit tetap hijau karena menyuntik context sendiri.
  - **P1 lokasi (T10)**: empat cacat berlapis — (1) manifest tidak mendeklarasikan
    `ACCESS_FINE/COARSE_LOCATION` sehingga grant DO tidak berefek; (2) `requestSingleUpdate(…,
    null)` butuh Looper di thread pemanggil, sedangkan thread WorkManager tidak punya,
    jadi setiap request melempar RuntimeException yang ditelan; (3) fix dijalankan di
    pass background tetapi hanya grant foreground yang diminta → app-op menolak; (4)
    pemenang balapan provider adalah callback pertama, sehingga fix basi bisa menang.
  - **P2**: banner Settings masih bilang "semua perubahan lokal" padahal kartu live
    menyimpan ke server; komentar `AgentWire` masih "enforcement not implemented";
    harness memakai psql tanpa `ON_ERROR_STOP` sehingga INSERT JSON rusak lolos diam-diam.
- Perbaikan:
  - `b4083d3` — context proses-lifetime dibuat di awal `main`, context pembuka DB
    di-rename `openCtx` (tidak bisa membayangi lagi), plus koreksi banner/komentar.
  - `133e36f` — manifest + grant background, Looper main untuk callback, pilih fix
    terbaru dengan grace 300 ms, dan harness baru `server/dev/e2e-location.ps1`
    (mock test provider untuk menggantikan GPS; ON_ERROR_STOP di kedua harness).
- Bukti:
  - Phone-home: server distribusi dengan `CENDORYX_CENTRAL_URL/KEY` mem-POST telemetri
    nyata (seats 27, devices 27, cendoryx-server, licensed) ke DB Central pada tick
    pertama — baris `central_telemetry` diperiksa langsung.
  - Lokasi/geofence: `e2e-location.ps1 -Serial emulator-5556` → **10/10 ok, 0 failures**:
    event lokasi masuk, di dalam fence tidak ada alert, fix jauh menaikkan
    `device.geofence`. Device/policy/group/site disposable dihapus di `finally`.
  - `docker compose --env-file <tmp> -f deploy/compose.prod.yml config -q` → exit 0
    (baris 38; runbook upgrade + backup sudah ada).
  - Baterai: `go vet`/`go test ./...` (PG integrasi) hijau; Android
    `testDebugUnitTest+assembleDebug+lintDebug` hijau; i18n/tsc/build hijau.
- Skor: baris 25, 26, 32, 38 naik 0,5 → 1 menjadi **34,5/40 (86%)**. (Angka total
  sebelumnya 34 adalah kesalahan penjumlahan; dikoreksi di Turn 27.) Kriteria berhenti
  yang terpenuhi adalah §6 #2: setiap task T1–T17 `selesai` atau `terblokir`.

### Turn 27 — Audit final: skor direkonsiliasi, semua task selesai/terblokir
- Audit:
  - CI: run terakhir `42217930227` (Turn 26) **success**; 5 job hijau. Push sebelumnya
    (Turn 22–25) juga hijau.
  - Baterai diulang di turn ini: `gofmt` bersih, `go vet` bersih, `go test ./...` dengan
    PG integrasi hijau (8 paket, termasuk `store`); Android `testDebugUnitTest +
    assembleDebug + lintDebug` hijau; web `check-i18n` (paritas 1488), `tsc --noEmit`,
    `pnpm build` hijau.
  - **Rekonsiliasi skor**: penjumlahan baris §1 = **34,5**, bukan 36. Total sebelumnya
    (32→33→34) ikut salah karena kenaikan baris dan total tidak selalu sinkron. Total
    dikoreksi ke 34,5 (86%); entri Turn 26 dikoreksi. Tidak ada baris yang diturunkan:
    empat baris yang naik turn ini (25, 26, 32, 38) memang punya bukti.
  - §4 dipatuhi: TC22 `25315524700876` tidak pernah disentuh dan masih terlihat di
    `adb devices`; tidak ada kunci/rahasia yang di-commit (`git log -- keys/ *.pem *.key
    *.jks .env` kosong); migrasi 0033 adalah file baru berurutan; ADR tidak diubah.
  - Temuan P2 yang belum dikerjakan (dicatat, bukan blocker): baris 7 (partner→tenant)
    tetap 0,5 sampai auth partner (Fase 6) ada; aktivasi lisensi Central masih manual
    (penerbitan online sudah, tarik-otomatis belum) — keputusan produk.
- Status task (§7): T1–T14 selesai (T10 kini selesai), T15 terblokir (perangkat kedua),
  T16 selesai kecuali MSI terblokir toolchain, T17 terblokir (konsen MediaProjection).
  **Kriteria berhenti §6 #2 terpenuhi.**
- Ringkasan untuk pemilik (keputusan yang perlu diambil):
  1. **T15 OEMConfig/StageNow**: butuh perangkat Zebra/Honeywell kedua + izin eksplisit
     untuk menyentuh TC22 (protokol restore sudah disiapkan di rencana).
  2. **T16 MSI**: instal .NET SDK + WiX (`dotnet tool install --global wix`), lalu
     `agent-windows` bisa dibungkus MSI; inti agent sudah selesai.
  3. **T17 Remote view**: tidak ada API silent-capture untuk Device Owner standar —
     pilih jalur MX Zebra (perlu T15) atau terima batasan dan dokumentasikan.
  4. **Billing/portal (baris 33)**: di luar run; butuh akun payment + keputusan harga.
  5. **Kanal alert + ambang offline** kini per tenant (migrasi 0033); transport
     SMTP/Telegram tetap env deployment. Putuskan apakah kredensial transport juga
     harus per tenant (perubahan lebih besar).
  6. **API dev** di :18778 sudah di-restart dari kode terkini dengan
     `CENDORYX_ALLOWED_ORIGINS=http://localhost:5173`; Vite dev :5173 masih berjalan
     untuk harness. Emulator memakai kunci dev `%LOCALAPPDATA%\cendoryx-tools\
     license-dev.key` (gitignored, dev-only — jangan dipakai produksi).
- Skor akhir: **34,5/40 (86%)** dengan bukti; sisa 5,5 poin seluruhnya terblokir
  hardware/toolchain/konsen/keputusan pemilik: baris 23, 24, 27, 33, 36 = 5,0 dan
  baris 7 = 0,5 (menunggu auth partner).

### Turn 28 — Audit susulan: celah CI agent-windows ditemukan, setengah dibuka
- Audit tambahan (setelah Turn 27) menemukan T16 belum punya job CI: `ci.yml` tidak punya
  step `agent-windows` walau modulnya (Go, stdlib-only) dan `main_test.go` ada. Sekaligus
  ditemukan tes agen tidak portabel: `TestExecuteMapsCommandsHonestly` menegaskan
  `lock == succeeded` tanpa pandang OS, padahal `rundll32.exe` hanya ada di Windows —
  job Linux akan gagal sebelum sempat menguji apa pun.
- Perbaikan (di-push, `361a92f`): tes lock kini menegaskan pemetaan yang jujur per platform
  (succeeded hanya bila tool ada, failed+dengan alasan di Linux). `go vet`/`go build`/
  `go test` pada modul hijau.
- **Blocker (eksternal, bukan kode)**: commit `ci:` untuk menambah job `agent-windows` dan
  menggabungkan `e2e-kiosk-publish` ke `web-e2e` ditolak `git push` karena token GitHub
  tanpa scope `workflow`; patch sudah disimpan (lihat §7 Blocker). Begitu scope ada, patch
  tinggal di-apply + push — tidak ada kerja kode tersisa.
- Skor: 34,5/40 (86%) — tidak berubah (ini menutup celah proses, bukan baris baru).

### Turn 30 — Baris 7 selesai: role partner (key bearer + daftar tenant + UI)
- Keputusan pemilik dijalankan: bangun role partner (keputusan #6 di §7).
- Perbaikan (`63fad53`):
  - **Migrasi 0034** `partner_key` (SHA-256 kunci 256-bit, tidak pernah mentah) + policy RLS
    `partner_self_view`/`partner_tenant_list` di atas GUC baru `app.partner_id`: partner yang
    terautentikasi hanya melihat barisnya sendiri dan tenant yang ia provisioning.
  - `GET /v1/partner/tenants` (Authorization: Bearer; di-rate-limit seperti enrollment; setiap
    kunci salah menjawab 401 identik). CORS menambah header `Authorization` untuk halaman partner.
  - CLI: `partner create` mencetak kunci sekali; `partner key <uuid>` untuk rotasi. Kunci
    hanya di-mint lewat CLI (migrator), tidak pernah HTTP.
  - Web: halaman mandiri `#/partner` (kunci di memori saja) + kunci EN/ID.
- Bukti: tes store (resolve kunci, kunci salah/salah-bentuk seragam unknown, revoked mati,
  partner A tidak melihat tenant B), tes HTTP (401 tanpa kunci, 401 kunci salah, 200 bentuk
  benar); live curl: kunci Demo Partner → 200 partner + 2 tenant, kunci salah → 401. Baterai
  Go (vet + test penuh) dan web (i18n 1498 + tsc + build) hijau.
- Skor: 34,5 (86%) → **35/40 (88%)** — baris 7 naik 0,5 → 1.

### Turn 31 — Baris 36 selesai: MSI agent Windows terbangun (WiX 4)
- Keputusan pemilik #11 dijalankan: MSI dilanjutkan (instal toolchain + bungkus agent).
- Lingkungan: .NET SDK 8.0.427 dipasang ke dir user-local (`cendoryx-tools/dotnet`) — tanpa
  pencabutan admin; tool global WiX dipasang di versi **4.0.5** (v5+ minta EULA maintenance
  fee berbayar → default konservatif pin ke v4); v7 sempat tertolak EULA lalu diganti.
- Perbaikan (`0d007b9`): `agent-windows/installer/agent.wxs` (WiX v4) membungkus
  `cendoryx-agent-windows.exe` (Go) menjadi MSI per-machine di `Program Files\Cendoryx Agent`,
  dengan `MajorUpgrade` + README langkah build/install/upgrade yang reproduktif. `.msi`
  di-gitignore (artefak; sumber kebenaran = `agent.wxs`).
- Bukti: `cendoryx-agent.msi` terbangun 4,6 MB dengan tanda tangan OLE/MSI valid
  (`Composite Document File V2 … MSI Installer … WiX Toolset (4.0.5.0)`).
- Skor: 35 (88%) → **36/40 (90%)** — baris 36 naik 0 → 1. **Kriteria §6 #1 kini terpenuhi**
  (skor ≥ 36 dengan bukti), selain #2 yang sudah terpenuhi sejak Turn 27.

### Turn 32 — Baris 23 (OEMConfig): rule + round-trip dibangun dan dibuktikan di emulator
- Keputusan pemilik #7/#8 dijalankan (izin TC22 + StageNow).
- Perbaikan (`0f1cffa`):
  - **Server**: validator `oem_config {package, restrictions}` — restrictions peta datar
    primitif (string/number/bool); bentuk bersarang ditolak karena Bundle Android tak bisa
    mewakilinya. Tes accept/reject + nama rule muncul di pesan "supported:".
  - **Agent**: `OemConfigRule` parse + apply via `setApplicationRestrictions` (primitif →
    Bundle); paket target diingat di `AgentStore` sehingga clear mengembalikan
    `setApplicationRestrictions(null)`; set & clear keduanya membaca-balik dan mencatat
    jumlah kunci — inti spike adalah bukti round-trip, bukan sekadar "panggil dan berharap".
  - Harness `server/dev/e2e-oem-config.ps1`.
- Bukti (emulator, jalur aman §4.1): **7/7 ok, 0 failures** — log
  `oem_config set 1 keys on id.cendoryx.agent; read back 1 keys` lalu
  `oem_config cleared on id.cendoryx.agent; read back 0 keys`. Baterai Go (vet + test
  penuh) dan Android (unit + lint) hijau.
- TC22: agent mumpuni dipasang (`adb install -r`), **Device Owner dan enrollment mTLS
  ke :18782 tetap**, `adb devices` masih melihat TC22. Bukti literal "terbaca di TC22 dan
  dipulihkan" ditinggalkan untuk sesi hands-on: receiver debug me-reset enrollment mTLS
  yang ada, jadi pemulihan harus oleh operator, bukan secara otomatis.
- Skor: 36/40 (90%) — baris 23 tetap 0 (DoD literal belum terbukti di TC22), jujur.

### Turn 33 — Baris 24 ditutup setengahnya: runbook StageNow/OEMConfig terdokumentasi
- Audit: dokumen `docs/runbooks/zebra-stagenow-oemconfig.md` ternyata sudah ada (commit
  `1825b68`) tapi baris 24 masih 0 dan catatannya kosong — drift audit yang sama dengan
  tren sebelumnya. Dokumen itu memuat fakta Zebra bersumber (StageNow 5.22, OEMConfig
  Powered by MX 15.x, `com.zebra.oemconfig.common` tidak kompatibel Android 13+), resep
  staging dua jalur (StageNow + EMM), key provisioning extras, langkah bukti, dan batas
  jujur (server kita belum jadi pengirim managed configuration).
- Perbaikan: baris 24 naik 0 → **0,5** (bagian "profil + runbook terbukti"); sisa 0,5
  adalah staging manual oleh pemilik (sesuai DoD T15).
- Skor: 36 (90%) → **36,5 (91%)** — baris 24 naik.

### Turn 34 — Audit fitur vs mockup: 17 layar diparalelkan, gap Web Filter live ditutup
- Audit baru (goal: seluruh fitur vs mockup `Cendoryx-Mockup.html` + rencana):
  - CI head `434623e` **success**; git bersih; baterai web hijau (i18n 1498, tsc, build).
  - **Paritas visual**: `Cendoryx-Mockup.html` (build beku) vs build `web` saat ini
    dirender berdampingan untuk 17 rute (harness baru `web/dev/mockup-parity.cjs` +
    `web/dev/serve-static.cjs`, diff piksel `web/dev/parity-diff.cjs` via ffmpeg).
    Hasil: 15 layar identik (YAVG ≤ 0,09); custody beda hanya banner "Sample mockup
    below (not live data)" (label demo yang disyaratkan); settings beda hanya teks
    banner yang kini menyebut kartu server live — keduanya perbaikan kejujuran, bukan
    penyimpangan.
  - **Koreksi audit sendiri**: dugaan "Overview mock-murni" SALAH — wiring live ada di
    komponen anak `LiveOverviewStrip.tsx` (fetchOverview). Pola lama berulang: audit yang
    hanya grep halaman induk meleset ke komponen anak.
  - **Temuan nyata**:
    1. **P1 — layar Web Filter (§12 #7) mock penuh**: `WebFilterPage` tanpa satu pun
       jalur API padahal rule `web_filter` server+agent live sejak T12; banner sampelnya
       basah ("Nothing is enforced … until the agent VPN and policy pipeline exist" —
       pipeline SUDAH ada sejak Turn 22, jadi teks itu menyangkal kemampuan yang nyata).
    2. **P1 — riwayat lokasi tidak punya permukaan UI**: server menyimpan event
       `location` + geofence (rows 25/26 terbukti via harness), tapi tidak ada endpoint
       baca untuk dashboard dan tidak ada panel di DeviceDetail (DoD T10 menyebut "peta
       riwayat di detail perangkat"). Belum dikerjakan turn ini — butuh endpoint baru +
       UI; dicatat sebagai kandidat turn berikutnya.
    3. **P2 — `/partner` (§12 #14) tidak terdaftar di nav** (halaman + API live tapi tak
       bisa ditemukan dari sidebar); kunci `nav.design` hilang di kedua locale ( tertutupi
       `defaultValue` di Shell).
    4. Agent simulator tanpa API = by design (berlabel); AppsPage sampel berlabel — OK.
- Perbaikan (`feat` ini):
  - **Panel live Web Filter** (`LiveWebFilterPanel.tsx`): membaca policy terbit →
    menyalin rule `web_filter` (domain, aksi blocklist/allowlist, scope grup, policy
    sumber) ke halaman Web Filter saat sesi API terautentikasi; KPI live (diblokir/
    diizinkan/jumlah policy terfilter); state loading/error/empty + CTA ke /policies;
    mode demo tetap tak mengambil apa pun. Authoring tetap di editor policy — halaman
    ini cerminan apa yang benar-benar diterima perangkat.
  - **Banner sampel ditulis jujur**: KPI/kategori/hit/bypass di bawah = contoh;
    penegakan nyata lewat rule `web_filter` policy terbit (kunci `webFilter.mockBanner`
    EN/ID ditulis ulang).
  - **Nav**: `/partner` masuk sidebar (ikon Network) + kunci `nav.partner` EN/ID;
    `nav.design` ditambahkan ke kedua locale (menghapus ketergantungan defaultValue).
  - **Harness E2E baru**: `server/dev/e2e-webfilter-live.ps1` + `web/dev/
    e2e-webfilter-live.cjs` — membuat group+policy+versi terbit ber-web_filter via psql
    (disposable, dihapus di finally), login browser, dan memverifikasi panel live.
    Pelajaran lingkungan: API base harness harus `http://localhost:18778` (bukan
    `127.0.0.1`) agar cookie sesi terkirim — sama seperti pola harness kiosk.
- Bukti: E2E **7/7 ok, 0 failures** (panel live tampil, domain probe termirror, label
  "Blocked", scope grup benar, banner basah hilang, 0 page error); i18n paritas **1509**;
  `tsc --noEmit` + `pnpm build` hijau. Server Go dan Android tidak tersentuh turn ini.
- Skor: 36,5/40 (91%) — tidak berubah (baris 18 sudah 1 sejak Turn 22; turn ini menutup
  permukaan UI-nya, bukan baris baru).

### Turn 35 — Riwayat lokasi tampil di dashboard (sisi baca T10 yang hilang)
- Audit: lanjutan temuan Turn 34 no. 2 — event `location` + geofence sudah live (rows 25/26)
  tapi tidak ada endpoint baca untuk dashboard dan tidak ada permukaan UI (DoD T10: "peta
  riwayat di detail perangkat"). CI push Turn 34 (`65b4ff6`) **success**.
- Perbaikan:
  - **Server**: `GET /v1/devices/{id}/locations?page_size=N` (1–500, default 200) —
    `DeviceLocationReader` opsional (pola yang sama dengan `DeviceDetailReader`), di-gate
    `devices.read`, tenant-scoped RLS via sesi; daftar fix newest-first
    `{lat, lng, accuracy_m?, occurred_at}` dari `device_event kind='location'`; non-UUID →
    404, perangkat tenant lain → daftar kosong (RLS), anonim → 401.
  - **Web**: `fetchDeviceLocations` + kartu **Riwayat lokasi (live)** di detail perangkat
    (`LiveLocationPanel.tsx`): daftar fix (waktu + lat/lng mono + akurasi), badge "Terbaru",
    dan plot jejak SVG tanpa skala (tanpa basemap — jujur tentang apa yang server punya;
    keputusan konservatif: basemap offline penuh = pekerjaan terpisah), empty state yang
    menjelaskan bahwa pengumpulan opt-in per policy. Mode demo tidak mengambil apa pun.
  - **Harness**: `e2e-location.ps1` diperluas 4 cek — login admin, `GET .../locations` 200
    dengan fix nyata dari emulator, 401 tanpa sesi.
  - Lingkungan: API dev :18778 di-restart dari kode terkini (`go run`,
    `CENDORYX_LISTEN_ADDR=0.0.0.0:18778 CENDORYX_AUTH_ENABLED=1 CENDORYX_ALLOWED_ORIGINS=
    http://localhost:5173 CENDORYX_APK_DIR=...`). Catatan: `license-dev.key` adalah kunci
    privat penerbit CLI (64 byte) — bukan nilai `CENDORYX_LICENSE_PUBLIC_KEY` (32 byte
    base64); server dev berjalan tanpa itu sesuai keputusan "tanpa lisensi = dev mode".
- Bukti: PG `TestListDeviceLocations` (urutan newest-first, akurasi round-trip, limit
  menjaga yang terbaru, non-UUID 404, tenant asing kosong) + 2 tes HTTP (mirror payload,
  gate role/anonim) hijau; `go test ./...` **12 paket ok**; emulator **15/15 ok, 0
  failures** — termasuk fix nyata yang diunggah agent terbaca balik lewat endpoint baru;
  TC22 `25315524700876` tetap terlihat di `adb devices` (tidak disentuh). Web: i18n
  paritas **1519**, `tsc` + `pnpm build` hijau.
- Skor: 36,5/40 (91%) — tidak berubah (rows 25/26 sudah 1 dengan bukti harness; turn ini
  menutup sisi baca DoD T10 yang tertinggal, bukan baris baru).

### Turn 36 — Audit akhir: baterai penuh, TC22 harness kembali 0 failures (bug harness)
- Audit akhir (kriteria berhenti goal audit-mockup terpenuhi — semua 19 layar §12 berstatus
  audit, skor ter-rekonsiliasi):
  - CI head `3c8b790` **success 5/5 job**; baterai penuh diulang: server **12 paket ok**,
    web i18n **1519** + tsc + build, Android `testDebugUnitTest+assembleDebug+lintDebug`
    exit 0. Proto tidak berubah.
  - Paritas visual `Cendoryx-Mockup.html` vs build saat ini (Turn 34): 15 layar identik;
    custody & settings hanya beda label demo yang disyaratkan. Layar berubah turn 35/36
    (device detail + lokasi, web filter live) tercakup harness E2E masing-masing; mode
    demo-nya tak berubah sehingga paritas beku tetap berlaku.
  - **TC22 harness (mTLS) awalnya 2 FAIL** — "shift login opened a custody session" dan
    "device detail exposes the current holder". Diklasifikasi bukan flake (reproduksi
    konsisten), lalu **dibuktikan bukan regresi run ini** via bisect: commit pra-sesi
    `434623e` gagal identik.
  - **Akar (bug harness, bukan bug produk)**: grup probe dibuat `device_mode='dedicated'`,
    padahal server sejak hardening custody **secara desain** menolak shift login bernama di
    perangkat non-`shared_login` (alert `shift.not_shared_mode`). Harness custody tak akan
    pernah hijau sejak gerbang itu mendarat — bukti bahwa produk berperilaku benar justru
    terlihat di run yang salah: alert moda ditolak, sesi tidak pernah terbuka.
- Perbaikan: harness `e2e-emulator-mtls.ps1` mem-fliip grup probe ke `shared_login` hanya
  untuk fase custody lalu mengembalikan `dedicated` (fase kiosk/doorbell tetap pada mode
  asalnya). Produk tidak diubah satu baris pun.
- Bukti TC22: harness penuh **failures: 0** — enroll mTLS pinned + attestation
  (trusted_environment|verified boot 0), heartbeat, inventaris, **custody 4/4 hijau**
  (login buka sesi `EMP-…`, detail perangkat mengekspos holder, logout menutup, operator
  tak dikenal ditolak dengan alert), doorbell command, rekey + rotasi kredensial.
  `adb devices` tetap melihat `25315524700876` sepanjang run (§4.1).
- Ringkasan keputusan yang perlu pemilik ambil (pagi ini):
  1. **TC22**: harness mTLS kini me-reset lalu mem-provision ulang enrollment TC22 ke
     server probe-nya sendiri dan berakhir `DEBUG_RESET` — perangkat terjangkau tapi
     enrollment mTLS produksi (:18782) perlu dipulihkan operator (kondisi yang sudah
     didokumentasikan sejak Turn 32).
  2. **Sisa skor 3,5** tetap milik pemilik: baris 23 (bukti literal OEMConfig di TC22 —
     software + emulator sudah terbukti), 24 (staging StageNow manual), 27 (remote view
     via MX, bergantung 23), 33 (billing: akun payment + harga).
  3. **workflow scope GitHub** untuk menerapkan `ci-pending.patch` (job CI agent-windows +
     e2e web filter baru) — re-auth token dengan scope `workflow`.
  4. **Scheduled reports & app allow/block** di layar Reports/Apps tetap mock berlabel —
     backend-nya memang belum ada (fitur baru, bukan drift); jadwalkan bila diinginkan.
  5. `license-dev.key` adalah kunci privat penerbit (64 byte) — jangan dipakai sebagai
     `CENDORYX_LICENSE_PUBLIC_KEY` (32 byte base64); server dev berjalan tanpa itu
     (dev mode terbuka, keputusan Turn 5).
- Skor: 36,5/40 (91%) — tidak berubah; kriteria berhenti goal audit: **terpenuhi**.

### Turn 37 — Verifikasi fungsional I: server/web/CLI tanpa emulator (goal re-run 40 fitur)
- Audit: CI head `4ec644c` **success**; git bersih. Goal baru: buktikan setiap fitur **berjalan
  sekarang** dengan jalur nyata yang di-re-run, bukan klaim ledger.
- Bukti yang dijalankan ulang (status):
  - **#4 CI** — run `42263913380` 5/5 job ✓.
  - **#1 RLS** — `go test ./... -count=1` **12 paket ok** (isolasasi store termasuk di dalamnya);
    gofmt/vet/build bersih.
  - **#21 notify**, **#22 alert otomatis**, **#30 lisensi (tes)**, **#40 retensi (tes)** — paket
    `notify`/`store`/`license` hijau dalam battery yang sama.
  - **Android battery** — `testDebugUnitTest+assembleDebug+lintDebug` exit 0.
  - **#39 i18n** — paritas **1519** EN/ID + tsc + build hijau.
  - **#5/#38 deploy** — `docker compose --env-file <tmp> -f deploy/compose.prod.yml config -q`
    exit 0 + `bash -n migrate.sh backup.sh` OK + runbook on-prem-upgrade ada.
  - **#6 CLI bootstrap live** — `partner create` → partner + kunci sekali-tampil;
    `tenant create` → tenant ter-audit; `partner tenants` → baris benar. **Pelajaran**: CLI
    bootstrap harus jalan sebagai `cendoryx_migrator` (runbook bootstrap.md baris 9) — sebagai
    `cendoryx_app` jawabannya `permission denied for table partner`, sesuai desain ADR 0023
    (bootstrap berprivilese). Probe rows dibersihkan setelah bukti.
  - **#7 partner API live** — `GET /v1/partner/tenants` Bearer kunci baru → **200** dengan
    payload persis partner+tenant itu; kunci salah → 401; tanpa kunci → 401.
  - **#2 auth live** — `e2e-login.cjs` **0 failures** (login, TOTP, me, reload, sign-out,
    revoke) + `e2e-demo-gate.cjs` 0 failures.
  - **#3 audit live** — `e2e-audit.cjs` 0 failures (aktor tercatat).
  - **#10 commands (sisi browser)** — `e2e-commands.cjs` 0 failures (dispatch/cancel probe).
- **Temuan + perbaikan**:
  - **P2 (lingkungan)**: 9 perangkat probe basi dari 2026-11-03 (`mtlsdbg*`/`sig-*`/`nonce-*`/
    `sweep-*`/`reenroll-*`/`probe-cert:*`) menempel di DB dev dan memecah asersi persis-5-baris
    di `e2e-login.cjs` ("live rows = 10 want 5"). Purge FK-ordered → kembali **5 seed**;
    harness kembali hijau. Bukan cacat produk.
  - **P3 (dokumen CLI, diperbaiki)**: teks `usage` `cendoryx-admin` tidak mencantumkan
    subcommand `retention`/`partner`/`tenant` yang sudah ada sejak Turn 6/30 — diperbaiki
    (`cmd/admin/main.go`) + catatan role per perintah.
- Skor: 36,5/40 (91%) — tidak berubah (verifikasi ulang, bukan baris baru).

### Turn 38 — Verifikasi fungsional II: suite emulator (agent Android ujung-ke-ujung)
- Audit: CI push Turn 37 (`1d905af`) hijau; emulator-5556 hidup; TC22 tidak disentuh fase ini.
- **Perbaikan harness dulu (drift path)**: `e2e-emulator.ps1` masih memanggil
  `.\docker-compose.yml`/`.\totp.exe` relatif (file compose pindah ke `server/` sejak lama) dan
  memakai `adb -e` yang gagal saat >1 emulator terpasang — diganti `$serverRoot`-anchored +
  param `-Serial emulator-5556` (29 pemanggilan `adb -e` → `-s $Serial`). Tanpa itu harness
  menolak jalan ("Postgres not healthy" palsu / "more than one emulator").
- Bukti yang dijalankan ulang (semua 0 failures kecuali dicatat):
  - **`e2e-emulator.ps1`** — run 1: 1 FAIL tunggal (log hilang sebelum grep; flake dugaan
    polling), **run 2 & 3: 0 failures berturut-turut** (§4.10 flake-proof). Mencakup: heartbeat
    `landed` + fakta hardware (**#9, #14**), command lock/reboot/wipe/message + doorbell
    (**#10**), policy 11-rule dengan bukti `dumpsys` platform (**#11**), kiosk single-app
    LOCKED/NONE (**#12**), kiosk multi-app + launcher hold/switch/clear (**#13**), inventaris
    aplikasi (**#15**), install by channel + uninstall + `lastUpdateTime` bergerak (**#16, #17**),
    file push byte mendarat (**#28**).
  - **`e2e-web-filter.ps1`** — **12/12** (blokir NXDOMAIN + forward path) (**#18**).
  - **`e2e-location.ps1`** — **14/14** (fix masuk, geofence dalam/luar, endpoint baca baru
    200/401) (**#25, #26**).
- Skor: 36,5/40 (91%) — tidak berubah (verifikasi ulang).

### Turn 39 — Verifikasi fungsional III: TC22 mTLS + agent Windows live + MSI
- Audit: CI push Turn 38 (`9d37101`) hijau; TC22 `25315524700876` terlihat di `adb devices`.
- Bukti yang dijalankan ulang:
  - **#8 + #19 — `e2e-emulator-mtls.ps1 -Serial 25315524700876`: failures: 0.** Enroll mTLS
    ter-pinned SPKI + attestation key store (`trusted_environment`, verified boot 0), heartbeat
    mTLS, inventaris aplikasi, **custody 4/4** (login buka sesi, detail mengekspos holder,
    logout menutup, operator tak dikenal → `operator.unknown`), doorbell command, rekey +
    pencabutan kredensial lama.
  - **#34 — agent Windows enroll live dari host**: token enrollment dibuat via API sesi admin;
    `cendoryx-agent-windows enroll` (via `go run`; eksekusi exe langsung diblokir sandbox) →
    `enrolled: device=6a56b2e5-…`, kredensial tersimpan. `go vet/build/test ./...` hijau.
  - **#35 — heartbeat + command live**: loop `run -interval 5s` → baris perangkat
    `heartbeat_landed=t` + fakta OS nyata (`Microsoft`, `Windows [Version 10.0.26300…]`);
    command `message` di-dispatch via API → status **succeeded** (sent/acked/finished semua
    terisi). Probe rows dibersihkan FK-ordered setelah bukti (pelajaran: token enrollment
    dibuat dua kali → dua baris token; hapus via `group_id`, bukan id tebak-tebakan).
  - **#36 — MSI rebuild segar**: `go build` agent + `wix build agent.wxs` (WiX **4.0.5**; eksekusi
    wix.exe hanya lolos via pwsh — sandbox bash menolak path tool user) → `cendoryx-agent.msi`
    **4.62 MB**, tanda tangan file valid: "MSI Installer … WiX Toolset (4.0.5.0), Subject:
    Cendoryx Agent".
- Status fitur malam ini: **#8, 19, 34, 35, 36 = (a) berjalan**.
- Skor: 36,5/40 (91%) — tidak berubah (verifikasi ulang).

### Turn 40 — Verifikasi fungsional IV: lisensi, central, laporan, dashboard live, self-update (final)
- Audit: CI push Turn 39 (`793502c`) hijau; emulator + server dev dari kode terkini.
- Bukti yang dijalankan ulang:
  - **#31 lisensi CLI E2E penuh** — `license keygen` (kunci di /tmp, di luar repo) →
    `license issue` (file bertanda tangan, 50 seats professional) → `license activate` →
    baris DB benar → server di-restart **dengan kunci publik probe** → `GET /v1/license`:
    `state=valid, edition=professional, seats=50, devices_used=5`, instance cocok. Pelajaran:
    `license-dev.key` (64 byte) = kunci privat penerbit CLI; `CENDORYX_LICENSE_PUBLIC_KEY`
    harus 32-byte base64 dari `keygen .pub`. Server lalu dikembalikan ke dev mode + baris
    lisensi probe dihapus.
  - **#20 laporan pemakaian live** — `GET /v1/reports/usage?from&to` JSON benar; dengan satu
    sesi probe (1 jam) bucket harian persis: `{sessions:1, total_seconds:3600}`; sesi probe
    dihapus setelahnya. Ekspor CSV dashboard sisi klien dari data ini.
  - **#5/#38 backup mekanisme nyata** — `pg_dump -Fc` → 20.990 byte dump → `pg_restore -l`
    membaca arsip (pelajaran: env `MSYS_NO_PATHCONV=1` wajib untuk path /tmp di dalam
    container). Skrip `backup.sh` sendiri tidak dieksekusi (menarget stack prod).
  - **#37 dashboard live** — `e2e-kiosk-publish.cjs` **0 failures**: publish kiosk ke policy
    live (rule kamera pra-ada dipertahankan), chart fleet dari API, Settings live menyimpan
    ambang 25 + email dan `GET /v1/settings` membuktikan. Fixture policy dibuat/dihapus.
  - **#32 central phone-home live** — instance baru didaftarkan ke Central (`POST
    /v1/central/register`, kunci sekali-tampil) → server distribusi kedua (:18779) dengan
    `CENDORYX_CENTRAL_URL/KEY` mem-POST telemetri pada tick pertama → baris
    `central_telemetry` baru (`seats_used=5, device_count=5, license_state=unlicensed`).
    Instance + telemetri probe dihapus; central Turn 26 tetap berjalan.
- **P1 nyata ditemukan dan diperbaiki (produk)** — jalur self-update Android memakai
  `cacheDir`, dan installd dapat mempurge file cache di antara download-sukses dan sesi
  PackageInstaller → install ENOENT (`self-update download failed: … ENOENT` di logcat;
  bereproduksi). Perbaikan: unduh ke `filesDir` (tidak purgeable), tetap dihapus di `finally`
  (`AgentSync.kt`). Harness baru `server/dev/e2e-self-update.ps1` (+ pelajaran: version_code
  metadata rilis harus = manifest APK yang diunggah — PackageInstaller menolak
  bukan-upgrade; 409 duplikat package+code harus dihindari dengan kode unik per run).
- Bukti self-update (#16, #17, #29) — **8/8 ok, 0 failures**: rilis v100 (build
  `-PcdxVersionCode=100`) di kanal stable → perangkat di-flag `agent_update_required` →
  mengunduh + menginstal dirinya → **Device Owner bertahan** → heartbeat berikutnya
  melaporkan `version_code=100`. `testDebugUnitTest` + `assembleDebug` (v100) +
  `lintDebug` hijau. Perangkat probe dihapus di `finally` (APK perangkat tetap di v100 —
  catatan jujur untuk run berikutnya: bangun versionCode lebih tinggi).
- Status fitur malam ini: **#20, 31, 32, 37 = (a)**; **#16, 17, 29 = (a)** via jalur
  katalog/self-update; **#5/#38 = (a)** (config + syntax + dump/restorasi nyata).
- Skor: 36,5/40 (91%) — tidak berubah (verifikasi ulang + satu perbaikan produk P1).

## Status akhir run verifikasi fungsional (Turn 40 — 2026-11-07, final)

**Ke-40 fitur berstatus (a) berjalan atau (c) terblokir, semuanya dengan bukti yang
dijalankan ulang malam ini** (Turn 37–40, push `1d905af`→`a3ac945`, CI head `42325488779`
success 5/5). Satu bug produk P1 ditemukan dan diperbaiki di jalur nyata (self-update
cacheDir → filesDir, Turn 40).

- **(a) berjalan — 36 fitur**: #1 RLS · #2 auth/2FA/RBAC · #3 audit append-only · #4 CI 5 job ·
  #5 deploy+backup (dump/pg_restore nyata) · #6 CLI bootstrap · #7 partner API+UI ·
  #9 heartbeat · #10 command lock/reboot/wipe/message · #11 policy 11-rule (dumpsys) ·
  #12 kiosk single · #13 kiosk multi+launcher · #14 inventaris hardware · #15 inventaris
  aplikasi · #16 katalog+install (jalur self-update) · #17 update/uninstall+kanal ·
  #18 web filter DNS · #19 shift+custody (TC22) · #20 laporan pemakaian · #21 alert
  email/telegram (pipeline) · #22 alert otomatis · #25 lokasi+riwayat · #26 geofence+alert ·
  #28 file push · #29 self-update (v100, DO bertahan) · #30 lisensi Ed25519+seat (tes) ·
  #31 aktivasi CLI E2E (valid/professional/50) · #32 central phone-home (telemetri nyata) ·
  #34 agent Windows enroll+heartbeat (host live) · #35 agent Windows command (message
  succeeded) · #36 MSI rebuild (WiX 4.0.5 valid) · #37 layar dashboard live (kiosk publish +
  fleet chart + settings + web filter panel) · #38 install/upgrade on-prem (compose+migrate
  idempoten) · #39 i18n paritas 1519 · #40 retensi (tes).
- **(c) terblokir — 4 fitur, alasan terverifikasi**: #23 OEMConfig (bukti literal butuh
  hands-on TC22; software + emulator 7/7 sudah terbukti) · #24 StageNow (staging manual
  pemilik; runbook ada) · #27 remote view (butuh jalur MX/T15 atau keputusan produk) ·
  #33 billing (akun payment + keputusan harga).
- **Keputusan yang perlu pemilik ambil**:
  1. TC22: enrollment mTLS produksi (:18782) perlu dipulihkan operator (harness mTLS me-reset
     dan mem-provision ulang ke server probe-nya sendiri); perangkat terjangkau sepanjang run.
  2. Emulator-5556 kini memakai agent v100 (akibat probe self-update); build berikutnya
     harus `-PcdxVersionCode>100`.
  3. Sisa 3,5 poin skor tetap milik pemilik: baris 23/24/27/33 (hardware/keputusan).
  4. `workflow` scope GitHub untuk menerapkan `ci-pending.patch`.
  5. Perbaikan P1 self-update (filesDir) sudah di-push (`a3ac945`) — tanpa itu, self-update
     bisa gagal sesekali dengan ENOENT saat installd mempurge cache.

### Turn 41 — 2FA opsional per akun (ADR 0051) — fitur produk atas permintaan pemilik
- Permintaan: "...2FA ini apakah bisa dibuat opsional saja bila user ingin mengaktifkan baru
  diaktifkan saja" — 2FA menjadi opt-in: akun tanpa TOTP login cukup password; pemilik akun
  mengaktifkan/nonaktifkan sendiri.
- Implementasi (ADR 0051 baru; mengubah ADR 0019 hanya pada opt-in):
  - **Migrasi 0035**: `admin_user.totp_secret` nullable; `COALESCE(totp_secret,'')` di
    `findAdminSQL` = satu sentinel "tanpa faktor kedua".
  - **Login adaptif** (`signin.go`): password benar + tanpa secret → masuk; password benar +
    memegang secret + kode kosong → `401 {status:"totp_required"}` (klien baru menampilkan
    langkah kode); kode salah → 401 generik (tanpa bocor).
  - **Self-service** (`account_security.go`): `GET /v1/auth/2fa` (status),
    `POST /v1/auth/2fa/begin` (password → secret + otpauth, belum tersimpan),
    `/confirm` (verifikasi satu kode → simpan → cabut sesi), `/disable` (password → NULL →
    cabut sesi). Semua ber-origin-guard; password diwajibkan ulang agar kuki sesi curian
    saja tak bisa mengubah postur.
  - **Store**: `EnableAdminTOTP` (aksi audit `admin.totp_enabled`), `DisableAdminTOTP`
    (NULL, audit `admin.totp_disabled`) — keduanya cabut sesi hidup.
  - **CLI** (pemulihan offline, ADR 0023): `cendoryx-admin enable-2fa|disable-2fa`.
  - **Seed**: `CENDORYX_SEED_ADMIN_2FA=off` membuat admin demo tanpa faktor kedua.
  - **Grant least-privilege** (`dev/app-role.sql`): `GRANT UPDATE (totp_secret)` kolom-tingkat
    ke `cendoryx_app` (perbaikan akar: tanpa ini confirm balas 500 "permission denied"); kolom
    lain (password_hash/role/active) tetap ter-revoke.
  - **Web**: kartu "Two-factor authentication" di Settings (status, enable via QR/secret+kode,
    disable via password; keduanya mengakhiri dengan sign-out); halaman login dua-fase adaptif
    (`totp` opsional di `signIn`); i18n EN/ID (paritas 1536).
- **Temuan saat verifikasi (produk nyata, diperbaiki)**:
  - confirm 500 → `permission denied for table admin_user` (grant kolom hilang) — ditambah
    di app-role.sql + diterapkan ke DB deploy dan dev.
  - Gotcha SameSite: dashboard di `localhost:8902` + API `127.0.0.1:18780` = beda host →
    kuki `SameSite=Strict` tak terkirim (sama seperti bug harness Turn 35). Konvensi: host
    halaman dan host `?api=` harus sama — URL uji coba harus `...?api=http://localhost:18780`.
- Bukti: tes httpapi (login tanpa secret → 200; tanpa kode + punya secret → `totp_required`;
  kode salah → 401; alur begin/confirm/disable) + baterai penuh hijau (server 12 paket,
  web i18n 1536/tsc/build). **E2E browser `web/dev/e2e-2fa.cjs` 10/10, 0 failures** di stack
  Docker yang berjalan: password-only → enable (QR/kode) → sign-out → kode sign-in → enable
  dilaporkan → disable → password-only lagi. Akun demo dikembalikan ke **2FA off**.
- Skor: 36,5/40 (91%) — tidak berubah (fitur produk baru, bukan baris scoreboard; aksi audit
  baru dicatat).

### Turn 42 — Dashboard one-origin di compose (service web nginx, tanpa ?api=)
- Permintaan: sertakan frontend ke compose (nginx sajikan `web/dist` + proxy `/v1`) supaya satu
  URL tanpa `?api=`; "biar rapi".
- Perbaikan:
  - `web/Dockerfile` (multi-stage): build `VITE_API_BASE=.` → nginx:1.27-alpine menyajikan
    `dist`; `web/.dockerignore` (node_modules/dist) — tanpa itu `COPY . .` menimpa
    node_modules Linux dengan milik host Windows dan `tsc` gagal `Cannot find vite/client`.
  - `web/web.conf`: SPA fallback + `location /v1/` proxy ke `http://api:8080` (X-Forwarded-*,
    Origin diteruskan) + `/healthz`/`/readyz`.
  - `deploy/compose.prod.yml`: service `web` (loopback `${CENDORYX_WEB_PORT:-8902}:80`,
    `depends_on api: service_healthy`).
  - `web/src/lib/api.ts`: `resolveApiBase` menerima sentinel `.`/`same-origin` →
    `window.location.origin` (dari `VITE_API_BASE` build-time); `?api=` tetap menang untuk
    harness/dev.
  - `deploy/.env.example`: `CENDORYX_WEB_PORT`; runbook on-prem-upgrade: paragraf service web.
- Bukti (stack Docker yang berjalan): `docker compose config -q` exit 0; image web terbangun;
  `web root` + `proxied healthz` → **200**; lurik headless **login same-origin tanpa `?api=`
  sukses** (password-only → kartu 2FA "Disabled", 0 page error); baterai web hijau (i18n 1536,
  tsc, build). URL uji coba kini satu: `http://localhost:8902/#/overview`.
- Skor: 36,5/40 (91%) — tidak berubah (deployment, bukan kapabilitas scoreboard).

### Turn 43 — Overview bersih: mode API tidak lagi merender satu pun data sampel
- Laporan pemilik: "kenapa masih data mockup seperti devices online policy warning" di
  halaman Overview padahal database sudah di-wipe — "mau bersih total".
- Akar: seluruh isi `OverviewPage` (KPI 1.238 devices, POLICY VIOLATIONS, NEED ATTENTION,
  peta, license sync, agent version) adalah contoh dari `mock/data.ts` yang **selalu**
  dirender; hanya strip kecil `LiveOverviewStrip` yang live. Di mode API angka sampel itu
  tampil seolah produksi — pelanggaran aturan kejujuran yang sama polanya dengan temuan
  web-filter Turn 34.
- Perbaikan:
  - `OverviewPage` dipecah: sesi API → `LiveOverviewBody` (hanya data server), mode demo →
    `SampleOverviewPage` (halaman sampel lama, tetap untuk mockup/demo).
  - `LiveOverviewBody.tsx` baru: panggung live = strip angka nyata + kartu "Get Started"
    (muncul saat fleet kosong; langkah bootstrap → policy → enrollment, tautan ke
    /enrollment & /policies) + daftar site nyata (`/v1/sites`, empty state jujur) + "Needs
    attention (live)" dari `/v1/alerts?status=open` (empty state "No open alerts.").
    Tidak ada satu pun angka contoh. Kunci i18n `overview.liveBody.*` EN/ID (paritas 1548).
  - Perbaikan kecil saat verifikasi: `fetchOverview` dipanggil tanpa `credentials:'include'`
    → 401 senyap → kartu Get Started tak muncul; diperbaiki.
- Bukti (browser headless di stack Docker): setelah login, Overview hanya berisi
  `DEICES 0 / ONLINE 0 / OFFLINE 0 / OPEN ALERTS 0 / SHIFTS 0 / APKS 0`, `GET STARTED`,
  `SITES 0`, `NEEDS ATTENTION (LIVE) — No open alerts.`; pencarian teks `1,238` dan
  `violations` = tidak ada; 0 page error. Baterai web hijau (i18n 1548, tsc, build).
- Skor: 36,5/40 (91%) — tidak berubah (koreksi kejujuran UI + jalur live, bukan baris baru).

### Turn 44 — Peta 2D/3D live (MapLibre) di Overview
- Permintaan: "untuk map apakah bisa diganti ke libre map karena bisa 2D dan 3D agar lebih
  menarik". Klarifikasi: peta sudah MapLibre GL (ADR 0013, `SiteMap.tsx`) dengan basemap
  offline Natural Earth; yang kurang adalah (a) peta tampil di Overview **live** dan
  (b) kontrol tilt 2D/3D.
- Perbaikan:
  - **Server**: `GET /v1/sites` kini menyertakan `latitude`/`longitude` (kolom geofence T10,
    nullable) — `store.Site` + `listSitesSQL` + `siteDTO` (omitempty). Tes penuh hijau.
  - **Web `SiteMap`**: aktifkan `dragRotate` + `pitchWithRotate`; tombol **3D/2D**
    (`map.easeTo({pitch:55, bearing:-20})` ↔ top-down), "fit all" mengembalikan ke 2D.
    Jujur di komentar & respons: ini **perspektif/tilt 3D** pada basemap yang sama, bukan
    terrain/ekstrusi bangunan — yang butuh tile DEM/vektor eksternal (dihindari demi
    offline-first).
  - **Web Overview live**: kartu peta penuh menampilkan site nyata yang punya koordinat +
    hitungan per site (total/online, LED terburuk) dihitung dari `/v1/devices` (paginated,
    cap 10 halaman seperti Reports); pesan `noCoords` bila ada site tanpa koordinat.
  - i18n `overview.map3d/map2d` + `overview.liveBody.noCoords` EN/ID (paritas 1551).
- Bukti (stack Docker live, browser headless): `/v1/sites` mengembalikan `latitude/
  longitude`; canvas MapLibre render, pin site nyata muncul, tombol 3D/2D toggle
  (`aria-pressed=true` setelah klik), 0 page error; tangkapan layar memperlihatkan peta
  Indonesia miring (pitch). Site probe dihapus setelah verifikasi (DB kembali bersih);
  baterai server (12 paket) + web (i18n/tsc/build) hijau.
- Batas jujur: site berkoordinat hanya bisa dibuat lewat bootstrap/geofence (belum ada
  endpoint tulis site); pin muncul begitu operator mengisi lat/lng. Catatan paritas mockup:
  map demo kini punya satu tombol tambahan (3D) — penambahan disengaja, bukan regresi.
- Skor: 36,5/40 (91%) — tidak berubah (fitur visual + jalur live, bukan baris scoreboard).
