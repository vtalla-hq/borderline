# Your task: the decoder

You are building the piece that makes Borderline better than a text search. Everything around it works already: captured requests arrive, your code searches them, and whatever you return ends up in the report.

File to edit: `internal/match/decoder.go`. Today it holds one function that returns "not built yet". Add other files to `internal/match/` as you like.

## The problem

An app wants to send this to a logging vendor:

```json
{"customer": {"postal_code": "H2X 1Y4"}}
```

The logging library compresses it (gzip), turns the bytes into text (base64), and puts that text in another JSON message:

```json
{"level": "info", "event": {"payload": "H4sIAAAAAAAA/..."}}
```

The postal code has left the building, but searching the traffic for `H2X 1Y4` finds nothing. Your decoder undoes the layers, `json` then `base64` then `gzip`, and finds it.

## The interface

```go
Scan(ctx context.Context, in Input) (Result, error)
```

- `in.Body` is a stream. Read it to the end.
- Return a `Hit` for each marker found, at most one per marker. If a marker appears several times, keep the one with the fewest steps.
- `Hit.Steps` is the path you took, outermost at the left: `["json", "base64", "gzip"]`. Use the `Step...` constants. The tests ignore `json`, `form` and `multipart` in this list, so include those when you parsed them, and don't worry about it otherwise.
- `Hit.Offset` and `Hit.Excerpt` are relative to the innermost decoded layer.
- Return a `Gap` for anything you know you failed to read. A gap is shown as unreadable. Silence means "I looked, and it was clean", so never stay silent about a failure.
- Return an error only if reading `in.Body` failed or `ctx` ended.

`plaintext.go` implements the same interface in about 100 lines. Read it before you start: it solves the "value cut in two by a read" problem, and you can reuse the idea or the code.

## See where you are

```
go test ./internal/match -run Decoder -v
```

Every decoder test is skipped now. They start running on their own once `NewDecoder` returns something. `TestDecoderContract` has one subtest per kind of nesting, each run with four ways for the bytes to arrive.

## A path through it

Get each step green before the next.

1. **Search only.** Make `NewDecoder` return a matcher that does what the plain-text one does. The cases without encoding pass.
2. **One layer: gzip.** Look at the leading bytes. gzip starts with `1f 8b`. `bufio.Reader.Peek` lets you look without consuming. `gzip.NewReader` takes a reader and gives you a reader.
3. **Make it recursive.** You now have a reader inside a reader. If your scan function takes an `io.Reader` and a list of steps so far, it can call itself on the decompressed stream. This is the main idea of the whole task.
4. **base64.** This is the hard one, because nothing announces it. A run of base64 characters might be base64, or it might be the word `processing`. Try decoding runs above some minimum length, then see if the result contains anything.
5. **JSON escapes, percent, hex, zlib.** `@` can be written `\u0040` in JSON and `%40` in a URL.
6. **Limits and damage**, in `TestDecoderDamagedAndHostileInput`.
7. **Split values** (part 2, below).

## Hints

<details><summary>Do I have to parse JSON?</summary>

Not fully. `json.Decoder.Token()` streams the structure but holds each string in memory whole, and it stops at the first syntax error. Another way is to notice quoted strings yourself and undo the escapes as bytes go past. That also copes with JSON that isn't quite valid, or that sits inside a log line.
</details>

<details><summary>How do I search and decode the same bytes?</summary>

The same stream may hold a marker in the open *and* a base64 run. `io.TeeReader` copies what one reader consumes into a writer. Or read into one window and run every check on that window, as `plaintext.go` does. The second is easier to reason about.
</details>

<details><summary>How do I decode base64 without holding it all?</summary>

`base64.NewDecoder` takes a reader and gives a reader. The work is in giving it a reader that stops where the base64 run stops. It ignores newlines, and fails on any other stray character.
</details>

<details><summary>How do I find where a base64 run starts?</summary>

Four base64 characters make three bytes, so decoding from the wrong start gives garbage. In JSON the run normally starts right after a quote, which settles it. When the start isn't clear, there are only four possible positions to try.
</details>

<details><summary>io.Pipe or not?</summary>

`io.Pipe` turns "code that writes" into "something you can read from", with a goroutine in between. If you use it, make sure the goroutine always ends, including when you stop reading early. Close the reader with an error, and run the tests with `-race`.
</details>

## Streaming edge cases

These are the ones that break decoders. The tests cover most of them.

| Case | Why it hurts |
|---|---|
| A read returns 1 byte | `Read` may return less than you asked for, any time. Use `io.ReadFull` or loop. |
| A read returns bytes **and** `io.EOF` | Use the bytes before you look at the error. |
| A value, or a gzip header, straddles two reads | Keep an overlap. |
| base64 cut in the middle of a group of 4 | Carry the 1 to 3 leftover characters over. |
| base64url, and base64 without `=` | `-` and `_` instead of `+` and `/`. Many libraries drop the padding. |
| base64 with line breaks | Email-style base64 wraps at 76 characters. In JSON the break is the two characters `\n`. |
| Several gzip members in a row | `gzip.Reader` handles this unless you turn it off. |
| gzip cut short | You get `io.ErrUnexpectedEOF` *after* good bytes. Search the good bytes, then report `GapNotDecoded`. |
| gzip bomb | 64 MiB of zeros compresses to 131,573 bytes with Go's `gzip.NewWriter`. Count decompressed bytes and stop at `MaxDecodedBytes` with `GapLimit`. |
| Endless nesting | Stop at `MaxDepth` with `GapLimit`. |
| Very short gzip | Go's gzip stores short text without compressing it, so the raw bytes may already show the value. That counts as a hit with no steps. |
| Something that only looks like base64 | Failing to decode a random word is **not** a gap. Reporting one for every long word would make every report useless. A gap needs proof there was a layer, such as a gzip header. |
| Digits inside a longer number | An account number inside a trace ID is not a leak. The plain-text baseline gets this wrong. |

## Part 2: a value split across two requests

An app may send `9990854` in one request and `05880` in the next. `TestDecoderJoinsValueSplitAcrossRequests` describes the behaviour: remember the end of each stream per sender and destination, and look at the join when the next one arrives.

One Matcher serves the whole run and many goroutines call it at once, so that memory needs a mutex and a size limit. Requests don't always arrive in order either. Decide what you will and won't handle, and write it down.

## Fuzzing

A fuzzer invents inputs and looks for ones that break your code. The skeleton in `fuzz_test.go` wraps a value in random layers and checks that you still find it.

```
go test ./internal/match -run '^$' -fuzz '^FuzzDecoder$' -fuzztime 5m
```

A failure is saved under `internal/match/testdata/fuzz/`. Commit that file: it becomes a permanent test.

## Done when

- [ ] `go test -race ./internal/match` passes with no decoder test skipped
- [ ] `FuzzDecoder` runs for 5 minutes without a failure
- [ ] `borderline run --matcher decoder` works
- [ ] You can explain, without notes, why a value cut in two by a read is still found, and what stops a gzip bomb

The decoder tests have never run against a working decoder, because there isn't one yet. If a test looks wrong to you, it may be. Change it if you can say why.
