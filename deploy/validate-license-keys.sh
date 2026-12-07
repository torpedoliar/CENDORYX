#!/usr/bin/env sh
set -eu

# Validates a comma-separated "<key_id>:<base64>" Ed25519 public key ring spec.
# Usage: deploy/validate-license-keys.sh [SPEC]
# If SPEC argument is omitted, reads CENDORYX_EMBEDDED_LICENSE_KEYS or LICENSE_KEYS.

spec="${1-${CENDORYX_EMBEDDED_LICENSE_KEYS:-${LICENSE_KEYS:-}}}"

if [ -z "$spec" ]; then
  echo "error: embedded license keys must be non-empty (expected <key_id>:<base64>[,<key_id>:<base64>...])" >&2
  exit 1
fi

case "$spec" in
  *[[:space:]]*)
    echo "error: embedded license keys must not contain whitespace" >&2
    exit 1
    ;;
  ,*|*,|*,,*)
    echo "error: embedded license keys contain an empty entry" >&2
    exit 1
    ;;
esac

seen=""
old_ifs="$IFS"
IFS=","
set -f
for entry in $spec; do
  case "$entry" in
    *:*) ;;
    *)
      echo "error: invalid license key entry '$entry' (expected <key_id>:<base64>)" >&2
      set +f; IFS="$old_ifs"
      exit 1
      ;;
  esac
  key_id="${entry%%:*}"
  b64="${entry#*:}"
  if [ -z "$key_id" ] || [ "${#key_id}" -gt 64 ] || ! printf '%s' "$key_id" | grep -Eq '^[A-Za-z0-9._-]+$'; then
    echo "error: invalid license key_id '$key_id' (must match [A-Za-z0-9._-]{1,64})" >&2
    set +f; IFS="$old_ifs"
    exit 1
  fi
  case "$seen" in
    *"|$key_id|"*)
      echo "error: duplicate license key_id '$key_id'" >&2
      set +f; IFS="$old_ifs"
      exit 1
      ;;
  esac
  seen="${seen}|${key_id}|"
  if [ -z "$b64" ] || ! printf '%s' "$b64" | grep -Eq '^[A-Za-z0-9+/=]+$'; then
    echo "error: invalid base64 for license key '$key_id'" >&2
    set +f; IFS="$old_ifs"
    exit 1
  fi
  tmp_raw=$(mktemp)
  if ! printf '%s' "$b64" | base64 -d >"$tmp_raw" 2>/dev/null; then
    rm -f "$tmp_raw"
    echo "error: invalid base64 for license key '$key_id'" >&2
    set +f; IFS="$old_ifs"
    exit 1
  fi
  raw_len=$(wc -c <"$tmp_raw" | tr -d '[:space:]')
  re_b64=$(base64 <"$tmp_raw" | tr -d '\r\n')
  rm -f "$tmp_raw"
  if [ "$raw_len" != "32" ] || [ "$re_b64" != "$b64" ]; then
    echo "error: license key '$key_id' must be canonical base64 for a 32-byte Ed25519 public key (got $raw_len bytes)" >&2
    set +f; IFS="$old_ifs"
    exit 1
  fi
done
set +f
IFS="$old_ifs"
