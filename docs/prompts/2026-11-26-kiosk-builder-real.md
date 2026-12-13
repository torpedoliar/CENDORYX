# PROMPT: Kiosk Builder nyata + tombol/kartu mockup di menu lain

Salin seluruh dokumen ini sebagai instruksi awal sesi agent baru. Kerjakan sebagai produk
engineering di repo `torpedoliar/CENDORYX` (Cendoryx MDM). Baca `CLAUDE.md`, `AGENTS.md`,
`docs/superpowers/specs/`, dan `docs/decisions/` sebelum menulis kode.

---

## 0. Konteks repo (jangan riset ulang dari nol)

- Monorepo: `server/` (Go, pgx, PostgreSQL RLS), `agent-android/` (Kotlin, Device Owner),
  `web/` (React + TanStack Router hash history, Vite, Tailwind v4), `agent-windows/` (Go).
- CI: `.github/workflows/ci.yml` — job `server`, `web`, `agent-windows`, `proto`, `android`.
  Semua harus hijau. Format: `gofmt`, `tsc -b`, i18n parity `node web/dev/check-i18n.mjs`.
- Pola yang sudah berlaku dan WAJIB diikuti:
  - Policy disimpan sebagai `rules` JSONB per grup (`policy_version`), divalidasi
    `server/internal/policyrules/policyrules.go` (`Validate`), diterbitkan lewat
    `PUT /v1/policies/{id}/draft` + `POST /v1/policies/{id}/publish` (revisi optimistik → 409).
  - Agent Android menerapkan rules di `AndroidPolicyApplier.kt`, parsing di
    `core/PolicyRules.kt`. Rule yang tidak dikenal dilaporkan `unsupported` (tidak menggagalkan
    seluruh policy).
  - Dashboard: setiap halaman punya jalur **live** (API) dan **sample/mock** yang diberi label
    jelas; mode `api` hanya bila `?api=` ada (dev) atau `VITE_API_BASE=.` (image Docker).
  - i18n wajib paritas `en.ts`/`id.ts`; teks UI berbahasa Indonesia untuk operator.
  - Migrasi SQL append-only bernomor; jangan ubah migrasi yang sudah ada.
  - RLS: setiap tabel tenant baru wajib `ENABLE ROW LEVEL SECURITY` + policy `app.tenant_id`,
    plus grant di `server/dev/app-role.sql`.
- Palet komponen UI: `web/src/components/ui.tsx` (`Card`, `Badge`, `Button`, `Segmented`,
  `MechLabel`), `ui2.tsx` (`PageHeader`). Jangan bikin sistem desain paralel.
- Gaya kerja: TDD (tes gagal dulu), commit kecil, jangan push/merge tanpa izin pengguna.
  Laporkan hasil verifikasi dengan output nyata, bukan klaim.

## 1. Masalah yang diperbaiki

Lima halaman/panel di dashboard masih mengandalkan state browser, sehingga operator melihat
tombol "berhasil" yang tidak mengubah apa pun di server atau perangkat:

1. **Kiosk Builder** (`web/src/pages/kiosk/KioskBuilderPage.tsx`): profil, jumlah perangkat,
   tombol **Terbitkan**, dan seluruh knob (mode, kolom, tile, wallpaper, header, logo, status
   strip) berasal dari `mock/data.ts` + `kioskModel.ts`. Hanya panel kecil
   `LiveKioskPublish` yang benar-benar menulis `kiosk.allowlist`.
2. **Releases** (`web/src/pages/releases/ReleasesPage.tsx`, `web/src/app/releases.tsx`):
   seluruh state rilis, upload, rollout, dan progress adalah mock di memori. Server sudah
   punya katalog APK nyata (`app_release`, `GET/POST /v1/apps`, upload + download agent).
3. **Apps** (`web/src/pages/apps/AppsPage.tsx`): tombol unduh/auto-update/riwayat memakai
   `useReleases` mock; hanya `LiveAppsPanel` yang live.
4. **Alerts** (`web/src/pages/alerts/AlertsPage.tsx`): `LiveAlertsPanel` ada, tetapi tombol
   acknowledge/snooze pada tampilan sampel tetap mengubah state browser.
5. **Agent Simulator** (`web/src/pages/agent/AgentSimulatorPage.tsx`): seluruh layar memakai
   data mock dan `kioskProfiles`. Ini berguna sebagai preview, tetapi tidak boleh terlihat
   seperti kontrol nyata.

Akibat di lapangan: teknisi mengira kiosk layout/wallpaper/rollout sudah berlaku, padahal
agent Android hanya menerapkan `kiosk.allowlist` + `exit_pin`; dan build image Docker bisa
basi sehingga fitur baru tidak muncul (lihat §7).

## 2. Target yang harus dicapai

### A. Kiosk Builder nyata (prioritas utama)

End-to-end: dashboard menyimpan profil kiosk per grup, agent Android menerapkannya.

1. **Skema policy baru** memperluas rule `kiosk` (tetap satu rule, jangan rule terpisah):
   ```json
   "kiosk": {
     "allowlist": ["id.cendoryx.agent", "com.android.chrome"],
     "exit_pin": { "...": "sudah ada" },
     "layout": {
       "mode": "multi",
       "columns": 3,
       "tile": "l",
       "wallpaper": "blueprint",
       "header_title": "Quality Control",
       "show_logo": true,
       "strip": { "operator": true, "battery": true, "wifi": true, "clock": true, "end_shift": true }
     }
   }
   ```
   `layout` opsional; absen = perilaku sekarang (launcher auto-kolom, judul = nama aplikasi).
   Batas nilai: `mode` ∈ {multi, single}; `columns` ∈ {2,3,4}; `tile` ∈ {m,l};
   `wallpaper` ∈ {paper, graphite, blueprint}; `header_title` ≤ 28 karakter;
   `strip` boolean semua. Validasi di `policyrules.Validate` (Go) **dan** `PolicyRules.parseKiosk`
   (Kotlin), plus tes unit keduanya. Nilai tak dikenal → tolak di server; di agent lama
   (versi yang belum paham `layout`) harus tetap menerapkan `allowlist` dan melaporkan
   `layout` sebagai unsupported (bukan menggagalkan kiosk).

2. **Server**: tanpa tabel baru bila memungkinkan — profil adalah bagian dari policy grup.
   Tambah endpoint baca ringkas untuk builder:
   `GET /v1/kiosk-profiles?group_id=` → `{ group_id, group_name, device_count, policy_id,
   published_version, layout, allowlist, updated_at }` (capability `devices.read`),
   dan pakai endpoint policy yang ada untuk simpan/publish. Bila ternyata butuh tabel
   (mis. riwayat profil), ikuti pola migrasi + RLS + grant.

3. **Dashboard**: `KioskBuilderPage`:
   - Ganti `kioskProfiles` mock dengan daftar grup nyata + policy-nya (`fetchGroups`,
     `fetchGroupPolicies`, endpoint baru). Profil = grup, bukan entitas baru.
   - Preview (`KioskPreview`) tetap; ia merender `draft` nyata, bukan config mock.
   - Tombol **Terbitkan** memakai jalur draft→publish yang ada, dengan dialog tinjau
     (grup, jumlah perangkat, perubahan allowlist + layout) seperti fitur inventaris.
   - Mode demo tetap ada dan tetap berlabel jelas.
   - Keadaan tanpa izin tulis (`POLICY_WRITE_ROLES`) = read-only.

4. **Agent Android**: `KioskLauncherActivity` membaca `layout`:
   - `columns`/`tile` mengganti `columnsFor()` dan ukuran tile (pertahankan batas minimum
     tile 96dp dan perilaku adaptif bila layout absen).
   - `header_title` mengganti label organisasi di status strip; `show_logo` menampilkan
     logo aplikasi di strip.
   - `wallpaper` memetakan ke 3 latar (paper/graphite/blueprint) — tambahkan resource yang
     belum ada; jangan hardcode warna baru di luar `colors.xml`.
   - `strip` menyembunyikan/menampilkan elemen status (jam, baterai, operator, tombol akhiri
     shift). Elemen yang disembunyikan tidak boleh menghilangkan gestur exit PIN.
   - Uji di `KioskPlanTest`/tes JVM dengan Device Owner palsu, lalu nyatakan bahwa verifikasi
     perangkat fisik masih diperlukan.

### B. Releases & Apps nyata

- Hapus ketergantungan pada `web/src/app/releases.tsx` untuk data rilis; pakai
  `GET /v1/apps` + `POST /v1/apps` (upload) yang sudah ada. File APK disimpan server
  (`app_release` + object key); unduhan memakai endpoint yang tersedia.
- Rollout UI: bila belum ada backend rollout di luar `update_run` (riwayat update server,
  bukan rollout perangkat), **jangan** mensimulasikan progress palsu. Tampilkan status
  jujur: rilis terbit per channel, jumlah perangkat yang sudah melaporkan versi
  (dari inventaris), dan tombol **Kirim perintah install_app** ke grup/perangkat
  (`dispatchDeviceCommand` + `install_app` yang sudah ada). Batalkan animasi progress mock.
- Auto-update per produk: tandai **belum tersedia** atau implementasikan minimal dengan
  memakai `agent_update` heartbeat self-update yang sudah ada di `agent_loop.go`; jangan
  biarkan toggle yang tidak berefek.
- Halaman Agent Simulator: beri label tegas "Preview — bukan kontrol perangkat" dan
  sembunyikan saat `mode === 'api'`? (Keputusan Anda: pertahankan sebagai alat bantu,
  tetapi jangan menampilkan tombol aksi yang tampak nyata.)

### C. Alerts

- Tombol acknowledge/snooze di tampilan sampel wajib tidak write apa pun; gunakan panel
  live (`LiveAlertsPanel`) untuk aksi nyata dan hapus aksi palsu dari bagian mockup.

## 3. Definition of Done

1. `go test ./...` (server) hijau, termasuk tes validasi `kiosk.layout` dan endpoint baru.
2. `agent-android`: `testDebugUnitTest`, `lintDebug`, `assembleDebug` hijau dengan JDK 17;
   tes baru untuk parsing + penerapan layout.
3. `web`: `node dev/check-i18n.mjs`, `tsc --noEmit` (atau `pnpm typecheck`), `pnpm build` hijau.
4. E2E Playwright baru `web/dev/e2e-kiosk-builder.cjs`: pilih grup, ubah layout, simpan draft,
   tinjau dampak, publish, muat ulang halaman → nilai layout bertahan dari server.
   (Mock API dalam tes; E2E staging terpisah.)
5. E2E `e2e-inventory-app-policy.cjs` dan `e2e-pilot-gate.cjs` tetap lulus.
6. Tidak ada tombol Write yang hanya mengubah state browser pada halaman yang sudah live.
   Sisa mockup hanya di mode demo/sample dan wajib berlabel.
7. Runbook `docs/runbooks/pilot-operations.md`: tambah bagian layout kiosk + cara rollback
   (publish ulang versi layout sebelumnya).
8. Commit kecil per langkah; jangan push/merge tanpa izin pengguna.

## 4. Jebakan yang sudah ditemukan (jangan diulang)

- **Hash history TanStack menyambung `window.location.search` ke query hash terakhir**
  (`appAction=block?api=http://…`). Sanitasi nilai search sebelum dipakai; lihat
  `parseInventoryIntent` di `web/src/pages/policies/inventoryAppChange.ts`.
- **Docker image basi**: `cendoryx-web:local` bisa dari berhari-hari lalu. Setelah build,
  cek bundle yang disajikan: `curl -s http://127.0.0.1:8902/ | grep -o 'assets/index-[^\"]*\.js'`
  lalu grep penanda fitur. Jangan menyimpulkan "fitur hilang" tanpa cek ini.
- **`docker compose up -d web` menyalakan dependensi** (api, postgres, migrate) dan `api`
  gagal sehat bila `deploy/tls/device-ca.pem` tidak ada. Pakai `--no-deps` untuk web saja,
  dan kembalikan stack ke kondisi semula setelah uji.
- **Host Windows memblokir eksekusi binary `go test`** ("Access is denied"). Jalankan tes Go
  di kontainer: `golang:1.26-alpine` dengan bind mount read-only ke `server/` dan cache modul.
- **Launcher Android mengharuskan `id.cendoryx.agent` ada di allowlist multi-app**; validasi
  server sudah menegakkan ini (commit `0776584`). Jangan melemahkannya.
- Jangan menjalankan tes yang memblokir aplikasi pada grup produksi; uji pada satu perangkat
  Device Owner di grup lab.

## 5. Urutan kerja yang disarankan

1. Validasi `kiosk.layout` di server + tes (Go).
2. Parsing + penerapan layout di agent + tes JVM (Kotlin).
3. Endpoint baca profil kiosk + tes HTTP.
4. Dashboard Kiosk Builder live + preview draft + dialog tinjau + E2E.
5. Releases/Apps live (upload, unduh, kirim `install_app`), hapus progress mock.
6. Bersihkan aksi palsu di Alerts dan label Agent Simulator.
7. Runbook + verifikasi penuh + laporan.

## 6. Format laporan akhir

- Perubahan per area (file → alasan, satu baris masing-masing).
- Perintah verifikasi + hasil nyata (tail output, bukan klaim).
- Yang belum diverifikasi (mis. perangkat fisik, staging).
- Ruling/keputusan desain yang diambil beserta risikonya.
