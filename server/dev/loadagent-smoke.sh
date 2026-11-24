#!/usr/bin/env bash
# Run only with the disposable CI PostgreSQL service, from server/.
set -euo pipefail
export LC_ALL=C
agents=${LOAD_AGENTS:-200}
fanout=${LOAD_FANOUT:-0}
interval=${LOAD_INTERVAL:-200ms}
spread=${LOAD_HEARTBEAT_SPREAD:-0s}
pool=${LOAD_DB_POOL:-}
[[ -z $pool || $pool =~ ^[1-9][0-9]{0,2}$ ]]
[[ $spread =~ ^[0-9]+(ms|s|m)$ ]]
[[ $agents =~ ^[1-9][0-9]{0,3}$ && $agents -le 4000 ]]
[[ $fanout =~ ^(0|[1-9][0-9]{0,3})$ && $fanout -le 1000 && $fanout -le $agents ]]
root=$(mktemp -d)
mdm_pid= proxy_pid=
cleanup() {
  rc=$?
  if ((rc != 0)) && [[ -f "$root/mdm.log" ]]; then
    # Never print setup codes or enrollment tokens from fixture logs.
    printf 'Load smoke failed (exit %s)\n' "$rc" >&2
  fi
  if [[ -n "$proxy_pid" ]]; then kill "$proxy_pid" 2>/dev/null || true; wait "$proxy_pid" 2>/dev/null || true; fi
  if [[ -n "$mdm_pid" ]]; then kill "$mdm_pid" 2>/dev/null || true; wait "$mdm_pid" 2>/dev/null || true; fi
  rm -rf -- "$root"
}
trap cleanup EXIT
export PGDATABASE=cendoryx_load_ci
psql -d postgres -v ON_ERROR_STOP=1 -q -c "CREATE DATABASE $PGDATABASE"
for f in migrations/*.sql dev/app-role.sql; do psql -v ON_ERROR_STOP=1 -q -f "$f"; done
export CENDORYX_DATABASE_URL="postgres://cendoryx_migrator:local-development-only@127.0.0.1:5432/$PGDATABASE?sslmode=disable"
go build -buildvcs=false -o "$root/seed" ./cmd/seed
"$root/seed" >"$root/seed.log" 2>&1
psql -v ON_ERROR_STOP=1 -q -c "UPDATE admin_user SET totp_secret=NULL WHERE email='owner@sinarlogam.example'"
go build -buildvcs=false -o "$root/mdm" ./cmd/cendoryx
go build -buildvcs=false -o "$root/proxy" ./dev/devproxy
go build -buildvcs=false -o "$root/loadagent" ./cmd/loadagent
export CENDORYX_DATABASE_URL="postgres://cendoryx_app:local-development-only@127.0.0.1:5432/$PGDATABASE?sslmode=disable${pool:+&pool_max_conns=$pool}"
CENDORYX_AUTH_ENABLED=1 CENDORYX_LISTEN_ADDR=127.0.0.1:17841 CENDORYX_AGENT_LISTEN_ADDR=127.0.0.1:17842 \
  CENDORYX_DATA_DIR="$root/data" CENDORYX_MASTER_KEY="$(openssl rand -base64 32)" "$root/mdm" >"$root/mdm.log" 2>&1 &
mdm_pid=$!
"$root/proxy" -tcp 127.0.0.1:17843=127.0.0.1:17842 >"$root/proxy.log" 2>&1 &
proxy_pid=$!
for ((i=0; i<40; i++)); do
  if curl -fsS http://127.0.0.1:17841/readyz >/dev/null 2>&1; then break; fi
  kill -0 "$mdm_pid"
  sleep .25
done
curl -fsS -c "$root/cookie" -H 'Content-Type: application/json' --data-binary \
  '{"email":"owner@sinarlogam.example","password":"dev-password-change-me"}' http://127.0.0.1:17841/v1/auth/login >/dev/null
CENDORYX_LOAD_ENROLL_TOKEN=$(curl -fsS -b "$root/cookie" -H 'Content-Type: application/json' --data-binary \
  "{\"group_id\":\"00000000-0000-0000-0000-000000000031\",\"ttl_seconds\":72000,\"max_uses\":$agents}" \
  http://127.0.0.1:17841/v1/enrollment-tokens | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')
CENDORYX_LOAD_COOKIE=$(python3 -c 'import sys; print("; ".join("=".join(s.rstrip().split("\t")[-2:]) for s in open(sys.argv[1]) if s.count("\t") == 6))' "$root/cookie")
export CENDORYX_LOAD_ENROLL_TOKEN CENDORYX_LOAD_COOKIE
"$root/loadagent" -url https://127.0.0.1:17843 -ca "$root/data/pki/agent-server-ca.pem" -agents "$agents" -enroll-interval "$interval" \
  -admin-url http://127.0.0.1:17841 -fanout "$fanout" -heartbeat-spread "$spread"
[[ $(psql -At -c "SELECT count(*) FROM device WHERE serial_number LIKE 'load-%'") == "$agents" ]]
[[ $(psql -At -c "SELECT count(*) FROM device_credential WHERE kind='mtls-cert'") == "$agents" ]]
[[ $(psql -At -c "SELECT count(*) FROM device_event WHERE kind='agent_lifecycle'") == "$agents" ]]
[[ $(psql -At -c "SELECT count(*) FROM command WHERE command_type='ring' AND status='succeeded'") == "$fanout" ]]
printf 'PASS %s devices, certificates, and events; %s acknowledged commands\n' "$agents" "$fanout"
