# ADR 0003: Protobuf + Buf sebagai kontrak

**Status:** Diterima (2026-10-30)

**Keputusan:** Semua API (dashboard ↔ server, agent ↔ server) didefinisikan dalam Protobuf, dikelola Buf, dengan code generation untuk Go, TypeScript, dan Kotlin.
**Konsekuensi:** Kompatibilitas mundur dicek otomatis (`buf breaking`) — penting karena agent lama tetap hidup di lapangan.
