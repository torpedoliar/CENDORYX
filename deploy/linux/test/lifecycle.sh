#!/usr/bin/env bash
# Installer lifecycle check inside the systemd test container (pilot plan Task 7, ports from
# Task 8's installer decision). deploy/linux/test/run.ps1 prepares everything and runs it:
# an installation on non-default ports that has finished the setup wizard (one admin, one
# issued token), the unpacked packages, and a port held by another program.
#
#   DASH=9080 AGENT=9443 DASH2=9180 BUSY=9555 PROXY=172.17.0.1 \
#   PKG_B=/root/cendoryx-0.2.0-pilot2-linux-amd64 PKG_BROKEN=/root/cendoryx-broken-linux-amd64 \
#   bash lifecycle.sh
set -u
: "${DASH:?}" "${AGENT:?}" "${DASH2:?}" "${BUSY:?}" "${PROXY:?}" "${PKG_B:?}" "${PKG_BROKEN:?}"
fails=0
check() { if [ "$2" = "$3" ]; then echo "ok   $1 = $2"; else echo "FAIL $1 = $2 (want $3)"; fails=$((fails + 1)); fi; }
q() { runuser -u postgres -- psql -d cendoryx -tAc "$1" 2>/dev/null; }
port() { sed -n "s/^$1=.*:\([0-9]*\)\$/\1/p" /etc/cendoryx/cendoryx.conf; }
ready() { curl -fsS "http://127.0.0.1:$(port CENDORYX_LISTEN_ADDR)/readyz" >/dev/null 2>&1 && echo yes || echo no; }
setup_state() { curl -fsS "http://127.0.0.1:$(port CENDORYX_LISTEN_ADDR)/v1/setup"; }
ports() { echo "$(port CENDORYX_LISTEN_ADDR)/$(port CENDORYX_AGENT_LISTEN_ADDR)"; }
# The ufw rules this installer made, as "port from" pairs, sorted.
rules() { ufw status | awk '$2 == "ALLOW" { sub("/tcp", "", $1); print $1 " " $3 }' | sort -n | tr '\n' ',' | sed 's/,$//'; }
pin() { journalctl -u cendoryx --no-pager -o cat | sed -n 's/.*managed certificates ready.*pin="\([^"]*\)".*/\1/p' | tail -1; }
# facts leaves the bootstrap file's listener lines out: the reinstall below moves a port on
# purpose. Everything else in it (database URL, master key) must stay the same.
facts() { echo "$(q 'select count(*) from admin_user')/$(q 'select count(*) from enrollment_token')/$(sha256sum /var/lib/cendoryx/pki/agent-server-ca.pem | cut -c1-16)/$(grep -v LISTEN_ADDR /etc/cendoryx/cendoryx.conf | sha256sum | cut -c1-16)"; }

before="$(facts)"
pin_before="$(pin)"
# --- --dashboard-https is a flag without a value ------------------------------------------
# The argument-parsing block is copied out of the real install.sh, so a stray `shift` there
# shows up here. A value-taking flag would swallow the next option and exit non-zero.
{
  printf '%s\n' 'set -euo pipefail'   # the shift that eats the next option must abort, as in install.sh
  printf '%s\n' 'MODE=install; UNATTENDED=0; PURGE=0; PROXY_IP=""; DASHBOARD_HTTPS=""; DASHBOARD_PORT=""; AGENT_PORT=""; RESTORE_FILE=""; PASSPHRASE=""'
  printf '%s\n' 'die() { echo "die: $*" >&2; exit 1; }' 'usage() { exit 2; }'
  # Extract the parser from the package's install.sh, not the caller's cwd.
  sed -n '/^while \[ \$# -gt 0 \]/,/^done$/p' "$PKG_B/install.sh"
  printf '%s\n' 'printf "%s/%s\n" "${DASHBOARD_HTTPS:-0}" "${AGENT_PORT:-0}"'
} >/root/parse.sh
check "--dashboard-https alone" "$(bash /root/parse.sh --dashboard-https 2>&1)" "1/0"
check "--dashboard-https before --agent-port" "$(bash /root/parse.sh --dashboard-https --agent-port 9443 2>&1)" "1/9443"
check "--dashboard-https after --agent-port" "$(bash /root/parse.sh --agent-port 9443 --dashboard-https 2>&1)" "1/9443"
echo "facts before (admins/tokens/ca/conf): $before"
check "admin and token exist" "$(q 'select count(*) from admin_user')" 1
check "installed on the chosen ports" "$(ports)" "$DASH/$AGENT"
check "firewall: both chosen ports from the proxy only" "$(rules)" "$DASH $PROXY,$AGENT $PROXY"
check "the proxy address is remembered" "$(sed -n 's/^PROXY_IP=//p' /etc/cendoryx/installer.conf)" "$PROXY"

# --- upgrade without network options: everything kept ------------------------------------
cd "$PKG_B"
bash install.sh upgrade >/root/upgrade.log 2>&1
check "upgrade exit" "$?" 0
check "ready after upgrade" "$(ready)" yes
check "data kept by the upgrade" "$(facts)" "$before"
check "ports kept by the upgrade" "$(ports)" "$DASH/$AGENT"
check "firewall kept by the upgrade" "$(rules)" "$DASH $PROXY,$AGENT $PROXY"
check "a pre-upgrade backup exists" "$(ls /var/lib/cendoryx/backups/cendoryx-pre-upgrade-*.tar.gz 2>/dev/null | wc -l | tr -d ' ')" 1

# The in-app backup must be able to read every table (pg_dump takes ACCESS SHARE locks).
# Regression guard for the 0.2.6 "permission denied for schema cendoryx_deploy" blocker.
line="$(grep '^CENDORYX_BACKUP_DATABASE_URL=' /etc/cendoryx/cendoryx.conf | tail -1)"
rest="${line#*://}"; cred="${rest%%@*}"; bk_user="${cred%%:*}"; bk_pass="${cred#*:}"
path_part="${rest#*@}"; db_part="${path_part#*/}"; db_name="${db_part%%\?*}"
check "bootstrap file carries a backup role" "$bk_user" "cendoryx_backup"
PGPASSWORD="$bk_pass" pg_dump -h 127.0.0.1 -U "$bk_user" -d "${db_name:-cendoryx}" -Fc -f /root/inapp.dump 2>/root/inapp.err && dump_rc=0 || dump_rc=$?
check "backup role can dump the whole database" "$dump_rc" 0
dep_entries="$(pg_restore -l /root/inapp.dump 2>/dev/null | grep -c 'cendoryx_deploy')"
check "backup dump includes deploy bookkeeping tables" "$([ "${dep_entries:-0}" -ge 2 ] && echo yes || echo no)" yes
ok_tables="$(runuser -u postgres -- psql -tA -d cendoryx -c "select has_table_privilege('cendoryx_backup','public.app_release','SELECT')")"
check "backup role can read app_release" "$ok_tables" "t"
if [ "$dump_rc" -ne 0 ]; then tail -3 /root/inapp.err; fi
check "the previous binary is kept" "$(test -x /opt/cendoryx/bin/cendoryx.old && echo yes)" yes
check "setup stays closed" "$(setup_state)" '{"required":false}'

# --- a broken upgrade rolls back -------------------------------------------------------
cd "$PKG_BROKEN"
bash install.sh upgrade >/root/upgrade-broken.log 2>&1
check "broken upgrade exits non-zero" "$([ $? -ne 0 ] && echo yes)" yes
check "rolled back and ready" "$(ready)" yes
check "the running binary is a real one again" "$(head -c 4 /opt/cendoryx/bin/cendoryx | od -An -c | tr -d ' ')" '177ELF'
check "data kept through the rollback" "$(facts)" "$before"
grep -q "rolled back to the previous binaries" /root/upgrade-broken.log && echo "ok   rollback message logged" || { echo "FAIL rollback message"; fails=$((fails + 1)); }

# --- a port another program holds is refused; nothing changes -------------------------------
cd "$PKG_B"
bash install.sh --unattended --agent-port "$BUSY" >/root/busy.log 2>&1
check "install on a taken port exits non-zero" "$([ $? -ne 0 ] && echo yes)" yes
grep -q "device port $BUSY is already used by another program (free: [0-9]*)" /root/busy.log && echo "ok   the message names the taken port and a free one" || { echo "FAIL taken-port message: $(tail -2 /root/busy.log)"; fails=$((fails + 1)); }
check "still ready on the old ports after the refusal" "$(ready)/$(ports)" "yes/$DASH/$AGENT"

# --- uninstall keeps data; reinstall picks it up, on a new dashboard port -------------------
bash install.sh uninstall --unattended >/root/uninstall.log 2>&1
check "service gone after uninstall" "$(systemctl is-active cendoryx 2>/dev/null)" inactive
check "data dir kept" "$(test -f /var/lib/cendoryx/pki/agent-server-ca.pem && echo yes)" yes
check "database kept" "$(q 'select count(*) from admin_user')" 1
bash install.sh --unattended --dashboard-port "$DASH2" >/root/reinstall.log 2>&1
check "reinstall exit" "$?" 0
check "reinstall ready on the new dashboard port" "$(ready)/$(ports)" "yes/$DASH2/$AGENT"
check "firewall follows: new port allowed, old rule gone, proxy remembered" "$(rules)" "$DASH2 $PROXY,$AGENT $PROXY"
check "reinstall reuses everything else" "$(facts)" "$before"
check "reinstall asks for no setup" "$(setup_state)" '{"required":false}'

# --- restore on a wiped machine gives the same CA, data and ports ---------------------------
backup="$(ls -t /var/lib/cendoryx/backups/cendoryx-pre-upgrade-*.tar.gz | head -1)"
cp "$backup" /root/restore-me.tar.gz
bash install.sh uninstall --purge --unattended >/root/purge.log 2>&1
check "purged" "$(test -e /var/lib/cendoryx && echo present || echo gone)/$(test -e /etc/cendoryx && echo present || echo gone)/$(runuser -u postgres -- psql -tAc "select count(*) from pg_database where datname='cendoryx'")" gone/gone/0
check "purge removed the firewall rules it made" "$(rules)" ""
bash install.sh restore /root/restore-me.tar.gz --unattended --proxy-ip "$PROXY" >/root/restore.log 2>&1
check "restore exit" "$?" 0
check "restore brings back the backed-up ports" "$(ready)/$(ports)" "yes/$DASH/$AGENT"
check "restore brings back the same admins, tokens, CA and bootstrap file" "$(facts)" "$before"
check "the restored server logs the same pin as before" "$(pin)" "$pin_before"
check "the restored listener serves the CA behind that pin" "$(echo | openssl s_client -connect "127.0.0.1:$AGENT" -showcerts 2>/dev/null | awk '/BEGIN CERT/{n++} n==2' | openssl x509 -pubkey -noout 2>/dev/null | openssl pkey -pubin -outform der 2>/dev/null | openssl dgst -sha256 -binary | base64)" "$pin_before"
check "setup stays closed after restore" "$(setup_state)" '{"required":false}'
check "firewall after restore" "$(rules)" "$DASH $PROXY,$AGENT $PROXY"
check "retention timer active" "$(systemctl is-active cendoryx-retention.timer)" active
systemctl start cendoryx-retention.service
check "retention job runs" "$(systemctl show -p Result --value cendoryx-retention.service)" success
echo "failures: $fails"
exit $fails
