# Managed Config Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Admin menerapkan pengaturan Android bertingkat dari skema aplikasi yang ditemukan agent.

**Architecture:** Snapshot skema per perangkat dan paket. Rule membawa referensi skema untuk validasi server dan dikonfirmasi terhadap skema lokal sebelum Android menerapkannya. Editor mengikuti skema itu; rule lama tetap terpisah.

**Tech Stack:** Kotlin, Android DevicePolicyManager dan RestrictionsManager, Go, PostgreSQL, React, Playwright.

**Spec:** `docs/superpowers/specs/2026-11-24-task21-managed-config-design.md`

## Global Constraints

- Android 9+, UI en/id. Tanpa StageNow, bypass izin OS, perubahan Wi-Fi, reset, atau wipe.
- Pertahankan `oem_config` datar tanpa perubahan format. Jangan laporkan nilai konfigurasi perangkat atau nilai default yang mungkin rahasia.
- Status penerapan berarti Android menyimpan konfigurasi yang sama saat dibaca balik, bukan bukti efek OEMConfig.
- `main` lokal, tanpa push; biner Go `-buildvcs=false`, tes dikompilasi di `E:/gotmp-k2`. Salin mockup dari `web/dist-file/index.html` sesudah perubahan web. Jangan tandai `[x]` sebelum bukti fisik atau pengecualian eksplisit.

## Review Focus

1. Agent tidak boleh memilih tenant/perangkat tujuan saat melaporkan skema (A).
2. Package diperbarui setelah draft dibuat: publish menolak referensi skema usang; agent menolak skema lokal berbeda tanpa menulis apa pun (B, C).
3. `[]` berbeda dari tidak diisi; properti bertipe `bundle_array` dan `multi_select` tetap punya tipe Android yang benar meski kosong (B, C).
4. Ganti paket atau hapus rule tidak boleh meninggalkan konfigurasi terkelola yang lama atau menghapus konfigurasi milik rule lama (C).
5. Respons dari policy/perangkat yang sebelumnya dipilih tidak boleh menimpa editor yang baru dibuka (D).

### A. Kontrak dan snapshot skema

**Files:** buat `server/internal/managedconfig/schema.go`, `schema_test.go`, `server/migrations/0049_managed_config_schema.sql`, `server/internal/store/managedconfig.go`, `server/internal/httpapi/managedconfig.go` beserta tes. Sambungkan di `server/internal/httpapi/routes.go`, perbarui `server/dev/app-role.sql`.

**Interfaces:** `managedconfig.Field {key, title, type, choices?, children?}`. Tipe: `bool`, `integer`, `string`, `choice`, `multi_select`, `bundle`, `bundle_array`. `POST /v1/agent/managed-config/schemas` menerima `{schemas:[{package,fields}]}`; mengembalikan 204 untuk snapshot lengkap, termasuk `schemas:[]` saat semua target hilang. `GET /v1/policies/{id}/managed-config/schemas?device_id=&page_token=` mengembalikan `{schemas:[{package,schema_revision,fields}],next_page_token}` dan hanya menerima perangkat aktif dari grup policy. `schema_revision` adalah SHA-256 dari struktur dan pilihan yang memengaruhi validasi (urut stabil, tanpa judul), dihitung dengan kontrak kanonik bersama agent.

- [ ] RED: `TestSchemaSnapshotTenantScope`: agent A tidak bisa menulis untuk tenant B; daftar dari policy berbeda grup atau tenant menghasilkan 404, viewer 403; snapshot kosong menghapus daftar. `TestSchemaBoundsAndRevision`: label berubah tidak mengganti revisi, tipe atau pilihan berubah menggantinya; tipe tak dikenal, kunci duplikat, kedalaman >8, paket >32 atau >256 field per paket ditolak; default/values ditolak. Buktikan sebelum implementasi.
- [ ] GREEN: parse dan validasi snapshot hingga 512 KiB. Simpan dengan RLS dalam transaksi yang juga memeriksa perangkat aktif; POST mengikat identitas dari sesi device, GET memakai `policies.write`. Pagination paket 20. Jangan menyimpan nilai saat ini/default.
- [ ] Jalankan tes baru terhadap DB PostgreSQL kosong + migrasi; buktikan isolasi dan kontrak API lulus.

### B. Validasi policy server

**Files:** `server/internal/managedconfig/rule.go`, `rule_test.go`, `server/internal/policyrules/policyrules.go`, `server/internal/store/policy.go`, tes store policy.

**Interfaces:** `managed_config: {package, schema_device_id, schema_revision, restrictions}`; `managedconfig.ValidateRestrictions(fields []Field, raw json.RawMessage) error`. Referensi harus menunjuk snapshot aktif dalam grup policy pada saat save dan publish.

- [ ] RED: `TestManagedConfigDraftAndPublish`: cek nested bundle dan bundle array valid, `[]` sesuai skema, `null`/angka pecahan/integer di luar int32/pilihan asing/kunci asing ditolak, snapshot berubah antara save–publish menolak publish, duplikasi target dengan `oem_config` ditolak. Tes flat lama tetap sama.
- [ ] GREEN: validasi bentuk umum di `policyrules.Validate`; validasi skema dan grup di transaksi `SaveDraft` dan `PublishPolicy` yang sudah mengunci revisi. Batasi maksimal kedalaman 8, 256 nilai/entri, dan ukuran melalui batas body policy. `{}` berarti kosongkan konfigurasi paket itu; jangan mengubah versi published lama.
- [ ] Suite store/httpapi/policyrules dan `go vet ./...` lulus; tes integrasi tidak boleh skip.

### C. Agent Android

**Files:** buat `agent-android/app/src/main/java/id/cendoryx/agent/core/ManagedConfig.kt` dan `sync/AndroidManagedConfig.kt`; sambungkan `core/PolicyRules.kt`, `core/AgentWire.kt`, `core/HttpAgentApi.kt`, `sync/AgentSync.kt`, `sync/AndroidPolicyApplier.kt`, `store/AgentStore.kt`. Tes di `app/src/test/java/id/cendoryx/agent/core/ManagedConfigTest.kt` dan `app/src/androidTest/java/id/cendoryx/agent/sync/AndroidManagedConfigTest.kt`.

- [ ] RED: assert JSON nested bertipe menjadi nilai model yang tepat dan kembali ke bentuk semula; bandingkan golden revision dari A; revision berbeda tidak menghasilkan panggilan tulis; uji Android `Bundle[]`, `String[]`, termasuk array kosong; paket berubah/hilang membersihkan target managed miliknya saja. Amati gagal sebelum kode.
- [ ] GREEN: baca manifest melalui `RestrictionsManager` dan laporkan snapshot setelah enrollment dan saat inventaris berubah/refresh; jangan menulis defaults ke payload. Konversi berdasarkan skema (bukan menebak dari isi array). Terapkan dan baca balik rekursif. Lacak target `managed_config` terpisah dari `oem_config`, jangan menulis bila paket/skema tidak sesuai, jangan log nilai.
- [ ] Jalankan `assembleDebug testDebugUnitTest lintDebug --offline -q`; jalankan tes Android pada target uji yang diizinkan. Buktikan rule failure dan round-trip, bukan hanya compile.

### D. Editor, demo dan bukti

**Files:** `web/src/pages/policies/PoliciesPage.tsx`, buat `web/src/pages/policies/ManagedConfigEditor.tsx`, `web/src/lib/api.ts`, terjemahan en/id, `web/dev/e2e-managed-config.cjs`, `docs/plans/2026-11-pilot-plan.md`.

- [ ] RED: Chrome memilih perangkat lalu paket, mengisi satu bundle dan dua baris bundle array, menyimpan/reload/publish tanpa menghapus rule lain. Pindah policy saat respons skema lama ditahan tidak mengganti editor baru; tanpa skema jangan tampilkan form yang menebak tipe. Buktikan gagal sebelum kode.
- [ ] GREEN: sambungkan editor ke live draft; re-use komponen dan API; scope perangkat pada grup policy; abort fetch lama. Tampilkan perbedaan status Android vs efek vendor. E2E membuktikan draft/publish terhadap server lab.
- [ ] Jalankan `pnpm exec tsc -b`, `node dev/check-i18n.mjs`, kedua build, `node dev/e2e-demo-gate.cjs`, dan E2E baru; salin mockup. Uji TC22: preflight OEMConfig resmi, pilih pengaturan non-jaringan yang reversibel, cek efek lalu pulihkan. Jalankan regresi TC22 dengan izin sesuai cakupan. Bila aplikasi atau izin belum tersedia, catat gerbang belum lulus.
- [ ] Commit implementasi fokus, lalu commit bukti rencana. Jangan mulai Task 22 bila Task 21 belum selesai.
