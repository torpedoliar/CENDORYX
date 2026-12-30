# Modul: server-api

## Fungsi
Binary utama Cendoryx MDM (`cmd/cendoryx`): konfigurasi bootstrap, dual listener (dashboard HTTP + agent TLS/mTLS), routing HTTP API JSON (`httpapi`), autentikasi admin (argon2id + sesi cookie `SameSite=Strict` + TOTP 2FA opsional + throttling), RBAC, wizard first-run `/setup`, penyajian dashboard embedded (`webui`), basemap lokal PMTiles (`mappack`), dan worker notifikasi Email/Telegram (`notify`).

## File inti
- `server/cmd/cendoryx/main.go` — entrypoint, wiring `httpapi.Options`, TLS/mTLS, split listener, background workers, graceful shutdown.
- `server/cmd/cendoryx/setup.go`, `server/cmd/cendoryx/settings.go`, `server/cmd/cendoryx/central_tasks.go` — setup wizard, live settings, adapter task central.
- `server/internal/httpapi/handler.go` — `Options`, `New()`, `NewAgent()`, `requireSession`, `requireCap`, gate write lisensi (`licenseWriteBlockReason`).
- `server/internal/httpapi/routes.go` — registrasi route auth, alert, notifikasi, audit, taxonomy, device, agent.
- `server/internal/httpapi/setup.go`, `signin.go`, `account_security.go`, `org.go`, `partner.go`, `instance_settings.go`, `network.go`, `maps.go`, `updates.go` + `update_{checks,approval,bundle,report}.go`, `backup_health.go`, `central_tasks.go`, `license.go` — handler per domain.
- `server/internal/auth/` (`password.go`, `session.go`, `rbac.go`, `throttle.go`, `totp.go`, `email.go`) — hash password, token sesi, capability RBAC, throttle, TOTP, `NormalizeEmail`.
- `server/internal/config/` (`config.go`, `bootstrap.go`) — parsing env & file bootstrap.
- `server/internal/ratelimit/ratelimit.go`, `server/internal/secretbox/secretbox.go`, `server/internal/settings/settings.go`, `server/internal/identity/identity.go`, `server/internal/ids/ids.go`, `server/internal/buildinfo/buildinfo.go` — utilitas inti.
- `server/internal/webui/webui.go` — embed SPA `site/` dengan header CSP ketat.
- `server/internal/mappack/mappack.go` — verifikasi manifest bertanda tangan + snapshot PMTiles via `os.Root`.
- `server/internal/notify/notify.go` — pengirim Email SMTP & Telegram Bot API.

## Relasi
- **Memanggil:** `server/internal/store`, `server/internal/pki`, `server/internal/attestation`, `server/internal/agentapk`, `server/internal/remote`, `server/internal/central`, `server/internal/licenseserver`, `server/internal/license`, `server/internal/backup`, `server/internal/updater`.
- **Dipanggil oleh:** `web/` (cookie sesi same-site/CORS), `agent-android/` & `agent-windows/` (namespace `/v1/agent/*`), partner bearer key (`/v1/partner/*` — path eksak belum dipastikan).
- **Kontrak bersama:** HTTP/JSON REST (cookie `cendoryx_session`); endpoint health `/healthz`, `/readyz`, `/v1/version`; basemap `/v1/maps/*`; split listener agent hanya mengizinkan `/v1/agent/*`, `/agent/cendoryx-agent.apk`, dan `/healthz`.

## Perintah tes
- `cd server && go vet ./cmd/cendoryx ./internal/httpapi ./internal/auth ./internal/config ./internal/ratelimit ./internal/mappack ./internal/notify ./internal/webui`
- `cd server && go test ./cmd/cendoryx ./internal/httpapi ./internal/auth ./internal/config ./internal/ratelimit ./internal/mappack ./internal/notify ./internal/webui -count=1`
- E2E throttle/recovery (butuh PG dev): `cd server && pwsh -File dev/e2e-throttle.ps1` / `pwsh -File dev/e2e-recovery.ps1`

## Jebakan terbukti dari kode
- Dua gerbang edisi: `editionGate` (fitur lama; lisensi kedaluwarsa/rusak jatuh ke essential) dan `requireEdition`/`lockedUnder` di `edition.go` (hanya lisensi `valid`/`grace`). Status `unavailable`: tulis fitur berbayar dijawab 503 (`licenseUnreadable`), baca dan data perangkat tetap jalan. `locked_features` mengikuti keduanya. Bagian berbayar kebijakan dibandingkan dengan versi terbit (`policyrules.AddedPaidFeature`): yang sudah ada boleh disimpan dan dikurangi.
- `NewAgent()` membersihkan path (`path.Clean("/" + r.URL.Path)`) sebelum cek prefix `/v1/agent/` agar traversal `/v1/agent/../v1/devices` ditolak (`server/internal/httpapi/handler.go:340`).
- Middleware `licenseWriteBlockReason` sengaja meloloskan `GET/HEAD/OPTIONS`, `/v1/auth/*`, serta POST recovery `/v1/instance/license`, `/v1/instance/license/check-now`, dan `/v1/maps/reverify` (`handler.go:518-524`).
- `CENDORYX_DEMO_READ_API=1` menolak start kecuali loopback dan `CENDORYX_DEMO_TENANT_ID` diset (`server/README.md`).
- `mappack.Reader` wajib di-close oleh caller karena snapshot PMTiles memakai ref-counting; tiap versi snapshot memakan ruang disk sebesar arsip (`server/internal/mappack/mappack.go:20-25`).
- `webui` hanya aktif bila hasil build dashboard sudah disalin ke `server/internal/webui/site/` sebelum `go build` (`webui.go:6-7`).
- `docs/architecture.md` masih menyebut Connect-RPC/NATS/WebRTC Pion — tidak sesuai kode saat ini (REST JSON + `net/http` ServeMux + WebSocket relay).
- `GET /v1/instance/backups` juga mengirim `restore: {install_kind: "docker"|"linux"|"windows", bootstrap_included, maps_included}` agar layar menampilkan petunjuk restore yang sesuai (`server/internal/backup/backup.go`, `RestoreInfo`).
- `GET /v1/certificates`: `expiring_soon` dan `expiring_soon_days` (7) menggantikan `expiring_in_30_days`; sertifikat 30 hari diperpanjang otomatis, jadi yang dihitung hanya yang gagal diperpanjang (`store.CredentialSoonDays`).
- `POST /v1/devices/{id}/commands` = 400 untuk `install_app`/`uninstall_app`/`clear_app_data` ke Windows, dan untuk `push_file` yang salah bentuk atau menyebut berkas yang belum diunggah.
- `PUT /v1/instance/settings` menolak `agent_host` loopback baru (400). Di kontainer, `suggested_agent_host` wizard kosong.
- `POST /v1/setup/totp/verify` `{code, totp_secret, totp_code}`: hanya selama setup belum selesai (410 sesudahnya), memerlukan kode setup, pembatas sama dengan rute setup lain; 200 `{status:"valid"}`. Kode autentikator salah/lewat waktu di rute ini dan di `/v1/setup/complete` = 400 `totp_invalid`, sehingga wizard hanya meminta kode baru.
- Pembaruan dipandu (0.6.0), semua khusus admin server dan tulisan diperiksa origin. `POST .../updates/apply` dan `/upload` sudah dihapus; satu-satunya jalan mulai adalah persetujuan. `updates_window_enabled/time` masih terbaca/tertulis tetapi tidak memasang apa pun.
  - `GET /v1/instance/updates`: field lama tetap, ditambah `server_time`, `install_code`, `support`, `offer`, `supported`, `approval`, `window`, `run`, `last_result`. `last_result.facts` = `{step, migrations_applied, db_restored, data_unchanged, recovered, backup_at|null}`; `last_result.report` = `null` atau `{status:"sent"|"pending"|"stopped", sent_at}`. `last_result` = `null` selama ada percobaan atau persetujuan yang lebih baru dan belum selesai (hasil lama tidak pernah tampil sebagai hasil terakhir); saat pembaru memulai ulang diri, `run` diisi dari baris `update_run` yang masih terbuka (paling lama 3 jam). `offer`/`support` memakai daftar rilis LS; kontak disimpan di `instance_settings` (`updates.support`).
  - `GET .../checks?source=server|file`: urutan `disk, backup, license, connection, updater`.
  - `POST .../approval` `{version, release_id|bundle_sha256, when:"now"|"window", accept:true}` → 202 `{approval}`; 409 `{status:"already_approved"(+approval)|"checks_failed"(+items)|"update_running"|"version_changed"}`. Cek `backup` tidak menolak: cadangan dibuat tepat sebelum mulai. `DELETE` → 204, selain `scheduled` 409 `already_started`.
  - `POST .../bundle` (multipart `bundle`, 1 GiB) → `{version, sha256, security, notes, has_android}`; diverifikasi di proses server (`CENDORYX_RELEASE_PUBLIC_KEYS` atau kunci tertanam), disimpan di `<DataDir>/update-staging/staged-bundle` (bukan `updater-cache`, yang di Windows hanya untuk SYSTEM/Administrators; folder ini tidak ikut cadangan); pembaru tidak dipanggil dan memeriksa tanda tangan sendiri saat berkas diserahkan lewat `/v1/apply`. Satu unggahan pada satu waktu (lainnya 409 `upload_running`); ruang bebas harus ≥ 2× ukuran + 1 GiB (507 `disk_low`); sisa staging dibuang saat gagal dan saat server menyala. 422 `bundle_untrusted|bundle_damaged|bundle_wrong_product|bundle_wrong_platform|bundle_not_newer|bundle_needs_newer_server`, 413 `bundle_too_large`. `DELETE` → 204; unggah dan hapus 409 `already_approved` (+`approval`) selama persetujuan berkas `scheduled`, atau `update_running` saat `starting`, diperiksa lagi tepat sebelum berkas diganti di bawah kunci yang sama dengan persetujuan.
  - `GET .../reports/{run_id}`: JSON teks `laporan-pembaruan-<versi>.txt`, hanya kolom kontrak 1.8. `GET .../old-backups` dan `POST .../old-backups/delete` `{names}` (409 `not_deletable`, tidak ada yang terhapus).
- Penjadwal (`StartUpdateScheduler`, tiap 30 detik): rekonsiliasi hasil, jalankan persetujuan (`starting` yatim diputuskan dari riwayat pembaru, tidak pernah diulang), sinkron pengingat `update.*` tiap jam, kirim laporan gagal tiap jam selama 7 hari. `GET /v1/alerts/{id}` dan acknowledge untuk `update.*` = 404 bagi bukan admin server.
- `GET /v1/instance/updates` tanpa updater: `updater.configured=false`, tanpa `error`; di Docker `updater.mode="docker"` (perbarui dengan `deploy/docker-update.sh`).
- Audit `device.remote.stop` mencatat admin, baik lewat `POST .../stop` maupun saat socket penonton ditutup.
- Teks email/Telegram peringatan (bahasa Indonesia saja) disusun di `server/internal/store/alert_message.go` dari jenis peringatan dan data HP, bukan dari `summary`; jenis baru tanpa kalimat sendiri terkirim dengan pesan umum. `device.wipe_failed` menulis "belum pasti" bila `failure_reason` berawalan `not confirmed: `.
- `GET /v1/notifications?scope=active|resolved` (`alerts.read`): `{generated_at, unread, truncated, groups:[{key, type, category, severity, count, latest_at, unread, site|null, subject|null, expires_at?}]}`, paling banyak 100 kelompok, waktu RFC3339Nano. Jenis server (`backup.failed`, `update_run`, `remote_task_execution`) hanya untuk admin server, `enrollment_rejection` hanya untuk `enrollment.issue` (dianggap aktif 24 jam). `scope=resolved` = 7 hari terakhir, selalu terbaca.
- `POST /v1/notifications/read`: `{groups:[{key, up_to}]}` (1-100) atau `{all_up_to}`; 204. `up_to` di masa depan dipotong, nilai tersimpan tidak mundur, key yang tidak terlihat diabaikan. Ditolak 403 saat dashboard baca-saja karena lisensi.
- `GET /v1/alerts`: saringan opsional `type` dan `site_id`; baris membawa `device_name`, `site_id`, `site_name`. Nomor karyawan di `operator.unknown` hanya untuk `custody.read` (juga di `GET /v1/alerts/{id}` dan acknowledge).
- `GET /v1/audit-events`: saringan opsional `actor` (id admin atau `actor_identifier`), `target` (UUID perangkat/grup/operator/admin), `from` (inklusif) dan `to` (eksklusif) RFC 3339. Tiap baris membawa `targets: [{type, id, name?}]` (selalu ada, boleh kosong) dan `actor_name?`; `name` hilang bila sasaran sudah dihapus atau bukan milik tenant. `next_page_token` menunjuk baris terakhir (bukan offset) dan hanya berlaku dengan saringan yang sama.
