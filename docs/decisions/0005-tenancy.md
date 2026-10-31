# ADR 0005: Model multi-tenant

**Status:** Diterima (2026-10-30)

**Keputusan:** Hierarki Platform → Partner → Tenant → Site → Group → Device. Satu database PostgreSQL dengan kolom `tenant_id` + Row Level Security. On-prem = Platform dengan satu Tenant (atau beberapa, untuk grup perusahaan).
**Konsekuensi:** Kode yang sama untuk SaaS dan on-prem; isolasi ditegakkan di level database.
