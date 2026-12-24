#!/usr/bin/env bash
# Runs the shipped web/web.conf in front of a stub `api` container, moves the api to another
# address and expects every proxied route to follow (it answered 502 until nginx was
# restarted). Needs Docker only; removes what it creates.
#
#   bash deploy/linux/test/check-web-nginx.sh        [PREFIX=name- PORT=18089 SUBNET=10.231.77]
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../../../web"
export MSYS_NO_PATHCONV=1
P="${PREFIX:-cdx-nginxchk-}"
PORT="${PORT:-18089}"
SUBNET="${SUBNET:-10.231.77}"
image="$(sed -n 's/^FROM \(nginx:[^ ]*\).*/\1/p' Dockerfile)"
tmp="$(mktemp -d)"
cleanup() { docker rm -f "${P}web" "${P}api" >/dev/null 2>&1 || true; docker network rm "${P}net" >/dev/null 2>&1 || true; rm -rf "$tmp"; }
trap cleanup EXIT

mkdir "$tmp/snippets"
cp security-headers.conf "$tmp/snippets/"
cat >"$tmp/stub.conf" <<'EOF'
server {
    listen 8080;
    location / { default_type text/plain; return 200 "api $request_uri upgrade=$http_upgrade connection=$http_connection\n"; }
}
EOF
# docker cp instead of bind mounts: the same on Linux and Git Bash.
host() { if command -v cygpath >/dev/null 2>&1; then cygpath -m "$1"; else printf '%s' "$1"; fi; }
start() { # name ip conf extra-docker-args...
  local name="$1" ip="$2" conf="$3"; shift 3
  docker create --name "$name" --network "${P}net" --ip "$ip" "$@" "$image" >/dev/null
  docker cp "$(host "$conf")" "$name:/etc/nginx/conf.d/default.conf" >/dev/null
  docker cp "$(host "$tmp/snippets")" "$name:/etc/nginx/" >/dev/null
  docker start "$name" >/dev/null
}

docker network create --subnet "$SUBNET.0/24" "${P}net" >/dev/null
start "${P}api" "$SUBNET.10" "$tmp/stub.conf" --network-alias api
start "${P}web" "$SUBNET.2" web.conf -p "127.0.0.1:$PORT:8080"

fails=0
get() { curl -sS --max-time 8 "$@" 2>&1 || true; }
expect() { # label want-substring curl-args...
  local label="$1" want="$2" got; shift 2
  got="$(get "$@")"
  case "$got" in
    *"$want"*) echo "ok   $label" ;;
    *) echo "FAIL $label: $(printf '%s' "$got" | head -c 200)"; fails=$((fails + 1)) ;;
  esac
}
routes() {
  local u="http://127.0.0.1:$PORT"
  expect "$1: /v1/ keeps path and query" 'api /v1/devices?q=a%20b upgrade= connection=close' "$u/v1/devices?q=a%20b"
  expect "$1: websocket upgrade is passed on" 'upgrade=websocket connection=upgrade' -H 'Upgrade: websocket' -H 'Connection: Upgrade' "$u/v1/x/ws"
  expect "$1: agent APK" 'api /agent/cendoryx-agent.apk ' "$u/agent/cendoryx-agent.apk"
  expect "$1: /healthz" 'api /healthz ' "$u/healthz"
  expect "$1: /readyz" 'api /readyz ' "$u/readyz"
}
for _ in $(seq 1 30); do [ "$(get "http://127.0.0.1:$PORT/nginx-health")" = ok ] && break; sleep 1; done
routes before

docker rm -f "${P}api" >/dev/null
start "${P}api" "$SUBNET.20" "$tmp/stub.conf" --network-alias api
sleep 12   # longer than the resolver cache in web.conf
routes "api at a new address"

echo "failures: $fails"
[ "$fails" -eq 0 ]
