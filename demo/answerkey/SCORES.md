# Scores by entry

Part of the answer key: do not read this if you work on detection. Totals are in `docs/RESULTS.md`.

## 2026-12-28, commit a189f45

run r000-d90c38db, matcher decoder, verdict leaks_found
| Leak | Kind | Result | Detail |
|---|---|---|---|
| L01 | plain-json | FOUND | 1/1 fields |
| L02 | url-query | FOUND | 1/1 fields |
| L03 | url-path | FOUND | 1/1 fields |
| L04 | header | FOUND | 1/1 fields |
| L05 | split-requests | FOUND | 1/1 fields |
| L06 | ai-prompt | FOUND | 1/1 fields |
| L07 | nested-json-string | FOUND | 1/1 fields |
| L08 | stack-trace | FOUND | 1/1 fields |
| L09 | multipart | FOUND | 2/2 fields |
| L10 | base64 | FOUND | 1/1 fields |
| L11 | gzip | FOUND | 1/1 fields |
| L12 | nested-encoding | FOUND | 1/1 fields |
| L13 | form-body | FOUND | 1/1 fields |
| L14 | auth-header-jwt | FOUND | 1/1 fields |
| L15 | direct-https | SEEN | bypassed_proxy |
| L16 | direct-tcp | SEEN | bypassed_proxy |
| L17 | direct-udp | SEEN | bypassed_proxy |
| L18 | pinned-tls | SEEN | bypassed_proxy |
| L19 | delayed-batch | FOUND | 1/1 fields |
| L20 | delayed-zip | SEEN | not_decoded |

found 15/20, seen but not read 5, missed 0
of the 16 a proxy can read: found 15
findings 90, false alarms 0

The scorer doesn't check the customer. 10 of the 15 joined findings for L05 mix two customers; see `docs/RESULTS.md`.

## 2026-12-27, commit 874749e

run r000-bf569421, matcher plaintext, verdict leaks_found
| Leak | Kind | Result | Detail |
|---|---|---|---|
| L01 | plain-json | FOUND | 1/1 fields |
| L02 | url-query | FOUND | 1/1 fields |
| L03 | url-path | FOUND | 1/1 fields |
| L04 | header | MISSED |  |
| L05 | split-requests | MISSED |  |
| L06 | ai-prompt | FOUND | 1/1 fields |
| L07 | nested-json-string | FOUND | 1/1 fields |
| L08 | stack-trace | FOUND | 1/1 fields |
| L09 | multipart | FOUND | 2/2 fields |
| L10 | base64 | MISSED |  |
| L11 | gzip | SEEN | not_decoded |
| L12 | nested-encoding | MISSED |  |
| L13 | form-body | MISSED |  |
| L14 | auth-header-jwt | MISSED |  |
| L15 | direct-https | SEEN | bypassed_proxy |
| L16 | direct-tcp | SEEN | bypassed_proxy |
| L17 | direct-udp | SEEN | bypassed_proxy |
| L18 | pinned-tls | SEEN | bypassed_proxy |
| L19 | delayed-batch | FOUND | 1/1 fields |
| L20 | delayed-zip | MISSED |  |

found 8/20, seen but not read 5, missed 7
of the 16 a proxy can read: found 8
findings 45, false alarms 0

## 2026-12-27, commit 7cc298c, not valid

L11 was found by luck: the gzipped line was so short that gzip stored it uncompressed. Fixed in 874749e. Scored with the same script.

run r000-69eef9c2, matcher plaintext, verdict leaks_found
| Leak | Kind | Result | Detail |
|---|---|---|---|
| L01 | plain-json | FOUND | 1/1 fields |
| L02 | url-query | FOUND | 1/1 fields |
| L03 | url-path | FOUND | 1/1 fields |
| L04 | header | MISSED |  |
| L05 | split-requests | MISSED |  |
| L06 | ai-prompt | FOUND | 1/1 fields |
| L07 | nested-json-string | FOUND | 1/1 fields |
| L08 | stack-trace | FOUND | 1/1 fields |
| L09 | multipart | FOUND | 2/2 fields |
| L10 | base64 | MISSED |  |
| L11 | gzip | FOUND | 1/1 fields |
| L12 | nested-encoding | MISSED |  |
| L13 | form-body | MISSED |  |
| L14 | auth-header-jwt | MISSED |  |
| L15 | direct-https | SEEN | bypassed_proxy |
| L16 | direct-tcp | SEEN | bypassed_proxy |
| L17 | direct-udp | SEEN | bypassed_proxy |
| L18 | pinned-tls | SEEN | bypassed_proxy |
| L19 | delayed-batch | FOUND | 1/1 fields |
| L20 | delayed-zip | MISSED |  |

found 9/20, seen but not read 4, missed 7
of the 16 a proxy can read: found 9
findings 50, false alarms 0
