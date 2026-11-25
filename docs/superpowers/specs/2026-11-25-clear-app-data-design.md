# Remote `clear_app_data` & Pemulihan Scanner Zebra TC22

Bug hardware scan button mati di Zebra TC22 terjadi ketika `DWHelperService` (`com.zebra.zvahelper`) gagal atau berhenti melakukan binding ke `com.symbol.datawedge.ScanningService` (misalnya pasca lockscreen/COPE state atau Android 14 process freeze `isFrozen=true`). Eksperimen langsung pada TC22 (`25315524700876`, Android 14) membuktikan bug ini dapat dipulihkan **tanpa factory reset** dan tanpa mencabut Device Owner `id.cendoryx.agent` melalui urutan:

1. `clear_app_data` pada `com.symbol.datawedge`
2. `clear_app_data` pada `com.zebra.zvahelper`
3. `reboot` (wajib karena `com.zebra.zvahelper` berflag `PERSISTENT`, sehingga Android tidak mematikan proses yang sedang berjalan saat user data dihapus — reboot memaksa `DWHelperService.onCreate()` berjalan ulang di atas state bersih)

## Pendekatan disetujui

- Tambah tipe command generik `clear_app_data` dengan payload `{"package": "<application_id>"}` (reusable untuk semua app selain self-protection agen).
- Tambah tombol preset **"Pulihkan Scanner Zebra"** di tab Commands perangkat (dengan konfirmasi karena memicu reboot) yang mengirim 3 command berurutan: `clear_app_data(com.symbol.datawedge)` → `clear_app_data(com.zebra.zvahelper)` → `reboot`.

## Kontrak

### 1. Database (`server/migrations/0050_clear_app_data_command.sql`)

- Perbarui `command_type_check` dan `command_payload_shape_check` pada tabel `command` dengan menambahkan `'clear_app_data'`.
- Bentuk payload `clear_app_data` identik dengan `uninstall_app`: hanya key `'package'` (tanpa key lain), `char_length(btrim(payload ->> 'package')) BETWEEN 1 AND 200`.
- Memperluas `CHECK` constraint tetap backward-compatible untuk `test-expand-contract.ps1`.

### 2. Server Go (`internal/store`, `internal/httpapi`)

- Tambah konstanta `CommandClearAppData = "clear_app_data"` di `store/command.go`.
- `ValidateCommand` untuk `clear_app_data`:
  - Tolak `Text`, `Confirm`, `ReleaseID`, `Password`, `PushFile` non-kosong.
  - Wajibkan `Package` trimmed berpanjang `1..MaxCommandPackageLength` (200), dan **tolak** `id.cendoryx.agent` (mencegah terhapusnya key mTLS & status enrollment secara jarak jauh).
- `httpapi/commands.go`: pastikan validasi HTTP menyertakan `clear_app_data` (wajib `package`, error 400 bila kosong atau self-package).
- `store/agent.go` (`ClaimCommands`): urutkan hasil yang dikembalikan secara deterministik (`ORDER BY created_at, id`) lewat CTE agar batch `clear_app_data` → `clear_app_data` → `reboot` selalu diklaim dan dieksekusi agent sesuai urutan antrian.

### 3. Agen Android (`id.cendoryx.agent`)

- `Commands.kt`: tambah `CommandAction.ClearAppData(val packageName: String)` dan mapping `"clear_app_data"` yang memvalidasi payload hanya berisi key `"package"` non-kosong (`1..200` karakter).
- `SyncEngine.kt`: masukkan `CommandAction.ClearAppData` ke cabang eksekusi + ack standar (mengikuti ledger idempotensi; setiap command dalam batch dieksekusi dan di-ack berurutan sebelum command berikutnya di loop dijalankan).
- `AndroidCommandExecutor.kt`:
  - Cek SDK minimal Android 9 / API 28 (`Build.VERSION_CODES.P`); bila `< 28`, ack `failed` (`"clear_app_data requires Android 9 or newer"`).
  - Cek Device Owner (`isDeviceOwner(dpm)`); bila bukan, ack `failed` (`"not device owner"`).
  - Cek proteksi diri: bila `pkg == context.packageName`, ack `failed` (`"cannot clear Cendoryx agent data"`).
  - Cek app terpasang lewat `installedVersionCode(pkg)`; bila `null`, ack `failed` (`"package not installed"`).
  - Eksekusi `dpm.clearApplicationUserData(admin, pkg, context.mainExecutor, listener)` dengan `CountDownLatch(1)` batas waktu `30` detik:
    - callback `succeeded = true` → `ExecutionResult.Succeeded`
    - callback `succeeded = false` → `ExecutionResult.Failed("clear_app_data rejected by system")`
    - timeout → `ExecutionResult.Failed("clear_app_data timed out")`
    - `SecurityException` / `IllegalArgumentException` → `ExecutionResult.Failed(...)`.

### 4. Web UI (`web/src/lib/api.ts`, `LiveCommandsPanel.tsx`, `i18n/en.ts` & `id.ts`)

- Tambah `"clear_app_data"` pada `ApiCommandType` dan kirim `{ type: "clear_app_data", package }` di `dispatchDeviceCommand`.
- Di `LiveCommandsPanel.tsx`:
  - Tambah opsi command `clear_app_data` pada selector tipe command beserta input `package` dan pesan validasi (kosong atau `id.cendoryx.agent` ditolak di form sebelum submit, sekaligus ditolak server).
  - Tampilkan payload `package` pada tabel riwayat command untuk `clear_app_data`.
  - Tambah tombol preset **"Pulihkan Scanner Zebra"** (i18n `en` + `id`) dengan dialog/banner konfirmasi peringatan bahwa data `DataWedge` & `ZVAHelper` akan dibersihkan lalu perangkat **reboot otomatis**. Setelah konfirmasi, kirim 3 request `dispatchDeviceCommand` secara berurutan (`await` satu per satu agar `created_at` berurutan ketat):
    1. `clear_app_data` — `com.symbol.datawedge`
    2. `clear_app_data` — `com.zebra.zvahelper`
    3. `reboot`
  - Bila salah satu dispatch awal gagal, hentikan rangkaian dan tampilkan toast error agar tidak memicu `reboot` tanpa clear yang sukses diantrikan.

## Bukti selesai

- `go test ./...` + PostgreSQL terpasang & `./server/dev/test-expand-contract.ps1` lolos.
- `./gradlew :app:assembleDebug :app:testDebugUnitTest :app:lintDebug` lolos dengan unit test mapping `clear_app_data`, guard self-protection, not-installed, SDK < P, dan sukses/gagal `clearApplicationUserData`.
- `web`: `pnpm exec tsc -b`, `node scripts/check-i18n.mjs`, `pnpm build`, `pnpm build:file` (`Cendoryx-Mockup.html` terbarui), serta `node tests/e2e-demo-gate.cjs` lolos.
- Verifikasi langsung pada TC22 fisik (`25315524700876`): antrekan `clear_app_data` → `clear_app_data` → `reboot` via Cendoryx server, cek ack `succeeded` untuk semua command, Device Owner tetap aktif, dan `DWDemoActivity` kembali `softscanbutton enabled="true"` + `Connected: true`.
