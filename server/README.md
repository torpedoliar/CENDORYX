# Cendoryx backend foundation

The Go process exposes **operational endpoints**, an optional **authenticated read API**, and an optional demo read API kept only for local development.

| Endpoint | Credential | Notes |
|---|---|---|
| `GET /healthz` | — | Process is alive. |
| `GET /readyz` | — | 503 until a store is configured; still reports which capabilities exist. |
| `POST /v1/auth/login` | body | Password + TOTP. `200` sets the session cookie, `401` is generic, `429` when throttled. |
| `POST /v1/auth/logout` | cookie | Revokes the session row and clears the cookie; `204`. |
| `GET /v1/auth/me` | cookie | Current admin, tenant and role. |
| `GET /v1/devices` | cookie | Tenant comes from the **session**, never from the request. `holder_present` is always included; `current_shift` needs `custody.read` (ADR 0047). |
| `GET /v1/devices/{id}` | cookie | One device in the session tenant; malformed, absent and foreign ids all return `404` (`devices.read`, ADR 0039). `current_shift` (operator identity) is only emitted with `custody.read`; every role gets `holder_present` (ADR 0047). |
| `GET /v1/tenant` | cookie | The session's tenant: `id`, `name`. No licence or seat figures exist in the schema yet. |
| `GET /v1/sites` | cookie | `id`, `name`, `time_zone`; paginated. |
| `GET /v1/groups?site_id=` | cookie | `id`, `site_id`, `name`, `device_mode`; optional site filter; paginated. |
| `GET /v1/alerts?status=` | cookie | The tenant's alerts, newest first; optional `open`/`acknowledged`/`resolved` filter. |
| `GET /v1/alerts/{id}` | cookie | One alert. |
| `POST /v1/alerts/{id}/acknowledge` | cookie | The first write: `open` → `acknowledged`, idempotent, `409` once resolved. Guarded by the origin check (ADR 0024). |
| `GET /v1/audit-events` | cookie | The tenant's audit trail, newest first; `audit.read` (owner/admin only); paginated. |
| `GET /v1/custody/sessions` | cookie | Shift custody history, newest first; optional `device_id` (UUID), `employee_id` (1–64 chars, no surrounding blanks), `active=true` (only open sessions; an absent or `active=false` parameter means no active filter). Exposes operator employee ids/names, so it is gated on `custody.read` (owner/admin/operator-manager), not `devices.read`. Opaque keyset page token — stable when a session opens while paging. |
| `GET /v1/reports/usage?from=&to=` | cookie | Daily custody usage aggregates (UTC day buckets; open sessions count up to now). `custody.read`, inclusive range capped at 366 days; `from`/`to` are `YYYY-MM-DD`. |
| `GET /v1/operators?site_id=` | cookie | Paged operator list (employee id, name, department, active; `pin_verifier` never leaves the DB). `people.manage`. |
| `POST /v1/operators` | cookie | Create an operator (`site_id` UUID, `employee_id` 1–64, `name` 1–128, optional `department`/`preferred_language`/`active`). `201`, duplicate id `409`. `people.manage`, origin guard, audited (`operator.create`). |
| `PATCH /v1/operators/{id}` | cookie | Update `name`/`department`/`preferred_language`/`active` (employee id is insert-once). `people.manage`, origin guard, audited (`operator.update`). |
| `DELETE /v1/operators/{id}` | cookie | Delete an operator with no custody history; a referenced operator answers `409` (history keeps its FK). `people.manage`, origin guard, audited (`operator.delete`). |
| `GET /v1/apps` | cookie | APK catalog, newest first; `devices.read`. |
| `POST /v1/apps` | multipart | Upload an APK (`package`, `version_name`, `version_code`, `apk` ≤100 MiB). `devices.manage`, origin guard, audited (`app.upload`); a duplicate package+version_code answers `409`. |
| `GET /v1/agent/apps/{id}/apk` | device credential | Streams the APK of the device's tenant with `X-Cendoryx-Sha256`; the agent verifies it before installing. |
| `POST /v1/devices/{id}/commands` | cookie | Queue `lock`/`reboot`/`message` (`text`, 1–500 chars)/`wipe` (`confirm` = device serial or id). `Idempotency-Key` header required; `201` new, `200` replay, `409` key reused for another command, `404` foreign device. `devices.command`, origin guard (ADR 0028). |
| `GET /v1/devices/{id}/commands` | cookie | That device's commands, newest first; `devices.read`; paginated; `404` for a foreign device. |
| `POST /v1/commands/{id}/cancel` | cookie | `queued` → `cancelled`; `409` once sent or expired. `devices.command`, origin guard. |
| `GET /v1/commands/summary` | cookie | Counts per status (`queued`, `sent`, `acknowledged`, `succeeded`, `failed`, `cancelled`, `expired`, `total`) for the session tenant, so the dashboard need not page the whole history; `devices.read`. A background sweeper moves `queued`/`sent` commands past `expires_at` to `expired` once a minute (ADR 0036). |
| `GET /v1/policies` | cookie | The tenant's policies with `revision`, `published_version`, `has_draft`; `devices.read`; paginated. |
| `GET /v1/policies/{id}` | cookie | One policy with its versions, newest first; `devices.read`. |
| `PUT /v1/policies/{id}/draft` | cookie | Body `{"revision", "rules": {..}}`; `policies.write`. Stale revision `409`. Audited `policy.draft_save` (ADR 0029). |
| `POST /v1/policies/{id}/publish` | cookie | Body `{"revision"}`; `policies.publish`. Draft becomes an immutable version; `409` when stale or no draft. Audited `policy.publish`. |
| `POST /v1/enrollment-tokens` | cookie | Body `{"group_id", "ttl_seconds"?, "max_uses"?}` (24h / 1 use default, max 7 days); `enrollment.issue`. `201` returns the raw `token` **once**; only its SHA-256 is stored. Audited `enrollment.issue`. |
| `GET /v1/enrollment-tokens` | cookie | Tokens with derived `status`; never the raw token or hash; `enrollment.issue`; paginated. |
| `POST /v1/enrollment-tokens/{id}/revoke` | cookie | Final and idempotent; `enrollment.issue`. Audited `enrollment.revoke`. |
| `POST /v1/agent/enroll` | bearer token | **No session**: the agent presents a one-time enrollment token, the server creates the device and returns its credential once. Idempotent per (token, `device_key`); every refusal is an identical `403` (ADR 0033). |
| `POST /v1/agent/heartbeat` | device credential | Refreshes `last_seen_at`, battery, free storage, agent version and `policy_version_seen`; omitted facts keep last value. This is the version fetched/retained, not proof of enforcement (ADR 0034/0038). |
| `GET /v1/agent/commands?limit=` | device credential | Claims queued commands and marks them `sent` in one statement; expired work is never handed out. |
| `POST /v1/agent/commands/{id}/ack` | device credential | Records `succeeded`/`failed` once; a second ack is `404`. |
| `GET /v1/agent/policy` | device credential | The published policy of the device's **own** group (`policy_id`, `version`, `published_at`, `rules`); `204` when the group has none. Tenant and group come from the credential, never from the request (ADR 0036). |
| `GET /v1/devices` | demo | Only in demo mode (below): unauthenticated, loopback, tenant from config. |

## Authenticated read API (preferred)

```powershell
Get-Content migrations/0001_cendoryx_fase0.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0002_admin_auth.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0003_login_throttle.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0004_admin_email_normalised.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0005_alert.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0006_device_command.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0007_policy_publish_enrollment.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0008_device_enrollment.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0009_agent_loop.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0010_agent_policy_expiry.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0011_policy_version_seen.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0012_policy_apply.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0013_device_certificate.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content migrations/0014_enrollment_nonce.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content dev/app-role.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
$env:CENDORYX_DATABASE_URL="postgres://cendoryx_migrator:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
$env:CENDORYX_SEED_ADMIN_PASSWORD="dev-password-change-me"
go run ./cmd/seed                       # prints the admin email and current TOTP secret

$env:CENDORYX_DATABASE_URL="postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
$env:CENDORYX_AUTH_ENABLED="1"
$env:CENDORYX_LISTEN_ADDR="localhost:18778"     # "localhost", not 127.0.0.1: the cookie is SameSite=Strict
$env:CENDORYX_ALLOWED_ORIGINS="http://localhost:5173"  # only needed for a cross-origin dashboard
go run ./cmd/cendoryx
```

Sign in with password + TOTP (`go run ./cmd/totp -secret <BASE32>` prints the current code for development). The response sets an `HttpOnly`, `SameSite=Strict` session cookie; `GET /v1/devices` then uses the **session's** tenant. `POST /v1/auth/logout` revokes it.

`/v1/tenant`, `/v1/sites` and `/v1/groups` resolve the names behind device ids; all three take the tenant from the session and require `devices.read`. `/v1/alerts` reads require `alerts.read` and acknowledging requires `alerts.acknowledge`; the write also passes the origin guard, and the runtime role holds `SELECT, UPDATE` on `alert` only. Each acknowledge records an immutable row in `audit_event` in the same transaction, written as the session's admin; the role holds `SELECT, INSERT` on that table but no `UPDATE`/`DELETE`, so past events can be read (RLS-scoped to the tenant) and never altered (ADR 0025, ADR 0026). The dashboard signs in through the same endpoints (`web/README.md`). Because the cookie is `SameSite=Strict`, the dashboard and the API must be **same-site**: use `localhost` on both sides in development, and one registrable domain (e.g. `app.example.com` + `api.example.com`) in production.

An address is normalised in exactly one place: `auth.NormalizeEmail` trims and lowercases, the lookup then compares it **exactly**, and migration 0004 rejects any stored row that is not already lowercase ASCII. One rule instead of two implementations of "lowercase" that can drift (ADR 0021).

The runtime role needs `SELECT, INSERT, UPDATE, DELETE` on `admin_session` and `login_throttle` (both are swept on a successful sign-in) and only `SELECT` on `admin_user`: creating or editing an admin is a migrator task (`cmd/seed` today, an audited invitation path later). A missing `DELETE` grant makes sign-in fail with 500 — the store integration tests catch that, so apply `dev/app-role.sql` after every migration.

## Sign-in throttling

Two independent layers stop brute force and protect the CPU cost of argon2id:

| Layer | Key | Stored in | Default |
|---|---|---|---|
| Per-client quota | caller address | process memory | 10 failures at once, 20 per minute |
| Per-address lock | SHA-256 of the lowercased address | `login_throttle` table | 5 failures → 1 min, doubling to 15 min |

Only **failed** attempts spend the per-client quota, and a successful sign-in clears both layers. `429` carries `Retry-After` and `retry_after_seconds`. An address that does not exist is throttled exactly like a registered one, so the status cannot be used to enumerate accounts. Details and limits: [ADR 0020](../docs/decisions/0020-login-throttling.md).

| Variable | Default | Meaning |
|---|---|---|
| `CENDORYX_LOGIN_MAX_ATTEMPTS` | 5 | Consecutive failures that trigger the first lock. |
| `CENDORYX_LOGIN_LOCK_SECONDS` | 60 | First lock; doubles per further failure. |
| `CENDORYX_LOGIN_LOCK_MAX_SECONDS` | 900 | Upper bound; must be at least the first lock. |
| `CENDORYX_LOGIN_IP_BURST` | 10 | Failures tolerated at once per client. |
| `CENDORYX_LOGIN_IP_PER_MINUTE` | 20 | Client quota refill rate. |
| `CENDORYX_TRUST_PROXY` | off | Read the first `X-Forwarded-For` entry. Enable **only** behind a proxy that overwrites it. |
| `CENDORYX_SESSION_HOURS` | 8 | Session lifetime (1–72). |
| `CENDORYX_ALLOWED_ORIGINS` | empty | Comma-separated dashboard origins allowed to call the API **with** the session cookie, e.g. `http://localhost:5173`. Empty means same-origin only. Wildcards, paths and credentials in the URL are refused at start. See [ADR 0022](../docs/decisions/0022-authenticated-origin-policy.md). |
| `CENDORYX_TLS_CERT` / `CENDORYX_TLS_KEY` | empty | Optional PEM pair that makes the process serve TLS itself (ADR 0042, ADR 0031 §4). Both must be set together; the cert file must carry the **full chain** (leaf + CA). Dev material: `dev/gen-dev-tls.ps1`. |
| `CENDORYX_DEVICE_CLIENT_CA` | empty | PEM CA (or bundle) that signed device client certificates. Sets mTLS client-cert verification. Requires TLS. |
| `CENDORYX_DEVICE_CA_CERT` / `CENDORYX_DEVICE_CA_KEY` | empty | Device Issuing CA for signing client certificates (paired). |
| `CENDORYX_ATTESTATION_ROOTS` | empty | PEM bundle of attestation roots (Google roots in production). When set, `POST /v1/agent/enroll/begin` issues a nonce and an enrollment carrying an attestation chain is verified. |
- `CENDORYX_ATTESTATION_STATUS_FILE` / `CENDORYX_ATTESTATION_STATUS_URL` / `CENDORYX_ATTESTATION_STATUS_MODE` — daftar status (revoke/suspend) kunci attestation Google. Bila daftar dikonfigurasi, mode default **`enforce`** (chain yang serialnya terdaftar ditolak); set `warn` untuk hanya mencatat. Daftar memakai serial **desimal** (file Google saat ini) — verifier mencocokkan desimal dan hex.
- `CENDORYX_ATTESTATION_STATUS_REFRESH_MINUTES` — interval refresh daftar status dari URL (default 60, 0 = tanpa refresh berkala).
- `CENDORYX_APK_DIR` — direktori penyimpanan berkas APK katalog aplikasi (Fase 2). Kosong = unggah menjawab 501; daftar/baca tetap jalan. Nama berkas dibuat server, per tenant, dan hash SHA-256 diverifikasi agent sebelum instalasi.
- `CENDORYX_ALERT_EMAIL_TO` + `CENDORYX_SMTP_ADDR` + `CENDORYX_SMTP_FROM` (opsional `CENDORYX_SMTP_USER`/`CENDORYX_SMTP_PASS`) — kirim alert ke email (ADR 0010). Channel hanya aktif bila target dan relay lengkap; alert diantrekan dalam transaksi event dan dikirim worker dengan retry (maks 5, lalu `failed`).
- `CENDORYX_ALERT_TELEGRAM_CHAT_ID` + `CENDORYX_TELEGRAM_BOT_TOKEN` — kirim alert ke Telegram (ADR 0010). Token hanya dipakai di URL Bot API dan tidak pernah ikut ke error/log/baris database.

Still missing before exposing this beyond loopback: notifying the account owner about a lock, session rotation and idle timeout, and a shared throttle store for more than one replica. Recovery and unlock exist, but offline — see below.

## Reading the audit trail

`audit_event` is `FORCE ROW LEVEL SECURITY`, so a privileged `SELECT` without the tenant yields **0 rows rather than an error** — and a superuser (which the dev `POSTGRES_USER` happens to be) hides this. Always pin the tenant first:

```sql
SELECT set_config('app.tenant_id', '<tenant uuid>', false);
SELECT occurred_at, actor_type, actor_identifier, action, details
  FROM audit_event ORDER BY occurred_at DESC LIMIT 50;
```

The runtime role holds `SELECT, INSERT` but no `UPDATE`/`DELETE`, so a compromise of the app could *read* this tenant's trail but never rewrite or erase it. Reading through the API is gated on `audit.read` (owner/admin only) and always RLS-scoped to the session tenant ([ADR 0025](../docs/decisions/0025-admin-audit-trail.md), [ADR 0026](../docs/decisions/0026-audit-read-endpoint.md)).

## Admin recovery (offline)

Fase 0 has no email delivery, so recovery is a CLI that needs a role allowed to write `admin_user` (the runtime role deliberately cannot):

```powershell
go build -o ./cendoryx-admin.exe ./cmd/admin
$env:CENDORYX_DATABASE_URL="postgres://cendoryx_migrator:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
./cendoryx-admin.exe list                        # who exists, and who is currently locked
./cendoryx-admin.exe unlock owner@sinarlogam.example
$env:CENDORYX_ADMIN_PASSWORD="a-new-long-password"; ./cendoryx-admin.exe set-password owner@sinarlogam.example
./cendoryx-admin.exe reset-totp owner@sinarlogam.example   # prints the new secret and the current code
```

A password or TOTP reset also revokes every live session for that admin, in the same transaction. Addresses are normalised like sign-in, so a typo fails instead of matching someone else. `unlock`, `set-password` and `reset-totp` each append an `audit_event` row (`admin.unlock`, `admin.password_reset`, `admin.totp_reset`) in that same transaction, recorded as `cli` with the OS user, so a privileged credential change is never silent ([ADR 0025](../docs/decisions/0025-admin-audit-trail.md)). Rationale and limits: [ADR 0023](../docs/decisions/0023-offline-admin-recovery.md).

`pwsh -File dev/e2e-recovery.ps1` proves the whole path against the dev database (16 checks) without touching the seeded admin.

## Demo read API (development only)

It is unauthenticated. It refuses to start unless every guard below is satisfied:
- `CENDORYX_DEMO_READ_API=1`
- listen address is loopback (`127.0.0.1` or `localhost`)
- `CENDORYX_DEMO_TENANT_ID` is a tenant UUID — **never** taken from a request header or query
- `CENDORYX_DATABASE_URL` is set and reachable

```powershell
docker compose up -d
# seed once, as a privileged role (tenant bootstrap is a separate audited path)
$env:CENDORYX_DATABASE_URL="postgres://cendoryx_migrator:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
go run ./cmd/seed

# create the least-privilege runtime role, then run the server with it
Get-Content dev/app-role.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
$env:CENDORYX_DATABASE_URL="postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
$env:CENDORYX_DEMO_READ_API="1"
$env:CENDORYX_DEMO_TENANT_ID="00000000-0000-0000-0000-000000000011"
$env:CENDORYX_LISTEN_ADDR="127.0.0.1:18777"
go run ./cmd/cendoryx
```

Then open the dashboard with the API base:
```
http://localhost:5173/?api=http://127.0.0.1:18777#/devices
```

Every response carries `X-Cendoryx-Mode: demo-unauthenticated`. CORS is limited to loopback origins and never allows credentials. In auth mode, only the origins in `CENDORYX_ALLOWED_ORIGINS` may call the API with credentials; the dashboard must also be **same-site** with the API, because the session cookie is `SameSite=Strict` (ADR 0022).

## Errors

| Status | When |
|---|---|
| 400 | Body is not JSON with `email`, `password`, `totp_code`; `page_size` not a positive integer; `page_token` malformed; `site_id`/`group_id` not a UUID (also on `/v1/groups`); on `/v1/custody/sessions`, `device_id` not a UUID, `employee_id` out of 1–64 chars or with surrounding blanks, or `active` not `true`/`false` |
| 401 | Missing or invalid session; wrong password or code. The message never says which. A 401 that trips a lock also carries `retry_after_seconds`. |
| 403 | Authenticated role lacks the capability (for example a `viewer` on `/v1/custody/sessions`, which needs `custody.read`), or a foreign origin asks for the demo endpoint |
| 404 | Endpoint not mounted (demo mode off) |
| 429 | Per-client quota spent, or the address is briefly locked. Carries `Retry-After`. |
| 500 | Storage failure, unusable decoy hash, or the throttle cannot be read. Details are logged, never returned. |

UUIDs are case-insensitive; values are normalised before querying.

## Deployment (container)

`server/Dockerfile` builds static `cendoryx` and `cendoryx-admin` binaries into a non-root (`10001`) Alpine image that listens on `0.0.0.0:8080` and probes `/healthz`. `deploy/compose.prod.yml` runs PostgreSQL 16 (named volume, no published port), a one-shot `migrate` job and the API as `cendoryx_app`:

```powershell
Copy-Item ../deploy/.env.example ../deploy/.env      # then replace every value; nothing has a default
docker compose --env-file ../deploy/.env -f ../deploy/compose.prod.yml up -d --build
pwsh -File ../deploy/backup.ps1                      # or deploy/backup.sh; restore steps are in the script header
```

| Variable | Meaning |
|---|---|
| `CENDORYX_MIGRATOR_DB_PASSWORD` | Superuser password; used by `migrate`, backups and the recovery CLI only. |
| `CENDORYX_APP_DB_PASSWORD` | Password `migrate` sets on `cendoryx_app` (URL-safe). Change it and re-run `migrate` to rotate. |
| `CENDORYX_API_PORT` | Host port, bound to `127.0.0.1` only. |

`migrate` records applied files in `cendoryx_deploy.applied_migration` and is safe to re-run. The API serves plain HTTP: put a TLS-terminating proxy in front, and enable `CENDORYX_TRUST_PROXY` only if it overwrites `X-Forwarded-For`. CI (`.github/workflows/ci.yml`) applies every migration plus `dev/app-role.sql` to a fresh PostgreSQL 16 and runs `go vet` and `go test ./... -count=1` as `cendoryx_app`. Gaps (TLS, secrets manager, multi-replica): [ADR 0027](../docs/decisions/0027-ci-and-deployment.md).

## Tests
```powershell
go test ./...                       # unit tests, hermetic
$env:CENDORYX_TEST_DATABASE_URL="postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx_test?sslmode=disable"
- Database test terisolasi: `bash dev/init-test-db.sh` (Linux/CI) atau `pwsh -File dev/init-test-db.ps1` (Windows, memakai psql di dalam container Docker) menyiapkan `cendoryx_test` (migrasi + role + seed) dari nol, lalu arahkan `CENDORYX_TEST_*` ke sana — database dev tidak lagi menerima sampah fixture test.
$env:CENDORYX_TEST_MIGRATOR_URL="postgres://cendoryx_migrator:local-development-only@127.0.0.1:5432/cendoryx_test?sslmode=disable"
go test ./internal/store -count=1 -v   # RLS isolation, grants, constraints on real PostgreSQL (the migrator URL proves writes are rejected)
pwsh -File dev/e2e-throttle.ps1        # lock, expiry, client quota, spelling variants (exit 2 when no database)
pwsh -File dev/e2e-recovery.ps1        # unlock, password reset, TOTP reset (exit 2 when no database)
```

**Never connect the API as a superuser or table owner:** both bypass row-level security, which makes isolation tests pass for the wrong reason.

The frontend mockup is not a security boundary. See [ADR 0017](../docs/decisions/0017-backend-foundation.md), [ADR 0018](../docs/decisions/0018-first-vertical-slice.md), [ADR 0019](../docs/decisions/0019-admin-authentication.md), [ADR 0020](../docs/decisions/0020-login-throttling.md), [ADR 0021](../docs/decisions/0021-admin-email-normalisation.md) and [ADR 0023](../docs/decisions/0023-offline-admin-recovery.md).
