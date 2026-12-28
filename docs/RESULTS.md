# Results

Every number here comes from a script in this repository. The bank, its customers and its vendors are fake.

## Leaks found in the demo bank

The demo bank has 20 planted leaks and 20 harmless lookalikes. The agents that wrote and reviewed the detector were told not to open the list, and each reported that it hadn't.

| | Plain-text search | Decoder |
|---|---|---|
| Found, with the right service, vendor, field and request | 8 of 20 | **15 of 20** |
| Seen as traffic that could not be read | 5 | 5 |
| Missed without a word about that request | 7 | **0** |
| False alarms | 0 in 45 findings | **10 in 90 findings** |
| Run | r000-bf569421 | r000-d90c38db |
| Captures, dropped events | 155, 0 | 155, 0 |
| Commit | 874749e | a189f45 |
| Date | 2026-12-27 | 2026-12-28 |

What the decoder didn't find:

- Four leaks skip the proxy or refuse it, so nobody can search them. They are listed as connections that bypassed the proxy.
- One is a zip file, which the decoder doesn't open. It is listed as not decoded.

The false alarms:

- All 10 come from one leak, a street address sent in two requests. The decoder joined the start of one customer's address with the end of an earlier customer's, as in `4867 rue Imaginaire-Kokopa`, which was never sent. The street name alone counts as a way to write the address, so the number in front of it wasn't compared.
- They name the right service, vendor and field, and the wrong customer. The five correct joins, one per customer, were found too, so the leak itself counts as found.
- The bug is still there. The decoder is not changed after its score. A fix would have to compare the number as well.
- `score.py` prints 0 false alarms, because it checks the field, service, vendor and request, and not the customer. None of the 20 lookalikes was reported. A reviewer found the 10 by recomputing the score with its own script, which agreed on the other three numbers.

How far to trust this:

- Each column is one run of under a minute with 5 fake customers, on one node. It says nothing about real applications. `make demo` as a whole took 2 minutes 39 seconds with the images already built.
- The bank was built for this test, by the same kind of AI agents that built the decoder. An app written by someone else would be harder.
- The decoder went through three review rounds and was scored once, after the last fix. It has not been changed since. The bank, its vendors, its driver and the scorer were the same in both runs.
- The verdict of both runs is "leaks found" with an incomplete picture. "No leaks observed" would still not mean safe.

How: `make demo`, then `python3 demo/answerkey/score.py report.json`. For the plain-text column, set `matcher: plaintext` in `deploy/sample/demo-bank.yaml`.
Machine: Windows 11 laptop with 16 GB of memory, WSL2 Ubuntu, kind with Kubernetes 1.37.0.

**An earlier plain-text run on 2026-12-27 found 9 and doesn't count.** One gzipped message was so short that gzip had stored it uncompressed, so a plain search could read it. The demo now sends a longer one. The scorer was also corrected after that run: it now checks the request too, and it counts a refused TLS connection as seen.

## Checks of the decoder

On commit 5d861e3, 2026-12-28, same machine, Go 1.27, 4 threads.

| Check | Command | Result |
|---|---|---|
| Tests with the race detector | `go test -race -count=1 -v ./internal/match` | 317 passed, none skipped, 123 s |
| Fuzzing | `go test ./internal/match -run '^$' -fuzz '^FuzzDecoder$' -fuzztime 5m -parallel 4 -fuzzminimizetime 5x` | 949,180 runs, no failure |

An earlier 5-minute run failed. That failure and the bugs found in the reviews were fixed before the score; [PROGRESS.md](PROGRESS.md) lists them.

## Cost of the proxy

See [internal/proxy/BENCHMARK.md](../internal/proxy/BENCHMARK.md).
