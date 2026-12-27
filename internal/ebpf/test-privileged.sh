#!/usr/bin/env bash
# Runs the eBPF tests as root in a throwaway container without a network.
# Needs Linux with BTF, Go and Docker. Usage: internal/ebpf/test-privileged.sh [go test flags]
set -euo pipefail
image=postgres:18.7-alpine3.25 # any small image with a shell and ip; the Makefile uses this one
dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
cd "$(dirname "$0")"
CGO_ENABLED=0 go test -c -o "$dir/ebpf.test" .
flags=()
for f in "${@:--v}"; do flags+=("-test.${f#-}"); done
# The addresses are reserved for documentation. Putting them on lo keeps everything local.
docker run --rm --privileged --network none --cgroupns private --memory 512m \
  --sysctl net.ipv6.conf.all.disable_ipv6=0 -e BORDERLINE_EBPF_TEST=1 \
  -v "$dir/ebpf.test:/ebpf.test:ro" --user 0 --entrypoint sh "$image" -c '
    ip link set lo up
    for a in 203.0.113.9 203.0.113.66 203.0.113.77 203.0.113.88 10.96.0.7 10.96.0.10; do ip addr add $a/32 dev lo; done
    ip -6 addr add 2001:db8::9/128 dev lo
    exec /ebpf.test "$@"' sh "${flags[@]}"
