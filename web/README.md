# Cendoryx Web (dashboard)

Frontend-first: mockup yang bisa diklik dan nantinya menjadi dashboard produksi (ADR 0011, 0012).

## Menjalankan
```
cd web
pnpm install
pnpm dev          # http://localhost:5173 — biarkan terminal tetap terbuka
pnpm build:file   # → web/dist-file/index.html, file mandiri (double-click, tanpa server)
```

## Struktur
| Path | Isi |
|---|---|
| `src/app/` | Shell (sidebar, topbar), router (hash history), Ctrl K, preferensi, toast |
| `src/pages/` | Layar. `devices/` = daftar + detail. `Soon.tsx` = placeholder layar berikutnya |
| `src/components/ui.tsx`, `ui2.tsx` | Komponen design system (Button, Led, AssetTag, BatteryGauge, Checkbox, FilterSelect, KV, …) |
| `src/mock/` | Data contoh deterministik: tenant, 3 site, 10 group, 1.312 perangkat, 830 operator, policy, aplikasi, perintah, custody |
| `src/i18n/` | Teks EN (default) + ID. TypeScript memastikan kedua bahasa punya kunci yang sama |
| `src/styles/index.css` | Design tokens (light/dark) |
| `src/styletile/` | Style tile v1.0, dapat dibuka di menu **Design system** |

## Aturan
- Tidak ada teks hard-coded di layar: semua lewat `t('…')`.
- Tidak ada warna, durasi animasi, atau font yang ditulis langsung: pakai token.
- Data contoh nanti diganti panggilan API (Connect-RPC) tanpa mengubah komponen layar.
