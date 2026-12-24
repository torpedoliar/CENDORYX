#!/usr/bin/env bash
# Cendoryx License Server installer for Linux (pilot plan Task 13).
# Supports Ubuntu 22.04/24.04 and Debian 12 (online or offline PostgreSQL bundle); RHEL best effort.
#
#   sudo ./install-license-server.sh
#   sudo ./install-license-server.sh --unattended --proxy-ip 10.0.0.2 [--port 18800]
#   sudo ./install-license-server.sh upgrade [--unattended] [--port 18800] [--proxy-ip 10.0.0.2]
#   sudo ./install-license-server.sh backup [--passphrase-file <path> | --passphrase-fd <n> | --passphrase-stdin]
#   sudo ./install-license-server.sh restore <backup.tar.gz|backup.zip> [--passphrase-file <path> | --passphrase-fd <n> | --passphrase-stdin] [--recovery-pack <file> [--recovery-passphrase-file <path> | --recovery-passphrase-fd <n> | --recovery-passphrase-stdin]] [--use-local-conf] [--reject-legacy-plaintext]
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
SNAPSHOT_DIR="$DATA_DIR/snapshots"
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
PASSPHRASE_FILE=""
PASSPHRASE_FD=""
PASSPHRASE_STDIN=0
RECOVERY_PACK=""
RECOVERY_PASSPHRASE_FILE=""
RECOVERY_PASSPHRASE_FD=""
RECOVERY_PASSPHRASE_STDIN=0
USE_LOCAL_CONF=0
REJECT_LEGACY_PLAINTEXT=0

declare -a CLEANUP_DIRS=()
cleanup_on_exit() {
  local d
  for d in "${CLEANUP_DIRS[@]:-}"; do
    [ -n "$d" ] && rm -rf "$d" 2>/dev/null || true
  done
  unset CENDORYX_BACKUP_PASSPHRASE CENDORYX_RECOVERY_PASSPHRASE 2>/dev/null || true
}
trap cleanup_on_exit EXIT

make_stage() {
  local d
  d="$(mktemp -d)"
  chown root:root "$d"
  chmod 0700 "$d"
  CLEANUP_DIRS+=("$d")
  echo "$d"
}

say()  { printf '\033[1m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[33mwarning:\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }
usage() { sed -n '2,11p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }

while [ $# -gt 0 ]; do
  case "$1" in
    install|upgrade|uninstall|backup) MODE="$1" ;;
    restore) MODE=restore; RESTORE_FILE="${2:-}"; shift ;;
    --unattended) UNATTENDED=1 ;;
    --purge) PURGE=1 ;;
    --proxy-ip) PROXY_IP="${2:-}"; shift ;;
    --port|--listen) PORT="${2:-}"; PORT="${PORT##*:}"; shift ;;
    --passphrase|--passphrase=*)
      die "--passphrase in command-line arguments is rejected; use --passphrase-file, --passphrase-fd, --passphrase-stdin, or CENDORYX_BACKUP_PASSPHRASE" ;;
    --passphrase-file) PASSPHRASE_FILE="${2:-}"; shift ;;
    --passphrase-file=*) PASSPHRASE_FILE="${1#--passphrase-file=}" ;;
    --passphrase-fd) PASSPHRASE_FD="${2:-}"; shift ;;
    --passphrase-fd=*) PASSPHRASE_FD="${1#--passphrase-fd=}" ;;
    --passphrase-stdin) PASSPHRASE_STDIN=1 ;;
    --recovery-pack) RECOVERY_PACK="${2:-}"; shift ;;
    --recovery-pack=*) RECOVERY_PACK="${1#--recovery-pack=}" ;;
    --recovery-passphrase|--recovery-passphrase=*)
      die "--recovery-passphrase in command-line arguments is rejected; use --recovery-passphrase-file, --recovery-passphrase-fd, --recovery-passphrase-stdin, or CENDORYX_RECOVERY_PASSPHRASE" ;;
    --recovery-passphrase-file) RECOVERY_PASSPHRASE_FILE="${2:-}"; shift ;;
    --recovery-passphrase-file=*) RECOVERY_PASSPHRASE_FILE="${1#--recovery-passphrase-file=}" ;;
    --recovery-passphrase-fd) RECOVERY_PASSPHRASE_FD="${2:-}"; shift ;;
    --recovery-passphrase-fd=*) RECOVERY_PASSPHRASE_FD="${1#--recovery-passphrase-fd=}" ;;
    --recovery-passphrase-stdin) RECOVERY_PASSPHRASE_STDIN=1 ;;
    --use-local-conf) USE_LOCAL_CONF=1 ;;
    --reject-legacy-plaintext) REJECT_LEGACY_PLAINTEXT=1 ;;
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
conf_port_from() { local f="$1" k="$2"; [ -f "$f" ] && sed -n "s/^$k=.*:\([0-9][0-9]*\)[[:space:]]*\$/\1/p" "$f" | tail -1; return 0; }
remembered_proxy() { [ -f "$INSTALLER_CONF" ] && sed -n 's/^PROXY_IP=//p' "$INSTALLER_CONF" | tail -1; return 0; }

crypto_bin() {
  if [ -x "$PKG_DIR/cendoryx-license-server" ]; then
    echo "$PKG_DIR/cendoryx-license-server"
  elif [ -x "$PREFIX/bin/cendoryx-license-server" ]; then
    echo "$PREFIX/bin/cendoryx-license-server"
  else
    die "cendoryx-license-server binary not found"
  fi
}

trim_ws() {
  local s="$1"
  s="${s#"${s%%[![:space:]]*}"}"
  s="${s%"${s##*[![:space:]]}"}"
  printf '%s' "$s"
}

resolve_secret_passphrase() {
  local purpose="$1" flag_prefix="$2" p_file="$3" p_fd="$4" p_stdin="$5" env_name="$6" out_file="$7" confirm="$8" missing_msg="$9"
  local src_count=0 pass="" pass2="" perm="" owner=""

  [ -n "$p_file" ] && src_count=$((src_count + 1))
  [ -n "$p_fd" ] && src_count=$((src_count + 1))
  [ "$p_stdin" -eq 1 ] && src_count=$((src_count + 1))
  [ "$src_count" -le 1 ] || die "specify at most one of ${flag_prefix}-file, ${flag_prefix}-fd, or ${flag_prefix}-stdin"

  if [ -n "$p_file" ]; then
    [ -e "$p_file" ] || die "${flag_prefix}-file not found"
    [ ! -L "$p_file" ] || die "${flag_prefix}-file must not be a symlink"
    [ -f "$p_file" ] || die "${flag_prefix}-file must be a regular file"
    owner="$(stat -c '%u' "$p_file")"
    [ "$owner" -eq 0 ] || [ "$owner" -eq "$(id -u)" ] || die "${flag_prefix}-file must be owned by root"
    perm="$(stat -c '%a' "$p_file")"
    if [ $(( 8#$perm & 8#077 )) -ne 0 ]; then
      die "${flag_prefix}-file permissions ($perm) are too open; require 0600 or stricter"
    fi
    IFS= read -r pass <"$p_file" || true
    pass="${pass%$'\r'}"
  elif [ -n "$p_fd" ]; then
    case "$p_fd" in ''|*[!0-9]*) die "invalid ${flag_prefix}-fd" ;; esac
    IFS= read -r -u "$p_fd" pass || true
    pass="${pass%$'\r'}"
  elif [ "$p_stdin" -eq 1 ]; then
    IFS= read -r pass || true
    pass="${pass%$'\r'}"
  elif [ -n "${!env_name:-}" ]; then
    pass="${!env_name}"
  elif interactive; then
    if [ "$confirm" -eq 1 ]; then
      read -r -s -p "Passphrase ($purpose, min 12 chars): " pass || true
      echo >&2
      read -r -s -p "Confirm passphrase: " pass2 || true
      echo >&2
      [ "$pass" = "$pass2" ] || die "passphrases do not match"
    else
      read -r -s -p "Passphrase ($purpose): " pass || true
      echo >&2
    fi
  fi

  unset "$env_name" 2>/dev/null || true

  if [ "$confirm" -eq 1 ]; then
    pass="$(trim_ws "$pass")"
    [ "${#pass}" -ge 12 ] || die "$missing_msg"
  else
    [ -n "$pass" ] || die "$missing_msg"
  fi

  (
    umask 077
    printf '%s' "$pass" >"$out_file"
    chmod 0600 "$out_file"
  )
  pass=""
  pass2=""
}

resolve_passphrase() {
  local purpose="$1" out_file="$2" confirm="${3:-0}" missing_msg=""
  if [ "$confirm" -eq 1 ]; then
    missing_msg="backup passphrase must be at least 12 characters (use --passphrase-file, --passphrase-fd, --passphrase-stdin, or CENDORYX_BACKUP_PASSPHRASE)"
  else
    missing_msg="encrypted bootstrap requires --passphrase-file, --passphrase-fd, --passphrase-stdin, or CENDORYX_BACKUP_PASSPHRASE"
  fi
  resolve_secret_passphrase "$purpose" "--passphrase" "$PASSPHRASE_FILE" "$PASSPHRASE_FD" "$PASSPHRASE_STDIN" "CENDORYX_BACKUP_PASSPHRASE" "$out_file" "$confirm" "$missing_msg"
}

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
  sed -i -e "s|^CENDORYX_CENTRAL_LISTEN_ADDR=.*|CENDORYX_CENTRAL_LISTEN_ADDR=0.0.0.0:${PORT}|" \
    -e "s|^CENDORYX_CENTRAL_DATA_DIR=.*|CENDORYX_CENTRAL_DATA_DIR=${DATA_DIR}|" \
    -e "s|@127\.0\.0\.1:[0-9][0-9]*/${DB}|@127.0.0.1:5432/${DB}|" "$CONF"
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
  CDX_PW="$upw" as_pg psql -v ON_ERROR_STOP=1 -q <<SQL
\set pw \`printenv CDX_PW\`
SELECT format('CREATE ROLE cendoryx_ls_updater SUPERUSER LOGIN PASSWORD %L', :'pw')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_ls_updater')
\gexec
ALTER ROLE cendoryx_ls_updater WITH SUPERUSER PASSWORD :'pw';
SQL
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

require_postgres_ready() {
  command -v psql >/dev/null || die "psql not found; PostgreSQL is required for upgrade"
  command -v pg_dump >/dev/null || die "pg_dump not found; PostgreSQL backup tools are required for upgrade"
  command -v pg_restore >/dev/null || die "pg_restore not found; PostgreSQL backup tools are required for upgrade"
  systemctl is-active -q postgresql || die "PostgreSQL service is not active; refusing upgrade without mutating installation"
  as_pg psql -qtAc 'SELECT 1' >/dev/null 2>&1 || die "PostgreSQL does not answer; refusing upgrade without mutating installation"
}

ensure_user_and_dirs() {
  id "$SVC_USER" >/dev/null 2>&1 || useradd --system --home-dir "$DATA_DIR" --shell /usr/sbin/nologin "$SVC_USER"
  install -d -m 0755 "$PREFIX" "$PREFIX/bin" "$PREFIX/share"
  install -d -m 0750 -o root -g "$SVC_USER" "$CONF_DIR"
  install -d -m 0750 -o "$SVC_USER" -g "$SVC_USER" "$DATA_DIR" "$BACKUP_DIR" "$DATA_DIR/releases"
  install -d -m 0700 -o root -g root "$SNAPSHOT_DIR"
}

validate_package_dir() {
  [ -f "$PKG_DIR/cendoryx-license-server" ] || die "cendoryx-license-server binary missing"
  [ -f "$PKG_DIR/license-server-role.sql" ] || die "license-server-role.sql missing"
  [ -d "$PKG_DIR/migrations-central" ] || die "migrations-central/ missing"
  local magic
  magic="$(od -An -tx1 -N4 "$PKG_DIR/cendoryx-license-server" 2>/dev/null | tr -d ' \n')"
  [ "$magic" = "7f454c46" ] || die "cendoryx-license-server is not a valid ELF executable"
  if [ -f "$PKG_DIR/cendoryx-updater" ]; then
    magic="$(od -An -tx1 -N4 "$PKG_DIR/cendoryx-updater" 2>/dev/null | tr -d ' \n')"
    [ "$magic" = "7f454c46" ] || die "cendoryx-updater is not a valid ELF executable"
  fi
}

install_files() {
  validate_package_dir

  install -m 0755 "$PKG_DIR/cendoryx-license-server" "$PREFIX/bin/cendoryx-license-server.new"
  if [ -f "$PKG_DIR/cendoryx-updater" ]; then
    install -m 0755 "$PKG_DIR/cendoryx-updater" "$PREFIX/bin/cendoryx-updater.new"
  fi
  rm -rf "$PREFIX/share/migrations-central.new"
  cp -r "$PKG_DIR/migrations-central" "$PREFIX/share/migrations-central.new"
  [ -f "$PREFIX/share/license-server-role.sql" ] && cp -a "$PREFIX/share/license-server-role.sql" "$PREFIX/share/license-server-role.sql.old" || true
  install -m 0644 "$PKG_DIR/license-server-role.sql" "$PREFIX/share/license-server-role.sql"
  if [ -f "$PKG_DIR/VERSION" ]; then
    [ -f "$PREFIX/share/VERSION" ] && cp -a "$PREFIX/share/VERSION" "$PREFIX/share/VERSION.old" || true
    install -m 0644 "$PKG_DIR/VERSION" "$PREFIX/share/VERSION"
  fi
  chmod -R a+rX "$PREFIX/share"
  [ -f "$PREFIX/bin/cendoryx-license-server" ] && mv -f "$PREFIX/bin/cendoryx-license-server" "$PREFIX/bin/cendoryx-license-server.old"
  mv -f "$PREFIX/bin/cendoryx-license-server.new" "$PREFIX/bin/cendoryx-license-server"
  if [ -f "$PREFIX/bin/cendoryx-updater.new" ]; then
    [ -f "$PREFIX/bin/cendoryx-updater" ] && mv -f "$PREFIX/bin/cendoryx-updater" "$PREFIX/bin/cendoryx-updater.old"
    mv -f "$PREFIX/bin/cendoryx-updater.new" "$PREFIX/bin/cendoryx-updater"
  fi
  rm -rf "$PREFIX/share/migrations-central.old"
  [ -d "$PREFIX/share/migrations-central" ] && mv -f "$PREFIX/share/migrations-central" "$PREFIX/share/migrations-central.old"
  mv -f "$PREFIX/share/migrations-central.new" "$PREFIX/share/migrations-central"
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
    psql_db -1 -f "$f" -c "INSERT INTO cendoryx_deploy.applied_migration (name) VALUES ('$name')" ||
      die "database migration $name failed (see the error above): fix the cause, then run the installer again"
  done
  CDX_PW="$pw" as_pg psql -v ON_ERROR_STOP=1 -q <<SQL
\set pw \`printenv CDX_PW\`
SELECT format('CREATE ROLE ${DB_ROLE} LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT', :'pw')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${DB_ROLE}')
\gexec
SQL
  psql_db -f "$PREFIX/share/license-server-role.sql"
  CDX_PW="$pw" as_pg psql -v ON_ERROR_STOP=1 -q <<SQL
\set pw \`printenv CDX_PW\`
ALTER ROLE ${DB_ROLE} PASSWORD :'pw';
SQL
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

pack_data_dir() {
  local out_tar="$1"
  if [ -d "$DATA_DIR" ]; then
    tar -C "$DATA_DIR" \
      --anchored \
      --exclude=./backups --exclude=./backups/\* \
      --exclude=./snapshots --exclude=./snapshots/\* \
      --exclude=./releases --exclude=./releases/\* \
      --exclude=./data/releases --exclude=./data/releases/\* \
      --exclude=./setup-code.txt \
      -czf "$out_tar" .
  else
    local empty
    empty="$(make_stage)"
    tar -C "$empty" -czf "$out_tar" .
  fi
}

create_encrypted_backup() {
  local label="$1" ts out out_tmp tmp pass_file bin
  [ -f "$CONF" ] || die "no installation found ($CONF missing); run install first"
  bin="$(crypto_bin)"
  tmp="$(make_stage)"
  pass_file="$tmp/.passphrase"
  resolve_passphrase "encrypt license-server.conf.enc" "$pass_file" 1

  ensure_postgres
  install -d -m 0750 -o "$SVC_USER" -g "$SVC_USER" "$BACKUP_DIR"

  as_pg pg_dump -Fc -d "$DB" >"$tmp/db.dump"
  as_pg pg_restore -l <"$tmp/db.dump" >/dev/null || die "pg_dump verification (pg_restore -l) failed"

  "$bin" encrypt-bootstrap --passphrase-file "$pass_file" "$CONF" "$tmp/license-server.conf.enc" || {
    rm -f "$pass_file"
    die "failed to encrypt license-server.conf"
  }
  rm -f "$pass_file"

  pack_data_dir "$tmp/data.tar.gz"

  ts="$(date -u +%Y%m%dT%H%M%SZ)"
  out="$BACKUP_DIR/cendoryx-license-$label-$ts.tar.gz"
  out_tmp="$(mktemp "$BACKUP_DIR/.cendoryx-bk-XXXXXX")"
  chmod 0600 "$out_tmp"
  tar -C "$tmp" -czf "$out_tmp" db.dump license-server.conf.enc data.tar.gz
  chmod 0600 "$out_tmp"
  mv -f "$out_tmp" "$out"
  echo "$out"
}

create_local_pre_upgrade_snapshot() {
  local ts out out_tmp tmp db_sha ver listen_port
  tmp="$(make_stage)"

  as_pg pg_dump -Fc -d "$DB" >"$tmp/db.dump" || die "pre-upgrade pg_dump failed"
  as_pg pg_restore -l <"$tmp/db.dump" >/dev/null || die "pre-upgrade pg_dump verification failed"

  db_sha="$(sha256sum "$tmp/db.dump" | awk '{print $1}')"
  ver="unknown"
  if [ -f "$PREFIX/share/VERSION" ]; then
    ver="$(tr -d '\r\n"' <"$PREFIX/share/VERSION")"
  elif [ -f "$PKG_DIR/VERSION" ]; then
    ver="$(tr -d '\r\n"' <"$PKG_DIR/VERSION")"
  fi
  listen_port="$(conf_port CENDORYX_CENTRAL_LISTEN_ADDR)"
  [ -n "$listen_port" ] || listen_port="18800"
  ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

  cat >"$tmp/snapshot-manifest.json" <<EOF
{
  "kind": "local-pre-upgrade",
  "has_bootstrap": false,
  "version": "${ver}",
  "pg_port": 5432,
  "listen_port": ${listen_port},
  "db_sha256": "${db_sha}",
  "created_at": "${ts}"
}
EOF

  pack_data_dir "$tmp/data.tar.gz"

  local fname_ts
  fname_ts="$(date -u +%Y%m%dT%H%M%SZ)"
  install -d -m 0700 -o root -g root "$SNAPSHOT_DIR"
  out="$SNAPSHOT_DIR/cendoryx-license-pre-upgrade-$fname_ts.local.tar.gz"
  out_tmp="$(mktemp "$SNAPSHOT_DIR/.cendoryx-snap-XXXXXX")"
  chown root:root "$out_tmp"
  chmod 0600 "$out_tmp"
  tar -C "$tmp" -czf "$out_tmp" db.dump snapshot-manifest.json data.tar.gz
  chown root:root "$out_tmp"
  chmod 0600 "$out_tmp"
  mv -f "$out_tmp" "$out"
  echo "$out"
}

validate_tar_gz_entries() {
  local archive="$1" entry line ftype
  while IFS= read -r entry; do
    case "$entry" in
      /*|*/../*|*/..|../*|..)
        die "unsafe path in archive: $entry" ;;
    esac
  done < <(tar -tzf "$archive")

  while IFS= read -r line; do
    ftype="${line:0:1}"
    case "$ftype" in
      -|d) ;;
      *) die "unsafe entry type '$ftype' in archive" ;;
    esac
  done < <(tar -tvzf "$archive")
}

validate_and_extract_archive() {
  local archive="$1" dest="$2"
  case "$archive" in
    *.zip)
      if command -v python3 >/dev/null; then
        python3 - "$archive" "$dest" <<'PY' || die "unsafe or invalid zip archive"
import os, posixpath, stat, sys, zipfile

arc, dest = sys.argv[1], os.path.realpath(sys.argv[2])
with zipfile.ZipFile(arc) as zf:
    for info in zf.infolist():
        name = info.filename.replace("\\", "/")
        if not name or name.startswith("/") or (len(name) > 1 and name[1] == ":"):
            raise SystemExit(f"unsafe absolute path: {info.filename}")
        parts = [p for p in name.split("/") if p not in ("", ".")]
        if ".." in parts:
            raise SystemExit(f"path traversal: {info.filename}")
        mode = (info.external_attr >> 16) & 0o170000
        if stat.S_ISLNK(mode):
            raise SystemExit(f"symlink entry rejected: {info.filename}")
        if info.is_dir():
            if parts:
                os.makedirs(os.path.join(dest, *parts), exist_ok=True)
            continue
        target = os.path.realpath(os.path.join(dest, *parts))
        if target != dest and not target.startswith(dest + os.sep):
            raise SystemExit(f"escaping path: {info.filename}")
        os.makedirs(os.path.dirname(target), exist_ok=True)
        with zf.open(info, "r") as src, open(target, "wb") as dst:
            dst.write(src.read())
PY
      else
        command -v unzip >/dev/null || die "unzip or python3 is required for .zip archives"
        local zline
        while IFS= read -r zline; do
          case "$zline" in
            /*|*/../*|*/..|../*|..) die "unsafe path in zip archive: $zline" ;;
          esac
        done < <(unzip -Z1 "$archive")
        if unzip -Zl "$archive" | awk '$1 ~ /^l/' | grep -q .; then
          die "symlink entry rejected in zip archive"
        fi
        unzip -q "$archive" -d "$dest"
      fi
      ;;
    *)
      validate_tar_gz_entries "$archive"
      tar -C "$dest" -xzf "$archive"
      ;;
  esac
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

do_backup() {
  local out
  out="$(create_encrypted_backup manual)"
  say "backup written: $out"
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

rollback_upgrade() {
  local snap="$1" unit_bak="$2" upd_unit_bak="$3" changed="$4"
  warn "upgrade failed; rolling back to previous installation"
  systemctl stop "$SERVICE" 2>/dev/null || true
  systemctl stop "$UPDATER_SERVICE" 2>/dev/null || true

  [ -f "$PREFIX/bin/cendoryx-license-server.old" ] && mv -f "$PREFIX/bin/cendoryx-license-server.old" "$PREFIX/bin/cendoryx-license-server" || true
  [ -f "$PREFIX/bin/cendoryx-updater.old" ] && mv -f "$PREFIX/bin/cendoryx-updater.old" "$PREFIX/bin/cendoryx-updater" || true
  if [ -d "$PREFIX/share/migrations-central.old" ]; then
    rm -rf "$PREFIX/share/migrations-central"
    mv -f "$PREFIX/share/migrations-central.old" "$PREFIX/share/migrations-central"
  fi
  [ -f "$PREFIX/share/license-server-role.sql.old" ] && mv -f "$PREFIX/share/license-server-role.sql.old" "$PREFIX/share/license-server-role.sql" || true
  [ -f "$PREFIX/share/VERSION.old" ] && mv -f "$PREFIX/share/VERSION.old" "$PREFIX/share/VERSION" || true

  [ -f "$CONF.pre-upgrade" ] && install -m 0640 -o root -g "$SVC_USER" "$CONF.pre-upgrade" "$CONF" || true
  [ -f "$INSTALLER_CONF.pre-upgrade" ] && install -m 0600 -o root -g root "$INSTALLER_CONF.pre-upgrade" "$INSTALLER_CONF" || true
  [ -f "$UPDATER_CONF.pre-upgrade" ] && install -m 0600 -o root -g root "$UPDATER_CONF.pre-upgrade" "$UPDATER_CONF" || true

  if [ "$changed" -eq 1 ]; then
    local new_p="$PORT" new_ip="$PROXY_IP"
    PORT="$OLD_PORT"
    PROXY_IP="$OLD_PROXY_IP"
    OLD_PORT="$new_p"
    OLD_PROXY_IP="$new_ip"
    firewall 2>/dev/null || true
  fi

  [ -f "$unit_bak" ] && cp -f "$unit_bak" "/etc/systemd/system/$SERVICE.service" || true
  [ -f "$upd_unit_bak" ] && cp -f "$upd_unit_bak" "/etc/systemd/system/$UPDATER_SERVICE.service" || true
  systemctl daemon-reload 2>/dev/null || true

  if [ -f "/etc/systemd/system/$UPDATER_SERVICE.service" ]; then
    systemctl restart "$UPDATER_SERVICE" 2>/dev/null || true
  fi
  systemctl restart "$SERVICE" 2>/dev/null || true

  if wait_ready; then
    warn "rolled back to previous binaries; if schema migration already mutated the DB, restore $snap with: $0 restore \"$snap\" --use-local-conf"
    exit 1
  fi
  die "rollback failed: restore $snap with: $0 restore \"$snap\" --use-local-conf"
}

do_upgrade() {
  # Phase 1: Pre-validation (fail-before-mutate; zero service/disk/DB mutation).
  [ -f "$CONF" ] || die "no installation found ($CONF missing); run install first"
  validate_package_dir

  local change=0 errs="" avail_kb=0
  OLD_PORT="$(conf_port CENDORYX_CENTRAL_LISTEN_ADDR)"
  OLD_PROXY_IP="$(remembered_proxy)"
  [ -n "$PORT$PROXY_IP" ] && change=1
  [ -n "$PORT" ] || PORT="${OLD_PORT:-18800}"
  [ -n "$PROXY_IP" ] || PROXY_IP="$OLD_PROXY_IP"
  errs="$(port_errors)"
  [ -z "$errs" ] || die "cannot use these settings: $(printf '%s; ' "$errs")run again with another --port"
  say "network: port $PORT; proxy ${PROXY_IP:-none (local firewall not restricted)}"

  avail_kb="$(df -Pk "$DATA_DIR" | awk 'NR==2 {print $4}')"
  [ "${avail_kb:-0}" -ge 32768 ] || die "insufficient disk space in $DATA_DIR (${avail_kb} KB free)"
  avail_kb="$(df -Pk "$PREFIX" | awk 'NR==2 {print $4}')"
  [ "${avail_kb:-0}" -ge 32768 ] || die "insufficient disk space in $PREFIX (${avail_kb} KB free)"

  require_postgres_ready

  # Phase 2: Local pre-upgrade snapshot before stopping service or swapping files.
  say "creating local pre-upgrade snapshot"
  local snap
  snap="$(create_local_pre_upgrade_snapshot)"
  say "snapshot: $snap"

  install -m 0600 -o root -g root "$CONF" "$CONF.pre-upgrade"
  [ -f "$INSTALLER_CONF" ] && install -m 0600 -o root -g root "$INSTALLER_CONF" "$INSTALLER_CONF.pre-upgrade" || true
  [ -f "$UPDATER_CONF" ] && install -m 0600 -o root -g root "$UPDATER_CONF" "$UPDATER_CONF.pre-upgrade" || true

  local unit_stage unit_bak upd_unit_bak
  unit_stage="$(make_stage)"
  unit_bak="$unit_stage/$SERVICE.service"
  upd_unit_bak="$unit_stage/$UPDATER_SERVICE.service"
  [ -f "/etc/systemd/system/$SERVICE.service" ] && cp -a "/etc/systemd/system/$SERVICE.service" "$unit_bak" || true
  [ -f "/etc/systemd/system/$UPDATER_SERVICE.service" ] && cp -a "/etc/systemd/system/$UPDATER_SERVICE.service" "$upd_unit_bak" || true

  # Phase 3: Stop service, mutate, and roll back deterministically on any failure.
  systemctl stop "$SERVICE"
  systemctl stop "$UPDATER_SERVICE" 2>/dev/null || true

  set +e
  (
    set -euo pipefail
    install_files
    migrate "$(db_password)"
    sync_bootstrap
    if [ "$change" -eq 1 ]; then
      firewall
      remember_network
    fi
    write_units
    systemctl start "$SERVICE"
    wait_ready
  )
  local rc=$?
  set -e
  if [ "$rc" -ne 0 ]; then
    rollback_upgrade "$snap" "$unit_bak" "$upd_unit_bak" "$change"
  fi
  say "upgrade complete"
}

do_restore() {
  [ -f "$RESTORE_FILE" ] || die "usage: $0 restore <backup.tar.gz|backup.zip>"
  if [ "$PASSPHRASE_STDIN" -eq 1 ] && [ "$RECOVERY_PASSPHRASE_STDIN" -eq 1 ]; then
    die "specify at most one of --passphrase-stdin or --recovery-passphrase-stdin"
  fi

  local tmp has_plain=0 has_enc=0 has_manifest=0 kind="" bin="" rec_pass_file=""
  tmp="$(make_stage)"

  # Pre-validate Type E recovery pack + passphrase before inspecting/mutating DB or conf.
  if [ -n "$RECOVERY_PACK" ]; then
    [ -e "$RECOVERY_PACK" ] || die "--recovery-pack not found"
    [ ! -L "$RECOVERY_PACK" ] || die "--recovery-pack must not be a symlink"
    [ -f "$RECOVERY_PACK" ] || die "--recovery-pack must be a regular file"
    bin="$(crypto_bin)"
    rec_pass_file="$tmp/.recovery-passphrase"
    resolve_secret_passphrase "decrypt recovery pack" "--recovery-passphrase" \
      "$RECOVERY_PASSPHRASE_FILE" "$RECOVERY_PASSPHRASE_FD" "$RECOVERY_PASSPHRASE_STDIN" \
      "CENDORYX_RECOVERY_PASSPHRASE" "$rec_pass_file" 0 \
      "recovery pack requires --recovery-passphrase-file, --recovery-passphrase-fd, --recovery-passphrase-stdin, or CENDORYX_RECOVERY_PASSPHRASE"
    "$bin" restore-recovery-pack --verify-only --file "$RECOVERY_PACK" --passphrase-file "$rec_pass_file" >/dev/null || {
      rm -f "$rec_pass_file"
      die "invalid recovery pack or passphrase"
    }
  fi

  validate_and_extract_archive "$RESTORE_FILE" "$tmp"
  [ -f "$tmp/db.dump" ] || die "not a License Server backup: db.dump missing"

  [ -f "$tmp/license-server.conf" ] && has_plain=1
  [ -f "$tmp/license-server.conf.enc" ] && has_enc=1
  [ -f "$tmp/snapshot-manifest.json" ] && has_manifest=1

  # Type C: Ambiguous / tampered archive (both plaintext and encrypted bootstrap).
  if [ "$has_plain" -eq 1 ] && [ "$has_enc" -eq 1 ]; then
    die "ambiguous backup archive: contains both license-server.conf and license-server.conf.enc; refusing restore"
  fi

  # Validate data archive before mutating anything.
  if [ -f "$tmp/data.tar.gz" ]; then
    validate_tar_gz_entries "$tmp/data.tar.gz"
  elif [ -f "$tmp/data.zip" ]; then
    local data_check
    data_check="$(make_stage)"
    validate_and_extract_archive "$tmp/data.zip" "$data_check"
  fi

  copy_local_conf_for_restore() {
    local local_conf=""
    if [ -f "$CONF" ]; then
      local_conf="$CONF"
    elif [ -f "$CONF.pre-upgrade" ]; then
      local_conf="$CONF.pre-upgrade"
    else
      die "--use-local-conf requested, but neither $CONF nor $CONF.pre-upgrade exists on this host; restore requires an encrypted off-host backup"
    fi
    install -m 0600 -o root -g root "$local_conf" "$tmp/license-server.conf"
  }

  write_fresh_recovery_conf() {
    (
      umask 077
      cat >"$tmp/license-server.conf" <<EOF
# Written once by Cendoryx License Server installer on $(date -u +%Y-%m-%dT%H:%M:%SZ).
CENDORYX_CENTRAL_DATABASE_URL=postgres://${DB_ROLE}:$(random_pw)@127.0.0.1:5432/${DB}?sslmode=disable
CENDORYX_CENTRAL_LISTEN_ADDR=0.0.0.0:${PORT:-18800}
CENDORYX_CENTRAL_DATA_DIR=${DATA_DIR}
CENDORYX_CENTRAL_MASTER_KEY=$(random_b64 32)
EOF
      chmod 0600 "$tmp/license-server.conf"
    )
  }

  # Classify bootstrap source before PostgreSQL or service mutation.
  if [ "$has_manifest" -eq 1 ]; then
    if [ "$has_plain" -eq 1 ] || [ "$has_enc" -eq 1 ]; then
      die "invalid archive: snapshot-manifest.json cannot be combined with license-server.conf(.enc)"
    fi
    kind="$(sed -n 's/.*"kind"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$tmp/snapshot-manifest.json" | head -1)"
    [ "$kind" = "local-pre-upgrade" ] || die "unsupported snapshot manifest kind: ${kind:-unknown}"
    if [ "$USE_LOCAL_CONF" -eq 1 ]; then
      copy_local_conf_for_restore
    elif [ -n "$RECOVERY_PACK" ]; then
      write_fresh_recovery_conf
    else
      die "local pre-upgrade snapshot does not contain license-server.conf(.enc); use an encrypted off-host backup on a fresh host, pass --use-local-conf on the original host, or pass --recovery-pack for Type E recovery"
    fi
  elif [ "$USE_LOCAL_CONF" -eq 1 ] && [ -n "$RECOVERY_PACK" ]; then
    copy_local_conf_for_restore
  elif [ "$has_enc" -eq 1 ]; then
    bin="$(crypto_bin)"
    local pass_file="$tmp/.passphrase"
    resolve_passphrase "decrypt license-server.conf.enc" "$pass_file" 0
    "$bin" decrypt-bootstrap --passphrase-file "$pass_file" "$tmp/license-server.conf.enc" "$tmp/license-server.conf" || {
      rm -f "$pass_file"
      die "failed to decrypt license-server.conf.enc"
    }
    rm -f "$pass_file"
  elif [ "$has_plain" -eq 1 ]; then
    if [ "$REJECT_LEGACY_PLAINTEXT" -eq 1 ]; then
      die "legacy plaintext backup rejected by --reject-legacy-plaintext"
    fi
    warn "LEGACY PLAINTEXT BACKUP: archive contains unencrypted license-server.conf; rotate CENDORYX_CENTRAL_MASTER_KEY and DB credentials and create a new encrypted backup after restore"
  elif [ -n "$RECOVERY_PACK" ]; then
    write_fresh_recovery_conf
  else
    die "not a License Server backup: license-server.conf(.enc) or snapshot-manifest.json missing"
  fi

  # Pre-validate network settings before stopping service or dropping database.
  local cfg_port errs
  OLD_PORT="$(conf_port CENDORYX_CENTRAL_LISTEN_ADDR)"
  OLD_PROXY_IP="$(remembered_proxy)"
  cfg_port="$(conf_port_from "$tmp/license-server.conf" CENDORYX_CENTRAL_LISTEN_ADDR)"
  [ -n "$PORT" ] || PORT="${cfg_port:-18800}"
  [ -n "$PROXY_IP" ] || PROXY_IP="$OLD_PROXY_IP"
  if ! interactive; then
    errs="$(port_errors)"
    [ -z "$errs" ] || die "cannot use these settings: $(printf '%s; ' "$errs")run again with another --port"
  fi

  # Ensure PostgreSQL tools exist and verify db.dump TOC before stopping service or dropping DB.
  ensure_postgres
  as_pg pg_restore -l <"$tmp/db.dump" >/dev/null || die "corrupt or invalid db.dump: pg_restore -l failed"

  # Mutation phase starts here.
  ensure_user_and_dirs
  [ -x "$PREFIX/bin/cendoryx-license-server" ] || install_files

  systemctl stop "$SERVICE" 2>/dev/null || true
  systemctl stop "$UPDATER_SERVICE" 2>/dev/null || true

  say "restoring database"
  local pw
  pw="$(sed -n "s|^CENDORYX_CENTRAL_DATABASE_URL=postgres://${DB_ROLE}:\([^@]*\)@.*|\1|p" "$tmp/license-server.conf")"
  [ -n "$pw" ] || die "restored license-server.conf does not contain $DB_ROLE database URL"
  CDX_PW="$pw" as_pg psql -v ON_ERROR_STOP=1 -q <<SQL
\set pw \`printenv CDX_PW\`
SELECT format('CREATE ROLE ${DB_ROLE} LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT', :'pw')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${DB_ROLE}')
\gexec
SQL
  as_pg psql -v ON_ERROR_STOP=1 -qc "DROP DATABASE IF EXISTS $DB WITH (FORCE)"
  as_pg createdb "$DB"
  as_pg pg_restore --no-owner --role=postgres --exit-on-error -d "$DB" <"$tmp/db.dump" || die "pg_restore failed"

  if [ -f "$tmp/data.tar.gz" ] || [ -f "$tmp/data.zip" ]; then
    find "$DATA_DIR" -mindepth 1 -maxdepth 1 ! -name backups ! -name snapshots ! -name releases ! -name data -exec rm -rf {} +
    if [ -d "$DATA_DIR/data" ] && [ ! -L "$DATA_DIR/data" ]; then
      find "$DATA_DIR/data" -mindepth 1 -maxdepth 1 ! -name releases -exec rm -rf {} +
      rmdir "$DATA_DIR/data" 2>/dev/null || true
    elif [ -e "$DATA_DIR/data" ] || [ -L "$DATA_DIR/data" ]; then
      rm -rf "$DATA_DIR/data"
    fi
    if [ -f "$tmp/data.tar.gz" ]; then
      tar -C "$DATA_DIR" \
        --anchored \
        --exclude=./backups --exclude=./backups/\* \
        --exclude=./snapshots --exclude=./snapshots/\* \
        --exclude=./releases --exclude=./releases/\* \
        --exclude=./data/releases --exclude=./data/releases/\* \
        --exclude=backups --exclude=backups/\* \
        --exclude=snapshots --exclude=snapshots/\* \
        --exclude=releases --exclude=releases/\* \
        --exclude=data/releases --exclude=data/releases/\* \
        --exclude=./setup-code.txt --exclude=setup-code.txt \
        -xzf "$tmp/data.tar.gz"
    else
      local data_ext ddir
      data_ext="$(make_stage)"
      validate_and_extract_archive "$tmp/data.zip" "$data_ext"
      find "$data_ext" -mindepth 1 -maxdepth 1 \( -iname backups -o -iname snapshots -o -iname releases -o -iname setup-code.txt \) -exec rm -rf {} +
      while IFS= read -r -d '' ddir; do
        find "$ddir" -mindepth 1 -maxdepth 1 -iname releases -exec rm -rf {} +
        rmdir "$ddir" 2>/dev/null || true
      done < <(find "$data_ext" -mindepth 1 -maxdepth 1 -type d -iname data -print0)
      cp -a "$data_ext"/. "$DATA_DIR"/ || die "copying the restored data into $DATA_DIR failed"
    fi
    rm -f "$DATA_DIR/setup-code.txt"
    chown "$SVC_USER:$SVC_USER" "$DATA_DIR"
    find "$DATA_DIR" -mindepth 1 -maxdepth 1 ! -name snapshots ! -name backups -exec chown -R "$SVC_USER:$SVC_USER" {} +
    install -d -m 0700 -o root -g root "$SNAPSHOT_DIR"
    install -d -m 0750 -o "$SVC_USER" -g "$SVC_USER" "$BACKUP_DIR" "$DATA_DIR/releases"
  fi

  tr -d '\r' <"$tmp/license-server.conf" >"$tmp/license-server.conf.lf"
  install -m 0640 -o root -g "$SVC_USER" "$tmp/license-server.conf.lf" "$CONF"
  # Re-apply interactive network prompt if interactive, otherwise use already-validated PORT/PROXY_IP.
  if interactive; then
    choose_network
  else
    say "network: port $PORT; proxy ${PROXY_IP:-none (local firewall not restricted)}"
  fi
  sync_bootstrap
  firewall
  remember_network
  migrate "$(db_password)"
  if [ -n "$RECOVERY_PACK" ]; then
    say "restoring authority recovery pack and resetting unreadable secrets"
    bin="$(crypto_bin)"
    "$bin" -config "$CONF" restore-recovery-pack --file "$RECOVERY_PACK" --passphrase-file "$rec_pass_file" --reset-unreadable-secrets || {
      rm -f "$rec_pass_file"
      die "restore-recovery-pack failed"
    }
    rm -f "$rec_pass_file"
  fi
  write_units
  systemctl enable "$SERVICE" >/dev/null 2>&1
  systemctl restart "$SERVICE"
  wait_ready || die "restored License Server did not become ready"
  say "restore complete"
}

do_uninstall() {
  if [ "$PURGE" -eq 1 ] && [ "$UNATTENDED" -eq 0 ]; then
    local answer=""
    read -r -p "Delete database $DB, $DATA_DIR and $CONF for good? Type DELETE: " answer ||
      die "uninstall --purge needs a confirmation and there is no terminal to ask on; nothing was removed. Add --unattended to purge without asking"
    [ "$answer" = "DELETE" ] || die "kept everything"
  fi
  systemctl disable --now "$SERVICE" "$UPDATER_SERVICE" >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/$SERVICE.service /etc/systemd/system/$UPDATER_SERVICE.service
  systemctl daemon-reload
  rm -rf "$PREFIX"
  if [ "$PURGE" -eq 1 ]; then
    OLD_PORT="$(conf_port CENDORYX_CENTRAL_LISTEN_ADDR)"
    OLD_PROXY_IP="$(remembered_proxy)"; PROXY_IP=""; PORT=""
    [ -z "$OLD_PROXY_IP" ] || firewall 2>/dev/null || true
    as_pg psql -qc "DROP DATABASE IF EXISTS $DB WITH (FORCE)" || warn "could not drop the database $DB; drop it by hand"
    as_pg psql -qc "DROP ROLE IF EXISTS $DB_ROLE" || warn "could not drop the role $DB_ROLE"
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
  backup) do_backup ;;
  restore) do_restore ;;
  uninstall) do_uninstall ;;
esac
