# Cendoryx backend foundation

The Go process currently exposes **only**:

- `GET /healthz` → 200: the process is alive.
- `GET /readyz` → 503: intentionally **not ready** for product traffic.
- Any other path → 404. No authentication, database, broker, agent gateway, or real MDM operation is wired yet.

```powershell
cd server
go test ./...
go run ./cmd/cendoryx
# open http://127.0.0.1:8080/healthz
```

`CENDORYX_LISTEN_ADDR` defaults to `127.0.0.1:8080`; bind to a reachable address only after TLS, authentication and secure deployment exist. `CENDORYX_SHUTDOWN_SECONDS` defaults to 10.

Next integration slices: [API contract](../docs/api-contract.md), [domain language](../CONTEXT.md), [tenant-safe schema](migrations/). The frontend mockup is **not** a security boundary.
