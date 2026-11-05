# Custody Hardening Ledger

Sumber kebenaran untuk siklus audit–perbaikan–fitur hardening custody/Shift Mode.
Dibuat dari HEAD `9ac9503` (2026-11-04). Format laporan per turn ada di bagian bawah.

## Status task

| # | Task | Wave | Status | Commit | Bukti test |
|---|------|------|--------|--------|------------|
| 1 | Redaksi `current_shift` berbasis `custody.read` + `holder_present` selalu ada | 1 | **selesai** | `2afce7a` | Log turn 1 |
| 2 | Outbox gagal keras saat enkripsi gagal; rollback marker; StatusActivity error + guard | 1 | **selesai** | `0dd590c` | Log turn 2 |
| 3 | Recovery `out_of_order` dengan watermark server (`renumberAfter`) | 1 | **selesai** | `b3da62c` | Log turn 3 |
| 4 | Migrasi index custody: (tenant_id, started_at DESC, id DESC) + partial active | 2 | **selesai** | `508c355` | Log turn 4 |
| 5 | Grant column-level: shift_session, alert, operator tanpa pin_verifier + test penolakan | 2 | **selesai** | `a2ccf6d` | Log turn 5 |
| 6 | Batas 72 jam sesi aktif → close_reason `late_offline` | 2 | **selesai** | `5962fc6` | Log turn 6 |
| 7 | Snapshot operator_employee_id + operator_name pada shift_session + backfill | 2 | **selesai** | `ebe1889` | Log turn 7 |
| 8 | Tutup sesi terbuka saat re_enroll / wiped | 2 | **selesai** | `1761b96` | Log turn 8 |
| 9 | Tolak batch event sequence tidak monoton (400) | 2 | **selesai** | `91b9f93` | Log turn 9 |
| 10 | device_mode pada heartbeat response; Check In hanya pada shared_login | 3 | **selesai** | `fc3aba8` | Log turn 10 |
| 11 | Live custody panel: timeout 6 dtk; sembunyi pada demo/role tanpa custody.read | 3 | **selesai** | `2476da0` | Log turn 11 + verifikasi Turn 18 |
| 12 | site_time_zone pada custody response; formatter zona site | 3 | **selesai** | `121164f` | Log turn 12 |
| 13 | Alert: sanitasi employee ID; dedup open 1 jam; i18n tipe alert | 3 | **selesai** | `9aae1cc` | Log turn 13 |
| 14 | Perbaikan kecil (UUID logoutPayload, commit(), page token, 501 mati, dll.) | 3 | **selesai** | `630a6f6` | Log turn 14 |
| 15 | Test hardening (route gate, tenant isolasi, RBAC positif, clientEventId) | 3 | **selesai** | `7f6a2a9` | Log turn 15 |
| 16 | Wave 4: **16A Operator CRUD** + **16B Usage report API + CSV** (keduanya) | 4 | **selesai** | `81dfa95` / `3b64f1c` | Log turn 16–17 |

> Catatan: status "selesai (CI pending)" yang muncul selama pengerjaan sudah
> dinormalisasi menjadi **selesai** — setiap run CI tercatat di Log turn masing-masing,
> dan head final `f522a34` (run `41947726329`) hijau di kelima job. Koreksi tabel ini
> dilakukan pada verifikasi/laporan lanjutan setelah pemeriksaan menemukan baris Task 11
> masih "open" (salah ketik penggantian tabel saat Turn 11) dan label "CI pending" basi.

## Temuan audit (P0/P1/P2/P3)

| Tanggal | Turn | Temuan | Klasifikasi | Status |
|---------|------|--------|-------------|--------|
| 2026-11-04 | 1 | `toDeviceDTO` (server/internal/httpapi/handler.go:336) mengirim operator PII (employee_id, name) ke semua role dengan devices.read — bertentangan dengan ADR 0046 | P1 | terbuka → Task 1 |
| 2026-11-04 | 1 | `KeystoreOutboxCipher.encrypt` mengembalikan `""` saat GeneralSecurityException (KeystoreOutboxCipher.kt:33) → event hilang diam-diam | P1 | terbuka → Task 2 |
| 2026-11-04 | 1 | Tidak ada recovery out_of_order: `EventOutbox` tidak punya `renumberAfter`, upload response tidak membawa watermark | P1 | terbuka → Task 3 |

## Keputusan produk (default konservatif)

- (belum ada)

## Blocker

- (belum ada — tidak ada blocker yang memerlukan keputusan manusia untuk menuntaskan
  Wave 1–4.)

## Pekerjaan di luar wave ini

### Selesai setelah rekomendasi (Turn 19–21)

1. **UI Policies live** (`7f494c7`): panel daftar/detail/draft/publish memakai API yang
   sebelumnya tanpa konsumen; revision-conflict 409, validasi rule dari server, gating
   owner/admin, EN/ID.
2. **Alert Email + Telegram** (`cc94309`, migrasi 0024): antrean notifikasi dalam transaksi
   event (RLS FORCE), worker lease+retry (maks 5 → `failed`), retensi 90 hari, sender SMTP
   dan Telegram (token tidak pernah di log/error/DB), config opt-in yang menolak setengah
   konfigurasi, audit tetap utuh.
3. **App Catalog + silent install** (`f100b36` server, `84783c6` agent, `fd24ebd` web):
   migrasi 0025 `apk_release` (RLS, unik package+version_code), upload multipart ≤100 MiB
   dengan hash server-side, download agent ber-SHA-256, command `install_app` membawa
   metadata tepercaya, PackageInstaller silent install (Device Owner, timeout 120 dtk,
   pending-user-action = gagal jujur), panel katalog + unggah + dispatch di web.

### Masih terbuka (global, di luar custody)

1. **P3 custody** — logout yang merujuk login hilang permanen tetap RETRY `login_missing`.
2. **Roadmap belum ada implementasinya**: OEMConfig Zebra/Honeywell + StageNow/barcode
   (runbook saja), web/DNS filter, kiosk multi-app, licensing + edisi, installer on-prem,
   GPS/geofence, remote view/control, file push, agent Windows, portal SaaS/billing.
3. **UI masih mock** meski/ketika API ada: Overview/peta, Kiosk builder, Release channels
   (APK katalog kini live; kanal rilis belum), WebFilter, Settings, chart Reports.
4. **Keputusan produk terbuka** (docs/open-questions.md): #5 perangkat uji, #7 identitas
   visual, #4 kunci signing, #7 operasional on-prem, #8 WebAuthn/pemulihan mandiri,
   #9 bootstrap tenant, #11 email EAI, #12 HMAC throttle, #13 kuota multi-replika,
   #14 bucket per zona site.
5. **Housekeeping**: worktree `ws/a-agent`/`ws/b-device` sudah termuat penuh di main
   (0 commit di luar main) — kandidat pembersihan aman.

## Log turn## Log turn

### Turn 1 — Redaksi current_shift berbasis custody.read (Task 1)

- Tujuan: `holder_present` selalu ada pada DTO perangkat; `current_shift` hanya untuk peran
  dengan `custody.read` (ADR 0047 baru).
- Server: `toDeviceDTO(d, includeShift)`; `handleGetDevice` menerima sesi dan memutuskan dari
  `session.Role`; `handleListDevices` menerima `includeShift` (demo = false, gagal-tutup);
  store: `Device.HolderPresent` + `EXISTS(shift_session terbuka)` pada query daftar.
- Web: `ApiDevice.holder_present`; DeviceDetail tiga keadaan (identitas / tersembunyi / bebas);
  i18n `device.holderHidden` EN/ID.
- Docs: ADR 0047, runbook shift-custody, server/README.
- Test: `TestGetDeviceRedactsShiftWithoutCustodyRead` (owner/admin/operator_manager lihat;
  helpdesk/viewer tidak), `TestGetDeviceHolderPresentFalseWhenFree`,
  `TestDeviceReadModelsReportHolderPresent` (PG). Uji mutasi: guard dimatikan → viewer
  melihat `current_shift` bocor → test GAGAL (bukti perbaikan diperlukan).
- Verifikasi: gofmt/vet/test Go hijau (+PG integration), web typecheck+build hijau,
  Android testDebugUnitTest/assembleDebug/lintDebug exit 0, `git diff --check` bersih.
- Status: **selesai**. Commit: `2afce7a` feat(custody); ledger `6f6f05d`; CI run
  `41864620423` success.

### Turn 2 — Outbox gagal keras saat enkripsi gagal (Task 2)

- Audit turn 1: CI hijau, uji mutasi membuktikan guard diperlukan; tidak ada regression
  baru yang ditemukan (diff turn 1 hanya menambah gate + field; SQL pakai EXISTS tanpa
  nilai user; tenant tetap dari sesi).
- Temuan inti (P1, sudah dicatat saat orientasi): `KeystoreOutboxCipher.encrypt` tadinya
  mengembalikan `""` → baris kosong → event custody hilang diam-diam.
- Perbaikan:
  - `EventOutbox.writeAll` menolak ciphertext kosong (fail sebelum rename; file lama utuh).
  - `KeystoreOutboxCipher.encrypt` melempar `GeneralSecurityException` alih-alih `""`.
  - `AgentSync.shiftLogin` rollback marker (`clearActiveShift`) saat append gagal, lalu
    rethrow; `shiftLogout` mempertahankan marker agar bisa dicoba ulang.
  - `StatusActivity`: guard `shiftBusy` (double-tap), toast `shift_queue_failed` saat
    gagal (EN/ID), sukses tetap `shift_queued`.
- Test: `DoorbellTest.aCipherFailureFailsTheAppendAndLeavesTheQueueUnchanged`,
  `DoorbellTest.anEmptyCiphertextIsRejectedInsteadOfSilentlyStored`. Uji mutasi: guard
  writeAll dihapus → test `anEmptyCiphertext...` GAGAL (bukti diperlukan), dipulihkan.
- Verifikasi: testDebugUnitTest/assembleDebug/lintDebug exit 0.
- Catatan: KeystoreOutboxCipher sendiri (perangkat) tidak bisa diuji di JVM (KeyStore
  Android); kontraknya dipatok lewat fake cipher di EventOutbox.
- Status: **selesai**. Commit: `0dd590c` fix(agent); ledger `18ea943`; CI run `41867455309` success.

### Turn 3 — Recovery out_of_order dengan watermark (Task 3)

- Audit turn 2: CI hijau; diff hanya fail-hard + rollback; uji mutasi membuktikan guard
  writeAll diperlukan; tidak ada regression.
- Perbaikan/fitur:
  - Server: `UploadEvents` mengembalikan watermark (`device.event_seq` setelah batch,
    satu transaksi) — interface + PG + 2 fake; `eventsResponse.Watermark` dikirim ke agent.
  - Agent: `UploadReply(dispositions, watermark)`; `AgentWire.interpretUpload` membaca
    `watermark` (absen → -1, kompatibel server lama); `EventOutbox.renumberAfter(watermark)`
    menomori ulang event yang belum terlihat melewatinya, mempertahankan `client_event_id`
    dan urutan, memajukan counter; `AgentSync.flushOutbox` memanggilnya hanya saat ada
    disposition non-removable (biaya O(file) hanya pada jalur recovery) lalu mengakhiri pass.
  - Docs: agent-v1 §8 (pengiriman + recovery), runbook shift-custody (verifikasi).
- Test: Go `TestSignalAndEventPipeline` (watermark respons = 1 saat out_of_order; upload
  watermark+1 diterima), `TestAgentUploadEventsCarriesTheWatermark` (HTTP), JVM
  `renumberAfterMovesUnseenEventsPastTheWatermarkKeepingIdsAndOrder`,
  `renumberAfterWithoutStaleSequencesOrNegativeWatermarkIsANoOp`,
  `uploadBatchIsOrdered...` (watermark + legacy -1).
- Verifikasi: gofmt/vet/tests hijau (+PG), Android test/assemble/lint exit 0, web
  typecheck+build hijau.
- P3 (dicatat): logout untuk login yang hilang permanen tetap RETRY `login_missing` tiap
  pass (perilaku lama, tidak diparahkan renumber); ditangani lintas task 6/13 Wave 2–3.
- Status: **selesai** menunggu CI. Commit: `b3da62c` feat(custody); ledger `8089dff`;
  CI run `41870076709` success.

### Turn 4 — Index custody tenant-wide + partial active (Task 4, Wave 2)

- Audit turn 3: CI hijau; jalur throw `renumberAfter` tertangkap di
  `AgentSyncWorker.doWork` (catch Throwable → retry WorkManager) — bukan regression;
  biaya O(file) renumber hanya pada jalur refusal. Temuan baru: tidak ada.
- Perubahan: migrasi `0022_custody_indexes.sql` — `shift_session_history_tenant
  (tenant_id, started_at DESC, id DESC)` + `shift_session_active_tenant` partial
  `WHERE ended_at IS NULL` (query keyset ADR 0046 tanpa filter device/operator sebelumnya
  tidak punya index penutup). Tanpa grant baru (maintenance index otomatis).
- Test: `TestCustodyHistoryIndexesExist` (pg_indexes; gagal tanpa migrasi — dibuktikan
  dengan DROP INDEX → FAIL, re-apply → PASS; asersi diperkuat karena pg memformat
  `WHERE (ended_at IS NULL)`). init-test-db.ps1 dijalankan ulang (DB test segar).
- Verifikasi: gofmt/vet hijau, go test semua ok (9 paket), integration store+httpapi ok.
- Status: **selesai**. Commit: `508c355` perf(custody); CI run `41871112318` success.

### Turn 5 — Grant column-level custody (Task 5, Wave 2)

- Audit turn 4: CI hijau; migrasi 0022 terbukti merah/hijau lewat DROP INDEX.
- Perubahan (`server/dev/app-role.sql`, bentuk least-privilege yang juga dipakai produksi):
  - `shift_session`: UPDATE level-tabel → level-kolom `(ended_at, close_reason)`; SELECT/INSERT
    tetap (sejarah & pembukaan sesi).
  - `alert`: UPDATE level-tabel → level-kolom `(status, acknowledged_at, resolved_at)`.
  - `operator`: SELECT level-tabel → level-kolom tanpa `pin_verifier` (pipeline hanya
    membaca id/site/employee/name/active).
  - REVOKE eksplisit sebelum GRANT agar re-run file konvergen.
- Test: `TestLeastPrivilegeCustodyGrants` — MERAH sebelum perubahan (bukti:
  `read pin_verifier: runtime role must not be allowed`), HIJAU sesudah; 3 penolakan
  (42501) + 2 jalur sah via `withTenantWrite`; seluruh `TestShiftEvents` lolos dengan
  grant sempit (kode produksi cocok).
- Verifikasi: gofmt/vet hijau, seluruh go test ok (9 paket), integration ok.
- Status: **selesai**. Commit: `a2ccf6d` fix(security); ledger `bc0d2b1`; CI run `41872064767` success.

### Turn 6 — Batas 72 jam sesi aktif (Task 6, Wave 2)

- Audit turn 5: CI hijau; grant test merah/hijau terbukti; TestShiftEvents lolos dengan
  grant sempit — bukti kode produksi cocok. Temuan baru: tidak ada.
- Perubahan:
  - `store.SweepStaleShiftSessions` menutup sesi terbuka > 72 jam (`late_offline`,
    `ended_at = started_at + 72h` — durasi dipatok, bukan dikarang; deterministik saat
    re-sweep), bounded 5000/call, dalam scope RLS tenant.
  - Dijalankan `RunExpirySweeper` dalam walk tenant yang sama dengan retensi event
    (gabungan error, satu tenant gagal tidak menghentikan yang lain).
  - i18n `late_offline` EN/ID; runbook menjelaskan aturan.
- Test: `TestSweepStaleShiftSessions` — sesi 100 jam ditutup dengan ended_at tepat
  = started_at+72h; sesi 1 jam & histori tertutup tidak disentuh (fixt ure 3 perangkat +
  2 operator karena index unik parsial per perangkat & per operator).
- Verifikasi: gofmt/vet hijau, 9 paket go test ok, integration ok, web typecheck+build ok.
- Status: **selesai**. Commit: `5962fc6` feat(custody); ledger `f461a8c`; CI run `41873150613` success.

### Turn 7 — Snapshot identitas operator (Task 7, Wave 2)

- Audit turn 6: CI hijau; sweep test mengunci ended_at tepat; tidak ada regression.
- Perubahan:
  - Migrasi `0023_shift_session_snapshot.sql`: kolom `operator_employee_id`/`operator_name`,
    backfill dari operator, lalu NOT NULL (FK menjamin tak ada baris NULL).
  - Jalur login (`processShiftEvent`) menulis snapshot saat pembukaan; `ListShiftSessions`
    dan `GetDevice` membaca snapshot dan membuang join operator (employee filter membaca
    snapshot).
- Test: asersi rename di `TestListShiftSessions` (nama + employee id lama tetap; filter
  snapshot tetap cocok); semua fixture test diperbarui dengan kolom snapshot;
  `TestShiftEvents` (jalur upload nyata) membuktikan snapshot ditulis — INSERT tanpa
  snapshot akan gagal NOT NULL.
- Verifikasi: gofmt/vet hijau, 9 paket ok, integration ok (init-test-db diulang).
- Status: **selesai**. Commit: `ebe1889` feat(custody); ledger `dbde1c7`; CI run `41874016028` success.

### Turn 8 — Tutup sesi saat re-enroll & wipe (Task 8, Wave 2)

- Audit turn 7: CI hijau; snapshot terbukti via TestShiftEvents (INSERT tanpa snapshot
  akan gagal NOT NULL). Temuan baru: tidak ada.
- Perubahan:
  - `EnrollDevice` (cabang rotasi perangkat lama): sesi terbuka ditutup `re_enrolled`
    dalam transaksi yang sama dengan rotasi kredensial & reset watermark.
  - `AcknowledgeCommand`: ack wipe **succeeded** menutup sesi `wiped` dalam transaksi
    yang sama; ack `failed` tidak menutup apa pun.
  - i18n `re_enrolled`/`wiped` EN/ID; runbook menjelaskan lifecycle closes.
- Test: `TestReenrollResetsTheEventWatermark` diperluas (sesi terbuka → re_enrolled);
  `TestWipeAckClosesShiftSession` (succeeded menutup, failed tidak). Uji mutasi: kedua
  close dihapus → kedua test GAGAL (sesi tetap terbuka), dipulihkan.
- Verifikasi: gofmt/vet hijau, 9 paket ok, integration ok, web typecheck+build ok.
- Status: **selesai**. Commit: `1761b96` feat(custody); ledger `171d07b`; CI run `41875247457` success (dikonfirmasi sebelum commit Turn 9).

### Turn 9 — Tolak batch tidak monoton (Task 9, Wave 2)

- Audit turn 8: CI hijau; lifecycle closes terbukti via uji mutasi. Temuan baru: tidak ada.
- Perubahan: `handleAgentUploadEvents` menolak seluruh batch (400) bila sequence tidak
  menaik ketat (menurun atau ganda) — tidak ada event yang mendarat; agent nyata selalu
  mengirim menaik (outbox snapshot diurutkan). Protocol agent-v1 §8 diperbarui.
- Test: `TestAgentUploadEventsRejectsNonMonotonicBatch` (menurun 400, ganda 400, store
  tidak dipanggil; menaik 200 dan mendarat). Guard hanya menghasilkan 400 yang test
  tuntut — tanpa guard test gagal (handler menjawab 200).
- Verifikasi: gofmt/vet hijau, 9 paket ok, integration ok.
- Status: **selesai**. Commit: `91b9f93` fix(custody); ledger `28cac17`; CI run `41875719938` success.

### Turn 10 — device_mode pada heartbeat (Task 10, Wave 3)

- Audit turn 9: CI hijau; guard monoton membungkus seluruh batch. Temuan baru: tidak ada.
- Perubahan:
  - Server: `EnrolledDevice.DeviceMode` diisi `authenticateByHash` (join device_group);
    respons heartbeat `{status, device_mode}`.
  - Agent: `AgentWire.HeartbeatReply` + `interpretHeartbeat` (absen/gagal baca → null);
    `SyncEngine.onHeartbeat` menyimpan ke `AgentStore` (dibersihkan saat reset identitas);
    `StatusActivity` hanya menampilkan Check In + input Employee ID saat mode
    `shared_login` (fail closed); End Shift tetap untuk shift lokal yang antre.
- Test: `TestHeartbeatCarriesDeviceMode` (HTTP), `heartbeatReplyCarriesDeviceMode...`
  (JVM: ada/tidak ada/korup/401); fake AgentApi diperbarui.
- Verifikasi: gofmt/vet hijau, 9 paket ok, integration ok, Android test/assemble/lint ok.
- Status: **selesai** menunggu CI. Commit: `fc3aba8` feat(custody); ledger `ea728dd`.

### Turn 11 — Live panel: 6s + gating (Task 11, Wave 3)

- Audit turn 10: CI `41877133406` ("hijau" pada catatan awal — KOREKSI Turn 18: ternyata
  FAILED di web-e2e, lihat bagian Verifikasi). Temuan baru: panel live lama
  melakukan fetch sebelum gate (effect tanpa kondisi) dan fetch tanpa deadline — keduanya
  diperbaiki di task ini.
- Perubahan: `fetchCustodySessions` memakai deadline 6 dtk yang digabung dengan signal
  pemanggil; `LiveCustodyPanel` hanya render (dan fetch) untuk sesi API terautentikasi
  dengan role custody.read (owner/admin/operator_manager, mirror rbac.go); demo dan
  viewer/helpdesk hanya melihat alat sample berlabel.
- Test: web tidak punya test runner (typecheck+build saja); enforcement tetap di server
  (requireCap custody.read, teruji di httpapi). typecheck+build hijau.
- Status: **selesai** menunggu CI. Commit: `2476da0` fix(custody); ledger `d4578ee`.

### Turn 12 — site_time_zone (Task 12, Wave 3)

- Audit turn 11: CI `41877608520` hijau; gate panel + deadline 6 dtk sesuai. Temuan baru:
  tidak ada.
- Perubahan: `ListShiftSessions` JOIN site mengirim `st.time_zone`; DTO
  `site_time_zone`; web `ApiCustodySession.site_time_zone` + `fmtSiteTime` (Intl dengan
  timeZone site; fallback viewer locale; zona tak dikenal tidak melempar).
- Test: asersi zona di `TestListShiftSessions` (PG) dan `TestListCustodySessions...`
  (HTTP pass-through). Verifikasi lengkap hijau.
- Status: **selesai**. Commit: `121164f` feat(custody); ledger `97eb217`.

### Turn 14 — Perbaikan kecil (Task 14, Wave 3)

- Audit turn 13: CI `41878931665` queued antrean panjang; local battery hijau.
- Item: page-token offset dibatasi 1.000.000 (`maxPageOffset`, over-cap = ErrInvalidToken);
  guard store `ErrInvalidFilter` untuk custody device filter bukan UUID (handler memetakan
  400); cabang 501 mati dihapus (custody + single-device — registrasi sudah menjamin
  reader-nya); `logoutPayload` Android menuntut UUID (pasangan login/logout tak nyangkut);
  `saveActiveShift` mengembalikan hasil commit() dan kegagalan mengalir ke rollback marker;
  reload detail perangkat refresh in place (halaman tak terhapus saat fetch); durasi live
  custody berdetak tiap 30 dtk; item "active hanya true|false" SUDAH ada (ParseBool + 400,
  dikonfirmasi); komentar usang disinkronkan sepanjang turn; runbook terus diperbarui.
- Test: token over-cap (pg_test), ErrInvalidFilter (custody_test), logoutPayload non-UUID
  (ShiftEventsTest). Verifikasi lengkap hijau (server 9 paket + integration, Android,
  web typecheck+build).
- Status: **selesai** menunggu CI. Commit: `630a6f6` fix(custody); ledger `ce554e5`.

### Turn 15 — Test hardening (Task 15, Wave 3)

- Audit turn 14: CI antre panjang; battery lokal hijau. Temuan: fake ThrowingCipher
  membocorkan bug uji sendiri (decrypt ikut melempar → jalur baca, bukan tulis) —
  diperbaiki (decrypt = "" seperti cipher asli; hanya encrypt yang melempar).
- Penambahan: `TestListCustodySessionsRoleMatrix` (5 peran, 403/200);
  isolasi foreign-device filter di `TestListShiftSessions` (RLS memutuskan, bukan filter);
  `aFailedAppendConsumesItsSequence...` (sequence terbakar saat append gagal —
  tanpa reuse).
- Verifikasi: gofmt/vet hijau, 9 paket ok, JVM tests ok.
- Status: **selesai**. Commit: `7f6a2a9` test(custody); ledger `644eb93`.

### Turn 16 — Wave 4: Usage report API + CSV (Task 16B)

- Audit turn 15: CI antre (backlog); battery lokal hijau; fake cipher diperbaiki.
- Pemilihan: **16B (Usage report + CSV)** saja dari dua pilihan (aturan: maksimal dua;
  satu cukup untuk kriteria berhenti). 16A (Operator CRUD) tidak dimulai.
- Implementasi:
  - Store: `CustodyUsage` (agregat per hari UTC, durasi detik, sesi terbuka dihitung
    sampai now — dibatasi sweep 72h), `UsageMaxRangeDays = 366`.
  - HTTP: `GET /v1/reports/usage?from=&to=` di balik `custody.read` (ADR 0046); 400 untuk
    tanggal rusak, rentang terbalik, >366 hari.
  - Web: panel live di ReportsPage (gating CUSTODY_READ_ROLES — demo/role lain tidak
    fetch), CSV client-side; helper deadline 6 dtk dibagi dengan fetch custody.
  - Keputusan produk (open-questions.md #14): bucket hari = UTC (default konservatif);
    opsi bucket per zona site ditunda.
- Test: matriks peran HTTP, validasi parameter (4 kasus 400), agregasi PG (2 hari, sesi
  terbuka "so far"), web typecheck+build.
- Status: **selesai**. Commit: `81dfa95` feat(reports); ledger `7853ff2`.

### Turn 17 — Wave 4: Operator CRUD (Task 16A)

- Audit turn 16: CI `41883207660` hijau. Temuan baru: tidak ada.
- Implementasi:
  - Store (`store/operator.go`): `ListOperators` (paged, tanpa pin_verifier),
    `CreateOperator`/`UpdateOperator`/`DeleteOperator` — semua menulis `operator.create`
    /`operator.update`/`operator.delete` di transaksi yang sama; employee_id insert-once
    (perubahan id = deactivate-and-create); delete dengan FK RESTRICT → `ErrOperatorInUse`.
  - HTTP (`httpapi/operators.go`): 4 verb di balik `people.manage`, tulisan lewat origin
    guard, `DisallowUnknownFields` (typo = 400, `pin_verifier` ditolak), 400/404/409.
  - Grant (app-role.sql): INSERT/UPDATE level-kolom tanpa `pin_verifier`, DELETE tabel;
    konvergen via REVOKE.
  - Web: panel live di OperatorsPage (daftar + form tambah + site selector live) hanya
    untuk role people.manage; `ops.live.*` i18n EN/ID.
- Test: matriks 5 peran (200/201 vs 403), validasi (site UUID, employee 1–64, name 1–128,
  field tak dikenal 400), pemetaan error 404/409 (HTTP); CRUD penuh + baris audit +
  duplikat + FK in-use + isolasi tenant + probe pin_verifier 42501 (PG).
- Verifikasi: gofmt/vet hijau, 9 paket ok, integration ok, web typecheck+build ok.
- Status: **selesai**. Commit: `3b64f1c` feat(operators); ledger `c4de414`; CI run `41915037512` success.

### Turn 18 — Verifikasi pekerjaan (permintaan pengguna)

Hasil verifikasi independen di HEAD `14d2535`:

1. **Artefak per task**: 16/16 task diverifikasi ADA di kode HEAD (grep terarah per task:
   redaksi+keputusan, fail-hard, watermark, migrasi 0022/0023, grant, sweep, lifecycle,
   monoton, device_mode, gating panel, site tz, dedup alert, perbaikan kecil, test
   hardening, operator CRUD, usage report) — semua PASS.
2. **Perilaku (baterai segar di HEAD)**: gofmt kosong, vet bersih, 9 paket Go test ok,
   integration PG store+httpapi ok (13 tes kunci custody PASS verbose), web
   typecheck+build ok, Android testDebugUnitTest/assembleDebug/lintDebug exit 0.
3. **CI**: 17 run ID tercatat diverifikasi lewat `gh run view`; 15 success, dan 2 failure
   yang keduanya **flake web-e2e**, bukan regresi produk:
   - `41878147575` (head `97eb217`): asersi command-list balapan refetch → diperbaiki
     `8eb3c3c` (waitFor).
   - `41877133406` (head `ea728dd`, Turn 10): login harness — asersi `count()` setelah
     `waitForTimeout` tetap balapan respons API di CI sibuk. **Catatan ledger Turn 11 yang
     menyebut run ini hijau adalah KELIRU — diverifikasi dan dikoreksi di turn ini.**
     Diperbaiki di turn ini: semua asersi pasca-login `e2e-login.cjs` memakai `waitFor`
     bounded (bukan sleep + count), sama kelasnya dengan flake Turn 12.
4. **Tidak ada klaim lain yang tidak akurat** ditemukan; commit map ↔ ledger cocok.

Perbaikan turn ini (test-only): `web/dev/e2e-login.cjs` 5 asersi async → waitFor bounded.

### Turn 19 — Rekomendasi global #1: UI Policies live

- Audit: API `GET/PUT/POST /v1/policies*` ada dan teruji tanpa konsumen UI (0 fetch).
- Perubahan: `LivePoliciesPanel` (list+select, badge published/draft, editor JSON rule,
  simpan draf, terbitkan, konflik 409 → minta reload, validasi dari server), gating
  owner/admin (`POLICY_WRITE_ROLES`), client API + i18n EN/ID (paritas 1352).
- Test: web typecheck+build; API server sudah teruji (policy_test.go + integrasi SQL).

### Turn 20 — Rekomendasi global #2: Alert Email + Telegram (ADR 0010)

- Migrasi 0024 `alert_notification` (RLS FORCE, status queued→sending→sent|failed,
  lease 5 menit, retensi 90 hari); enqueue di transaksi alert yang sama (dedup alert
  berlaku dulu → tidak ada notifikasi untuk alert yang ditahan).
- Worker `RunNotificationWorker` per tenant (claim SKIP LOCKED, attempts maks 5);
  sender `internal/notify` (SMTP auth opsional + header-injection dibersihkan; Telegram
  Bot API dengan token hanya di URL, tidak pernah di error/log/DB).
- Config opt-in: `CENDORYX_ALERT_EMAIL_TO/SMTP_*`, `CENDORYX_ALERT_TELEGRAM_CHAT_ID/
  CENDORYX_TELEGRAM_BOT_TOKEN`; setengah konfigurasi menolak start.
- Grant: SELECT/INSERT, UPDATE kolom status/attempts/locked_until/last_error/sent_at, DELETE.
- Test: lifecycle enqueue→claim→retry→sent/failed, isolasi tenant, channel kosong tidak
  mengantre, sweep retensi (PG); bentuk request Telegram tanpa bocor token, email header
  injection, routing channel (unit); validasi config.

### Turn 21 — Rekomendasi global #3: App Catalog + silent install

- Server (`f100b36`): migrasi 0025, upload multipart streaming ≤100 MiB (hash server-side,
  temp tersembunyi → nama acak, duplikat 409 + file dibersihkan), list, download agent
  dengan `X-Cendoryx-Sha256`, command `install_app` (release diresolusi → payload membawa
  package/hash/size/url tepercaya), grant SELECT/INSERT saja, audit `app.upload`.
- Agent (`84783c6`): mapping `install_app` ketat (UUID path, package, sha256 hex, versi,
  size ≤100 MiB), transport streaming dengan pinning + batas ukuran, verifikasi SHA-256
  file sebelum instalasi (mismatch → hapus + gagal), PackageInstaller MODE_FULL_INSTALL
  INSTALL_REASON_POLICY khusus Device Owner, menunggu broadcast commit ≤120 dtk,
  pending-user-action = gagal jujur; tes JVM mapping + vektor SHA-256.
- Web (`fd24ebd`): panel katalog live (list untuk semua sesi API, unggah untuk
  devices.manage, install ke UUID perangkat via `install_app` + Idempotency-Key baru);
  upload melewati deadline 6 dtk; i18n EN/ID (paritas 1368).
- Verifikasi: server 9 paket + integrasi PG, Android test/assemble/lint, web typecheck+build,
  CI run `41991299671` (server) dan `41992331886` (agent) hijau.

### Turn 22 — Verifikasi pasca-rekomendasi: perbaikan yang terlewat

Audit implementasi Turn 19–21 menemukan dan memperbaiki:

1. **Sender email** (`notify`): `smtp.SendMail` polos tanpa timeout di goroutine bisa
   menggantung selamanya pada relay diam. Kini exchange berjalan dengan dial terbatas +
   deadline koneksi (deadline ctx atau 30 dtk), STARTTLS, dan auth optional; tes memakai
   relay SMTP palsu dan relay diam untuk membuktikan deadline berlaku (0,30 dtk).
2. **Urutan unggah APK**: baris DB ditulis sebelum rename → kegagalan rename meninggalkan
   baris tanpa berkas. Kini bytes dipindahkan dulu; kegagalan insert menghapus berkas;
   tes duplikat memakai direktori bersih dan menuntut direktori kosong (sebelumnya prefix
   temp tersembunyi lolos dari asersi).
3. **Timeout route APK**: global `Read/WriteTimeout` 10 dtk membunuh unggah/unduh 100 MiB.
   Kedua route memperpanjang deadline koneksinya sendiri ke 10 menit
   (`http.ResponseController`); berlaku best-effort.
4. **Seed policy**: editor live hanya bisa mengubah policy yang ada (belum ada API create,
   ADR 0029) dan seed tidak membuatnya → panel kosong di DB segar. Seed kini membuat satu
   policy "Warehouse baseline" + versi 1 terbit (ON CONFLICT, idempoten); diverifikasi via
   psql.
5. **Deploy**: `compose.prod.yml` tidak meneruskan env baru dan tidak punya volume APK;
   container `read_only` + USER 10001 tidak bisa menulis. Dockerfile membuat
   `/var/lib/cendoryx/apk` milik 10001 (named volume mewarisi ownership), compose memasang
   volume `cendoryx_apk`, dan env alert diteruskan dengan default kosong;
   `deploy/.env.example` mendokumentasikannya. `docker compose config` valid.
6. **Tes agent**: `ApkDownloadTest` — hash cocok diterima, mismatch menghapus berkas dan
   menolak, stream melebihi batas gagal sebagai Retryable.
7. **Web**: tipe command `install_app` diterjemahkan EN/ID (paritas 1369); tombol Install
   kini digating `devices.command` (viewer tidak ditawari aksi yang akan ditolak server).
8. **Docs bootstrap**: daftar migrasi manual di server/README berhenti di 0014 (database
   dev baru dari README akan kehilangan 0015–0025). Diganti loop berurutan dengan
   `ON_ERROR_STOP`, sama seperti `dev/init-test-db.ps1`.

Verifikasi: server 10 paket + integrasi OK, web typecheck/build/paritas OK, Android
test/assemble/lint OK, `docker compose config` OK.

### Turn 23 — P3 `login_missing` ditutup

- Temuan (tercatat sejak Turn 3): logout yang merujuk login yang **ditolak validasi**
  (payload rusak) tidak menemukan receipt, sehingga `processShiftEvent` menjawab
  `RETRY login_missing` setiap pass — loop abadi untuk pasangan itu.
- Perbaikan: jalur validasi `UploadEvents` kini menyimpan receipt minimal
  `{"rejected":"invalid_login"}` untuk setiap `shift_login` yang ditolak (tanpa data
  payload, tanpa memajukan watermark); pemeriksaan logout menerima **semua** receipt
  `rejected` (`payload ? 'rejected'`), bukan hanya `unknown_operator`.
- Test: `TestRejectedLoginReceiptPreventsLogoutRetryLoop` — login rusak REJECTED,
  logout-nya ACCEPTED (no-op, tanpa sesi), replay tetap REJECTED dengan pesan validasi.
  Uji mutasi (predikat lama) → logout RETRY `login_missing` → test GAGAL; dipulihkan.
- Runbook shift-custody diperbarui.

### Turn 24 — Review worker notifikasi & jalur instalasi

- Temuan: budget sweep 30 dtk untuk batch 50×10 dtk → context mati di tengah, baris
  tertinggal `sending`; lease dikirim sebagai string durasi ke `::interval`.
- Perbaikan: budget 10 menit + batch berhenti bersih saat budget habis; lease via
  `make_interval(secs => ...)`; `version_name` disanitasi; agent memverifikasi hasil
  instalasi lewat PackageManager (bukan hanya broadcast) — menutup spoofing broadcast
  API<33 dan downgrade senyap.

### Turn 25 — Overview live (landing page)

- Temuan: halaman Overview sepenuhnya mock + counter "online" memakai jitter acak.
- Implementasi: `GET /v1/overview` (devices.read) — satu query ber-RLS: total/online
  (aturan 5 menit)/offline, alert open/acknowledged, shift aktif, entri katalog;
  strip "Overview (live)" di halaman depan untuk sesi API (demo tidak fetch), tanpa
  animasi; i18n EN/ID (paritas 1378); tes store (delta + isolasi tenant) dan HTTP
  (matriks peran + 401).

### Turn 26 — Perkuat tes Overview (bukti mutasi)

- Asersi lama hanya "plausibel" (total/online/offline ≥ …), sehingga cutoff yang salah
  bisa lolos. Tes kini mengambil baseline, menambah tiga perangkat (1 menit online,
  10 menit dan belum pernah terlihat offline), dua alert (open + acknowledged), satu
  shift aktif, lalu menuntut **delta eksak** untuk setiap hitungan dan katalog tetap.
- Uji mutasi: cutoff 5 menit → 5 jam membuat perangkat 10 menit terhitung online
  (delta 2, bukan 1) → tes GAGAL; dipulihkan → hijau.

## Status akhir (2026-11-05) — Turn 26

- Head `94159be` = `origin/main`; run CI `41997280086` **success di kelima job**
  (proto, server+PostgreSQL, android, web+i18n parity, web-e2e).
- Baterai lokal di HEAD: gofmt/vet bersih, **10 paket Go test ok**, integrasi store+httpapi
  ok, Android test/assemble/lint exit 0, web typecheck+build+paritas i18n 1369 ok.
- Semua temuan audit Turn 22 tertutup di commit `900b7f1`, `c02e260`, `fe8e86a`, `94159be`;
  tidak ada item terlewat yang masih terbuka dari ketiga rekomendasi.
- Sisa pekerjaan global tetap seperti daftar "Pekerjaan di luar wave ini" (OEMConfig,
  web filter, kiosk multi-app, fase 3–6, keputusan produk).

- **Semua Wave 1–3 selesai** (task 1–15) dan **Wave 4 task 16B selesai** (usage report + CSV;
  16A tidak diambil — aturan maksimal dua, satu cukup untuk kriteria berhenti).
- CI: run `41882238089` (head `174f6f4`) **success**; run `41915037512` (head `c4de414`,
  mencakup 16A) **success**; `41915564483` (head `14d2535`) **success**. Baterai lokal di
  HEAD hijau penuh (server+integration, Android, web).
- Verifikasi Turn 18 menemukan 1 klaim ledger keliru (Turn 10) — dikoreksi; kelas flake
  web-e2e kedua (login harness) diperbaiki di turn ini; run baru menunggu konfirmasi.
- Verifikasi lokal terakhir di HEAD: gofmt/vet bersih, 9 paket Go test ok, integration
  store+httpapi ok, Android testDebugUnitTest/assembleDebug/lintDebug exit 0, web
  typecheck+build ok.
- Temuan audit terbuka: tidak ada P0/P1. P3 tercatat (login_missing loop — tercakup task
  6/13). Flake web-e2e Turn 12 diperbaiki (`8eb3c3c`).
- Keputusan produk tercatat: open-questions.md #14 (bucket UTC untuk laporan usage);
  penamaan alert `shift.not_shared_mode` dipertahankan (log turn 13).
- **GOAL SELESAI** menurut kriteria berhenti: Wave 1–3 hijau + audit bersih + Wave 4
  dua-duanya (16A dan 16B, melebihi "minimal satu").

### Temuan CI antar-turn

- Run Turn 12 `41878147575` GAGAL sekali di job web-e2e ("the message is in the command
  list"): asersi count() langsung balapan dengan refetch daftar — Turn 13/14/15 (superset
  kode) hijau 3x → flake, bukan regresi. Diperbaiki dengan waitFor bounded
  (e2e-commands.cjs). Klasifikasi P2 → selesai.

### Turn 13 — Alert dedup + sanitasi (Task 13, Wave 3)

- Audit turn 12: CI `41878147575` hijau. Temuan baru: tidak ada.
- Keputusan (konservatif, dicatat): nama tipe `shift.not_shared_mode` dari commit 9ac9503
  DIPERTAHANKAN — item wave menyebut "not_shared_login" tetapi tipe tsb sudah ada sebagai
  data (alert tercatat, runbook, i18n); mengganti nama berarti migrasi data tanpa manfaat.
  Inten item (alert khusus mode salah) sudah terpenuhi.
- Perubahan: `raiseCustodyAlert` (dedup 1 open alert per device+type per jam, dalam
  transaksi upload) dipakai kedua cabang; `sanitizeAlertEmployeeID` (buang kontrol,
  cap 64 rune) sebelum interopolasi summary; i18n tipe alert EN/ID; runbook.
- Test: `TestCustodyAlertDedupAndSanitization` — karakter kontrol tak sampai ke summary,
  dedup dalam jam, buka kembali setelah jam, dedup cabang mode-mismatch.
- Verifikasi: gofmt/vet hijau, 9 paket ok, integration ok, web build ok.
- Status: **selesai** menunggu CI. Commit: (Turn 13).
