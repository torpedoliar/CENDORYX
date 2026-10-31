# ADR 0002: Backend Go sebagai single binary

**Status:** Diterima (2026-10-30)

**Konteks:** Harus bisa dikirim sebagai on-prem yang mudah diinstal dan dijalankan offline, sekaligus SaaS.
**Keputusan:** Backend Go (Connect-RPC + sqlc + PostgreSQL). Dashboard React di-build statis dan di-embed ke binary via `embed`.
**Alternatif ditolak:** Node.js/NestJS — butuh runtime & node_modules di on-prem, footprint lebih besar.
**Konsekuensi:** Satu binary untuk on-prem; agent Windows (Go) dapat berbagi paket.
