#!/usr/bin/env bash
# Functional check for the persistent basemap directory in deploy/linux/install.sh
# (revisi pilot Task 5). It does NOT run the installer (that needs root): it extracts the
# real ensure_map_dir function and the backup tar command from the script and runs them
# against a throwaway tree, so the behaviour under test is the shipped text, not a copy.
#
#   bash deploy/linux/test/check-basemap-dir.sh
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
script="$here/../install.sh"
[ -f "$script" ] || { echo "install.sh not found" >&2; exit 1; }

fails=0
ok() { echo "ok   $*"; }
bad() { echo "FAIL $*"; fails=$((fails + 1)); }
check() { # label actual expected
  if [ "$2" = "$3" ]; then ok "$1 = $2"; else bad "$1 = $2 (want $3)"; fi
}

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# The functions under test reference these.
say() { :; }
die() { echo "die: $*" >&2; exit 1; }

# Pull one function body out of the script verbatim and evaluate it.
extract_fn() {
  awk -v name="$1() {" '
    index($0, name) == 1 { grab = 1 }
    grab { print }
    grab && /^}/ { exit }
  ' "$script"
}

DATA_DIR="$tmp/var/lib/cendoryx"
MAP_DIR="$DATA_DIR/maps"
CONF_DIR="$tmp/etc/cendoryx"
CONF="$CONF_DIR/cendoryx.conf"
SVC_USER="$(id -un)"   # a non-root owner for the test tree

mkdir -p "$DATA_DIR" "$CONF_DIR"

# ── 1. MAP_DIR's default matches the documented location ───────────────────────────────
default_line="$(grep -m1 '^MAP_DIR=' "$script")"
eval "unset MAP_DIR; $default_line"
check 'default MAP_DIR' "$MAP_DIR" "$DATA_DIR/maps"

# ── 2. ensure_map_dir creates the dir and writes the conf exactly once ─────────────────
eval "$(extract_fn ensure_map_dir)"
# The real function runs as root and sets mode/owner/group; in a user-owned temp tree on
# this platform those flags are dropped, everything else (mkdir, the conf line,
# idempotence) is the shipped code.
install() {
  local args=()
  while [ $# -gt 0 ]; do
    case "$1" in
      -d) shift ;;
      -o|-g) shift 2 ;;
      -m) shift 2 ;;
      *) args+=("$1"); shift ;;
    esac
  done
  command mkdir -p "${args[@]}"
}
printf 'CENDORYX_DATA_DIR=%s\n' "$DATA_DIR" >"$CONF"
ensure_map_dir
[ -d "$MAP_DIR" ] && ok 'ensure_map_dir creates the maps dir' || bad 'ensure_map_dir did not create the maps dir'
check 'conf has CENDORYX_MAP_DIR' "$(grep -c "^CENDORYX_MAP_DIR=$MAP_DIR$" "$CONF")" 1
ensure_map_dir
ensure_map_dir
check 'conf still has exactly one CENDORYX_MAP_DIR after re-running' "$(grep -c '^CENDORYX_MAP_DIR=' "$CONF")" 1

# ── 3. The backup tarball excludes ./maps ──────────────────────────────────────────────
# Reproduce the real tar command with the paths from the script.
mkdir -p "$DATA_DIR/backups" "$DATA_DIR/cas" "$MAP_DIR"
echo cafile >"$DATA_DIR/cas/ca.pem"
echo tiles >"$MAP_DIR/basemap.pmtiles"
echo old >"$DATA_DIR/backups/b.zip"
tar_line="$(grep -m1 'tar -C "\$DATA_DIR".*data.tar.gz' "$script")"
tar_line="${tar_line//\$DATA_DIR/$DATA_DIR}"
tar_line="${tar_line//\$tmp/$tmp}"
# shellcheck disable=SC2086
eval "$tar_line"
entries="$(tar -tzf "$tmp/data.tar.gz" | sort)"
echo "$entries" | grep -q 'cas/ca.pem' && ok 'backup contains the data dir files' || bad 'backup lost the data dir files'
echo "$entries" | grep -q 'maps/' && bad 'backup contains maps/' || ok 'backup excludes ./maps'
echo "$entries" | grep -q 'backups/' && bad 'backup contains backups/' || ok 'backup excludes ./backups'

# ── 4. Restore keeps the maps dir ──────────────────────────────────────────────────────
find_line="$(grep -m1 'find "\$DATA_DIR" -mindepth 1 -maxdepth 1' "$script")"
find_line="${find_line//\$DATA_DIR/$DATA_DIR}"
mkdir -p "$DATA_DIR/keepme" && echo x >"$DATA_DIR/keepme/f"
eval "shopt -s dotglob; $find_line; shopt -u dotglob" 2>/dev/null || {
  # The find uses shell globbing through -exec; run it exactly as written.
  eval "$find_line"
}
[ -d "$MAP_DIR" ] && ok 'restore keeps the maps dir' || bad 'restore removed the maps dir'
[ -d "$DATA_DIR/backups" ] && ok 'restore keeps backups' || bad 'restore removed backups'
[ -d "$DATA_DIR/keepme" ] && bad 'restore did not clear other data' || ok 'restore clears other data'

# ── 5. Upgrade calls ensure_map_dir unconditionally ────────────────────────────────────
upgrade_body="$(awk '/^do_upgrade\(\) \{/{g=1} g{print} g&&/^}/{exit}' "$script")"
echo "$upgrade_body" | grep -q 'ensure_map_dir' && ok 'upgrade ensures the maps dir' || bad 'upgrade never ensures the maps dir'
echo "$upgrade_body" | grep -q '^  sync_bootstrap$' && ok 'upgrade syncs the bootstrap file unconditionally' || bad 'upgrade only syncs the conf on network change'

# ── 6. Purge removes the maps dir with the data dir ────────────────────────────────────
uninstall_body="$(awk '/^do_uninstall\(\) \{/{g=1} g{print} g&&/^}/{exit}' "$script")"
echo "$uninstall_body" | grep -q 'rm -rf "\$DATA_DIR" "\$CONF_DIR"' && ok 'purge removes DATA_DIR (maps lives inside it)' || bad 'purge does not remove DATA_DIR'

echo
if [ "$fails" -gt 0 ]; then echo "linux basemap check: $fails failure(s)"; exit 1; fi
echo 'linux basemap check: all checks passed'
