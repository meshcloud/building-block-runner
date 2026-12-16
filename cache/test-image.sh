#!/usr/bin/env bash
# Usage: test-image.sh <image>. Runs the image as a cluster does and checks each route, a tofu init and /metrics.
set -euo pipefail

image=${1:?usage: test-image.sh <image>}
test_images="$(dirname "$0")/test-images.Dockerfile"
image_of_stage() {
  awk -v stage="$1" '$1 == "FROM" && $NF == stage { print $2 }' "${test_images}"
}
tofu_image=$(image_of_stage tofu)
prometheus_image=$(image_of_stage prometheus)
null_version=3.2.4
# The hello-2.12.3 source tarball, which TestAccCache substitutes as well.
narinfo=wj7phsmi7ncidl8k00p489krqss7n9sd.narinfo

name=runner-cache-test-$$
tmp=$(mktemp -d)
cleanup() {
  docker rm -f "${name}" >/dev/null 2>&1 || true
  docker network rm "${name}" >/dev/null 2>&1 || true
  docker volume rm "${name}" >/dev/null 2>&1 || true
  rm -rf "${tmp}"
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  docker logs --tail 30 "${name}" >&2 || true
  exit 1
}

docker network create "${name}" >/dev/null
docker volume create "${name}" >/dev/null
docker run -d --name "${name}" --network "${name}" --read-only --tmpfs /tmp --user 2000:2000 \
  -v "${name}:/cache" -p 127.0.0.1::8080 "${image}" >/dev/null
port=$(docker port "${name}" 8080/tcp) || fail "the container does not run"
url=http://${port}

for _ in $(seq 30); do
  curl -fsS -o /dev/null --max-time 2 "${url}/healthz" && break
  sleep 1
done
curl -fsS -o /dev/null --max-time 2 "${url}/healthz" || fail "/healthz does not answer"
echo "ok   /healthz"

# fetch <path> <status> <X-Cache-Status>
fetch() {
  local status cache
  status=$(curl -sS -o "${tmp}/body" -D "${tmp}/headers" -w '%{http_code}' --max-time 60 "${url}$1") || fail "$1: curl failed"
  cache=$(tr -d '\r' <"${tmp}/headers" | awk 'tolower($1) == "x-cache-status:" { print $2 }')
  [[ ${status} == "$2" && ${cache} == "$3" ]] || fail "$1: status ${status} and X-Cache-Status '${cache}', expected $2 and '$3'"
  echo "ok   $1: $2 ${cache}"
}

# cached <path> stores the path on the first request and serves it from the volume on the second.
cached() {
  fetch "$1" 200 MISS
  fetch "$1" 200 HIT
}

# download <registry prefix> <expected prefix of download_url> checks the version list, download JSON and zip.
download() {
  local download_url
  cached "/$1/v1/providers/hashicorp/null/versions"
  jq -e --arg v "${null_version}" 'any(.versions[]; .version == $v)' "${tmp}/body" >/dev/null ||
    fail "/$1: the version list misses ${null_version}"
  cached "/$1/v1/providers/hashicorp/null/${null_version}/download/linux/amd64"
  download_url=$(jq -r .download_url "${tmp}/body")
  [[ ${download_url} == "$2"* ]] || fail "/$1: download_url ${download_url} does not start with $2"
  cached "${download_url}"
}

download opentofu /opentofu/github/
download terraform /terraform/releases/
cached "/nix/${narinfo}"
fetch /nix/00000000000000000000000000000000.narinfo 404 MISS
fetch /nix/00000000000000000000000000000000.narinfo 404 MISS
fetch /foo 403 ""

docker run --rm -i --quiet --network "${name}" -e "CACHE=http://${name}:8080" --entrypoint /bin/sh "${tofu_image}" -eu \
  >"${tmp}/tofu.log" 2>&1 <<'EOF' || { cat "${tmp}/tofu.log" >&2; fail "tofu init through the cache"; }
mkdir /module && cd /module
cat >cache.tfrc <<TFRC
host "registry.opentofu.org" {
  services = { "modules.v1" = "https://registry.opentofu.org/v1/modules/", "providers.v1" = "${CACHE}/opentofu/v1/providers/" }
}
host "registry.terraform.io" {
  services = { "modules.v1" = "https://registry.terraform.io/v1/modules/", "providers.v1" = "${CACHE}/terraform/v1/providers/" }
}
TFRC
cat >main.tf <<'TF'
terraform {
  required_providers {
    null   = { source = "registry.opentofu.org/hashicorp/null" }
    tfnull = { source = "registry.terraform.io/hashicorp/null" }
  }
}
TF
TF_CLI_CONFIG_FILE=/module/cache.tfrc tofu init -input=false -no-color
EOF
echo "ok   tofu init of hashicorp/null from both registries through the cache"

curl -fsS --max-time 10 "${url}/metrics" >"${tmp}/metrics" || fail "/metrics does not answer"
for kind in provider-versions provider-download provider-zip nix; do
  grep -q "^building_block_runner_cache_requests_total{kind=\"${kind}\"," "${tmp}/metrics" || fail "/metrics has no requests of kind ${kind}"
done
docker run --rm -i --quiet --entrypoint promtool "${prometheus_image}" check metrics <"${tmp}/metrics" ||
  fail "promtool check metrics"
echo "ok   /metrics passes promtool check metrics"
