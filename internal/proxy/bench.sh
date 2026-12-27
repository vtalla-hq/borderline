#!/usr/bin/env bash
# Measures the proxy's added latency and memory and rewrites BENCHMARK.md. Linux only.
set -euo pipefail
cd "$(dirname "$0")"
BORDERLINE_BENCH_OUT="$PWD/BENCHMARK.md" go test -count=1 -timeout 9m -run '^TestMeasure$' -v .
cat BENCHMARK.md
