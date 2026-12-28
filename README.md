# Borderline

Borderline checks the claim "your data stays in Canada": it plants fake customers in a Kubernetes app, watches what leaves the cluster, and reports which field went to which vendor, and probably where.

**See it:** https://borderline-phi.vercel.app, with the result below and a sample report. Everything in the sample is invented.

A demo bank with 20 planted leaks and 20 harmless lookalikes, all fake, was searched in two ways:

| | Plain-text search | Borderline's decoder |
|---|---|---|
| Leaks found | 8 of 20 | **15 of 20** |
| Seen as traffic that could not be read | 5 | 5 |
| Missed without a word | 7 | **0** |
| False alarms | 0 in 45 findings | **10 in 90 findings** |

The 10 false alarms are one bug: an address sent in two halves was also joined with halves from other customers. They name the right service, vendor and field, and the wrong customer.

Each column is one run of under a minute with 5 fake customers. The bank was built for this test, so this says nothing about real applications. [docs/RESULTS.md](docs/RESULTS.md) has the details.

```
make demo
```

repeats the decoder's run on a throwaway cluster on your computer. See [Try it](#try-it) for what it needs.

> **Only run this on systems you control.** Borderline reads decrypted traffic. It refuses to start unless the Kubernetes namespace carries an explicit test label, and it is meant for test systems filled with fake data. It is a technical test, not legal advice.

## What it does

It reports "left Quebec" and "left Canada" as separate facts, since data sent to Ontario has done one and not the other. Traffic it cannot read is reported as unreadable, never as safe.

- Fake customers whose every field is a traceable value, with insurance numbers that always fail the checksum.
- A safety guard, checked before anything is read and again during the run.
- An egress proxy that reads requests, and an eBPF sensor that notices traffic skipping it.
- A decoder that finds values under gzip, zlib, base64, hex, percent encoding and JSON escapes, nested up to 8 deep, and values split over two requests. [docs/OWNER_TASK.md](docs/OWNER_TASK.md) walks through it.
- Location grading, with Quebec and Canada kept apart.
- Reports as JSON, HTML and PDF, a [web viewer](web/) that reads a report in your browser and sends it nowhere, baselines and exit codes for CI.
- An operator, a Helm chart and a GitHub Action: [deploy/README.md](deploy/README.md).

## Try it

`make demo` creates a throwaway cluster on your computer, starts a fake bank that leaks on purpose, and prints what left. It needs Linux or WSL with Docker, kind, kubectl, helm, jq and openssl, and no accounts. It took 2 minutes 39 seconds on the owner's computer, with the images already built once. Part of the output, all of it made up:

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
- Zip, zstd, Brotli and PDF content is not opened. The [contract](docs/CONTRACT.md) lists what the decoder misses without saying so.
- An IP address suggests a place and doesn't prove it. It also says nothing about where a vendor stores data.
- Requests are searched, responses are not.
- A test only sees what the app does during that test.

Built with Go, gRPC, PostgreSQL and Kubernetes client-go. I couldn't find another open tool that plants synthetic customers in a Kubernetes app and reports, field by field, which vendor and probable country they reached. Close relatives are in [docs/PRIOR_ART.md](docs/PRIOR_ART.md).

## Tests

`make test` runs with the race detector and skips tests that need a database. `make test-db` runs those too. `make fuzz` invents nested encodings and checks that the planted value is still found.

## How this was made

Claude Code agents, directed by the owner, wrote most of this project, the decoder included. Agents that hadn't built the decoder reviewed it in three rounds, and those that built or reviewed it were told not to open the list of planted leaks. It was scored once, after the last fix. [docs/PROGRESS.md](docs/PROGRESS.md) is the log, and [docs/DEFEND.md](docs/DEFEND.md) answers likely questions.
