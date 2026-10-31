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

## Perangkat uji
- Saat ini **tidak ada perangkat fisik**.
- Fase 0–1: **Android Emulator** API 26 (Android 8.0) & API 34. Device Owner di emulator: `adb shell dpm set-device-owner <komponen>` pada emulator yang baru (tanpa akun).
- **Sebelum Fase 2:** minimal 1 Zebra (seri TC, boleh bekas) untuk OEMConfig/StageNow; idealnya 1 Honeywell.
