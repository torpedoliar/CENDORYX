# ADR 0003: Protobuf + Buf sebagai kontrak

**Status:** Diterima (2026-10-30); **direvisi sebagian (2026-11-20)**. Wire agent↔server dan dashboard↔server saat ini adalah JSON REST yang ditulis tangan (`/v1/...`, lihat [agent-v1](../protocol/agent-v1.md)); tidak ada codegen. File `proto/` tetap kontrak rujukan model data, tetapi `buf breaking` di CI **tidak** melindungi agent di lapangan selama wire bukan protobuf. Sampai ada codegen, kompatibilitas mundur wire JSON hanya dijaga tes server/agent, jadi perubahan wire harus bersifat tambah-saja (field baru opsional, tidak ada yang dihapus/diganti arti). Kembali ke codegen adalah keputusan terbuka.

**Keputusan:** Semua API (dashboard ↔ server, agent ↔ server) didefinisikan dalam Protobuf, dikelola Buf, dengan code generation untuk Go, TypeScript, dan Kotlin.
**Konsekuensi:** Kompatibilitas mundur dicek otomatis (`buf breaking`) — penting karena agent lama tetap hidup di lapangan.
