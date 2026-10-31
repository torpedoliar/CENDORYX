# ADR 0012: Style tile v1.0 sebagai patokan desain

**Status:** Diterima (2026-10-30)

## Konteks
Style tile "Clean Industrial" (ADR 0011) telah direview pemilik produk dan disetujui ("mantab").

## Keputusan
- Style tile v1.0 menjadi **patokan desain resmi** untuk seluruh aplikasi: dashboard web, Partner Console, dan layar agent.
- Snapshot beku: `docs/design/reference/style-tile-v1.0.html`. Versi hidup: `web/src/styletile/`.
- Seluruh layar wajib memakai design token dan komponen dasar di `web/src/`; nilai visual tidak boleh ditulis langsung.
- Perubahan patokan harus menaikkan versi design system dan dicatat di changelog-nya.

## Konsekuensi
- Konsistensi visual terjaga meski dikerjakan sendirian dalam waktu lama.
- Logo final (identitas visual) menggantikan `LogoMark` placeholder tanpa mengubah layout.
