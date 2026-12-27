#!/usr/bin/env bash
# Makes the certificates that the sensors and the collector check each other with, and
# stores them as Secrets. Usage: deploy/make-certs.sh <release-namespace> <test-namespace>
# The CA key is thrown away: to renew after 90 days, run this again and restart the sensors.
set -euo pipefail
umask 077
release="${1:?release namespace}" test="${2:?test namespace}"
dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
new_key=(-newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 90)

openssl req -x509 "${new_key[@]}" -subj "/CN=borderline sensor CA" -keyout "$dir/ca.key" -out "$dir/ca.crt" 2>/dev/null
issue() { # name namespace usage alt-name
  openssl req -x509 -CA "$dir/ca.crt" -CAkey "$dir/ca.key" "${new_key[@]}" -subj "/CN=borderline-$1" \
    -addext "basicConstraints=critical,CA:FALSE" -addext "extendedKeyUsage=$3" -addext "subjectAltName=DNS:$4" \
    -keyout "$dir/$1.key" -out "$dir/$1.crt" 2>/dev/null
  kubectl -n "$2" create secret generic "borderline-$1-tls" --dry-run=client -o yaml \
    --from-file=tls.crt="$dir/$1.crt" --from-file=tls.key="$dir/$1.key" --from-file=ca.crt="$dir/ca.crt" | kubectl apply -f -
}
issue collector "$release" serverAuth "borderline-collector.$release.svc"
issue ebpf "$release" clientAuth borderline-ebpf
issue proxy "$test" clientAuth borderline-proxy
