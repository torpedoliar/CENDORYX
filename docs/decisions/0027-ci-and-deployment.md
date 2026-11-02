# ADR 0027: CI di GitHub Actions dan deployment single-host berbentuk produksi

**Status:** Diterima (2026-11-02). Aliran A (Platform), Gelombang 1.

## Masalah
Sampai sekarang semua pemeriksaan (`go vet`, tes integrasi PostgreSQL, `tsc`, paritas i18n) hanya dijalankan manual di mesin pengembang. Dengan lima aliran kerja paralel, integrator butuh gerbang otomatis yang sama untuk setiap branch. Selain itu belum ada cara menjalankan API di luar `go run`: tidak ada image, tidak ada compose produksi, tidak ada backup.

## Keputusan

### 1. Yang ditegakkan CI (`.github/workflows/ci.yml`)
Berjalan pada `push` dan `pull_request` ke `main`, tiga job paralel; semuanya harus hijau.

| Job | Isi | Gagal bila |
|---|---|---|
| `server` | Go dari `server/go.mod`; service `postgres:16` (`cendoryx_migrator` / `local-development-only` / `cendoryx`, hanya hidup selama job); **semua** `server/migrations/*.sql` diterapkan berurutan lalu `server/dev/app-role.sql` lewat `psql -v ON_ERROR_STOP=1`; `go run ./cmd/seed`; `gofmt -l`; `go vet ./...`; `go build ./...`; `go test ./... -count=1`; `docker build` image | migrasi error, kode tidak terformat, vet/tes gagal, image tidak bisa dibangun |
| `web` | pnpm 10 + Node LTS; `pnpm install --frozen-lockfile`; `node dev/check-i18n.mjs`; `pnpm exec tsc --noEmit`; `pnpm build` | lockfile tidak sinkron, kunci `en`/`id` berbeda, error tipe, build gagal |
| `proto` | `bufbuild/buf-action` (buf 1.75.0, `setup_only`); `buf lint` dan `buf build` di `proto/`; pada PR juga `buf breaking` terhadap `main` | aturan lint `STANDARD` dilanggar, proto tidak terkompilasi, perubahan wire-incompatible (`FILE`) |

Catatan penting:
- **Tes integrasi berjalan sebagai `cendoryx_app`.** `CENDORYX_TEST_DATABASE_URL` memakai role least-privilege dengan password dev dari `app-role.sql` (`local-development-only`), sehingga RLS benar-benar ditegakkan; `CENDORYX_TEST_MIGRATOR_URL` hanya dipakai untuk membuktikan tulis ditolak constraint. Tanpa kedua variabel itu tes store akan *skip* — di CI keduanya selalu diset, jadi skip tidak mungkin terjadi diam-diam.
- **Seed wajib.** Tes store membaca tenant dan perangkat dari `cmd/seed`; job menjalankannya setelah migrasi.
- **Migrasi baru otomatis ikut.** Job mengambil glob `migrations/*.sql` dalam urutan byte (`LC_ALL=C`), jadi `0006_*`/`0007_*` dari aliran B/C langsung diuji tanpa mengubah workflow. Grant baru wajib masuk `app-role.sql`, kalau tidak tes sebagai `cendoryx_app` gagal — itu memang tujuannya.
- **Paritas i18n.** Tipe `Shape<typeof en>` sudah menolak kunci yang *hilang* di `id.ts`, tetapi tidak menolak kunci *tambahan*. `web/dev/check-i18n.mjs` men-transpile kedua file dengan `typescript.transpileModule`, membandingkan semua jalur daun, dan mencetak jalur yang berbeda.
- **Proto.** `proto/buf.yaml` (v2, lint `STANDARD`, breaking `FILE`) sudah ada dan lolos **tanpa pengecualian aturan**. `buf format` *tidak* ditegakkan: file proto saat ini memakai pesan satu baris (`message X { ... }`) yang akan diformat ulang; mengubahnya di luar kepemilikan aliran A, jadi diserahkan ke pemilik proto.
- **web/package.json tidak punya `packageManager`.** Versi pnpm dipatok ke mayor 10 (lockfile v9). Menambah field tersebut adalah perubahan file bersama, jadi tidak dilakukan di aliran ini.

### 2. Image API (`server/Dockerfile`)
- Multi-stage: `golang:1.26-alpine` membangun `./cmd/cendoryx` dan `./cmd/admin` dengan `CGO_ENABLED=0 -trimpath -ldflags="-s -w"` (biner statis).
- Runtime `alpine:3.22`, user non-root `10001:10001`, hanya `ca-certificates` + `tzdata`. Alpine dipilih daripada distroless agar `wget` busybox bisa menjadi healthcheck `/healthz` tanpa menambah subcommand ke biner.
- `CENDORYX_LISTEN_ADDR=0.0.0.0:8080` (default proses `127.0.0.1` tidak bisa dijangkau dari luar container). `CMD` (bukan `ENTRYPOINT`) agar CLI pemulihan bisa dijalankan dari image yang sama: `docker compose run --rm api cendoryx-admin list` (dengan `CENDORYX_DATABASE_URL` role migrator, sesuai ADR 0023).

### 3. Deployment (`deploy/`)
`docker compose --env-file deploy/.env -f deploy/compose.prod.yml up -d --build` menjalankan tiga service:

| Service | Peran |
|---|---|
| `postgres` | `postgres:16`, volume bernama `pgdata`, **tanpa port yang dipublikasi**, password superuser dari `CENDORYX_MIGRATOR_DB_PASSWORD` (wajib; compose menolak start bila kosong — tidak ada default). |
| `migrate` | Sekali jalan (`deploy/migrate.sh`): menerapkan migrasi yang belum tercatat di `cendoryx_deploy.applied_migration` (schema terpisah, tidak terlihat oleh role runtime), membuat `cendoryx_app` dengan password dari `CENDORYX_APP_DB_PASSWORD` **sebelum** `app-role.sql` (jadi password dev di file itu tidak pernah dipakai di produksi), menerapkan `app-role.sql`, lalu menyetel ulang password — mengganti variabel dan menjalankan ulang job = rotasi password. Idempoten. |
| `api` | Image dari Dockerfile; terhubung **sebagai `cendoryx_app`** (NOBYPASSRLS), `CENDORYX_AUTH_ENABLED=1`; port hanya di `127.0.0.1`; `read_only`, `cap_drop: ALL`, `no-new-privileges`; healthcheck `/healthz`; start hanya setelah `migrate` sukses. |

`deploy/.env.example` adalah templat tanpa rahasia; `deploy/.env` dan `deploy/backups/` di-ignore.

**Backup:** `deploy/backup.sh` / `deploy/backup.ps1` menjalankan `pg_dump -Fc` di dalam container sebagai `cendoryx_migrator` (superuser, sehingga `FORCE ROW LEVEL SECURITY` tidak menyembunyikan baris) dan menyalin `cendoryx-YYYYMMDD-HHMMSS.dump` (UTC) ke `deploy/backups/`. File dump tidak melewati pipe shell (PowerShell merusak stream biner). Langkah restore ada di kepala kedua skrip: hentikan `api`, `pg_restore --clean --if-exists`, jalankan ulang `migrate` (role adalah objek cluster, tidak ikut dump), start `api`.

## Yang BELUM dicakup (jujur)
- **Terminasi TLS.** API hanya mendengar HTTP di `127.0.0.1`. Reverse proxy (Caddy/nginx/Traefik) di host wajib menangani TLS, menimpa `X-Forwarded-For` (baru kemudian `CENDORYX_TRUST_PROXY=1`), dan meneruskan `X-Forwarded-Proto` agar cookie bertanda `Secure`. Konfigurasi proxy belum ada di repo.
- **Secrets manager.** Rahasia ada di file `.env` pada host (izin file dijaga operator). Belum ada Vault/SOPS/Docker secrets, belum ada rotasi otomatis. Password role `cendoryx_app` harus URL-safe karena masuk ke URL koneksi.
- **Multi-replica.** Satu instance API: throttle per-klien ada di memori proses (ADR 0020), jadi menambah replica melemahkan batasnya. Tidak ada load balancer, tidak ada Postgres HA/replikasi, tidak ada failover.
- **Backup terjadwal & offsite.** Skrip harus dipanggil cron/Task Scheduler; enkripsi, retensi, salinan offsite, dan PITR (WAL archiving) belum ada.
- **Dashboard web** belum dikemas di compose produksi; `pnpm build` menghasilkan `web/dist` yang harus disajikan oleh proxy di domain yang *same-site* dengan API (ADR 0022).
- **Migrasi bukan alat migrasi penuh.** Tidak ada rollback/down; pencatatan berdasar nama file. Database yang sudah dimigrasi manual sebelum `migrate.sh` dipakai harus diisi tabel `applied_migration` terlebih dahulu.
- **Publikasi image** ke registry dan penandatanganan image belum ada; CI hanya membuktikan image bisa dibangun.
- **Workflow belum pernah berjalan di GitHub.** Disimulasikan lokal (lihat di bawah), tetapi baru terbukti setelah push pertama.

## Verifikasi saat keputusan dibuat
- Langkah job `server` direplikasi pada Postgres 16 baru yang terpisah (bukan DB dev bersama): 5 migrasi + `app-role.sql` sukses, seed, `go vet` bersih, `go test ./... -count=1` lulus, 12 tes store integrasi PASS sebagai `cendoryx_app`.
- `pnpm install --frozen-lockfile`, `node dev/check-i18n.mjs` (1171 kunci), `tsc --noEmit`, `pnpm build` lulus; checker juga dibuktikan gagal (exit 1) pada kunci hilang dan kunci tambahan.
- `buf lint` dan `buf build` (buf 1.75.0 via Docker) lulus; workflow lolos `actionlint`.
- `docker build` sukses (image ±12 MB konten, user `10001`). Stack `compose.prod.yml` dinaikkan dengan nama project terpisah: `api` healthy, `/healthz` 200, `/readyz` ready, `/v1/devices` 401; `migrate` idempoten saat dijalankan ulang; `cendoryx_app` hanya menerima password dari env (password dev ditolak); filesystem container read-only; backup `.ps1` dan `.sh` menghasilkan dump; restore menghapus baris probe dan API kembali ready.
