# ADR 0007: Filter website via VPN lokal (DNS)

**Status:** Diterima (2026-10-30)

**Keputusan:** Agent menjalankan VpnService lokal (always-on, lockdown) yang menyaring query DNS terhadap allowlist/blocklist. Di Windows: filter DNS lokal + policy Chrome/Edge.
**Konsekuensi:** Pemblokiran per domain, bukan per URL lengkap (HTTPS). Cukup untuk kebutuhan pabrik.
