# Inventory App Policy Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Kelola aplikasi Android yang sudah terpasang dari inventaris, lewat draft policy grup dan publish yang terpisah.

**Architecture:** Inventaris membaca policy terbit untuk label aturan dan membawa pilihan ke editor Policies. Editor tetap satu-satunya tempat untuk meninjau, menyimpan, dan menerbitkan draft; validasi Go menjaga aturan aplikasi konsisten di semua jalur publish.

**Tech Stack:** Go, React, TypeScript, TanStack Router, Playwright, Android Device Owner.

**Spec:** [Kelola policy aplikasi dari inventaris Android](../specs/2026-11-26-inventory-app-policy-design.md)

## Global Constraints

- Pakai API, izin, draft/revisi, audit, dan enforcement yang sudah ada. Tidak ada override per perangkat, deploy APK, atau redesign Kiosk Builder.
- Status aturan terbit bukan bukti aplikasi sudah diblokir di perangkat. Tidak ada mutasi saat membuka editor dari inventaris.
- Tolak tumpang tindih `kiosk.allowlist` dan `apps.blocked`. Kiosk multi-app wajib menyertakan `id.cendoryx.agent`.
- Tidak menebak policy target, waktu inventaris, atau jumlah perangkat. Pengguna read-only tidak mendapat aksi edit.

## Review Focus

- Policy grup ada di halaman kedua; grup tanpa hasil atau dengan hasil ambigu tidak membuka editor untuk policy lain (Task 2).
- Inventaris gagal dimuat tidak tampil sebagai daftar kosong, dan heartbeat bukan tanggal laporan inventaris (Task 2).
- Draft berbeda dengan aturan terbit; satu tindakan tidak membuang `exit_pin`, aturan lain, atau perubahan admin ketika revisi berubah (Task 3).
- Chrome di kedua daftar, launcher hilang dari multi-app, atau launcher diblokir: validasi API menolak perubahan (Task 1).
- Cakupan lebih dari satu halaman dan ada perangkat offline; jumlah parsial tidak dianggap lengkap, status offline bukan diterapkan (Task 4).

---

### Task 1: Validasi aturan aplikasi di server

**Files:** `server/internal/policyrules/policyrules.go`, `server/internal/policyrules/policyrules_test.go`, `server/internal/store/policy_test.go`.

**Interface:** Pertahankan `policyrules.Validate(rules []byte) error`; `SavePolicyDraft` dan `PublishPolicy` sudah memanggilnya.

- [ ] Tambah `TestValidateAppRuleConsistency`: Chrome di kedua daftar ditolak; dua paket tanpa `id.cendoryx.agent` ditolak; pemblokiran `id.cendoryx.agent` ditolak; allowlist kosong, satu paket, dan launcher + Chrome dengan blocklist terpisah diterima. Tambah regresi store: draft lama yang tidak valid tidak dapat terbit dan versi terbit tidak berubah.
- [ ] Dari `server/`, jalankan `go test ./internal/policyrules ./internal/store -run 'AppRuleConsistency|InvalidAppDraft' -count=1 -v` dengan database uji terisolasi untuk tes store. Sebelum patch, kasus konflik harus gagal karena diterima, bukan karena tes dilewati.
- [ ] Setelah validasi bentuk masing-masing rule, cek irisan kedua daftar, keberadaan launcher untuk dua atau lebih package berbeda, dan larangan memblokir launcher. Jangan migrasi policy terbit lama; tampilkan konflik saat edit dan perbaiki sebelum publish berikutnya.
- [ ] Ulangi tes fokus dan `go test ./... -count=1`. Jalankan tes publish kiosk yang ada; bila fixture multi-app belum mencantumkan launcher, perbarui fixture ke policy valid dan pastikan kegagalan publish tampil jelas.

### Task 2: Inventaris live dan status aturan grup

**Files:** `web/src/pages/devices/DeviceDetail.tsx`, buat `web/src/pages/devices/InstalledAppsPanel.tsx`, `web/src/lib/api.ts`, `web/src/i18n/{en,id}.ts`, buat `web/dev/e2e-inventory-app-policy.cjs`.

**Interfaces:** `InstalledAppsPanel({ base, device }: { base: string; device: ApiDeviceDetail })`; perluas `fetchPolicies` dengan `pageToken?: string` tanpa mengubah pemanggil lama. Tambah `fetchGroupPolicies(base: string, groupId: string, signal?: AbortSignal): Promise<ApiPolicy[]>` di `api.ts`: telusuri seluruh token, cocokkan `group_id` persis, gunakan sesi live. Jika satu policy ditemukan, ambil detail dan baca versi dengan `state === 'published'` dan `version_number === published_version`.

- [ ] Tambah skenario Playwright `inventoryPublishedRules`: Chrome dari fixture inventaris tidak ada di katalog deploy, tetap ditemukan lewat `chrome`; policy cocok di halaman kedua; Chrome berlabel aturan terbit walau draft berbeda. Uji viewer, tidak ada policy, hasil ambigu, inventaris 200 kosong, serta kegagalan fetch. Pastikan tanggal tidak diambil dari `last_seen_at`.
- [ ] Jalankan `node dev/e2e-inventory-app-policy.cjs` dari `web/` dengan dashboard lab dan fixture Playwright; skenario pencarian/status gagal sebelum panel tersedia.
- [ ] Pindahkan render inventaris ke panel kecil. Pertahankan versi dan badge sistem. Label terbit: `Diizinkan di kiosk`, `Diblokir`, `Tanpa aturan khusus`, atau `Status policy belum diketahui`; konflik legacy tampil sebagai konflik, bukan status aman. `ApiDeviceApps` sekarang hanya memuat `apps` dan `count`: tampilkan waktu tidak tersedia, tanpa endpoint atau migrasi baru. Jika API tidak bisa membedakan belum melapor dari kosong, gunakan pesan `Belum ada data aplikasi` untuk keduanya dan pisahkan error fetch.
- [ ] Ulangi E2E dan `node dev/check-i18n.mjs && npm run build`.

### Task 3: Bawa pilihan aplikasi ke draft yang tepat

**Files:** `web/src/pages/devices/InstalledAppsPanel.tsx`, `web/src/app/router.tsx`, `web/src/pages/policies/PoliciesPage.tsx`, buat `web/src/pages/policies/inventoryAppChange.ts`, `web/src/i18n/{en,id}.ts`, `web/dev/e2e-inventory-app-policy.cjs`.

**Interfaces:** `/policies` menerima search opsional `deviceId`, `packageId`, `appAction`. `InventoryAppAction = 'add-kiosk' | 'remove-kiosk' | 'block' | 'unblock'`. `applyInventoryAppAction(rules: Record<string, unknown>, packageId: string, action: InventoryAppAction): Record<string, unknown>` hanya mengubah daftar terkait. Gunakan `fetchDevice`, `fetchGroupPolicies`, `fetchPolicyDetail` dan `savePolicyDraft` yang memakai revisi.

- [ ] Tambah skenario `draftHandoff`: navigasi dari Chrome, tidak ada request tulis sampai simpan; payload draft memuat perubahan yang dipilih, mempertahankan `kiosk.exit_pin`, `camera`, dan daftar lainnya; tidak memanggil publish. Uji hasil grup ambigu, perangkat retired, peran viewer, dan `409` dari revisi lama: tidak retry tulis otomatis, ajak muat ulang. Uji empat aksi, termasuk menyelesaikan konflik dengan menghapus aturan yang bertentangan secara eksplisit.
- [ ] Jalankan E2E, pastikan aksi inventaris belum menemukan editor/payload target sebelum patch.
- [ ] Tambah aksi untuk `POLICY_WRITE_ROLES` dan perangkat Android aktif. Di editor, validasi search, muat ulang detail perangkat dan verifikasi package dari inventaris terkini server. Cocokkan grup perangkat dengan tepat satu policy. Ambil draft server jika ada, selain itu versi terbit, atau `{}` untuk policy tanpa versi. Tampilkan konteks perubahan di editor; isi form, bukan menyimpan otomatis. Pertahankan revisi dari detail yang dimuat. Jika ada edit lokal yang belum disimpan, jangan menimpa; minta konfirmasi buang edit sebelum memuat konteks baru.
- [ ] Ulangi E2E dan build web. Pastikan tanpa search parameter editor biasa tetap berfungsi.

### Task 4: Tinjau dampak dan verifikasi lapangan

**Files:** `web/src/pages/policies/PoliciesPage.tsx`, `web/src/lib/api.ts` bila perlu helper pagination, `web/src/i18n/{en,id}.ts`, `web/dev/e2e-inventory-app-policy.cjs`, `docs/runbooks/pilot-operations.md`.

**Interfaces:** `fetchActiveGroupDeviceCount(base: string, groupId: string, signal: AbortSignal): Promise<number>` membaca semua halaman `fetchDevices({ groupId, pageToken, signal, credentials: 'include' })`, menghitung ID unik; endpoint daftar server sudah mengecualikan perangkat retired (`server/internal/store/pg.go:124`). Publish tetap memakai `publishPolicy(base, policyId, revision, 'include')`.

- [ ] Tambah `publishImpact`: modelkan dua halaman inventory perangkat termasuk perangkat offline, tampilkan jumlah penuh dan grup tepat. Kegagalan halaman kedua tampil sebagai cakupan tidak diketahui, bukan jumlah parsial; jangan izinkan konfirmasi publish dari alur inventaris tanpa cakupan yang diketahui. Tes bahwa data belum disimpan tidak dapat diterbitkan, klik batal tidak menulis, dan klik konfirmasi mengirim tepat satu publish memakai revisi draft yang ditinjau.
- [ ] Jalankan E2E; dialog/jumlah yang belum tersedia harus membuat tes gagal.
- [ ] Saat aturan aplikasi berubah, buka konfirmasi dari tombol publish yang sudah ada. Tampilkan nama grup jika API taksonomi mengembalikannya, dengan ID grup sebagai fallback, jumlah perangkat aktif termasuk offline, penambahan/penghapusan kedua daftar, dan keterangan jumlah sebagai snapshot. Bandingkan draft tersimpan dengan versi terbit; gunakan status penerapan live yang sudah ada di detail perangkat, bukan menandai diterapkan saat publish berhasil.
- [ ] Perbarui runbook: satu perangkat Device Owner di grup lab, Chrome sudah terpasang tanpa deploy. Pastikan simpan draft tidak mengubah perangkat, publish + sinkron menangguhkan Chrome, hapus blokir + publish memulihkan akses, dan kiosk dengan launcher menampilkan hanya app terpilih. Untuk rollback, terapkan kembali nilai aturan aplikasi sebelumnya sebagai draft, tinjau, lalu publish ulang. Jangan jalankan rollback atau uji blokir pada grup produksi.
- [ ] Ulangi `node dev/check-i18n.mjs && npm run build && node dev/e2e-inventory-app-policy.cjs`. Catat hasil uji perangkat fisik terpisah dari fixture browser. Simpan perubahan per task untuk review; commit hanya jika diminta.
