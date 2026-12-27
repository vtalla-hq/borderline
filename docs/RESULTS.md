# Results

Every number here comes from a script in this repository. The bank, its customers and its vendors are fake.

## Leaks found in the demo bank, plain-text search

The demo bank has 20 planted leaks and 20 harmless lookalikes. The people writing the detector may not look at the list.

| | Leaks |
|---|---|
| Found, with the right service, vendor, field and request | **8 of 20** |
| Seen as traffic that could not be read | 5 |
| Missed without a word about that request | 7 |
| False alarms, in 45 findings | 0 |

- Of the 20, a proxy can read 16. The other 4 skip it or refuse it. They are among the 5 seen, and Borderline can't say what was in them.
- The search used here only finds values sent as they are. The nested decoder isn't built yet, so this is the score it has to beat.
- The 7 misses are why "no leaks observed" is never shown as "safe". The report does say that this run used the plain-text search.
- One run of about 45 seconds with 5 fake customers, on one node. It says nothing about real applications.

How: the steps in [deploy/README.md](../deploy/README.md#the-demo-bank-with-proxy-and-ebpf), then `python3 demo/answerkey/score.py report.json`.
Machine: Windows 11 laptop with 16 GB of memory, WSL2 Ubuntu, kind with Kubernetes 1.37.0. Date: 2026-12-27. Commit: 874749e. Run: r000-bf569421, 155 captures, 0 dropped events.

**An earlier run the same day found 9 and doesn't count.** One gzipped message was so short that gzip had stored it uncompressed, so a plain search could read it. The demo now sends a longer one. The scorer was also corrected after that run: it now checks the request too, and it counts a refused TLS connection as seen.

## Cost of the sensors

See [internal/proxy/BENCHMARK.md](../internal/proxy/BENCHMARK.md).
