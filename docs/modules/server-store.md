# Modul: server-store

## Fungsi
Lapisan akses database PostgreSQL 16 (`pgx/v5`) untuk instance MDM: pool koneksi, transaksi scoped per tenant dengan Row Level Security (`app.tenant_id`), role runtime least-privilege (`cendoryx_app`), fan-out doorbell long-poll via `LISTEN/NOTIFY` (`SignalHub`), serta 71 migrasi SQL append-only (`server/migrations/0001_...` s.d. `0073_...`, melompati `0065`–`0066`).

## File inti
- `server/internal/store/pg.go` — `PG`, `Open()`, `Close()`, `Ping()`, paginasi token offset (`maxPageOffset = 1_000_000`).
- `server/internal/store/taxonomy.go` — `withTenant()` (transaksi read-only + `set_config('app.tenant_id', $1, true)`).
- `server/internal/store/agent.go` — `withTenantWrite()` (transaksi read-write scoped tenant) dan `RecordHeartbeat()`.
- `server/internal/store/signal.go`, `server/internal/store/signalhub.go` — channel `agent_signal` (`pg_notify` + `LISTEN` goroutine tunggal).
- `server/internal/store/` (domain utama): `admin.go`, `auth.go`, `alert.go`, `audit.go`, `command.go`, `policy.go`, `agent_policy.go`, `enrollment.go`, `enroll.go`, `device_cert.go`, `nonce.go`, `operator.go`, `custody.go`, `app_release.go`, `events.go`, `expiry.go`, `notification.go`, `license.go`, `licenseset.go`, `settings.go`, `instance_settings.go`, `setup.go`, `org.go`, `partner.go`, `managedconfig.go`, `kiosk_profiles.go`, `remote.go`, `remote_tasks.go`, `update_run.go`, `update_approval.go`, `backup_health.go`, `pilot_report.go`, `pilot_resets.go`.
- `server/migrations/` — 71 migrasi SQL (`0001_cendoryx_fase0.sql` .. `0073_update_approval.sql`, melompati `0065`–`0066`).
- `server/dev/app-role.sql` — definisi & grant kolom-spesifik untuk role runtime `cendoryx_app`.
- `server/dev/init-test-db.sh`, `server/dev/init-test-db.ps1` — inisialisasi database uji terisolasi `cendoryx_test`.
- `server/internal/testpg/central.go` — helper PostgreSQL uji untuk central.

## Relasi
- **Memanggil:** `server/internal/ids`, `server/internal/license`, `github.com/jackc/pgx/v5`.
- **Dipanggil oleh:** `server/internal/httpapi`, `server/cmd/cendoryx`, `server/cmd/admin`, `server/internal/central` (`PGStore`).
- **Tabel utama:** `partner`, `tenant`, `site`, `device_group`, `device`, `operator`, `shift_session`, `policy`, `policy_version`, `enrollment_token`, `enrollment_nonce`, `enrollment_rejection`, `device_credential`, `device_nonce`, `device_event`, `device_app`, `command`, `alert`, `alert_notification`, `notification_read`, `audit_event`, `admin_user`, `admin_session`, `admin_password_reset`, `login_throttle`, `app_release`, `apk_release`, `license`, `instance_license`, `license_set`, `license_package`, `license_reminder_log`, `tenant_settings`, `instance_settings`, `setup_state`, `partner_key`, `backup_run`, `update_run`, `update_approval`, `managed_config_schema`, `remote_session`, `remote_task_execution`, `pilot_reset_incident`, `pilot_reset_review`.
- **Kontrak event:** PostgreSQL `LISTEN`/`NOTIFY` di channel `agent_signal` (`server/internal/store/signal.go:25`).

## Perintah tes
- Unit (tanpa DB): `cd server && go test ./internal/store -count=1`
- Integrasi PG nyata (sebagai `cendoryx_app`, sesuai CI):
  - Set `CENDORYX_TEST_DATABASE_URL` (role `cendoryx_app`) dan `CENDORYX_TEST_MIGRATOR_URL` (role `cendoryx_migrator`) ke DB `cendoryx_test`.
  - Terapkan `migrations/*.sql` (urutan leksikografis `LC_ALL=C`), lalu `server/dev/app-role.sql`, lalu `bash dev/init-test-db.sh`.
  - `cd server && go test ./internal/store -count=1 -v`

## Jebakan terbukti dari kode
- `defaultMaxConns = 20`, `statement_timeout = 30000` ms, `idle_in_transaction_session_timeout = 60000` ms (bisa di-override lewat query URL DB) (`server/internal/store/pg.go:34-60`).
- `SignalHub` membangunkan HP satu per satu untuk catatan grup (200 per detik di seluruh hub; 5.000 HP = 25 detik); catatan satu perangkat (perintah, kunci, hapus) tetap seketika (`signalhub.go`, `spreadWakesPerSecond`).
- Persetujuan pembaruan (`update_approval`, tanpa `tenant_id`): indeks unik parsial hanya mengizinkan satu yang `scheduled`/`starting`, dan status hanya berpindah lewat `TransitionUpdateApproval(id, dari, ke, kode)` supaya klaim dan batal tidak sama-sama menang.
- Pengingat pembaruan (`SyncUpdateReminder`, `device_alerts.go`): `Available` kosong berarti daftar rilis tidak terbaca (pakai yang tersimpan), sama dengan versi terpasang berarti tidak ada yang baru. Hitungan hari disimpan di `instance_settings` (`updates.available_version`/`since`); satu tingkat hanya dinaikkan sekali per hitungan, jadi menutupnya manual tidak mengirim ulang. Alert `update.*` disembunyikan dari lonceng dan dari `ListAlerts` (kecuali `AlertFilter.InstanceAdmin`). Email/Telegram-nya hanya ke penerima server, satu pesan per kejadian; penerima organisasi dipakai hanya bila server tidak punya penerima dan organisasinya cuma satu.
- Lonceng dashboard (`notification_feed.go`) tidak menyalin isi: kelompok `jenis` atau `jenis:lokasi` dihitung dari `alert`, `update_run`, `remote_task_execution`, dan `enrollment_rejection`; hanya status baca yang disimpan (`notification_read`). RLS hanya memisahkan tenant, jadi tiap query menyaring `admin_user_id`.
- `SignalHub` menahan satu koneksi `LISTEN` permanen selama proses hidup (`pg.go:45-47`, `signalhub.go:207`).
- Role runtime `cendoryx_app` hanya mendapat grant kolom spesifik (`dev/app-role.sql`): misalnya `audit_event` hanya `SELECT, INSERT` (append-only); `admin_user` tidak boleh dihapus/dibuat runtime. Lupa menerapkan ulang `dev/app-role.sql` setelah migrasi membuat query gagal 500.
- `audit_event` memakai `FORCE ROW LEVEL SECURITY`: query tanpa `set_config('app.tenant_id', ...)` mengembalikan 0 baris tanpa error (`server/README.md:114`).
- `docs/architecture.md` menyebut `sqlc`, `golang-migrate`, dan PostgreSQL 17 — kenyataannya query SQL ditulis manual dengan `pgx/v5`, migrasi diterapkan dengan `psql` berurutan, dan CI/Compose memakai PostgreSQL 16.
