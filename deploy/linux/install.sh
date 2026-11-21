#!/usr/bin/env bash
# Cendoryx installer for Linux (pilot plan Task 7). Ubuntu 22.04/24.04 and Debian 12 are
# supported; RHEL-family (dnf) is best effort.
#
#   sudo ./install.sh                       install (asks for the reverse proxy address)
#   sudo ./install.sh --unattended --proxy-ip 10.0.0.2
#   sudo ./install.sh upgrade               back up, replace the binaries, migrate, check
#   sudo ./install.sh restore <backup.tar.gz>
#   sudo ./install.sh uninstall [--purge]   data and database are kept unless --purge
#
# It runs next to the files of the release package: cendoryx, cendoryx-admin, migrations/,
# app-role.sql and migrate.sh. Nothing has to be edited afterwards: the installer writes the
# bootstrap file once (database URL, listeners, data dir, master key) and the rest is set up
# in the dashboard, starting with the setup wizard and the one-time code printed at the end.
set -euo pipefail
export LC_ALL=C

PKG_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PREFIX=/opt/cendoryx
CONF_DIR=/etc/cendoryx
CONF="$CONF_DIR/cendoryx.conf"
DATA_DIR=/var/lib/cendoryx
BACKUP_DIR="$DATA_DIR/backups"
SERVICE=cendoryx
DB=cendoryx
SVC_USER=cendoryx

MODE=install
UNATTENDED=0
PURGE=0
PROXY_IP=""
LISTEN_ADDR="0.0.0.0:8080"
AGENT_PORT=8443
RESTORE_FILE=""

say()  { printf '\033[1m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[33mwarning:\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }

usage() { sed -n '2,16p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }

while [ $# -gt 0 ]; do
  case "$1" in
    install|upgrade|uninstall) MODE="$1" ;;
    restore) MODE=restore; RESTORE_FILE="${2:-}"; shift ;;
    --unattended) UNATTENDED=1 ;;
    --purge) PURGE=1 ;;
    --proxy-ip) PROXY_IP="${2:-}"; shift ;;
    --listen) LISTEN_ADDR="${2:-}"; shift ;;
    --agent-port) AGENT_PORT="${2:-}"; shift ;;
    -h|--help) usage ;;
    *) die "unknown argument: $1 (see --help)" ;;
  esac
  shift
done

[ "$(id -u)" -eq 0 ] || die "run as root (sudo ./install.sh)"
command -v systemctl >/dev/null || die "systemd is required"

pkg_install() {
  if command -v apt-get >/dev/null; then
    DEBIAN_FRONTEND=noninteractive apt-get update -qq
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

ensure_postgres() {
  if ! command -v psql >/dev/null || ! command -v pg_dump >/dev/null; then
    say "installing PostgreSQL"
    if command -v apt-get >/dev/null; then pkg_install postgresql; else
      pkg_install postgresql-server postgresql
      [ -f /var/lib/pgsql/data/PG_VERSION ] || postgresql-setup --initdb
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
  install -d -m 0750 -o "$SVC_USER" -g "$SVC_USER" "$DATA_DIR"
  install -d -m 0700 -o root -g root "$BACKUP_DIR"
}

install_files() {
  for f in cendoryx cendoryx-admin migrate.sh app-role.sql; do
    [ -f "$PKG_DIR/$f" ] || die "the package is incomplete: $f is missing next to install.sh"
  done
  [ -d "$PKG_DIR/migrations" ] || die "the package is incomplete: migrations/ is missing"
  install -m 0755 "$PKG_DIR/cendoryx" "$PREFIX/bin/cendoryx.new"
  install -m 0755 "$PKG_DIR/cendoryx-admin" "$PREFIX/bin/cendoryx-admin.new"
  rm -rf "$PREFIX/share/migrations.new"
  cp -r "$PKG_DIR/migrations" "$PREFIX/share/migrations.new"
  install -m 0644 "$PKG_DIR/app-role.sql" "$PREFIX/share/app-role.sql"
  install -m 0755 "$PKG_DIR/migrate.sh" "$PREFIX/share/migrate.sh"
  chmod -R a+rX "$PREFIX/share"
  # Keep the previous binaries for a rollback; swap the new ones in.
  for b in cendoryx cendoryx-admin; do
    [ -f "$PREFIX/bin/$b" ] && mv -f "$PREFIX/bin/$b" "$PREFIX/bin/$b.old"
    mv -f "$PREFIX/bin/$b.new" "$PREFIX/bin/$b"
  done
  rm -rf "$PREFIX/share/migrations"
  mv "$PREFIX/share/migrations.new" "$PREFIX/share/migrations"
}

app_password() {
  # The runtime role's password lives in the bootstrap file; it is generated once.
  if [ -f "$CONF" ]; then
    sed -n 's|^CENDORYX_DATABASE_URL=postgres://cendoryx_app:\([^@]*\)@.*|\1|p' "$CONF"
  else
    random_pw
  fi
}

migrate() {
  local pw="$1"
  say "applying database migrations"
  as_pg psql -v ON_ERROR_STOP=1 -qtAc "SELECT 1 FROM pg_database WHERE datname = '$DB'" | grep -q 1 ||
    as_pg createdb "$DB"
  (cd / && runuser -u postgres -- env PGDATABASE="$DB" CENDORYX_APP_DB_PASSWORD="$pw" \
    CENDORYX_MIGRATIONS_DIR="$PREFIX/share/migrations" CENDORYX_APP_ROLE_SQL="$PREFIX/share/app-role.sql" \
    bash "$PREFIX/share/migrate.sh") | grep -v '^skip ' || true
  psql_db -tAc "SELECT count(*) FROM cendoryx_deploy.applied_migration" >/dev/null || die "migrations failed"
}

write_bootstrap() {
  local pw="$1"
  if [ -f "$CONF" ]; then
    say "keeping the existing bootstrap file $CONF"
    return
  fi
  say "writing the bootstrap file $CONF (database URL, listeners, data dir, master key)"
  umask 027
  cat >"$CONF" <<EOF
# Written once by the Cendoryx installer on $(date -u +%Y-%m-%dT%H:%M:%SZ). Do not edit:
# everything else is configured in the dashboard. Keep a copy with the backups; without
# the master key, stored secrets and the device certificates cannot be read.
CENDORYX_AUTH_ENABLED=1
CENDORYX_DATABASE_URL=postgres://cendoryx_app:${pw}@127.0.0.1:5432/${DB}?sslmode=disable
CENDORYX_LISTEN_ADDR=${LISTEN_ADDR}
CENDORYX_AGENT_LISTEN_ADDR=0.0.0.0:${AGENT_PORT}
CENDORYX_DATA_DIR=${DATA_DIR}
CENDORYX_MASTER_KEY=$(random_b64 32)
EOF
  chown root:"$SVC_USER" "$CONF"
  chmod 0640 "$CONF"
}

write_units() {
  cat >/etc/systemd/system/$SERVICE.service <<EOF
[Unit]
Description=Cendoryx MDM server
After=network-online.target postgresql.service
Wants=network-online.target
Requires=postgresql.service

[Service]
User=$SVC_USER
Group=$SVC_USER
ExecStart=$PREFIX/bin/cendoryx -config $CONF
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
  # Custody retention is deliberately not something the runtime role can do (ADR 0025):
  # a daily privileged job runs it, reading the window from the dashboard setting.
  cat >/etc/systemd/system/cendoryx-retention.service <<EOF
[Unit]
Description=Cendoryx custody retention sweep
After=postgresql.service

[Service]
Type=oneshot
User=postgres
Environment=CENDORYX_DATABASE_URL=postgres:///$DB?host=/var/run/postgresql
ExecStart=$PREFIX/bin/cendoryx-admin retention custody
EOF
  cat >/etc/systemd/system/cendoryx-retention.timer <<EOF
[Unit]
Description=Daily Cendoryx custody retention sweep

[Timer]
OnCalendar=*-*-* 03:15:00
RandomizedDelaySec=15m
Persistent=true

[Install]
WantedBy=timers.target
EOF
  systemctl daemon-reload
  systemctl enable --now cendoryx-retention.timer >/dev/null 2>&1 || true
}

firewall() {
  if [ -z "$PROXY_IP" ] && [ "$UNATTENDED" -eq 0 ] && [ -t 0 ]; then
    read -r -p "IP address of the reverse proxy (Zoraxy/NPM) that may reach port $AGENT_PORT [skip]: " PROXY_IP || true
  fi
  if [ -z "$PROXY_IP" ]; then
    warn "no proxy address given: allow port $AGENT_PORT only from the reverse proxy in your firewall"
    return
  fi
  if command -v ufw >/dev/null && ufw status 2>/dev/null | grep -q "Status: active"; then
    ufw allow from "$PROXY_IP" to any port "$AGENT_PORT" proto tcp >/dev/null
    ufw allow from "$PROXY_IP" to any port "${LISTEN_ADDR##*:}" proto tcp >/dev/null
    say "ufw: ports $AGENT_PORT and ${LISTEN_ADDR##*:} allowed from $PROXY_IP only"
  elif command -v firewall-cmd >/dev/null && firewall-cmd --state >/dev/null 2>&1; then
    for p in "$AGENT_PORT" "${LISTEN_ADDR##*:}"; do
      firewall-cmd -q --permanent --add-rich-rule="rule family=ipv4 source address=$PROXY_IP port port=$p protocol=tcp accept"
    done
    firewall-cmd -q --reload
    say "firewalld: ports $AGENT_PORT and ${LISTEN_ADDR##*:} allowed from $PROXY_IP only"
  else
    warn "no active ufw/firewalld: allow ports $AGENT_PORT and ${LISTEN_ADDR##*:} only from $PROXY_IP in your firewall"
  fi
}

wait_ready() {
  local port="${LISTEN_ADDR##*:}"
  if [ -f "$CONF" ]; then port="$(sed -n 's/^CENDORYX_LISTEN_ADDR=.*:\([0-9]*\)$/\1/p' "$CONF")"; fi
  for _ in $(seq 1 60); do
    if curl -fsS "http://127.0.0.1:${port}/readyz" >/dev/null 2>&1; then return 0; fi
    sleep 1
  done
  return 1
}

# backup writes one archive: the database dump, the data dir (CAs, agent APK, catalog) and
# the bootstrap file. It is what restore takes.
backup() {
  local label="$1" ts out tmp
  ts="$(date -u +%Y%m%dT%H%M%SZ)"
  out="$BACKUP_DIR/cendoryx-$label-$ts.tar.gz"
  tmp="$(mktemp -d)"
  chmod 0755 "$tmp"
  as_pg pg_dump -Fc -d "$DB" >"$tmp/db.dump"
  cp -a "$CONF" "$tmp/cendoryx.conf"
  tar -C "$DATA_DIR" --exclude=./backups -czf "$tmp/data.tar.gz" .
  tar -C "$tmp" -czf "$out" db.dump cendoryx.conf data.tar.gz
  chmod 0600 "$out"
  rm -rf "$tmp"
  echo "$out"
}

print_setup_code() {
  local code_file="$DATA_DIR/setup-code.txt"
  for _ in $(seq 1 20); do [ -f "$code_file" ] && break; sleep 1; done
  if [ -f "$code_file" ]; then
    echo
    say "open the dashboard and run the setup wizard with this one-time code:"
    printf '\n      \033[1m%s\033[0m\n\n' "$(cat "$code_file")"
  fi
}

do_install() {
  ensure_postgres
  command -v curl >/dev/null || pkg_install curl
  ensure_user_and_dirs
  local pw
  pw="$(app_password)"
  install_files
  migrate "$pw"
  write_bootstrap "$pw"
  write_units
  firewall
  systemctl enable "$SERVICE" >/dev/null 2>&1
  systemctl restart "$SERVICE"
  wait_ready || { journalctl -u "$SERVICE" -n 40 --no-pager >&2 || true; die "the server did not become ready"; }
  say "Cendoryx is running: http://$(hostname -I 2>/dev/null | awk '{print $1}'):${LISTEN_ADDR##*:}/ (devices: port $AGENT_PORT)"
  print_setup_code
}

do_upgrade() {
  [ -f "$CONF" ] || die "no installation found ($CONF missing); run install first"
  ensure_postgres
  say "backing up before the upgrade"
  local bk
  bk="$(backup pre-upgrade)"
  say "backup: $bk"
  systemctl stop "$SERVICE"
  install_files
  migrate "$(app_password)"
  write_units
  systemctl start "$SERVICE"
  if wait_ready; then
    say "upgrade complete"
    return
  fi
  warn "the new version did not become ready: rolling the binaries back"
  for b in cendoryx cendoryx-admin; do
    [ -f "$PREFIX/bin/$b.old" ] && mv -f "$PREFIX/bin/$b.old" "$PREFIX/bin/$b"
  done
  systemctl restart "$SERVICE"
  wait_ready && warn "rolled back to the previous binaries; the database was migrated forward (expand-only), restore $bk if needed" ||
    die "rollback failed too: restore with: $0 restore $bk"
  exit 1
}

do_restore() {
  [ -f "$RESTORE_FILE" ] || die "usage: $0 restore <backup.tar.gz>"
  ensure_postgres
  ensure_user_and_dirs
  local tmp
  tmp="$(mktemp -d)"
  chmod 0755 "$tmp"
  tar -C "$tmp" -xzf "$RESTORE_FILE"
  for f in db.dump cendoryx.conf data.tar.gz; do [ -f "$tmp/$f" ] || die "not a Cendoryx backup: $f missing"; done
  [ -x "$PREFIX/bin/cendoryx" ] || install_files
  systemctl stop "$SERVICE" 2>/dev/null || true
  say "restoring the database"
  # On a fresh machine the runtime role does not exist yet; the dump's grants need it.
  local pw
  pw="$(sed -n 's|^CENDORYX_DATABASE_URL=postgres://cendoryx_app:\([^@]*\)@.*|\1|p' "$tmp/cendoryx.conf")"
  as_pg psql -v ON_ERROR_STOP=1 -q -v pw="$pw" <<'SQL'
SELECT format('CREATE ROLE cendoryx_app LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT', :'pw')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_app')
\gexec
SQL
  as_pg psql -v ON_ERROR_STOP=1 -qc "DROP DATABASE IF EXISTS $DB WITH (FORCE)"
  as_pg createdb "$DB"
  chmod 0644 "$tmp/db.dump"
  as_pg pg_restore --no-owner --role=postgres -d "$DB" "$tmp/db.dump" || warn "pg_restore reported problems (see above)"
  say "restoring the data dir and the bootstrap file"
  find "$DATA_DIR" -mindepth 1 -maxdepth 1 ! -name backups -exec rm -rf {} +
  tar -C "$DATA_DIR" -xzf "$tmp/data.tar.gz"
  chown -R "$SVC_USER:$SVC_USER" "$DATA_DIR"
  chown root:root "$BACKUP_DIR"
  install -m 0640 -o root -g "$SVC_USER" "$tmp/cendoryx.conf" "$CONF"
  rm -rf "$tmp"
  # The runtime role (cluster-wide) gets the password the restored bootstrap file names.
  migrate "$(app_password)"
  write_units
  systemctl enable "$SERVICE" >/dev/null 2>&1
  systemctl restart "$SERVICE"
  wait_ready || die "the restored server did not become ready"
  say "restore complete"
}

do_uninstall() {
  systemctl disable --now "$SERVICE" cendoryx-retention.timer >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/$SERVICE.service /etc/systemd/system/cendoryx-retention.service /etc/systemd/system/cendoryx-retention.timer
  systemctl daemon-reload
  rm -rf "$PREFIX"
  if [ "$PURGE" -eq 1 ]; then
    if [ "$UNATTENDED" -eq 0 ]; then
      read -r -p "Delete the database, $DATA_DIR (CAs, backups) and $CONF for good? Type DELETE: " answer
      [ "$answer" = "DELETE" ] || die "kept everything"
    fi
    as_pg psql -qc "DROP DATABASE IF EXISTS $DB WITH (FORCE)" || true
    as_pg psql -qc "DROP ROLE IF EXISTS cendoryx_app" || true
    rm -rf "$DATA_DIR" "$CONF_DIR"
    userdel "$SVC_USER" 2>/dev/null || true
    say "Cendoryx and its data were removed"
  else
    say "Cendoryx was removed; the database, $DATA_DIR and $CONF were kept (reinstalling picks them up)"
  fi
}

case "$MODE" in
  install) do_install ;;
  upgrade) do_upgrade ;;
  restore) do_restore ;;
  uninstall) do_uninstall ;;
esac
