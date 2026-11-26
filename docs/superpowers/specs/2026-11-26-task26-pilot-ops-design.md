# Task 26: Runbook Pilot + Laporan Metrik + Gerbang Fase — Design Spec

Date: 2026-11-26  
Status: Approved by user

## 1. Tujuan & Lingkup

Task 26 menyelesaikan tiga deliverable terakhir fase pilot:
1. **Runbook Operasi Pilot berbahasa Indonesia** ([`docs/runbooks/pilot-operations.md`](../../../docs/runbooks/pilot-operations.md)) yang menyatukan seluruh alur operasional on-premise dari instalasi sampai insiden.
2. **Backend & Frontend "Laporan Pilot" + "Checklist Gerbang Fase"** di halaman `/reports` (`GET /v1/reports/pilot?from=&to=`, panel live pada `ReportsPage.tsx`) yang menghitung 5 metrik utama langsung dari database tanpa migrasi baru.
3. **Verifikasi** end-to-end dengan data seed / fase lab (Go unit/Postgres, Web typecheck/i18n/build/demo-gate, Chrome live E2E).

## 2. Arsitektur Laporan Pilot (`GET /v1/reports/pilot`)

### 2.1 Kontrak API & Otorisasi
- Endpoint: `GET /v1/reports/pilot?from=YYYY-MM-DD&to=YYYY-MM-DD` (default jika `from`/`to` tidak dikirim atau eksplisit dikirim dari UI: `from..to` divalidasi identik dengan `/v1/reports/usage`, rentang inklusif maks `366` hari).
- Capability: `auth.CapDevicesRead` (`requireCap`), read-only, scoped per tenant lewat `p.withTenant(ctx, tenantID, ...)` (PostgreSQL RLS). Alasan: hanya mengembalikan agregat numerik tanpa PII operator sehingga semua peran pembaca armada termasuk `admin`, `owner`, `operator_manager`, `helpdesk`, dan `viewer` dapat memantau kesiapan gerbang fase.
- Zero-migration: semua tabel sumber (`device`, `command`, `shift_session`, `remote_session`, `audit_event`, `backup_run`) sudah memiliki `GRANT SELECT` ke runtime role `cendoryx_app` dalam `server/dev/app-role.sql`.

### 2.2 Definisi 5 Metrik & Kesiapan Restore
1. **Online %** (`online_pct`, target `> 99%`):
   - `active_devices`: `count(*) FROM device WHERE retired_at IS NULL`
   - `online_devices`: perangkat aktif dengan `last_seen_at IS NOT NULL AND last_seen_at >= $now - interval '5 minutes'` (selaras `listDevicesSQL` di `store/pg.go`).
   - `online_pct = online_devices / active_devices * 100` (jika `active_devices == 0`, `null` / `Belum ada sampel`).
2. **Latensi Perintah p95** (`command_p95_seconds`, target `< 10 s`):
   - Dari tabel `command` dalam rentang `[from 00:00, to+1 00:00)` (zona `usageZone`): baris dengan `finished_at IS NOT NULL AND status IN ('succeeded', 'failed')`.
   - `percentile_cont(0.95) WITHIN GROUP (ORDER BY GREATEST(0, EXTRACT(EPOCH FROM (finished_at - created_at))))` serta `command_samples` count (`nullable float64` bila `0` sampel).
3. **Durasi Check In** (`checkin_p95_seconds` & `checkin_avg_seconds`, target `< 3 s`):
   - Dari `shift_session` dalam rentang `[from 00:00, to+1 00:00)`: selisih terukur `GREATEST(0, EXTRACT(EPOCH FROM (created_at - started_at)))` (latensi sinkronisasi dari scan/tap di perangkat sampai session tersimpan di server).
   - Menghasilkan `checkin_p95_seconds`, `checkin_avg_seconds`, dan `checkin_samples`.
4. **Reset Manual** (`manual_resets`, target `0` karena bug agent):
   - Hitung kejadian `device.retire` dan `device.reenroll` pada `audit_event` dalam rentang tanggal (`created_at >= fromBound AND created_at < toBound`).
5. **Keberhasilan Sesi Remote** (`remote_success_pct`, `remote_connected`, `remote_total`):
   - Dari `remote_session` dalam rentang `[fromBound, toBound)`: `remote_total = count(*)`, `remote_connected = count(*) FILTER (WHERE connected_at IS NOT NULL)`, persentase keberhasilan `remote_connected / remote_total * 100`.
6. **Status Backup / Restore** (`last_backup_at`, `last_backup_status`):
   - Baris terbaru `backup_run` (`ORDER BY started_at DESC LIMIT 1`) sebagai bukti kesiapan backup sebelum latihan restore dicentang di checklist gerbang.

### 2.3 UI Panel `/reports` (`LivePilotPanel`)
- Ditampilkan di bagian atas `ReportsPage.tsx` ketika `mode === 'api' && admin != null` (tanpa mengubah kartu pratinjau demo statis maupun `e2e-demo-gate.cjs`).
- Pemilih tanggal `from`..`to` (default 7 hari terakhir zona UTC/lokal), tombol **Muat ulang**, dan tombol **Ekspor CSV**.
- **5 Kartu KPI Metrik Pilot** + indikator status ambang batas (**Memenuhi** / **Perhatian** / **Belum ada data**).
- **Checklist Gerbang Fase Peluncuran** (4 tahap: *Lab 1 minggu*, *Site 1 ±50 perangkat 2 minggu*, *Site 1 penuh*, *4 Site penuh*) dengan verifikasi otomatis untuk kriteria metrik (`Online > 99%`, `Perintah p95 < 10 s`, `Check In < 3 s`, `0 reset manual`, `Remote > 0% / stabil`) + pengingat cek manual latihan restore (`backup_run` terbaru ditampilkan di samping checklist).

## 3. Runbook Pilot Berbahasa Indonesia (`docs/runbooks/pilot-operations.md`)
Satu panduan operasional utuh dalam Bahasa Indonesia yang merujuk skrip & prosedur aktual repo:
1. Prasyarat & arsitektur (4 site × ≤1000 perangkat, TLS + mTLS 8443, proxy 443).
2. Instalasi server **Linux** (`deploy/linux/install.sh` native/offline) & **Windows Server** (`deploy/windows/setup.ps1` / MSI), plus setup **Zoraxy** (utama: HTTP Proxy 443 + WebSocket *Refresh timeout on activity*, Stream Proxy TCP 8443) dan **Nginx Proxy Manager** (alternatif).
3. Enrollment & SOP Deployment Massal:
   - Jalur A (non-Play Store / pra-approval Play Protect): Meja IT USB 1-klik memakai `deploy/provision-usb.ps1` / `deploy/provision-usb.sh` + catatan Xiaomi MIUI *Install via USB*.
   - Jalur B (QR Setup Wizard murni setelah baseline APK v5 `CDA5CD71...` lulus Play Protect Appeal): QR otomatis mengikuti domain/IP pengaturan jaringan, migrasi IP server lewat DNS/SPKI rotation tanpa reset perangkat, serta distribusi pembaruan APK lewat Web Releases (`self-update`).
   - Jalur C (Zebra massal): StageNow + OEMConfig ([`zebra-stagenow-oemconfig.md`](./zebra-stagenow-oemconfig.md)).
4. Operasi harian, Custody/Check-In, & Remote View/Control (perbedaan Zebra vs Samsung/Xiaomi/Honeywell + baterai & Autostart MIUI).
5. Backup & Latihan Restore terverifikasi (`deploy/backup.ps1` / `deploy/backup.sh`, `data_dir` master key & CA, PostgreSQL dump/restore).
6. Update server (`cendoryx-updater`, `deploy/migrate.sh` expand/contract, rollback) dan Server Lisensi (`cmd/central`, aktivasi online, offline request/response, tenggang 14 hari).
7. Playbook insiden umum (fleet offline/Doze, sertifikat hampir kadaluarsa, APK macet, ruang disk/DB penuh) + Checklist Gerbang Fase.
