#!/bin/sh
# Renders nginx.conf and runs nginx in the foreground. README.md describes the env.
set -eu

conf=$(cd "$(dirname "$0")" && pwd)
dir=
listen=8080
max_size=
max_age=7d
list_ttl=1h
ca_file=/etc/ssl/certs/ca-certificates.crt

while [ $# -gt 0 ]; do
  [ $# -ge 2 ] || { echo "$1 needs a value" >&2; exit 2; }
  case $1 in
    -dir) dir=$2 ;;
    -listen) listen=${2#:} ;;
    -max-size) max_size=$2 ;;
    -max-age) max_age=$2 ;;
    -list-ttl) list_ttl=$2 ;;
    -ca-file) ca_file=$2 ;;
    *) echo "unknown flag $1" >&2; exit 2 ;;
  esac
  shift 2
done
[ -n "$dir" ] || { echo "-dir is required" >&2; exit 2; }
mkdir -p "$dir"
dir=$(cd "$dir" && pwd)
[ -n "$max_size" ] || max_size=$(df -Pk "$dir" | awk 'NR == 2 { print int($2 * 0.8) "k" }')

resolver=$(awk '$1 == "nameserver" { print $2; exit }' /etc/resolv.conf)
[ -n "$resolver" ] || { echo "/etc/resolv.conf names no nameserver" >&2; exit 1; }
case $resolver in *:*) resolver="[$resolver]" ;; esac

run=$(mktemp -d "${TMPDIR:-/tmp}/runner-cache.XXXXXX")
sed -e "s|@RUN@|$run|g" -e "s|@CONF@|$conf|g" -e "s|@DIR@|$dir|g" -e "s|@LISTEN@|$listen|g" \
  -e "s|@MAX_SIZE@|$max_size|g" -e "s|@MAX_AGE@|$max_age|g" -e "s|@LIST_TTL@|$list_ttl|g" \
  -e "s|@RESOLVER@|$resolver|g" -e "s|@CA_FILE@|$ca_file|g" \
  "$conf/nginx.conf" >"$run/nginx.conf"

# As root, nginx would run its workers as nobody, which cannot use a cache dir that root owns.
global='daemon off;'
[ "$(id -u)" != 0 ] || global="$global user root;"
exec nginx -p "$run" -c "$run/nginx.conf" -e stderr -g "$global"
