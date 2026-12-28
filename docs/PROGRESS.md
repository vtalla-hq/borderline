# Progress

For whoever takes over: read this, then `git log`, and trust only what you re-run.

The decoder was scored once on 2026-12-28. **It must not be tuned to the answer key afterwards.** While it was built and reviewed, nobody was to open `demo/`.

| Step | State |
|---|---|
| C1 build the decoder (`internal/match`) | done, `2b54797` |
| C1 review by a new agent, then fixes and a re-check | done after three rounds, `5d861e3` |
| C1 score once against the plain-text search (8 of 20) | done: 15 of 20, with 10 wrong findings of 90 |
| Site (`web/`) | live |
| P1 release check | waits |

## Log

- 2026-12-27: started from `daeffc0`, CI green, repo private.
- 2026-12-27: started two agents, told both never to open `demo/` and not to push. Titles in T3 Code:
  - "Borderline C1: build the decoder" (Opus 5.6 high), owns `internal/match`, `cmd/borderline/main_test.go` and the matcher lines of `run.go`. Task id ends `cf3a233f-614a-4cef-9794-2a68d9de1a7d`.
  - "Borderline site: lead with the finding" (Gemini 4 Neon high), owns `web/`. Scores live in `web/src/results.ts`; the decoder's entry stays empty until the head has scored it. Task id ends `c0525f39-c022-4d1c-8051-6ca3f4045ab5`.
- Next for the head: run each agent's checks again, then start a new Opus reviewer for the decoder and an Opus reviewer for the site.
- 2026-12-27: site agent finished; the head reran build, unit and e2e tests (pass) and made the border lines wait until they are on screen. Next for the site: Opus review ("Borderline site: review"), then fixes, then push. Commit `af90805` has a cut-off subject ("Lead"); reword it before the push, once no agent is running.
- 2026-12-27: Opus reviewed the site (11 findings, 4 of them high or clear bugs). All fixed by the head; 41 unit tests and 16 e2e tests pass (2 phone copies skip by design). The site is held back from pushing until the decoder is scored, because its text says the decoder is still being built. When filling in `web/src/results.ts`, take screenshots at 390 and 1440 px and have the result re-checked.
- 2026-12-27: decoder built. The head's own rerun at `2b54797`: `go test -race -count=1 -v ./internal/match` 296 pass, 0 skipped, 142 s; other packages pass; lint 0 issues. Two reviewers started on private copies: "Borderline C1: Opus review of the decoder" and "Borderline C1: Neon second review of the decoder". The head is repeating the 5-minute fuzz.
- To do after the review: README lines about the decoder, `deploy/README.md`, `OWNER_TASK.md` as a walkthrough, `DEFEND.md` questions 9, 18 and 20, `FuzzDecoder` in CI and the Makefile, several `Content-Encoding` headers in `collector.go`, `matcher: decoder` in `deploy/sample/demo-bank.yaml`.
- 2026-12-27: head made the decoder the default matcher (flag, CRD, demo), added `FuzzDecoder` to CI and the Makefile, and joined repeated `Content-Encoding` headers. Operator tests, helm lint and the database tests of `cmd/borderline`, `collector` and `store` pass. Still to do: the docs listed above.
- 2026-12-27: **the head's 5-minute fuzz failed after 219 s** (the builder's own run was clean). Input: `internal/match/testdata/fuzz/FuzzDecoder/26f7f30c5b2259ef`, not committed until it passes. Only the small test window loses the value, and a gap is reported. Cause: `startRun`/`decodeRuns` in `runs.go`. A base64 run inside an escape layer counts as `duplicate` (left to the parent) until an escape turns up. If the earliest escape is more than half a window into the run, the parent decodes the start and the child only the rest, so compressed data across that point is cut. At the normal window size, `form(b64(form(zlib(30 KB))))` still finds the value but reports a false gap. To be fixed together with the reviewers' findings.
- 2026-12-27: Neon's black-box review: 208 of 214 cases pass. Test file: WSL `~/borderline-c1-neon/internal/match/blackbox_review_test.go`. The head's decisions, made from the spec alone:
  - Fix: a body starting `1f 8b` without the method byte `08` is reported as damaged gzip.
  - Fix: account digits inside a long hex ID are reported as a leak, which OWNER_TASK.md says they aren't.
  - Keep: a planted name or email inside a longer word still counts, since CONTRACT.md section 4 asks for byte-for-byte matches and the values are unique.
  - Keep, documented: zlib in the middle of binary data, and a value cut in three.
  - Next: the Opus review, then one agent fixes everything together.
- 2026-12-27: Opus review: 7 bugs, among them silent misses in protobuf (OTLP) logs that the plain-text search finds, and false leaks from joining unrelated requests. Tests: WSL `~/borderline-c1-review/internal/match/c1_*_test.go`. "Borderline C1: fix the review findings" (a new Opus agent) is fixing those, the fuzz failure and Neon's two; it owns `internal/match`. After it: a fresh re-check by a new agent (round 2 of at most 3), then the single scoring run.
- 2026-12-28: all 11 findings fixed, `ad893dc` to `c488b60`. The head's rerun: race suite 315 pass, 0 skipped, 99 s; other packages and lint clean; database tests of `cmd/borderline`, `collector` and `store` pass. Running: "Borderline C1: fresh re-check of the decoder" (new Opus agent, verdict: ready to score or not) and the head's own 5-minute fuzz.
- Scoring plan, once the re-check says ready: commit everything, `deploy/demo.sh report.json` under `flock /tmp/heavy.lock` in WSL, then `python3 demo/answerkey/score.py report.json` once. Nobody opens the key itself. No decoder change after that.
- 2026-12-28: the head's 5-minute fuzz on `c488b60` is clean (773,393 runs). The re-check stopped at a usage limit and was resumed at 05:55 in the same thread; its tests are in WSL `~/borderline-c1-recheck/internal/match/rc_*_test.go`.
- 2026-12-28: Neon wrote the decoder walkthrough and updated DEFEND, CONTRACT and `deploy/README.md` (`6f494be`, `513fd32`, `c2073d0`); the head read them against the code and corrected one sentence. History scan at `a4095c1`: gitleaks clean, no personal data, noreply author on every commit; repeat it after the last commit. Left for the score: `TODO-SCORE` in DEFEND question 18, README, RESULTS, `web/src/results.ts`. Check the line links again if `internal/match` changes.
- 2026-12-28: re-check verdict "not ready" for one bug: base64 with CRLF line breaks was cut when a window ended between the two characters. Up to 20% of 278 KB mail bodies lost their value, always with a gap; 27 of 20,400 uncompressed ones aimed at the edge, without one. Fixed as the re-checker proposed, with a test at every offset. A formula such as `x^2` no longer counts as zlib. Two kinds of false gap (exactly 8 layers; zlib in base64 stored inside gzip) and the slower joins for a busy sender are documented, not fixed. For a 12 KB log request the head measured on average 9.6 ms with 180 markers and 78.5 ms with 1,260, against 1 to 2 ms with no sender.
- After the fixes: race suite 317 pass, 0 skipped, 123 s; other packages and lint clean; the re-checker's own tests rerun by the head. Final 5-minute fuzz running. This was the third and last round. Next: the single scoring run.
- 2026-12-28: final 5-minute fuzz clean (949,180 runs). The re-checker's CRLF test, rerun by the head: 0 lost, 0 false gaps. **Scored once**: `deploy/demo.sh` from a clean clone of `a189f45`, run r000-d90c38db, 155 captures, 0 dropped, then `python3 demo/answerkey/score.py report.json`: found 15 of 20, seen but not read 5, missed 0, false alarms 0 in 90 findings. The bank, vendors, driver and scorer are unchanged since the baseline run at `874749e`. The report's sha256 starts `0896968b9111`; it is in WSL at `~/borderline-score/report.json`.
- Next: site checks with the real score, a second look by a new agent, push, CI, live page, fresh-clone test, last history scan.
- 2026-12-28: pushed `50a080c`; the site is live. A fresh clone of it passes `go test -race -count=1 ./...` with a database. Final check by a new Neon agent: its own script gives the same 15, 5 and 0. It also found that **10 of the 90 findings join halves of two customers' addresses** (leak L05), which `score.py` doesn't notice. The head confirmed it from the report. Published as 10 false alarms in README, RESULTS, DEFEND, the walkthrough and the site. Not fixed, because the decoder must not change after its score. Also corrected: 17 moved line links, "both sensors" (the proxy alone was measured), the demo's running time.
