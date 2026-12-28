# Decoder walkthrough

This is a guide to the finished decoder in `internal/match/`, written for you to walk through in interviews. Claude Code agents built it and reviewed it; this page explains how it works, where each decision lives in the code, and what it still misses.

## The problem

An app wants to send this to a logging vendor:

```json
{"customer": {"postal_code": "H2X 1Y4"}}
```

The logging library compresses it (gzip), turns the bytes into text (base64), and puts that text in another JSON message:

```json
{"level": "info", "event": {"payload": "H4sIAAAAAAAA/..."}}
```

The postal code has left the building, but searching the traffic for `H2X 1Y4` finds nothing. The decoder undoes the layers and finds it:

```text
root layer (raw JSON)
  └─ base64 layer (offset 0 of "H4sI...") -> bytes 1f 8b 08 ...
       └─ gzip layer (inflater coroutine) -> {"customer": {"postal_code": "H2X 1Y4"}}
            └─ Hit: H2X 1Y4, Steps: ["base64", "gzip"]
```

## One request, step by step

Follow that JSON body from the collector to a finding:

1. **The collector streams the body.** [internal/collector/collector.go:105](../internal/collector/collector.go#L105) scans the URL and each header, records `Content-Type` and `Content-Encoding`, then hands the body to [internal/collector/collector.go:170](../internal/collector/collector.go#L170). `body()` opens an `io.Pipe()` and feeds incoming gRPC frames (at most 65,536 bytes each) while a goroutine runs `s.matcher.Scan(ctx, in)` ([internal/collector/collector.go:232](../internal/collector/collector.go#L232)). The whole body is never held in memory.
2. **`Decoder.Scan` creates a root layer.** [internal/match/decoder.go:93](../internal/match/decoder.go#L93) sets up a `scan` struct (shared by every layer of this request) and a `root` layer, reads `in.Body` in 32 KiB chunks, and pushes each chunk into `root.write` ([internal/match/decoder.go:119](../internal/match/decoder.go#L119)).
3. **The root window runs every pass in order.** When `root.win` fills to `d.window` (or at EOF), `layer.process` ([internal/match/layer.go:129](../internal/match/layer.go#L129)) runs the passes on the window:
   ```go
   l.search(limit)
   l.inflate(limit, last)
   for i := range l.escapes { l.openEscapes(&l.escapes[i], limit) }
   for i := range l.runs    { l.decodeRuns(&l.runs[i], limit, last) }
   for i := range l.escapes { l.unescape(&l.escapes[i], limit, last) }
   l.findEdges(limit, last)
   ```
   ([internal/match/layer.go:134](../internal/match/layer.go#L134)). In the root layer, `index.find` ([internal/match/index.go:106](../internal/match/index.go#L106)) checks all markers in one pass using the Wu-Manber algorithm. `H2X 1Y4` is compressed inside `"H4sI..."`, so nothing matches yet.
4. **The base64 run opens child layers.** `decodeRuns` ([internal/match/runs.go:75](../internal/match/runs.go#L75)) skips past `{"level":"info",...,"payload":"` and sees a run of base64 characters starting at `H4sI...`. `startRun` ([internal/match/runs.go:166](../internal/match/runs.go#L166)) opens four child `base64` layers for starting offsets `0..3` ([internal/match/runs.go:199](../internal/match/runs.go#L199)). Offset `0` decodes `H4sI...` into raw gzip bytes (`1f 8b 08 ...`) and calls `d.to.write(...)` ([internal/match/runs.go:245](../internal/match/runs.go#L245)). If the JSON had escaped slashes (`\/`) or `\n` inside the base64 string, `unescape` ([internal/match/layer.go:233](../internal/match/layer.go#L233)) would undo them into a `json` layer and `handDown` ([internal/match/runs.go:127](../internal/match/runs.go#L127)) would hand the running base64 decoder over at the escape.
5. **The `base64` layer spots gzip and decompresses it.** Inside that child layer, `inflate` ([internal/match/inflate.go:47](../internal/match/inflate.go#L47)) sees `1f 8b 08` at byte 0. `openAt` ([internal/match/inflate.go:107](../internal/match/inflate.go#L107)) opens a `gzip` child layer and feeds bytes to an `inflater` coroutine ([internal/match/inflate.go:212](../internal/match/inflate.go#L212)). `copy` ([internal/match/inflate.go:348](../internal/match/inflate.go#L348)) reads decompressed chunks and pushes `{"customer": {"postal_code": "H2X 1Y4"}}` into the `gzip` layer.
6. **The `gzip` layer finds the postal code.** `layer.search` ([internal/match/layer.go:175](../internal/match/layer.go#L175)) matches `H2X 1Y4`, checks `standsAlone` ([internal/match/index.go:138](../internal/match/index.go#L138)), and calls `s.hit`:
   ```go
   if old, ok := s.hits[marker]; !ok || len(h.Steps) < len(old.Steps) {
       h.Marker = s.d.markers[marker]
       s.hits[marker] = h
   }
   ```
   ([internal/match/decoder.go:191](../internal/match/decoder.go#L191)). That keeps at most one hit per marker, with the fewest steps — here `["base64", "gzip"]`.
7. **Close, join, and store.** At EOF, `root.close()` flushes every open child layer ([internal/match/decoder.go:127](../internal/match/decoder.go#L127)), `d.memory.join(s)` checks for values split across two requests ([internal/match/decoder.go:131](../internal/match/decoder.go#L131)), and `collector.scan` turns `res.Hits` into findings and `res.Gaps` into unreadable entries ([internal/collector/collector.go:236](../internal/collector/collector.go#L236)).

## How the hard parts work

### The sliding window
Every layer keeps a fixed-size buffer `win`, at least `minWindow` (16 KiB) and at least `8 * look`, where `look = longestMarker + 2*ExcerptContext` ([internal/match/decoder.go:85](../internal/match/decoder.go#L85)). `ExcerptContext` is 32 bytes ([internal/match/match.go:37](../internal/match/match.go#L37)). When `win` fills, `process` stops `look` bytes short of the end, then slides the buffer forward keeping `look` bytes behind the frontier:

```go
drop := min(limit, l.runs[0].at, l.runs[1].at) - l.s.d.look
l.base += int64(drop)
l.win = l.win[:copy(l.win, l.win[drop:])]
```
([internal/match/layer.go:153](../internal/match/layer.go#L153)). Every byte is therefore checked with at least `look` bytes on both sides (or the stream edge), so a value cut across two reads is always whole inside one window, along with its 32-byte excerpt on each side.

### Base64 without a header, and the four starting points
Nothing in JSON or a URL path like `/v1/t/SGVsbG8` announces base64. `base64Runs` accepts both standard (`+/`) and URL-safe (`-_`) alphabets at once ([internal/match/runs.go:22](../internal/match/runs.go#L22)). `runner.end` follows any unbroken run, skipping MIME line breaks that fall on a multiple of 4 characters ([internal/match/runs.go:145](../internal/match/runs.go#L145)). Runs too short to hold the shortest marker are skipped ([internal/match/runs.go:176](../internal/match/runs.go#L176)).

Four base64 characters pack into three bytes (6 bits each). If a prefix like `v1` is glued onto the run without a separator, starting at byte 0 shifts every 6-bit group and produces garbage. Because alignment only depends on the start modulo 4, `startRun` opens four `runDecoder` streams with `skip = 0, 1, 2, 3` ([internal/match/runs.go:199](../internal/match/runs.go#L199)). Each carries leftover bits across reads:

```go
bits = bits<<k.bits | uint32(v)
if n += k.bits; n >= 8 {
    n -= 8
    out[size] = byte(bits >> n)
    size++
}
```
([internal/match/runs.go:263](../internal/match/runs.go#L263)). Hex works the same way with 2 starting points (4 bits per character).

### Streaming gzip with coroutines
Layers push bytes downward via `write`, while Go's `compress/gzip` and `compress/zlib` pull bytes from an `io.Reader`. `inflater` bridges push to pull with Go's `iter.Pull` coroutine ([internal/match/inflate.go:212](../internal/match/inflate.go#L212)). `feed(p)` hands the next slice to the coroutine and resumes it ([internal/match/inflate.go:229](../internal/match/inflate.go#L229)); whenever the decompressor runs out of input, `wait` pauses and yields back to the caller:

```go
for len(f.src) == 0 {
    if f.eof {
        return io.EOF
    }
    if !f.yield(struct{}{}) {
        return errStopped
    }
}
```
([internal/match/inflate.go:244](../internal/match/inflate.go#L244)). The two sides take turns and never run at the same time, so no lock is needed, and `scan.stop()` cleanly ends any paused coroutine on error or cancellation ([internal/match/decoder.go:166](../internal/match/decoder.go#L166)). `inflater` implements `ReadByte` ([internal/match/inflate.go:266](../internal/match/inflate.go#L266)) and sets `d.gzip.Multistream(false)` ([internal/match/inflate.go:331](../internal/match/inflate.go#L331)) so gzip never reads past its own member into trailing text, while the loop still handles back-to-back gzip members. Finished coroutines return to `s.idle` for reuse ([internal/match/inflate.go:232](../internal/match/inflate.go#L232)).

### Stopping gzip bombs and floods of small tricks
Four limits bound one `Scan` regardless of nesting:

- **Depth:** `MaxDepth = 8` nested layers ([internal/match/match.go:39](../internal/match/match.go#L39), [internal/match/layer.go:57](../internal/match/layer.go#L57)).
- **Open layers:** `maxOpenLayers = 256` live layers at once, capping total window memory ([internal/match/decoder.go:19](../internal/match/decoder.go#L19), [internal/match/layer.go:60](../internal/match/layer.go#L60)).
- **Decompressed bytes:** `MaxDecodedBytes = 64 MiB` across all layers combined ([internal/match/match.go:42](../internal/match/match.go#L42), [internal/match/inflate.go:358](../internal/match/inflate.go#L358)). Every gzip member or zlib stream also charges `openCost = 256` bytes ([internal/match/inflate.go:21](../internal/match/inflate.go#L21), [internal/match/inflate.go:349](../internal/match/inflate.go#L349)), so a body packed with empty gzip members still trips the cap.
- **Work budget:** child layers count every byte written into `s.work` and stop when `s.work > MaxDecodedBytes + 16*s.read + 4*s.inflated` ([internal/match/decoder.go:23](../internal/match/decoder.go#L23), [internal/match/layer.go:101](../internal/match/layer.go#L101)). That stops base64 or escape fan-out from multiplying CPU time.

When a scan-wide cap hits, `s.limit` sets `s.stopped = true` and records `GapLimit` ([internal/match/decoder.go:183](../internal/match/decoder.go#L183)). Further decoding stops, while the raw body keeps being searched so a leak placed after a bomb is still caught.

### Gaps: when silence would be a lie
In Borderline, silence means "I looked, and found nothing". If the decoder failed to read part of a request and stayed quiet, the report would claim `no_leaks_observed` on blind traffic. Instead it records a `Gap` (`not_decoded` or `limit_reached`, [internal/match/match.go:72](../internal/match/match.go#L72)), capped at 64 distinct gaps per scan ([internal/match/decoder.go:25](../internal/match/decoder.go#L25)), which turns a clean run `incomplete`.

At the same time, failing to base64-decode the word `processing` must not flood the report. A gap requires proof a real layer existed: a `Content-Encoding` header (`br`, `zstd`, etc.), a known unreadable signature (`zstd`, `xz`, `lz4`, `zip`, `PDF`, `bzip2`, [internal/match/inflate.go:33](../internal/match/inflate.go#L33)), a valid gzip header that breaks, compressed bytes written as UTF-8 characters ([internal/match/inflate.go:133](../internal/match/inflate.go#L133)), or zlib that yields either 1,024 bytes or 32 bytes of varied text before failing ([internal/match/inflate.go:280](../internal/match/inflate.go#L280)).

### Values split across two requests
An app can send `9990854` in one request and `05880` in the next. `findEdges` collects candidate prefix and suffix pieces at body edges, `"`, `=`, and `&`, keeping only text that matches part of a marker ([internal/match/join.go:122](../internal/match/join.go#L122), [internal/match/index.go:183](../internal/match/index.go#L183)). At the end of `Scan`, `memory.join` compares those pieces against earlier ones from the same `(workload, destination, part, header)` and saves the new pieces in a 4,096-entry ring buffer, all under one mutex ([internal/match/join.go:64](../internal/match/join.go#L64)). Doing both under one lock means halves arriving in either order — or simultaneously — still join, with `JoinedWith` naming the other capture ([internal/match/join.go:116](../internal/match/join.go#L116)).

Short splits are restricted on purpose: outside the very start and end of a raw body (so inside JSON strings, form values, URLs, and headers), `join` requires the whole value to be at least `minJoined = 12` characters and both halves at least `minPiece = 3` ([internal/match/join.go:12](../internal/match/join.go#L12), [internal/match/join.go:104](../internal/match/join.go#L104)). Without that floor, a 3-character postal prefix in one request and a random ID in another, or two `Content-Length` headers, would combine into a false leak.

### The digit rule: trace IDs and binary data
A 12-digit account number inside a longer number or trace ID is not a leak. `standsAlone` ([internal/match/index.go:138](../internal/match/index.go#L138)) checks 64 bytes (`nearby`) around each match:

- In plain text, any digit touching a value that starts or ends with a digit rejects it, except a phone number's leading `1` or `001` country code ([internal/match/index.go:149](../internal/match/index.go#L149)).
- All-digit values are rejected after `0.` (a decimal fraction, [internal/match/index.go:159](../internal/match/index.go#L159)) or inside a hex run of 16 or more characters such as a trace or span ID ([internal/match/index.go:170](../internal/match/index.go#L170)).
- Six-character postal codes without a space are rejected when letters or digits touch both sides ([internal/match/index.go:175](../internal/match/index.go#L175)).
- In binary payloads like OTLP protobuf, the wire tag of the next field (for example `0x32`, ASCII `'2'`) or a string length can be a digit right next to a value. So binary data gets a two-digit margin:
  ```go
  if most := max(before, after); most > 2 || most > 0 && isText(around) {
      return false
  }
  ```
  ([internal/match/index.go:154](../internal/match/index.go#L154)).

## What it misses

The full list lives in [internal/match/decoder.go:35](../internal/match/decoder.go#L35) and [docs/CONTRACT.md:200](CONTRACT.md#L200). Beyond case changes, hashing, encryption, and paraphrasing, the decoder misses without a gap:

- unannounced raw deflate, brotli, or snappy, and zlib/zstd/zip that does not start a layer, line, form value, or quoted string;
- encodings it does not parse: quoted-printable outside multipart, UTF-16 without a charset, JSON byte arrays, base32, base85, HTML entities, hex with separators, base64 with spaces or irregular line wraps, and mixed JSON+percent escapes in one value;
- values cut across three or more requests, cut across line breaks or `aws-chunked` chunk edges, cut mid-encoding, or below the 12-char / 3-char split rule.

## How it was tested and what reviews changed

The decoder is tested by four layers of checks:

- **Contract tests** (`TestDecoderContract`, [internal/match/match_test.go:195](../internal/match/match_test.go#L195)): every plain and nested case run under four read patterns (all at once, 1 byte at a time, half reads, and data+EOF).
- **Real-world encodings and hostile inputs** ([internal/match/decoder_test.go:62](../internal/match/decoder_test.go#L62), [internal/match/decoder_test.go:332](../internal/match/decoder_test.go#L332)): form/multipart/gRPC encodings, bombs, goroutine-leak checks, and a 32 MB peak heap check across 12 hostile bodies in parallel.
- **Fuzzing** (`FuzzDecoder`, [internal/match/fuzz_test.go:46](../internal/match/fuzz_test.go#L46)): plants all nine fields in text and protobuf, wraps them in random combinations of up to `MaxDepth` layers, and checks both normal and small windows.
- **Independent reviews** ([internal/match/review_test.go:18](../internal/match/review_test.go#L18), logged in [docs/PROGRESS.md:27](PROGRESS.md#L27)): three review agents and a 5-minute fuzz run found these before scoring:
  - A late escape inside a long base64 run split the run between parent and child and broke compressed data across it (found by the 5-minute fuzz run after 219 s; saved in `internal/match/testdata/fuzz/FuzzDecoder/26f7f30c5b2259ef` and fixed with decoder handover).
  - Digits next to OTLP protobuf tags (`0x32` = `'2'`) were silently dropped; fixed by the binary branch of `standsAlone`.
  - Account digits inside hex trace IDs triggered false leaks; fixed by the 16-character hex ID check.
  - Short unrelated strings and `Content-Length` headers joined into false leaks, and many markers slowed scans down; fixed with the 12/3 split thresholds, per-origin chaining, and length-indexed lookup.
  - False or missing gaps (`1f 8b` without method `08`, `aws-chunked`/`UTF-8` headers, random tokens tripping zlib, compressed bytes written as characters, multipart headers cut by a window) and coroutine reuse so zlib-mark floods stay bounded under `-race`.

  - Base64 with `\r\n` line breaks was cut when a window ended between the two characters; fixed in `feed`, with a test at every offset.

After those fixes (commit `5d861e3`), the `-race` suite passed 317 tests with none skipped, and a 5-minute fuzz run found nothing. [RESULTS.md](RESULTS.md) has the commands and numbers.

**One bug was found after the score and is still there.** In the demo bank, customers' addresses were each sent in two halves: `...4867 rue Imaginaire-`, then `Niceno`. `Imaginaire-Niceno` without the number also counts as a way to write that address, because apps reformat addresses. So the decoder also joined the start of one customer's address with an earlier customer's `Kokopa`, and reported a leak of `Imaginaire-Kokopa`. That made 10 of the 90 findings wrong. The number in front, `4867`, shows it can't be that customer, but `join` ([internal/match/join.go:98](../internal/match/join.go#L98)) doesn't look at it. The rule was: score once, then don't touch the decoder. So the bug is published instead of fixed.

## Three experiments to try

Run these from the repo root (in WSL or Linux with Go installed):

1. **See the postal-code example pass under every arrival pattern:**
   ```bash
   go test -v -count=1 ./internal/match -run '^TestDecoderContract/gzip_in_base64_in_JSON$'
   ```
   Expect four passing subtests (`all_at_once`, `byte_by_byte`, `half_reads`, `EOF_with_content`) in under a second, proving one-byte reads give the same result as full reads.

2. **Watch the decoder stop a gzip bomb and 11 other hostile inputs:**
   ```bash
   go test -v -count=1 ./internal/match -run '^TestDecoderBoundsHostileWork$'
   ```
   Expect all 12 bodies to finish in a few seconds with peak heap well under 32 MB (`8.4 MB` in a 2026-12-28 run), and see `limit_reached` logged for `zeros`, `empty_gzip_members`, `backslashes`, and `base64_at_every_starting_point`.

3. **Run the fuzzer for 10 seconds to invent random layer stacks:**
   ```bash
   go test ./internal/match -run '^$' -fuzz '^FuzzDecoder$' -fuzztime 10s
   ```
   Expect it to gather baseline coverage, execute a few thousand random nested inputs across workers (`3,483` in a 2026-12-28 run), and exit `PASS`.
