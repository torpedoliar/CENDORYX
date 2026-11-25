# Remote `clear_app_data` & Zebra Scanner Recovery Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Menambahkan tipe command `clear_app_data` di DB, Go server, agen Android, dan Web UI beserta tombol preset **"Pulihkan Scanner Zebra"** yang membersihkan `com.symbol.datawedge`, `com.zebra.zvahelper`, lalu `reboot` perangkat.

**Architecture:** Command `clear_app_data` memakai bentuk payload identik dengan `uninstall_app` (`{"package": "<app_id>"}`) dengan proteksi diri yang menolak `id.cendoryx.agent` baik di server maupun agen Android (`DevicePolicyManager.clearApplicationUserData`, API 28+). `ClaimCommands` pada store Go diperbaiki agar mengembalikan baris terurut deterministik (`ORDER BY created_at, id`), dan panel command Web UI mengirim 3 command berurutan setelah konfirmasi admin.

**Tech Stack:** PostgreSQL migration, Go (`store`, `httpapi`), Kotlin (`agent-android`), React + TypeScript + i18next (`web`).

**Spec:** `docs/superpowers/specs/2026-11-25-clear-app-data-design.md`

## Global Constraints

- Bahasa UI lengkap `en` dan `id` (`node dev/check-i18n.mjs` harus lolos).
- Jangan pernah mengizinkan `clear_app_data` terhadap `id.cendoryx.agent` (`context.packageName`).
- Perubahan skema database harus backward-compatible untuk `./server/dev/test-expand-contract.ps1`.
- Build Web menghasilkan `web/dist-file/index.html` dan disalin ke `Cendoryx-Mockup.html`.
- Tes Go dikompilasi di `E:/gotmp-k2` / `-buildvcs=false` sesuai environment lokal; jangan commit `keys/`, `release/`, atau `graphify-out/`.

---

### Task 1: DB Migration + Go Server (`clear_app_data` & FIFO `ClaimCommands`)

**Files:**
- Create: `server/migrations/0050_clear_app_data_command.sql`
- Modify: `server/internal/store/command.go:26-40,106-110,239-266`
- Modify: `server/internal/store/agent.go:164-196`
- Modify: `server/internal/httpapi/commands.go:198-202`
- Test: `server/internal/store/command_test.go`, `server/internal/store/agent_test.go`, `server/internal/httpapi/commands_test.go`

**Interfaces:**
- Consumes: `MaxCommandPackageLength` (200), `CommandUninstallApp` validation pattern in `server/internal/store/command.go`.
- Produces: `store.CommandClearAppData = "clear_app_data"`, deterministic `ClaimCommands` FIFO ordering (`ORDER BY created_at, id`).

- [ ] **Step 1: Write the failing tests (RED)**
  - In `server/internal/store/command_test.go`: tambah kasus `ValidateCommand`:
    - `clear_app_data` valid (`com.symbol.datawedge`) → sukses, payload `{"package":"com.symbol.datawedge"}`
    - `clear_app_data` tanpa package / panjang > 200 / ada `Text` or `Confirm` → error
    - `clear_app_data` untuk `id.cendoryx.agent` → error (proteksi diri).
  - In `server/internal/store/agent_test.go`: tambah kasus `TestClaimCommandsPreservesCreationOrder` yang meng-queue >2 commands (`clear_app_data`, `clear_app_data`, `reboot`) dan memastikan `ClaimCommands` mengembalikannya persis dalam urutan `created_at, id`.
  - In `server/internal/httpapi/commands_test.go`: tambah uji `POST /v1/devices/{id}/commands` untuk `clear_app_data` (201 untuk package valid, 400 untuk package kosong dan `id.cendoryx.agent`).

- [ ] **Step 2: Run tests to verify they fail**
  - Run: `cd server && go test ./internal/store/... ./internal/httpapi/... -run "TestValidateCommand|TestClaimCommandsPreservesCreationOrder|TestDispatchCommand"`
  - Expected: FAIL karena `CommandClearAppData` belum didefinisikan.

- [ ] **Step 3: Write minimal implementation (GREEN)**
  - Create `server/migrations/0050_clear_app_data_command.sql`: widen `command_type_check` dan `command_payload_shape_check` menambah `'clear_app_data'` dengan aturan payload `package` (identik `'uninstall_app'`).
  - Update `server/internal/store/command.go`:
    - Tambah `CommandClearAppData = "clear_app_data"`.
    - Pada `ValidateCommand`: tangani `CommandUninstallApp` dan `CommandClearAppData` bersama (atau cabang `CommandClearAppData` + guard `strings.EqualFold(pkg, "id.cendoryx.agent")` / `pkg == "id.cendoryx.agent"`), tolak `Text`, `Confirm`, `ReleaseID`, dan update pesan default error.
  - Update `server/internal/store/agent.go`: ubah `ClaimCommands` memakai CTE `WITH target AS (... ORDER BY created_at, id FOR UPDATE SKIP LOCKED LIMIT $2), updated AS (UPDATE command ... FROM target WHERE command.id = target.id RETURNING ...) SELECT ... FROM updated ORDER BY created_at, id`.
  - Update `server/internal/httpapi/commands.go`: pastikan `req.Type == store.CommandClearAppData && req.Package == ""` ditolak `400`, lalu diteruskan ke `ValidateCommand` & `DispatchCommand`.

- [ ] **Step 4: Run Go + PG + expand-contract tests**
  - Run: `cd server && go test ./...` dan `pwsh -File server/dev/test-expand-contract.ps1`
  - Expected: PASS tanpa skip.

- [ ] **Step 5: Commit**
  - `git add server/migrations/0050_clear_app_data_command.sql server/internal/store/ server/internal/httpapi/ && git commit -m "feat(server): add clear_app_data command and deterministic FIFO claim order"`

---

### Task 2: Android Agent (`Commands.kt`, `SyncEngine.kt`, `AndroidCommandExecutor.kt`)

**Files:**
- Modify: `agent-android/app/src/main/java/id/cendoryx/agent/core/Commands.kt:41-54,122-127,161-168`
- Modify: `agent-android/app/src/main/java/id/cendoryx/agent/core/SyncEngine.kt:312-320`
- Modify: `agent-android/app/src/main/java/id/cendoryx/agent/sync/AndroidCommandExecutor.kt:46-57,420-455`
- Test: `agent-android/app/src/test/java/id/cendoryx/agent/core/CommandMappingTest.kt`, `agent-android/app/src/test/java/id/cendoryx/agent/core/SyncEngineTest.kt`

**Interfaces:**
- Produces: `CommandAction.ClearAppData(val packageName: String)` dan eksekusi `DevicePolicyManager.clearApplicationUserData` di `AndroidCommandExecutor`.

- [ ] **Step 1: Write failing unit tests (RED)**
  - In `CommandMappingTest.kt`:
    - `clear_app_data` dengan `{"package":"com.symbol.datawedge"}` → `CommandAction.ClearAppData("com.symbol.datawedge")`
    - `clear_app_data` tanpa package / spasi kosong / >200 char / extra key → `CommandAction.Unsupported`.
  - In `SyncEngineTest.kt`: uji urutan batch `[clear_app_data(datawedge), clear_app_data(zvahelper), reboot]` mengeksekusi dan mencatat ledger sesuai urutan masuk.

- [ ] **Step 2: Run unit tests to verify failure**
  - Run: `cd agent-android && ./gradlew :app:testDebugUnitTest --tests "*CommandMappingTest" --tests "*SyncEngineTest"`
  - Expected: FAIL karena `ClearAppData` belum ada.

- [ ] **Step 3: Write minimal implementation (GREEN)**
  - `Commands.kt`: tambah `data class ClearAppData(val packageName: String) : CommandAction()`, map `"clear_app_data"` via helper validasi payload `"package"` bersama `uninstallApp` (menghindari duplikasi logika `uninstallApp`).
  - `SyncEngine.kt`: masukkan `is CommandAction.ClearAppData` ke cabang standard ack bersama `UninstallApp`.
  - `AndroidCommandExecutor.kt`:
    - Ekstrak atau tambah `clearAppData(packageName: String): ExecutionResult`:
      1. Cek `Build.VERSION.SDK_INT < Build.VERSION_CODES.P` → `Failed("clear_app_data requires Android 9 or newer")`
      2. Cek `dpm = devicePolicy()` dan `isDeviceOwner(dpm)` → `Failed("not device owner")`
      3. Cek `packageName == context.packageName` → `Failed("cannot clear Cendoryx agent data")`
      4. Cek `installedVersionCode(packageName) == null` → `Failed("package not installed")`
      5. Panggil `dpm.clearApplicationUserData(CendoryxAdminReceiver.component(context), packageName, context.mainExecutor) { _, succeeded -> outcome.set(succeeded); latch.countDown() }` dan tunggu `latch.await(30, TimeUnit.SECONDS)`.

- [ ] **Step 4: Run Gradle build, unit tests & lint**
  - Run: `cd agent-android && ./gradlew :app:assembleDebug :app:testDebugUnitTest :app:lintDebug`
  - Expected: PASS, 0 errors.

- [ ] **Step 5: Commit**
  - `git add agent-android/ && git commit -m "feat(agent): support clear_app_data command via DevicePolicyManager"`

---

### Task 3: Web UI + i18n + Mockup (`LiveCommandsPanel.tsx`, `api.ts`, `en.ts`, `id.ts`)

**Files:**
- Modify: `web/src/lib/api.ts:506,567-600`
- Modify: `web/src/pages/devices/LiveCommandsPanel.tsx:52-54,107-142,244-340`
- Modify: `web/src/i18n/en.ts:608-618,720-732` (+ keys baru `commands.*` / `device.*`)
- Modify: `web/src/i18n/id.ts:610-620,722-734` (+ keys baru `commands.*` / `device.*`)
- Modify: `Cendoryx-Mockup.html` (salin hasil `pnpm build:file`)

**Interfaces:**
- Consumes: `POST /v1/devices/{id}/commands` dengan `{ type: "clear_app_data", package }` dan `{ type: "reboot" }`.

- [ ] **Step 1: Add API types & translations**
  - `web/src/lib/api.ts`: tambah `"clear_app_data"` ke `ApiCommandType` dan kirim `body.package = input.package ?? ""` saat `input.type === "clear_app_data"`.
  - `web/src/i18n/en.ts` dan `web/src/i18n/id.ts`: tambah label `device.cmdType.clear_app_data`, label input package + validasi self-package, serta string preset tombol & konfirmasi pemulihan scanner Zebra (jelas menyebut clear `DataWedge` + `ZVAHelper` + **reboot perangkat**).

- [ ] **Step 2: Update `LiveCommandsPanel.tsx`**
  - Tambah opsi `clear_app_data` pada selector tipe command dan state `pkg` + validasi (`pkg.trim().length >= 1 && pkg.trim().length <= 200 && pkg.trim() !== 'id.cendoryx.agent'`).
  - Tampilkan payload `package` pada baris riwayat command untuk `clear_app_data` / `uninstall_app`.
  - Tambah tombol preset **"Pulihkan Scanner Zebra"** dengan panel/konfirmasi in-line agar tidak salah klik: saat dikonfirmasi, panggil `dispatchDeviceCommand` berurutan (`await` satu per satu dengan `newIdempotencyKey()` unik per step):
    1. `clear_app_data` (`com.symbol.datawedge`)
    2. `clear_app_data` (`com.zebra.zvahelper`)
    3. `reboot`
    Bila salah satu step gagal, hentikan antrian dan tampilkan error toast + reason agar perangkat tidak `reboot` sebelum data ter-clear.

- [ ] **Step 3: Build Web + i18n check + E2E demo gate + update Mockup**
  - Run: `cd web && pnpm exec tsc -b && node dev/check-i18n.mjs && pnpm build && pnpm build:file && node dev/e2e-demo-gate.cjs`
  - Salin `web/dist-file/index.html` ke `Cendoryx-Mockup.html`.
  - Expected: semua check & build PASS.

- [ ] **Step 4: Commit**
  - `git add web/ Cendoryx-Mockup.html && git commit -m "feat(web): add clear_app_data command and Zebra scanner recovery preset"`

---

### Task 4: Verification End-to-End & Physical TC22 Test

**Files:**
- Verify live against connected TC22 (`25315524700876`) with freshly built `agent-android` debug APK + local Go server + Web dashboard.

- [ ] **Step 1: Verify agent APK on TC22 (`25315524700876`)**
  - Install APK debug terbaru via `adb -s 25315524700876 install -r ...`.
  - Dispatch urutan pemulihan (`clear_app_data` `com.symbol.datawedge`, `clear_app_data` `com.zebra.zvahelper`, `reboot`) dari API/UI terhadap TC22 terhubung.
  - Verifikasi semua 3 command mencapai status `succeeded`, perangkat reboot, Device Owner `id.cendoryx.agent` tetap aktif, dan pasca boot `DWDemoActivity` menampilkan `softscanbutton enabled="true"` serta `Connected: true`.
  - Pastikan juga percobaan `clear_app_data("id.cendoryx.agent")` ditolak `400` di server dan bila disuntik langsung ditolak agent dengan `failed`.
