# Security Audit Remediation Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal:** Tangani 18 item audit Cendoryx sambil mempertahankan konektivitas perangkat dan batas akses dashboard.

**Architecture:** Empat gelombang, masing-masing bisa diuji dan direview terpisah. Pisahkan dashboard dari rute perangkat pada listener yang sudah ada; perbaiki kontrol di sumbernya tanpa mengubah topologi. Item `needs_validation` masuk antrean verifikasi sebelum patch, bukan otomatis dianggap bug produksi.

**Tech Stack:** Go, PostgreSQL, React/TypeScript, Kotlin/Android, PowerShell/WiX, GitHub Actions.

**Spec:** `docs/superpowers/specs/2026-11-27-security-audit-remediation-design.md`

## Global Constraints

- Pertahankan semua bind `0.0.0.0`, publish port perangkat `:8443`, pemetaan port, dan firewall Windows. Jangan gunakan perubahan bind/firewall sebagai rollback.
- Baseline audit `e25318a`: 9 `confirmed` pada tahap kandidat, 9 `needs_validation` dalam scope. Firewall Windows dan temuan `signOut` yang ditolak berada di luar scope. Sebagian review Phase 5 belum selesai.
- Untuk `needs_validation`, catat kondisi, bukti, serta keputusan `fix`, `not applicable`, atau `blocked`. Jangan menyatakan selesai jika bukti yang dibutuhkan belum tersedia. Gunakan fixture lokal, staging milik sendiri, atau pemeriksaan konfigurasi oleh pemilik; jangan pakai perangkat produksi untuk pengujian destruktif.
- Tidak ada redesign, upgrade dependency, atau refactor umum. Satu regresi terfokus per perubahan; SQL diuji dengan DB terisolasi tanpa `SKIP`. Android memakai JDK 17 dan Android SDK.
- Siklus tiap task kode: tambah tes kontrak, jalankan fokus dan pastikan gagal karena perilaku lama, buat patch minimal, jalankan ulang sampai lulus, lalu review diff. Commit hanya jika diminta. Tidak ada rollout dalam pekerjaan perencanaan ini.

## Review Focus

- Role viewer berubah saat stream terbuka: gambar dan input berhenti dalam batas pencabutan (Task 2).
- Enrollment awal belum punya sertifikat perangkat: rute provisioning tetap berfungsi tanpa membuka rute admin (Task 6).
- Upgrade installer dengan pengaturan HTTPS operator: nilai yang ada tidak ditimpa (Task 7).
- Commit lokal gagal atau enrollment berganti saat instruksi wipe tertunda: executor tidak berjalan (Tasks 10–11).
- Role tenant tanpa akses backup: kartu restore tidak menampilkan status lulus (Task 16).

---

## Gelombang 1 — Auth dan session

### Task 1 — Reautentikasi konfirmasi 2FA dashboard

**Files:** `server/internal/httpapi/account_security.go`, `server/internal/httpapi/account_security_test.go`, `web/src/lib/api.ts`, `web/src/pages/settings/SecurityCard.tsx`.
**Interface:** Tambah `password` pada body konfirmasi; `confirmTwoFactor(base, secret, code, password)` tetap mengembalikan `Promise<ApiTwoFactorState>`.

- [x] Tambah `TestConfirmTwoFactorRequiresCurrentPassword`: password kosong/salah tidak mengubah faktor; password benar dan kode valid menyimpan faktor. Uji alur UI sampai konfirmasi, termasuk pesan penolakan.
- [x] Pakai `verifyOwnPassword` sebelum mutasi, pertahankan pemeriksaan kode, dan kirim password dari UI tanpa menyimpan atau mencatatnya.
- [x] Verifikasi dari `server/`: `go test ./internal/httpapi -run TestConfirmTwoFactorRequiresCurrentPassword -count=1`. Jalankan pemeriksaan tipe dan tes browser alur 2FA dari `web/`.

### Task 2 — Pencabutan viewer remote aktif

**Files:** `server/internal/httpapi/remote.go`, `server/internal/remote/hub.go`, `server/internal/httpapi/remote_test.go`, tes hub terkait.
**Interface:** Tambahkan `authorize func(context.Context) error` pada `Hub.AttachViewer`; HTTP menyuplai callback yang memeriksa identitas sesi, status akun, tenant, dan kapabilitas saat ini. Raw cookie tidak disimpan dalam hub.

- [x] Tambah `TestRemoteViewerClosesAfterAuthorizationLoss`: sesi sah tetap berjalan; sesi dicabut, akun nonaktif, role berkurang, atau lookup timeout menghentikan viewer, gambar, dan input. Gunakan clock/pemicu yang dapat dikontrol.
- [x] Periksa otorisasi saat attach dan berkala selama koneksi hidup. Mulai dengan interval 5 detik dan timeout lookup 2 detik; batas target 7 detik sejak perubahan, dengan lookup dibatalkan saat viewer tutup. Gunakan jalur close yang sudah ada.
- [x] Verifikasi: `go test -race ./internal/remote ./internal/httpapi -count=1` dari `server/` pada runner yang mendukung race detector.

### Task 3 — Reautentikasi 2FA license server

**Files:** `server/internal/licenseserver/releases.go`, `releases_test.go`, `ui/app.js`, `ui/index.html` di modul yang sama, serta store operator bila perlu untuk transaksi.
**Interface:** `password` untuk aktor dan `current_totp_code` untuk self dengan faktor aktif; field kode baru tetap terpisah.

- [x] Tambah `TestOperatorTwoFactorRequiresFreshProof`: self dengan faktor aktif perlu kode saat ini; owner yang berwenang membuktikan password sendiri; perubahan sukses mencabut sesi target, bukan sesi owner lain; kegagalan tidak menyisakan mutasi parsial.
- [x] Pertahankan owner-or-self. Simpan perubahan faktor dan pencabutan sesi secara atomik di store. Tambahkan field UI; alur self kembali ke login setelah sukses.
- [x] Verifikasi: `go test ./internal/licenseserver/... -count=1`; jalankan alur enable, rotasi, dan disable dari UI staging dengan akun uji.

## Gelombang 2 — Parsing dan deployment

### Task 4 — Anggaran parser APK

**Files:** `server/internal/apkinfo/apkinfo.go`, `apkinfo_test.go`.
**Interface:** Pertahankan `Parse` dan `stringPool` yang ada; input di luar anggaran menghasilkan error parser biasa.

- [x] Tambah `TestStringPoolDecodeBudget`: cek batas anggaran dengan fixture sintetis kecil, tolak offset di luar region string-data, dan pertahankan APK valid.
- [x] Validasi offset dan panjang sebelum membaca/alokasi. Hitung biaya dekode kumulatif dengan aritmetika aman dan batasi terhadap ukuran chunk. Jangan mengasumsikan offset berurutan.
- [x] Verifikasi: `go test ./internal/apkinfo -count=1`. Selesaikan sebelum Task 5.

### Task 5 — Identitas rilis katalog

**Files:** `server/internal/httpapi/apps.go`, `apps_test.go`; `web/src/pages/apps/` jika butuh penyajian error.
**Interface:** Form `POST /v1/apps` tetap; manifest APK menjadi sumber package dan versi untuk rilis yang disimpan.

- [x] Tambah `TestCatalogUploadValidatesAPKIdentity`: APK valid dan metadata cocok berhasil; metadata tidak cocok, APK tak terbaca, dan package agen yang dicadangkan ditolak tanpa menulis rilis.
- [x] Parse file staging dengan helper yang ada setelah Task 4. Validasi signing metadata sesuai kontrak APK yang didukung; jangan menyamakan metadata penandatangan dengan verifikasi kriptografis. Cadangkan package agen bagi rute penerbitan berwenang, termasuk build lama.
- [x] Verifikasi: `go test ./internal/httpapi -run TestCatalogUploadValidatesAPKIdentity -count=1`. Siapkan daftar rilis lama yang perlu diperiksa dan prosedur pemulihan operator; jangan hapus rilis otomatis.

### Task 6 — Pisahkan rute perangkat dari dashboard

**Files:** `server/cmd/cendoryx/main.go`, `server/internal/httpapi/handler.go`, `routes.go` dan registrasi rute perangkat terkait; `docs/runbooks/pilot-operations.md` dan runbook CA bila perlu.
**Interface:** Sediakan `httpapi.NewAgent(opts Options) http.Handler` untuk split listener; pertahankan kontrak `httpapi.New` untuk listener utama dan konfigurasi lama.

- [x] Tambah `TestAgentListenerRoutes`: pertahankan enrollment awal, heartbeat, renewal, download, WebSocket, provisioning APK pada path persis bila digunakan, dan `/healthz`. Rute admin, setup, demo, dan `/readyz` tidak terdaftar di listener perangkat. `/readyz` tetap berfungsi di jalur operasional lama.
- [x] Gunakan kembali registrasi rute perangkat dan middleware yang sudah ada; jangan ikut memasang rute admin pada mux agen. Ubah handler listener split saja, bukan bind, TLS, port mapping, atau firewall. Perbarui instruksi readiness yang sebelumnya memakai `8443`.
- [x] Verifikasi: `go test ./cmd/cendoryx ./internal/httpapi ./internal/config -count=1`, lalu smoke test QR dan koneksi Android/Windows di staging.

### Task 7 — Cookie Secure untuk native HTTPS

**Files:** `deploy/linux/install.sh`, `deploy/windows/setup.ps1`, `server/internal/httpapi/handler.go`, `handler_test.go`, runbook proxy.
**Interface:** Bootstrap memakai `CENDORYX_COOKIE_SECURE=1` untuk HTTPS yang dikonfigurasi eksplisit. Linux `--dashboard-https`, Windows `-DashboardHttps` menjadi opt-in installer; tanpa opsi upgrade tidak menimpa nilai yang ada.

- [x] Tambah `TestSecureCookieHonorsTrustedProxyAndHTTPSMode`: HTTPS langsung/eksplisit dan proxy tepercaya menghasilkan Secure; peer tidak tepercaya tidak menentukan skema; LAN HTTP yang disengaja tetap bisa login. Uji install baru dan upgrade yang mempertahankan override operator.
- [x] Terapkan opsi di jalur penulisan awal dan sinkronisasi bootstrap. Untuk header skema, validasi peer dengan konfigurasi proxy yang ada; dokumentasikan terminator TLS harus menimpa header dari klien. Jangan menyimpulkan HTTPS dari IP proxy saja. Jangan ubah firewall.
- [x] Verifikasi: `go test ./internal/httpapi ./internal/config -count=1`, `shellcheck deploy/linux/install.sh`; jalankan PSScriptAnalyzer bila tersedia dan smoke test installer di VM disposable.

### Task 8 — Isolasi data demo

**Files:** `server/internal/config/config.go`, `config_test.go`, tes wiring `server/cmd/cendoryx/` atau `server/internal/httpapi/`.
**Interface:** Gunakan `httpapi.NewAgent` dari Task 6; tidak ada parameter jaringan baru.

- [x] Tambah `TestDemoInventoryOnlyOnLoopbackDashboard`: demo lama tetap bisa baca inventory dari dashboard loopback; demo + managed PKI tidak memaparkan inventory dashboard lewat listener perangkat; bind produksi tetap sama.
- [x] Pertahankan validasi loopback dashboard. Bila Task 6 sudah menutup kasus ini, cukup tambahkan regresi dan dokumentasi; jangan menambah filter kedua atau mengganti bind.
- [x] Verifikasi: `go test ./internal/config ./internal/httpapi ./cmd/cendoryx -count=1`.

### Task 9 — Default mTLS file-mode

**Files:** `server/internal/config/config.go`, `config_test.go`, dokumentasi deployment TLS.
**Interface:** `AgentRequireMTLS` default true jika TLS file-mode memiliki client CA; opt-out eksplisit `CENDORYX_AGENT_REQUIRE_MTLS=0` tetap berlaku.

- [x] Tambah `TestFileTLSAgentMTLSDefaults`: CA + unset mewajibkan sertifikat, CA + `0` mempertahankan opt-out, file-mode tanpa CA dan managed mode tidak berubah.
- [x] Sesuaikan default pada loader; pertahankan wiring autentikasi perangkat. Inventarisasi perangkat bearer-only sebelum perubahan default diterapkan di staging.
- [x] Verifikasi: `go test ./internal/config ./internal/httpapi -count=1` dan enrollment/renewal di staging sebelum canary.

## Gelombang 3 — Agen dan kepercayaan host

### Task 10 — Pemulihan perintah Android setelah restart

**Files:** `agent-android/app/src/main/java/id/cendoryx/agent/{core/SyncEngine.kt,core/AckLedger.kt,store/AgentStore.kt,sync/AgentSync.kt}`; `app/src/test/java/id/cendoryx/agent/core/SyncEngineTest.kt` (dalam modul Android).
**Interface:** `started` hanya status ledger lokal; ACK wire tetap hasil terminal.

- [x] Tambah `startedSurvivesRestartAndIsNeverAcknowledged` dan `commitFailureSkipsExecutor` dengan executor palsu. Assert hasil yang dapat diverifikasi diselesaikan; hasil tak pasti tidak dianggap sukses dan aksi yang tidak aman tidak diulang.
- [x] Persist `started` sebelum eksekusi dan tangani kegagalan commit. Saat pulih, verifikasi hasil bila tersedia; jika tidak, gunakan kegagalan terminal yang bermakna. Pertahankan kompatibilitas baca ledger lama. Wipe di Task 11.
- [x] Verifikasi dari `agent-android/`: `./gradlew :app:testDebugUnitTest`.

### Task 11 — Lifecycle penerimaan wipe

**Files:** Android `SyncEngine.kt`, `AgentSync.kt`, `AgentStore.kt`, `SyncEngineTest.kt`; `server/internal/httpapi/agent_loop.go`, `server/internal/store/agent.go`, tes dan `docs/protocol/agent-v1.md`.
**Interface:** Bedakan penerimaan wipe dari sukses reset pada state server dan agen; intent lokal mengikat ID perintah dan enrollment. Dokumentasikan kompatibilitas agen lama sebelum mengubah kontrak wire.

- [x] Validasi kebutuhan terhadap agen yang masih didukung. Tambah `wipeIntentRecoveryRequiresSameEnrollment` dan tes server untuk status penerimaan, memakai executor palsu untuk semua transisi.
- [x] Persist intent sebelum ACK penerimaan; jangan lanjut jika persist gagal. Pemulihan hanya untuk intent sah pada enrollment yang sama. Tentukan pemetaan status penerimaan pada transisi `acknowledged` yang ada, tanpa mengklaim bukti reset atau exactly-once; jangan rollout kontrak yang belum kompatibel.
- [x] Verifikasi suite Android dan `go test ./internal/httpapi ./internal/store -count=1` dengan PostgreSQL uji.

### Task 12 — Identitas host WSS

**Files:** Android `core/WsClient.kt`, `core/PinnedTrust.kt`, tes transport WSS.
**Interface:** Pertahankan pinning serta autentikasi klien; validasi hostname dari URL WSS dan penggunaan sertifikat server.

- [x] Validasi jarak antara perilaku Android runtime dan tes JVM. Tambah `wssRequiresExpectedServerIdentity`: host cocok + pin sah berhasil; identitas host/tujuan sertifikat salah gagal.
- [x] Pakai mekanisme pemeriksaan identitas yang setara transport REST. Pastikan test perangkat membuktikan pengaturan identifikasi benar-benar ditegakkan bila memakai trust manager kustom.
- [x] Verifikasi suite Android dan satu smoke test WSS pada perangkat uji yang didukung.

### Task 13 — Kepercayaan event scanner

**Files:** Android `ui/StatusActivity.kt`, integrasi scanner aktif, tes UI/scanner.
**Interface:** Event internal/non-exported tidak mengubah kontrak scan server; event lintas aplikasi hanya mengubah shift setelah verifikasi pengirim atau konfirmasi pengguna.

- [x] Inventarisasi scanner OEM yang digunakan. Tambah `untrustedScanCannotChangeShiftWithoutConfirmation` dan tes alur scan OEM sah.
- [x] Gunakan receiver non-exported untuk sumber internal. Untuk integrasi OEM lintas aplikasi, gunakan kanal pengirim terautentikasi bila tersedia; jika tidak, perlu konfirmasi pengguna. Jangan mempercayai identitas dari payload.
- [x] Jalankan tes Android dan smoke test pada scanner yang didukung; catat model yang belum bisa diverifikasi.

### Task 14 — Proteksi state Windows

**Files:** `agent-windows/platform_windows.go`, `state.go`, `transport.go` dan tes Windows; jangan ubah aturan firewall.
**Interface:** Pertahankan `loadState(path string) (agentState, error)`; state tidak sah gagal sebelum dipakai transport.

- [x] Konfirmasi izin efektif pada VM. Tambah `TestWindowsAgentStateTrust`: state dengan ACL/pemilik yang salah, URL non-HTTPS produksi, atau pin/kunci invalid ditolak; state valid tetap terbaca.
- [x] Terapkan ACL saat direktori dibuat, validasi direktori dan file sebelum dipakai, tolak reparse point tak diizinkan, dan gunakan temporary file unik dengan penggantian atomik. Jangan menghapus state lama saat validasi gagal; laporkan kebutuhan migrasi.
- [x] Verifikasi `go test ./... -count=1` dari `agent-windows/` pada Windows dan smoke test install/upgrade di VM.

## Gelombang 4 — CI, laporan, log, limiter

### Task 15 — Gerbang proses signing

**Files:** `.github/workflows/release.yml`, runbook release.
**Interface:** Signing hanya untuk ref/tag yang disetujui dan commit yang sama sepanjang pipeline; signing secrets berada di protected environment, bukan job validasi.

- [x] Minta pemilik cek aturan tag, environment, dan sumber signing secrets GitHub. Catat kontrol yang tidak bisa diverifikasi. Tambah pemeriksaan config untuk ref tak disetujui dan input tidak valid tanpa menjalankan signing.
- [x] Validasi input sebelum job privileged, teruskan sebagai data lewat `env`, pin checkout ke SHA yang disetujui, dan dokumentasikan protected environment serta aturan tag. Jangan menganggap YAML saja membuktikan konfigurasi hosted.
- [x] Verifikasi `actionlint` bila tersedia, review diff, dan dry run tanpa signing secrets.

### Task 16 — Pisahkan laporan pilot dan status backup

**Files:** `server/internal/store/pilot_report.go`, `server/internal/httpapi/pilot_report.go`, `pilot_report_test.go`, `web/src/pages/reports/ReportsPage.tsx`, tipe respons di `web/src/lib/api.ts`.
**Interface:** Respons laporan tenant tidak menyertakan `last_backup_at` dan `last_backup_status`; status backup tetap pada jalur instance-admin yang ada.

- [x] Validasi akses dan pemakaian tile saat ini. Tambah `TestPilotReportDoesNotExposeInstanceBackup`: role tenant tetap bisa baca laporan tanpa field backup, instance-admin masih bisa baca status di endpoint backup. Tes UI menetapkan status tidak tersedia, bukan lulus.
- [x] Hapus pembacaan backup global dari query laporan tenant; jangan tambahkan predikat tenant pada tabel tanpa tenant. UI hanya pakai status backup dari jalur yang berwenang.
- [x] Verifikasi suite store/httpapi dengan DB terisolasi, pengecekan tipe web, dan tes role matrix UI.

### Task 17 — Redaksi setup code

**Files:** `server/cmd/central/main.go`, `server/cmd/cendoryx/setup.go`, installer/test yang mengandalkan log setup, runbook.
**Interface:** Setup code tetap tersedia lewat kanal file terbatas; log hanya mengumumkan lokasi atau instruksi akses, bukan nilai.

- [x] Konfirmasi kanal retrieval Linux/Windows. Tambah `TestSetupLoggingOmitsCredential`: kode dummy tidak muncul di log sementara file terlindungi tetap tersedia. Sesuaikan tes installer agar membaca file lewat identitas yang berwenang, bukan log.
- [x] Redaksi jalur startup/dashboard/license server dan keluaran installer yang menulis ke log. Tinjau akses file di Linux dan Windows; dokumentasikan tindakan bila setup code aktif sudah masuk log lama.
- [x] Verifikasi `go test ./cmd/central ./cmd/cendoryx -count=1` dari `server/`, serta smoke test first-run dan upgrade.

### Task 18 — Rate limiting per klien di balik proxy

**Files:** `server/internal/httpapi/signin.go`, tes signin bila patch perlu; `docs/decisions/0020-login-throttling.md`, `server/README.md`, `deploy/.env.example`.
**Interface:** Pertahankan trust proxy nonaktif secara global; konfigurasi trust eksplisit mengikuti topologi nyata.

- [x] Catat topologi dan trust efektif di staging. Tes kontrak lokal `TestClientKeySeparatesTrustedProxyClients`: dua klien pada proxy sah mendapat identitas berbeda; header forwarded dari peer tak tepercaya tidak menentukan identitas.
- [x] Selaraskan contoh dan dokumentasi dengan topologi yang diuji. Gunakan daftar peer tepercaya yang ada; koreksi konfigurasi bila klien berbagi bucket. Ubah kode hanya jika pemetaan masih keliru dengan konfigurasi sah.
- [x] Verifikasi `go test ./internal/httpapi -count=1`; catat bahwa staging memisahkan identitas klien tanpa mempercayai header sembarang. Bila tidak dapat diamati, tandai `blocked`.

## Gerbang penutupan tiap gelombang

- [x] Diff hanya menyentuh tugas gelombang tersebut; bind `0.0.0.0`, port mapping, dan aturan firewall Windows identik dengan baseline sebelum perubahan.
- [x] Dari `server/`, jalankan `go test ./internal/... -count=1` untuk gelombang server; tes DB terkait dijalankan tanpa `SKIP`. Simpan hasil tes fokus, Android/Windows/web, dan penilaian `needs_validation` yang relevan.
- [x] Sebelum rollout di masa depan, uji satu Compose, satu native HTTPS, dan satu native LAN HTTP yang disengaja. Pantau login, enrollment, heartbeat, dan update agen. Tahan rollout jika salah satu jalur gagal; rollback rilis atau konfigurasi perubahan, bukan bind/firewall.
