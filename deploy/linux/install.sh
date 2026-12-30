#!/usr/bin/env bash
# Cendoryx installer for Linux (pilot plan Task 7). Ubuntu 22.04/24.04 and Debian 12 are
# supported; RHEL-family (dnf) is best effort.
#
#   sudo ./install.sh                       install (asks for the ports and the proxy address)
#   sudo ./install.sh --unattended --proxy-ip 10.0.0.2 [--dashboard-port 8080] [--agent-port 8443]
#   sudo ./install.sh --dashboard-https     the dashboard is reached over https (sets the Secure
#                                           cookie flag; only use when a TLS front end terminates)
#   sudo ./install.sh upgrade               back up, replace the binaries, migrate, check
#   sudo ./install.sh restore <backup.tar.gz>
#   sudo ./install.sh uninstall [--purge]   data and database are kept unless --purge
#   sudo ./install.sh --maps /media/peta/package   (or MAPS_SRC=...) install the signed
#                                           basemap package found or given, once
#
# It runs next to the files of the release package: cendoryx, cendoryx-admin, migrations/,
# app-role.sql and migrate.sh. Nothing has to be edited afterwards: the installer writes the
# bootstrap file once (database URL, listeners, data dir, master key) and the rest is set up
# in the dashboard, starting with the setup wizard and the one-time code printed at the end.
set -euo pipefail
export LC_ALL=C

PKG_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# The map package helpers live next to install.sh in the release tarball (map-package.sh).
if [ -f "$PKG_DIR/map-package.sh" ]; then . "$PKG_DIR/map-package.sh"; fi
PREFIX=/opt/cendoryx
CONF_DIR=/etc/cendoryx
CONF="$CONF_DIR/cendoryx.conf"
# What the installer remembers for the next run (the proxy address); the ports live in $CONF.
INSTALLER_CONF="$CONF_DIR/installer.conf"
DATA_DIR=/var/lib/cendoryx
# The basemap package lives at /var/lib/cendoryx/maps, the location the plan and README
# name. It sits inside $DATA_DIR so --purge removes it with the data, and the backup
# tarball excludes it explicitly so data.tar.gz never carries tiles.
MAP_DIR="${MAP_DIR:-$DATA_DIR/maps}"
# The map signing key the installer trusts. The build writes it from keys/map-signing.pub
# (public); it never comes from the package folder, or a signature would prove nothing.
# Empty in a build without that file: nothing is written and the server falls back.
MAP_PUBLIC_KEY="${MAP_PUBLIC_KEY:-m1:Tlh1X4apm+hy9sdkJMGy/hcYNf0DSaWGqCYcb3oFquA=}"
BACKUP_DIR="$DATA_DIR/backups"
SERVICE=cendoryx
UPDATER_SERVICE=cendoryx-updater
UPDATER_CONF="$CONF_DIR/updater.conf"
UPDATER_PORT=18910
DB=cendoryx
SVC_USER=cendoryx

MODE=install
UNATTENDED=0
PURGE=0
PROXY_IP=""
# Empty: no explicit HTTPS front end was declared. Setting --dashboard-https writes
# CENDORYX_COOKIE_SECURE=1, which is only correct when the dashboard is reached over https.
DASHBOARD_HTTPS=""
# Empty: the port this installation already uses ($CONF), else the default.
DASHBOARD_PORT=""
AGENT_PORT=""
RESTORE_FILE=""
PASSPHRASE=""
# Folder with a signed basemap package: --maps, or MAPS_SRC, or found beside the installer.
MAPS_SRC="${MAPS_SRC:-}"

say()  { printf '\033[1m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[33mwarning:\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }

usage() { sed -n '2,18p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }

while [ $# -gt 0 ]; do
  case "$1" in
    install|upgrade|uninstall) MODE="$1" ;;
    restore) MODE=restore; RESTORE_FILE="${2:-}"; shift ;;
    --unattended) UNATTENDED=1 ;;
    --purge) PURGE=1 ;;
    --proxy-ip) PROXY_IP="${2:-}"; shift ;;
    --dashboard-https) DASHBOARD_HTTPS=1 ;;   # a flag without a value: no shift
    --dashboard-port) DASHBOARD_PORT="${2:-}"; shift ;;
    --listen) DASHBOARD_PORT="${2:-}"; DASHBOARD_PORT="${DASHBOARD_PORT##*:}"; shift ;;   # older spelling: host:port
    --agent-port) AGENT_PORT="${2:-}"; shift ;;
    --passphrase) PASSPHRASE="${2:-}"; shift ;;
    --maps) MAPS_SRC="${2:-}"; shift ;;
    -h|--help) usage ;;
    *) die "unknown argument: $1 (see --help)" ;;
  esac
  shift
done

[ "$(id -u)" -eq 0 ] || die "run as root (sudo ./install.sh)"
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
# Questions are asked on a terminal only. CENDORYX_INSTALL_INTERACTIVE=1 asks them on piped
# input too (deploy/linux/test/run.ps1 answers them that way).
interactive() { [ "$UNATTENDED" -eq 0 ] && { [ -t 0 ] || [ "${CENDORYX_INSTALL_INTERACTIVE:-}" = 1 ]; }; }

# --- network settings ------------------------------------------------------------------------
# The ports are chosen at install time (asked interactively, or --dashboard-port/--agent-port)
# and everything follows them: the bootstrap file, the firewall rules, the printed address.
# Each one comes from the command line, else what this installation already uses, else the
# default. The proxy address is remembered in $INSTALLER_CONF for the next run.

conf_port() { [ -f "$CONF" ] && sed -n "s/^$1=.*:\([0-9][0-9]*\)[[:space:]]*\$/\1/p" "$CONF" | tail -1; return 0; }
remembered_proxy() { [ -f "$INSTALLER_CONF" ] && sed -n 's/^PROXY_IP=//p' "$INSTALLER_CONF" | tail -1; return 0; }

# listening PORT: true when something listens on the TCP port (IPv4 or IPv6). Reads /proc so
# it needs no ss/netstat.
listening() {
  local hex
  hex="$(printf ':%04X' "$1")"
  awk -v h="$hex" '$4 == "0A" && substr($2, length($2) - 4) == h { f = 1 } END { exit !f }' /proc/net/tcp /proc/net/tcp6 2>/dev/null
}

# port_problem PORT: prints nothing when the server can listen on PORT, otherwise why not.
port_problem() {
  local p="$1" start
  case "$p" in ''|*[!0-9]*) echo "must be a number from 1 to 65535"; return ;; esac
  if [ "$p" -lt 1 ] || [ "$p" -gt 65535 ]; then echo "must be a number from 1 to 65535"; return; fi
  start="$(cat /proc/sys/net/ipv4/ip_unprivileged_port_start 2>/dev/null || echo 1024)"
  if [ "$p" -lt "$start" ]; then echo "is below $start: the service runs without root rights and cannot listen there"; return; fi
  if [ "$p" -eq 5432 ]; then echo "is the PostgreSQL port"; return; fi
  # A running Cendoryx holds its own ports; it is restarted on them, so they are fine.
  if { [ "$p" = "$OLD_DASHBOARD_PORT" ] || [ "$p" = "$OLD_AGENT_PORT" ]; } && systemctl is-active -q "$SERVICE" 2>/dev/null; then return; fi
  if listening "$p"; then echo "is already used by another program"; fi
}

# free_port START AVOID...: the first port from START up without a problem and not in AVOID.
free_port() {
  local p="$1" a skip; shift
  for _ in $(seq 1 200); do
    skip=0
    for a in "$@"; do [ "$p" = "$a" ] && skip=1; done
    if [ "$skip" -eq 0 ] && [ -z "$(port_problem "$p")" ]; then echo "$p"; return; fi
    p=$((p + 1))
  done
}

valid_ipv4() {
  local ip="$1" o
  [[ "$ip" =~ ^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$ ]] || return 1
  IFS=. read -r -a o <<<"$ip"
  for x in "${o[@]}"; do [ "$x" -le 255 ] || return 1; done
}

# port_errors: prints one line per problem with the chosen settings (nothing when they work).
port_errors() {
  local why
  why="$(port_problem "$DASHBOARD_PORT")"
  [ -n "$why" ] && echo "dashboard port $DASHBOARD_PORT $why$(suggest "$DASHBOARD_PORT" "$AGENT_PORT")"
  why="$(port_problem "$AGENT_PORT")"
  [ -n "$why" ] && echo "device port $AGENT_PORT $why$(suggest "$AGENT_PORT" "$DASHBOARD_PORT")"
  [ "$DASHBOARD_PORT" = "$AGENT_PORT" ] && echo "the dashboard and the devices need different ports (both $AGENT_PORT)"
  if [ -n "$PROXY_IP" ] && ! valid_ipv4 "$PROXY_IP"; then echo "proxy address $PROXY_IP is not an IPv4 address such as 10.0.0.2"; fi
  return 0
}
suggest() {
  case "$1" in ''|*[!0-9]*) return ;; esac
  local f
  f="$(free_port $(( $1 < 1024 ? 8080 : $1 + 1000 )) "$2")"
  [ -n "$f" ] && echo " (free: $f)"
}

# choose_network decides the ports and the proxy address. Interactive: asks, with the current
# or a usable default, until the answers work. Unattended: refuses settings that do not work.
# The Cendoryx service is stopped before this, so its own ports count as free.
choose_network() {
  local d a errs
  d="$(conf_port CENDORYX_LISTEN_ADDR)"; a="$(conf_port CENDORYX_AGENT_LISTEN_ADDR)"
  OLD_DASHBOARD_PORT="$d"; OLD_AGENT_PORT="$a"; OLD_PROXY_IP="$(remembered_proxy)"
  [ -n "$DASHBOARD_PORT" ] || DASHBOARD_PORT="${d:-8080}"
  [ -n "$AGENT_PORT" ] || AGENT_PORT="${a:-8443}"
  [ -n "$PROXY_IP" ] || PROXY_IP="$OLD_PROXY_IP"
  if interactive; then
    # A default nobody can use is replaced by a free port before asking.
    [ -z "$(port_problem "$DASHBOARD_PORT")" ] || DASHBOARD_PORT="$(free_port 9080 "$AGENT_PORT")"
    [ -z "$(port_problem "$AGENT_PORT")" ] || AGENT_PORT="$(free_port 9443 "$DASHBOARD_PORT")"
    while :; do
      echo
      say "network settings (any free ports work; the reverse proxy must forward to them)"
      read -r -p "  dashboard port (the proxy forwards HTTPS here) [$DASHBOARD_PORT]: " ans || true
      [ -z "${ans:-}" ] || DASHBOARD_PORT="$ans"
      read -r -p "  device port (the proxy passes device TLS here) [$AGENT_PORT]: " ans || true
      [ -z "${ans:-}" ] || AGENT_PORT="$ans"
      read -r -p "  IP address of the reverse proxy, the only host allowed to reach both ports (- for none) [${PROXY_IP:-none}]: " ans || true
      if [ "${ans:-}" = "-" ]; then PROXY_IP=""; elif [ -n "${ans:-}" ]; then PROXY_IP="$ans"; fi
      errs="$(port_errors)"
      [ -z "$errs" ] && break
      printf '%s\n' "$errs" | while read -r l; do warn "$l"; done
    done
  else
    errs="$(port_errors)"
    [ -z "$errs" ] || die "cannot use these settings: $(printf '%s; ' "$errs")run again with other --dashboard-port/--agent-port values"
  fi
  say "ports: dashboard $DASHBOARD_PORT, devices $AGENT_PORT; proxy ${PROXY_IP:-none (local firewall not restricted)}"
}

remember_network() {
  umask 077
  printf '# Written by the Cendoryx installer; read again by the next install or upgrade.\nPROXY_IP=%s\n' "$PROXY_IP" >"$INSTALLER_CONF"
  chmod 0600 "$INSTALLER_CONF"
}

# sync_bootstrap makes an existing bootstrap file use the chosen ports; secrets stay. The
# map directory line is owned by ensure_map_dir, which every install and upgrade calls.
sync_bootstrap() {
  sed -i -e "s|^CENDORYX_LISTEN_ADDR=.*|CENDORYX_LISTEN_ADDR=0.0.0.0:${DASHBOARD_PORT}|" \
    -e "s|^CENDORYX_AGENT_LISTEN_ADDR=.*|CENDORYX_AGENT_LISTEN_ADDR=0.0.0.0:${AGENT_PORT}|" "$CONF"
  [ "$OLD_DASHBOARD_PORT" = "$DASHBOARD_PORT" ] || say "bootstrap file: dashboard port is now $DASHBOARD_PORT"
  [ "$OLD_AGENT_PORT" = "$AGENT_PORT" ] || say "bootstrap file: device port is now $AGENT_PORT"
  # Add the Secure flag when the operator now declares https. An existing value belongs to
  # the operator and is never rewritten by an upgrade.
  if [ -n "$DASHBOARD_HTTPS" ] && ! grep -q '^CENDORYX_COOKIE_SECURE=' "$CONF"; then
    printf 'CENDORYX_COOKIE_SECURE=1\n' >>"$CONF"
    say "bootstrap file: session cookies will be Secure (dashboard is https)"
  fi
  if [ -z "$(conf_value CENDORYX_BACKUP_DATABASE_URL)" ]; then
    load_backup_password
    backup_url_line >>"$CONF"
    say "bootstrap file: in-app backup uses a read-only backup role"
  else
    complete_backup_url
  fi
  ensure_updater_config
}

ensure_updater_config() {
  [ -x "$PREFIX/bin/cendoryx-updater" ] || return 0
  local tok="" upw=""
  if [ -f "$CONF" ]; then
    tok="$(sed -n 's|^CENDORYX_UPDATER_TOKEN=||p' "$CONF" | tail -1 || true)"
  fi
  if [ -z "$tok" ]; then
    tok="$(random_pw)"
    printf 'CENDORYX_UPDATER_URL=http://127.0.0.1:%s\nCENDORYX_UPDATER_TOKEN=%s\n' "$UPDATER_PORT" "$tok" >>"$CONF"
  fi
  if [ -f "$UPDATER_CONF" ]; then
    upw="$(sed -n 's|^CENDORYX_UPDATER_DATABASE_URL=postgres://cendoryx_updater:\([^@]*\)@.*|\1|p' "$UPDATER_CONF" | tail -1 || true)"
  fi
  [ -n "$upw" ] || upw="$(random_pw)"
  CDX_PW="$upw" as_pg psql -v ON_ERROR_STOP=1 -q <<'SQL'
\set pw `printenv CDX_PW`
SELECT format('CREATE ROLE cendoryx_updater SUPERUSER LOGIN PASSWORD %L', :'pw')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_updater')
\gexec
ALTER ROLE cendoryx_updater WITH SUPERUSER PASSWORD :'pw';
SQL
  (
    umask 077
    cat >"$UPDATER_CONF" <<EOF
CENDORYX_UPDATER_PRODUCT=cendoryx
CENDORYX_UPDATER_LISTEN_ADDR=127.0.0.1:${UPDATER_PORT}
CENDORYX_UPDATER_TOKEN=${tok}
CENDORYX_UPDATER_MODE=native
CENDORYX_UPDATER_DATA_DIR=${DATA_DIR}
CENDORYX_UPDATER_BIN_DIR=${PREFIX}/bin
CENDORYX_UPDATER_MIGRATIONS_DIR=${PREFIX}/share/migrations
CENDORYX_UPDATER_APP_ROLE_SQL=${PREFIX}/share/app-role.sql
CENDORYX_UPDATER_DATABASE_URL=postgres://cendoryx_updater:${upw}@127.0.0.1:5432/${DB}?sslmode=disable
CENDORYX_UPDATER_TARGET_SERVICE=${SERVICE}
CENDORYX_UPDATER_READY_URL=http://127.0.0.1:${DASHBOARD_PORT}/readyz
CENDORYX_UPDATER_VERSION_URL=http://127.0.0.1:${DASHBOARD_PORT}/v1/version
CENDORYX_UPDATER_APK_DIR=${DATA_DIR}/apk
EOF
  )
  chmod 0600 "$UPDATER_CONF"
}
OLD_DASHBOARD_PORT=""; OLD_AGENT_PORT=""; OLD_PROXY_IP=""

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
    (cd "$deb_dir" && sha256sum -c SHA256SUMS >/dev/null) || die "checksum mismatch in $deb_dir (corrupted offline package)"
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
        if dpkg --compare-versions "$cur" ge "$ver"; then
          continue
        fi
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
      if [ -d "$PKG_DIR/debs" ]; then
        warn "no offline PostgreSQL bundle matches this OS (${distro:-unknown}; bundled: $(bundled_distros)); trying the online repository"
      fi
      say "installing PostgreSQL"
      if command -v apt-get >/dev/null; then
        if ! pkg_install postgresql; then
          if [ -d "$PKG_DIR/debs" ]; then
            die "PostgreSQL install failed: OS ${distro:-unknown} is not in this offline bundle (bundled: $(bundled_distros)) and the online repository is unreachable"
          else
            die "PostgreSQL install failed: the online repository is unreachable (use the -offline package if this host has no internet access)"
          fi
        fi
      else
        if ! pkg_install postgresql-server postgresql; then
          if [ -d "$PKG_DIR/debs" ]; then
            die "PostgreSQL install failed: OS ${distro:-unknown} is not in this offline bundle (bundled: $(bundled_distros)) and the online repository is unreachable"
          else
            die "PostgreSQL install failed: the online repository is unreachable (use the -offline package if this host has no internet access)"
          fi
        fi
        [ -f /var/lib/pgsql/data/PG_VERSION ] || postgresql-setup --initdb
      fi
    fi
  fi
  systemctl enable --now postgresql >/dev/null 2>&1 || true
  for _ in $(seq 1 30); do as_pg psql -qtAc 'SELECT 1' >/dev/null 2>&1 && return; sleep 1; done
  die "PostgreSQL does not answer"
}

# ensure_map_dir creates the persistent basemap directory and keeps the bootstrap file
# pointing at it. Called on install and on every upgrade.
ensure_map_dir() {
  install -d -m 0750 -o "$SVC_USER" -g "$SVC_USER" "$MAP_DIR"
  [ -f "$CONF" ] || return 0
  if ! grep -q '^CENDORYX_MAP_DIR=' "$CONF"; then
    printf 'CENDORYX_MAP_DIR=%s\n' "$MAP_DIR" >>"$CONF"
    say "bootstrap file: maps dir added ($MAP_DIR)"
  fi
}

# install_map_package installs the basemap package given (--maps / MAPS_SRC) or found beside
# the installer, once: it is skipped when MAP_DIR already holds a valid package of the same
# or a newer version. A missing, incomplete or unreadable package is a warning, never a
# failed installation (the dashboard works without maps). The copy goes to a staging folder
# next to MAP_DIR, is re-verified there, and is swapped in with an atomic rename; the
# service is restarted only when the package really changed.
install_map_package() {
  if ! command -v map_package_decision >/dev/null 2>&1; then
    [ -z "$MAPS_SRC" ] || warn "map-package.sh is missing next to install.sh; the map package was not installed"
    return 0
  fi
  local src decision reason was_running=0
  src="$(find_map_package || true)"
  if [ -z "$src" ]; then
    say "no map package given (--maps) or found; the dashboard runs without maps (install one later with install-maps.sh)"
    return 0
  fi
  say "map package: $src"
  MAP_DIR="$MAP_DIR" decision="$(map_package_decision "$src")"
  reason="$MAP_DECISION_REASON"
  case "$decision" in
    none|skip) say "map package: $reason"; return 0 ;;
    invalid)
      warn "$reason; no maps were installed (run install-maps.sh with a good package later)"
      return 0 ;;
  esac
  say "installing the map package ($reason)"
  local stage old
  stage="$(mktemp -d "$(dirname "$MAP_DIR")/.maps-stage.XXXXXX")"
  old="$(mktemp -d "$(dirname "$MAP_DIR")/.maps-old.XXXXXX")"
  if ! cp -a "$src/." "$stage/" || ! map_hashes_ok "$stage"; then
    rm -rf "$stage" "$old"
    warn "copying the map package failed or the copy does not match its manifest; MAP_DIR is untouched"
    return 0
  fi
  chown -R "$SVC_USER:$SVC_USER" "$stage"
  chmod -R u=rwX,go=rX "$stage"
  systemctl is-active -q "$SERVICE" 2>/dev/null && was_running=1
  [ "$was_running" -eq 0 ] || systemctl stop "$SERVICE"
  if [ -e "$MAP_DIR" ]; then mv "$MAP_DIR" "$old/maps"; fi
  if ! mv "$stage" "$MAP_DIR"; then
    [ ! -e "$old/maps" ] || mv "$old/maps" "$MAP_DIR"
    rm -rf "$stage" "$old"
    warn "swapping the map package in failed; the previous package is back"
    [ "$was_running" -eq 0 ] || systemctl start "$SERVICE"
    return 0
  fi
  rm -rf "$old"
  [ "$was_running" -eq 0 ] || systemctl start "$SERVICE"
  ensure_map_key
  say "map package installed in $MAP_DIR (version $(map_package_version "$MAP_DIR"))"
}

ensure_user_and_dirs() {
  id "$SVC_USER" >/dev/null 2>&1 || useradd --system --home-dir "$DATA_DIR" --shell /usr/sbin/nologin "$SVC_USER"
  install -d -m 0755 "$PREFIX" "$PREFIX/bin" "$PREFIX/share"
  install -d -m 0750 -o root -g "$SVC_USER" "$CONF_DIR"
  install -d -m 0750 -o "$SVC_USER" -g "$SVC_USER" "$DATA_DIR"
  install -d -m 0750 -o "$SVC_USER" -g "$SVC_USER" "$BACKUP_DIR"
}

install_files() {
  for f in cendoryx cendoryx-admin migrate.sh app-role.sql; do
    [ -f "$PKG_DIR/$f" ] || die "the package is incomplete: $f is missing next to install.sh"
  done
  [ -d "$PKG_DIR/migrations" ] || die "the package is incomplete: migrations/ missing"
  install -m 0755 "$PKG_DIR/cendoryx" "$PREFIX/bin/cendoryx.new"
  install -m 0755 "$PKG_DIR/cendoryx-admin" "$PREFIX/bin/cendoryx-admin.new"
  if [ -f "$PKG_DIR/cendoryx-updater" ]; then
    install -m 0755 "$PKG_DIR/cendoryx-updater" "$PREFIX/bin/cendoryx-updater.new"
  fi
  rm -rf "$PREFIX/share/migrations.new"
  cp -r "$PKG_DIR/migrations" "$PREFIX/share/migrations.new"
  install -m 0644 "$PKG_DIR/app-role.sql" "$PREFIX/share/app-role.sql"
  install -m 0755 "$PKG_DIR/migrate.sh" "$PREFIX/share/migrate.sh"
  chmod -R a+rX "$PREFIX/share"
  # Keep the previous binaries for a rollback; swap the new ones in.
  for b in cendoryx cendoryx-admin cendoryx-updater; do
    [ -f "$PREFIX/bin/$b.new" ] || continue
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

# The in-app backup signs in with the URL in the bootstrap file, so migrate.sh has to give
# the cendoryx_backup role exactly that password; a new one is made when there is no line yet.
BACKUP_PW=""
load_backup_password() {
  [ -z "$BACKUP_PW" ] || return 0
  if [ -f "$CONF" ]; then
    # The server prefers CENDORYX_BACKUP_DB_PASSWORD over whatever the URL says.
    BACKUP_PW="$(conf_value CENDORYX_BACKUP_DB_PASSWORD)"
    if [ -z "$BACKUP_PW" ] && [[ "$(conf_value CENDORYX_BACKUP_DATABASE_URL)" =~ ^postgres(ql)?://cendoryx_backup:([^@]+)@ ]]; then
      BACKUP_PW="${BASH_REMATCH[2]}"
      [[ "$BACKUP_PW" != *%* ]] || BACKUP_PW="$(printf '%b' "${BACKUP_PW//%/\\x}")"   # URL-encoded
    fi
  fi
  [ -n "$BACKUP_PW" ] || BACKUP_PW="$(random_pw)"
}

# conf_value KEY: the value as the server reads it (trimmed, one pair of quotes removed).
conf_value() {
  local v
  v="$(sed -n "s/^[[:space:]]*$1[[:space:]]*=[[:space:]]*//p" "$CONF" | tail -1)"
  v="${v%"${v##*[![:space:]]}"}"
  case "$v" in \"*\"|\'*\') v="${v:1:${#v}-2}" ;; esac
  printf '%s' "$v"
}

# A backup URL without a password (trust or .pgpass) gets the one the role was just given,
# else the file and the database differ. Rewritten with builtins: no password in any argv.
complete_backup_url() {
  [ -z "$(conf_value CENDORYX_BACKUP_DB_PASSWORD)" ] || return 0
  load_backup_password
  [[ "$(conf_value CENDORYX_BACKUP_DATABASE_URL)" =~ ^(postgres(ql)?://cendoryx_backup):?@(.*)$ ]] || return 0
  local line="CENDORYX_BACKUP_DATABASE_URL=${BASH_REMATCH[1]}:${BACKUP_PW}@${BASH_REMATCH[3]}" l out=""
  while IFS= read -r l || [ -n "$l" ]; do
    [[ ! "$l" =~ ^[[:space:]]*CENDORYX_BACKUP_DATABASE_URL[[:space:]]*= ]] || l="$line"
    out+="$l"$'\n'
  done <"$CONF"
  cp -p "$CONF" "$CONF.new"   # keeps owner and mode; the master key is in this file
  printf '%s' "$out" >"$CONF.new"
  mv -f "$CONF.new" "$CONF"
  say "bootstrap file: the backup URL now carries the backup role's password"
}

backup_url_line() {
  printf 'CENDORYX_BACKUP_DATABASE_URL=postgres://cendoryx_backup:%s@127.0.0.1:5432/%s?sslmode=disable\n' "$BACKUP_PW" "$DB"
}

# Returns non-zero when anything fails. Callers test it, which switches errexit off in here,
# so every step is checked by hand. The passwords travel in the environment only.
MIGRATE_FAILED="database migration failed (see the error above): fix the cause, then run the installer again"
migrate() {
  local pw="$1"
  load_backup_password
  say "applying database migrations"
  as_pg psql -v ON_ERROR_STOP=1 -qtAc "SELECT 1 FROM pg_database WHERE datname = '$DB'" | grep -q 1 ||
    as_pg createdb "$DB" || return 1
  (cd / &&
    export PGDATABASE="$DB" CENDORYX_APP_DB_PASSWORD="$pw" CENDORYX_BACKUP_DB_PASSWORD="$BACKUP_PW" \
      CENDORYX_MIGRATIONS_DIR="$PREFIX/share/migrations" CENDORYX_APP_ROLE_SQL="$PREFIX/share/app-role.sql" &&
    runuser -u postgres -- bash "$PREFIX/share/migrate.sh") | { grep -v '^skip ' || true; }
}

write_bootstrap() {
  local pw="$1"
  if [ -f "$CONF" ]; then
    say "keeping the existing bootstrap file $CONF"
    sync_bootstrap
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
CENDORYX_LISTEN_ADDR=0.0.0.0:${DASHBOARD_PORT}
CENDORYX_AGENT_LISTEN_ADDR=0.0.0.0:${AGENT_PORT}
CENDORYX_DATA_DIR=${DATA_DIR}
CENDORYX_MAP_DIR=${MAP_DIR}
CENDORYX_MASTER_KEY=$(random_b64 32)
EOF
  load_backup_password
  backup_url_line >>"$CONF"
  # The Secure cookie flag is written only when the operator declared an https dashboard;
  # on plain-HTTP native installs it would make sign-in impossible.
  if [ -n "$DASHBOARD_HTTPS" ]; then
    printf 'CENDORYX_COOKIE_SECURE=1\n' >>"$CONF"
  fi
  # The installer's pinned map signing key, so the signed package can be trusted.
  if [ -n "$MAP_PUBLIC_KEY" ]; then
    printf 'CENDORYX_MAP_PUBLIC_KEY=%s\n' "$MAP_PUBLIC_KEY" >>"$CONF"
  fi
  chown root:"$SVC_USER" "$CONF"
  chmod 0640 "$CONF"
  ensure_updater_config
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
  if [ -x "$PREFIX/bin/cendoryx-updater" ]; then
    cat >/etc/systemd/system/$UPDATER_SERVICE.service <<EOF
[Unit]
Description=Cendoryx MDM Updater Service
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
User=root
ExecStart=$PREFIX/bin/cendoryx-updater -config $UPDATER_CONF
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF
  fi
  systemctl daemon-reload
  systemctl enable --now cendoryx-retention.timer >/dev/null 2>&1 || true
  if [ -f "/etc/systemd/system/$UPDATER_SERVICE.service" ]; then
    systemctl enable "$UPDATER_SERVICE" >/dev/null 2>&1 || true
    systemctl restart "$UPDATER_SERVICE"
  fi
}

# firewall allows both ports from the proxy only, and drops the rules this installer made for
# ports or a proxy address it no longer uses.
firewall() {
  local ufw_on=0 fwd_on=0 p
  command -v ufw >/dev/null && ufw status 2>/dev/null | grep -q "Status: active" && ufw_on=1
  command -v firewall-cmd >/dev/null && firewall-cmd --state >/dev/null 2>&1 && fwd_on=1
  if [ -n "$OLD_PROXY_IP" ]; then
    for p in $OLD_DASHBOARD_PORT $OLD_AGENT_PORT; do
      [ "$OLD_PROXY_IP" = "$PROXY_IP" ] && { [ "$p" = "$DASHBOARD_PORT" ] || [ "$p" = "$AGENT_PORT" ]; } && continue
      [ "$ufw_on" -eq 1 ] && ufw delete allow from "$OLD_PROXY_IP" to any port "$p" proto tcp >/dev/null 2>&1 || true
      [ "$fwd_on" -eq 1 ] && firewall-cmd -q --permanent --remove-rich-rule="rule family=ipv4 source address=$OLD_PROXY_IP port port=$p protocol=tcp accept" 2>/dev/null || true
    done
  fi
  if [ -z "$PROXY_IP" ]; then
    [ "$fwd_on" -eq 1 ] && { firewall-cmd -q --reload || true; }
    warn "no proxy address given: allow ports $DASHBOARD_PORT and $AGENT_PORT only from the reverse proxy in your firewall"
    return 0
  fi
  if [ "$ufw_on" -eq 1 ]; then
    for p in "$DASHBOARD_PORT" "$AGENT_PORT"; do ufw allow from "$PROXY_IP" to any port "$p" proto tcp >/dev/null; done
    say "ufw: ports $DASHBOARD_PORT and $AGENT_PORT allowed from $PROXY_IP only"
  elif [ "$fwd_on" -eq 1 ]; then
    for p in "$DASHBOARD_PORT" "$AGENT_PORT"; do
      firewall-cmd -q --permanent --add-rich-rule="rule family=ipv4 source address=$PROXY_IP port port=$p protocol=tcp accept"
    done
    firewall-cmd -q --reload
    say "firewalld: ports $DASHBOARD_PORT and $AGENT_PORT allowed from $PROXY_IP only"
  else
    warn "no active ufw/firewalld: allow ports $DASHBOARD_PORT and $AGENT_PORT only from $PROXY_IP in your firewall"
  fi
}

http_ready() {
  local port="$1" line
  if command -v curl >/dev/null; then
    curl -fsS "http://127.0.0.1:${port}/readyz" >/dev/null 2>&1
    return $?
  fi
  exec 3<>"/dev/tcp/127.0.0.1/${port}" 2>/dev/null || return 1
  printf 'GET /readyz HTTP/1.0\r\nHost: 127.0.0.1\r\n\r\n' >&3 2>/dev/null || { exec 3>&- 3<&-; return 1; }
  IFS= read -r line <&3 || line=""
  exec 3>&- 3<&-
  case "$line" in
    *" 200 "*) return 0 ;;
    *) return 1 ;;
  esac
}

wait_ready() {
  local port
  port="$(conf_port CENDORYX_LISTEN_ADDR)"
  [ -n "$port" ] || port="$DASHBOARD_PORT"
  for _ in $(seq 1 60); do
    if http_ready "$port"; then return 0; fi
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
  tar -C "$DATA_DIR" --exclude=./backups --exclude=./maps --exclude=./maps-cache --exclude=./updater-cache --exclude=./update-staging -czf "$tmp/data.tar.gz" .
  tar -C "$tmp" -czf "$out" db.dump cendoryx.conf data.tar.gz
  chmod 0600 "$out"
  rm -rf "$tmp"
  echo "$out"
}

print_setup_code() {
  local code_file="$DATA_DIR/setup-code.txt"
  for _ in $(seq 1 20); do [ -f "$code_file" ] && break; sleep 1; done
  # The code is a credential. Installer output is routinely captured to a log, so the value
  # stays in the 0600 file and the console only says where to read it.
  if [ -f "$code_file" ]; then
    echo
    say "open the dashboard and run the setup wizard with the one-time code in:"
    printf '\n      \033[1m%s\033[0m\n\n' "$code_file"
    say "read it as root: sudo cat $code_file"
  fi
}

do_install() {
  ensure_postgres
  ensure_user_and_dirs
  ensure_map_dir
  choose_network

  local pw
  pw="$(app_password)"
  install_files
  migrate "$pw" || die "$MIGRATE_FAILED"
  write_bootstrap "$pw"
  install_map_package
  write_units
  firewall
  remember_network
  systemctl enable "$SERVICE" >/dev/null 2>&1
  systemctl restart "$SERVICE"
  wait_ready || { journalctl -u "$SERVICE" -n 40 --no-pager >&2 || true; die "the server did not become ready"; }
  local host_ip
  host_ip="$(hostname -I 2>/dev/null | awk '{print $1}')"
  say "Cendoryx is running: http://${host_ip:-127.0.0.1}:${DASHBOARD_PORT}/ (devices: port $AGENT_PORT)"
  print_setup_code
}

do_upgrade() {
  [ -f "$CONF" ] || die "no installation found ($CONF missing); run install first"
  ensure_postgres
  say "backing up before the upgrade"
  local bk
  bk="$(backup pre-upgrade)"
  say "backup: $bk"
  local change=0
  [ -n "$DASHBOARD_PORT$AGENT_PORT$PROXY_IP" ] && change=1
  systemctl stop "$SERVICE"
  # An upgrade keeps the network settings unless new ones are given. The ports are still read
  # here: sync_bootstrap writes them back, and empty ones would leave the server unstartable.
  if [ "$change" -eq 1 ]; then
    UNATTENDED=1 choose_network
  else
    OLD_DASHBOARD_PORT="$(conf_port CENDORYX_LISTEN_ADDR)"; OLD_AGENT_PORT="$(conf_port CENDORYX_AGENT_LISTEN_ADDR)"
    DASHBOARD_PORT="${OLD_DASHBOARD_PORT:-8080}"; AGENT_PORT="${OLD_AGENT_PORT:-8443}"
  fi
  install_files
  # An upgrade always ensures the maps dir and its bootstrap line, not only when the
  # network settings changed: a pre-map install gains CENDORYX_MAP_DIR here.
  ensure_map_dir
  install_map_package
  ensure_map_key
  if ! migrate "$(app_password)"; then
    warn "the database migration failed: rolling the binaries back"
    rollback_binaries "$bk"
    die "$MIGRATE_FAILED"
  fi
  # The bootstrap file always gets the current ports and map dir; the firewall and the
  # remembered proxy only change when the operator passed new network settings.
  sync_bootstrap
  if [ "$change" -eq 1 ]; then firewall; remember_network; fi
  write_units
  systemctl start "$SERVICE"
  if wait_ready; then
    say "upgrade complete"
    return
  fi
  warn "the new version did not become ready: rolling the binaries back"
  rollback_binaries "$bk"
  exit 1
}

rollback_binaries() {
  local b
  for b in cendoryx cendoryx-admin cendoryx-updater; do
    # A package without an updater left its .old from an earlier upgrade: keep the current one.
    [ "$b" != cendoryx-updater ] || [ -f "$PKG_DIR/$b" ] || continue
    [ ! -f "$PREFIX/bin/$b.old" ] || mv -f "$PREFIX/bin/$b.old" "$PREFIX/bin/$b"
  done
  [ ! -f "/etc/systemd/system/$UPDATER_SERVICE.service" ] || systemctl restart "$UPDATER_SERVICE" ||
    warn "could not restart $UPDATER_SERVICE after the rollback"
  systemctl restart "$SERVICE"
  wait_ready && warn "rolled back to the previous binaries; the database was migrated forward (expand-only), restore $1 if needed" ||
    die "rollback failed too: restore with: $0 restore $1"
}

do_restore() {
  [ -f "$RESTORE_FILE" ] || die "usage: $0 restore <backup.tar.gz>"
  ensure_postgres
  ensure_user_and_dirs
  ensure_map_dir
  local tmp
  tmp="$(mktemp -d)"
  chmod 0755 "$tmp"
  tar -C "$tmp" -xzf "$RESTORE_FILE"
  for f in db.dump data.tar.gz; do [ -f "$tmp/$f" ] || die "not a Cendoryx backup: $f missing"; done
  [ -f "$tmp/cendoryx.conf" ] || [ -f "$tmp/cendoryx.conf.enc" ] || die "not a Cendoryx backup: cendoryx.conf(.enc) missing"
  [ -x "$PREFIX/bin/cendoryx" ] && [ -x "$PREFIX/bin/cendoryx-admin" ] || install_files
  if [ ! -f "$tmp/cendoryx.conf" ] && [ -f "$tmp/cendoryx.conf.enc" ]; then
    local pass="${PASSPHRASE:-${CENDORYX_BACKUP_PASSPHRASE:-}}"
    if [ -z "$pass" ] && interactive; then
      read -r -s -p "Backup passphrase (to decrypt cendoryx.conf.enc): " pass || true
      echo
    fi
    [ -n "$pass" ] || die "encrypted bootstrap cendoryx.conf.enc requires --passphrase or CENDORYX_BACKUP_PASSPHRASE"
    CENDORYX_BACKUP_PASSPHRASE="$pass" "$PREFIX/bin/cendoryx-admin" decrypt-bootstrap "$tmp/cendoryx.conf.enc" "$tmp/cendoryx.conf" || die "failed to decrypt cendoryx.conf.enc (wrong passphrase?)"
  fi
  systemctl stop "$SERVICE" 2>/dev/null || true
  say "restoring the database"
  # On a fresh machine the runtime role does not exist yet; the dump's grants need it.
  local pw
  pw="$(sed -n 's|^CENDORYX_DATABASE_URL=postgres://cendoryx_app:\([^@]*\)@.*|\1|p' "$tmp/cendoryx.conf")"
  CDX_PW="$pw" as_pg psql -v ON_ERROR_STOP=1 -q <<'SQL'
\set pw `printenv CDX_PW`
SELECT format('CREATE ROLE cendoryx_app LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT', :'pw')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_app')
\gexec
SQL
  as_pg psql -v ON_ERROR_STOP=1 -qc "DROP DATABASE IF EXISTS $DB WITH (FORCE)"
  as_pg createdb "$DB"
  chmod 0644 "$tmp/db.dump"
  as_pg pg_restore --no-owner --role=postgres -d "$DB" "$tmp/db.dump" || warn "pg_restore reported problems (see above)"
  say "restoring the data dir and the bootstrap file"
  # Keep backups and the basemap package: neither travels in data.tar.gz.
  find "$DATA_DIR" -mindepth 1 -maxdepth 1 ! -name backups ! -name maps -exec rm -rf {} +
  tar -C "$DATA_DIR" -xzf "$tmp/data.tar.gz"
  chown -R "$SVC_USER:$SVC_USER" "$DATA_DIR"
  chmod 0750 "$BACKUP_DIR"
  install -m 0640 -o root -g "$SVC_USER" "$tmp/cendoryx.conf" "$CONF"
  rm -rf "$tmp"
  # The devices know the backed-up ports, so those come back unless others are given; they
  # are checked again because this machine may use them for something else.
  choose_network
  sync_bootstrap
  ensure_map_key
  firewall
  remember_network
  # The runtime role (cluster-wide) gets the password the restored bootstrap file names.
  migrate "$(app_password)" || die "$MIGRATE_FAILED"
  write_units
  systemctl enable "$SERVICE" >/dev/null 2>&1
  systemctl restart "$SERVICE"
  wait_ready || die "the restored server did not become ready"
  say "restore complete (map packages are not part of a backup: reinstall the map package on a new server)"
}

do_uninstall() {
  if [ "$PURGE" -eq 1 ] && [ "$UNATTENDED" -eq 0 ]; then
    local answer=""
    read -r -p "Delete the database, $DATA_DIR (CAs, backups) and $CONF for good? Type DELETE: " answer ||
      die "uninstall --purge needs a confirmation and there is no terminal to ask on; nothing was removed. Add --unattended to purge without asking"
    [ "$answer" = "DELETE" ] || die "kept everything"
  fi
  systemctl disable --now "$SERVICE" "$UPDATER_SERVICE" cendoryx-retention.timer >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/$SERVICE.service /etc/systemd/system/$UPDATER_SERVICE.service /etc/systemd/system/cendoryx-retention.service /etc/systemd/system/cendoryx-retention.timer
  systemctl daemon-reload
  rm -rf "$PREFIX"
  if [ "$PURGE" -eq 1 ]; then
    # The firewall rules this installer made go too.
    OLD_DASHBOARD_PORT="$(conf_port CENDORYX_LISTEN_ADDR)"; OLD_AGENT_PORT="$(conf_port CENDORYX_AGENT_LISTEN_ADDR)"
    OLD_PROXY_IP="$(remembered_proxy)"; PROXY_IP=""; DASHBOARD_PORT=""; AGENT_PORT=""
    [ -z "$OLD_PROXY_IP" ] || firewall 2>/dev/null || true
    as_pg psql -qc "DROP DATABASE IF EXISTS $DB WITH (FORCE)" || warn "could not drop the database $DB; drop it by hand"
    as_pg psql -qc "DROP ROLE IF EXISTS cendoryx_app" || warn "could not drop the role cendoryx_app"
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
