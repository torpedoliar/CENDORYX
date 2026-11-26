# Task 23 — Remote Control Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Enable helpdesk/admin users to send remote touch (`tap`, `swipe`), focused text input (`ACTION_SET_TEXT`), and system navigation (`back`, `home`, `recents`) to enrolled Android devices during an active Remote View session, with `control_available` inventory status.

**Architecture:** Reuses the Task 22 binary WebSocket relay (`internal/remote/hub.go` & `RemoteSessionService.kt`) with a new `FrameKindInput = 6` JSON frame carrying normalized `[0..1]` display coordinates and constrained commands. Server hub and Android `RemoteControlAccessibilityService` strictly gate execution on an active session and authorized viewer (`CapRemoteControl`), while heartbeats and `device` inventory track `control_available`.

**Tech Stack:** Go 1.26 (stdlib + `pgx/v5`), PostgreSQL 16, Android SDK 34 (`AccessibilityService`, `DevicePolicyManager`), React 19 / TypeScript / Tailwind / Playwright.

## Global Constraints

- Zero external dependency additions in `server/go.mod` or `agent-android/app/build.gradle.kts`.
- Use `go test -buildvcs=false` with `GOTMPDIR=E:\gotmp-k2` on Windows.
- Follow expand-contract DB safety (`test-expand-contract.ps1`): `control_available boolean NOT NULL DEFAULT false`.
- Keep single-file deliverable `Cendoryx-Mockup.html` synchronized from `web/dist-file/index.html`.
- Strict Ponytail simplicity & TDD (`RED` -> `GREEN` -> verify -> commit).

---

### Task 1: Server Protocol (`FrameKindInput = 6`) & Hub Input Relay Authorization

**Files:**
- Modify: `server/internal/remote/frame.go:15-82`
- Modify: `server/internal/remote/hub.go:10-226`
- Modify: `server/internal/remote/frame_test.go`
- Modify: `server/internal/remote/hub_test.go`

**Interfaces:**
- Produces: `remote.FrameKindInput = byte(6)`, `remote.InputPayload` / `remote.ValidateInputPayload(raw []byte) error`, `remote.EncodeInputFrame(seq uint32, tsMs uint64, in InputPayload) ([]byte, error)`.

- [ ] **Step 1: Write failing tests in `frame_test.go` and `hub_test.go`**
  - Cover `FrameKindInput = 6` encode/decode round-trip (`tap`, `swipe`, `text`, `action`) and rejection of out-of-range coordinates (`< 0` or `> 1`), unknown `op`, unknown `action`, oversized/empty text, and disallowed trailing fields.
  - Cover Hub gating: valid `FrameKindInput` forwarded from authorized viewer to attached agent; rejected (`ErrAgentNotAttached` control notice / not forwarded) if no agent attached or session ended; viewer closed on malformed `FrameKindInput`; agent attempting to send `FrameKindInput` rejected (`bad_frame`).
- [ ] **Step 2: Run tests to verify failure (`RED`)**
  - Run: `$env:GOTMPDIR="E:\gotmp-k2"; go test -buildvcs=false ./internal/remote/...`
- [ ] **Step 3: Implement `FrameKindInput` validation & Hub forwarding**
  - Add `FrameKindInput = byte(6)` and `InputPayload` + `ValidateInputPayload` + `EncodeInputFrame` in `server/internal/remote/frame.go`.
  - Update `validFrameKind` (`<= FrameKindInput`), reject `FrameKindInput` from `AttachAgent`, validate & forward `FrameKindInput` from `AttachViewer` to `s.agent` only when session open and `s.agent != nil` (updating `s.lastActive`), and emit `FrameKindControl` `{event:"input_rejected",reason:"agent_not_connected"}` if `s.agent == nil`.
- [ ] **Step 4: Run tests (`GREEN`) & commit**
  - Run: `$env:GOTMPDIR="E:\gotmp-k2"; go test -buildvcs=false ./internal/remote/...`
  - Commit: `feat(remote): relay validated input frames only on active sessions`

---

### Task 2: Database Migration, Heartbeat & Device Inventory (`control_available`)

**Files:**
- Create: `server/migrations/0052_remote_control.sql`
- Modify: `server/internal/store/store.go:46-98`
- Modify: `server/internal/store/agent.go:20-141`
- Modify: `server/internal/store/pg.go:100-240`
- Modify: `server/internal/httpapi/agent_loop.go:85-120,265-285`
- Modify: `server/internal/httpapi/handler.go:240-300,575-625`
- Test: `server/internal/store/remote_test.go`, `server/internal/httpapi/remote_test.go`

**Interfaces:**
- Produces: `device.control_available` column (`BOOLEAN NOT NULL DEFAULT false`), `Heartbeat.ControlAvailable *bool`, `Device.ControlAvailable bool`, JSON `"control_available": boolean` on `/v1/devices` & `/v1/devices/{id}`.

- [ ] **Step 1: Write failing PG + HTTP tests**
  - Test `RecordHeartbeat` updates `control_available` (`true` and back to `false`), omitted field preserves existing value, and `GetDevice` / `ListDevices` (`GET /v1/devices`, `GET /v1/devices/{id}`) serialize `"control_available"`.
- [ ] **Step 2: Run PG + HTTP tests to verify failure (`RED`)**
  - Sync `0052_remote_control.sql` into test DB; run `go test -buildvcs=false ./internal/store/... ./internal/httpapi/...`.
- [ ] **Step 3: Implement migration, store, heartbeat, and device DTO**
  - Add `0052_remote_control.sql` (`ALTER TABLE public.device ADD COLUMN IF NOT EXISTS control_available boolean NOT NULL DEFAULT false;`).
  - Wire `ControlAvailable` through `store.Heartbeat`, `RecordHeartbeat` (`COALESCE`), `store.Device`, `ListDevices`, `GetDevice`, `heartbeatRequest`, and `deviceDTO`.
- [ ] **Step 4: Verify Go tests + `test-expand-contract.ps1` & commit**
  - Run full `./internal/store/...`, `./internal/httpapi/...`, `./internal/remote/...`, and `pwsh -File server/scripts/test-expand-contract.ps1 -PrevRef f773522` (with pgbin on PATH).
  - Commit: `feat(server): persist and expose control_available in heartbeat and inventory`

---

### Task 3: Android Agent Accessibility Control, DPM Permission & JVM Tests

**Files:**
- Create: `agent-android/app/src/main/java/id/cendoryx/agent/core/RemoteInput.kt`
- Create: `agent-android/app/src/test/java/id/cendoryx/agent/core/RemoteInputTest.kt`
- Create: `agent-android/app/src/main/java/id/cendoryx/agent/sync/RemoteControlAccessibilityService.kt`
- Create: `agent-android/app/src/main/res/xml/remote_control_accessibility.xml`
- Modify: `agent-android/app/src/main/java/id/cendoryx/agent/core/RemoteFrame.kt`
- Modify: `agent-android/app/src/main/java/id/cendoryx/agent/core/AgentWire.kt`
- Modify: `agent-android/app/src/main/java/id/cendoryx/agent/sync/AgentSync.kt`
- Modify: `agent-android/app/src/main/java/id/cendoryx/agent/sync/AndroidPolicyApplier.kt`
- Modify: `agent-android/app/src/main/java/id/cendoryx/agent/sync/RemoteSessionService.kt`
- Modify: `agent-android/app/src/main/java/id/cendoryx/agent/ui/StatusActivity.kt`
- Modify: `agent-android/app/src/main/res/values/strings.xml` & `values-in/strings.xml`
- Modify: `agent-android/app/src/main/AndroidManifest.xml`

**Interfaces:**
- Consumes: `FrameKindInput = 6` JSON protocol (`tap`, `swipe`, `text`, `action`).
- Produces: JVM-tested `RemoteInput` parser + coordinate mapper (`toPixelCoords`, `classifyPointerGesture`), `RemoteControlAccessibilityService`, `dpm.setPermittedAccessibilityServices`, `control_available` heartbeat boolean.

- [ ] **Step 1: Write failing JVM tests (`RemoteInputTest.kt`) & update `RemoteFrame.kt`**
  - Test decoding `KIND_INPUT = 6`, coordinate clamping & pixel scaling (portrait `1080x2400`, landscape `2400x1080`, boundary `0.0` / `1.0` / `<0` / `>1`), `tap` vs `swipe` threshold, `text` UTF-8 validation, and `action` parsing (`back`, `home`, `recents`).
- [ ] **Step 2: Run `:app:testDebugUnitTest` to verify failure (`RED`)**
- [ ] **Step 3: Implement `RemoteInput.kt`, `RemoteControlAccessibilityService.kt`, DPM, Heartbeat & `StatusActivity` onboarding**
  - Add `KIND_INPUT = 6` to `RemoteFrame.kt`.
  - Create `RemoteControlAccessibilityService.kt` with strict `RemoteSessionService.isRunning` guard before `dispatchGesture`, `ACTION_SET_TEXT`, and `performGlobalAction`.
  - Wire `RemoteSessionService.onBinary` to dispatch `KIND_INPUT` only while `isRunning == true`.
  - Call `dpm.setPermittedAccessibilityServices(admin, null)` safely in `AndroidPolicyApplier.kt`.
  - Include `control_available` in `HeartbeatFacts` & `AgentWire.heartbeat`.
  - Remove `!Zebra` skip in `StatusActivity.kt`; show Accessibility settings button only while `RemoteControlAccessibilityService.isEnabled(this)` is false.
- [ ] **Step 4: Run Gradle unit tests, lint, debug APK & commit**
  - Run: `.\gradlew :app:assembleDebug :app:testDebugUnitTest :app:lintDebug --offline -q`
  - Commit: `feat(agent): add accessibility remote control, DPM permission, and control_available heartbeat`

---

### Task 4: Web UI Remote Control, Badge, Mockup Sync & Physical TC22 E2E

**Files:**
- Modify: `web/src/lib/api.ts`
- Modify: `web/src/pages/devices/LiveDevicesPanel.tsx`
- Modify: `web/src/pages/devices/DeviceDetail.tsx`
- Modify: `web/src/pages/devices/RemoteViewModal.tsx`
- Modify: `web/src/i18n/en.ts` & `web/src/i18n/id.ts`
- Modify: `docs/plans/2026-11-pilot-plan.md` (checkbox Task 23)
- Modify: `Cendoryx-Mockup.html`

- [ ] **Step 1: Update `api.ts`, i18n keys (`en.ts`, `id.ts`), and `"Kontrol tersedia"` badges**
  - Add `control_available?: boolean` to `ApiDevice`.
  - Render `<Badge tone="ok">{t('device.remoteControlAvailable')}</Badge>` in `LiveDevicesPanel.tsx` and `DeviceDetail.tsx` when `d.control_available === true`.
- [ ] **Step 2: Upgrade `RemoteViewModal.tsx` with canvas tap/swipe & Back/Home/Recents/Text bar**
  - Pass `controlAvailable?: boolean` from `DeviceDetail.tsx` (treat `d.control_available === true` as enabled; show clear hint if false).
  - Encode 14-byte `FrameKindInput = 6` frames in browser JS (`encodeInputFrame`) and send over `wsRef.current` only when `ws.readyState === WebSocket.OPEN && status === 'live' && controlAvailable`.
  - Pointer down/up normalized `[0..1]` over `<canvas>` (`tap` if moved `< 0.015`, else `swipe`); navigation buttons `Back`, `Home`, `Recents`; text input + `Kirim` button (`Enter` supported).
- [ ] **Step 3: Build Web + sync `Cendoryx-Mockup.html` + run Web verification**
  - Run: `npm exec tsc -- -b`, `node scripts/check-i18n.mjs`, `npm run build`, `npm run build:file`, copy `web/dist-file/index.html` -> `Cendoryx-Mockup.html`, `node dev/e2e-demo-gate.cjs`.
- [ ] **Step 4: Run Live Physical Zebra TC22 (`25315524700876`) E2E**
  - Install updated debug APK (`app-debug.apk`), ensure accessibility enabled + Device Owner intact, sync dev Postgres `0052_remote_control.sql`, boot server + UI, run Playwright E2E verifying `"Kontrol tersedia"` badge, starting Remote View, tapping to open Android Settings, typing search text via dashboard input bar into TC22, and stopping cleanly.
  - Tick Task 23 in `docs/plans/2026-11-pilot-plan.md` and commit cleanly on `main`.
