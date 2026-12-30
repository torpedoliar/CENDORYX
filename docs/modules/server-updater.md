# Modul: server-updater

## Fungsi
Layanan pembaruan transaksional (`cmd/updater`, dipakai bersama oleh Cendoryx MDM dan License Server), modul backup/restore PostgreSQL (`internal/backup`, `internal/pgdump`), CLI recovery/manajemen offline (`cmd/admin`), serta kumpulan CLI utilitas dev/operasional kecil di `server/cmd/`.

## File inti
- `server/cmd/updater/main.go`, `service_other.go`, `service_windows.go` — entrypoint `cendoryx-updater` (termasuk subcommand `compose-self-up`).
- `server/internal/updater/` (`updater.go`, `http.go`, `client.go`, `config.go`, `disk_unix.go`, `disk_windows.go`, `msi_other.go`, `msi_windows.go`) — engine update, verifikasi keyring rilis, HTTP API loopback (`GET /v1/health`, `GET /v1/history`, `POST /v1/apply`, `POST /v1/rollback`).
- `server/internal/backup/` (`backup.go`, `disk_unix.go`, `disk_windows.go`) — pembuatan/verifikasi backup & cek ruang disk.
- `server/internal/pgdump/pgdump.go` — wrapper `pg_dump`.
- `server/cmd/admin/` (`main.go`, `backup.go`, `bootstrap.go`, `license.go`, `retention.go`, `tzdata.go`) — CLI offline (`list`, `unlock`, `set-password`, `reset-totp`, `enable-2fa`, `disable-2fa`, `partner`, `tenant`, `site`, `group`, `admin`, `retention`, `license`, `encrypt-bootstrap`, `decrypt-bootstrap`).
- Utilitas kecil lain: `server/cmd/seed/main.go`, `server/cmd/totp/main.go`, `server/cmd/release/main.go`, `server/cmd/license-dev/main.go`, `server/cmd/loadagent/` (`main.go`, `fleet.go`), `server/cmd/mapfixture/main.go`.

## Relasi
- **Memanggil:** `server/internal/release` (verifikasi tanda tangan rilis), `server/internal/buildinfo`, `server/internal/auth`, `server/internal/store` (`cmd/admin`).
- **Dipanggil oleh:** `server/cmd/cendoryx` & `server/internal/httpapi/updates.go` (memanggil updater lewat loopback HTTP + `UpdaterToken`), `server/cmd/central` (backup).
- **Kontrak bersama:** HTTP loopback dengan auth token (`updater.NewHTTPHandler`); tabel riwayat `public.update_run` & `public.backup_run` (MDM), `license_update_run` & `license_backup_run` (central).

## Perintah tes
- `cd server && go vet ./cmd/updater ./cmd/admin ./internal/updater ./internal/backup ./internal/pgdump ./cmd/loadagent ./cmd/mapfixture ./cmd/license-dev`
- `cd server && go test ./cmd/updater ./cmd/admin ./internal/updater ./internal/backup ./internal/pgdump ./cmd/loadagent ./cmd/mapfixture ./cmd/license-dev -count=1`

## Jebakan terbukti dari kode
- `cmd/admin` wajib memakai `CENDORYX_DATABASE_URL` dengan role yang boleh menulis `admin_user` (mis. `cendoryx_migrator`), bukan role runtime `cendoryx_app` (`server/cmd/admin/main.go:13-14`).
- `cmd/updater compose-self-up` menunggu 3 detik sebelum `ComposeUp(..., "updater")` agar respons `/v1/apply` sempat diterima container lama (`server/cmd/updater/main.go:54-57`).
- Di `server/Dockerfile`, `postgresql16-client` (`pg_dump`) hanya di-install di target tertentu — pastikan target `api` vs `updater` sebelum mengandalkan backup UI di container (detail `server/Dockerfile` selain daftar target `FROM` belum dipastikan).
- Stack Compose produksi (`deploy/compose.prod.yml` dan `deploy/compose.license-server.yml`) tidak menjalankan container self-updater; upgrade dilakukan manual lewat `deploy/docker-update.sh` / `deploy/docker-update-license-server.sh`.
- Updater native tidak menjalankan installer: hak `cendoryx_backup` untuk tabel/sequence baru harus datang dari `server/dev/app-role.sql` (dipakai dari paket baru, `TestBackupRoleReadsAfterNativeUpdatePG`).
- Langkah update native (`verify`, `backup`, `install`, `migrate`, `check`) ditulis dan di-fsync ke `updater-backups/journal.json` sebelum dimulai (`journal.go`). Saat menyala, updater menyelesaikan sekali catatan itu, atau riwayat `running` tanpa catatan dan tanpa `updater-pending.json`. Mati di `verify`/`backup` = tidak ada yang diganti; di `install`/`migrate` = `.old`, folder migrasi, dan dump dikembalikan; di `check` = versi baru yang sehat diterima; saat memulihkan (`restore`) = diulang dari dump yang sama. Windows: sesudah msiexec hanya `updater-pending.json` yang dinilai.
- Linux: server dihentikan SEBELUM dump; dump dibuktikan dengan `pg_restore --list`; `.old` lama dihapus sebelum `install`. Cadangan dan pemulihan database masing-masing 60 menit, langkah lain 10 menit (tenggat pemanggil diabaikan).
- `RunRecord`: `step`, `step_at`, `reason_code`, `detail` (hanya angka, nama migrasi, SQLSTATE), `data_unchanged`, `recovered`. `rolled_back` hanya bila versi asal menjawab `/readyz`. Penilai hasil: `updateAdvice`/`UpdateKind` (`internal/central/tasks.go`, `web/src/lib/updateAdvice.ts`), dipatok `web/dev/update-advice-cases.json`; catatan tanpa field itu dinilai dengan aturan lama.
- Tes titik putus tanpa PostgreSQL: `go test ./internal/updater -run "Interrupted|Backup|Binary|StaysDown|Windows|StepLog"` (`journal_test.go`, database palsu lewat `export_test.go`).
- Updater native berjalan root, server berjalan sebagai pemilik folder data. Saat mulai, sesudah menerbitkan APK, dan tiap menyimpan riwayat, updater menyerahkan `CENDORYX_UPDATER_APK_DIR` dan `updater-history.json` yang milik root ke pemilik folder data (`adoptForService`: tanpa mengikuti symlink, tanpa mengubah mode, hanya milik root). Ini juga memperbaiki sisa updater 0.4.0, yang menerbitkan APK sebagai root sebelum mengganti dirinya. `updater-backups` tetap milik root; grup pemilik folder data boleh membaca (0750/0640, `shareWithService`) supaya backup server 0.4.0 sesudah Rollback tidak gagal, tetapi tidak boleh mengubahnya karena root memulihkan dari sana. Backup dari layar tetap melewatinya. Tes butuh root Linux: `go test ./internal/updater -run 'ServiceAccount|AfterAnUpdate'`.
- Backup dari layar: staging di folder tujuan (bukan `/tmp`); tanpa `backups`, `maps-cache`, `updater-backups`, `updater-cache`, dan `CENDORYX_MAP_DIR`; APK di luar data dir masuk `apk.tar.gz`. Di Docker bootstrap dibentuk dari env (`EnvBootstrap`) dan hanya ikut bila frasa sandi diisi; tanpa frasa sandi `MASTER_KEY` tidak pernah ditulis (`server/internal/backup/backup.go`).
- Update dari dashboard Windows menjalankan updater dan `setup.ps1` versi TERPASANG; hanya perintah `RunPreUpgrade` di MSI baru yang menjangkaunya. Uji berkas terkunci: `deploy/windows/test/check-backup-locked.ps1` (PS 5.1; modul Compress-Archive lewat `-Command` melewati berkas terkunci tanpa galat bila tanpa `-ErrorAction Stop`).
- Riwayat update di dashboard gabungan baris database dan `updater-history.json`, dipasangkan lewat ID run updater (waktu mulainya beda). Alasan gagal dari `setup.ps1` (`FAILED:` di log msiexec) ditambahkan sebagai ` [installer: ...]`.
- "Backup sebelum update gagal" hanya dikenali dari baris keluaran `WixQuietExec:  ERROR the update was stopped: ...`; jangan menulis frasanya utuh di wxs (log verbose mengutip perintah). Batas yang diterima: updater di bawah 0.5.0 mencari frasa itu di 4 MB terakhir log, termasuk dump paket lama yang dilepas, jadi pembaruan 0.4.0 ke 0.5.0 yang gagal setelah cadangan berhasil masih bisa berlabel "cadangan gagal"; buktinya `ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-<waktu UTC>.zip`.
- Restore Windows hanya mengganti data: `backups`, `updater-cache` (sumber MSI versi terpasang), dan `updater-logs` dipertahankan. Uji: `deploy/windows/test/check-restore-keeps.ps1`.
