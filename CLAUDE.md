# CLAUDE.md — Cendoryx MDM

Panduan kerja ringkas untuk agent. Peta detail per modul ada di `docs/modules/`.

## Aturan wajib
- **Batas kebenaran:** pre-pilot, bukan produksi. Wire format saat ini JSON tulisan tangan, bukan protobuf (`proto/` hanya model rujukan).
- **Keamanan & RLS:** `server/internal/store` wajib `set_config('app.tenant_id', $1, true)` di tiap transaksi; jangan ambil `tenant_id` dari request. Terapkan `server/dev/app-role.sql` setelah tiap migrasi.
- **Jangan simpan/salin secret atau isi `.env`.** Kunci signing/CA/keystore dikelola di luar Git.
- **Dashboard (`web/`):** jangan hard-code teks UI (pakai `t('...')`), warna, font, atau durasi animasi (pakai token `web/src/styles/index.css`). Pastikan paritas `en.ts` vs `id.ts`.
- **Visual & UX (`DESIGN.md`):** kuning safety hanya sebagai fill, status selalu LED + kata, kontras WCAG AA (operator ≥ 7:1), font dibundel lokal untuk mode air-gapped.
- **Wipe & keamanan agent Android:** perintah `wipe` tidak boleh dieksekusi atau di-ack otomatis (`agent-android/README.md`).
- **Same-site cookie:** cookie sesi `SameSite=Strict`; gunakan `localhost` di kedua sisi saat dev (jangan campur `localhost` dan `127.0.0.1`).
- **Data sampel:** jangan sajikan angka sampel/demo sebagai data live.
- **Migrasi:** append-only berurutan (`0001_...` dst.); jangan edit migrasi lama yang sudah dipakai.

## Perintah build / test / lint
Sesuai manifest dan `.github/workflows/ci.yml`:
- **server:** `cd server && gofmt -l . && go vet ./... && go build ./... && go test ./... -count=1`
  - Integrasi PG: PostgreSQL 16 + `migrations/*.sql` + `server/dev/app-role.sql` + `bash dev/init-test-db.sh` (set `CENDORYX_TEST_DATABASE_URL`, `CENDORYX_TEST_MIGRATOR_URL`, `CENDORYX_CENTRAL_TEST_DATABASE_URL`, `CENDORYX_TEST_PG_BIN`).
  - Smoke load: `cd server && bash dev/loadagent-smoke.sh`
- **web:** `cd web && pnpm install --frozen-lockfile && node dev/check-i18n.mjs && pnpm typecheck && pnpm build && pnpm build:file`
  - Dev: `cd web && pnpm dev` | TOTP: `cd web && node dev/totp.test.cjs` | E2E: `cd web && node dev/e2e-<nama>.cjs`.
- **agent-windows:** `cd agent-windows && gofmt -l . && go vet ./... && GOOS=linux go vet ./... && go test ./... -count=1`
- **agent-android:** `cd agent-android && ./gradlew :app:assembleDebug :app:testDebugUnitTest :app:lintDebug` (JDK 17, `compileSdk` 34, Gradle 8.14.3).
- **proto:** `cd proto && buf lint && buf build` (PR: `buf breaking --against "../.git#ref=origin/main,subdir=proto"`).

## Peta modul — kerja di X, mulai dari Y, baca Z
| Area kerja | Mulai dari | Dokumen modul |
|---|---|---|
| HTTP API, auth/RBAC/TOTP, setup wizard, webui, mappack, notify | `server/internal/httpapi/handler.go` | `docs/modules/server-api.md` |
| PKI, mTLS, attestation, APK, policy rules, OEMConfig, remote relay | `server/internal/httpapi/routes.go` | `docs/modules/server-agent-security.md` |
| PostgreSQL 16, RLS, migrasi MDM, `SignalHub` LISTEN/NOTIFY | `server/internal/store/pg.go` | `docs/modules/server-store.md` |
| License Server, `cmd/central`, phone-home, remote task, rilis | `server/cmd/central/main.go` | `docs/modules/server-central.md` |
| Updater transaksional, backup/restore, `cmd/admin`, CLI utilitas | `server/cmd/updater/main.go` | `docs/modules/server-updater.md` |
| Dashboard React (`web/src/`, `web/dev/`) | `web/src/app/router.tsx` | `docs/modules/web.md` |
| Agent Android Kotlin Device Owner (`agent-android/`) | `agent-android/README.md` | `docs/modules/agent-android.md` |
| Agent Windows Go Service + WiX MSI (`agent-windows/`) | `agent-windows/main.go`, `agent-windows/agent.go` | `docs/modules/agent-windows.md` |
| Kontrak agent & rujukan Protobuf v1 (`proto/`) | `docs/protocol/agent-v1.md` | `docs/modules/proto.md` |
| Installer native, Docker Compose, skrip operasi (`deploy/`) | `deploy/linux/README.md`, `deploy/windows/README.md` | `docs/modules/deploy.md` |

## Aturan navigasi
- Mulai dari modul yang kena: buka entry point, kode fitur, dan tes terdekat; ikuti caller/kontrak ke modul lain hanya jika perubahan melintasi batas modul. Tautan di sini rujukan sesuai kebutuhan, bukan daftar wajib baca.
- Gunakan kode dan tes untuk perilaku saat ini; buka ADR relevan di `docs/decisions/README.md` untuk alasan desain dan cek apakah sudah digantikan. Jangan baca seluruh ADR, plan, prompt, atau audit di awal.
- Cari simbol/path di modul terkait dulu dan batasi hasil ke file yang perlu dibaca; jaga solusi minimal tanpa mengorbankan keamanan atau tes, dan balas ringkas dalam bahasa pengguna.
- Domain/glosarium: `CONTEXT.md`, `docs/glossary.md`. Produk/visual: `PRODUCT.md`, `DESIGN.md`. Dokumen lama yang sebagian usang (verifikasi ke kode): `docs/architecture.md`, `docs/dev-environment.md`, `docs/api-contract.md`.
