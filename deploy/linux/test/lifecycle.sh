#!/usr/bin/env bash
# Installer lifecycle check inside the systemd test container (pilot plan Task 7). Expects an
# installation that has finished the setup wizard (one admin, one issued token) and the
# unpacked packages /root/cendoryx-0.2.0-pilot2-linux-amd64 and /root/cendoryx-broken-linux-amd64.
set -u
fails=0
check() { if [ "$2" = "$3" ]; then echo "ok   $1 = $2"; else echo "FAIL $1 = $2 (want $3)"; fails=$((fails + 1)); fi; }
q() { runuser -u postgres -- psql -d cendoryx -tAc "$1" 2>/dev/null; }
ready() { curl -fsS http://127.0.0.1:8080/readyz >/dev/null 2>&1 && echo yes || echo no; }
pin() { journalctl -u cendoryx --no-pager -o cat | sed -n 's/.*managed certificates ready.*pin="\([^"]*\)".*/\1/p' | tail -1; }
facts() { echo "$(q 'select count(*) from admin_user')/$(q 'select count(*) from enrollment_token')/$(sha256sum /var/lib/cendoryx/pki/agent-server-ca.pem | cut -c1-16)/$(sha256sum /etc/cendoryx/cendoryx.conf | cut -c1-16)"; }

before="$(facts)"
pin_before="$(pin)"
echo "facts before (admins/tokens/ca/conf): $before"
check "admin and token exist" "$(q 'select count(*) from admin_user')" 1

# --- upgrade: backup first, data kept, previous binary kept -----------------------------
cd /root/cendoryx-0.2.0-pilot2-linux-amd64
bash install.sh upgrade >/root/upgrade.log 2>&1
check "upgrade exit" "$?" 0
check "ready after upgrade" "$(ready)" yes
check "data kept by the upgrade" "$(facts)" "$before"
check "a pre-upgrade backup exists" "$(ls /var/lib/cendoryx/backups/cendoryx-pre-upgrade-*.tar.gz 2>/dev/null | wc -l | tr -d ' ')" 1
check "the previous binary is kept" "$(test -x /opt/cendoryx/bin/cendoryx.old && echo yes)" yes
check "setup stays closed" "$(curl -fsS http://127.0.0.1:8080/v1/setup)" '{"required":false}'

# --- a broken upgrade rolls back -------------------------------------------------------
cd /root/cendoryx-broken-linux-amd64
bash install.sh upgrade >/root/upgrade-broken.log 2>&1
check "broken upgrade exits non-zero" "$([ $? -ne 0 ] && echo yes)" yes
check "rolled back and ready" "$(ready)" yes
check "the running binary is a real one again" "$(head -c 4 /opt/cendoryx/bin/cendoryx | od -An -c | tr -d ' ')" '177ELF'
check "data kept through the rollback" "$(facts)" "$before"
grep -q "rolled back to the previous binaries" /root/upgrade-broken.log && echo "ok   rollback message logged" || { echo "FAIL rollback message"; fails=$((fails + 1)); }

# --- uninstall keeps data; reinstall picks it up --------------------------------------------
cd /root/cendoryx-0.2.0-pilot2-linux-amd64
bash install.sh uninstall --unattended >/root/uninstall.log 2>&1
check "service gone after uninstall" "$(systemctl is-active cendoryx 2>/dev/null)" inactive
check "data dir kept" "$(test -f /var/lib/cendoryx/pki/agent-server-ca.pem && echo yes)" yes
check "database kept" "$(q 'select count(*) from admin_user')" 1
bash install.sh --unattended >/root/reinstall.log 2>&1
check "reinstall ready" "$(ready)" yes
check "reinstall reuses everything" "$(facts)" "$before"
check "reinstall asks for no setup" "$(curl -fsS http://127.0.0.1:8080/v1/setup)" '{"required":false}'

# --- restore on a wiped machine gives the same CA and data ----------------------------------
backup="$(ls -t /var/lib/cendoryx/backups/cendoryx-pre-upgrade-*.tar.gz | head -1)"
cp "$backup" /root/restore-me.tar.gz
bash install.sh uninstall --purge --unattended >/root/purge.log 2>&1
check "purged" "$(test -e /var/lib/cendoryx && echo present || echo gone)/$(runuser -u postgres -- psql -tAc "select count(*) from pg_database where datname='cendoryx'")" gone/0
bash install.sh restore /root/restore-me.tar.gz >/root/restore.log 2>&1
check "restore exit" "$?" 0
check "ready after restore" "$(ready)" yes
check "restore brings back the same admins, tokens, CA and bootstrap file" "$(facts)" "$before"
check "the restored server logs the same pin as before" "$(pin)" "$pin_before"
check "the restored listener serves the CA behind that pin" "$(echo | openssl s_client -connect 127.0.0.1:8443 -showcerts 2>/dev/null | awk '/BEGIN CERT/{n++} n==2' | openssl x509 -pubkey -noout 2>/dev/null | openssl pkey -pubin -outform der 2>/dev/null | openssl dgst -sha256 -binary | base64)" "$pin_before"
check "setup stays closed after restore" "$(curl -fsS http://127.0.0.1:8080/v1/setup)" '{"required":false}'
check "retention timer active" "$(systemctl is-active cendoryx-retention.timer)" active
systemctl start cendoryx-retention.service
check "retention job runs" "$(systemctl show -p Result --value cendoryx-retention.service)" success
echo "failures: $fails"
exit $fails
