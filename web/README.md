# Cendoryx Web (dashboard)

Frontend-first: mockup yang bisa diklik dan nantinya menjadi dashboard produksi (ADR 0011).

## Menjalankan
```
cd web
pnpm install
pnpm dev        # http://localhost:5173
```

## File mandiri (tanpa server)
```
pnpm build:file   # → web/dist-file/index.html, bisa dibuka dengan double-click
```

## Isi saat ini
- **Style tile** (`src/styletile/`) — **patokan desain v1.0 (disetujui)**. Snapshot beku: `docs/design/reference/style-tile-v1.0.html`.
- Design tokens: `src/styles/index.css` (light/dark via `data-theme`).
- Komponen dasar: `src/components/ui.tsx` — Button, Led, AssetTag, BatteryGauge, RollingCounter, Segmented, Badge, LogoMark.
- Preferensi (tema, kepadatan, motion): `src/lib/prefs.tsx`, disimpan di localStorage.
- Token motion: `src/lib/motion.ts`.

Logo masih **placeholder** (identitas visual menyusul).

Spesifikasi: [docs/design/design-system.md](../docs/design/design-system.md).
