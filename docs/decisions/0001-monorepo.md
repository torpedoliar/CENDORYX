# ADR 0001: Monorepo tunggal

**Status:** Diterima (2026-10-30)

**Konteks:** Dikerjakan oleh satu developer; server, dashboard, dan dua agent berbagi kontrak data.
**Keputusan:** Satu monorepo (`proto/`, `server/`, `web/`, `agent-android/`, `agent-windows/`, `portal/`, `deploy/`).
**Konsekuensi:** Perubahan kontrak lintas komponen dalam satu commit; CI perlu filter per path.
