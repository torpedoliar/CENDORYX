# Task 22 — Remote View (Live Screen Viewing)

Helpdesk, admin, dan owner dapat melihat layar perangkat Android secara langsung dari dashboard melalui relay WebSocket mTLS terautentikasi tanpa dependensi eksternal baru.

## Pendekatan disetujui

- **Transport & Framing:** WebSocket RFC 6455 native (`http.NewResponseController(w).Hijack()` di Go stdlib; `SSLSocket`/Socket di Android dengan ulang pinned TLS + mTLS `PinnedTrust`/`DeviceKeyStore`).
- **Media:** H.264 `MediaCodec` + WebCodecs (`VideoDecoder` pada `<canvas>`) sebagai jalur utama, dengan cadangan JPEG (`ImageReader` + `createImageBitmap`) bila hardware encoder atau `VideoDecoder` tidak tersedia. Screen-only (tanpa audio).
- **Izin & Indikator Perangkat:** Dialog standar Android `MediaProjection` saat sesi dimulai (langsung lanjut tanpa klik ekstra bila `PROJECT_MEDIA` sudah granted lewat MX/`appops`). Foreground service `mediaProjection` selalu menampilkan notifikasi **"Sesi remote aktif"** dengan tombol **Stop**, ditambah banner di `StatusActivity` dan floating overlay `TYPE_APPLICATION_OVERLAY` bila `Settings.canDrawOverlays` aktif.

## Kontrak

### 1. RBAC, Edisi & Migrasi (`server/migrations/0051_remote_view.sql`)

- Tambah `auth.CapRemoteControl Capability = "remote.control"` di `server/internal/auth/rbac.go`, aktif untuk `RoleOwner`, `RoleAdmin`, dan `RoleHelpdesk` (`RoleOperatorManager` & `RoleViewer` ditolak `403`).
- Seluruh endpoint sesi remote memakai `editionGate(..., "remote_view")` (`enterprise` only saat lisensi dikonfigurasi, sesuai `license.HasFeature` yang sudah ada).
- Migrasi `0051_remote_view.sql` + `server/dev/app-role.sql`:
  - Perluas `command_type_check` & `command_payload_shape_check` menambah `'remote_session'`: payload tepat 2 key `session_id` (UUID, 36 char) dan `max_idle_seconds` (number `30..1800`).
  - Buat tabel `remote_session` ber-RLS tenant (`ENABLE` + `FORCE ROW LEVEL SECURITY`):
    `id uuid PRIMARY KEY`, `tenant_id uuid NOT NULL`, `device_id uuid NOT NULL`, `command_id uuid REFERENCES public.command(id) ON DELETE SET NULL`, `started_by_admin_id uuid`, `started_by_email text NOT NULL`, `status text CHECK (status IN ('pending','active','ended'))`, `codec text`, `end_reason text`, `created_at`, `connected_at`, `ended_at`.
  - Grant `SELECT, INSERT, UPDATE` ke `cendoryx_app` di `app-role.sql`.

### 2. Protokol Frame Biner (14-byte header + payload)

Setiap frame binary WebSocket memakai header big-endian 14 byte:
- Byte `0`: `version = 1`
- Byte `1`: `kind`:
  - `1` (`H264_CONFIG`): SPS/PPS Annex-B awal encoder
  - `2` (`H264_KEY`): frame IDR + SPS/PPS
  - `3` (`H264_DELTA`): inter-frame P/B Annex-B
  - `4` (`JPEG`): satu gambar JPEG lengkap
  - `5` (`CONTROL`): pesan JSON UTF-8 (`{"event":"ready","codec":"h264|jpeg","width":720,"height":1600}` atau `{"event":"stop","reason":"..."}`)
- Byte `2..5`: `seq` (`uint32` monoton per sesi)
- Byte `6..13`: `ts_ms` (`uint64` epoch ms saat capture untuk kalkulasi latensi & statistik)
- Byte `14..`: payload mentah (maksimum frame `2 MiB`; melebihi batas memutus frame dengan error protokol).

### 3. Go Server Relay & API (`internal/remote/`, `httpapi/remote.go`)

- **`POST /v1/devices/{id}/remote-sessions`:**
  - Auth: `CapRemoteControl` + `editionGate(..., "remote_view")` + CSRF `requireWriteOrigin`.
  - Pastikan device milik tenant & belum retired (`404`/`409`).
  - Cek hub memori: jika device sudah punya sesi `pending`/`active`, kembalikan `409 Conflict` (`"remote session already active on this device"`).
  - Buat row `remote_session` (`status = 'pending'`), dispatch command `remote_session` (`{"session_id": sid, "max_idle_seconds": 300}` — transaksi memicu `pg_notify` ke `SignalHub`), catat audit `device.remote.start`, kembalikan `201`:
    `{ session_id, ws_path: "/v1/devices/{id}/remote-sessions/{sid}/ws", stop_path: "/v1/devices/{id}/remote-sessions/{sid}/stop", max_idle_seconds: 300 }`.
- **`GET /v1/devices/{id}/remote-sessions/{sid}/ws` (Viewer, lewat listener `:8080`/proxy `443`):**
  - Auth: `requireCap(CapRemoteControl)` + `editionGate(..., "remote_view")` + validasi `Origin` (cocok host request atau `AllowedOrigins`, mencegah cross-site WebSocket hijacking).
  - Daftarkan viewer ke hub (maks **1 viewer per perangkat**; viewer kedua ditolak `409` sebelum upgrade).
  - Upgrade ke RFC 6455, kirim `CONTROL` `ready` jika agent sudah tersambung, atau tunggu agent (jika agent belum masuk).
- **`GET /v1/agent/remote-sessions/{sid}/ws` (Agent, lewat listener mTLS `:8443`):**
  - Auth: `requireDevice` (mTLS cert/bearer), verifikasi `sid` milik `(dev.TenantID, dev.DeviceID)`.
  - Upgrade ke RFC 6455, tandai DB `remote_session.status = 'active'`, `connected_at = now()`.
- **Relay, Backpressure & Penutupan:**
  - Buffer kirim ke viewer berkapasitas terbatas (**6 frame**). Jika penuh saat frame masuk, drop frame non-esensial terlama di antrean (`H264_DELTA` atau `JPEG`; `H264_CONFIG`, `H264_KEY`, dan `CONTROL` dipertahankan) sehingga koneksi lambat tidak menumpuk RAM atau menahan pembacaan dari agent.
  - Ping/Pong tiap `20s`.
  - **Idle timeout `5 menit`** (`300s`): bila tidak ada aktivitas/viewer tersambung atau tidak ada frame aktif dalam 5 menit, hub menutup sesi dengan alasan `"idle_timeout"`.
  - **`POST /v1/devices/{id}/remote-sessions/{sid}/stop`**, putus WebSocket dari browser/agent, atau pesan `CONTROL stop`: tutup kedua WebSocket dengan WebSocket close frame normal, perbarui `remote_session.status = 'ended'`, `ended_at = now()`, `end_reason`, serta catat audit `device.remote.stop` tepat sekali per sesi.

### 4. Agen Android (`id.cendoryx.agent`)

- **`Commands.kt` & `SyncEngine.kt`:** tambah `CommandAction.RemoteSession(val sessionId: String, val maxIdleSeconds: Int)` dengan validasi UUID `session_id` & `max_idle_seconds`. `SyncEngine` memanggil executor untuk memulai sesi (command di-ack `succeeded` setelah `RemoteConsentActivity` / `RemoteSessionService` berhasil memulai capture & terhubung, atau `failed` bila izin ditolak / gagal connect).
- **`RemoteConsentActivity.kt` & `RemoteSessionService.kt`:**
  - `AndroidManifest.xml`: tambah `FOREGROUND_SERVICE_MEDIA_PROJECTION` permission + `<service ... android:foregroundServiceType="mediaProjection" />` + translucent `<activity android:name=".ui.RemoteConsentActivity" />`.
  - Jika server command tiba, luncurkan `RemoteConsentActivity` meminta `MediaProjectionManager.createScreenCaptureIntent()` (kompatibel baik saat user menekan "Start now" maupun saat `PROJECT_MEDIA` sudah di-grant via MX/`appops`; timeout tunggu izin `45` detik).
  - Setelah token `MediaProjection` didapat, start `RemoteSessionService` dengan notifikasi tetap **"Sesi remote aktif"** + tombol action **Stop** (selalu tampil), broadcast status ke `StatusActivity` banner, dan optional floating overlay pill **Stop** jika `Settings.canDrawOverlays(this)` bernilai `true`.
  - **Capture & Encode:** VirtualDisplay diskalakan ke lebar max `720px` (genap kelipatan 2 untuk lebar & tinggi) sesuai rasio layar perangkat. Jalur utama: `MediaCodec.createEncoderByType("video/avc")` (`COLOR_FormatSurface`, `2 Mbps`, `24 fps`, `I_FRAME_INTERVAL = 2`) mengekstrak `BUFFER_FLAG_CODEC_CONFIG` (`H264_CONFIG`), `BUFFER_FLAG_KEY_FRAME` (`H264_KEY`), dan delta (`H264_DELTA`). Jalur cadangan otomatis (bila init/run AVC gagal): `ImageReader` `RGBA_8888` dikompres JPEG kualitas `65` max `10 fps` (`JPEG`).
  - **`WsClient.kt`:** klien WebSocket RFC 6455 native (`kotlin`/JDK `SSLSocket`) memakai konfigurasi pinned SPKI CA + mTLS client cert milik agent (`PinnedTrust` & `DeviceKeyStore`), mengirim binary frame berheader 14 byte dan berhenti rapi bila menerima close frame atau `CONTROL stop`.

### 5. Web UI (`LiveDevice`, `RemoteViewModal.tsx`, `i18n/en.ts` & `id.ts`)

- Pada `DeviceDetail.tsx` (`LiveDevice`): tambah tombol **Remote view** di header perangkat live (aktif bila `mode === 'api'` dan status perangkat tidak offline; tombol tidak memalsukan koneksi di mode sample).
- **`RemoteViewModal.tsx`:**
  - Memanggil `POST /v1/devices/{id}/remote-sessions` lalu membuka WebSocket ke `ws_path` (otomatis `ws://` / `wss://` mengikuti `base` / `window.location`).
  - Banner jelas **"Sesi remote aktif"** (bahasa `id`/`en`) dengan status koneksi, tombol **Stop** (mengirim `POST .../stop` dan menutup WS), badge codec (`H.264 WebCodecs` / `JPEG`), serta angka latensi (`now - ts_ms` hanya sebagai estimasi tampilan saat clock sync, dan interval antar-frame / FPS).
  - Decode stream ke `<canvas>`: bila `VideoDecoder` mendukung `avc1.42E01E` (Annex-B tanpa `description`, dengan byte `H264_CONFIG` SPS/PPS ditempel di awal keyframe ke `EncodedVideoChunk`) dan menerima stream H.264, decode ke `VideoFrame` lalu `ctx.drawImage(frame, ...)` + `frame.close()`. Bila browser tidak mendukung WebCodecs atau menerima frame `JPEG`, decode lewat `createImageBitmap(new Blob([payload], { type: 'image/jpeg' }))` ke `<canvas>` yang sama.
  - Penanganan tutup halaman / unmount modal memanggil stop + close WebSocket bersih.

## Bukti selesai

- **Go (`go test ./...` dengan PG):** tes unit & integrasi untuk RBAC `remote.control` (owner/admin/helpdesk ok, viewer/operator_manager 403), gate edisi Enterprise (`essential`/`professional` 403, `enterprise` 200), relay WebSocket mock (auth agent/viewer, 1 viewer per device / 409 kedua, backpressure drop delta, idle timeout, stop + audit `device.remote.start`/`device.remote.stop`), serta `test-expand-contract.ps1` terhadap migrasi `0051`.
- **Android (`assembleDebug testDebugUnitTest lintDebug --offline`):** unit test JVM untuk binary frame header codec (`14B`), parsing `CommandAction.RemoteSession`, serta tes loopback `WsClient` (handshake RFC 6455, masking client→server, binary/ping/close frame).
- **Web (`tsc -b`, `check-i18n.mjs`, `pnpm build`, `pnpm build:file`, `Cendoryx-Mockup.html`, `e2e-demo-gate.cjs`):** seluruh gate hijau + E2E Playwright memverifikasi alur Remote View terhadap server relay lokal.
- **TC22 Fisik (`25315524700876`):** uji sesi live lewat proxy/tunnel `adb reverse` (`18782`/`18781`), buka layar TC22 di dashboard Chrome (verifikasi canvas menerima frame non-kosong & codec/latensi tercatat), verifikasi banner **"Sesi remote aktif"** + Stop dari kedua sisi + audit trail.
