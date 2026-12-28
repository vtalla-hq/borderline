# Progress

For whoever takes over: read this, then `git log`, and trust only what you re-run.

**Rule while the decoder is built or reviewed: nobody opens `demo/`, above all `demo/answerkey`.** The head scores the committed, reviewed decoder once. No tuning afterwards.

| Step | State |
|---|---|
| C1 build the decoder (`internal/match`) | in progress |
| C1 review by a new agent, then fixes and a re-check | next |
| C1 score once against the plain-text search (8 of 20) | waits for the review |
| Site (`web/`) | in progress |
| P1 release check | waits |

## Log

- 2026-12-27: started from `daeffc0`, CI green, repo private.
