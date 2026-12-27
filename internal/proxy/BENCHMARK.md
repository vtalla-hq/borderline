# Proxy benchmark

Written by `internal/proxy/bench.sh` on 2026-12-27. Don't edit.

go1.27.5, linux/amd64, 16 CPUs. App, proxy, collector and vendor are separate processes on one machine, talking TLS over loopback. The collector only counts bytes: no matcher and no database. So this is the cost of the proxy itself, without network delay.

## Added latency

POST with a 2 KiB body, milliseconds. Direct and proxied rounds alternate.

| Case | Requests | Path | p50 | p95 | p99 |
|---|---|---|---|---|---|
| open connection, 1 at a time | 5000 | direct | 0.18 | 0.26 | 0.39 |
| | 5000 | proxy | 0.43 | 0.65 | 0.88 |
| | | **added** | 0.25 | 0.38 | 0.49 |
| open connection, 16 at a time | 20000 | direct | 0.32 | 0.86 | 1.45 |
| | 20000 | proxy | 1.22 | 3.40 | 5.34 |
| | | **added** | 0.90 | 2.54 | 3.89 |
| new connection each time, 1 at a time | 500 | direct | 2.09 | 3.11 | 3.85 |
| | 500 | proxy | 3.79 | 4.84 | 5.47 |
| | | **added** | 1.70 | 1.73 | 1.62 |

## Memory of the proxy process

| Load | Peak resident memory | Time, proxied | Time, direct |
|---|---|---|---|
| idle | 32 MiB | | |
| the small requests above | 47 MiB | | |
| one 1 GiB body | 46 MiB | 5.2 s | 2.0 s |
| 32 bodies of 64 MiB at once | 75 MiB | 6.0 s | 0.7 s |
