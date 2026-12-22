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
  - Integrasi PG: siapkan PostgreSQL 16 + `migrations/*.sql` + `server/dev/app-role.sql` + `bash dev/init-test-db.sh` (set `CENDORYX_TEST_DATABASE_URL`, `CENDORYX_TEST_MIGRATOR_URL`, `CENDORYX_CENTRAL_TEST_DATABASE_URL`, `CENDORYX_TEST_PG_BIN`).
  - Smoke load: `cd server && bash dev/loadagent-smoke.sh`
- **web:** `cd web && pnpm install --frozen-lockfile && node dev/check-i18n.mjs && pnpm typecheck && pnpm build && pnpm build:file`
  - Dev: `cd web && pnpm dev` | Test TOTP: `cd web && node dev/totp.test.cjs` | E2E: `cd web && node dev/e2e-<nama>.cjs` (butuh API + Vite berjalan kecuali `e2e-demo-gate`).
- **agent-windows:** `cd agent-windows && gofmt -l . && go vet ./... && GOOS=linux go vet ./... && go test ./... -count=1`
- **agent-android:** `cd agent-android && ./gradlew :app:assembleDebug :app:testDebugUnitTest :app:lintDebug` (JDK 17, `compileSdk` 34, Gradle 8.14.3).
- **proto:** `cd proto && buf lint && buf build` (PR: `buf breaking --against "../.git#ref=origin/main,subdir=proto"`).

## Peta modul — kerja di X, baca Y
| Area kerja | Dokumen modul |
|---|---|
| HTTP API, auth/RBAC/TOTP, setup wizard, webui, mappack, notify | `docs/modules/server-api.md` |
| PKI, mTLS enrollment, attestation, APK, policy rules, managed config, remote relay | `docs/modules/server-agent-security.md` |
| PostgreSQL 16, RLS, migrasi MDM, `SignalHub` LISTEN/NOTIFY | `docs/modules/server-store.md` |
| License Server, `cmd/central`, phone-home, remote task, lisensi & rilis | `docs/modules/server-central.md` |
| Updater transaksional, backup/restore, `cmd/admin`, CLI utilitas | `docs/modules/server-updater.md` |
| Dashboard React (`web/src/`, `web/dev/`) | `docs/modules/web.md` |
| Agent Android Kotlin Device Owner (`agent-android/`) | `docs/modules/agent-android.md` |
| Agent Windows Go Service + WiX MSI (`agent-windows/`) | `docs/modules/agent-windows.md` |
| Kontrak rujukan Protobuf v1 (`proto/`) | `docs/modules/proto.md` |
| Installer native, Docker Compose, skrip operasi (`deploy/`) | `docs/modules/deploy.md` |

## Rujukan tambahan
- Domain & glosarium: `CONTEXT.md`, `docs/glossary.md`
- Produk & kontrak visual: `PRODUCT.md`, `DESIGN.md`
- Dokumen lama yang sebagian usang (verifikasi ke kode): `docs/architecture.md`, `docs/dev-environment.md`, `docs/api-contract.md`
