# Task 23 — Remote Control Design Spec

**Date:** 2026-11-26  
**Status:** Draft for User Review  
**Scope:** Task 23 of `docs/plans/2026-11-pilot-plan.md`

---

## 1. Goal

Helpdesk/admin dapat mengetuk (*tap*), menggeser (*swipe*), mengisi teks pada kolom terfokus (`ACTION_SET_TEXT`), dan mengirim aksi navigasi sistem (`Back`, `Home`, `Recents`) ke perangkat Android dari modal Remote View di dashboard, dengan indikator ketersediaan kontrol (`"Kontrol tersedia"`) di inventaris perangkat.

## 2. Architecture & Protocol

Task 23 menggunakan kembali kanal WebSocket biner RFC 6455 Task 22 (`/v1/remote-sessions/{id}/ws` ↔ `Hub` ↔ `/v1/agent/remote-sessions/{id}/ws`) tanpa menambah endpoint HTTP/WS baru atau dependensi eksternal (`server/go.mod`, `agent-android/app/build.gradle.kts`).

### 2.1 Binary Input Frame (`FrameKindInput = 6`)

Header tetap 14-byte big-endian (`RemoteFrame` & `internal/remote/frame.go`):
`[version=1 : 1B][kind=6 : 1B][seq : 4B][ts_ms : 8B][payload : <= 4096 B UTF-8 JSON]`.

Payload JSON tervalidasi di server Relay dan Android Agent:

| `op` | Fields | Validation Rules |
| --- | --- | --- |
| `tap` | `x: number`, `y: number` | `0.0 <= x, y <= 1.0` |
| `swipe` | `x1`, `y1`, `x2`, `y2: number`, `duration_ms?: int` | `0.0 <= coords <= 1.0`, `duration_ms` di-clamp `[60, 1200]` ms (default `250`) |
| `text` | `text: string` | UTF-8 valid, maksimal `1000` bytes / `500` runes |
| `action` | `action: "back" \| "home" \| "recents"` | Enum ketat tiga nilai |

Koordinat browser selalu ternormalisasi `[0.0 .. 1.0]` terhadap kotak render `<canvas>` (`(clientX - rect.left) / rect.width`, clamp `[0, 1]`). Di sisi Android, kelas murni JVM `RemoteInput` memetakan koordinat ternormalisasi ke pixel display fisik aktif (`round(norm * (sizePx - 1))` clamped `[0, sizePx - 1]`), serta mengklasifikasikan gesture browser berdasarkan perpindahan ternormalisasi (`hypot(dx, dy) < 0.015` → `tap`, selain itu → `swipe`).

## 3. Authorization & Active Session Guards

1. **WebSocket Viewer Entry (`httpapi/remote.go`):** tetap mensyaratkan sesi autentik dengan kapabilitas `CapRemoteControl` (`owner`, `admin`, `helpdesk`) dan fitur lisensi `remote_view` (`enterprise`), serta `CheckOrigin`.
2. **Relay Hub Gating (`internal/remote/hub.go`):**
   - `AttachViewer` mem-parse pesan biner dari browser; selain `FrameKindControl`, hanya menerima `FrameKindInput` dengan payload lolos `ValidateInputPayload`.
   - Hub **menolak / tidak meneruskan** `FrameKindInput` jika sesi sudah ditutup (`done` closed) atau koneksi `agent` belum/tidak lagi terpasang (`s.agent == nil`). Jika `agent` aktif, Hub meneruskan frame biner apa adanya ke `agent` dan memperbarui `lastActive`.
   - Hub mengirim frame dari `agent` (`AttachAgent`) hanya untuk frame video/control (`1..5`); bila sisi agen mengirim `FrameKindInput`, sesi dihentikan sebagai protokol ilegal.
3. **Android Execution Gate (`RemoteSessionService` & `RemoteControlAccessibilityService`):**
   - `RemoteSessionService.onBinary` meneruskan `KIND_INPUT` ke dispatcher aksesibilitas **hanya** jika `RemoteSessionService.isRunning == true`.
   - `RemoteControlAccessibilityService` mengecek ulang `RemoteSessionService.isRunning` tepat sebelum menjalankan `dispatchGesture`, `ACTION_SET_TEXT`, atau `performGlobalAction`; bila sesi mati, input diabaikan.

## 4. Android Agent Changes

1. **`RemoteControlAccessibilityService`** (`agent-android/.../sync/RemoteControlAccessibilityService.kt` + manifest `BIND_ACCESSIBILITY_SERVICE` + `res/xml/remote_control_accessibility.xml`):
   - `canPerformGestures="true"`, `canRetrieveWindowContent="true"`.
   - `tap` / `swipe`: `GestureDescription` via `dispatchGesture`.
   - `action`: `GLOBAL_ACTION_BACK`, `GLOBAL_ACTION_HOME`, `GLOBAL_ACTION_RECENTS`.
   - `text`: cari node `findFocus(AccessibilityNodeInfo.FOCUS_INPUT)`, atau fallback DFS terbounded ke node `isEditable && isEnabled && isVisibleToUser` pertama di `rootInActiveWindow`; jalankan `performAction(ACTION_SET_TEXT, Bundle(ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE))`.
   - Pemetaan display menggunakan ukuran display real saat ini (`WindowManager.currentWindowMetrics.bounds` pada API 30+, fallback `DisplayMetrics` pada API 26–29).
2. **Device Owner Permission (`AndroidPolicyApplier.kt`):**
   - Setiap siklus `applyAll`, saat Device Owner aktif, pastikan `dpm.setPermittedAccessibilityServices(admin, null)` dipanggil (atau bila daftar izin terkelola, tetap izinkan `context.packageName`) agar `RemoteControlAccessibilityService` tidak terblokir kebijakan sistem/MDM. Hasil tetap idempoten tanpa merusak rule kebijakan yang ada.
3. **Heartbeat `control_available` (`AgentWire.kt`, `AgentSync.kt`):**
   - Helper `isRemoteControlAvailable(context)` memeriksa `RemoteControlAccessibilityService.isEnabled(context)` (`Settings.Secure.ENABLED_ACCESSIBILITY_SERVICES` memuat komponen service saat `ACCESSIBILITY_ENABLED == 1`, atau instance aktif).
   - `HeartbeatFacts` mengirim `"control_available": Boolean`.
4. **Onboarding Zebra & Non-Zebra (`StatusActivity.kt`):**
   - Hapus pengecualian `!Build.MANUFACTURER.equals("Zebra", ignoreCase = true)` (Task 20 mengeluarkan StageNow/MX dari pilot). Tombol **Buka Pengaturan Aksesibilitas** dan hint tampil bila service remote control belum aktif, dan tersembunyi otomatis saat sudah aktif.

## 5. Server & Database

- **Migration `0052_remote_control.sql`:**
  ```sql
  ALTER TABLE public.device
      ADD COLUMN IF NOT EXISTS control_available boolean NOT NULL DEFAULT false;
  ```
  Aman expand-contract (kolom baru ber-default `false`, tidak mematahkan reader/writer lama).
- **Heartbeat & Device Inventory (`store/agent.go`, `store/store.go`, `store/pg.go`, `httpapi/agent_loop.go`, `httpapi/handler.go`):**
  - `Heartbeat.ControlAvailable *bool`, `heartbeatRequest.ControlAvailable *bool`.
  - `RecordHeartbeat` memperbarui `control_available = COALESCE($..., control_available)`.
  - `Device.ControlAvailable bool` & `deviceDTO.ControlAvailable bool` (`json:"control_available"`).

## 6. Web Dashboard (`web/`)

- **Types (`web/src/lib/api.ts`):** tambah `control_available?: boolean` pada `ApiDevice`.
- **Badge Inventaris (`LiveDevicesPanel.tsx`, `DeviceDetail.tsx`):** tampilkan badge `"Kontrol tersedia"` (i18n `remote.controlAvailable`) saat `control_available === true`.
- **Modal Kontrol (`RemoteViewModal.tsx`):**
  - Pointer down/up pada `<canvas>` menghitung selisih jarak ternormalisasi dan mengirim `FrameKindInput` (`tap` atau `swipe`) melalui `wsRef`.
  - Bar kontrol khusus di panel (`Back`, `Home`, `Recents`, kolom teks + tombol `Kirim` yang juga submit via `Enter`).
  - Seluruh kontrol dinonaktifkan kecuali `status === 'live'` dan `controlAvailable === true` (tampilkan petunjuk singkat jika layanan aksesibilitas belum aktif di perangkat).
  - Update `web/src/i18n/en.ts`, `web/src/i18n/id.ts`, serta rebuild `Cendoryx-Mockup.html` dari `web/dist-file/index.html`.

## 7. Verification Plan

1. **Server / DB (Go + Postgres `cendoryx_test`):**
   - Unit test `internal/remote`: encode/decode `FrameKindInput = 6`, validasi payload valid/invalid, `AttachViewer` meneruskan `FrameKindInput` hanya saat sesi & agen aktif dan menolak saat agen belum tersambung / sesi selesai / payload cacat / viewer ganda.
   - HTTP/WS + Store PG test: heartbeat `control_available` tersimpan & terbaca di `GET /v1/devices` & `GET /v1/devices/{id}`; `test-expand-contract.ps1`.
2. **Android (`./gradlew :app:assembleDebug :app:testDebugUnitTest :app:lintDebug`):**
   - JVM unit test `RemoteInputTest`: encode/decode `FrameKindInput`, clamp & scaling koordinat portrait/landscape ke pixel display, klasifikasi `tap` vs `swipe`.
3. **Web + E2E (`tsc`, `check-i18n`, `build`, `build:file`, `e2e-demo-gate.cjs`):**
   - Uji E2E langsung di Chrome terhadap **Zebra TC22 fisik (`25315524700876`)**: aktifkan `RemoteControlAccessibilityService`, verifikasi badge `"Kontrol tersedia"`, mulai Remote View, tap/buka aplikasi Pengaturan dari dashboard, ketik teks di kolom pencarian Pengaturan menggunakan bar input teks modal, lalu tutup sesi bersih.
