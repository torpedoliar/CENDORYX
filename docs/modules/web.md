# Modul: web

## Fungsi
Dashboard admin React 19 + TypeScript + Vite + Tailwind v4. Mendukung dua mode dari kode yang sama: **live** (terhubung ke API `server/` lewat `same-origin` atau `?api=`) dan **demo** (data contoh deterministik di `src/mock/`, termasuk build satu file HTML mandiri via `pnpm build:file`).

## File inti
- `web/package.json` — manifest `@cendoryx/web` (React 19, TanStack Router/Virtual, MapLibre GL + PMTiles, i18next, motion, qrcode, playwright-core).
- `web/src/main.tsx` — entrypoint aplikasi.
- `web/src/app/` — `Shell.tsx`, `router.tsx` (hash history), `AuthSession.tsx` (deteksi mode demo vs sesi cookie), `Taxonomy.tsx`, `CommandPalette.tsx`, `PrefsMenu.tsx`, `nav.ts`, `releases.tsx`, `toast.tsx`.
- `web/src/lib/api.ts` — `resolveApiBase()`, tipe DTO, dan seluruh panggilan HTTP/JSON ke `server/`.
- `web/src/lib/` lainnya — `enrollmentQr.ts`, `windowsEnrollment.ts`, `mapPackage.ts`, `siteMapCamera.ts`, `licenseReadiness.ts`, `licenseView.ts`, `roles.ts`, `errors.ts`, `exitPin.ts`, `format.ts`, `motion.ts`, `prefs.tsx`, `sample.ts`, `useMediaQuery.ts`.
- `web/src/pages/` — 21 folder layar (`overview`, `devices`, `groups`, `enrollment`, `policies`, `kiosk`, `apps`, `releases`, `webfilter`, `alerts`, `custody`, `operators`, `organization`, `partner`, `reports`, `audit`, `health`, `settings`, `setup`, `auth`, `agent`) + `Soon.tsx`.
- `web/src/components/` — `ui.tsx`, `ui2.tsx`, `Modal.tsx`, `ConfirmDialog.tsx`, `QrCode.tsx`, `SiteMap.tsx`, `LanguageToggle.tsx`, `LicenseReminderBanners.tsx` (banner pengingat paket/grace lisensi v2→v3).
- `web/src/i18n/` (`index.ts`, `en.ts`, `id.ts`) — kamus EN (default) & ID.
- `web/src/mock/` — data contoh deterministik (`data.ts`, `admin.ts`, `audit.ts`, `reports.ts`, `webFilter.ts`, `geo-sea.json`, `rng.ts`, `time.ts`).
- `web/dev/` — `check-i18n.mjs`, `totp.test.cjs`, unit tests `.mjs`/`.cjs`, dan harness E2E Playwright (`e2e-login.cjs`, `e2e-alerts.cjs`, `e2e-audit.cjs`, `e2e-commands.cjs`, `e2e-demo-gate.cjs`, dll.).

## Susunan menu (live)
Lima menu di samping (`app/nav.ts`), tab di dalamnya (`app/AppTabs.tsx`). Alamat lama tetap berlaku.

| Menu | Tab → rute |
|---|---|
| Beranda | Ringkasan `/overview`, Semua peringatan `/alerts` |
| Perangkat | Daftar HP `/devices`, Serah terima `/custody`, Operator & shift `/operators`; Tambah HP `/enrollment` |
| Grup & Aplikasi | Grup `/groups` (tab per grup: Kiosk, Aplikasi, Web, Keamanan, HP), Katalog aplikasi `/apps`, Filter web `/web-filter` |
| Laporan | Laporan `/reports`, Riwayat aktivitas `/audit` |
| Pengaturan | Organisasi `/organization`, Lisensi & Server `/settings?tab=`, Kesehatan sistem `/health` |

`/policies` dan `/kiosk` tidak tampil di menu mode live.

## Lonceng notifikasi
- Bilah atas: `app/NotificationBell.tsx` (menggantikan jam). Data `app/useNotifications.ts`, satu `NotificationsProvider` di `Shell` untuk lonceng dan Beranda; kalimat dan ikon kelompok di `app/noticeText.ts`. Muat ulang 30 detik, melambat sampai 5 menit saat gagal, berhenti saat tab tersembunyi. Gagal = "Belum bisa diperiksa", bukan 0.
- Kontrak: `GET /v1/notifications?scope=active|resolved`, `POST /v1/notifications/read` (`{groups:[{key,up_to}]}` atau `{all_up_to}`); waktu dikirim balik persis seperti diterima.
- Jenis, kategori, tujuan, hitungan, kelompok hari: `lib/notifications.ts`. Server tidak mengirim URL atau kalimat. Kartu tanpa tujuan bila halamannya tidak menampilkan apa pun bagi pengguna: server hanya `instance_admin`, pendaftaran hanya owner/admin. Jenis sumber non-`alert` dicocokkan per awalan (`update*`, `*remote_task*`, `enrollment*`); jenis tak dikenal menuju `/alerts`.
- Tujuan klik disorot lewat `lib/spot.ts` pada elemen `data-spot`.
- `/alerts?type=&site=` (diteruskan ke API sebagai `type`, `site_id`) menampilkan `device_name`/`site_name` dan memakai `next_page_token`. `/settings?tab=server&panel=backup|updates` membuka panelnya.
- Mode demo: `mock/notifications.ts`, diberi label "data contoh".

## Pola bersama
- Gaya (DESIGN.md v1.1): token di `styles/index.css`; `Card`, `Button`, `Badge`, `IconTile`, `Segmented`, `tabListCls`/`tabCls` di `components/ui.tsx`; `PageHeader` di `ui2.tsx`; kepala kartu `card-head` dan judul `title-card` di `styles/index.css`; bingkai Masuk/Setup/Reset di `components/AuthFrame.tsx`; `inputCls` di `Modal.tsx`; gerak di `lib/motion.ts`. Ubah di sana, jangan menyalin gaya per halaman.
- Beranda "Perlu tindakan": baris dibuat di `pages/overview/actionItems.ts` hanya dari data API. Satu baris per kelompok notifikasi aktif (ganti baris HP terputus dan peringatan); lisensi dan backup tetap punya baris keadaan sendiri; menandai dibaca tidak menghapus baris. Sumber yang gagal dibaca menjadi baris "belum bisa diperiksa"; "tidak ada" hanya bila semua sumber menjawab.
- Pesan gagal: selalu lewat `formatUserError` (`lib/errors.ts`), tiga baris: apa yang terjadi, langkahnya, `Detail: <kode>`. Jangan tampilkan `err.message`/`reason` server. Baris baru tampil karena `white-space: pre-line` pada `role=alert|status`.
- Halaman kosong: `components/EmptyState.tsx` + kunci `empty.<jenis>.*`; tanpa hak akses tampil `ask`, bukan tombol.
- Pencarian (Ctrl+K, `app/CommandPalette.tsx`): istilah lama ditaruh di `keywords` item `nav.ts`; halaman tersaring lewat `requiresRoles`/`requiresInstanceAdmin`.
- Tindakan berbahaya: tulis akibat di teks konfirmasi (`useConfirmDialog` atau `Modal`); hanya dialog teratas yang menangani Tab/Esc.

## Relasi
- **Memanggil:** REST JSON `server/internal/httpapi` (termasuk WebSocket remote view & `/v1/maps/*`).
- **Dipanggil oleh:** Browser admin; di produksi/installer dibundel ke `server/internal/webui/site/` dan disajikan dari origin yang sama.
- **Kontrak bersama:** DTO di `web/src/lib/api.ts` mencerminkan JSON response `server/internal/httpapi`; route SPA memakai hash history (`#/overview`, `#/devices`, `#/policies`, dst.). Contoh rantai lintas modul (Kiosk): `web/src/pages/kiosk/KioskBuilderPage.tsx` ↔ `server/internal/httpapi/kiosk_profiles.go` ↔ `agent-android/app/src/main/java/id/cendoryx/agent/sync/AndroidPolicyApplier.kt`.

## Perintah tes
- Paritas i18n: `cd web && node dev/check-i18n.mjs`
- Typecheck & build: `cd web && pnpm typecheck && pnpm build && pnpm build:file`
- Unit test TOTP (CI): `cd web && node dev/totp.test.cjs`
- Unit test lain: `node dev/notifications.test.cjs`, `dev/action-items.test.cjs`, `dev/connection-code.test.cjs`, `dev/license-errors.test.cjs`
- E2E stub (tanpa API, setelah `pnpm build`): `node dev/e2e-enrollment-wizard.cjs` — jaminan wizard Tambah HP (tautan Pengaturan, Windows tanpa APK, cabut token, cetak QR, status basi).
- E2E stub lonceng: `node dev/e2e-notifications.cjs` (`CENDORYX_SHOTS=<folder>` menyimpan tangkapan layar).
- E2E API asli (di luar CI): `node dev/e2e-tahap2-live.cjs --phase=unconfigured|configured`, `node dev/e2e-tahap3-live.cjs` (butuh `TAHAP3_PG_NAME` = kontainer Postgres sekali pakai)
- E2E Playwright (CI butuh API + Vite berjalan kecuali `e2e-demo-gate`): `cd web && node dev/e2e-login.cjs` (juga `e2e-alerts`, `e2e-audit`, `e2e-commands`, `e2e-demo-gate`).
- Dev server: `cd web && pnpm dev` (default `http://localhost:5173`).

## Jebakan terbukti dari kode
- `resolveApiBase()` mengabaikan query `?api=` saat `VITE_API_BASE` sudah diset pada build non-dev agar link berbahaya tidak mengarahkan form login ke server penyerang (`web/src/lib/api.ts:4-7`).
- Route `/releases` otomatis redirect ke `/apps` (`web/src/app/router.tsx:66`).
- Semua teks UI wajib lewat `t('...')` dan paritas kunci `en.ts` vs `id.ts` diperiksa CI (`web/dev/check-i18n.mjs`).
- Cookie sesi `SameSite=Strict`: gunakan `localhost` di dashboard dan API saat dev; mencampur `localhost` dan `127.0.0.1` membuat cookie tidak terkirim (`web/README.md:25-27`).
- `web/README.md:53` masih menyebut "Connect-RPC" dan baris 29 menyebut "nama tenant belum punya endpoint" — sudah usang (endpoint `GET /v1/tenant` ada di `server/internal/httpapi/routes.go:61`).
- Daftar lengkap layar yang masih memakai data sampel di mode live belum dipastikan per halaman.
