# Borderline

> **Only run this on systems you control.** Borderline reads decrypted traffic. It refuses to start unless the Kubernetes namespace carries an explicit test label, and it is meant for test systems filled with fake data. It is a technical test, not legal advice.

Borderline checks the claim "your data stays in Canada". It plants fake customers in a Kubernetes app, watches what leaves the cluster, and reports which field went to which vendor, and probably where.

It reports "left Quebec" and "left Canada" as separate facts, since data sent to Ontario has done one and not the other. Traffic it cannot read is reported as unreadable, never as safe.

## Status

In progress. Working now:

- fake customers whose every field is a traceable value, with insurance numbers that always fail the checksum
- the safety guard
- the collector (gRPC), plain-text matcher, PostgreSQL storage and JSON report
- accepted-leak baselines and exit codes for CI

Not built yet: the egress proxy, eBPF sensor, nested decoder, location grading, web viewer and operator. Until the sensors exist, `borderline run` has no traffic to look at.

## Try it

Needs Go 1.27, Docker and make.

```
make build
./bin/borderline people --count 2     # needs no cluster and no database
make test-db                          # all tests, with a throwaway PostgreSQL
```

A run needs a namespace that you have labelled yourself:

```
kubectl label namespace bank-test borderline.vtalla-hq.github.io/test-namespace=true
```

[docs/CONTRACT.md](docs/CONTRACT.md) has every flag, exit code and file format. See a [sample report](docs/examples/report.json) (synthetic).

## How it works

```
fake people --> your app --> egress proxy --> vendors
                   |              |
                   |              | requests (gRPC)
                   | eBPF:        v
                   +----------> collector --> matcher --> PostgreSQL --> report
                   connections that
                   skip the proxy
```

## Limits

- Hashed, encrypted or paraphrased data has no marker to find.
- An IP address suggests a place and doesn't prove it. It also says nothing about where a vendor stores data.
- Requests are searched, responses are not.
- A test only sees what the app does during that test.

Built with Go, gRPC, PostgreSQL and Kubernetes client-go. I couldn't find another open tool that plants synthetic customers in a Kubernetes app and reports, field by field, which vendor and probable country they reached. Close relatives are in [docs/PRIOR_ART.md](docs/PRIOR_ART.md).

## Tests

`make test` runs with the race detector and skips tests that need a database. `make test-db` runs those too. Decoder tests are skipped until the decoder is built; [docs/OWNER_TASK.md](docs/OWNER_TASK.md) explains it.
