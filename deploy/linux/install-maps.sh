#!/usr/bin/env bash
# Installs the Indonesia basemap package on an existing Cendoryx installation
# (revisi pilot item 283), without touching the installation itself.
#
#   sudo ./install-maps.sh                       use the package found beside this script
#   sudo ./install-maps.sh /media/peta/package   use this folder (or MAPS_SRC=...)
#
# The package is the signed folder (manifest.json, basemap.pmtiles, style.json, glyphs/).
# Every asset is checked against the manifest's SHA-256, copied to a staging folder, checked
# again, then swapped into MAP_DIR with an atomic rename. The service is stopped only for
# the swap. An installed package of the same or a newer version is left alone.
set -euo pipefail
export LC_ALL=C

PKG_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MAP_DIR="${MAP_DIR:-/var/lib/cendoryx/maps}"
CONF="${CONF:-/etc/cendoryx/cendoryx.conf}"
SVC_USER="${SVC_USER:-cendoryx}"
SERVICE="${SERVICE:-cendoryx}"
MAPS_SRC="${MAPS_SRC:-}"

say()  { printf '\033[1m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[33mwarning:\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }

[ $# -eq 0 ] || MAPS_SRC="$1"
[ "$(id -u)" -eq 0 ] || die "run as root (sudo ./install-maps.sh)"
[ -f "$PKG_DIR/map-package.sh" ] || die "map-package.sh is missing next to install-maps.sh"
# shellcheck source=map-package.sh
. "$PKG_DIR/map-package.sh"

src="$(find_map_package || true)"
[ -n "$src" ] || die "no map package found; pass the package folder: ./install-maps.sh /media/peta/package"
say "map package: $src"
decision="$(map_package_decision "$src")"
reason="$MAP_DECISION_REASON"
case "$decision" in
  skip) say "map package: $reason"; exit 0 ;;
  invalid) die "$reason" ;;
  none) die "$reason" ;;
esac

install -d -m 0750 -o "$SVC_USER" -g "$SVC_USER" "$MAP_DIR" 2>/dev/null || mkdir -p "$MAP_DIR"
stage="$(mktemp -d "$(dirname "$MAP_DIR")/.maps-stage.XXXXXX")"
old="$(mktemp -d "$(dirname "$MAP_DIR")/.maps-old.XXXXXX")"
trap 'rm -rf "$stage" "$old"' EXIT
say "installing the map package ($reason)"
cp -a "$src/." "$stage/"
map_hashes_ok "$stage" || die "the copied package does not match its manifest; MAP_DIR is untouched"
id "$SVC_USER" >/dev/null 2>&1 && chown -R "$SVC_USER:$SVC_USER" "$stage"
chmod -R u=rwX,go=rX "$stage"
was_running=0
systemctl is-active -q "$SERVICE" 2>/dev/null && was_running=1
[ "$was_running" -eq 0 ] || systemctl stop "$SERVICE"
if [ -e "$MAP_DIR" ]; then mv "$MAP_DIR" "$old/maps"; fi
if ! mv "$stage" "$MAP_DIR"; then
  [ ! -e "$old/maps" ] || mv "$old/maps" "$MAP_DIR"
  [ "$was_running" -eq 0 ] || systemctl start "$SERVICE"
  die "swapping the map package in failed; the previous package is back"
fi
trap - EXIT
rm -rf "$old"
[ "$was_running" -eq 0 ] || systemctl start "$SERVICE"
ensure_map_key
say "map package installed in $MAP_DIR (version $(map_package_version "$MAP_DIR"))"
say "reload the dashboard to see the map"
