# ADR 0004: NATS JetStream untuk komunikasi agent

**Status:** Diterima (2026-10-30). **Sebagian digantikan** oleh [ADR 0031](0031-agent-protocol.md): jalur data MVP memakai HTTPS + mTLS, bukan MQTT; NATS kembali dipertimbangkan sebagai gerbang MQTT bila pilot menuntutnya.

**Konteks:** Butuh push perintah real-time, hemat baterai, berjalan di jaringan tanpa Google (pabrik).
**Keputusan:** NATS + JetStream; agent Android terhubung via MQTT (didukung native oleh NATS). FCM hanya opsional untuk wake-up.
**Alternatif ditolak:** Mosquitto/EMQX + Redis + BullMQ — tiga komponen terpisah, berat untuk on-prem.
**Konsekuensi:** Satu komponen untuk pub/sub, antrian perintah, dan presence.
