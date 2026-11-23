#!/usr/bin/env bash
# Cendoryx License Server installer for Linux (pilot plan Task 13).
# Supports Ubuntu 22.04/24.04 and Debian 12 (online or offline PostgreSQL bundle); RHEL best effort.
#
#   sudo ./install-license-server.sh
#   sudo ./install-license-server.sh --unattended --proxy-ip 10.0.0.2 [--port 18800]
#   sudo ./install-license-server.sh upgrade
#   sudo ./install-license-server.sh restore <backup.zip|backup.tar.gz>
#   sudo ./install-license-server.sh uninstall [--purge]
set -euo pipefail
export LC_ALL=C

PKG_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PREFIX=/opt/cendoryx-license-server
CONF_DIR=/etc/cendoryx-license-server
CONF="$CONF_DIR/license-server.conf"
INSTALLER_CONF="$CONF_DIR/installer.conf"
DATA_DIR=/var/lib/cendoryx-license-server
BACKUP_DIR="$DATA_DIR/backups"
SERVICE=cendoryx-license-server
UPDATER_SERVICE=cendoryx-license-updater
UPDATER_CONF="$CONF_DIR/updater.conf"
UPDATER_PORT=18911
DB=cendoryx_central
DB_ROLE=cendoryx_license
SVC_USER=cendoryx-license

MODE=install
UNATTENDED=0
PURGE=0
PROXY_IP=""
PORT=""
OLD_PORT=""
OLD_PROXY_IP=""
RESTORE_FILE=""
PASSPHRASE=""

say()  { printf '\033[1m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[33mwarning:\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }
usage() { sed -n '2,10p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }

while [ $# -gt 0 ]; do
  case "$1" in
    install|upgrade|uninstall) MODE="$1" ;;
    restore) MODE=restore; RESTORE_FILE="${2:-}"; shift ;;
    --unattended) UNATTENDED=1 ;;
    --purge) PURGE=1 ;;
    --proxy-ip) PROXY_IP="${2:-}"; shift ;;
    --port|--listen) PORT="${2:-}"; PORT="${PORT##*:}"; shift ;;
    --passphrase) PASSPHRASE="${2:-}"; shift ;;
    -h|--help) usage ;;
    *) die "unknown argument: $1 (see --help)" ;;
  esac
  shift
done

[ "$(id -u)" -eq 0 ] || die "run as root (sudo $0)"
command -v systemctl >/dev/null || die "systemd is required"

pkg_install() {
  if command -v apt-get >/dev/null; then
    DEBIAN_FRONTEND=noninteractive apt-get update -qq &&
      DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "$@" >/dev/null
  elif command -v dnf >/dev/null; then
    dnf install -y -q "$@" >/dev/null
  else
    die "no apt-get or dnf: install $* yourself and run again"
  fi
}

random_b64() { head -c "$1" /dev/urandom | base64 | tr -d '\n'; }
random_pw() { head -c 32 /dev/urandom | base64 | tr -d '\n/+=' | cut -c1-32; }
as_pg() { (cd / && runuser -u postgres -- "$@"); }
psql_db() { as_pg psql -v ON_ERROR_STOP=1 -q -d "$DB" "$@"; }
interactive() { [ "$UNATTENDED" -eq 0 ] && { [ -t 0 ] || [ "${CENDORYX_INSTALL_INTERACTIVE:-}" = 1 ]; }; }

conf_port() { [ -f "$CONF" ] && sed -n "s/^$1=.*:\([0-9][0-9]*\)[[:space:]]*\$/\1/p" "$CONF" | tail -1; return 0; }
remembered_proxy() { [ -f "$INSTALLER_CONF" ] && sed -n 's/^PROXY_IP=//p' "$INSTALLER_CONF" | tail -1; return 0; }

listening() {
  local hex
  hex="$(printf ':%04X' "$1")"
  awk -v h="$hex" '$4 == "0A" && substr($2, length($2) - 4) == h { f = 1 } END { exit !f }' /proc/net/tcp /proc/net/tcp6 2>/dev/null
}

port_problem() {
  local p="$1" start
  case "$p" in ''|*[!0-9]*) echo "must be a number from 1 to 65535"; return ;; esac
  if [ "$p" -lt 1 ] || [ "$p" -gt 65535 ]; then echo "must be a number from 1 to 65535"; return; fi
  start="$(cat /proc/sys/net/ipv4/ip_unprivileged_port_start 2>/dev/null || echo 1024)"
  if [ "$p" -lt "$start" ]; then echo "is below $start: the service runs without root rights and cannot listen there"; return; fi
  if [ "$p" -eq 5432 ]; then echo "is the PostgreSQL port"; return; fi
  if [ "$p" = "$OLD_PORT" ] && systemctl is-active -q "$SERVICE" 2>/dev/null; then return; fi
  if listening "$p"; then echo "is already used by another program"; fi
}

free_port() {
  local p="$1"
  for _ in $(seq 1 200); do
    if [ -z "$(port_problem "$p")" ]; then echo "$p"; return; fi
    p=$((p + 1))
  done
}

valid_ipv4() {
  local ip="$1" o
  [[ "$ip" =~ ^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$ ]] || return 1
  IFS=. read -r -a o <<<"$ip"
  for x in "${o[@]}"; do [ "$x" -le 255 ] || return 1; done
}

port_errors() {
  local why f
  why="$(port_problem "$PORT")"
  if [ -n "$why" ]; then
    f="$(free_port $(( ${PORT:-18800} < 1024 ? 18800 : ${PORT:-18800} + 100 )) || true)"
    echo "license server port $PORT $why${f:+ (free: $f)}"
  fi
  if [ -n "$PROXY_IP" ] && ! valid_ipv4 "$PROXY_IP"; then
    echo "proxy address $PROXY_IP is not an IPv4 address such as 10.0.0.2"
  fi
  return 0
}

choose_network() {
  local cur errs
  cur="$(conf_port CENDORYX_CENTRAL_LISTEN_ADDR)"
  OLD_PORT="$cur"; OLD_PROXY_IP="$(remembered_proxy)"
  [ -n "$PORT" ] || PORT="${cur:-18800}"
  [ -n "$PROXY_IP" ] || PROXY_IP="$OLD_PROXY_IP"
  if interactive; then
    [ -z "$(port_problem "$PORT")" ] || PORT="$(free_port 18800)"
    while :; do
      echo
      say "network settings (the reverse proxy forwards HTTPS to this port)"
      read -r -p "  license server port [$PORT]: " ans || true
      [ -z "${ans:-}" ] || PORT="$ans"
      read -r -p "  IP address of the reverse proxy (- for none) [${PROXY_IP:-none}]: " ans || true
      if [ "${ans:-}" = "-" ]; then PROXY_IP=""; elif [ -n "${ans:-}" ]; then PROXY_IP="$ans"; fi
      errs="$(port_errors)"
      [ -z "$errs" ] && break
      printf '%s\n' "$errs" | while read -r l; do warn "$l"; done
    done
  else
    errs="$(port_errors)"
    [ -z "$errs" ] || die "cannot use these settings: $(printf '%s; ' "$errs")run again with another --port"
  fi
  say "network: port $PORT; proxy ${PROXY_IP:-none (local firewall not restricted)}"
}

remember_network() {
  umask 077
  printf '# Written by Cendoryx License Server installer.\nPROXY_IP=%s\n' "$PROXY_IP" >"$INSTALLER_CONF"
  chmod 0600 "$INSTALLER_CONF"
}

sync_bootstrap() {
  sed -i -e "s|^CENDORYX_CENTRAL_LISTEN_ADDR=.*|CENDORYX_CENTRAL_LISTEN_ADDR=0.0.0.0:${PORT}|" "$CONF"
  [ "$OLD_PORT" = "$PORT" ] || say "bootstrap file: port is now $PORT"
  ensure_updater_config
}

ensure_updater_config() {
  [ -x "$PREFIX/bin/cendoryx-updater" ] || return 0
  local tok="" upw=""
  if [ -f "$CONF" ]; then
    tok="$(sed -n 's|^CENDORYX_CENTRAL_UPDATER_TOKEN=||p' "$CONF" | tail -1 || true)"
  fi
  if [ -z "$tok" ]; then
    tok="$(random_pw)"
    printf 'CENDORYX_CENTRAL_UPDATER_URL=http://127.0.0.1:%s\nCENDORYX_CENTRAL_UPDATER_TOKEN=%s\n' "$UPDATER_PORT" "$tok" >>"$CONF"
  fi
  if [ -f "$UPDATER_CONF" ]; then
    upw="$(sed -n 's|^CENDORYX_UPDATER_DATABASE_URL=postgres://cendoryx_ls_updater:\([^@]*\)@.*|\1|p' "$UPDATER_CONF" | tail -1 || true)"
  fi
  [ -n "$upw" ] || upw="$(random_pw)"
  as_pg psql -v ON_ERROR_STOP=1 -q -v pw="$upw" <<SQL
SELECT format('CREATE ROLE cendoryx_ls_updater SUPERUSER LOGIN PASSWORD %L', :'pw')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_ls_updater')
\gexec
SQL
  as_pg psql -v ON_ERROR_STOP=1 -q -v pw="$upw" <<<"ALTER ROLE cendoryx_ls_updater WITH SUPERUSER PASSWORD :'pw';"
  (
    umask 077
    cat >"$UPDATER_CONF" <<EOF
CENDORYX_UPDATER_PRODUCT=cendoryx-license-server
CENDORYX_UPDATER_LISTEN_ADDR=127.0.0.1:${UPDATER_PORT}
CENDORYX_UPDATER_TOKEN=${tok}
CENDORYX_UPDATER_MODE=native
CENDORYX_UPDATER_DATA_DIR=${DATA_DIR}
CENDORYX_UPDATER_BIN_DIR=${PREFIX}/bin
CENDORYX_UPDATER_MIGRATIONS_DIR=${PREFIX}/share/migrations-central
CENDORYX_UPDATER_APP_ROLE_SQL=${PREFIX}/share/license-server-role.sql
CENDORYX_UPDATER_DATABASE_URL=postgres://cendoryx_ls_updater:${upw}@127.0.0.1:5432/${DB}?sslmode=disable
CENDORYX_UPDATER_TARGET_SERVICE=${SERVICE}
CENDORYX_UPDATER_READY_URL=http://127.0.0.1:${PORT}/readyz
CENDORYX_UPDATER_VERSION_URL=http://127.0.0.1:${PORT}/v1/version
EOF
  )
  chmod 0600 "$UPDATER_CONF"
}

os_distro() {
  [ -r /etc/os-release ] || return 0
  local id="" ver=""
  id="$(sed -n 's/^ID=//p' /etc/os-release | head -1 | tr -d "\"' " | tr 'A-Z' 'a-z')"
  ver="$(sed -n 's/^VERSION_ID=//p' /etc/os-release | head -1 | tr -d "\"' ")"
  [ -n "$id" ] && [ -n "$ver" ] && echo "${id}-${ver}"
  return 0
}

bundled_distros() {
  local d list=""
  for d in "$PKG_DIR/debs"/*; do
    [ -d "$d" ] && list="${list:+$list, }$(basename "$d")"
  done
  echo "${list:-none}"
}

install_postgres_offline() {
  local deb_dir="$1" deb pkg ver cur st found=0
  local -a to_install=()
  if [ -f "$deb_dir/SHA256SUMS" ]; then
    (cd "$deb_dir" && sha256sum -c SHA256SUMS >/dev/null) || die "checksum mismatch in $deb_dir"
  fi
  shopt -s nullglob
  for deb in "$deb_dir"/*.deb; do
    found=$((found + 1))
    pkg="$(dpkg-deb -f "$deb" Package)"
    ver="$(dpkg-deb -f "$deb" Version)"
    st="$(dpkg-query -W -f='${Status}\t${Version}\n' "$pkg" 2>/dev/null || true)"
    case "$st" in
      "install ok installed"*)
        cur="${st#*$'\t'}"
        if dpkg --compare-versions "$cur" ge "$ver"; then continue; fi
        ;;
    esac
    to_install+=("$deb")
  done
  shopt -u nullglob
  [ "$found" -gt 0 ] || die "no .deb packages found in $deb_dir"
  if [ "${#to_install[@]}" -gt 0 ]; then
    local apt_empty rc=0
    apt_empty="$(mktemp -d)"
    : >"$apt_empty/sources.list"
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-download \
      -o APT::Sandbox::User=root \
      -o Dir::Cache::archives="$deb_dir" \
      -o Dir::Etc::sourcelist="$apt_empty/sources.list" \
      -o Dir::Etc::sourceparts="$apt_empty" \
      "${to_install[@]}" >/dev/null || rc=$?
    rm -rf "$apt_empty" "$deb_dir/partial" "$deb_dir/lock" 2>/dev/null || true
    return "$rc"
  fi
}

ensure_postgres() {
  if ! command -v psql >/dev/null || ! command -v pg_dump >/dev/null; then
    local distro deb_dir
    distro="$(os_distro)"
    deb_dir="$PKG_DIR/debs/$distro"
    if [ -n "$distro" ] && [ -d "$deb_dir" ] && compgen -G "$deb_dir/*.deb" >/dev/null && command -v apt-get >/dev/null; then
      say "installing PostgreSQL offline ($distro)"
      install_postgres_offline "$deb_dir"
    else
      [ -d "$PKG_DIR/debs" ] && warn "no offline bundle for ${distro:-unknown} (bundled: $(bundled_distros)); trying online repo"
      say "installing PostgreSQL"
      if command -v apt-get >/dev/null; then
        pkg_install postgresql || die "PostgreSQL install failed"
      else
        pkg_install postgresql-server postgresql || die "PostgreSQL install failed"
        [ -f /var/lib/pgsql/data/PG_VERSION ] || postgresql-setup --initdb
      fi
    fi
  fi
  systemctl enable --now postgresql >/dev/null 2>&1 || true
  for _ in $(seq 1 30); do as_pg psql -qtAc 'SELECT 1' >/dev/null 2>&1 && return; sleep 1; done
  die "PostgreSQL does not answer"
}

ensure_user_and_dirs() {
  id "$SVC_USER" >/dev/null 2>&1 || useradd --system --home-dir "$DATA_DIR" --shell /usr/sbin/nologin "$SVC_USER"
  install -d -m 0755 "$PREFIX" "$PREFIX/bin" "$PREFIX/share"
  install -d -m 0750 -o root -g "$SVC_USER" "$CONF_DIR"
  install -d -m 0750 -o "$SVC_USER" -g "$SVC_USER" "$DATA_DIR" "$BACKUP_DIR" "$DATA_DIR/releases"
}

install_files() {
  [ -f "$PKG_DIR/cendoryx-license-server" ] || die "cendoryx-license-server binary missing"
  [ -f "$PKG_DIR/license-server-role.sql" ] || die "license-server-role.sql missing"
  [ -d "$PKG_DIR/migrations-central" ] || die "migrations-central/ missing"

  install -m 0755 "$PKG_DIR/cendoryx-license-server" "$PREFIX/bin/cendoryx-license-server.new"
  if [ -f "$PKG_DIR/cendoryx-updater" ]; then
    install -m 0755 "$PKG_DIR/cendoryx-updater" "$PREFIX/bin/cendoryx-updater.new"
  fi
  rm -rf "$PREFIX/share/migrations-central.new"
  cp -r "$PKG_DIR/migrations-central" "$PREFIX/share/migrations-central.new"
  install -m 0644 "$PKG_DIR/license-server-role.sql" "$PREFIX/share/license-server-role.sql"
  chmod -R a+rX "$PREFIX/share"
  [ -f "$PREFIX/bin/cendoryx-license-server" ] && mv -f "$PREFIX/bin/cendoryx-license-server" "$PREFIX/bin/cendoryx-license-server.old"
  mv -f "$PREFIX/bin/cendoryx-license-server.new" "$PREFIX/bin/cendoryx-license-server"
  if [ -f "$PREFIX/bin/cendoryx-updater.new" ]; then
    [ -f "$PREFIX/bin/cendoryx-updater" ] && mv -f "$PREFIX/bin/cendoryx-updater" "$PREFIX/bin/cendoryx-updater.old"
    mv -f "$PREFIX/bin/cendoryx-updater.new" "$PREFIX/bin/cendoryx-updater"
  fi
  rm -rf "$PREFIX/share/migrations-central"
  mv "$PREFIX/share/migrations-central.new" "$PREFIX/share/migrations-central"
}

db_password() {
  if [ -f "$CONF" ]; then
    sed -n "s|^CENDORYX_CENTRAL_DATABASE_URL=postgres://${DB_ROLE}:\([^@]*\)@.*|\1|p" "$CONF"
  else
    random_pw
  fi
}

migrate() {
  local pw="$1" f name done_already
  say "applying License Server database migrations"
  as_pg psql -v ON_ERROR_STOP=1 -qtAc "SELECT 1 FROM pg_database WHERE datname = '$DB'" | grep -q 1 || as_pg createdb "$DB"
  psql_db -c "CREATE SCHEMA IF NOT EXISTS cendoryx_deploy" \
    -c "CREATE TABLE IF NOT EXISTS cendoryx_deploy.applied_migration (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())" \
    -c "REVOKE ALL ON SCHEMA cendoryx_deploy FROM PUBLIC"
  for f in "$PREFIX/share/migrations-central"/*.sql; do
    name="$(basename "$f")"
    done_already="$(psql_db -tA -v name="$name" <<<"SELECT count(*) FROM cendoryx_deploy.applied_migration WHERE name = :'name';")"
    if [ "$done_already" = "1" ]; then continue; fi
    psql_db -1 -f "$f" -c "INSERT INTO cendoryx_deploy.applied_migration (name) VALUES ('$name')"
  done
  as_pg psql -v ON_ERROR_STOP=1 -q -v pw="$pw" <<SQL
SELECT format('CREATE ROLE ${DB_ROLE} LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT', :'pw')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${DB_ROLE}')
\gexec
SQL
  psql_db -f "$PREFIX/share/license-server-role.sql"
  as_pg psql -v ON_ERROR_STOP=1 -q -v pw="$pw" <<<"ALTER ROLE ${DB_ROLE} PASSWORD :'pw';"
}

write_bootstrap() {
  local pw="$1"
  if [ -f "$CONF" ]; then
    say "keeping existing bootstrap file $CONF"
    sync_bootstrap
    return
  fi
  say "writing bootstrap file $CONF"
  umask 027
  cat >"$CONF" <<EOF
# Written once by Cendoryx License Server installer on $(date -u +%Y-%m-%dT%H:%M:%SZ).
CENDORYX_CENTRAL_DATABASE_URL=postgres://${DB_ROLE}:${pw}@127.0.0.1:5432/${DB}?sslmode=disable
CENDORYX_CENTRAL_LISTEN_ADDR=0.0.0.0:${PORT}
CENDORYX_CENTRAL_DATA_DIR=${DATA_DIR}
CENDORYX_CENTRAL_MASTER_KEY=$(random_b64 32)
EOF
  chown root:"$SVC_USER" "$CONF"
  chmod 0640 "$CONF"
  ensure_updater_config
}

write_units() {
  cat >/etc/systemd/system/$SERVICE.service <<EOF
[Unit]
Description=Cendoryx License Server
After=network-online.target postgresql.service
Wants=network-online.target
Requires=postgresql.service

[Service]
User=$SVC_USER
Group=$SVC_USER
ExecStart=$PREFIX/bin/cendoryx-license-server -config $CONF
Restart=on-failure
RestartSec=3
LimitNOFILE=65536
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectControlGroups=yes
RestrictSUIDSGID=yes
ReadWritePaths=$DATA_DIR
CapabilityBoundingSet=

[Install]
WantedBy=multi-user.target
EOF
  if [ -x "$PREFIX/bin/cendoryx-updater" ]; then
    cat >/etc/systemd/system/$UPDATER_SERVICE.service <<EOF
[Unit]
Description=Cendoryx License Server Updater Service
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
User=root
ExecStart=$PREFIX/bin/cendoryx-updater -config $UPDATER_CONF
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF
  fi
  systemctl daemon-reload
  if [ -f "/etc/systemd/system/$UPDATER_SERVICE.service" ]; then
    systemctl enable "$UPDATER_SERVICE" >/dev/null 2>&1 || true
    systemctl restart "$UPDATER_SERVICE"
  fi
}

firewall() {
  local ufw_on=0 fwd_on=0
  command -v ufw >/dev/null && ufw status 2>/dev/null | grep -q "Status: active" && ufw_on=1
  command -v firewall-cmd >/dev/null && firewall-cmd --state >/dev/null 2>&1 && fwd_on=1
  if [ -n "$OLD_PROXY_IP" ] && [ -n "$OLD_PORT" ]; then
    if [ "$OLD_PROXY_IP" != "$PROXY_IP" ] || [ "$OLD_PORT" != "$PORT" ]; then
      [ "$ufw_on" -eq 1 ] && ufw delete allow from "$OLD_PROXY_IP" to any port "$OLD_PORT" proto tcp >/dev/null 2>&1 || true
      [ "$fwd_on" -eq 1 ] && firewall-cmd -q --permanent --remove-rich-rule="rule family=ipv4 source address=$OLD_PROXY_IP port port=$OLD_PORT protocol=tcp accept" 2>/dev/null || true
    fi
  fi
  if [ -z "$PROXY_IP" ]; then
    [ "$fwd_on" -eq 1 ] && { firewall-cmd -q --reload || true; }
    warn "no proxy address given: allow port $PORT only from the reverse proxy in your firewall"
    return 0
  fi
  if [ "$ufw_on" -eq 1 ]; then
    ufw allow from "$PROXY_IP" to any port "$PORT" proto tcp >/dev/null
    say "ufw: port $PORT allowed from $PROXY_IP only"
  elif [ "$fwd_on" -eq 1 ]; then
    firewall-cmd -q --permanent --add-rich-rule="rule family=ipv4 source address=$PROXY_IP port port=$PORT protocol=tcp accept"
    firewall-cmd -q --reload
    say "firewalld: port $PORT allowed from $PROXY_IP only"
  else
    warn "no active ufw/firewalld: allow port $PORT only from $PROXY_IP in your firewall"
  fi
}

http_ready() {
  local p="$1" line
  if command -v curl >/dev/null; then
    curl -fsS "http://127.0.0.1:${p}/readyz" >/dev/null 2>&1
    return $?
  fi
  exec 3<>"/dev/tcp/127.0.0.1/${p}" 2>/dev/null || return 1
  printf 'GET /readyz HTTP/1.0\r\nHost: 127.0.0.1\r\n\r\n' >&3 2>/dev/null || { exec 3>&- 3<&-; return 1; }
  IFS= read -r line <&3 || line=""
  exec 3>&- 3<&-
  case "$line" in *" 200 "*) return 0 ;; *) return 1 ;; esac
}

wait_ready() {
  local p
  p="$(conf_port CENDORYX_CENTRAL_LISTEN_ADDR)"
  [ -n "$p" ] || p="$PORT"
  for _ in $(seq 1 60); do
    if http_ready "$p"; then return 0; fi
    sleep 1
  done
  return 1
}

backup() {
  local label="$1" ts out tmp
  ts="$(date -u +%Y%m%dT%H%M%SZ)"
  out="$BACKUP_DIR/cendoryx-license-$label-$ts.tar.gz"
  tmp="$(mktemp -d)"
  chmod 0755 "$tmp"
  as_pg pg_dump -Fc -d "$DB" >"$tmp/db.dump"
  cp -a "$CONF" "$tmp/license-server.conf"
  tar -C "$DATA_DIR" --exclude=./backups -czf "$tmp/data.tar.gz" .
  tar -C "$tmp" -czf "$out" db.dump license-server.conf data.tar.gz
  chmod 0600 "$out"
  rm -rf "$tmp"
  echo "$out"
}

print_setup_code() {
  local code_file="$DATA_DIR/setup-code.txt"
  for _ in $(seq 1 20); do [ -f "$code_file" ] && break; sleep 1; done
  if [ -f "$code_file" ]; then
    echo
    say "open the License Server UI and complete the first-run setup wizard with this code:"
    printf '\n      \033[1m%s\033[0m\n\n' "$(cat "$code_file")"
  fi
}

do_install() {
  ensure_postgres
  ensure_user_and_dirs
  choose_network
  local pw
  pw="$(db_password)"
  install_files
  migrate "$pw"
  write_bootstrap "$pw"
  write_units
  firewall
  remember_network
  systemctl enable "$SERVICE" >/dev/null 2>&1
  systemctl restart "$SERVICE"
  wait_ready || { journalctl -u "$SERVICE" -n 40 --no-pager >&2 || true; die "License Server did not become ready"; }
  local host_ip
  host_ip="$(hostname -I 2>/dev/null | awk '{print $1}')"
  say "Cendoryx License Server is running: http://${host_ip:-127.0.0.1}:${PORT}/"
  print_setup_code
}

do_upgrade() {
  [ -f "$CONF" ] || die "no installation found ($CONF missing); run install first"
  ensure_postgres
  say "backing up before upgrade"
  local bk change=0
  bk="$(backup pre-upgrade)"
  say "backup: $bk"
  [ -n "$PORT$PROXY_IP" ] && change=1
  systemctl stop "$SERVICE"
  if [ "$change" -eq 1 ]; then UNATTENDED=1 choose_network; fi
  install_files
  migrate "$(db_password)"
  if [ "$change" -eq 1 ]; then sync_bootstrap; firewall; remember_network; fi
  write_units
  systemctl start "$SERVICE"
  if wait_ready; then
    say "upgrade complete"
    return
  fi
  warn "new version failed readiness check; rolling back"
  [ -f "$PREFIX/bin/cendoryx-license-server.old" ] && mv -f "$PREFIX/bin/cendoryx-license-server.old" "$PREFIX/bin/cendoryx-license-server"
  systemctl restart "$SERVICE"
  wait_ready && warn "rolled back; restore $bk if schema restore needed" || die "rollback failed: restore $bk"
  exit 1
}

do_restore() {
  [ -f "$RESTORE_FILE" ] || die "usage: $0 restore <backup.tar.gz|backup.zip>"
  ensure_postgres
  ensure_user_and_dirs
  local tmp
  tmp="$(mktemp -d)"
  chmod 0755 "$tmp"
  case "$RESTORE_FILE" in
    *.zip) command -v unzip >/dev/null && unzip -q "$RESTORE_FILE" -d "$tmp" || python3 -m zipfile -e "$RESTORE_FILE" "$tmp" ;;
    *) tar -C "$tmp" -xzf "$RESTORE_FILE" ;;
  esac
  [ -f "$tmp/db.dump" ] || die "not a License Server backup: db.dump missing"
  [ -f "$tmp/license-server.conf" ] || [ -f "$tmp/license-server.conf.enc" ] || die "license-server.conf(.enc) missing"
  [ -x "$PREFIX/bin/cendoryx-license-server" ] || install_files
  if [ ! -f "$tmp/license-server.conf" ] && [ -f "$tmp/license-server.conf.enc" ]; then
    local pass="${PASSPHRASE:-${CENDORYX_BACKUP_PASSPHRASE:-}}"
    if [ -z "$pass" ] && interactive; then
      read -r -s -p "Backup passphrase (to decrypt license-server.conf.enc): " pass || true
      echo
    fi
    [ -n "$pass" ] || die "encrypted bootstrap requires --passphrase or CENDORYX_BACKUP_PASSPHRASE"
    CENDORYX_BACKUP_PASSPHRASE="$pass" "$PREFIX/bin/cendoryx-license-server" decrypt-bootstrap "$tmp/license-server.conf.enc" "$tmp/license-server.conf" || die "failed to decrypt license-server.conf.enc"
  fi
  systemctl stop "$SERVICE" 2>/dev/null || true
  say "restoring database"
  local pw
  pw="$(sed -n "s|^CENDORYX_CENTRAL_DATABASE_URL=postgres://${DB_ROLE}:\([^@]*\)@.*|\1|p" "$tmp/license-server.conf")"
  as_pg psql -v ON_ERROR_STOP=1 -q -v pw="$pw" <<SQL
SELECT format('CREATE ROLE ${DB_ROLE} LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT', :'pw')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${DB_ROLE}')
\gexec
SQL
  as_pg psql -v ON_ERROR_STOP=1 -qc "DROP DATABASE IF EXISTS $DB WITH (FORCE)"
  as_pg createdb "$DB"
  chmod 0644 "$tmp/db.dump"
  as_pg pg_restore --no-owner --role=postgres -d "$DB" "$tmp/db.dump" || warn "pg_restore reported warnings"
  if [ -f "$tmp/data.tar.gz" ]; then
    find "$DATA_DIR" -mindepth 1 -maxdepth 1 ! -name backups -exec rm -rf {} +
    tar -C "$DATA_DIR" -xzf "$tmp/data.tar.gz"
    chown -R "$SVC_USER:$SVC_USER" "$DATA_DIR"
  fi
  install -m 0640 -o root -g "$SVC_USER" "$tmp/license-server.conf" "$CONF"
  rm -rf "$tmp"
  choose_network
  sync_bootstrap
  firewall
  remember_network
  migrate "$(db_password)"
  write_units
  systemctl enable "$SERVICE" >/dev/null 2>&1
  systemctl restart "$SERVICE"
  wait_ready || die "restored License Server did not become ready"
  say "restore complete"
}

do_uninstall() {
  systemctl disable --now "$SERVICE" "$UPDATER_SERVICE" >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/$SERVICE.service /etc/systemd/system/$UPDATER_SERVICE.service
  systemctl daemon-reload
  rm -rf "$PREFIX"
  if [ "$PURGE" -eq 1 ]; then
    if [ "$UNATTENDED" -eq 0 ]; then
      read -r -p "Delete database $DB, $DATA_DIR and $CONF for good? Type DELETE: " answer
      [ "$answer" = "DELETE" ] || die "kept everything"
    fi
    OLD_PORT="$(conf_port CENDORYX_CENTRAL_LISTEN_ADDR)"
    OLD_PROXY_IP="$(remembered_proxy)"; PROXY_IP=""; PORT=""
    [ -z "$OLD_PROXY_IP" ] || firewall 2>/dev/null || true
    as_pg psql -qc "DROP DATABASE IF EXISTS $DB WITH (FORCE)" || true
    as_pg psql -qc "DROP ROLE IF EXISTS $DB_ROLE" || true
    rm -rf "$DATA_DIR" "$CONF_DIR"
    userdel "$SVC_USER" 2>/dev/null || true
    say "Cendoryx License Server and its data were removed"
  else
    say "Cendoryx License Server removed; database, $DATA_DIR and $CONF were kept"
  fi
}

case "$MODE" in
  install) do_install ;;
  upgrade) do_upgrade ;;
  restore) do_restore ;;
  uninstall) do_uninstall ;;
esac
