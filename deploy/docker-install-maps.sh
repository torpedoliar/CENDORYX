#!/usr/bin/env bash
# Installs the Indonesia basemap package into a running Cendoryx Docker stack
# (revisi pilot item 283): verifies the package, copies it into the cendoryx_maps volume
# (mounted read-only at /var/lib/cendoryx/maps in the api service), pins the map signing
# key in deploy/.env when it is still empty, and restarts the api container.
#
#   deploy/docker-install-maps.sh /media/peta/package
#   MAPS_SRC=/media/peta/package deploy/docker-install-maps.sh
#
# The package is never put into an image. The license-server stack does not use maps.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/docker-common.sh
. "$here/lib/docker-common.sh"
# shellcheck source=linux/map-package.sh
. "$here/linux/map-package.sh"

PKG_DIR="$here"
MAPS_SRC="${MAPS_SRC:-}"
[ $# -eq 0 ] || MAPS_SRC="$1"
env_file="${CENDORYX_ENV_FILE:-$here/.env}"
compose_file="$here/compose.prod.yml"
project_name="${COMPOSE_PROJECT_NAME:-}"
MAPS_MOUNT=/var/lib/cendoryx/maps

command -v docker >/dev/null || cdx_die "docker is required"
[ -f "$compose_file" ] || cdx_die "compose file not found: $compose_file"
[ -f "$env_file" ] || cdx_die "env file not found: $env_file (copy deploy/.env.example first)"

src="$(find_map_package || true)"
[ -n "$src" ] || cdx_die "no map package found; pass the package folder: deploy/docker-install-maps.sh /media/peta/package"
cdx_say "Verifying map package $src"
map_hashes_ok "$src" || cdx_die "the map package in $src is incomplete or does not match its manifest"
version="$(map_package_version "$src")"

if [ -z "$project_name" ]; then project_name="$(cdx_read_env_var "$env_file" COMPOSE_PROJECT_NAME)"; fi
compose_base=(docker compose --env-file "$(cdx_host_path "$env_file")" -f "$(cdx_host_path "$compose_file")")
[ -z "$project_name" ] || compose_base+=(-p "$project_name")

maps_vol="$(cdx_resolve_service_volume "mdm" api "$MAPS_MOUNT" "${compose_base[@]}")"
cdx_say "Copying the map package (version $version) into volume $maps_vol"

api_image="${CENDORYX_API_IMAGE:-$(cdx_read_env_var "$env_file" CENDORYX_API_IMAGE)}"
[ -n "$api_image" ] || cdx_die "CENDORYX_API_IMAGE is not set in $env_file"

# Already installed? Compare with the package in the volume (read-only here): an installed
# package of the same or a newer version is left alone, as on the native installers.
installed_version="$(docker run --rm -v "${maps_vol}:/maps:ro" --entrypoint sh "$api_image" -c 'cat /maps/manifest.json 2>/dev/null' |
  sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -1 || true)"
if [ -n "$installed_version" ]; then
  case "$(map_version_cmp "$installed_version" "$version")" in
    newer|same)
      cdx_say "Map package $installed_version is already installed; nothing to do"
      exit 0
      ;;
  esac
fi

# Copy: tar the package into the volume as root, then hand it to the api user. The staged
# copy is hashed again first, so what is copied is what was verified.
stage="$(mktemp -d)"
chmod 0755 "$stage"
cleanup() { rm -rf "$stage"; }
trap cleanup EXIT
cp -a "$src/." "$stage/"
map_hashes_ok "$stage" || cdx_die "staged copy does not match the manifest"

tar -C "$stage" -cf - . | docker run --rm -i --user 0:0 -v "${maps_vol}:/target" --entrypoint sh "$api_image" -c '
  set -eu
  rm -rf /target/* /target/.[!.]* /target/..?* 2>/dev/null || true
  # Without a manifest the next run does not take a half-copied package as installed.
  tar -C /target -xf - && chown -R 10001:10001 /target && chmod -R u=rwX,go=rX /target ||
    { rm -f /target/manifest.json; exit 1; }
' || cdx_die "copying the package into the volume $maps_vol failed (see the message above; check the free space of the Docker disk), then run this script again"

# The signing key is a trust anchor of the installer, not of the package folder: take it
# from map-public-key.txt (written by the release build) and only when .env has none.
key_file="$here/map-public-key.txt"
if [ -z "$(cdx_read_env_var "$env_file" CENDORYX_MAP_PUBLIC_KEY)" ] && [ -s "$key_file" ]; then
  key="$(tr -d '\r\n' <"$key_file")"
  case "$key" in
    *:*)
      cdx_set_env_var "$env_file" CENDORYX_MAP_PUBLIC_KEY "$key"
      cdx_say "Pinned CENDORYX_MAP_PUBLIC_KEY in $env_file"
      ;;
    *) cdx_warn "$key_file holds no '<key_id>:<base64>' key; .env unchanged" ;;
  esac
fi
[ -n "$(cdx_read_env_var "$env_file" CENDORYX_MAP_PUBLIC_KEY)" ] ||
  cdx_warn "CENDORYX_MAP_PUBLIC_KEY is empty in $env_file: the server cannot trust any map package"

cdx_say "Restarting the api container"
"${compose_base[@]}" up -d --no-build api
cdx_say "Map package $version installed; reload the dashboard"
