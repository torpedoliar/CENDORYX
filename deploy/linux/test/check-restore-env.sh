#!/usr/bin/env bash
# Round trip for the settings restore.sh copies out of a dashboard backup: the value in the
# backup's bootstrap must be the value Compose hands the container. Needs docker compose.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=../../lib/docker-common.sh
source "$here/../../lib/docker-common.sh"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
printf 'services:\n  a:\n    image: alpine\n    environment:\n      V: ${V}\n' > c.yml

values=(
  "p'a\$HOME\"b\\c" "it's \${X} \\'z" 'ends with backslash\' "a\\'b" '\"' '\$' '$$' '$${Y}'
  "'quoted'" '"quoted"' ' padded # not a comment ' '\n\t\a\041' 'a=b;c&d|e`id`%s' 'é ü' '*'
)
fail=0
for value in "${values[@]}"; do
  # The bootstrap holds KEY="value" (EnvBootstrap); restore.sh reads it and re-quotes it.
  printf 'V="%s"\r\n' "$value" > bootstrap
  printf 'V=%s\n' "$(cdx_env_quote "$(cdx_read_env_var bootstrap V)")" > .env
  got="$(docker compose --env-file .env -f c.yml config --environment | sed -n 's/^V=//p')"
  [ "$got" = "$value" ] || { printf 'FAIL want [%s] got [%s]\n' "$value" "$got"; fail=1; }
  # What the service is really given; `config` prints every literal $ doubled.
  json="$(docker compose --env-file .env -f c.yml config --format json | sed -n 's/^ *"V": "\(.*\)",\{0,1\}$/\1/p')"
  want="$(printf '%s' "$value" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\$/$$/g' -e 's/&/\\u0026/g')"
  [ "$json" = "$want" ] || { printf 'FAIL service want [%s] got [%s]\n' "$want" "$json"; fail=1; }
done
[ "$fail" -eq 0 ] && echo "ok: ${#values[@]} values round-trip through docker compose config"
exit "$fail"
