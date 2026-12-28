# Defend it: 20 questions about this code

Practise aloud, with the file open at the line given. Line numbers were checked when this page was written; if the code
moved, search for the function name.

## The idea

**1. What does this do, in one sentence?**
It plants fake customers in a Kubernetes test app, watches what leaves, and reports which personal field went to which vendor,
and probably in which country.
`README.md:3`

**2. Isn't reading decrypted traffic dangerous?**
Yes, so it refuses to start unless a person has labelled the namespace as a test system. Code that reads traffic needs a `Pass`,
and only the check can make a valid one. The check repeats during a run. It prevents mistakes, not misuse.
`internal/guard/guard.go:45`, `internal/guard/guard.go:62`, `docs/decisions/0003-guard-pass.md:9`

**3. Has this been done before?**
Every part exists somewhere, and close relatives are listed. I couldn't find another open tool that puts them together for a
Kubernetes app, field by field.
`docs/PRIOR_ART.md:15`

**4. Does a clean report prove the data stays in Canada?**
No. The wording is "no leaks observed", never "safe". Hashed or encrypted data has no marker to find, and an app only leaks what it
does during the test. It also isn't legal advice.
`internal/model/report.go:162`, `docs/CONTRACT.md:260`

## Fake people and matching

**5. How do you know a value in the traffic is yours?**
Each fake value is generated so that no other person, field or recent run has it. The value is the marker. A hidden tag inside a
postal code would be rejected by the app's own checks.
`docs/decisions/0002-values-are-the-markers.md:3`, `internal/people/people.go:123`

**6. Could a fake insurance number belong to a real person?**
The checksum is always wrong, so it can't be a valid number. Phone numbers are from the range reserved for fiction.
`internal/people/people.go:303`, `internal/people/people.go:213`

**7. Apps reformat values. What about "5145550142"?**
Each field has a list of usual spellings, and all are searched. A format that isn't on the list is missed.
`internal/people/people.go:165`

**8. How do you search a body that doesn't fit in memory?**
In windows. The end of each window is searched again with the next one, so a value cut in two is still found.
`internal/match/plaintext.go:47`, `internal/match/plaintext.go:50`, `internal/match/layer.go:153`

**9. How does the decoder handle a value inside gzip inside base64 inside JSON?**
Each layer is a streaming sliding window. The root layer sees the base64 run in the JSON string and opens four child layers (offsets 0 to 3, because four base64 characters make three bytes); if JSON escapes sit inside the run, an unescape layer undoes them and takes over the decoder. Offset 0 emits raw gzip bytes (`1f 8b 08`), which an `iter.Pull` coroutine decompresses into a `gzip` child layer where the Wu-Manber index finds the value. Four caps bound one scan: `MaxDepth` (8 layers), 256 open layers, `MaxDecodedBytes` (64 MiB decompressed, with 256 bytes charged per stream), and a child-layer work budget; hitting a cap records `limit_reached`, stops decoding, and still scans the raw body.
`internal/match/decoder.go:93`, `internal/match/runs.go:166`, `internal/match/inflate.go:212`, `internal/match/inflate.go:348`, `docs/OWNER_TASK.md:5`

**10. What does the tool do when it can't read something?**
It says so, as loudly as for a leak. Unread traffic, a dead sensor or lost events all make the run "incomplete".
`internal/model/report.go:185`

## Seeing the traffic

**11. How do you read HTTPS?**
The app is set up to use a proxy and to trust its test certificate authority. The proxy opens the encryption, reads the request
and passes it on. The authority is new each time the proxy starts.
`internal/proxy/tunnel.go:169`, `internal/proxy/ca.go:35`

**12. What if an app refuses the proxy's certificate?**
That is certificate pinning. The connection fails, and the report lists it as TLS that could not be opened.
`internal/proxy/tunnel.go:199`

**13. Why do you need eBPF as well?**
An app can ignore the proxy settings. Small kernel programs see every connection a pod opens, so traffic that skips the proxy is
still listed. They show where it went, not what was in it.
`internal/ebpf/sensor_linux.go:334`, `internal/ebpf/routes.go:72`

**14. What can eBPF not see here?**
Connections opened before the sensor started, raw sockets, and names inside DNS queries. HTTP/3 shows up only as a UDP connection.
`internal/ebpf/routes.go:4`

**15. Why does the sensor run as root?**
Kubernetes gives added capabilities to root only. Everything except three capabilities is dropped, it isn't privileged, and its file system
is read-only. No other part has extra rights, and a test checks that.
`deploy/README.md:69`

## Where it went

**16. How do you decide the country?**
If the vendor's own address names a region, that is "confirmed". If only a location database says so, "likely". Networks that
answer from many places are "unknown". When name and database disagree, the name wins and the report shows both.
`internal/geo/geo.go:84`

**17. Why are Quebec and Canada separate answers?**
Quebec's Law 25 is about data leaving Quebec. Data sent to Ontario has left Quebec and not Canada. One yes or no would hide that.
`internal/geo/geo.go:136`

## Proof, limits and hindsight

**18. How good is it?**
The decoder found 15 of 20 planted leaks, listed the other 5 as unread, and missed none. A plain-text search found 8 and missed 7.
But 10 of the decoder's 90 findings were wrong: it joined halves of two customers' addresses. That bug was found after the score, so it
is published and not fixed. Each is one short run on a demo bank built for the test, so it isn't a rate for real apps. An earlier plain-text run said 9,
but one was luck: a message too short to be compressed, so the demo was fixed and rerun.
`docs/RESULTS.md:5`

**19. What breaks first under load?**
One collector serves one run. When it is slow, gRPC makes the sensors wait, and after a limit the proxy lets the request through
and marks the body as cut short. The cost of the proxy was measured on one machine.
`internal/proxy/sensor/link.go:251`, `internal/proxy/sensor/link.go:306`, `internal/collector/collector.go:170`, `internal/proxy/BENCHMARK.md:1`

**20. Did AI write this, and what would you do differently?**
Say it plainly: Claude Code agents wrote most of the code and tests, the nested decoder included, directed by the owner, and you can
walk through how the decoder works from `docs/OWNER_TASK.md`. Differently: fake vendors built alongside the tool make an easy target,
so next you would test an open-source app written outside this repo.
`docs/OWNER_TASK.md:1`, `docs/PROGRESS.md:7`
