# Batch Enrollment Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Admin menerbitkan batch, mencetak lembar QR/PDF, dan memeriksa perangkat yang masuk melalui batch itu.

**Architecture:** Tambah pembacaan progres pada token yang ada, bukan sistem token baru. Dashboard mencetak payload penerbitan dari memori. Android memberi checklist onboarding; dukungan Zebra bergantung pada spike vendor.

**Tech Stack:** Go, PostgreSQL, React/TypeScript, `qrcode` yang sudah tersedia, CSS print, Android/Kotlin, Zebra StageNow/MX.

**Spec:** `docs/superpowers/specs/2026-11-24-task20-batch-enrollment-design.md`

## Global Constraints

- Android 9+ pilot, en/id, tanpa reset atau wipe tanpa izin terpisah.
- Token mentah dan kata sandi Wi-Fi hanya tersedia saat penerbitan; tidak masuk URL dashboard, penyimpanan browser, log, atau respons progres. Tidak ada dependensi PDF baru.
- Progres dibatasi `enrollment.issue` dan tenant sesi. Kuota terpakai bukan sinonim jumlah perangkat saat ini.
- Zebra: hanya klaim kompatibilitas setelah impor dan uji nyata dengan alat resmi. Non-Zebra: pengguna tetap memberi izin Aksesibilitas.
- Task tetap `[~]` sampai semua tes dan demo tercatat; lokal saja, tanpa push. Pakai `-buildvcs=false` saat membangun Go dan salin mockup setelah build web.

## Review Focus

1. Token tenant asing dan peran pembaca saja tidak bisa melihat progres (A).
2. Retry identitas yang sama tidak membakar kuota dua kali; respons progres tidak membawa rahasia (A).
3. Tanpa APK yang cocok untuk provisioning pabrik, jangan cetak lembar siap pakai; setelah dialog penerbitan ditutup tidak bisa cetak ulang (B).
4. Kembali dari Pengaturan tanpa menyetujui izin tidak menandai checklist selesai (C).
5. MX menolak izin yang tidak didukung: catat kegagalan, jangan tampilkan profil sebagai teruji (D).

---

### A. Progres batch dengan kredensial admin

**Files:** `server/internal/store/enrollment.go`, `server/internal/httpapi/enrollment.go`, tes `server/internal/store/enrollment_batch_test.go` dan `server/internal/httpapi/enrollment_batch_test.go`.

**Interfaces:** `(*PG).EnrollmentBatchProgress(ctx context.Context, tenantID, tokenID string, pageSize int, pageToken string) (EnrollmentBatchProgress, error)`. `GET /v1/enrollment-tokens/{id}/progress?page_size=&page_token=` mengembalikan `token` (metadata DTO token saja), `active_device_count`, `devices` (id, serial opsional, last_seen_at), `next_page_token`. Gunakan interface opsional pada `opts.Enrollment` agar fake lama tidak perlu stub baru.

- [ ] Tulis `TestEnrollmentBatchProgressTenantScopeAndQuota`: token maksimal 2; identitas awal berhasil, retry dengan token yang sama sebelum heartbeat mengembalikan ID yang sama tanpa menambah penggunaan, identitas kedua berhasil, identitas ketiga ditolak. Progres `uses_count=2`, `active_device_count=2`; pagination tanpa duplikasi; token tenant lain `404` di HTTP. `TestEnrollmentBatchProgressAuthorizationAndRedaction`: owner/admin `200`, viewer `403`, anonim `401`, token/hash/password/payload QR tidak muncul; ID tidak valid atau asing `404`.
- [ ] Jalankan tes baru; harapkan method belum ada atau endpoint `404` untuk admin.
- [ ] Implementasikan method dengan transaksi tenant/RLS, metadata token dan perangkat aktif `enrolled_via_token_id`; pisahkan penggunaan dari jumlah aktif. Tambahkan handler dengan `CapEnrollmentIssue`; pertahankan alur tulis token yang ada. Jangan menambah akses role lintas tenant.
- [ ] Jalankan paket store dan httpapi terhadap PostgreSQL uji yang bermigrasi, dengan biner `go test -c -buildvcs=false -o E:/gotmp-k2/t20-<paket>.test.exe`; uji dari direktori paket. Harapkan seluruh assertion lulus.

### B. Lembar QR sekali cetak dan panel progres

**Files:** `web/src/pages/enrollment/LiveEnrollmentPanel.tsx`, `web/src/lib/api.ts`, `web/src/lib/enrollmentQr.ts` (reuse), `web/src/i18n/{en,id}.ts`, `web/dev/e2e-batch-enrollment.cjs`.

**Interfaces:** konsumsi respons A dan `provisioningPayload(issued)`. `fetchEnrollmentBatchProgress(base: string, id: string, pageToken?: string, signal?: AbortSignal)` memakai cookie sesi. Cetak dari tampilan yang masih memegang `issued` di memori.

- [ ] Tulis E2E Chrome: terbitkan batch kuota 51; QR terlihat, tombol cetak muncul hanya bila payload bisa mem-provision perangkat pabrik; hasil cetak PDF berisi metadata dan QR, tidak menyertakan UI belakang; setelah dialog ditutup/reload progres tetap dibuka, tombol cetak dan rahasia tidak kembali. Cek paritas teks EN/ID dan kegagalan fetch progres yang dapat dicoba ulang.
- [ ] Jalankan `node web/dev/e2e-batch-enrollment.cjs` terhadap dashboard/API lab; sebelum implementasi tombol atau panel tidak ditemukan.
- [ ] Pertahankan form grup/kuota/TTL/Wi-Fi; tambah stylesheet `@media print` untuk lembar dan `window.print()` setelah QR siap. Jangan membuka URL dengan payload. Tambahkan tampilan progres paginated dari baris token, tanpa menyatukan `uses_count` dan `active_device_count`.
- [ ] Jalankan E2E, `pnpm exec tsc -b`, `node dev/check-i18n.mjs`, `pnpm build`, `pnpm build:file`, `node dev/e2e-demo-gate.cjs`. Verifikasi PDF dan salin `web/dist-file/index.html` ke `Cendoryx-Mockup.html`.

### C. Checklist Android non-Zebra

**Files:** `agent-android/app/src/main/java/id/cendoryx/agent/ui/StatusActivity.kt`, resource string `app/src/main/res/{values,values-in}`, tes `app/src/test/java/id/cendoryx/agent/core/OnboardingChecklistTest.kt` bila perlu logika murni.

- [ ] Buat tes keputusan: izin belum ada berarti pending; kunjungan ke Pengaturan saja tidak berarti selesai. Pastikan perangkat non-Zebra bisa membuka `Settings.ACTION_ACCESSIBILITY_SETTINGS` melalui klik pengguna.
- [ ] Buktikan tes gagal sebelum kode; tambahkan checklist dengan status aktual bila layanan sudah tersedia, atau petunjuk tanpa indikator selesai bila belum ada layanan yang bisa dideteksi. Jangan menambahkan layanan remote Task 23 atau mengubah grant secara otomatis.
- [ ] Jalankan `assembleDebug testDebugUnitTest lintDebug --offline -q` dan cek layar di Samsung lab tanpa reset atau pengubahan izin otomatis.

### D. Spike StageNow dan gerbang pilot

**Files:** laporan `docs/runbooks/task20-enrollment-batch.md`, catatan `docs/plans/2026-11-pilot-plan.md`. File ekspor hanya ditetapkan setelah format didukung vendor terbukti.

- [ ] Inventaris versi TC22, StageNow dan MX tanpa mengubah perangkat; cocokkan dengan dokumen resmi vendor. Uji impor, barcode dan dukungan izin di TC22 dengan persetujuan untuk perubahan perangkat yang dibutuhkan. Catat mode yang didukung dan penolakan nyata. Jangan samakan barcode StageNow dengan QR Android.
- [ ] Jika spike lulus, gunakan format XML/barcode resmi yang ditemukan dan uji Wi-Fi, pemasangan agent, serta izin yang vendor dukung. Bila alat, versi, atau izin tidak tersedia, dokumentasikan blokir dan jangan klaim fitur selesai.
- [ ] Demo batch 51 di lab: jalankan `cmd/loadagent` lewat proxy loopback dengan token batch untuk 50 perangkat; tambah TC22 dengan metode yang diizinkan, cek halaman progres dan periksa penolakan kuota berikutnya. Cetak PDF dan jalankan regresi TC22; minta izin terpisah jika butuh reset, enroll ulang yang mengganti state, atau perubahan izin uji. Jangan cantumkan token/Wi-Fi password dalam laporan.
- [ ] Simpan satu commit implementasi fokus dan commit bukti pilot terpisah. Hanya tandai `[x]` setelah semua gerbang lulus; jika tidak, catat yang tersisa.
