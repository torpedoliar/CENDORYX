# Task 16 Updater Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Mengimplementasikan `cendoryx-updater` (Linux systemd + Windows Service), alur update & rollback otomatis untuk `cendoryx` dan `cendoryx-license-server`, hak update per lisensi (`maintenance_until`), publikasi APK agent ke kanal pilot semua tenant aktif, rollout persen self-update agent, varian Docker pull per digest, dan UI Pengaturan → Pembaruan.

**Architecture:** `server/internal/release` menangani verifikasi entitlement `maintenance_until` & paket offline/digest; `server/internal/updater` & `server/cmd/updater` mengorkestrasi 9-langkah update dengan rollback binary + DB atomik melalui API lokal terautentikasi Bearer token; MDM (`httpapi`/`settings`/`store`) dan Server Lisensi (`licenseserver`) masing-masing mengintegrasikan katalog rilis, jendela pemeliharaan, dan UI Pembaruan.

**Tech Stack:** Go 1.24, PostgreSQL 16 (`pg_dump`/`pg_restore`/`psql`), React + TypeScript + Vite (`web/`), systemd / Windows Service, Docker Compose.

## Global Constraints
- `go build` / `go test -c` wajib `-buildvcs=false`; kompilasi `.test.exe` ke `E:\gotmp-k2\`.
- Kerja lokal di `main`, jangan pernah push.
- Salin `web/dist-file/index.html` ke `Cendoryx-Mockup.html` setelah perubahan web.
- Uji dulu (TDD RED -> GREEN -> verify).

---

### Subtask 1: Entitlement Lisensi & Dukungan Paket/Digest di `internal/release`
- **Files:** `server/internal/release/{manifest.go,entitlement.go,manifest_test.go}`
- [ ] Tulis tes unit `entitlement_test`: perpetual lewat `maintenance_until` hanya meloloskan rilis `<= maintenance_until`; menolak rilis yang melampaui `maintenance_until`; `min_from_version` lebih baru dari current version ditolak; ekstraksi & verifikasi arsip paket offline (`.tar.gz`/`.zip`) menolak manifest/SHA-256 rusak; verifikasi artefak `kind: "docker"` ber-digest `sha256:...`.
- [ ] Jalankan tes (pastikan merah), lalu implementasikan, dan verifikasi lulus.

### Subtask 2: Engine & Service `server/internal/updater` + `server/cmd/updater`
- **Files:** `server/internal/updater/{config.go,updater.go,http.go,service_windows.go,service_other.go,updater_test.go}`, `server/cmd/updater/main.go`
- [ ] Tulis tes di `updater_test.go` (memakai skrip/binary uji nyata & PostgreSQL 16!):
  - Upgrade v0.1 -> v0.2 sukses (`/readyz` + `/v1/version` = `0.2.0`, binary `.old` tersimpan, APK agent diterbitkan ke kanal `pilot` di semua tenant aktif).
  - Migrasi gagal -> rollback otomatis binary `.old`, `migrations.old`, dan DB pulih.
  - Health check / version gagal setelah start -> rollback otomatis binary `.old` + restore DB dari dump pra-update, `/readyz` kembali `0.1.0`.
  - Paket palsu / signature salah / SHA-256 rusak ditolak sebelum stop service.
  - Autentikasi kanal lokal (tanpa/salah token Bearer ditolak `401`).
  - Varian Docker pull per digest (`FakeDockerRunner` &/atau CLI command runner teruji).
- [ ] Jalankan RED check -> implementasikan -> pastikan semua tes lulus termasuk PG16 real dump/migrate/restore test!

### Subtask 3: Integrasi Backend MDM (`migrations/0047`, `settings`, `store`, `httpapi`, `agent_loop`) & Server Lisensi (`migrations-central/0005`, `licenseserver`)
- **Files:**
  - `server/migrations/0047_updater_and_agent_rollout.sql`
  - `server/migrations-central/0005_license_server_updates.sql`
  - `server/internal/{config,settings,store}/...` (`update_run`, `updates.*`, `agent.update_channel`, `agent.update_rollout_percent`, deterministic hash bucket)
  - `server/internal/httpapi/{updates.go,updates_test.go,agent_loop.go,instance_settings.go,handler.go}`
  - `server/internal/licenseserver/{updates.go,releases.go,settings.go,store.go,memstore.go,server.go,updates_test.go}` & `server/cmd/{cendoryx,central}/main.go`
- [ ] Tulis tes di `httpapi/updates_test.go` (RBAC instance admin, filter `maintenance_until`, rollout persen deterministik `0%/25%/100%` per device, trigger update & unggah paket offline ke updater lokal, riwayat) & `licenseserver/updates_test.go` (`POST /v1/installations/releases` signed fetch + artifact download, self-update endpoint Server Lisensi memakai updater yang sama).
- [ ] Pastikan migrasi `0047` & `0005` tetap expand-only terhadap binary `N-1` (`c69c0b4`).

### Subtask 4: UI Pengaturan → Pembaruan (Web MDM + UI Server Lisensi) & Build/Installer Wiring
- **Files:**
  - `web/src/lib/api.ts`, `web/src/pages/settings/{UpdatesPanel.tsx,InstanceSettingsCard.tsx}`, `web/src/i18n/{en.ts,id.ts}`, `Cendoryx-Mockup.html`
  - `server/internal/licenseserver/ui/{index.html,app.js}` (panel Self-Update di tab Pengaturan Server Lisensi)
  - `deploy/{docker-update.sh,compose.prod.yml,build-release.ps1,build-windows-release.ps1,build-license-server-release.ps1,build-license-server-windows.ps1,linux/install.sh,linux/install-license-server.sh,windows/setup.ps1,windows/setup-license-server.ps1,windows/cendoryx-server.wxs,windows/cendoryx-license-server.wxs}`
- [ ] Verifikasi web: `tsc -b`, `node dev/check-i18n.mjs`, `pnpm build`, `pnpm build:file`, `node dev/e2e-demo-gate.cjs`, salin mockup.
- [ ] Demo & Verifikasi end-to-end:
  - Demo UI Chrome live (MDM Settings -> Pembaruan + Server Lisensi UI): v0.1 -> v0.2 update dari UI & update yang sengaja dirusak rollback ke v0.1, cek perpetual `maintenance_until`, rollout persen agent & masuknya APK ke katalog `pilot`.
  - Uji Linux container systemd (update & rollback) dan Windows build MSI + `check-unelevated` + Windows upgrade/rollback lokal.
  - Uji expand/contract (`test-expand-contract.ps1`) terhadap `c69c0b4`.
