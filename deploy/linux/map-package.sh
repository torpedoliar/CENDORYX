#!/usr/bin/env bash
# Basemap package helpers shared by install.sh and install-maps.sh (revisi pilot item 283).
# Sourced, not executed. Needs: grep/sed/awk, sha256sum, cmp.
#
# A map package is a folder with manifest.json plus the PMTiles archive, the style and the
# glyphs the manifest names, each with its SHA-256. These helpers find a package, check it
# and compare its version; install.sh does the copy (staging + atomic mv). Manifest
# signatures are checked by the server when it serves the package.
#
# Variables in: MAPS_SRC (explicit folder), MAP_PUBLIC_KEY (the installer's pinned key),
# PKG_DIR (the folder holding install.sh), MAP_DIR, CONF, SVC_USER. Overridable by tests.

# manifest_string KEY prints the string value of a top-level key in $1/manifest.json
# ("" when the key or file is missing). Manifests are machine-generated flat JSON.
manifest_string() {
  [ -f "$1/manifest.json" ] || { printf ''; return 0; }
  local v
  v="$(sed -n "s/.*\"$2\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p" "$1/manifest.json" | head -1)"
  printf '%s' "$v"
}

# manifest_safe_path ROOT REL: true when REL names a regular file below ROOT (no absolute
# path, no drive letter, no '..' segment, no symlink).
manifest_safe_path() {
  local root="$1" rel="$2"
  case "$rel" in
    ''|/*) return 1 ;;
  esac
  case "$rel" in
    *:*/*) return 1 ;;
  esac
  case "/$rel/" in
    */../*) return 1 ;;
  esac
  [ -f "$root/$rel" ] && [ ! -L "$root/$rel" ]
}

# map_manifest_paths DIR prints one "relative-path<TAB>expected-sha256" per line for every
# asset the manifest names (pmtiles, style, every glyph). Returns 1 on a bad manifest.
map_manifest_paths() {
  local dir="$1" f h gd flat glyphs
  [ -f "$dir/manifest.json" ] || return 1
  f="$(manifest_string "$dir" pmtiles_file)"; h="$(manifest_string "$dir" pmtiles_sha256)"
  [ -n "$f" ] && [ -n "$h" ] || return 1
  printf '%s\t%s\n' "$f" "$h"
  f="$(manifest_string "$dir" style_file)"; h="$(manifest_string "$dir" style_sha256)"
  [ -n "$f" ] && [ -n "$h" ] || return 1
  printf '%s\t%s\n' "$f" "$h"
  gd="$(manifest_string "$dir" glyphs_dir)"
  [ -n "$gd" ] || return 1
  # Glyphs live in a nested object, "glyphs":{ "<font>/<range>": "<sha256>", ... }, which
  # may span many lines: join the file into one line, then take the object up to its '}'.
  flat="$(tr -d '\r\n' <"$dir/manifest.json")"
  glyphs="$(printf '%s' "$flat" | sed -n 's/.*"glyphs"[[:space:]]*:[[:space:]]*{\([^}]*\)}.*/\1/p' | head -1)"
  [ -n "$glyphs" ] || return 0
  { printf '%s' "$glyphs" | tr ',' '
'; echo; } |
    sed -n 's/^[[:space:]]*"\([^"]*\)"[[:space:]]*:[[:space:]]*"\([^"]*\)"[[:space:]]*$/\1\t\2/p' |
    GD="$gd" awk -F '\t' '$1 != "" && $2 != "" { print ENVIRON["GD"] "/" $1 "\t" $2 }'
}

# map_hashes_ok DIR: true when the manifest is readable and every asset it names is a
# regular file whose SHA-256 matches. One sha256sum run for the whole list: a process per
# file takes minutes on Git Bash, where a package has hundreds of glyphs.
map_hashes_ok() {
  local dir="$1" rel want paths sums=""
  [ -n "${dir:-}" ] || return 1
  [ -f "$dir/manifest.json" ] || return 1
  [ ! -L "$dir/manifest.json" ] || return 1
  paths="$(map_manifest_paths "$dir")" || return 1
  while IFS=$'\t' read -r rel want; do
    [ -n "$rel" ] || continue
    manifest_safe_path "$dir" "$rel" || return 1
    sums+="$want *$rel"$'\n'
  done <<<"$paths"
  # --strict: a line sha256sum cannot parse is a failure, not a skipped file.
  printf '%s' "$sums" | (cd "$dir" && sha256sum --check --strict --status)
}

# map_package_version DIR prints the manifest version ("" when unreadable).
map_package_version() { manifest_string "${1:-}" version; }

# map_version_cmp A B prints newer/same/older: is B newer than A? Numeric parts are compared
# first (2026.12.16-z15 = 12.16.2026.15), then as text.
map_version_cmp() {
  local a="$1" b="$2" an bn i x y
  an="$(printf '%s' "$a" | grep -o '[0-9]\+' | paste -sd. -)"
  bn="$(printf '%s' "$b" | grep -o '[0-9]\+' | paste -sd. -)"
  if [ -z "$an" ]; then an=0; fi
  if [ -z "$bn" ]; then bn=0; fi
  local -a ap bp
  IFS=. read -r -a ap <<<"$an"
  IFS=. read -r -a bp <<<"$bn"
  local n=$(( ${#ap[@]} > ${#bp[@]} ? ${#ap[@]} : ${#bp[@]} ))
  for ((i = 0; i < n; i++)); do
    x="${ap[$i]:-0}"; y="${bp[$i]:-0}"
    # Digits only (grep above); strip leading zeros, then read as decimal (08 is no octal).
    x="${x#"${x%%[!0]*}"}"; y="${y#"${y%%[!0]*}"}"
    x=$((10#${x:-0})); y=$((10#${y:-0}))
    if [ "$y" -gt "$x" ]; then printf 'newer'; return 0; fi
    if [ "$y" -lt "$x" ]; then printf 'older'; return 0; fi
  done
  if [ "$b" != "$a" ]; then
    if [ "$b" \> "$a" ]; then printf 'newer'; else printf 'older'; fi
    return 0
  fi
  printf 'same'
}

# find_map_package: prints the first package folder found, or nothing. Order: $MAPS_SRC
# itself; under PKG_DIR, its parent, $PWD (the working folder) and /opt/Peta:
# Peta-Indonesia/package, then peta/package (or the root itself when it is a package).
find_map_package() {
  local root cand sub
  for root in "${MAPS_SRC:-}" "$PKG_DIR" "$PKG_DIR/.." "$PWD" /opt/Peta; do
    [ -n "$root" ] || continue
    [ -d "$root" ] || continue
    if [ -f "$root/manifest.json" ]; then printf '%s\n' "$root"; return 0; fi
    for sub in Peta-Indonesia/package peta/package; do
      cand="$root/$sub"
      if [ -f "$cand/manifest.json" ]; then printf '%s\n' "$cand"; return 0; fi
    done
  done
  return 1
}

# map_package_decision DIR prints what the installer should do with DIR:
#   none | invalid | skip | install     (reasons go to stderr via $MAP_DECISION_REASON)
map_package_decision() {
  local dir="${1:-}" cand have cmp
  MAP_DECISION_REASON=""
  if [ -z "$dir" ]; then MAP_DECISION_REASON='no map package folder was given or found'; printf 'none\n'; return 0; fi
  if ! map_hashes_ok "$dir"; then
    MAP_DECISION_REASON="the map package in $dir is incomplete or does not match its manifest"
    printf 'invalid\n'; return 0
  fi
  cand="$(map_package_version "$dir")"
  if map_hashes_ok "${MAP_DIR:-}"; then
    have="$(map_package_version "${MAP_DIR:-}")"
    cmp="$(map_version_cmp "$have" "$cand")"
    case "$cmp" in
      newer) MAP_DECISION_REASON="installed map package $have is older than $cand" ;;
      *) MAP_DECISION_REASON="map package $have is already installed ($cmp as the package $cand in $dir)"
         printf 'skip\n'; return 0 ;;
    esac
  else
    MAP_DECISION_REASON="no valid map package installed yet (candidate $cand)"
  fi
  printf 'install\n'
}

# ensure_map_key writes CENDORYX_MAP_PUBLIC_KEY once (the installer's pinned key). An
# existing value belongs to the owner (a rotated keyring) and is never replaced.
ensure_map_key() {
  [ -f "$CONF" ] || return 0
  [ -n "${MAP_PUBLIC_KEY:-}" ] || return 0
  if ! grep -q '^CENDORYX_MAP_PUBLIC_KEY=' "$CONF"; then
    printf 'CENDORYX_MAP_PUBLIC_KEY=%s\n' "$MAP_PUBLIC_KEY" >>"$CONF"
    say "bootstrap file: map signing key added (CENDORYX_MAP_PUBLIC_KEY)"
  fi
}
