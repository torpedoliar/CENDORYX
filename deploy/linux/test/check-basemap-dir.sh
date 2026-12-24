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

# ── 7. Map package helpers (item 283) run against a throw-away tree ───────────────────
# map-package.sh is the shipped text; here it runs with the same functions install.sh uses.
# shellcheck source=../map-package.sh
. "$here/../map-package.sh"
PKG_DIR="$tmp/pkg"
MAPS_SRC=""
mkdir -p "$PKG_DIR"
make_pkg() { # dir version tiles
  mkdir -p "$1/glyphs/Noto Sans Regular"
  printf '%s' "$3" >"$1/basemap.pmtiles"
  printf '%s' '{"version":8}' >"$1/style.json"
  printf 'glyph' >"$1/glyphs/Noto Sans Regular/0-255.pbf"
  cat >"$1/manifest.json" <<EOF
{"format_version":1,"id":"t","version":"$2","attribution":"x","license":"ODbL-1.0","min_zoom":0,"max_zoom":15,
 "pmtiles_file":"basemap.pmtiles","pmtiles_sha256":"$(sha256sum "$1/basemap.pmtiles" | awk '{print $1}')",
 "style_file":"style.json","style_sha256":"$(sha256sum "$1/style.json" | awk '{print $1}')",
 "glyphs_dir":"glyphs","glyphs":{"Noto Sans Regular/0-255.pbf":"$(sha256sum "$1/glyphs/Noto Sans Regular/0-255.pbf" | awk '{print $1}')"},
 "signature":"x"}
EOF
}

# Auto-detect under the release folder: Peta-Indonesia/package, then peta/package.
make_pkg "$PKG_DIR/Peta-Indonesia/package" '2026.12.16-z15' 'auto-tiles'
check 'auto-detect finds Peta-Indonesia/package' "$(find_map_package)" "$PKG_DIR/Peta-Indonesia/package"
rm -rf "$PKG_DIR/Peta-Indonesia"
make_pkg "$PKG_DIR/peta/package" '2026.12.16-z15' 'auto-tiles'
check 'auto-detect falls back to peta/package' "$(find_map_package)" "$PKG_DIR/peta/package"

# A valid package passes; one changed byte fails.
MAP_DIR="$tmp/maps"
map_hashes_ok "$PKG_DIR/peta/package" && ok 'a valid package passes the hash check' || bad 'a valid package was refused'
printf 'auto-tilez' >"$PKG_DIR/peta/package/basemap.pmtiles"
map_hashes_ok "$PKG_DIR/peta/package" && bad 'a one-byte change passed the hash check' || ok 'a one-byte change is refused'
make_pkg "$PKG_DIR/peta/package" '2026.12.16-z15' 'auto-tiles'

# Every glyph is verified, including the last one of several (regression: the last was dropped).
make_pkg "$tmp/multi" '2026.12.16-z15' 'multi-tiles'
printf 'glyph2' >"$tmp/multi/glyphs/Noto Sans Regular/256-511.pbf"
g1="$(sha256sum "$tmp/multi/glyphs/Noto Sans Regular/0-255.pbf" | awk '{print $1}')"
g2="$(sha256sum "$tmp/multi/glyphs/Noto Sans Regular/256-511.pbf" | awk '{print $1}')"
sed -i "s|\"glyphs\":{[^}]*}|\"glyphs\":{\"Noto Sans Regular/0-255.pbf\":\"$g1\",\"Noto Sans Regular/256-511.pbf\":\"$g2\"}|" "$tmp/multi/manifest.json"
check 'multi-glyph manifest lists every asset' "$(map_manifest_paths "$tmp/multi" | wc -l | tr -d ' ')" 4
map_hashes_ok "$tmp/multi" && ok 'multi-glyph package passes' || bad 'multi-glyph package refused'
printf 'glyphX' >"$tmp/multi/glyphs/Noto Sans Regular/256-511.pbf"
map_hashes_ok "$tmp/multi" && bad 'a changed LAST glyph passed' || ok 'a changed last glyph is refused'

# A real package has hundreds of glyphs: verifying it must not start a process per file
# (on Git Bash that hung the Docker map installer for minutes).
make_pkg "$tmp/many" '2026.12.16-z15' 'many-tiles'
list=""
for i in $(seq 1 30); do
  cp "$tmp/many/glyphs/Noto Sans Regular/0-255.pbf" "$tmp/many/glyphs/Noto Sans Regular/g$i.pbf"
  list="$list,\"Noto Sans Regular/g$i.pbf\":\"$g1\""
done
sed -i "s|\"glyphs\":{[^}]*}|\"glyphs\":{${list#,}}|" "$tmp/many/manifest.json"
sha256sum() { echo run >>"$tmp/sha256sum.runs"; command sha256sum "$@"; }
map_hashes_ok "$tmp/many" && ok 'a many-glyph package passes' || bad 'a many-glyph package was refused'
unset -f sha256sum
check 'sha256sum runs for 32 assets' "$(wc -l <"$tmp/sha256sum.runs" | tr -d ' ')" 1
# A hash that is not a hash must fail the package, not drop the file from the check.
sed -i "s|\"Noto Sans Regular/g7.pbf\":\"$g1\"|\"Noto Sans Regular/g7.pbf\":\"bukan-hash\"|" "$tmp/many/manifest.json"
map_hashes_ok "$tmp/many" && bad 'a malformed hash passed' || ok 'a malformed hash is refused'

# Explicit source wins over auto-detect.
MAPS_SRC="$tmp/media/package"
make_pkg "$MAPS_SRC" '2026.12.17-z15' 'explicit-tiles'
check 'an explicit MAPS_SRC wins over auto-detect' "$(find_map_package)" "$MAPS_SRC"
MAPS_SRC=""

# Decision: install when nothing valid is there, skip the same, install a newer, skip older.
check 'decision with an empty MAP_DIR' "$(map_package_decision "$PKG_DIR/peta/package")" install
mkdir -p "$MAP_DIR"
cp -a "$PKG_DIR/peta/package/." "$MAP_DIR/"
check 'decision when the same package is installed' "$(map_package_decision "$PKG_DIR/peta/package")" skip
make_pkg "$tmp/newer" '2026.12.17-z15' 'newer-tiles'
check 'decision when a newer package is available' "$(map_package_decision "$tmp/newer")" install
make_pkg "$tmp/older" '2026.12.15-z15' 'older-tiles'
check 'decision when only an older package is available' "$(map_package_decision "$tmp/older")" skip
check 'version compare z16 over z15' "$(map_version_cmp '2026.12.16-z15' '2026.12.16-z16')" newer
check 'version compare by date' "$(map_version_cmp '2026.12.15-z15' '2026.12.17-z15')" newer

# The key is written once and the owner's value is kept.
CONF="$tmp/etc/cendoryx/cendoryx.conf"
mkdir -p "$(dirname "$CONF")"
MAP_PUBLIC_KEY='m1:Tlh1X4apm+hy9sdkJMGy/hcYNf0DSaWGqCYcb3oFquA='
printf 'CENDORYX_DATA_DIR=/x\n' >"$CONF"
ensure_map_key
check 'the map key is written' "$(grep -c "^CENDORYX_MAP_PUBLIC_KEY=$MAP_PUBLIC_KEY$" "$CONF")" 1
sed -i 's/^CENDORYX_MAP_PUBLIC_KEY=.*/CENDORYX_MAP_PUBLIC_KEY=m9:owner/' "$CONF"
ensure_map_key
check 'an owner-set map key is not overwritten' "$(grep '^CENDORYX_MAP_PUBLIC_KEY=' "$CONF")" 'CENDORYX_MAP_PUBLIC_KEY=m9:owner'

# install.sh wiring: --maps option, helper call, and no maps in the tarball.
grep -q -- '--maps) MAPS_SRC=' "$script" && ok 'install.sh has --maps' || bad 'install.sh has no --maps option'
grep -q 'install_map_package' "$script" && ok 'install.sh calls install_map_package' || bad 'install.sh never installs the map package'
grep -q 'install-maps.sh' "$script" && ok 'install.sh points at install-maps.sh' || bad 'install.sh never names install-maps.sh'
grep -q 'MAP_PUBLIC_KEY=' "$script" && ok 'install.sh pins CENDORYX_MAP_PUBLIC_KEY' || bad 'install.sh has no pinned map key'

# Syntax of every map-related shell script.
for s in "$here/../install.sh" "$here/../install-maps.sh" "$here/../map-package.sh" "$here/../../docker-install-maps.sh"; do
  bash -n "$s" && ok "bash -n $(basename "$s")" || bad "bash -n $(basename "$s")"
done

echo
if [ "$fails" -gt 0 ]; then echo "linux basemap check: $fails failure(s)"; exit 1; fi
echo 'linux basemap check: all checks passed'
