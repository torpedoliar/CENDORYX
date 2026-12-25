#!/usr/bin/env bash
# Runs the real Linux installer on a DISPOSABLE systemd machine (a CI runner or the container
# in this folder) and checks its migrate() path: fresh install, upgrade, the dashboard's backup,
# repair of an install that lost its grants, a failing migration, and that no database
# password reaches an argument list, the installer output, or the PostgreSQL server log. It
# installs and purges Cendoryx.
#
#   sudo bash install-migrate.sh /path/to/unpacked/package
set -u
PKG="${1:?usage: $0 <package dir>}"
[ "$(id -u)" -eq 0 ] || { echo "run as root" >&2; exit 2; }
[ ! -e /etc/cendoryx ] || { echo "refusing: this machine already has Cendoryx" >&2; exit 2; }
CONF=/etc/cendoryx/cendoryx.conf
LOG="$(mktemp -d)"
fails=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fails=$((fails + 1)); }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1: got '$2', want '$3'"; fi; }
q() { (cd / && runuser -u postgres -- /usr/bin/psql -d cendoryx -tAc "$1"); }
ready() {
  for _ in $(seq 1 20); do curl -fsS http://127.0.0.1:8080/readyz >/dev/null 2>&1 && { echo yes; return; }; sleep 1; done
  echo no
}
# installer NAME args...: runs install.sh of $PKG, keeps its output, returns its exit code.
installer() {
  local name="$1"; shift
  (cd "$PKG" && bash install.sh "$@" </dev/null) >"$LOG/$name.log" 2>&1
  local rc=$?
  [ "$rc" -eq 0 ] || tail -n 15 "$LOG/$name.log" | sed 's/^/     | /'
  return "$rc"
}

# Every runuser and psql argument list is recorded, as `ps` would show it.
mkdir -p /run/cdx-argv && chmod 0777 /run/cdx-argv
: >/run/cdx-argv/log && chmod 0666 /run/cdx-argv/log
shim() { # shim PATH REAL
  printf '#!/bin/sh\necho "%s $*" >>/run/cdx-argv/log\nexec %s "$@"\n' "$(basename "$1")" "$2" >"$1"
  chmod 0755 "$1"
}
trap 'rm -f /usr/local/sbin/runuser /usr/local/bin/psql' EXIT
shim /usr/local/sbin/runuser "$(command -v runuser)"

installer fresh --unattended
check "fresh install exit" "$?" 0
check "fresh install is ready" "$(ready)" yes
check "the API role reads instance_settings" "$(q "select has_table_privilege('cendoryx_app','public.instance_settings','SELECT')")" t

# A password statement that fails must not leave the password in the server log. passwordcheck
# (part of PostgreSQL), loaded for migrate.sh's sessions only, refuses a short password.
refused() { # refused APP_PASSWORD BACKUP_PASSWORD
  (cd / && PGOPTIONS='-c session_preload_libraries=passwordcheck' PGDATABASE=cendoryx \
    CENDORYX_APP_DB_PASSWORD="$1" CENDORYX_BACKUP_DB_PASSWORD="$2" \
    CENDORYX_MIGRATIONS_DIR=/opt/cendoryx/share/migrations CENDORYX_APP_ROLE_SQL=/opt/cendoryx/share/app-role.sql \
    runuser -u postgres -- bash /opt/cendoryx/share/migrate.sh) >"$LOG/refused.out" 2>&1
  echo "$?/$(grep -c 'password is too short' "$LOG/refused.out")/$(cat "$LOG/refused.out" /var/log/postgresql/*.log | grep -cF "Zq7kX")"
}
kept="$(sed -n 's|^CENDORYX_BACKUP_DATABASE_URL=postgres://cendoryx_backup:\([^@]*\)@.*|\1|p' "$CONF")"
check "a refused backup role password: failed/reported/leaked" "$(refused 'Long-enough-app-1' "Zq7kX")" 3/1/0
check "a refused API role password: failed/reported/leaked" "$(refused "Zq7kX" "$kept")" 3/1/0
check "the server log records errors at all" "$(grep -q 'password is too short' /var/log/postgresql/*.log && echo yes)" yes

# The dashboard's own "back up now": setup wizard, sign-in, POST /v1/instance/backups/run.
jar="$LOG/cookies"
pw='Uji-pasang-9f2Kq!xz7'
api() { curl -sS -c "$jar" -b "$jar" -H 'Origin: http://127.0.0.1:8080' -H 'Content-Type: application/json' "$@"; }
dashboard_backup() {
  api -o /dev/null -d "{\"email\":\"admin@example.test\",\"password\":\"$pw\"}" http://127.0.0.1:8080/v1/auth/login
  api -X POST http://127.0.0.1:8080/v1/instance/backups/run | grep -o '"status":"[a-z_]*"' | head -1
}
code="$(cat /var/lib/cendoryx/setup-code.txt 2>/dev/null)"
check "setup wizard" "$(api -o "$LOG/setup.json" -w '%{http_code}' -d "{\"code\":\"$code\",\"organization\":\"Uji\",\"site_name\":\"Pusat\",\"time_zone\":\"Asia/Jakarta\",\"group_name\":\"Armada\",\"admin_name\":\"Admin\",\"admin_email\":\"admin@example.test\",\"password\":\"$pw\"}" http://127.0.0.1:8080/v1/setup/complete)" 201
check "dashboard backup" "$(dashboard_backup)" '"status":"succeeded"'

# What the broken 0.3.0/0.4.0 installers left behind: no grants for the API role, and a
# backup role whose password does not match the bootstrap file. Running install again repairs.
q "REVOKE ALL ON ALL TABLES IN SCHEMA public FROM cendoryx_app; REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM cendoryx_app; ALTER ROLE cendoryx_backup PASSWORD 'someone-else'" >/dev/null
systemctl restart cendoryx
check "the damaged install is not ready" "$(ready)" no
shim /usr/local/bin/psql /usr/bin/psql
installer repair --unattended
check "re-running install repairs it: exit" "$?" 0
check "re-running install repairs it: ready" "$(ready)" yes
check "dashboard backup after the repair" "$(dashboard_backup)" '"status":"succeeded"'

# An installation without the backup URL line gets one that works.
sed -i '/^CENDORYX_BACKUP_DATABASE_URL=/d' "$CONF"
installer upgrade upgrade
check "upgrade exit" "$?" 0
check "upgrade keeps the listen ports" "$(grep -c -e '^CENDORYX_LISTEN_ADDR=0.0.0.0:8080$' -e '^CENDORYX_AGENT_LISTEN_ADDR=0.0.0.0:8443$' "$CONF")" 2
check "upgrade writes the backup URL once" "$(grep -c '^CENDORYX_BACKUP_DATABASE_URL=' "$CONF")" 1
check "dashboard backup after the upgrade" "$(dashboard_backup)" '"status":"succeeded"'

# A backup URL without a password (trust/.pgpass) must end up matching the role.
sed -i 's|^\(CENDORYX_BACKUP_DATABASE_URL=postgres://cendoryx_backup\):[^@]*@|\1@|' "$CONF"
installer nopassword --unattended
check "backup URL without a password: exit" "$?" 0
check "it carries a password again" "$(grep -c '^CENDORYX_BACKUP_DATABASE_URL=postgres://cendoryx_backup:[^@]*@' "$CONF")" 1
check "dashboard backup with it" "$(dashboard_backup)" '"status":"succeeded"'

# A migration that fails must stop the installer and say so.
broken="$LOG/broken"
cp -a "$PKG" "$broken"
echo 'SELECT * FROM cendoryx_no_such_table;' >"$broken/migrations/9999_broken.sql"
echo newer >>"$broken/cendoryx-updater"   # still runs, but tells the two updaters apart
good="$PKG"; PKG="$broken"
installer broken-upgrade upgrade
check "upgrade with a failing migration exits 1" "$?" 1
check "upgrade says the migration failed" "$(grep -c 'database migration failed (see' "$LOG/broken-upgrade.log")" 1
check "the previous version is running again" "$(ready)" yes
check "the previous updater is back" "$(sha256sum /opt/cendoryx/bin/cendoryx-updater | cut -c1-64)" "$(sha256sum "$good/cendoryx-updater" | cut -c1-64)"
check "the updater service runs" "$(systemctl is-active cendoryx-updater)" active
installer broken-install --unattended
check "install with a failing migration exits 1" "$?" 1
check "install says the migration failed" "$(grep -c 'database migration failed (see' "$LOG/broken-install.log")" 1
check "install stops at the migration" "$(grep -c 'Cendoryx is running' "$LOG/broken-install.log")" 0
PKG="$good"

installer purge-no-tty uninstall --purge
check "purge without a terminal exits 1" "$?" 1
check "purge without a terminal says why" "$(grep -c 'no terminal' "$LOG/purge-no-tty.log")" 1
check "purge without a terminal removes nothing" "$(systemctl is-active cendoryx)/$(test -x /opt/cendoryx/bin/cendoryx && echo kept)" active/kept

leaks=0
for secret in $(sed -n 's|^CENDORYX[A-Z_]*DATABASE_URL=postgres://[a-z_]*:\([^@]*\)@.*|\1|p' "$CONF" /etc/cendoryx/updater.conf | sort -u); do
  grep -qF -- "$secret" /run/cdx-argv/log && { leaks=$((leaks + 1)); grep -F -- "$secret" /run/cdx-argv/log | head -3 | sed "s|$secret|<password>|g; s/^/     | /"; }
  grep -qF -- "$secret" "$LOG"/*.log && leaks=$((leaks + 1))
done
check "argument lists were recorded" "$(grep -c '^psql ' /run/cdx-argv/log | sed 's/^[1-9][0-9]*$/some/')" some
check "no database password in argument lists or installer output" "$leaks" 0

installer purge uninstall --purge --unattended
check "purge exit" "$?" 0
echo "failures: $fails"
[ "$fails" -eq 0 ]
