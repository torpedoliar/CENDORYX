# Custody Hardening Ledger

Sumber kebenaran untuk siklus audit–perbaikan–fitur hardening custody/Shift Mode.
Dibuat dari HEAD `9ac9503` (2026-11-04). Format laporan per turn ada di bagian bawah.

## Status task

| # | Task | Wave | Status | Commit | Bukti test |
|---|------|------|--------|--------|------------|
| 1 | Redaksi `current_shift` berbasis `custody.read` + `holder_present` selalu ada | 1 | **selesai (CI pending)** | 2afce7a | lihat Log turn 1 |
| 2 | Outbox gagal keras saat enkripsi gagal; rollback marker; StatusActivity error + guard | 1 | **selesai (CI pending)** | (Turn 2) | lihat Log turn 2 |
| 3 | Recovery `out_of_order` dengan watermark server (`renumberAfter`) | 1 | **open** | — | — |
| 4 | Migrasi index custody: (tenant_id, started_at DESC, id DESC) + partial active | 2 | open | — | — |
| 5 | Grant column-level: shift_session, alert, operator tanpa pin_verifier + test penolakan | 2 | open | — | — |
| 6 | Batas 72 jam sesi aktif → close_reason `late_offline` | 2 | open | — | — |
| 7 | Snapshot operator_employee_id + operator_name pada shift_session + backfill | 2 | open | — | — |
| 8 | Tutup sesi terbuka saat re_enroll / wiped | 2 | open | — | — |
| 9 | Tolak batch event sequence tidak monoton (400) | 2 | open | — | — |
| 10 | device_mode pada heartbeat response; Check In hanya pada shared_login | 3 | open | — | — |
| 11 | Live custody panel: timeout 6 dtk; sembunyi pada demo/role tanpa custody.read | 3 | open | — | — |
| 12 | site_time_zone pada custody response; formatter zona site | 3 | open | — | — |
| 13 | Alert not_shared_login; sanitasi employee ID; dedup 1 jam; i18n tipe alert | 3 | open | — | — |
| 14 | Perbaikan kecil (UUID logoutPayload, commit(), page token, 501 mati, dll.) | 3 | open | — | — |
| 15 | Test hardening (route gate, tenant isolasi, RBAC positif, clientEventId) | 3 | open | — | — |
| 16 | Wave 4: pilih maks 2 (Operator CRUD / Usage report CSV) | 4 | open | — | — |

## Temuan audit (P0/P1/P2/P3)

| Tanggal | Turn | Temuan | Klasifikasi | Status |
|---------|------|--------|-------------|--------|
| 2026-11-04 | 1 | `toDeviceDTO` (server/internal/httpapi/handler.go:336) mengirim operator PII (employee_id, name) ke semua role dengan devices.read — bertentangan dengan ADR 0046 | P1 | terbuka → Task 1 |
| 2026-11-04 | 1 | `KeystoreOutboxCipher.encrypt` mengembalikan `""` saat GeneralSecurityException (KeystoreOutboxCipher.kt:33) → event hilang diam-diam | P1 | terbuka → Task 2 |
| 2026-11-04 | 1 | Tidak ada recovery out_of_order: `EventOutbox` tidak punya `renumberAfter`, upload response tidak membawa watermark | P1 | terbuka → Task 3 |

## Keputusan produk (default konservatif)

- (belum ada)

## Blocker

- (belum ada)

## Next step

- Turn 1: Task 1 (redaksi current_shift) — server + web + i18n + test viewer vs operator_manager.

## Log turn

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
- Status: **selesai** menunggu CI. Commit: `0dd590c` fix(agent).
