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
  if ! printf '%s' "$ref" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9._:/-]*@sha256:[0-9a-f]{64}$'; then
    cdx_die "$label must be pinned by immutable <repo>@sha256:<64hex> digest (no :local or mutable tag): $ref"
  fi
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

# Quotes a value for a Compose .env file so Compose reads back exactly the same bytes.
# Double quotes: single-quoted values cannot end in a backslash or hold \'. No newlines.
cdx_env_quote() {
  printf '"%s"' "$(printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\$/\\$/g')"
}

# Fails closed when the file system holding $1 has less than $2 bytes (plus 10 MiB) free.
cdx_require_free_space() {
  local dir="$1" bytes="$2" free_kb=""
  free_kb="$(df -Pk "$dir" | awk 'NR==2 { print $4 }')"
  [ "$free_kb" -ge $((bytes / 1024 + 10240)) ] ||
    cdx_die "not enough free space in $dir: need $((bytes / 1048576 + 10)) MiB, have $((free_kb / 1024)) MiB"
}

# Rejects unsafe or unreadable archives and leaves the extracted size in CDX_ARCHIVE_BYTES.
cdx_validate_tar_gz_entries() {
  local archive="$1" entry line ftype listing size
  local max_bytes="${CDX_MAX_EXTRACT_BYTES:-214748364800}"
  local -a list_cmd=(tar -tzf) vlist_cmd=(tar -tvzf)
  # Avoid slow/hanging NSS user/group lookups (e.g. 'cendoryx' on Windows MSYS2).
  if tar --help 2>&1 | grep -q -- '--numeric-owner'; then
    list_cmd=(tar --numeric-owner -tzf)
    vlist_cmd=(tar --numeric-owner -tvzf)
  fi

  listing="$("${list_cmd[@]}" "$archive")" || cdx_die "corrupt archive: $(basename "$archive")"
  while IFS= read -r entry; do
    case "$entry" in
      /*|*/../*|*/..|../*|..)
        cdx_die "unsafe path in archive: $entry" ;;
    esac
  done <<<"$listing"

  CDX_ARCHIVE_BYTES=0
  listing="$("${vlist_cmd[@]}" "$archive")" || cdx_die "corrupt archive: $(basename "$archive")"
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    read -r _ _ size _ <<<"$line"
    case "$size" in ''|*[!0-9]*) ;; *) CDX_ARCHIVE_BYTES=$((CDX_ARCHIVE_BYTES + size)) ;; esac
    ftype="${line:0:1}"
    case "$ftype" in
      -|d) ;;
      *) cdx_die "unsafe entry type '$ftype' in archive" ;;
    esac
  done <<<"$listing"
  [ "$CDX_ARCHIVE_BYTES" -le "$max_bytes" ] ||
    cdx_die "archive $(basename "$archive") extracts to $CDX_ARCHIVE_BYTES bytes, over the $max_bytes limit (raise CDX_MAX_EXTRACT_BYTES)"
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

cdx_wait_pg_healthy() {
  local db="$1" attempts="${2:-30}" sleep_s="${3:-2}" cid="" health=""
  shift 3
  for _ in $(seq 1 "$attempts"); do
    cid="$("$@" ps -q postgres | head -1 || true)"
    if [ -n "$cid" ]; then
      health="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$cid" 2>/dev/null || true)"
      if { [ "$health" = "healthy" ] || [ "$health" = "none" ]; } && \
         "$@" exec -T postgres pg_isready -U cendoryx_migrator -d "$db" >/dev/null 2>&1 && \
         "$@" exec -T postgres psql -U cendoryx_migrator -d postgres -tAc "SELECT 1" >/dev/null 2>&1; then
        return 0
      fi
    fi
    sleep "$sleep_s"
  done
  return 1
}

cdx_verify_pg_tcp_auth() {
  local pg_image="$1" pg_user="$2" pg_db="$3" pg_password="$4" pg_cid="" pg_net=""
  shift 4
  [ -n "$pg_password" ] || return 1
  pg_cid="$("$@" ps -q postgres | head -1 || true)"
  [ -n "$pg_cid" ] || return 1
  pg_net="$(docker inspect --format '{{range $k,$v := .NetworkSettings.Networks}}{{println $k}}{{end}}' "$pg_cid" | head -1 || true)"
  [ -n "$pg_net" ] || return 1
  printf '%s\n' "$pg_password" | docker run --rm -i --network "$pg_net" --entrypoint sh "$pg_image" \
    -c 'IFS= read -r pw; PGPASSWORD="$pw" exec psql -v ON_ERROR_STOP=1 -h postgres -p 5432 -U "$1" -d "$2" -tAc "SELECT 1"' \
    sh "$pg_user" "$pg_db" >/dev/null 2>&1
}

cdx_pg_db_exists() {
  local db="$1" exists=""
  shift
  case "$db" in ''|*[!A-Za-z0-9_]*) cdx_die "invalid database name: $db" ;; esac
  exists="$("$@" exec -T postgres psql -tA -U cendoryx_migrator -d postgres -v db="$db" <<'SQL' 2>/dev/null | tr -d '\r\n[:space:]' || true
SELECT 1 FROM pg_database WHERE datname = :'db';
SQL
)"
  [ "$exists" = "1" ]
}

cdx_pg_dump_to_file() {
  local db="$1" out_file="$2" stamp="" dump_in_pg=""
  shift 2
  case "$db" in ''|*[!A-Za-z0-9_]*) cdx_die "invalid database name: $db" ;; esac
  stamp="$(date -u +%Y%m%dT%H%M%SZ)-$$"
  dump_in_pg="/tmp/cdx-dump-${stamp}.dump"
  "$@" exec -T postgres pg_dump -U cendoryx_migrator -d "$db" -Fc -f "$dump_in_pg"
  "$@" exec -T postgres pg_restore -l "$dump_in_pg" >/dev/null || {
    "$@" exec -T postgres rm -f "$dump_in_pg" >/dev/null 2>&1 || true
    cdx_die "pg_restore -l verification failed on dump of $db"
  }
  "$@" cp "postgres:${dump_in_pg}" "$(cdx_host_path "$out_file")"
  "$@" exec -T postgres rm -f "$dump_in_pg" >/dev/null 2>&1 || true
}

cdx_pg_restore_dump() {
  local db="$1" dump_file="$2"
  shift 2
  case "$db" in ''|*[!A-Za-z0-9_]*) cdx_die "invalid database name: $db" ;; esac
  "$@" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d postgres -c \
    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '${db}' AND pid <> pg_backend_pid();" >/dev/null || true
  "$@" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d postgres -c "DROP DATABASE IF EXISTS \"${db}\" WITH (FORCE);" >/dev/null
  "$@" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d postgres -c "CREATE DATABASE \"${db}\";" >/dev/null
  "$@" cp "$(cdx_host_path "$dump_file")" postgres:/tmp/cdx-restore.dump
  if ! "$@" exec -T postgres pg_restore -U cendoryx_migrator -d "$db" --clean --if-exists --no-owner --exit-on-error /tmp/cdx-restore.dump; then
    "$@" exec -T postgres rm -f /tmp/cdx-restore.dump >/dev/null 2>&1 || true
    return 1
  fi
  "$@" exec -T postgres rm -f /tmp/cdx-restore.dump >/dev/null 2>&1 || true
}

# Snapshots active image ref from container inspection first, falling back to env_file.
cdx_snapshot_service_image() {
  local env_file="$1" env_key="$2" svc="$3" ref="" cid="" img_id="" repo_digest=""
  shift 3
  cid="$("$@" ps -a -q "$svc" | head -1 || true)"
  if [ -n "$cid" ]; then
    ref="$(docker inspect --format '{{.Config.Image}}' "$cid" 2>/dev/null || true)"
    case "$ref" in
      *@sha256:*) ;;
      *)
        img_id="$(docker inspect --format '{{.Image}}' "$cid" 2>/dev/null || true)"
        if [ -n "$img_id" ]; then
          repo_digest="$(docker inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$img_id" 2>/dev/null | head -1 || true)"
          [ -z "$repo_digest" ] || ref="$repo_digest"
        fi
        ;;
    esac
  fi
  if [ -z "$ref" ]; then
    ref="$(cdx_read_env_var "$env_file" "$env_key")"
  fi
  printf '%s' "$ref"
}

cdx_restore_central_data_tar() {
  local data_vol="$1" image="$2" tar_file="$3"
  docker run --rm -i --user 0:0 -v "${data_vol}:/target" --entrypoint sh "$image" -c '
    set -eu
    for p in /target/* /target/.[!.]* /target/..?*; do
      [ -e "$p" ] || continue
      base="$(basename "$p")"
      case "$base" in
        backups|snapshots|releases|data) ;;
        *) rm -rf "$p" ;;
      esac
    done
    if [ -d /target/data ] && [ ! -L /target/data ]; then
      for p in /target/data/* /target/data/.[!.]* /target/data/..?*; do
        [ -e "$p" ] || continue
        [ "$(basename "$p")" = "releases" ] || rm -rf "$p"
      done
      rmdir /target/data 2>/dev/null || true
    elif [ -e /target/data ] || [ -L /target/data ]; then
      rm -rf /target/data
    fi
    tar -C /target \
      --exclude=./backups --exclude=backups \
      --exclude=./snapshots --exclude=snapshots \
      --exclude=./releases --exclude=releases \
      --exclude=./data/releases --exclude=data/releases \
      --exclude=./setup-code.txt --exclude=setup-code.txt \
      -xzf -
    rm -f /target/setup-code.txt
    chown -R 10001:10001 /target
  ' < "$tar_file"
}

cdx_atomic_install_env() {
  local src_env="$1" dst_env="$2" install_tmp=""
  mkdir -p "$(dirname "$dst_env")"
  install_tmp="$(mktemp "$(dirname "$dst_env")/.cdx-env.XXXXXX")"
  chmod 0600 "$install_tmp"
  tr -d '\r' < "$src_env" > "$install_tmp"
  chmod 0600 "$install_tmp"
  mv -f "$install_tmp" "$dst_env"
}

cdx_atomic_install_dir() {
  local src_dir="$1" dst_dir="$2" parent="" stage_local="" old_dir=""
  parent="$(dirname "$dst_dir")"
  mkdir -p "$parent"
  stage_local="$(mktemp -d "${parent}/.cdx-dir-stage.XXXXXX")"
  chmod 0755 "$stage_local"
  cp -a "$src_dir/." "$stage_local/"
  if [ -e "$dst_dir" ] || [ -L "$dst_dir" ]; then
    old_dir="$(mktemp -d "${parent}/.cdx-dir-old.XXXXXX")"
    rmdir "$old_dir"
    mv "$dst_dir" "$old_dir"
    if ! mv "$stage_local" "$dst_dir"; then
      mv "$old_dir" "$dst_dir" || true
      rm -rf "$stage_local" || true
      cdx_die "failed to promote directory $dst_dir"
    fi
    rm -rf "$old_dir"
  else
    mv "$stage_local" "$dst_dir"
  fi
}
