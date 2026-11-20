# ADR 0004: NATS JetStream untuk komunikasi agent

**Status:** **Digantikan** (2026-11-20) oleh [ADR 0031](0031-agent-protocol.md) dan [ADR 0044](0044-doorbell-and-outbox-mvp.md): agent memakai HTTPS + mTLS dengan long-poll doorbell (`/v1/agent/signal`) dan `pg_notify`; NATS/MQTT tidak dipakai di kode. Teks di bawah dipertahankan sebagai sejarah.

**Konteks:** Butuh push perintah real-time, hemat baterai, berjalan di jaringan tanpa Google (pabrik).
**Keputusan:** NATS + JetStream; agent Android terhubung via MQTT (didukung native oleh NATS). FCM hanya opsional untuk wake-up.
**Alternatif ditolak:** Mosquitto/EMQX + Redis + BullMQ — tiga komponen terpisah, berat untuk on-prem.
**Konsekuensi:** Satu komponen untuk pub/sub, antrian perintah, dan presence.
