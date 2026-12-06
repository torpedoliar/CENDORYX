# Lingkungan Development & Lab Lokal — Cendoryx

Dicek 2026-10-30 di mesin developer (Windows).

| Tool | Status | Dipakai untuk |
|---|---|---|
| Go 1.26 | ✅ terpasang | server, agent Windows |
| Node 25 + pnpm 10 | ✅ terpasang | dashboard |
| Docker | ✅ terpasang | PostgreSQL dev (`server/docker-compose.yml`) & lab lokal (`deploy/compose.prod.yml`) |
| Git | ✅ terpasang | |
| JDK 17/21 | ⚠️ baru JDK 8 — perlu upgrade | agent Android (Gradle/AGP) |
| Android Studio + SDK + Emulator | ❌ belum | agent Android (Fase 1) |
| Buf CLI | ❌ belum — `go install github.com/bufbuild/buf/cmd/buf@latest` | Protobuf |
| sqlc | ❌ belum — `go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest` | query DB |

## Peran Docker Compose (`server/docker-compose.yml` vs `deploy/compose.prod.yml`)

- **`server/docker-compose.yml`:** menjalankan PostgreSQL 16 lokal untuk pengujian unit/integrasi Go dan dashboard dev.
- **`deploy/compose.prod.yml` dan `deploy/.env.example`:** stack kontainer lengkap (PostgreSQL + migrate + API + web nginx + updater sidecar) **KHUSUS untuk developer dan lab lokal**, **bukan** untuk deployment produksi pelanggan. Alasan teknis terverifikasi:
  1. **Wizard `/setup` tidak aktif:** `CENDORYX_DATA_DIR` tidak diset di `deploy/compose.prod.yml`, sehingga server tidak membuat `setup-code.txt` dan tidak mencetak kode setup ke log (`server/cmd/cendoryx/setup.go`). Bootstrap tenant/admin di lab Compose dilakukan lewat `cendoryx-admin` atau skrip seed.
  2. **Backup UI tidak berjalan di container `api`:** image `api` (`server/Dockerfile` target `api`) tidak menyertakan `pg_dump` (`postgresql16-client` hanya ada di target `updater`). Di lab Compose, gunakan `deploy/backup.sh` atau `deploy/backup.ps1` dari host.
  3. **Pembaruan satu-klik membutuhkan registry publik / manifest bertanda tangan:** default Compose memakai image `:local`, sedangkan sidecar `updater` mewajibkan pull dari `CENDORYX_IMAGE_ALLOWLIST` (`ghcr.io/`) atau bundle offline `docker-archive`.

Untuk instalasi produksi pelanggan, selalu arahkan ke installer native: [`docs/quick-start-id.md`](quick-start-id.md), [`deploy/linux/README.md`](../deploy/linux/README.md), dan [`deploy/windows/README.md`](../deploy/windows/README.md).

## Verifikasi backend (Windows)
```powershell
cd server
docker compose up -d
go vet ./... ; go test ./...                    # unit, hermetis
$env:CENDORYX_TEST_DATABASE_URL="postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
$env:CENDORYX_TEST_MIGRATOR_URL="postgres://cendoryx_migrator:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
go test ./internal/store -count=1 -v            # RLS, grant sesi, grant throttle pada PostgreSQL nyata
pwsh -File dev/e2e-throttle.ps1                 # kunci login, kedaluwarsa, kuota per klien (21 pemeriksaan)
pwsh -File dev/e2e-recovery.ps1                 # buka-kunci, reset password, reset TOTP (16 pemeriksaan)
```
Skrip E2E membangun `cendoryx.exe` dan `totp.exe` di `server/` (keduanya diabaikan Git) lalu menjalankan tiga server berumur pendek di `127.0.0.1:18778`.

## Mencoba login dari dashboard
```powershell
cd server; go build -o ./cendoryx.exe ./cmd/cendoryx; go build -o ./totp.exe ./cmd/totp
$env:CENDORYX_DATABASE_URL="postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
$env:CENDORYX_AUTH_ENABLED="1"
$env:CENDORYX_LISTEN_ADDR="localhost:18778"        # "localhost", agar cookie SameSite=Strict ikut terkirim
$env:CENDORYX_ALLOWED_ORIGINS="http://localhost:5173"
./cendoryx.exe

# terminal lain
cd web; pnpm dev
```
Buka `http://localhost:5173/?api=http://localhost:18778#/devices`, masuk dengan `owner@sinarlogam.example` + password seed + kode TOTP dari `server/totp.exe`. Jangan memakai `127.0.0.1` untuk dashboard saat API di `localhost` — itu dua situs berbeda bagi browser, dan cookie tidak akan dikirim (ADR 0022).

## Perangkat uji
- Saat ini **tidak ada perangkat fisik**.
- Fase 0–1: **Android Emulator** API 26 (Android 8.0) & API 34. Device Owner di emulator: `adb shell dpm set-device-owner <komponen>` pada emulator yang baru (tanpa akun).
- **Sebelum Fase 2:** minimal 1 Zebra (seri TC, boleh bekas) untuk OEMConfig/StageNow; idealnya 1 Honeywell.
