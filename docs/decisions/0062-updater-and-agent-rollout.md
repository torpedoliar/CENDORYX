# ADR 0062: Updater Transaksional, Rollout Agent Bertahap, dan Docker Digest

**Status:** Diterima (2026-11-23, Task 16).

## Keputusan

1. **Daemon `cendoryx-updater` terpisah di loopback dengan Bearer token.**
   `cendoryx-updater` (systemd `cendoryx-updater.service` di Linux / layanan `CendoryxUpdater` di Windows) hanya mendengarkan `127.0.0.1` dan mewajibkan `Authorization: Bearer <token>` dengan perbandingan *constant-time*. Engine yang sama dipakai baik oleh `cendoryx` maupun `cendoryx-license-server` melalui klien bersama `internal/updater.Client`.

2. **Pembaruan transaksional dan rollback otomatis.**
   Sebelum mengganti biner atau menerapkan migrasi (`cendoryx_deploy.applied_migration` memakai kolom `name`), updater mengambil backup `pg_dump -Fc`, mengarsipkan biner `.old`, me-reapply `app-role.sql` atau `license-server-role.sql` setelah migrasi baru, lalu memverifikasi `/readyz` serta `/v1/version`. Bila migrasi atau health check gagal, updater otomatis mengembalikan biner `.old` + `pg_restore` ke dump pra-update dan mencatat riwayat persisten di `updater-history.json` serta tabel `public.update_run` / `license_update_run`.

3. **Penyaringan hak (*entitlement*) rilis bertanda tangan dan dukungan air-gapped.**
   Endpoint `POST /v1/installations/releases` dan `POST /v1/installations/releases/{id}/download` memverifikasi permintaan bertanda tangan kunci instalasi Ed25519. Untuk lisensi `perpetual`, rilis dengan `released_at > maintenance_until` serta syarat `min_from_version` ditandai tidak memenuhi syarat (*ineligible*). Mode offline/air-gapped menerima unggahan bundle bertanda tangan langsung melalui `POST /v1/instance/updates/upload` dan `POST /v1/self-updates/upload`.

4. **Publikasi APK pilot lintas-tenant & rollout perangkat deterministik.**
   Saat bundle rilis `cendoryx` memuat artefak APK `pilot`, updater mempublikasikannya ke seluruh tenant `public.tenant` secara atomik per tenant dengan menyetel `app.tenant_id` untuk menjaga kepatuhan RLS. Pada `agent_loop.go`, pemilihan rilis agent memfilter channel (`stable` vs `pilot`) dan menerapkan persentase rollout deterministik via SHA-256 `(normalized_id:version_code) % 100 < rollout_percent`.

5. **Pinning digest Docker (`deploy/docker-update.sh`).**
   Penyebaran Docker menggunakan `image@sha256:...` (`CENDORYX_API_IMAGE`, `CENDORYX_WEB_IMAGE`), melakukan `pg_dump -Fc` pra-update dan verifikasi `/readyz` pasca-pull, serta rollback otomatis ke digest sebelumnya jika verifikasi gagal.
