# Desain: Kiosk Builder Nyata & Penghapusan Mockup Interaktif Dashboard

Tanggal: 2026-11-26  
Status: Disetujui pengguna (`ok`)

## 1. Masalah & Tujuan
Lima permukaan dashboard (`KioskBuilderPage`, `ReleasesPage`, `AppsPage`, `AlertsPage`, `AgentSimulatorPage`) masih memiliki tombol tulis lokal atau data contoh yang tampak seperti kontrol nyata. Target:
- **Kiosk Builder end-to-end:** rule `kiosk.layout` tersimpan per grup dalam `policy_version`, tervalidasi di Go + Kotlin, diterapkan di `KioskLauncherActivity`, dan diedit lewat `KioskBuilderPage` nyata dengan preview draft + dialog tinjau + publish.
- **Releases & Apps nyata:** memakai katalog `app_release` (`GET/POST /v1/apps`, plus `channel` DTO dan unduhan admin `GET /v1/apps/{id}/apk`), adopsi dari inventaris perangkat, dispatch `install_app` ke perangkat/grup, tanpa progress bar palsu atau auto-update per-app palsu.
- **Alerts & Simulator:** hapus tombol aksi browser-only dari tampilan sampel `AlertsPage` dan beri label tegas **"Pratinjau — bukan kontrol perangkat"** pada `AgentSimulatorPage`.

## 2. Skema `kiosk.layout`
```json
"kiosk": {
  "allowlist": ["id.cendoryx.agent", "com.android.chrome"],
  "exit_pin": { "...": "tetap opsional" },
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
- `layout` opsional. Absen = perilaku launcher default (kolom responsif, tile standar, paper, judul nama aplikasi, strip lengkap).
- Nilai valid (`policyrules.Validate` Go & `PolicyRules.parseKiosk` Kotlin):
  - `mode`: `"multi"` | `"single"`
  - `columns`: integer `2` | `3` | `4`
  - `tile`: `"m"` | `"l"`
  - `wallpaper`: `"paper"` | `"graphite"` | `"blueprint"`
  - `header_title`: string `<= 28` karakter (panjang UTF-8 rune)
  - `show_logo`: boolean
  - `strip`: objek berisi 5 boolean opsional/wajib (`operator`, `battery`, `wifi`, `clock`, `end_shift` — seluruh key harus boolean; di server kunci selain 5 nama tersebut ditolak).
- **Kompatibilitas Android:** jika `layout` tak dikenal atau rusak, `PolicyRules.parseKiosk` tetap mengembalikan `KioskRule(allowlist, exitPin, layout = null)` dan mencatat `UnsupportedRule("kiosk.layout", reason)` sehingga penguncian kiosk (`allowlist`) tidak batal.

## 3. Server API
1. `GET /v1/kiosk-profiles?group_id=` (capability `devices.read`, tenant RLS, nol tabel baru):
   - Membaca `device_group` + `policy` + versi terbaru (`draft` jika ada atau `published`) + hitungan `device` (`retired_at IS NULL`).
   - Jika `group_id` diisi: mengembalikan satu objek `{ group_id, group_name, device_count, policy_id, published_version, has_draft, draft_revision, layout, allowlist, updated_at }`.
   - Jika kosong: `{ profiles: [...] }`.
2. `GET /v1/apps/{id}/apk` (capability `devices.read`): streaming file APK katalog milik tenant dengan header `Content-Type`, `X-Cendoryx-Sha256`, `Content-Disposition` (reuse `handleDownloadApp` helper bersama). Serta tambah `channel` pada `appReleaseDTO` di `GET /v1/apps`.

## 4. Keputusan & Risiko
- **Profil = Grup (tanpa tabel baru):** YAGNI, satu sumber kebenaran policy per grup (`policy_version`), menghindari sinkronisasi ganda. Risiko: mengedit di `KioskBuilderPage` memperbarui rule `kiosk` pada policy grup terkait (aturan lain seperti `camera`, `apps`, `exit_pin` dipertahankan utuh).
- **Auto-update per aplikasi pihak ketiga:** ditandai eksplisit **belum tersedia** di UI; hanya self-update agent (`agent_update` stabil di heartbeat) yang tersedia. Risiko: nol, jujur terhadap kapabilitas server.
