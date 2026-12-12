#!/usr/bin/env bash
# Shared helpers for Cendoryx production Docker Compose operations.
# Not executable standalone; sourced by deploy/*.sh.

export MSYS_NO_PATHCONV=1

cdx_say()  { printf '==> %s\n' "$*"; }
cdx_warn() { printf 'warning: %s\n' "$*" >&2; }
cdx_die()  { printf 'error: %s\n' "$*" >&2; exit 1; }

cdx_is_posix_host() {
  case "$(uname -s 2>/dev/null || echo unknown)" in
    Linux|Darwin|FreeBSD|OpenBSD|NetBSD) return 0 ;;
    *) return 1 ;;
  esac
}

cdx_host_path() {
  local p="$1"
  if ! cdx_is_posix_host && command -v cygpath >/dev/null 2>&1; then
    cygpath -m "$p"
  else
    printf '%s' "$p"
  fi
}

cdx_file_mode() {
  local f="$1"
  if stat -c '%a' "$f" >/dev/null 2>&1; then
    stat -c '%a' "$f"
  else
    stat -f '%Lp' "$f"
  fi
}

cdx_check_secret_file_perms() {
  local f="$1" label="${2:-file}" perm=""
  [ -e "$f" ] || cdx_die "$label not found: $f"
  [ ! -L "$f" ] || cdx_die "$label must not be a symlink: $f"
  [ -f "$f" ] || cdx_die "$label must be a regular file: $f"
  if cdx_is_posix_host; then
    perm="$(cdx_file_mode "$f")"
    if [ $(( 8#$perm & 8#077 )) -ne 0 ]; then
      cdx_die "$label permissions ($perm) are too open; require 0600 or stricter (run: chmod 600 $f)"
    fi
  fi
}

cdx_read_env_var() {
  local env_file="$1" key="$2" raw=""
  [ -f "$env_file" ] || return 0
  raw="$(awk -F= -v k="$key" '
    /^[[:space:]]*#/ || /^[[:space:]]*$/ { next }
    {
      sub(/\r$/, "", $0)
      name=$1
      gsub(/^[[:space:]]+|[[:space:]]+$/, "", name)
      if (name == k) {
        val=substr($0, index($0, "=") + 1)
        gsub(/^[[:space:]]+|[[:space:]]+$/, "", val)
        last=val
      }
    }
    END { print last }
  ' "$env_file")"
  case "$raw" in
    \"*\") raw="${raw#\"}"; raw="${raw%\"}" ;;
    \'*\') raw="${raw#\'}"; raw="${raw%\'}" ;;
  esac
  printf '%s' "$raw"
}

# Fails closed when any required key is missing or empty in an env file.
# Keys are passed once; the error names only the file, not the key values.
cdx_require_env_keys() {
  local env_file="$1" missing="" k
  shift
  for k in "$@"; do
    [ -n "$(cdx_read_env_var "$env_file" "$k")" ] || missing="$missing $k"
  done
  if [ -n "$missing" ]; then
    cdx_die "restored env is missing required keys:$missing"
  fi
}

cdx_set_env_var() {
  local env_file="$1" key="$2" val="$3" dir tmp
  dir="$(dirname "$env_file")"
  mkdir -p "$dir"
  [ -f "$env_file" ] || (umask 077 && : > "$env_file")
  tmp="$(mktemp "${dir}/.cdx-env.XXXXXX")"
  chmod 0600 "$tmp"
  awk -v k="$key" -v v="$val" '
    BEGIN { found=0 }
    {
      line=$0
      sub(/\r$/, "", line)
      eq=index(line, "=")
      if (eq > 0) {
        name=substr(line, 1, eq - 1)
        gsub(/^[[:space:]]+|[[:space:]]+$/, "", name)
        if (name == k && substr(name, 1, 1) != "#") {
          if (!found) {
            printf "%s=%s\n", k, v
            found=1
          }
          next
        }
      }
      print line
    }
    END {
      if (!found) {
        printf "%s=%s\n", k, v
      }
    }
  ' "$env_file" > "$tmp"
  chmod 0600 "$tmp"
  mv -f "$tmp" "$env_file"
}

cdx_require_digest_ref() {
  local ref="$1" label="${2:-image}"
  [ -n "$ref" ] || cdx_die "$label must not be empty"
  case "$ref" in
    *@sha256:[0-9a-fA-F]*)
      local digest="${ref#*@sha256:}"
      [ "${#digest}" -eq 64 ] || cdx_die "$label digest must be 64 hex chars: $ref"
      ;;
    *)
      cdx_die "$label must be pinned by immutable @sha256:<64hex> digest (no :local or mutable tag): $ref"
      ;;
  esac
}

cdx_verify_local_image_digest() {
  local ref="$1" skip_pull="${2:-0}" want_digest="" matched=""
  cdx_require_digest_ref "$ref" "image"
  want_digest="${ref#*@}"
  if [ "$skip_pull" -eq 0 ]; then
    cdx_say "Pulling and verifying digest for $ref"
    docker pull "$ref" >/dev/null
  else
    cdx_say "Verifying already-loaded image digest for $ref (--skip-pull)"
    docker image inspect "$ref" >/dev/null 2>&1 || cdx_die "image not present locally with --skip-pull: $ref"
  fi
  matched="$(docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}{{println .Id}}' "$ref" | grep -E "(@|^)${want_digest}$" | head -1 || true)"
  [ -n "$matched" ] || cdx_die "digest mismatch for $ref: expected $want_digest in RepoDigests or Id"
}

cdx_resolve_passphrase() {
  local purpose="$1" pass_file="$2" pass_fd="$3" out_file="$4" confirm="$5"
  local src_count=0 pass="" pass2=""
  [ -n "$pass_file" ] && src_count=$((src_count + 1))
  [ -n "$pass_fd" ] && src_count=$((src_count + 1))
  [ "$src_count" -le 1 ] || cdx_die "specify at most one of --passphrase-file or --passphrase-fd"

  if [ -n "$pass_file" ]; then
    cdx_check_secret_file_perms "$pass_file" "--passphrase-file"
    IFS= read -r pass < "$pass_file" || true
    pass="${pass%$'\r'}"
  elif [ -n "$pass_fd" ]; then
    case "$pass_fd" in ''|*[!0-9]*) cdx_die "invalid --passphrase-fd" ;; esac
    IFS= read -r -u "$pass_fd" pass || true
    pass="${pass%$'\r'}"
  elif [ -n "${CENDORYX_BACKUP_PASSPHRASE:-}" ]; then
    pass="${CENDORYX_BACKUP_PASSPHRASE}"
  elif [ -t 0 ]; then
    if [ "$confirm" -eq 1 ]; then
      read -r -s -p "Passphrase ($purpose, min 12 chars): " pass || true
      echo >&2
      read -r -s -p "Confirm passphrase: " pass2 || true
      echo >&2
      [ "$pass" = "$pass2" ] || cdx_die "passphrases do not match"
    else
      read -r -s -p "Passphrase ($purpose): " pass || true
      echo >&2
    fi
  fi

  if [ "$confirm" -eq 1 ]; then
    pass="${pass#"${pass%%[![:space:]]*}"}"
    pass="${pass%"${pass##*[![:space:]]}"}"
    [ "${#pass}" -ge 12 ] || cdx_die "backup passphrase must be at least 12 characters (use --passphrase-file, --passphrase-fd, or CENDORYX_BACKUP_PASSPHRASE)"
  else
    [ -n "$pass" ] || cdx_die "passphrase required (use --passphrase-file, --passphrase-fd, or CENDORYX_BACKUP_PASSPHRASE)"
  fi

  (
    umask 077
    printf '%s' "$pass" > "$out_file"
    chmod 0600 "$out_file"
  )
  pass=""
  pass2=""
}

cdx_validate_tar_gz_entries() {
  local archive="$1" entry line ftype
  local -a list_cmd=(tar -tzf) vlist_cmd=(tar -tvzf)
  # Avoid slow/hanging NSS user/group lookups (e.g. 'cendoryx' on Windows MSYS2).
  if tar --help 2>&1 | grep -q -- '--numeric-owner'; then
    list_cmd=(tar --numeric-owner -tzf)
    vlist_cmd=(tar --numeric-owner -tvzf)
  fi

  while IFS= read -r entry; do
    case "$entry" in
      /*|*/../*|*/..|../*|..)
        cdx_die "unsafe path in archive: $entry" ;;
    esac
  done < <("${list_cmd[@]}" "$archive")

  while IFS= read -r line; do
    ftype="${line:0:1}"
    case "$ftype" in
      -|d) ;;
      *) cdx_die "unsafe entry type '$ftype' in archive" ;;
    esac
  done < <("${vlist_cmd[@]}" "$archive")
}

cdx_resolve_service_volume() {
  local compose_cmd_name="$1"
  shift
  local service="$1" dest="$2" cid="" vol=""
  shift 2
  # Remaining args are the docker compose base array.
  cid="$("$@" ps -a -q "$service" | head -1 || true)"
  if [ -n "$cid" ]; then
    vol="$(docker inspect --format "{{range .Mounts}}{{if eq .Destination \"${dest}\"}}{{.Name}}{{end}}{{end}}" "$cid" 2>/dev/null || true)"
  fi
  [ -n "$vol" ] || cdx_die "could not resolve Docker volume for service '$service' mount '$dest' (${compose_cmd_name})"
  printf '%s' "$vol"
}

cdx_ensure_pg_runtime_role() {
  local role="$1" pass="$2"
  shift 2
  "$@" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d postgres \
    -v role_name="$role" -v role_pw="$pass" >/dev/null <<'SQL'
SELECT format('CREATE ROLE %I LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT', :'role_name', :'role_pw')
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = :'role_name')
\gexec
SQL
}

cdx_wait_http_200() {
  local url="$1" attempts="${2:-30}" sleep_s="${3:-2}"
  for _ in $(seq 1 "$attempts"); do
    if curl -fsS "$url" >/dev/null 2>&1; then
      return 0
    fi
    sleep "$sleep_s"
  done
  return 1
}
