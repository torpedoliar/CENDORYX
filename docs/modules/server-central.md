# Modul: server-central

## Fungsi
Otoritas lisensi dan konsol pusat (`cmd/central`, binary `cendoryx-license-server`): manajemen customer, instalasi, penerbitan/pencabutan lisensi Ed25519 v2 dan set lisensi bertumpuk v3 (add/renew/replace/void paket), kode aktivasi sekali pakai, check-in instalasi bertanda tangan, distribusi rilis & token rilis, akun operator (2FA opsional/setup), wizard setup + recovery pack terenkripsi, UI operator embedded, serta sisi klien MDM (`internal/central`) untuk phone-home dan eksekusi remote task.

## File inti
- `server/cmd/central/main.go` — entrypoint subcommand `serve`, `bootstrap-operator`, `restore-recovery-pack`, `encrypt-bootstrap`, `decrypt-bootstrap`, `reset-totp` (subcommand lain belum dipastikan).
- `server/internal/licenseserver/server.go` — server HTTP/API operator & instalasi (`/healthz`, `/readyz`, `/v1/version`, `/v1/auth/*`, `/v1/operators`, `/v1/customers`, `/v1/activation-codes`, `/v1/installations`, `/v1/licenses`, `/v1/offline/sign`, `/v1/authority-keys/*`).
- `server/internal/licenseserver/releases.go` — route token rilis, rilis, manifest, artifact, bundle, promote/yank/unyank, 2FA setup/enable/disable.
- `server/internal/licenseserver/tasks_handlers.go` — route antrean remote task (`/v1/installations/{id}/tasks*`, `/v1/installations/tasks/poll`, `/v1/installations/tasks/{taskId}/report`).
- `server/internal/licenseserver/client.go` — klien HTTP MDM ke server lisensi (`/v1/installations/activate`, `/register`, `/checkin`, `/releases`, `/update-reports`, `/tasks/poll`, `/tasks/{id}/report`, `/v1/authority/info`).
- `server/internal/licenseserver/ui.go` — embed UI operator (`//go:embed all:ui`).
- `server/internal/licenseserver/` lainnya: `authority.go`, `config.go`, `licensesets.go` (route `/v1/installations/{id}/license-plan`, `/packages`, `/packages/{package_id}/void`, `/license-sets`, `/license-sets/latest`), `lifecycle.go`, `overview.go`, `problems.go`, `notifications.go`, `planner.go`, `recovery.go`, `reminders.go`, `remote_tasks.go`, `settings.go`, `setup_handlers.go`, `store.go`, `types.go`, `updates.go`, `update_reports.go`, `memstore.go`.
- `server/internal/central/` (`phonehome.go`, `tasks.go`, `channel.go`, `store_pg.go`, `backup_adapter.go`, `upgrade_adapter.go`, `inprocess.go`, `memstore.go`) — klien phone-home telemetri & runner remote task di sisi MDM (`refresh_status`, `sync_license`, `backup_local`, `upgrade_official`).
- `server/internal/license/` (`license.go`, `keyring.go`, `set.go`, `aggregate.go`) — format/verifikasi file lisensi v2, set lisensi bertumpuk v3, agregasi paket, & keyring Ed25519.
- `server/internal/release/` (`manifest.go`, `entitlement.go`) — manifest rilis & resolusi keyring publik rilis.
- `server/migrations-central/` — 16 migrasi SQL khusus database `cendoryx_central` (`0001_central.sql` .. `0017_support_and_update_reports.sql`, melompati `0008`).

## Relasi
- **Memanggil:** `server/internal/auth`, `server/internal/backup`, `server/internal/buildinfo`, `server/internal/ratelimit`, `server/internal/secretbox`, `server/internal/store` (via `central/store_pg.go`), `github.com/jackc/pgx/v5`.
- **Dipanggil oleh:** `server/cmd/cendoryx` (phone-home, evaluasi lisensi startup, runner remote task), `server/internal/httpapi` (`license.go`, `central_tasks.go`).
- **Tabel utama (`migrations-central/`):** `central_instance`, `central_telemetry`, `license_authority_key`, `license_operator`, `license_operator_session`, `license_login_throttle`, `license_customer`, `license_installation`, `license_activation_code`, `license_issued`, `license_license_set`, `license_package`, `license_audit_log`, `license_setup_state`, `license_server_settings`, `license_backup_run`, `license_release_token`, `license_release`, `license_update_run`, `license_registration_code`, `license_installation_activity`, `license_remote_task`, `license_notification_read`, `license_update_report`.
- **Kontrak bersama:** JSON API di atas HTTPS (panduan: `docs/license-server.md`); MDM meng-embed `LicenseKeys` (`license.KeyRing`) dan `release` keyring terpisah.

## Notifikasi (`problems.go`, `notifications.go`)
- Satu penyusun masalah (`stateProblems`/`buildProblems`) dibaca `/v1/overview` dan `/v1/notifications`. Tidak ada tabel kejadian: masalah hilang saat keadaannya beres. `/v1/overview` hanya memakai `expiring`, `pending_pickup`, `silent`, `registration_expired`, `customer_update_failed`; sisanya masih dihitung layar.
- `GET /v1/notifications?scope=active|resolved` (Hanya lihat ke atas) menjawab `{generated_at, unread, truncated, groups:[{key,type,category,severity,count,latest_at,unread,resolved_at?,subject}]}`. `key` = `type`, satu kelompok per jenis; `severity` = `critical|warning|info`; `subject` = `{customer_id, installation_id?, name}` (nama pelanggan) hanya bila `count` 1. Tanpa kunci, kode, berkas lisensi, atau teks galat.
- Jenis (`category`): `expired`, `expiring`, `pending_pickup` (license); `duplicate_identity`, `silent`, `task_failed`, `task_ended`, `customer_update_failed` (installation); `registration_expired`, `no_server` (customer); `backup_failed`, `update_failed` (server, hanya Pemilik, disaring di server).
- `POST /v1/notifications/read` (asal harus sama): `{"groups":[{"key","up_to"}]}` (1-100) atau `{"all_up_to"}` → 204. Waktu RFC3339Nano, masa depan dipotong ke waktu server, tanda baca tidak pernah mundur; per operator (`license_notification_read`).
- `unread` = ada anggota yang mulai (atau naik ke `critical`, 7 hari terakhir) sesudah tanda baca. Tugas gagal/ditolak/kedaluwarsa dihitung 7 hari atau sampai tugas sejenis berhasil; `manual_*` sampai tugas sejenis berhasil. `scope=resolved` hanya bisa memuat yang riwayatnya tersimpan: tugas, backup, pembaruan (7 hari).
- Panel: `ui/notifications.js` (lonceng di kepala halaman), muat ulang 60 detik (melambat saat gagal, berhenti saat tab tersembunyi) dan sesudah `refreshLiveResources`. Tujuan kartu mengikuti peran; yang dituju diberi class `spot`. Teks server hanya lewat `textContent`. Jenis baru wajib ditambah di `KINDS`.
- `customer_update_failed`: laporan pembaruan berjenis selain `ok` yang versi tujuannya belum tercapai (yang terakhir diterima menentukan; `check`/`help` = `critical`); tanpa laporan (MDM 0.5.0) dipakai `last_update_status` `failed`/`rolled_back` dari check-in. Tercapai = `server_version` ≥ tujuan, atau ada laporan `ok` ≥ tujuan yang diterima sesudah kegagalan itu atau sesudah check-in terakhir. Waktu di dalam laporan tidak dipakai mengurutkan. `GET /v1/installations` menandainya `update_failed` untuk detail server.
- Agregat instalasi (`aggregate` di `GET /v1/installations`) menyertakan `lapsed_at` bila paketnya habis (tidak ada untuk yang dibatalkan); Beranda memakainya untuk server v3.

## Pembaruan MDM pelanggan (0.6.0, `updates.go`, `update_reports.go`)
- Jawaban `/v1/installations/releases` memuat `support {name, phone}` (isian pelanggan `support_name` ≤ 100, `support_phone` ≤ 40; dihilangkan bila kosong). Field yang tidak dikirim pada `PATCH /v1/customers/{id}` tidak berubah. Klien lama mengabaikan `support`.
- `/releases/{id}/download?target=linux-amd64|linux-arm64|windows-x64` hanya berisi platform itu. Tanpa target, target lain, atau rilis tanpa paket platform itu: semua platform. `DownloadReleaseBundle` mengirim target host sendiri.
- Rilis yang ditarik: `DownloadReleaseBundle` mengembalikan `ErrReleaseYanked`.
- `POST /v1/installations/update-reports`: ditandatangani kunci instalasi, kolom tetap (`UpdateReportPayload`, `schema` 1), kolom asing atau nilai di luar daftar ditolak; tidak ada teks galat bebas. `report_id` sama disimpan sekali; paling banyak 50 laporan terakhir diterima per instalasi. Dibatasi lajunya per IP dan per instalasi (429; ember terpisah dari unduhan). Jawaban `{status:"ok", report_id}`; `SendUpdateReport` menganggap terkirim hanya bila cocok.
- Urutan rilis: License Server 0.6.0 lebih dulu (LS 0.5.0 tidak mengenal rute laporan).

## Kode Koneksi
- UI License Server menyusun `CDX1.` + base64url (tanpa padding) dari JSON `{"u","k","f"}`: alamat publik, kode registrasi, sidik jari otoritas. Contoh palsu untuk klien: `server/internal/licenseserver/testdata/kode-koneksi-contoh.json`.
- `GET /v1/registration-codes` (peran Hanya lihat ke atas) menyertakan `public_url` hanya-baca; `/v1/settings` tetap khusus Pemilik.

## UI operator (`ui/app.js`)
- "Perlu tindakan" di Beranda: `GET /v1/overview` (segera habis, belum diambil, terputus, kode kedaluwarsa, pembaruan server pelanggan gagal) ditambah baris yang dihitung di browser (sudah habis, identitas ganda, pelanggan tanpa server). Gagal dimuat = "belum bisa diperiksa". Beberapa masalah sejenis jadi satu baris yang bisa dibuka; tiap isinya tetap punya tombolnya.
- Lampu kepala halaman menulis jam data terakhir dimuat atau "Belum bisa diperiksa" (`setDataStatus`). Gaya `ui/style.css` mengikuti `DESIGN.md` v1.1 (token sama dengan `web/src/styles/index.css`). Tabel tanpa isi harus menulis sebabnya (`emptyTable`, dipanggil hanya sesudah data datang); tombol merah penuh hanya untuk konfirmasi (daftar selektornya di `style.css`).
- Pencarian kepala halaman: pelanggan, server (nama, ID, atau kode instalasi `CDX-XXXX-XXXX` = 8 heksa pertama ID), nomor lisensi (`GET /v1/licenses?q=`, Operator ke atas), dan `MENU_INDEX` per peran.
- Pesan gagal lewat `showFail`: apa yang terjadi, apa yang harus dilakukan, "Detail" berisi kode dan status HTTP saja.
- Setelan email/Telegram disimpan tetapi belum dipakai mengirim apa pun.
- Isian rahasia baru wajib masuk `SECRET_INPUTS` (dikosongkan saat ganti halaman, batal, keluar, dan setelah verifikasi ulang). Selama pemasangan 2FA wajib, `navigate` tidak membuka halaman.
- Tes UI Go menjalankan `app.js` di DOM palsu; skripnya wajib diakhiri `registrationPanelScript` (pemanggil `main()`), tanpa itu tes lulus tanpa menjalankan apa pun.

## Perintah tes
- `cd server && go vet ./cmd/central ./internal/licenseserver ./internal/central ./internal/license ./internal/release`
- `cd server && go test ./cmd/central ./internal/licenseserver ./internal/central ./internal/license ./internal/release -count=1`
- Integrasi PG central (CI): set `CENDORYX_CENTRAL_TEST_DATABASE_URL` (user migrator ke DB `postgres`) dan `CENDORYX_TEST_PG_BIN=/usr/lib/postgresql/16/bin`.
- E2E Node: `server/dev/e2e-license-server.cjs`, `e2e-license-server-setup.cjs`, `e2e-license-server-releases.cjs`, `e2e-license-server-qr.cjs`, `dr-license-server.cjs`.

## Jebakan terbukti dari kode
- Database License Server terpisah total (`cendoryx_central`, `migrations-central/`) dari DB MDM (`migrations/`) — jangan campur migrasi keduanya.
- Di `server/internal/central/phonehome.go:4-6`, URL/registration-key kosong diperlakukan sebagai tidak terdaftar (fail safe, tidak pernah kirim laporan anonim).
- Keyring rilis (`internal/release`) dan keyring lisensi (`internal/license`) sengaja terpisah (`mappack.go:9-10`, `cmd/updater/main.go:65`).
- Nomor migrasi `migrations-central/` melompati `0008` (langsung `0007_...` ke `0009_...`).
- Di `server/internal/central/tasks.go:17-20`, approval remote task terikat pada aksi, parameter, target, dan jendela waktu; default adalah deny.
- Hasil task `upgrade_official` (`upgradeOutcome` di `tasks.go`) mengikuti makna `web/src/lib/updateAdvice.ts`: pemulihan manual hanya bila database bermigrasi dan tidak dipulihkan; "tidak perlu tindakan" hanya bila `db_restored=true` atau pembaruan berhenti di langkah sebelum migrasi (`swap binaries`, `backup migrations`, `install migrations`); flag `false` berarti tidak diketahui, jadi selain itu periksa. Tabel kasus bersama server dan web: `web/dev/update-advice-cases.json`.
- `RevokeLicense` (`POST /v1/licenses/{id}/revoke`) hanya menyentuh lisensi yang dipilih pada server berpaket v3: baris v2 lama ditandai dicabut, paket dan set tidak berubah. Membatalkan seluruh server v3 = void semua paketnya (set kosong). Pada server v2 lisensi terbaru yang dicabut tetap mencabut server. Set `reason="revoke"` hanya ada pada data rilis <= 0.4.0 dan tetap dibaca. Hak unduh rilis server v3 dihitung dari paketnya.
- Kontrak 0.3.0 (`review-030`): `POST /v1/offline/sign` mewajibkan step-up operator dan `acknowledge_downgrade` eksplisit; konversi ulang dari rollback v2 memakai ulang `id`/`issued_at` paket aktif (`base`).
- `POST /v1/offline/sign` menghasilkan v3 bila baris instalasi sudah v3 **atau** `server_version` bertanda tangan >= 0.3.0 (baris belum ada ikut dibuat, satu transaksi dengan rencana). Sequence-nya `max(berikutnya, waktu Unix)` karena DB kosong/cadangan lama tidak tahu nomor yang terpasang di MDM; jam License Server harus benar.
- `preview: true` pada `/v1/offline/sign` mengembalikan `{known, format_version, plan}` tanpa step-up dan tanpa menulis apa pun (transaksi di-rollback); layar offline memakainya sebelum menandatangani. Saat menandatangani, `expected_format_version` (format dari pratinjau) yang tidak lagi cocok dijawab 409 `plan_changed` sebelum step-up.
- Kode aktivasi selalu v2: `Lifecycle` di MDM menolak `activate` bila set v3 terpasang, sebelum kode terpakai.
- Tugas `sync_license` hanya untuk server v2: pada server berpaket v3 usulan dijawab 409 `license_is_packaged` dan persetujuan tidak menerbitkan apa pun. MDM mengambil lisensinya dengan mengirim `approved` lagi saat tugas `executing` (dijawab lisensi yang sama). Tugas yang berakhir `failed`/`rejected`/`expired`/`cancelled` menghapus lisensi terbitannya bila MDM belum melaporkannya terpasang (audit `license.discard`).
- `license-plan` mengisi `downgrade.removed_features` untuk semua tindakan (termasuk `void`) dengan semua fitur berbayar yang hilang; dialog batal dan ringkasan penurunan di UI membacanya.
- `GET /v1/instance/central-tasks` memakai nama snake_case (`id`, `action_type`, `status`, `proposed_at` = saat MDM menerima usulan, `expires_at`, `decided_at`), kontrak `ApiCentralTask` di `web/src/lib/api.ts`. Server tanpa identitas atau tanpa License Server: daftar kosong dan `POST .../poll` 204. `TaskRunner.CurrentID` dibaca tiap operasi karena identitas baru ada setelah setup.
- Tugas `approved` yang belum sempat jalan (License Server tidak terjangkau saat disetujui) dilanjutkan pada poll berikutnya: persetujuan dikirim ulang, lalu `approved` → `executing` (CAS) sehingga hanya sekali; lewat tenggat = `expired`.
- Impor offline set yang sama dengan yang terpasang (dengan `confirm_offline`) tetap memutus koneksi License Server.
- `GET /v1/licenses`: server berpaket v3 tampil satu baris per `license_package` (`format_version` 3, `id` = id paket); catatan v2 lamanya berstatus `digantikan`. `action_kind` paket: `baru`, `tambah_seat`, `tambah_edisi`, `trial`. `summary` menghitung keduanya.
- Backup dashboard menjalankan `pg_dump` di dalam image `license-server` (`postgresql16-client`; major harus sama dengan PostgreSQL di compose). Zip-nya dipulihkan di Docker dengan `deploy/restore-license-server.sh <file>.zip --use-local-env`.
- `GET /v1/setup` mengirim `public_url` (dari `CENDORYX_CENTRAL_PUBLIC_URL`) selama setup belum selesai; `/v1/setup/complete` dengan `public_url` kosong memakai nilai itu. `GET /v1/settings` menambah `server_timezone` dan `next_backup_at`; `backup_time` tetap jam lokal server.
- Urutan kunci di PostgreSQL: baris `license_installation` `FOR UPDATE` lebih dulu, baru baris tugas atau lisensi (check-in, perubahan lisensi, dan `remote_tasks.go`). Set v3 yang tidak bisa dibaca tidak punya agregat dan tidak memberi hak unduh rilis.
