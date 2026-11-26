# Task 22 — Remote View Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Mengaktifkan live screen viewing (Remote View) untuk peran `owner`/`admin`/`helpdesk` pada edisi Enterprise melalui relay WebSocket mTLS RFC 6455 native, encoder H.264 `MediaCodec` + cadangan JPEG di Android, dan player WebCodecs `<canvas>` + cadangan JPEG di browser.

**Architecture:** Browser membuka `POST /v1/devices/{id}/remote-sessions` lalu tersambung ke `/v1/devices/{id}/remote-sessions/{sid}/ws` pada listener utama; server mengirim command `remote_session` yang membangunkan agen via `SignalHub`, lalu agen terhubung ke `/v1/agent/remote-sessions/{sid}/ws` lewat mTLS. Hub memori di server membatasi 1 viewer per perangkat, merelay binary frame 14-byte dengan antrean terbatas (`cap = 6`, drop frame delta/JPEG saat lambat), menjaga ping/pong serta idle timeout 5 menit, dan mencatat audit mulai/selesai.

**Tech Stack:** Go stdlib (`net/http` `ResponseController.Hijack`, `pgx/v5`), PostgreSQL 16, Kotlin (`MediaProjection`, `MediaCodec`, `ImageReader`, `SSLSocket`), React + TypeScript + WebCodecs `VideoDecoder` + Playwright.

**Spec:** `docs/superpowers/specs/2026-11-26-task22-remote-view-design.md`

## Global Constraints

- Tanpa dependensi baru di `server/go.mod` maupun `agent-android/app/build.gradle.kts` (build Gradle wajib tetap bisa `--offline`).
- Bahasa UI `en` dan `id` harus seimbang (`node dev/check-i18n.mjs`), `Cendoryx-Mockup.html` disalin dari `web/dist-file/index.html`.
- Tes Go dijalankan terhadap PostgreSQL (`cendoryx_test`), `-buildvcs=false`, dan `server/dev/test-expand-contract.ps1` wajib lolos terhadap migrasi `0051`.
- Tidak ada silent-bypass izin OS: `MediaProjection` memakai prompt standar via `RemoteConsentActivity` (kompatibel jika `PROJECT_MEDIA` sudah di-grant via MX/`appops`).

---

### Task A: Migrasi `0051`, RBAC `remote.control`, Edisi Gate & Store

**Files:**
- Create: `server/migrations/0051_remote_view.sql`
- Modify: `server/dev/app-role.sql`
- Modify: `server/internal/auth/rbac.go` & `server/internal/auth/auth_test.go`
- Modify: `server/internal/store/command.go` & `server/internal/store/command_test.go`
- Create: `server/internal/store/remote.go` & `server/internal/store/remote_test.go`

**Interfaces:**
- Produces:
  - `auth.CapRemoteControl = Capability("remote.control")` (granted ke `owner`, `admin`, `helpdesk`)
  - `store.CommandRemoteSession = "remote_session"` (`session_id` UUID, `max_idle_seconds` `30..1800`)
  - `store.RemoteSessionStore`: `CreateRemoteSession`, `MarkRemoteSessionActive`, `FinishRemoteSession`, `GetRemoteSession` (dengan RLS + audit `device.remote.start`/`device.remote.stop`)

- [ ] **Step 1: RED tests**
  - `auth/auth_test.go`: cek `CapRemoteControl` (`owner`/`admin`/`helpdesk` = true, `operator_manager`/`viewer` = false).
  - `store/command_test.go`: cek `ValidateCommand("remote_session", ...)` menerima `session_id` valid + `max_idle_seconds=300` dan menolak `session_id` invalid / idle di luar rentang `30..1800`.
  - `store/remote_test.go`: PG integration test untuk `CreateRemoteSession` (mengantrekan command `remote_session` + row `pending` + audit `device.remote.start`), isolasi tenant RLS, `MarkRemoteSessionActive`, dan `FinishRemoteSession` idempoten menulis audit `device.remote.stop` sekali saja.
  - Run & amati gagal compile/test.

- [ ] **Step 2: GREEN implementation**
  - Buat `server/migrations/0051_remote_view.sql` (perluas `command_type_check` & `command_payload_shape_check` untuk `'remote_session'`, buat tabel `remote_session` ber-RLS + `FORCE ROW LEVEL SECURITY`) + tambah `GRANT SELECT, INSERT, UPDATE ON public.remote_session TO cendoryx_app;` di `server/dev/app-role.sql` dan migrasi.
  - Tambah `CapRemoteControl` ke `rbac.go`, `CommandRemoteSession` ke `command.go`, dan `store/remote.go`.
  - Init `cendoryx_test`, run `go test ./internal/auth/... ./internal/store/...` + `test-expand-contract.ps1`, pastikan PASS.

- [ ] **Step 3: Commit Task A**
  - `git add server/migrations/0051_remote_view.sql server/dev/app-role.sql server/internal/auth/ server/internal/store/ && git commit -m "feat(remote-view): add DB schema, RBAC capability, and remote session store"`

---

### Task B: Relay WebSocket RFC 6455 & Endpoint Server

**Files:**
- Create: `server/internal/remote/frame.go` & `server/internal/remote/frame_test.go`
- Create: `server/internal/remote/ws.go` & `server/internal/remote/ws_test.go`
- Create: `server/internal/remote/hub.go` & `server/internal/remote/hub_test.go`
- Create: `server/internal/httpapi/remote.go` & `server/internal/httpapi/remote_test.go`
- Modify: `server/internal/httpapi/handler.go`, `server/internal/httpapi/routes.go`, `server/cmd/cendoryx/main.go`

**Interfaces:**
- Produces:
  - `remote.EncodeFrame(Frame) []byte`, `remote.DecodeFrame([]byte) (Frame, error)` (14B header)
  - `remote.Conn` (RFC 6455 `AcceptWS`, `ReadMessage`, `WriteBinary`, `WritePing`, `Close`)
  - `remote.Hub` (`Reserve(tenantID, deviceID, sessionID, maxIdle)`, `AttachViewer`, `AttachAgent`, `Stop(sessionID, reason)`, `Close()`)
  - Routes: `POST /v1/devices/{id}/remote-sessions`, `GET /v1/devices/{id}/remote-sessions/{sid}/ws`, `POST /v1/devices/{id}/remote-sessions/{sid}/stop`, `GET /v1/agent/remote-sessions/{sid}/ws`.

- [ ] **Step 1: RED tests**
  - `internal/remote/frame_test.go`: round-trip 14B header + penolakan frame truncated/versi salah/>2 MiB.
  - `internal/remote/ws_test.go`: handshake RFC 6455 (masking/unmasking >125 & >65535 bytes, ping/pong, close frame).
  - `internal/remote/hub_test.go`: 1 viewer aktif (`409`/error viewer kedua), backpressure drop delta/JPEG saat viewer lambat tapi tetap menyimpan keyframe/config, idle timeout menutup kedua sisi.
  - `internal/httpapi/remote_test.go`: gate `CapRemoteControl` (`403` viewer/operator_manager), gate `editionGate(..., "remote_view")` (`403` professional/essential, `201` enterprise), validasi `Origin` pada viewer WS, fake agent + viewer E2E relay melalui `httptest.Server`, double-stop idempoten & audit tercatat.
  - Run `go test` → amati fail.

- [ ] **Step 2: GREEN implementation**
  - Implementasikan `frame.go`, `ws.go`, `hub.go`, `httpapi/remote.go`, sambungkan `Options.Remote` / `Options.RemoteHub` di `handler.go`, `routes.go`, dan `cmd/cendoryx/main.go` (termasuk `defer remoteHub.Close()` di shutdown!).
  - Run `go test -buildvcs=false ./...` (dengan PG `cendoryx_test`) + `go vet ./...`, pastikan semua lulus.

- [ ] **Step 3: Commit Task B**
  - `git add server/internal/remote/ server/internal/httpapi/ server/cmd/cendoryx/main.go && git commit -m "feat(remote-view): add native RFC 6455 relay hub and HTTP/agent endpoints"`

---

### Task C: Agen Android (`WsClient`, `MediaProjection` + H.264/JPEG, Banner Stop)

**Files:**
- Create: `agent-android/app/src/main/java/id/cendoryx/agent/core/RemoteFrame.kt`
- Create: `agent-android/app/src/main/java/id/cendoryx/agent/core/WsClient.kt`
- Create: `agent-android/app/src/main/java/id/cendoryx/agent/ui/RemoteConsentActivity.kt`
- Create: `agent-android/app/src/main/java/id/cendoryx/agent/sync/RemoteSessionService.kt`
- Modify: `agent-android/app/src/main/java/id/cendoryx/agent/core/Commands.kt`, `SyncEngine.kt`, `sync/AndroidCommandExecutor.kt`, `sync/PinnedSocketFactory.kt` (atau reuse TLS factory di `UrlConnectionTransport.kt`), `ui/StatusActivity.kt`, `AndroidManifest.xml`, `res/values/strings.xml`, `res/values-in/strings.xml` (jika ada)
- Test: `agent-android/app/src/test/java/id/cendoryx/agent/core/RemoteFrameTest.kt`, `WsClientTest.kt`, `CommandMappingTest.kt`

**Interfaces:**
- Consumes: `GET /v1/agent/remote-sessions/{sid}/ws` over pinned TLS + mTLS.
- Produces: `CommandAction.RemoteSession(sessionId, maxIdleSeconds)` → H.264/JPEG 14B frames ke server + notifikasi/banner **"Sesi remote aktif"** dengan **Stop**.

- [ ] **Step 1: RED tests (JVM)**
  - `RemoteFrameTest.kt`: encode/decode 14B header endianness + max payload bounds.
  - `WsClientTest.kt`: RFC 6455 handshake & binary write/read melawan `ServerSocket` lokal (verifikasi bit masking client→server + close frame bersih).
  - `CommandMappingTest.kt`: parsing valid & penolakan malformed `remote_session`.
  - Run `./gradlew :app:testDebugUnitTest --tests "*Remote*" --tests "*WsClientTest" --tests "*CommandMappingTest"` → FAIL.

- [ ] **Step 2: GREEN implementation**
  - Implementasikan `RemoteFrame.kt`, `WsClient.kt` (re-use `SSLContext`/`PinnedTrust` dari `UrlConnectionTransport.kt`), `Commands.kt`, `SyncEngine.kt`, `RemoteConsentActivity.kt`, `RemoteSessionService.kt` (`mediaProjection` FGS, H.264 `MediaCodec` max width `720px` genap, cadangan JPEG `ImageReader`, notifikasi + overlay/StatusActivity banner **"Sesi remote aktif"** + tombol Stop), update `AndroidManifest.xml` & `strings.xml`.
  - Run `./gradlew :app:assembleDebug :app:testDebugUnitTest :app:lintDebug --offline -q` → PASS.

- [ ] **Step 3: Commit Task C**
  - `git add agent-android/ && git commit -m "feat(agent): implement remote_session WebSocket stream with H264 and JPEG fallback"`

---

### Task D: Web UI Player (`RemoteViewModal`), i18n & Verifikasi Fisik TC22

**Files:**
- Modify: `web/src/lib/api.ts`
- Create: `web/src/pages/devices/RemoteViewModal.tsx`
- Modify: `web/src/pages/devices/DeviceDetail.tsx` (`LiveDevice` & `DeviceDetail`)
- Modify: `web/src/i18n/en.ts`, `web/src/i18n/id.ts`
- Create: `web/dev/e2e-remote-view.cjs`
- Modify: `Cendoryx-Mockup.html` (salin `dist-file/index.html`)

**Interfaces:**
- Consumes: `POST /v1/devices/{id}/remote-sessions`, `POST /v1/devices/{id}/remote-sessions/{sid}/stop`, WS `GET /v1/devices/{id}/remote-sessions/{sid}/ws`.

- [ ] **Step 1: Implement Web UI + i18n**
  - Tambah `startRemoteSession` & `stopRemoteSession` di `web/src/lib/api.ts`.
  - Bangun `RemoteViewModal.tsx`: decode 14B header, `VideoDecoder` WebCodecs (`avc1.42E01E` Annex-B + prepend SPS/PPS ke keyframe) & fallback `createImageBitmap` JPEG ke `<canvas>`, banner **"Sesi remote aktif"** + **Stop**, badge codec & latensi.
  - Sambungkan tombol **Remote view** pada `LiveDevice` di `DeviceDetail.tsx` (hanya aktif saat `mode === 'api'` dan status tidak offline).
  - Run `pnpm exec tsc -b && node dev/check-i18n.mjs && pnpm build && pnpm build:file && copy dist-file\index.html ..\Cendoryx-Mockup.html && node dev/e2e-demo-gate.cjs` → PASS.

- [ ] **Step 2: Chrome E2E (`e2e-remote-view.cjs`) & Physical TC22 Verification**
  - Jalankan `node web/dev/e2e-remote-view.cjs` terhadap `cendoryx` + agent simulasi / TC22.
  - Install APK debug terbaru ke TC22 (`25315524700876`), pastikan `appops` / atau tap prompt `MediaProjection` + buka Remote View TC22 di dashboard Chrome lewat proxy/tunnel `adb reverse`, cek frame non-kosong ter-render, latensi tercatat, klik **Stop** / uji idle / audit `device.remote.start` & `device.remote.stop`, lalu catat hasil di `docs/plans/2026-11-pilot-plan.md`.

- [ ] **Step 3: Commit Task D**
  - `git add web/ docs/plans/2026-11-pilot-plan.md docs/superpowers/plans/2026-11-26-task22-remote-view.md && git commit -m "feat(remote-view): add WebCodecs/JPEG dashboard player and Task 22 E2E verification"`
