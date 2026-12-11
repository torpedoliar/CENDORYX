#!/usr/bin/env bash
# License Server installer lifecycle check inside the systemd test container (PR-A2b).
# Covers LIN-01..LIN-09.
#
#   PORT=18800 BUSY=18855 PROXY=172.17.0.1 PKG_A=... PKG_B=... PKG_BROKEN=... bash lifecycle-license-server.sh
set -u
: "${PORT:?}" "${BUSY:?}" "${PROXY:?}" "${PKG_A:?}" "${PKG_B:?}" "${PKG_BROKEN:?}"

fails=0
check() { if [ "$2" = "$3" ]; then echo "ok   $1 = $2"; else echo "FAIL $1 = $2 (want $3)"; fails=$((fails + 1)); fi; }
check_true() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; fails=$((fails + 1)); fi; }

q() { runuser -u postgres -- psql -d cendoryx_central -tAc "$1" 2>/dev/null; }
conf_port() { sed -n "s/^$1=.*:\([0-9]*\)\$/\1/p" /etc/cendoryx-license-server/license-server.conf; }
ready() { curl -fsS "http://127.0.0.1:$(conf_port CENDORYX_CENTRAL_LISTEN_ADDR)/readyz" >/dev/null 2>&1 && echo yes || echo no; }
rules() { ufw status | awk '$2 == "ALLOW" { sub("/tcp", "", $1); print $1 " " $3 }' | sort -n | tr '\n' ',' | sed 's/,$//'; }
facts() {
  echo "$(q 'select count(*) from cendoryx_deploy.applied_migration')/$(q 'select count(*) from license_setup_state where code_hash is not null')/$(q 'select public_key from license_authority_key where active = true')/$(grep -v LISTEN_ADDR /etc/cendoryx-license-server/license-server.conf | sha256sum | cut -c1-16)"
}

before="$(facts)"
echo "facts before: $before"

# Plant synthetic data file and excluded release/setup files for archive checks.
mkdir -p /var/lib/cendoryx-license-server/releases /var/lib/cendoryx-license-server/data/releases
printf 'keep-data' >/var/lib/cendoryx-license-server/keep-me.txt
printf 'rel-artifact' >/var/lib/cendoryx-license-server/releases/rel.bin
printf 'nested-rel-artifact' >/var/lib/cendoryx-license-server/data/releases/nested.bin
chown -R cendoryx-license:cendoryx-license /var/lib/cendoryx-license-server/keep-me.txt /var/lib/cendoryx-license-server/releases /var/lib/cendoryx-license-server/data

# --- LIN-01: backup rejects missing passphrase and --passphrase in argv ---
cd "$PKG_A"
bk_empty_out="$(bash install-license-server.sh backup --unattended 2>&1)"
rc=$?
check_true "LIN-01 backup without passphrase exits non-zero" "[ $rc -ne 0 ]"
check "LIN-01 no backup created on failure" "$(ls /var/lib/cendoryx-license-server/backups/*.tar.gz 2>/dev/null | wc -l | tr -d ' ')" 0

argv_probe="fixture-argv-probe-$$"
bk_argv_out="$(bash install-license-server.sh backup --passphrase "$argv_probe" 2>&1)"
bk_argv_rc=$?
check_true "LIN-01 backup --passphrase rejected" "[ $bk_argv_rc -ne 0 ]"
check_true "LIN-01 probe absent from output" "! printf '%s' \"\$bk_argv_out\" | grep -Fq \"$argv_probe\""

# --- LIN-02: backup via env, --passphrase-file (0600 vs 0644), --passphrase-stdin ---
pass_file=/root/ls-pass.txt
printf '%s\n' "lin02-passphrase-123" >"$pass_file"
chmod 0644 "$pass_file"
bash install-license-server.sh backup --passphrase-file "$pass_file" >/root/lin02-loose.log 2>&1
rc=$?
check_true "LIN-02 loose permission --passphrase-file (0644) rejected" "[ $rc -ne 0 ]"
chmod 0600 "$pass_file"

CENDORYX_BACKUP_PASSPHRASE="lin02-passphrase-123" bash install-license-server.sh backup --unattended >/root/lin02-env.log 2>&1
check "LIN-02 backup via env exit" "$?" 0
bk_env="$(ls -t /var/lib/cendoryx-license-server/backups/cendoryx-license-manual-*.tar.gz | head -1)"
check "LIN-02 backup archive mode 0600" "$(stat -c '%a' "$bk_env")" 600
check_true "LIN-02 archive has db.dump and license-server.conf.enc" "tar -tzf '$bk_env' | grep -qx 'db.dump' && tar -tzf '$bk_env' | grep -qx 'license-server.conf.enc'"
check_true "LIN-02 archive omits plaintext license-server.conf" "! tar -tzf '$bk_env' | grep -qx 'license-server.conf'"

sleep 1
bash install-license-server.sh backup --passphrase-file "$pass_file" >/root/lin02-file.log 2>&1
check "LIN-02 backup via --passphrase-file exit" "$?" 0
bk_file="$(ls -t /var/lib/cendoryx-license-server/backups/cendoryx-license-manual-*.tar.gz | head -1)"
mkdir -p /root/lin02-check
tar -C /root/lin02-check -xzf "$bk_file" data.tar.gz
check_true "LIN-02 data.tar.gz includes keep-me.txt" "tar -tzf /root/lin02-check/data.tar.gz | grep -q 'keep-me.txt'"
check_true "LIN-02 data.tar.gz excludes setup-code.txt" "! tar -tzf /root/lin02-check/data.tar.gz | grep -q 'setup-code.txt'"
check_true "LIN-02 data.tar.gz excludes releases/" "! tar -tzf /root/lin02-check/data.tar.gz | grep -q 'releases'"
check_true "LIN-02 active releases/rel.bin preserved on disk" "test -f /var/lib/cendoryx-license-server/releases/rel.bin"
check_true "LIN-02 active data/releases/nested.bin preserved on disk" "test -f /var/lib/cendoryx-license-server/data/releases/nested.bin"
rm -rf /root/lin02-check

sleep 1
printf '%s\n' "lin02-passphrase-123" | bash install-license-server.sh backup --passphrase-stdin >/root/lin02-stdin.log 2>&1
check "LIN-02 backup via --passphrase-stdin exit" "$?" 0
cp "$bk_file" /root/a2-backup.tar.gz

# --- LIN-03: unattended upgrade N+1 -> N+2 creates local snapshot without plaintext conf ---
cd "$PKG_B"
bash install-license-server.sh upgrade --unattended >/root/lin03-upgrade.log 2>&1
check "LIN-03 upgrade exit" "$?" 0
check "LIN-03 ready after upgrade" "$(ready)" yes
check "LIN-03 facts kept" "$(facts)" "$before"
check "LIN-03 firewall kept" "$(rules)" "$PORT $PROXY"
snap="$(ls -t /var/lib/cendoryx-license-server/snapshots/cendoryx-license-pre-upgrade-*.local.tar.gz | head -1)"
check "LIN-03 snapshot dir mode 0700" "$(stat -c '%a' /var/lib/cendoryx-license-server/snapshots)" 700
check "LIN-03 snapshot file mode 0600" "$(stat -c '%a' "$snap")" 600
check "LIN-03 snapshot owner root:root" "$(stat -c '%U:%G' "$snap")" "root:root"
check_true "LIN-03 snapshot has db.dump and snapshot-manifest.json" "tar -tzf '$snap' | grep -qx 'db.dump' && tar -tzf '$snap' | grep -qx 'snapshot-manifest.json'"
check_true "LIN-03 snapshot has NO license-server.conf(.enc)" "! tar -tzf '$snap' | grep -qE '^license-server\.conf(\.enc)?$'"
cp "$snap" /root/local-snap.tar.gz

# --- LIN-04: pre-mutation upgrade failures leave running service untouched ---
pid_before="$(systemctl show -p MainPID --value cendoryx-license-server)"
snap_count_before="$(ls /var/lib/cendoryx-license-server/snapshots/*.local.tar.gz | wc -l | tr -d ' ')"
bash install-license-server.sh upgrade --unattended --port "$BUSY" >/root/lin04-port.log 2>&1
rc=$?
check_true "LIN-04 busy port upgrade rejected" "[ $rc -ne 0 ]"
check "LIN-04 service PID unchanged on busy port failure" "$(systemctl show -p MainPID --value cendoryx-license-server)" "$pid_before"
check "LIN-04 ready after busy port refusal" "$(ready)" yes
check "LIN-04 no snapshot created on busy port failure" "$(ls /var/lib/cendoryx-license-server/snapshots/*.local.tar.gz | wc -l | tr -d ' ')" "$snap_count_before"

# Case (a): PostgreSQL stopped before upgrade -> fail-closed without starting PostgreSQL or mutating installation.
bin_sha_before="$(sha256sum /opt/cendoryx-license-server/bin/cendoryx-license-server | awk '{print $1}')"
conf_sha_before="$(sha256sum /etc/cendoryx-license-server/license-server.conf | awk '{print $1}')"
ver_before="$(cat /opt/cendoryx-license-server/share/VERSION)"
systemctl stop postgresql
pg_stopped_pid="$(systemctl show -p MainPID --value cendoryx-license-server)"
bash install-license-server.sh upgrade --unattended >/root/lin04-pg.log 2>&1
rc=$?
check_true "LIN-04 stopped postgresql upgrade rejected" "[ $rc -ne 0 ]"
check "LIN-04 postgresql remains inactive after rejected upgrade" "$(systemctl is-active postgresql || true)" inactive
check "LIN-04 service PID unchanged on stopped postgresql failure" "$(systemctl show -p MainPID --value cendoryx-license-server)" "$pg_stopped_pid"
check "LIN-04 no snapshot created on stopped postgresql failure" "$(ls /var/lib/cendoryx-license-server/snapshots/*.local.tar.gz | wc -l | tr -d ' ')" "$snap_count_before"
check "LIN-04 binary unchanged after stopped postgresql failure" "$(sha256sum /opt/cendoryx-license-server/bin/cendoryx-license-server | awk '{print $1}')" "$bin_sha_before"
check "LIN-04 conf unchanged after stopped postgresql failure" "$(sha256sum /etc/cendoryx-license-server/license-server.conf | awk '{print $1}')" "$conf_sha_before"
check "LIN-04 VERSION unchanged after stopped postgresql failure" "$(cat /opt/cendoryx-license-server/share/VERSION)" "$ver_before"
systemctl start postgresql
systemctl start cendoryx-license-server
for _ in $(seq 1 20); do [ "$(ready)" = yes ] && break; sleep 1; done
check "LIN-04 ready after pg restored" "$(ready)" yes

# Case (b): PostgreSQL active but pg_dump fails -> upgrade aborts before stopping service or mutating installation.
pid_before_pgdump="$(systemctl show -p MainPID --value cendoryx-license-server)"
cat >/usr/local/bin/pg_dump <<'EOF'
#!/usr/bin/env bash
echo "simulated pg_dump failure" >&2
exit 1
EOF
chmod 0755 /usr/local/bin/pg_dump
bash install-license-server.sh upgrade --unattended >/root/lin04-pgdump.log 2>&1
rc=$?
rm -f /usr/local/bin/pg_dump
check_true "LIN-04 pg_dump failure upgrade rejected" "[ $rc -ne 0 ]"
check "LIN-04 service PID unchanged on pg_dump failure" "$(systemctl show -p MainPID --value cendoryx-license-server)" "$pid_before_pgdump"
check "LIN-04 ready stays yes on pg_dump failure" "$(ready)" yes
check "LIN-04 no snapshot created on pg_dump failure" "$(ls /var/lib/cendoryx-license-server/snapshots/*.local.tar.gz | wc -l | tr -d ' ')" "$snap_count_before"
check "LIN-04 binary unchanged after pg_dump failure" "$(sha256sum /opt/cendoryx-license-server/bin/cendoryx-license-server | awk '{print $1}')" "$bin_sha_before"
check "LIN-04 conf unchanged after pg_dump failure" "$(sha256sum /etc/cendoryx-license-server/license-server.conf | awk '{print $1}')" "$conf_sha_before"
check "LIN-04 VERSION unchanged after pg_dump failure" "$(cat /opt/cendoryx-license-server/share/VERSION)" "$ver_before"

# --- LIN-05: broken upgrade rolls back binaries, migrations, conf, and units ---
cd "$PKG_BROKEN"
bash install-license-server.sh upgrade --unattended >/root/lin05-broken.log 2>&1
rc=$?
check_true "LIN-05 broken upgrade exits non-zero" "[ $rc -ne 0 ]"
check "LIN-05 rolled back and ready" "$(ready)" yes
check "LIN-05 restored real ELF binary" "$(head -c 4 /opt/cendoryx-license-server/bin/cendoryx-license-server | od -An -c | tr -d ' ')" '177ELF'
check "LIN-05 facts preserved after rollback" "$(facts)" "$before"
check_true "LIN-05 rollback message logged" "grep -q 'rolled back to previous binaries' /root/lin05-broken.log"

# --- LIN-06: purge + encrypted A2 restore (wrong passphrase vs right passphrase) ---
cd "$PKG_B"
bash install-license-server.sh uninstall --purge --unattended >/root/lin06-purge.log 2>&1
check "LIN-06 purged" "$(test -e /var/lib/cendoryx-license-server && echo present || echo gone)/$(test -e /etc/cendoryx-license-server && echo present || echo gone)" gone/gone

CENDORYX_BACKUP_PASSPHRASE="wrong-passphrase-123" bash install-license-server.sh restore /root/a2-backup.tar.gz --unattended --proxy-ip "$PROXY" >/root/lin06-wrong.log 2>&1
rc=$?
check_true "LIN-06 wrong passphrase rejected" "[ $rc -ne 0 ]"
check "LIN-06 DB not created on wrong passphrase" "$(runuser -u postgres -- psql -tAc "select count(*) from pg_database where datname='cendoryx_central'")" 0

bash install-license-server.sh restore /root/a2-backup.tar.gz --unattended --proxy-ip "$PROXY" --passphrase-file "$pass_file" >/root/lin06-ok.log 2>&1
check "LIN-06 encrypted restore exit" "$?" 0
check "LIN-06 ready after restore" "$(ready)" yes
check "LIN-06 facts restored" "$(facts)" "$before"
check "LIN-06 port restored" "$(conf_port CENDORYX_CENTRAL_LISTEN_ADDR)" "$PORT"
check "LIN-06 firewall restored" "$(rules)" "$PORT $PROXY"
check_true "LIN-06 keep-me.txt restored" "test -f /var/lib/cendoryx-license-server/keep-me.txt"
check_true "LIN-06 releases/rel.bin not restored" "! test -e /var/lib/cendoryx-license-server/releases/rel.bin"
check_true "LIN-06 data/releases/nested.bin not restored" "! test -e /var/lib/cendoryx-license-server/data/releases/nested.bin"

# Verify restore also skips releases/ and data/releases/ if present in an older backup archive,
# and verify in-place restore (without purge) preserves active release artifacts, nested sub/releases/, and snapshot ownership/mode.
mkdir -p /root/lin06-rel-stage/data/releases /root/lin06-rel-stage/releases
tar -C /root/lin06-rel-stage -xzf /root/a2-backup.tar.gz data.tar.gz
mkdir -p /root/lin06-rel-data
tar -C /root/lin06-rel-data -xzf /root/lin06-rel-stage/data.tar.gz
mkdir -p /root/lin06-rel-data/releases /root/lin06-rel-data/data/releases /root/lin06-rel-data/sub/releases
printf 'stale-release' >/root/lin06-rel-data/releases/stale.bin
printf 'stale-nested' >/root/lin06-rel-data/data/releases/stale-nested.bin
printf 'keep-sub-release' >/root/lin06-rel-data/sub/releases/keep-sub.txt
tar -C /root/lin06-rel-data -czf /root/lin06-rel-stage/data.tar.gz .
tar -C /root/lin06-rel-stage -xzf /root/a2-backup.tar.gz db.dump license-server.conf.enc
tar -C /root/lin06-rel-stage -czf /root/lin06-legacy-rel-backup.tar.gz db.dump license-server.conf.enc data.tar.gz

# Plant active release artifacts in both layouts + stale top-level file + root-owned snapshot file before in-place restore.
mkdir -p /var/lib/cendoryx-license-server/releases /var/lib/cendoryx-license-server/data/releases /var/lib/cendoryx-license-server/snapshots
printf 'active-rel' >/var/lib/cendoryx-license-server/releases/active-rel.bin
printf 'active-nested' >/var/lib/cendoryx-license-server/data/releases/active-nested.bin
printf 'stale-host-file' >/var/lib/cendoryx-license-server/stale-host.txt
chown -R cendoryx-license:cendoryx-license /var/lib/cendoryx-license-server/releases /var/lib/cendoryx-license-server/data
cp /root/local-snap.tar.gz /var/lib/cendoryx-license-server/snapshots/pre.local.tar.gz
chown root:root /var/lib/cendoryx-license-server/snapshots /var/lib/cendoryx-license-server/snapshots/pre.local.tar.gz
chmod 0700 /var/lib/cendoryx-license-server/snapshots
chmod 0600 /var/lib/cendoryx-license-server/snapshots/pre.local.tar.gz
snap_dir_meta_before="$(stat -c '%a:%U:%G' /var/lib/cendoryx-license-server/snapshots)"
snap_file_before="/var/lib/cendoryx-license-server/snapshots/pre.local.tar.gz"
snap_file_meta_before="$(stat -c '%a:%U:%G' "$snap_file_before")"

bash install-license-server.sh restore /root/lin06-legacy-rel-backup.tar.gz --unattended --proxy-ip "$PROXY" --passphrase-file "$pass_file" >/root/lin06-rel-restore.log 2>&1
check "LIN-06 in-place restore with legacy releases in archive exit" "$?" 0
check_true "LIN-06 restore skips releases/ from archive" "! test -e /var/lib/cendoryx-license-server/releases/stale.bin"
check_true "LIN-06 restore skips data/releases/ from archive" "! test -e /var/lib/cendoryx-license-server/data/releases/stale-nested.bin"
check_true "LIN-06 restore keeps keep-me.txt when skipping releases" "test -f /var/lib/cendoryx-license-server/keep-me.txt"
check "LIN-06 in-place restore restores anchored nested sub/releases/keep-sub.txt" "$(cat /var/lib/cendoryx-license-server/sub/releases/keep-sub.txt 2>/dev/null || true)" "keep-sub-release"
check_true "LIN-06 in-place restore cleans stale non-release host file" "! test -e /var/lib/cendoryx-license-server/stale-host.txt"
check "LIN-06 in-place restore preserves active releases/active-rel.bin" "$(cat /var/lib/cendoryx-license-server/releases/active-rel.bin 2>/dev/null || true)" "active-rel"
check "LIN-06 in-place restore preserves active data/releases/active-nested.bin" "$(cat /var/lib/cendoryx-license-server/data/releases/active-nested.bin 2>/dev/null || true)" "active-nested"
check "LIN-06 in-place restore preserves snapshot dir mode/owner" "$(stat -c '%a:%U:%G' /var/lib/cendoryx-license-server/snapshots)" "700:root:root"
check "LIN-06 in-place restore preserves snapshot file mode/owner" "$(stat -c '%a:%U:%G' "$snap_file_before")" "600:root:root"
check "LIN-06 snapshot file metadata matched before" "$(stat -c '%a:%U:%G' "$snap_file_before")" "$snap_file_meta_before"
check "LIN-06 snapshot dir metadata matched before" "$(stat -c '%a:%U:%G' /var/lib/cendoryx-license-server/snapshots)" "$snap_dir_meta_before"
rm -rf /root/lin06-rel-stage /root/lin06-rel-data /root/lin06-legacy-rel-backup.tar.gz

# --- LIN-07: synthetic legacy plaintext archive & ambiguous archive ---
mkdir -p /root/lin07-stage
tar -C /root/lin07-stage -xzf /root/a2-backup.tar.gz
cp /etc/cendoryx-license-server/license-server.conf /root/lin07-stage/license-server.conf
tar -C /root/lin07-stage -czf /root/ambiguous.tar.gz db.dump license-server.conf license-server.conf.enc data.tar.gz
tar -C /root/lin07-stage -czf /root/legacy.tar.gz db.dump license-server.conf data.tar.gz
rm -rf /root/lin07-stage

bash install-license-server.sh restore /root/ambiguous.tar.gz --unattended --proxy-ip "$PROXY" >/root/lin07-ambig.log 2>&1
rc=$?
check_true "LIN-07 ambiguous archive rejected" "[ $rc -ne 0 ]"
check "LIN-07 facts untouched after ambiguous refusal" "$(facts)" "$before"

bash install-license-server.sh restore /root/legacy.tar.gz --unattended --proxy-ip "$PROXY" --reject-legacy-plaintext >/root/lin07-reject.log 2>&1
rc=$?
check_true "LIN-07 --reject-legacy-plaintext rejects legacy archive" "[ $rc -ne 0 ]"

bash install-license-server.sh restore /root/legacy.tar.gz --unattended --proxy-ip "$PROXY" >/root/lin07-legacy.log 2>&1
check "LIN-07 legacy restore exit" "$?" 0
check "LIN-07 ready after legacy restore" "$(ready)" yes
check "LIN-07 facts restored from legacy" "$(facts)" "$before"
check_true "LIN-07 legacy warning logged" "grep -q 'LEGACY PLAINTEXT BACKUP' /root/lin07-legacy.log"

# --- LIN-08: local snapshot rejected on purged host vs accepted with --use-local-conf on same host ---
bash install-license-server.sh uninstall --purge --unattended >/root/lin08-purge.log 2>&1
bash install-license-server.sh restore /root/local-snap.tar.gz --unattended --use-local-conf --proxy-ip "$PROXY" >/root/lin08-empty.log 2>&1
rc=$?
check_true "LIN-08 local snapshot rejected on purged host" "[ $rc -ne 0 ]"
check "LIN-08 DB not created on purged host" "$(runuser -u postgres -- psql -tAc "select count(*) from pg_database where datname='cendoryx_central'")" 0

# Re-restore A2 backup so host has existing $CONF, then test without and with --use-local-conf.
bash install-license-server.sh restore /root/a2-backup.tar.gz --unattended --proxy-ip "$PROXY" --passphrase-file "$pass_file" >/root/lin08-reseed.log 2>&1
check "LIN-08 reseed ready" "$(ready)" yes

bash install-license-server.sh restore /root/local-snap.tar.gz --unattended --proxy-ip "$PROXY" >/root/lin08-noflag.log 2>&1
rc=$?
check_true "LIN-08 local snapshot rejected without --use-local-conf" "[ $rc -ne 0 ]"

runuser -u postgres -- psql -d cendoryx_central -qc "DELETE FROM license_authority_key"
bash install-license-server.sh restore /root/local-snap.tar.gz --unattended --use-local-conf --proxy-ip "$PROXY" >/root/lin08-ok.log 2>&1
check "LIN-08 same-host local snapshot restore exit" "$?" 0
check "LIN-08 ready after local snapshot restore" "$(ready)" yes
check "LIN-08 facts restored from local snapshot" "$(facts)" "$before"

# --- LIN-09: Type E restore with --recovery-pack under a new master key ---
rec_probe="fixture-lin09-rec-$$"
rec_argv_out="$(bash install-license-server.sh restore /root/local-snap.tar.gz --recovery-pack /root/missing.json --recovery-passphrase "$rec_probe" 2>&1)"
rec_argv_rc=$?
check_true "LIN-09 --recovery-passphrase argv rejected" "[ $rec_argv_rc -ne 0 ]"
check_true "LIN-09 probe absent from output" "! printf '%s' \"\$rec_argv_out\" | grep -Fq \"$rec_probe\""

rec_pass_val="lin09-recovery-passphrase-123"
rec_pass_file=/root/ls-rec-pass.txt
printf '%s\n' "$rec_pass_val" >"$rec_pass_file"
chmod 0600 "$rec_pass_file"
setup_code="$(cat /var/lib/cendoryx-license-server/setup-code.txt)"
curl -fsS -H 'Content-Type: application/json' \
  -d "{\"code\":\"${setup_code}\",\"passphrase\":\"${rec_pass_val}\"}" \
  "http://127.0.0.1:${PORT}/v1/setup/recovery-pack" \
  | python3 -c "import json,sys; print(json.dumps(json.load(sys.stdin)['recovery_pack']))" >/root/lin09-recovery.json
/opt/cendoryx-license-server/bin/cendoryx-license-server -config /etc/cendoryx-license-server/license-server.conf \
  bootstrap-operator --email lin09@vendor.example --password lin09-operator-pass-123 >/dev/null
pub_before="$(q 'select public_key from license_authority_key where active = true')"
old_master="$(grep '^CENDORYX_CENTRAL_MASTER_KEY=' /etc/cendoryx-license-server/license-server.conf)"

CENDORYX_RECOVERY_PASSPHRASE="wrong-recovery-passphrase" bash install-license-server.sh restore /root/local-snap.tar.gz --unattended --proxy-ip "$PROXY" --recovery-pack /root/lin09-recovery.json >/root/lin09-wrong.log 2>&1
rc=$?
check_true "LIN-09 wrong recovery passphrase rejected" "[ $rc -ne 0 ]"
check "LIN-09 master key untouched after wrong recovery passphrase" "$(grep '^CENDORYX_CENTRAL_MASTER_KEY=' /etc/cendoryx-license-server/license-server.conf)" "$old_master"

bash install-license-server.sh uninstall --purge --unattended >/root/lin09-purge.log 2>&1
bash install-license-server.sh restore /root/local-snap.tar.gz --unattended --port "$PORT" --proxy-ip "$PROXY" --recovery-pack /root/lin09-recovery.json --recovery-passphrase-file "$rec_pass_file" >/root/lin09-ok.log 2>&1
check "LIN-09 Type E restore exit" "$?" 0
check "LIN-09 Type E ready" "$(ready)" yes
check_true "LIN-09 Type E new master key generated" "[ \"\$(grep '^CENDORYX_CENTRAL_MASTER_KEY=' /etc/cendoryx-license-server/license-server.conf)\" != \"$old_master\" ]"
check "LIN-09 Type E preserved authority public key" "$(q 'select public_key from license_authority_key where active = true')" "$pub_before"

echo "failures: $fails"
exit "$fails"
