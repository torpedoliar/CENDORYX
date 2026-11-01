# Lingkungan Development — Cendoryx

Dicek 2026-10-30 di mesin developer (Windows).

| Tool | Status | Dipakai untuk |
|---|---|---|
| Go 1.26 | ✅ terpasang | server, agent Windows |
| Node 25 + pnpm 10 | ✅ terpasang | dashboard |
| Docker | ✅ terpasang | PostgreSQL, NATS, MinIO (dev) |
| Git | ✅ terpasang | |
| JDK 17/21 | ⚠️ baru JDK 8 — perlu upgrade | agent Android (Gradle/AGP) |
| Android Studio + SDK + Emulator | ❌ belum | agent Android (Fase 1) |
| Buf CLI | ❌ belum — `go install github.com/bufbuild/buf/cmd/buf@latest` | Protobuf |
| sqlc | ❌ belum — `go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest` | query DB |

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
