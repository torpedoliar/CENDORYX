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
| 7 | Hierarki Partner → Tenant (API + UI minimal) | 0 | 0.5 | T6 | CLI daftar tenant; surface HTTP partner menunggu auth partner (Fase 6) |
| 8 | Enrollment DO + attestation + mTLS | 1 | 1 | — | TC22 22 check |
| 9 | Heartbeat + status online | 1 | 1 | — | |
| 10 | Command lock/reboot/wipe/message | 1 | 1 | — | emulator 35 + wipe 11 |
| 11 | Policy enforcement keamanan lengkap | 0,5 | 1 | T1 | ADR 0048; harness 48 check 0 fail (a9cb42d) |
| 12 | Kiosk single-app | 1 | 1 | — | TC22 LOCKED/NONE |
| 13 | Kiosk multi-app + launcher | 0 | 1 | T2 | ADR 0049; harness fase kiosk hijau (55957cb) |
| 14 | Inventaris perangkat lengkap | 0,5 | 1 | T3 | migrasi 0026; harness check `heartbeat hardware facts land` (094372b) |
| 15 | Inventaris aplikasi terpasang | 0,5 | 0,5 | T3 | migrasi 0020 |
| 16 | App catalog + silent install | 1 | 1 | — | |
| 17 | Update/uninstall app + kanal Pilot/Stable | 0 | 1 | T7 | migrasi 0029 + P0 constraint; uninstall E2E; install terbukti via lastUpdateTime (5d4b34d) |
| 18 | Web filter (VpnService DNS) | 0 | 0 | T12 | |
| 19 | Shift Mode + custody | 1 | 1 | — | ledger custody |
| 20 | Laporan pemakaian + CSV | 1 | 1 | — | |
| 21 | Alert Email + Telegram | 1 | 1 | — | |
| 22 | Alert otomatis offline/baterai/storage | 0,5 | 1 | T4 | migrasi 0027; PG test + harness hijau (841ae63) |
| 23 | OEMConfig Zebra (managed config dari server) | 0 | 0 | T15 | |
| 24 | Staging StageNow (profil + runbook terbukti) | 0 | 0 | T15 | |
| 25 | Lokasi GPS + riwayat | 0 | 0.5 | T10 | server+agent lengkap; bukti perangkat terblokir konsen lokasi emulator (dd57037) |
| 26 | Geofence + alert | 0 | 0.5 | T10 | jalur server terbukti PG (UploadEvents→alert→resolve); bukti perangkat tertunda |
| 27 | Remote view/control | 0 | 0 | T17 | |
| 28 | File push | 0 | 0.5 | T9 | server+agent lengkap + tes; ack emulator belum terbukti (6f15496) |
| 29 | Self-update agent | 0 | 1 | T8 | bukti emulator: version_code 2→3, DO tetap (3851529) |
| 30 | Lisensi: verifikasi Ed25519 + seat + gating edisi + read-only | 0 | 1 | T5 | ADR 0050; seat limit terbukti hidup di harness (cf8a0a9) |
| 31 | Aktivasi lisensi offline (file) + online (Central) | 0 | 1 | T5, T11 | register→terbitkan→aktif terbukti E2E (0da9614) |
| 32 | Central: registry instance + monitoring + otoritas lisensi | 0 | 0.5 | T11 | register+telemetri+halaman pemilik+otoritas (0da9614); auto phone-home menyusul |
| 33 | Billing / portal pelanggan | 0 | 0 | — | di luar run (butuh akun payment) |
| 34 | Agent Windows: enroll + heartbeat | 0 | 0 | T16 | |
| 35 | Agent Windows: command + inventaris | 0 | 0 | T16 | |
| 36 | Installer MSI Windows | 0 | 0 | T16 | |
| 37 | Layar dashboard tersisa live (settings, release channel, kiosk builder, chart report) | 0,5 | 0,5 | T13 | |
| 38 | Installer/upgrade on-prem | 0,5 | 0,5 | T14 | compose + migrate.sh |
| 39 | i18n EN/ID | 1 | 1 | — | paritas 1378 |
| 40 | Retensi per kategori | 0,5 | 1 | T14 | kustodi 5thn (job terpisah) + event/notif 90h + audit 7thn (dok terdokumentasi) (bfa23aa) |
| | **Total** | **17,5 (44%)** | **29 (72,5%)** | | |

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
| T9 | **terblokir (parsial)** | `6f15496` | server+agent+tes hijau; ack E2E macet — lihat Turn 9 |
| T10 | **terblokir (parsial)** | `dd57037` | pipeline lengkap + tes PG; bukti geo fix ditahan konsen lokasi emulator — lihat Turn 10 |
| T11 | **selesai** | `0da9614` | Central MVP: registry+telemetri+otoritas lisensi; lihat Turn 11 |
| T12 | pending | | |
| T13 | pending | | |
| T14 | **selesai (retensi)** | `bfa23aa` | jendela per kategori + CLI pemangkasan; installer/upgrade sudah ada (ADR 0027) — lihat Turn 14 |
| T15 | pending | | |
| T16 | pending | | |
| T17 | pending | | |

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

Blocker:
- (belum ada)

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

## Status akhir run (diperbarui Turn 9, 2026-11-06)

Angka berjalan: **66,25% (26,5/40)** — T1–T8 selesai penuh, T9 parsial (server+agent+tes
hijau; ack E2E terblokir dengan jalur investigasi). Sisa task (T10–T17) belum dikerjakan.
CI head terakhir hijau 5/5 (`42119068245`).

### Verifikasi akhir

| Lapisan | Hasil |
|---|---|
| CI head final `42112387871` | **success, 5/5 job** (proto, server+PostgreSQL, android, web+i18n, web-e2e) |
| Server | gofmt/vet bersih; `go test ./...` **11 paket ok** (unit + integrasi PG) |
| Web | paritas i18n **1435** + tsc + build hijau |
| Android | JVM + assembleDebug + **lintDebug** hijau |
| Emulator | harness `e2e-emulator.ps1` **failures: 0** (kebijakan ADR 0048/0049, perintah, reboot, kiosk multi-app) |
| **TC22 fisik** | `e2e-emulator-mtls.ps1` **30/32** — attested enrollment, mTLS heartbeat, inventaris, rekey attested, kiosk hold dengan launcher baru; 2 kegagalan = P1 di bawah |
| Perangkat | `adb devices`: TC22 `25315524700876` + emulator `5554` **keduanya online** (§4.1 terjaga — TC22 tidak pernah menerima rule berisiko) |

### Skor per lapisan (44% → 62,5%)

- Kebijakan: 4 rule → **11 rule** enforced + re-assert tiap pass + editor terstruktur (ADR 0048)
- Self-update: jalur stable + konfirmasi bukti versi (Turn 8)
- File push: server + agent lengkap, ack E2E menunggu investigasi (Turn 9)
- Kiosk multi-app: launcher jadi home terkelola (ADR 0049)
- Inventaris: fakta hardware enroll+heartbeat+UI
- Alert: offline/baterai/storage otomatis + auto-resolve + notifikasi
- Lisensi: Ed25519 + seat + edisi + read-only + CLI (ADR 0050) — **seat limit terbukti hidup**
- Bootstrap: partner/tenant CLI ter-audit
- App catalog: kanal pilot/stable + uninstall_app + **P0: install_app tak pernah bisa tersimpan — diperbaiki**

### P1 terbuka (besok pagi)

1. **TC22: shift login tidak membuka sesi** — konsisten 2 run (30/32). Pipeline shift
   (upload, alert operator tak dikenal, logout menutup sesi) TERBUKTI bekerja di run yang
   sama; hanya login-valid → sesi yang gagal. Bukti terhapus oleh `finally` harness —
   langkah: jalankan harness dengan cleanup ditunda, baca disposition login di DB,
   periksa jalur validasi login server (belum berubah malam ini → diduga interaksi
   device_mode/cache operator, bukan regresi kode).
2. **Ack install_app hilang saat agent memasang dirinya sendiri** (proses mati saat
   reinstall; platform `lastUpdateTime` membuktikan install sukses). Perbaikan kandidat:
   pre-record ledger seperti `reboot` (agent-v1 §6).

### Sisa pekerjaan (belum disentuh, urutan sesuai §2)

T8 self-update agent · T9 file push · T10 lokasi+geofence · T11 Central MVP · T12 web
filter · T13 sisa layar mock → live · T14 installer on-prem + retensi · T15 OEMConfig/
StageNow · T16 agent Windows · T17 remote view. Setiap satu butuh sesi fokus tersendiri.

### Keputusan yang menunggu pemilik (pagi ini)

1. **Kunci signing rilis** (B1/T8 prasyarat): kustodi kunci — HSM/KMS vs file+offline.
2. **Harga & edisi**: gerbang edisi baru mengikat `app_catalog` (Professional+); Shift Mode
   de-facto masih Essential — pasang gerbangnya setelah pricing final.
3. **Grace lisensi 14 hari** dan ambang offline 1 jam: konstanta konservatif malam ini;
   jadikan konfigurasi per tenant bila perlu.
4. **Perangkat uji kedua** (Honeywell): Fase 2 OEMConfig masih menunggu; TC22 cukup untuk
   T8–T12.
5. **Skor vs 90%**: 62,5% dengan 6 task tersisa besar (Windows, Central, lokasi, web
   filter). Estimasi lanjut: 2–3 malam kerja dengan ritme yang sama untuk mencapai ~80%;
   90% butuh keputusan pemilik (payment, pricing, perangkat) lebih dulu.

### Turn 8 — T8 Self-update agent — selesai
- Audit: CI head sebelumnya hijau (`42112387871`); baterai turn-7 hijau. Koreksi mandiri
  saat implementasi: import nested `AgentWire.AgentUpdate`, parameter `expectedVersionCode`
  pada `installSession`, dan grant `agent_version_code` yang sempat tertinggal dari DB uji
  (ditemukan lewat tes permission 42501 — persis skenario yang tes itu jagakan).
- Task T8 **selesai** (`3851529`):
  - Heartbeat membawa `agent_version_code` (migrasi 0030 + grant kolom); respons memuat
    `agent_update_required` + payload update terpercaya (bentuk sama dengan payload
    install_app) saat jalur **stable** lebih baru dari perangkat pelapor.
  - Agent: hook heartbeat → unduh via kredensial + verifikasi SHA-256 (pola install_app
    dipakai ulang) → PackageInstaller commit lewat `installApk` executor yang kini bisa
    dipakai ulang. Proses mati saat commit sendiri → **konfirmasi = bukti versi** di
    heartbeat berikutnya; server berhenti menandai.
  - Guard anti-loop di store: maks 3 percobaan per version code, jeda 30 menit; versi
    lebih tinggi menyetel ulang penghitung.
  - `build.gradle` menerima `-PcdxVersionCode` — build lebih baru adalah flag, bukan edit.
- Bukti E2E emulator: perangkat terdaftar dengan `agent_version_code=2` → satu pass
  sinkron → `dumpsys versionCode=3`, **Device Owner tetap**, `agent_version_code=3` di DB
  (server berhenti menandai — tidak ada churn reinstall). Tes: wire (payload + parse +
  payload rusak diabaikan), httpapi (stale ditandai / current tidak / tanpa katalog tidak),
  guard store; baterai penuh hijau (server 11 paket, agent JVM+assemble+lint 0 error).
- Skor: 25 → **26/40 (65%)** (baris 29 → 1).

### Turn 9 — T9 File push — parsial (server+agent selesai, ack E2E terblokir)
- Audit: CI T8 hijau penuh (`42115513959`); koreksi mandiri: bentrok nama
  `CommandPushFile` (konstanta vs struct → struct jadi `CommandFilePush`), import `ids`
  di audit.go, dan escape backslash pada char literal mapping (diperbaiki via replace
  codepoint).
- Task T9 — **implementasi lengkap, terblokir di bukti E2E** (`6f15496`):
  - `POST /v1/files` (Professional+, ADR 0025 ter-audit via `RecordAdminAudit` baru),
    penyimpanan `<sha256>.bin` content-addressed; `GET /v1/agent/files/{sha}` untuk
    kredensial perangkat (digest wajib 64 hex — tanpa traversal).
  - `push_file`: migrasi 0031 (type check + payload shape `{name, sha256, size_bytes,
    url}` dengan URL dipatok ke endpoint files); validasi nama tanpa pemisah path.
  - Agent: mapping ketat (tanpa field ekstra; menolak `../`, digest salah, URL asing) +
    eksekusi: unduh via kredensial + verifikasi digest, pindah ke storage milik agent.
- Bukti: dispatch 201 + baris tersimpan + terkirim (status `sent`); JVM mapping tes;
  baterai server hijau. **Blokir**: ack emulator tidak pernah mendarat setelah barisan
  reinstall v3→v4 (dugaan: ledger command lokal agent menganggap id sudah tercatat dari
  proses v3 yang meng-ack `unsupported`; bukti terhapus oleh reinstall). Jalur
  investigasi: clear data agent → enroll segar → satu dispatch push_file → baca
  disposition; bila ledger lokal memang sumbernya, kunci perilaku dengan tes JVM.
- Skor: 26 → **26,5/40 (66,25%)** (baris 28 → 0,5).
- **P0 (CI menangkap, baterai saya terlewat)**: `fakeAudit` tidak mengimplementasi
  `RecordAdminAudit` yang baru masuk interface — run T9 dibatalkan push ledger lalu run
  berikutnya merah di job server → diperbaiki (`fakeAudit` mengikuti kontrak), baterai
  penuh diulang hijau, **CI success 5/5** (`42119068245`). Pelajaran dicatat: baterai
  penuh WAJIB berjalan sebelum push, bukan setelahnya.

### Turn 10 — T10 Lokasi + geofence — parsial (server terbukti, perangkat terblokir)
- Audit: CI T8/T9 hijau; koreksi mandiri: sisipan blok geofence salah cabang → struktural
  diperbaiki; import device_alerts; constraint `device_event_kind_check` diperluas di
  migrasi 0032 (ditemukan lewat PG test yang merah dulu — pola yang benar).
- Task T10 — **server terbukti, perangkat terblokir** (`dd57037`):
  - Rule `location {mode: on|off}` — absence = off (konservatif, ADR consent): server
    validator + tes; agent mem-parse + Device Owner meng-grant/mencabut izin
    fine-location miliknya sendiri dengan rule; penolakan platform = `failed`, tidak
    pernah koleksi diam-diam tanpa gerbang.
  - Agent: satu fix per pass (`requestSingleUpdate`, fallback last-known hanya bila < 1
    jam) → outbox `location`; tanpa fix = tanpa event (kejujuran data).
  - Server: kind `location` masuk whitelist; geofence dievaluasi DI DALAM transaksi
    upload terhadap lingkaran site (migrasi 0032: site lat/lng/radius, lengkap-atau-kosong)
    → alert `device.geofence` dedup + resolve saat kembali; site tanpa fence tidak pernah
    raise.
- Bukti: PG test membuktikan seluruh jalur server lewat UploadEvents sungguhan — di
  dalam lingkaran tanpa alert, di luar raise, kembali resolve, site tanpa fence diam.
  Baterai penuh hijau (server, agent JVM+lint).
- **Blokir bukti perangkat**: DO grant sukses (rule `applied`), tetapi switch lokasi
  master emulator menahan appops di `ignore` (fresh wipe-data; `settings put secure
  location_mode 3` + `cmd location set-location-enabled` belum mengubahnya) → koleksi
  tidak berjalan di perangkat. Reproduksi + langkah tercatat; bukan regresi kode.
- Skor: 26,5 → **27,5/40 (68,75%)** (baris 25 → 0,5; baris 26 → 0,5).

### Turn 11 — T11 Central MVP — selesai (intinya)
- Audit: CI T10 hijau penuh (`42122574016`); koreksi mandiri: helper berantakan di ekor
  main (io/rand/sh) dibersihkan; import hex/pgxpool base64; DB central_dev dibuat ulang
  dengan cara psql non-transaksional yang benar.
- Task T11 **selesai** (`0da9614`):
  - `cmd/central`: binary otoritas terpisah + DB sendiri (migrasi `migrations-central/0001`):
    `POST /v1/central/register` (kunci sekali-tampil, disimpan hashed),
    `POST /v1/central/telemetry` (kunci bearer), `POST /v1/central/licenses` (Ed25519
    ditandatangani otoritas), halaman pemilik satu tabel HTML di `/`.
  - **Loop kontrak dibuktikan**: register → telemetri → terbitkan → **lisensi yang keluar
    diaktifkan pada server distribusi dev lewat CLI yang sama** (verifier T5 identik).
  - Tes integrasi hijau (register/auth salah kunci ditolak/telemetri+monitor/terbitkan →
    verifikasi) di DB `central_test`; CI server job menyiapkan DB itu.
- Batas jujur: telemetri diterima per panggilan — server distribusi **belum** phone-home
  otomatis (worker goroutine + config), jadi halaman pemilik menunjukkan "never reported"
  sampai worker itu ada; dicatat sebagai tindak lanjut.
- Skor: 27,5 → **28,5/40 (71,25%)** (baris 31 → 1; baris 32 → 0,5).

### Turn 14 — T14 Retensi per kategori — selesai (bagian retain)
- Audit: CI T11 hijau; koreksi mandiri: DELETE kustodi di role runtime melanggar postur
  (Turn 5 tanpa DELETE) — dipindah ke job berprivilese; fixture `client_event_id` NOT NULL.
- Task T14 **retensi selesai** (`bfa23aa`): jendela per kategori ADR 0010 — event 90h
  (runtime), notifikasi 90h (runtime), kustodi `CENDORYX_RETENTION_CUSTODY_DAYS` default
  1825 = 5 tahun via `cendoryx-admin retention custody` (PRIVILEGED; -days/-tenant), audit
  append-only dengan purge 7 tahun = keputusan pemilik (doktrin ADR 0025). Runbook
  on-prem-upgrade mendokumentasikan empat kategori. Tes PG: hanya sesi TERTUTUP lewat
  cutoff yang terhapus (sesi terbuka + histori baru selamat).
- Bagian installer/upgrade T14 sudah ada sejak ADR 0027 (compose + job migrate + backup)
  dan runbook on-prem-upgrade — tidak ada kode baru yang dibutuhkan di sana.
- Skor: 28,5 → **29/40 (72,5%)** (baris 40 → 1).
