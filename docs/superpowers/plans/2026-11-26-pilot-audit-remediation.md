# Pilot Audit Remediation Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Perbaiki lima temuan audit tanpa mengubah kontrak agen atau menyatakan pilot lulus berdasarkan bukti yang belum lengkap.

**Architecture:** Pisahkan lifecycle perintah server, ketahanan ACK Android, dan laporan pilot menjadi perubahan yang bisa diuji sendiri. Laporan reset membaca agregat insiden tenant dan konfirmasi review periode; pencatatan manual menyediakan data, dashboard menghitung gerbang otomatis.

**Tech Stack:** Go, pgx/PostgreSQL RLS, Kotlin/Android SharedPreferences, React/TypeScript, Playwright.

**Spec:** `docs/superpowers/specs/2026-11-26-pilot-audit-remediation-design.md`

## Global Constraints

- Pertahankan batas tenant, riwayat perintah, dan retry dalam enrollment yang sama. Jangan menjanjikan penarikan tindakan yang sudah diterima perangkat.
- Pertahankan kontrak khusus wipe/reboot; tidak ada jaminan tepat sekali antara efek platform dan penyimpanan hasil. Uji Android dengan JDK 17 dan SDK.
- Remote: nol sampel `pending`, di bawah 90% tidak lulus, mulai 90% memenuhi kriteria remote.
- Periode: status dan ekspor hanya untuk respons sukses yang cocok dengan input; nama CSV mengikuti tanggal respons.
- Reset: `warn` jika ≥1 insiden bug agen, `pending` jika belum ditinjau atau ada insiden belum diklasifikasi, `pass` hanya untuk nol insiden setelah review lengkap. Tidak ada modul tiket umum, redesign, atau optimasi bundle.

## Review Focus

- Dispatch bersamaan dengan retire: tidak ada perintah tertinggal yang bisa masuk setelah cleanup (Task 1).
- Disk menolak penulisan ledger: jangan ACK hasil yang belum tersimpan atau mengulang efek selama hasil masih ada di memori (Task 2).
- Respons sukses lama selesai setelah respons baru: tidak menimpa kartu/CSV baru (Task 4).
- Waktu insiden dikoreksi melewati batas tanggal: review periode asal dan tujuan menjadi tidak berlaku (Task 5).
- Catatan review sukses dari tenant lain atau zona waktu sebelumnya tidak meluluskan periode aktif (Task 5).

---

### Task 1: Akhiri kelayakan perintah saat pergantian enrollment

**Files:** Create `server/migrations/0053_cancel_sent_commands.sql`; modify `server/internal/store/{command,agent,device_retire,enroll}.go`; test `server/internal/store/device_retire_test.go` dan `server/internal/store/agent_test.go`.

**Interfaces:** `endEnrollmentCommands(ctx context.Context, tx pgx.Tx, deviceID string, now time.Time) (int64, error)` di `command.go`; panggil dari `RetireDevice`, cabang rotasi di `EnrollDevice`, dan `reactivateDevice`. Kontrak HTTP tidak berubah.

- [ ] Tambah `TestEnrollmentBoundaryCancelsPendingCommands`: seed `queued`, `sent`, `acknowledged`, dan `succeeded`; setelah retire + reaktivasi, maju lebih dari `ClaimLease` tapi kurang dari `CommandTTL`. Tegaskan `len(oldClaims) == 0`, status sukses tetap, `sent_at` lama utuh, ACK lama tidak mengubah status, dan dispatch dengan key baru sukses. Ulangi untuk re-enrollment tanpa retire. Tambah subtes dengan dua transaksi untuk dispatch yang menunggu saat retire memegang lock perangkat; dispatch setelah retire harus ditolak.
- [ ] Jalankan dari `server/` dengan URL DB uji terisolasi: `go test ./internal/store -run 'TestEnrollmentBoundaryCancelsPendingCommands' -count=1 -v`. Harus gagal pada perintah lama yang masih dapat diklaim, bukan `SKIP`.
- [ ] Longgarkan hanya cabang `cancelled` pada `command_lifecycle_check` agar menyimpan timestamp pengiriman/ACK yang sudah ada, dengan `cancelled_at` terisi dan `finished_at` kosong. Helper mengakhiri `queued`, `sent`, `acknowledged`, membersihkan payload `reset_password` seperti aturan lama, dan mempertahankan hasil audit retire. Ambil row lock perangkat sebelum command rows di dispatch dan claim; tolak perangkat retired pada claim. Dengan urutan lock perangkat lalu command, perubahan lifecycle tidak bisa disalip dispatch. Jangan ubah semantik endpoint pembatalan admin yang hanya berlaku untuk `queued`.
- [ ] Terapkan migrasi di DB uji, ulangi tes fokus, lalu `go test ./internal/store ./internal/httpapi -count=1` (tanpa `SKIP` pada integrasi yang relevan).

### Task 2: Persist hasil Android sebelum ACK

**Files:** Modify `agent-android/app/src/main/java/id/cendoryx/agent/{core/SyncEngine.kt,core/AckLedger.kt,store/AgentStore.kt,sync/AgentSync.kt}`; test `agent-android/app/src/test/java/id/cendoryx/agent/core/SyncEngineTest.kt`.

**Interfaces:** `AgentStore.saveAckLedger(ledger: AckLedger): Boolean`; `SyncEngine` memakai `onLedgerChanged: () -> Boolean = { true }`. Simpan hasil `AckOutcome`, termasuk alasan gagal yang dibatasi seperti ACK saat ini; baca snapshot lama `id -> string` dengan alasan `null`.

- [ ] Tambah tes `retryableAckThenRestartReplaysResultWithoutExecution`. Jalankan perintah palsu yang menghasilkan kegagalan beralasan, habiskan retry ACK, bangun engine baru dari snapshot tersimpan dan redeliver. Tegaskan `executorCalls == 1`, ACK kedua mengandung hasil dan alasan yang sama. Tambah `ledgerWriteFailureDoesNotAckOrRepeatInSameEngine`: penulisan gagal menghasilkan `RETRY_LATER` dan nol ACK; redelivery pada engine yang sama mencoba simpan ulang sebelum ACK, bukan mengeksekusi ulang. Pertahankan tes urutan wipe dan reboot.
- [ ] Dari `agent-android/` jalankan `./gradlew testDebugUnitTest --tests '*SyncEngineTest'` (`.\gradlew.bat` di Windows). Harus gagal pada perilaku atau kontrak ledger baru sebelum implementasi.
- [ ] Simpan hasil perintah biasa sebelum ACK dengan `SharedPreferences.Editor.commit()`; jangan mengirim ACK sampai penyimpanan berhasil. Jaga hasil baru di memori jika gagal tulis dan jangan menyatakannya persisten. Baca snapshot lama, simpan snapshot baru dengan hasil dan alasan, dan pertahankan jalur ACK-sebelum-wipe serta pencatatan pra-reboot; jangan lanjut reboot bila pencatatan pra-reboot gagal. Jangan mengubah protokol HTTP atau menambah retry otomatis untuk efek platform.
- [ ] Jalankan `./gradlew testDebugUnitTest lintDebug assembleDebug` dengan JDK 17 + Android SDK. Tes harus lulus dengan executor palsu; jangan uji wipe/reboot pada perangkat operasional.

### Task 3: Terapkan ambang remote di gerbang pilot

**Files:** Modify `web/src/pages/reports/ReportsPage.tsx`; create `web/dev/e2e-pilot-gate.cjs` (fixture respons browser, suite juga dipakai Task 4/5).

**Interfaces:** `LivePilotPanel` mempertahankan endpoint dan test ID yang ada. Tambahkan `data-testid="pilot-gate-status"` pada badge keseluruhan untuk assertion eksplisit.

- [ ] Buat tiga skenario dengan fixture metrik lain lolos dan restore dicentang. Assert `remote_total=0` dan persentase `null` tidak `Pass`; `89.9` tidak `Pass`; `90` menampilkan `Pass`. Gunakan sesi uji dan respons `page.route` khusus pilot; jangan gunakan akun produksi.
- [ ] Jalankan dari `web/`: `node dev/e2e-pilot-gate.cjs` terhadap dashboard uji lokal; kasus nol sampel harus gagal sebelum patch.
- [ ] Ganti predikat keseluruhan menjadi `remoteSt === 'pass'`. Pertahankan status kartu `pending` ketika tidak ada sampel.
- [ ] Ulangi E2E dan `npm run build`; semua assertion dan build harus lulus.

### Task 4: Ikat kartu, gerbang, dan CSV ke respons aktif

**Files:** Modify `web/src/pages/reports/ReportsPage.tsx` dan `web/dev/e2e-pilot-gate.cjs`.

**Interfaces:** `type PilotReportState = { key: string; status: 'loading' | 'error' } | { key: string; status: 'ready'; data: ApiPilotReport }`; hanya status `ready` dengan key periode aktif yang boleh dirender atau diekspor.

- [ ] Tambah skenario `latestPeriodOwnsReportAndCsv`: tahan respons periode A, selesaikan B, lalu lepaskan A; assert kartu tetap B. Saat mengganti ke C dan respons gagal, assert tombol ekspor nonaktif dan status lama tidak tampil. Setelah B sukses, assert nama unduhan `pilot-report-<from B>_<to B>.csv` dan kolom tanggal CSV sama dengan respons B.
- [ ] Jalankan `node dev/e2e-pilot-gate.cjs`; assertion data lama harus gagal sebelum patch.
- [ ] Pakai satu jalur fetch untuk reload dan edit tanggal. Batalkan request sebelumnya dan abaikan hasil yang bukan request terbaru, termasuk `finally`; gunakan periode dan identitas sesi/tenant sebagai batas state. Respons dengan tanggal tidak cocok tidak menjadi `ready`. Reset centang restore saat periode atau sesi berubah; nama file dari data respons.
- [ ] Ulangi E2E dan `npm run build`.

### Task 5: Hitung reset per insiden dan review periode

**Files:** Create `server/migrations/0054_pilot_reset_incidents.sql`, `server/internal/store/pilot_resets.go`, `server/internal/store/pilot_resets_test.go`, `server/internal/httpapi/pilot_resets.go`, `server/internal/httpapi/pilot_resets_test.go`, `web/src/pages/reports/PilotResetsPanel.tsx`. Modify `server/dev/app-role.sql`, `server/internal/store/pilot_report{,_test}.go`, `server/internal/httpapi/pilot_report.go`, `web/src/lib/api.ts`, `web/src/pages/reports/ReportsPage.tsx`, `web/src/i18n/{en,id}.ts`, `web/dev/e2e-pilot-gate.cjs`, dan `docs/runbooks/pilot-operations.md`.

**Interfaces:** `PilotResetStore` di `pilot_resets.go`: `ListPilotResets(ctx context.Context, tenantID string, from, to time.Time) ([]PilotResetIncident, error)`; `SavePilotReset(ctx context.Context, tenantID string, in PilotResetIncident, actor AuditActor, now time.Time) (PilotResetIncident, error)`; `ReviewPilotResets(ctx context.Context, tenantID string, from, to time.Time, actor AuditActor, now time.Time) error`. `PilotResetIncident`: `ID`, `DeviceID`, `Classification`, `TicketRef` string; `OccurredAt time.Time`. Klasifikasi wire `agent_bug`, `not_agent_bug`, `unclassified`. `GET /v1/reports/pilot` tetap memakai `manual_resets` (jumlah insiden `agent_bug`); tambah `manual_reset_status: 'pending' | 'warn' | 'pass'` dan `unclassified_resets: number`.

- [ ] Tambah `TestPilotResetReviewAndClassification`: histori tanpa review `pending`; `not_agent_bug` dan aktivitas rutin tidak menambah `manual_resets`; halaman laporan agregat tidak berisi detail insiden. Simpan ulang UUID insiden yang sama dan assert hitungan `1`, status `warn`. Klasifikasi `unclassified` membuat `pending` walau sudah review. Setelah klasifikasi nonbug dan review baru, assert `pass` dengan hitungan `0`. Pindahkan insiden melewati tengah malam zona tenant; assert review kedua rentang terdampak tidak berlaku. Ubah zona atau tenant; review dari konteks lama tidak berlaku. Uji API untuk peran tanpa izin tulis, kepemilikan perangkat lintas tenant, retry `PUT` dan masukan tidak valid. Tambah E2E bahwa `pending` mencegah lulus dan alur input–review memperbarui kartu.
- [ ] Dari `server/`, jalankan `go test ./internal/store ./internal/httpapi -run 'PilotReset|PilotReport' -count=1 -v` dengan DB terisolasi; harus gagal sebelum kontrak tersedia. Setelah perubahan API, jalankan `node dev/e2e-pilot-gate.cjs` dari `web/` sebelum menambah UI baru; skenario input–review harus gagal.
- [ ] Buat tabel insiden dengan PK `(tenant_id, id)` dan FK perangkat dalam tenant; simpan waktu kejadian, klasifikasi, referensi tiket opsional, dan audit perubahan dengan `AuditActor`. Buat tabel review dengan PK `(tenant_id, from_day, to_day, time_zone)` serta waktu dan aktor pemeriksa. Terapkan RLS dan grant runtime sesuai pola tabel tenant. Gunakan lock transaksi per tenant khusus workflow reset agar perubahan dan review tidak berpacu. Pada perubahan nyata, invalidasi review yang mencakup waktu kejadian lama atau baru menurut zona yang tersimpan pada masing-masing review, lalu audit dalam transaksi yang sama; PUT identik tidak menghapus konfirmasi. Hitung reset dan cek review dari snapshot SQL yang sama. Prioritas status: `warn`, lalu `pending`, lalu `pass`.
- [ ] Daftarkan `GET /v1/reports/pilot/resets?from=&to=`, `PUT /v1/reports/pilot/resets/{id}` (body `device_id`, `occurred_at`, `classification`, `ticket_ref`), `PUT /v1/reports/pilot/resets/review?from=&to=`. Pakai capability `devices.retire` untuk detail/input/review, write-origin untuk PUT, range validator laporan yang sama, dan tenant dari sesi. Validasi UUID, timestamp RFC3339 tidak di masa depan, klasifikasi enum, referensi maksimal 128 karakter; review menolak periode yang berakhir setelah hari ini menurut zona laporan. Jangan impor tindakan audit lama sebagai insiden terklasifikasi.
- [ ] Tambah panel ringkas untuk petugas: pilih perangkat, waktu dan penyebab, ID tiket opsional, daftar insiden periode, edit klasifikasi dan konfirmasi review. Server tetap sumber status; sesudah mutasi, muat ulang periode. Kartu dan CSV memakai `manual_reset_status` dari API, dengan CSV juga mencantumkan `unclassified_resets`. Server lama tanpa status diperlakukan `pending`. Perbarui SOP pengisian satu insiden per pemulihan, klasifikasi, dan review periode.
- [ ] Terapkan migrasi ke DB uji. Ulangi tes fokus, `go test ./... -count=1` dari `server/`, `node dev/check-i18n.mjs && npm run build`, dan `node dev/e2e-pilot-gate.cjs` dari `web/`; tidak ada skip tes DB terkait.

### Verifikasi rilis dan urutan eksekusi

- [ ] Jalankan Task 1 dan 2 dahulu; Task 3 dan 4 boleh menyusul independen dari migrasi insiden; Task 5 memakai gerbang dari keduanya. Jika server insiden belum tersedia, jangan gunakan hitungan tindakan lama sebagai bukti nol reset.
- [ ] Di staging: terapkan migrasi sebelum deploy server baru; deploy dashboard dan agen setelah tes terkait hijau. Cek retry normal, retire/reaktivasi, serta perubahan tanggal dan review ulang dari dashboard. Jangan gunakan database atau perangkat produksi untuk tes regresi.
- [ ] Catat hasil integrasi PostgreSQL, Android JDK 17 + SDK, build/i18n, dan E2E browser. Pisahkan perubahan per task untuk review; commit hanya jika diminta.
