#!/bin/sh
# Renders nginx.conf and runs nginx in the foreground. README.md describes the env.
set -eu

conf=$(cd "$(dirname "$0")" && pwd)
dir=${RUNNER_CACHE_DIR:-/cache}
mkdir -p "${dir}"

resolver=$(awk '$1 == "nameserver" { print $2; exit }' /etc/resolv.conf)
[ -n "${resolver}" ] || { echo "/etc/resolv.conf names no nameserver" >&2; exit 1; }
case ${resolver} in
  *:*) resolver="[${resolver}]" ;;
  *) ;;
esac

run=$(mktemp -d "${TMPDIR:-/tmp}/runner-cache.XXXXXX")
sed -e "s|@RUN@|${run}|g" -e "s|@CONF@|${conf}|g" -e "s|@DIR@|${dir}|g" -e "s|@RESOLVER@|${resolver}|g" \
  -e "s|@LISTEN@|${RUNNER_CACHE_LISTEN:-8080}|g" -e "s|@MAX_SIZE@|${RUNNER_CACHE_MAX_SIZE:-10g}|g" \
  "${conf}/nginx.conf" >"${run}/nginx.conf"

# As root, nginx would run its workers as nobody, which cannot use a cache dir that root owns.
global='daemon off;'
uid=$(id -u)
[ "${uid}" != 0 ] || global="${global} user root;"
exec nginx -p "${run}" -c "${run}/nginx.conf" -e stderr -g "${global}"
