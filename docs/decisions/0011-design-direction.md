# ADR 0011: Arah desain "Clean Industrial" & frontend-first

**Status:** Diterima (2026-10-30)

## Keputusan
- **Frontend dibangun lebih dulu** sebagai mockup yang bisa diklik (React + data contoh). Mockup ini **menjadi frontend produksi** yang nanti disambungkan ke backend, bukan gambar statis yang dibuang.
- Arah visual: **Clean Industrial** = gabungan *Clean Enterprise* (dasar) + *Industrial* (aksen). Rasio ±90% bersih : 10% industrial.
- **Tema terang default**, tema gelap opsional.
- **Kepadatan tabel dapat diubah** (Comfortable / Compact).
- **Navigasi sidebar kiri.**
- Layar prioritas mockup: Overview, Devices + detail, Shift Login (agent), Kiosk Builder, Custody Report.
- Langkah pertama: **style tile** untuk memvalidasi rasa visual sebelum layar penuh.

Detail: [docs/design/design-system.md](../design/design-system.md).
