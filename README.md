# Borderline

> **Only run this on systems you control.** Borderline reads decrypted traffic. It refuses to start unless the Kubernetes namespace carries an explicit test label, and it is meant for test systems filled with fake data. It is a technical test, not legal advice.

Borderline checks the claim "your data stays in Canada". It plants fake customers in a Kubernetes app, watches what leaves the cluster, and reports which field went to which vendor, and probably where.

It reports "left Quebec" and "left Canada" as separate facts, since data sent to Ontario has done one and not the other. Traffic it cannot read is reported as unreadable, never as safe.

**See a sample report:** https://borderline-phi.vercel.app. Choose "View the synthetic demo"; everything in it is invented. A report you open there is read in your browser and not sent anywhere.

## Status

It runs end to end in Kubernetes. In a demo bank with 20 planted leaks it found 8, saw 5 more as traffic it could not read, missed 7 and raised no false alarms. That is with a plain-text search. The decoder for nested encodings isn't built yet. [docs/RESULTS.md](docs/RESULTS.md) has the details.

Working:

- fake customers whose every field is a traceable value, with insurance numbers that always fail the checksum
- the safety guard
- an egress proxy that reads requests, and an eBPF sensor that notices traffic skipping it
- location grading, with Quebec and Canada kept apart
- reports as JSON, HTML and PDF, a [web viewer](web/), baselines and exit codes for CI
- an operator, a Helm chart and a GitHub Action: [deploy/README.md](deploy/README.md)

## Try it

`make demo` creates a throwaway cluster on your computer, starts a fake bank that leaks on purpose, and prints what left. It needs Linux or WSL with Docker, kind, kubectl, helm, jq and openssl, and no accounts. It took 2 minutes 15 seconds on the author's computer, with the images already built once. Part of the output, all of it made up:

| Field | From | To | Left Quebec | Left Canada |
|---|---|---|---|---|
| street_address | support | ai.us-west-2.vendor.example | yes (confirmed) | yes (confirmed) |
| account_number | web | hooks.ca-west-1.vendor.example | yes (confirmed) | no (confirmed) |
| email | web | analytics.vendor.example | unknown | unknown |

Without a cluster (Go 1.27):

```
make build
./bin/borderline people --count 2
```

A run needs a namespace that you have labelled yourself:

```
kubectl label namespace bank-test borderline.vtalla-hq.github.io/test-namespace=true
```

[docs/DEFEND.md](docs/DEFEND.md) answers 20 questions about the code, and [docs/decisions/](docs/decisions/) explains the main choices. [docs/CONTRACT.md](docs/CONTRACT.md) has every flag, exit code and file format. See a [sample report](docs/examples/report.json) (synthetic).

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
