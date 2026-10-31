# Cendoryx backend foundation

The Go process exposes **operational endpoints** plus an optional, clearly-labelled demo read API.

| Endpoint | Default | Notes |
|---|---|---|
| `GET /healthz` | 200 | Process is alive. |
| `GET /readyz` | 503 | Ready only when the demo read API is enabled; still reports that authentication is missing. |
| `GET /v1/devices` | **404** | Mounted only in demo mode (below). |

## Authenticated read API (preferred)

```powershell
Get-Content migrations/0002_admin_auth.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
Get-Content dev/app-role.sql -Raw | docker compose exec -T postgres psql -U cendoryx_migrator -d cendoryx
$env:CENDORYX_DATABASE_URL="postgres://cendoryx_migrator:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
$env:CENDORYX_SEED_ADMIN_PASSWORD="dev-password-change-me"
go run ./cmd/seed                       # prints the admin email and current TOTP secret

$env:CENDORYX_DATABASE_URL="postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
$env:CENDORYX_AUTH_ENABLED="1"
$env:CENDORYX_LISTEN_ADDR="127.0.0.1:18778"
go run ./cmd/cendoryx
```

Sign in with password + TOTP (`go run ./cmd/totp -secret <BASE32>` prints the current code for development). The response sets an `HttpOnly`, `SameSite=Strict` session cookie; `GET /v1/devices` then uses the **session's** tenant. `POST /v1/auth/logout` revokes it.

The runtime role needs `SELECT, INSERT, UPDATE, DELETE` on `admin_session` (expired rows are removed on sign-in) and `SELECT, INSERT, UPDATE` on `admin_user`. A missing `DELETE` grant makes sign-in fail with 500 — the store integration test catches this.

Guards: sessions last 8 h by default (`CENDORYX_SESSION_HOURS`), logins answer a single generic 401, and unknown roles are denied. There is **no rate limiting, lockout or account recovery** yet — keep it on loopback until those exist.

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

Every response carries `X-Cendoryx-Mode: demo-unauthenticated`. CORS is limited to loopback origins and never allows credentials.

## Errors

| Status | When |
|---|---|
| 400 | `page_size` not a positive integer, `page_token` malformed, `site_id`/`group_id` not a UUID |
| 404 | Endpoint not mounted (demo mode off) |
| 500 | Storage failure (details are not returned) or server tenant misconfigured |

UUIDs are case-insensitive; values are normalised before querying.

## Tests
```powershell
go test ./...                       # unit tests, hermetic
$env:CENDORYX_TEST_DATABASE_URL="postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable"
go test ./internal/store -run IsolatesTenants -v   # proves RLS isolation, including cross-tenant blindness
```

**Never connect the API as a superuser or table owner:** both bypass row-level security, which makes isolation tests pass for the wrong reason.

The frontend mockup is not a security boundary. See [ADR 0017](../docs/decisions/0017-backend-foundation.md) and [ADR 0018](../docs/decisions/0018-first-vertical-slice.md).
