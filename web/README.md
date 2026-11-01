# Cendoryx Web (dashboard)

Frontend-first: mockup yang bisa diklik dan nantinya menjadi dashboard produksi (ADR 0011, 0012).

## Menjalankan
```
cd web
pnpm install
pnpm dev          # http://localhost:5173 — biarkan terminal tetap terbuka
pnpm build:file   # → web/dist-file/index.html, file mandiri (double-click, tanpa server)
```

## Data nyata (opsional)
Halaman Devices bisa membaca API backend melalui `?api=`. Aplikasi **menemukan** modenya sendiri: ia memanggil `GET /v1/auth/me` tanpa cookie lebih dulu.

| Server | `/v1/auth/me` | Yang terjadi |
|---|---|---|
| API demo (tanpa auth) | `404` | mode demo: tidak ada login, data perangkat langsung tampil |
| API terautentikasi | `401` lalu `200`/`401` dengan cookie | halaman login nyata; sesi disimpan server sebagai cookie `HttpOnly` |

```
# API demo (tanpa login)
http://localhost:5173/?api=http://127.0.0.1:18777#/devices

# API terautentikasi: pakai host yang SAMA agar cookie SameSite=Strict ikut terkirim,
# dan daftarkan origin dashboard di server (ADR 0022)
http://localhost:5173/?api=http://localhost:18778#/devices
```
Tanpa parameter itu, semua layar memakai data contoh. Di mode sesi, identitas di sidebar berasal dari server; nama tenant dan kuota kursi belum punya endpoint, jadi kursi disembunyikan dan tenant ditampilkan sebagai id pendek. Lihat [server/README.md](../server/README.md) dan [ADR 0022](../docs/decisions/0022-authenticated-origin-policy.md).

## Verifikasi UI
Dua skrip Playwright (`playwright-core` sudah ada di devDependencies, memakai Chrome yang terpasang):
```
node dev/e2e-demo-gate.cjs      # mockup mandiri: keluar -> halaman login (notice demo) -> masuk lagi
node dev/e2e-login.cjs <kode>   # login nyata ke API; butuh API + pnpm dev berjalan (lihat komentar skrip)
```
Keduanya keluar dengan kode 1 bila ada asersi yang gagal, jadi bisa dipakai di CI nanti.

## Struktur
| Path | Isi |
|---|---|
| `src/app/` | Shell (sidebar, topbar), router (hash history), Ctrl K, preferensi, toast, `AuthSession` (mode demo vs sesi nyata), `Taxonomy` (nama tenant/site/group dari API, fallback id pendek) |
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
