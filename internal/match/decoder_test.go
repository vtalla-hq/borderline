package match

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/url"
	"runtime"
	"runtime/metrics"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/vtalla-hq/borderline/internal/people"
)

func scanBytes(t testing.TB, m Matcher, in Input, body []byte) Result {
	t.Helper()
	in.Body = bytes.NewReader(body)
	res, err := m.Scan(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// noise is text that does not compress, so that nothing shows through gzip.
func noise(n int) []byte {
	b := make([]byte, n)
	r := rand.New(rand.NewPCG(1, 2))
	for i := range b {
		b[i] = "0123456789abcdef,;:. \n"[r.IntN(22)]
	}
	return b
}

func inString(b []byte) []byte {
	out, _ := json.Marshal(string(b))
	return out
}

func rawDeflate(b []byte) []byte {
	var out bytes.Buffer
	w, _ := flate.NewWriter(&out, flate.BestCompression)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Bytes()
}

func part(headers string, content []byte) []byte {
	return slices.Concat([]byte("--XyZ\r\nContent-Disposition: form-data; name=\"f\"\r\n"+headers+"\r\n"), content, []byte("\r\n--XyZ--\r\n"))
}

// Encodings as real clients write them, beyond the basic ones in cases.
func TestDecoderReadsRealWorldEncodings(t *testing.T) {
	f := customers(t)
	m := decoder(t, f.Markers())
	p := f.People[0]
	text := []byte(strings.Repeat("synthetic record ", 20) + p.Email + strings.Repeat(" more text", 20))
	long := slices.Concat(noise(100_000), text, noise(100_000))
	slashes := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("/"), []byte(`\/`)) }
	quote := func(b []byte) []byte { return []byte(url.QueryEscape(string(b))) }
	form := func(b []byte) []byte { return append([]byte("a=1&data="), quote(b)...) }
	multipart := Input{Part: Body, ContentType: "multipart/form-data; boundary=XyZ"}

	tests := []struct {
		name  string
		in    Input
		body  []byte
		field people.Field
		steps []string
	}{
		{"form: gzip in base64", Input{}, form(b64(gz(text))), people.Email, []string{StepPercent, StepBase64, StepGzip}},
		{"form: raw gzip", Input{}, form(gz(text)), people.Email, []string{StepPercent, StepGzip}},
		{"form: raw zlib", Input{}, form(zl(text)), people.Email, []string{StepPercent, StepZlib}},
		{"form: spaces as plus signs", Input{}, []byte("code=" + url.QueryEscape(p.PostalCode)), people.PostalCode, []string{StepForm}},
		{"form: plus signs and percent", Input{}, []byte("tel=" + url.QueryEscape("(709) 555-0160")), people.Phone, []string{StepPercent, StepForm}},
		{"percent twice", Input{}, quote(quote([]byte(p.Email))), people.Email, []string{StepPercent, StepPercent}},
		{"JSON escapes in a form", Input{}, form([]byte(`{"m":"` + strings.ReplaceAll(p.Email, "@", `\u0040`) + `"}`)), people.Email, []string{StepPercent, StepJSON}},
		{"form in a JSON string", Input{}, inString(form([]byte(p.Email))), people.Email, []string{StepPercent}},
		{"JSON in JSON in JSON", Input{}, inString(inString([]byte(`{"m":"` + strings.ReplaceAll(p.Email, "@", `\u0040`) + `"}`))), people.Email, []string{StepJSON, StepJSON, StepJSON}},
		{"escaped slashes", Input{}, slashes(inJSON(b64(gz(long)))), people.Email, []string{StepJSON, StepBase64, StepGzip}},
		{"line breaks", Input{}, mime(gz(long)), people.Email, []string{StepBase64, StepGzip}},
		{"line breaks in JSON", Input{}, inJSON(mime(gz(long))), people.Email, []string{StepJSON, StepBase64, StepGzip}},
		{"base64url in a path", Input{Part: URL}, append([]byte("https://collect.example/v1/t/"), b64url(append([]byte{0xff}, text...))...), people.Email, []string{StepBase64}},
		{"gzip in a path", Input{Part: URL}, append([]byte("/v1/t/"), b64(gz(text))...), people.Email, []string{StepBase64, StepGzip}},
		{"upper-case hex", Input{}, bytes.ToUpper(hx(gz(text))), people.Email, []string{StepHex, StepGzip}},
		{"hex after an odd digit", Input{}, append([]byte("id=1"), hx(text)...), people.Email, []string{StepHex}},
		{"multipart: gzip file", multipart, part("Content-Type: application/gzip\r\n", gz(long)), people.Email, []string{StepGzip}},
		{"multipart: zlib file", multipart, part("", zl(text)), people.Email, []string{StepZlib}},
		{"multipart: base64 file", multipart, part("Content-Transfer-Encoding: base64\r\n", mime(text)), people.Email, []string{StepBase64}},
		{"length-prefixed gzip, as in gRPC", Input{}, append([]byte{1, 0, 0, 1, 2}, gz(text)...), people.Email, []string{StepGzip}},
		{"two gzip files with text between", Input{}, slices.Concat(gz(noise(2000)), []byte("--"), gz(text)), people.Email, []string{StepGzip}},
		{"deflate", Input{ContentEncoding: "deflate"}, zl(text), people.Email, []string{StepZlib}},
		{"deflate without a zlib header", Input{ContentEncoding: "deflate"}, rawDeflate(text), people.Email, []string{StepZlib}},
		{"two content encodings", Input{ContentEncoding: "Deflate, GZIP"}, gz(rawDeflate(text)), people.Email, []string{StepGzip, StepZlib}},
		{"phone with country code", Input{}, []byte(`{"to":"+17095550160"}`), people.Phone, []string{}},
		{"number after an escape that ends in a digit", Input{}, []byte("?q=a%20" + p.AccountNumber), people.AccountNumber, []string{StepPercent}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.in.Part == "" {
				tt.in.Part = Body
			}
			res := scanBytes(t, m, tt.in, tt.body)
			if len(res.Hits) != 1 || res.Hits[0].Marker.Field != tt.field {
				t.Fatalf("hits %+v, gaps %v", res.Hits, res.Gaps)
			}
			if h := res.Hits[0]; !slices.Equal(h.Steps, tt.steps) {
				t.Errorf("steps %q, want %q", h.Steps, tt.steps)
			}
			if len(res.Gaps) != 0 {
				t.Errorf("gaps %v", res.Gaps)
			}
		})
	}
}

// Whatever is known to be unread must be said, wherever it sits.
func TestDecoderReportsWhatItCannotRead(t *testing.T) {
	m := decoder(t, customers(t).Markers())
	text := noise(5000)
	cut := func(b []byte) []byte { return b[:len(b)*3/4] }
	flip := func(b []byte) []byte { b = bytes.Clone(b); b[len(b)/2] ^= 0xff; return b }
	nest := func(b []byte, wrap func([]byte) []byte) []byte {
		for range MaxDepth + 1 {
			b = wrap(b)
		}
		return b
	}
	multipart := Input{ContentType: "multipart/mixed; boundary=XyZ"}
	tests := []struct {
		name string
		in   Input
		body []byte
		gap  GapReason // empty means none
	}{
		{"brotli header", Input{ContentEncoding: "br"}, []byte("whatever"), GapNotDecoded},
		{"zstd header", Input{ContentEncoding: "zstd"}, []byte("whatever"), GapNotDecoded},
		{"brotli under gzip", Input{ContentEncoding: "br, gzip"}, gz([]byte("whatever")), GapNotDecoded},
		{"brotli header on an empty body", Input{ContentEncoding: "br"}, nil, ""},
		{"identity", Input{ContentEncoding: "identity"}, text, ""},
		{"gzip header on something else", Input{ContentEncoding: "gzip"}, []byte("not compressed"), GapNotDecoded},
		{"deflate header on something else", Input{ContentEncoding: "deflate"}, []byte("not compressed"), GapNotDecoded},
		{"zstd without a header", Input{}, []byte("\x28\xb5\x2f\xfd\x04\x00whatever"), GapNotDecoded},
		{"zstd in base64", Input{}, inJSON(b64([]byte("\x28\xb5\x2f\xfd\x04\x00whatever"))), GapNotDecoded},
		{"zip in a multipart part", multipart, part("", []byte("PK\x03\x04whatever")), GapNotDecoded},
		{"brotli in a multipart part", multipart, part("Content-Encoding: br\r\n", []byte("whatever")), GapNotDecoded},
		{"quoted-printable in a multipart part", multipart, part("content-transfer-encoding: quoted-printable\r\n", []byte("a=3Db")), GapNotDecoded},
		{"UTF-16", Input{ContentType: "application/json; charset=UTF-16LE"}, []byte("{\x00}\x00"), GapNotDecoded},
		{"gzip cut short in base64", Input{}, inJSON(b64(cut(gz(text)))), GapNotDecoded},
		{"gzip damaged in base64", Input{}, inJSON(b64(flip(gz(text)))), GapNotDecoded},
		{"gzip damaged in hex", Input{}, hx(flip(gz(text))), GapNotDecoded},
		{"gzip cut short in a multipart part", multipart, part("", cut(gz(text))), GapNotDecoded},
		{"gzip cut short with escaped slashes", Input{}, bytes.ReplaceAll(inJSON(b64(cut(gz(text)))), []byte("/"), []byte(`\/`)), GapNotDecoded},
		{"zlib cut short", Input{}, cut(zl(text)), GapNotDecoded},
		{"zlib damaged in base64", Input{}, inJSON(b64(flip(zl(text)))), GapNotDecoded},
		{"second gzip member damaged", Input{}, append(gz(text), flip(gz(text))...), GapNotDecoded},
		{"just the gzip mark", Input{}, gzipMagic[:2], GapNotDecoded},
		{"too much base64", Input{}, nest([]byte("some text"), b64), GapLimit},
		{"too much hex", Input{}, nest([]byte("some text"), hx), GapLimit},
		{"too many JSON strings", Input{}, nest([]byte(`{"a":1}`), inString), GapLimit},
		{"too much percent-encoding", Input{}, nest([]byte("a@b"), func(b []byte) []byte { return []byte(url.QueryEscape(string(b))) }), GapLimit},
		{"escaped slashes and line breaks", Input{}, bytes.ReplaceAll(inJSON(mime(gz(text))), []byte("/"), []byte(`\/`)), ""},
		{"identifiers", Input{}, []byte(`{"id":"0af7651916cd43dd8448eb211c80319c","eNo5bmFtZQ":"eNoprocessingQQ","jwt":"eyJhbGciOiJIUzI1NiJ9.e30.ZRrHA1JJJW8opsbCGfG_HACGpVUMN_a9IV7pAx_Zmeo"}`), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.in.Part = Body
			res := scanBytes(t, m, tt.in, tt.body)
			var reasons []GapReason
			if tt.gap != "" {
				reasons = []GapReason{tt.gap}
			}
			if got := slices.Compact(gapReasons(res)); !slices.Equal(got, reasons) || len(res.Hits) != 0 {
				t.Errorf("gaps %v, want %q; hits %v", res.Gaps, tt.gap, res.Hits)
			}
		})
	}
}

// Images, encrypted data and random tokens must not fill the report with gaps.
func TestDecoderIsQuietAboutRandomData(t *testing.T) {
	t.Parallel()
	m := decoder(t, customers(t).Markers())
	r := rand.New(rand.NewPCG(3, 4))
	binary := make([]byte, 1<<20)
	for i := range binary {
		binary[i] = byte(r.Uint32())
	}
	var tokens bytes.Buffer
	for chunk := range slices.Chunk(binary[:24*20_000], 24) {
		_ = json.NewEncoder(&tokens).Encode(map[string]string{"token": string(b64(chunk)), "trace": string(hx(chunk[:16]))})
	}
	for name, body := range map[string][]byte{"binary": binary, "binary in base64": b64(binary), "tokens": tokens.Bytes()} {
		if res := scanBytes(t, m, Input{Part: Body}, body); len(res.Hits)+len(res.Gaps) != 0 {
			t.Errorf("%s: hits %v, gaps %v", name, res.Hits, res.Gaps)
		}
	}
}

func TestDecoderIgnoresDigitsInsideLongerNumbers(t *testing.T) {
	f := customers(t)
	m := decoder(t, f.Markers())
	p := f.People[0]
	sin := strings.ReplaceAll(p.SIN, " ", "")
	for body, want := range map[string]int{
		p.AccountNumber:                      1,
		"7" + p.AccountNumber:                0,
		p.AccountNumber + "7":                0,
		"0." + p.AccountNumber:               0,
		"account" + p.AccountNumber + ".":    1,
		`{"n":` + p.AccountNumber + "}":      1,
		"1" + sin:                            0,
		p.SIN + "0":                          0,
		p.DateOfBirth + "T00:00:00Z":         1,
		"17095550160":                        1, // country code
		"0017095550160":                      1,
		"57095550160":                        0,
		"217095550160":                       0,
		"/QCH3H1H6/":                         1,
		"/QCH3H1H6QC/":                       0, // looks like part of a base64 text
		string(b64([]byte("1" + sin + "1"))): 0,
	} {
		if res := scanBytes(t, m, Input{Part: Body}, []byte(body)); len(res.Hits) != want {
			t.Errorf("%q: %d hits, want %d", body, len(res.Hits), want)
		}
	}
}

func TestDecoderKeepsTheShortestPath(t *testing.T) {
	f := customers(t)
	m := decoder(t, f.Markers())
	value := f.People[0].Email
	body := slices.Concat(inJSON(b64(b64([]byte(value)))), inJSON(b64([]byte("at 3 "+value))), []byte(" "), inJSON(b64([]byte(value))))
	res := scanBytes(t, m, Input{Part: Body}, body)
	if len(res.Hits) != 1 || !slices.Equal(res.Hits[0].Steps, []string{StepBase64}) || res.Hits[0].Offset != 5 || res.Hits[0].Excerpt != "at 3 "+value {
		t.Errorf("%+v", res.Hits)
	}
}

// Moves encoded values across the edge of the first window, one byte at a time.
func TestDecoderFindsValuesAcrossWindows(t *testing.T) {
	f := customers(t)
	m := decoder(t, f.Markers())
	p := f.People[0]
	text := []byte(strings.Repeat("synthetic record ", 20) + p.Email)
	encoded := map[string][]byte{
		"plain":    []byte(p.Email),
		"base64":   b64([]byte(p.Email)),
		"hex":      hx([]byte(p.Email)),
		"escapes":  []byte(strings.ReplaceAll(p.Email, "@", `\u0040`)),
		"percent":  []byte(strings.ReplaceAll(p.Email, "@", `%40`)),
		"gzip":     gz(text),
		"mime":     mime(gz(text)),
		"all":      bytes.ReplaceAll(inJSON(b64(gz(text))), []byte("/"), []byte(`\/`)),
		"halfmime": inJSON(mime(text)),
	}
	step := 1
	if testing.Short() {
		step = 13
	}
	for name, enc := range encoded {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for before := minWindow - len(enc) - 200; before < minWindow+20; before += step {
				body := slices.Concat(bytes.Repeat([]byte("."), before), []byte(` "`), enc, []byte(`" .`))
				res := scanBytes(t, m, Input{Part: Body}, body)
				if len(res.Hits) != 1 || len(res.Gaps) != 0 {
					t.Fatalf("at %d: %+v", before, res)
				}
				if h := res.Hits[0]; len(h.Steps) == 0 && h.Offset != int64(before+2) {
					t.Fatalf("at %d: offset %d", before, h.Offset)
				}
			}
		})
	}
}

// What stands just before a value matters too, also when a window begins between the two.
func TestDecoderKeepsWhatComesBefore(t *testing.T) {
	f := customers(t)
	m := decoder(t, f.Markers()).(*Decoder)
	account := f.People[0].AccountNumber
	context := string(noise(ExcerptContext-1)) + " "
	for before := m.window - 3*m.look; before < m.window+m.look; before++ {
		dots := strings.Repeat(".", before)
		if res := scanBytes(t, m, Input{Part: Body}, []byte(dots+"7"+account+dots)); len(res.Hits) != 0 {
			t.Fatalf("at %d: digits inside a longer number were reported", before)
		}
		res := scanBytes(t, m, Input{Part: Body}, []byte(dots+context+account+dots))
		if len(res.Hits) != 1 || res.Hits[0].Excerpt != context+account+dots[:ExcerptContext] {
			t.Fatalf("at %d: %+v", before, res.Hits)
		}
	}
}

// One budget for everything: neither of these reaches the limit alone.
func TestDecoderSharesOneBudget(t *testing.T) {
	t.Parallel()
	m := decoder(t, customers(t).Markers())
	half := inJSON(b64(gz(make([]byte, MaxDecodedBytes*5/8))))
	if res := scanBytes(t, m, Input{Part: Body}, half); len(res.Gaps) != 0 {
		t.Errorf("one: %v", res.Gaps)
	}
	if res := scanBytes(t, m, Input{Part: Body}, append(half, half...)); !slices.Equal(gapReasons(res), []GapReason{GapLimit}) {
		t.Errorf("two: %v", res.Gaps)
	}
}

// The body itself is still searched after a limit.
func TestDecoderSearchesOnAfterABomb(t *testing.T) {
	t.Parallel()
	f := customers(t)
	bomb := inJSON(b64(gz(make([]byte, MaxDecodedBytes+1))))
	res := scanBytes(t, decoder(t, f.Markers()), Input{Part: Body}, append(bomb, f.People[0].Email...))
	if len(res.Hits) != 1 || !slices.Equal(gapReasons(res), []GapReason{GapLimit}) {
		t.Errorf("%+v", res)
	}
}

// Small bodies built to be expensive. Reaching the limit and the memory are the real checks.
// The time only catches something out of control: these take up to about a second, but the
// race detector on a busy machine made that 23.
func TestDecoderBoundsHostileWork(t *testing.T) {
	m := decoder(t, customers(t).Markers())
	fillTo := func(size int, b string) []byte { return gz(bytes.Repeat([]byte(b), size/len(b))) }
	fill := func(b string) []byte { return fillTo(2<<20, b) }
	const enough = 8 << 20 // to reach the limit
	nothing := gz(nil)
	tests := []struct {
		name  string
		body  []byte
		limit bool // must be stopped, not just finish
	}{
		{"zeros", gz(make([]byte, MaxDecodedBytes+1)), true},
		{"empty gzip members", fillTo(enough, string(nothing)), true},
		{"empty gzip in base64", fill(string(b64(nothing)) + `"`), false},
		{"base64 at every starting point", fillTo(enough, "VVVVVVVV"), true},
		{"short words", fill("abcdefgh "), false},
		{"gzip marks", fill(string(nothing[:10])), false},
		{"zlib marks", fill("\"x\x9c"), false},
		{"zlib marks among plus signs", fillTo(64<<10, "%22x%9c++++++++"), false},
		{"backslashes", fill(`\\`), true},
		{"percent signs", fill("%25"), false},
		{"both kinds of escape", fill(`%5C\\%25\u0025`), false},
		{"pieces of a name", fill(`"Test"`), false},
	}
	// All at once: it is quicker, and together they must stay below what each one may use.
	peak := peakHeap(func() {
		t.Run("bodies", func(t *testing.T) {
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					t.Parallel()
					start := time.Now()
					res := scanBytes(t, m, Input{Part: Body, Workload: "w", Destination: "d"}, tt.body)
					took := time.Since(start)
					t.Logf("%d bytes: %v, gaps %v", len(tt.body), took.Round(time.Millisecond), res.Gaps)
					if took > 2*time.Minute {
						t.Errorf("took %v", took)
					}
					if tt.limit && !slices.Contains(gapReasons(res), GapLimit) {
						t.Errorf("nothing says that decoding stopped: %v", res.Gaps)
					}
				})
			}
		})
	})
	t.Logf("at most %.1f MB", float64(peak)/(1<<20))
	if peak > 32<<20 {
		t.Errorf("took %d bytes", peak)
	}
}

// peakHeap samples how much the heap grows while f runs, garbage included.
func peakHeap(f func()) uint64 {
	// Unlike ReadMemStats, this does not stop everything else each time.
	heap := func() uint64 {
		m := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		metrics.Read(m)
		return m[0].Value.Uint64()
	}
	runtime.GC()
	before := heap()
	peak := before
	done, sampled := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(sampled)
		for {
			peak = max(peak, heap())
			select {
			case <-done:
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()
	f()
	close(done)
	<-sampled
	return peak - before
}

// A scan that ends early leaves decompressors waiting for more. They must not stay.
func TestDecoderLeavesNothingRunning(t *testing.T) {
	m := decoder(t, customers(t).Markers())
	nested := gz(gz(noise(200_000)))
	half := func() io.Reader { return bytes.NewReader(nested[:len(nested)/2]) }
	before := runtime.NumGoroutine()
	for range 20 {
		boom := errors.New("connection reset")
		if _, err := m.Scan(t.Context(), Input{Part: Body, Body: io.MultiReader(half(), iotest.ErrReader(boom))}); !errors.Is(err, boom) {
			t.Fatalf("read error: %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		stop := readerFunc(func([]byte) (int, error) { cancel(); return 0, nil })
		if _, err := m.Scan(ctx, Input{Part: Body, Body: io.MultiReader(half(), stop)}); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled: %v", err)
		}
	}
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("%d goroutines before, %d after", before, after)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// A bomb must not keep a cancelled scan busy.
func TestDecoderCancelsInsideABomb(t *testing.T) {
	m := decoder(t, customers(t).Markers())
	bomb := gz(make([]byte, MaxDecodedBytes))
	start := time.Now()
	scanBytes(t, m, Input{Part: Body}, bomb)
	whole := time.Since(start)

	ctx, cancel := context.WithCancel(t.Context())
	body := readerFunc(func(p []byte) (int, error) { cancel(); return copy(p, bomb), io.EOF })
	start = time.Now()
	if _, err := m.Scan(ctx, Input{Part: Body, Body: body}); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	// One read holds a quarter of the bomb. Stopping at once takes next to nothing.
	if took := time.Since(start); took > whole/10 {
		t.Errorf("a cancelled scan ran for %v; a whole one takes %v", took, whole)
	}
}

func TestDecoderJoinsPieces(t *testing.T) {
	f := customers(t)
	p := f.People[0]
	asIs := func(b []byte) []byte { return b }
	chunk := func(b []byte) []byte { return []byte(fmt.Sprintf(`{"seq":1,"chunk":%q}`, b)) }
	base := Input{Workload: "logger", Destination: "logs.example", Part: Body}
	with := func(id string, change func(*Input)) Input {
		in := base
		in.CaptureID = id
		if change != nil {
			change(&in)
		}
		return in
	}

	t.Run("every cut, either order", func(t *testing.T) {
		for _, value := range []string{p.AccountNumber, p.Email, p.PostalCode, p.GivenName, p.StreetAddress} {
			for name, wrap := range map[string]func([]byte) []byte{"text": asIs, "JSON": chunk, "gzip": gz, "base64 in JSON": func(b []byte) []byte { return inJSON(b64(b)) }} {
				for cut := 1; cut < len(value); cut++ {
					// Documented limits. Inside a string, short values are not joined at all: a postal
					// prefix and a random ID that starts with the other half are no leak.
					if name != "text" && name != "gzip" && (len(value) < minJoined || cut < minPiece || len(value)-cut < minPiece) {
						continue
					}
					first, second := wrap([]byte("log: "+value[:cut])), wrap([]byte(value[cut:]+" end"))
					for _, order := range [][2][]byte{{first, second}, {second, first}} {
						m := decoder(t, f.Markers())
						one := scanBytes(t, m, with("a", nil), order[0])
						scanBytes(t, m, with("x", nil), []byte("something else"))
						two := scanBytes(t, m, with("b", nil), order[1])
						i := slices.IndexFunc(two.Hits, func(h Hit) bool { return slices.Equal(h.JoinedWith, []string{"a"}) })
						// Half a street address may be the short form of it, which is a leak by itself.
						if i < 0 && len(one.Hits)+len(two.Hits) == 0 {
							t.Fatalf("%s: %q cut at %d is lost", name, value, cut)
						}
						if i >= 0 && !strings.Contains(two.Hits[i].Excerpt, value) {
							t.Errorf("%s: excerpt %q", name, two.Hits[i].Excerpt)
						}
					}
				}
			}
		}
	})

	first, second := []byte("log: "+p.AccountNumber[:7]), []byte(p.AccountNumber[7:]+" end")
	for name, tt := range map[string]struct {
		a, b          Input
		first, second []byte
	}{
		"other destination":      {with("a", nil), with("b", func(in *Input) { in.Destination = "other.example" }), first, second},
		"other sender":           {with("a", nil), with("b", func(in *Input) { in.Workload = "web" }), first, second},
		"unknown sender":         {with("a", func(in *Input) { in.Workload = "" }), with("b", func(in *Input) { in.Workload = "" }), first, second},
		"other part":             {with("a", func(in *Input) { in.Part = URL }), with("b", nil), first, second},
		"other header":           {with("a", func(in *Input) { in.Part, in.HeaderName = Header, "X-A" }), with("b", func(in *Input) { in.Part, in.HeaderName = Header, "X-B" }), first, second},
		"same request":           {with("a", nil), with("a", nil), first, second},
		"text after a half":      {with("a", nil), with("b", nil), append(first, " and"...), second},
		"text before a half":     {with("a", nil), with("b", nil), first, append([]byte("and "), second...)},
		"longer number":          {with("a", nil), with("b", nil), first, []byte(p.AccountNumber[7:] + "1")},
		"number before":          {with("a", nil), with("b", nil), []byte("log: 1" + p.AccountNumber[:7]), second},
		"a digit after a string": {with("a", nil), with("b", nil), chunk([]byte(p.AccountNumber[:11])), []byte(p.AccountNumber[11:] + " end")},
		"a digit in a list":      {with("a", nil), with("b", nil), chunk([]byte(p.AccountNumber[:11])), chunk([]byte(p.AccountNumber[11:]))},
	} {
		t.Run(name, func(t *testing.T) {
			m := decoder(t, f.Markers())
			scanBytes(t, m, tt.a, tt.first)
			if res := scanBytes(t, m, tt.b, tt.second); len(res.Hits) != 0 {
				t.Errorf("joined: %+v", res.Hits)
			}
		})
	}
}

func TestDecoderMemoryIsBounded(t *testing.T) {
	f := customers(t)
	m := decoder(t, f.Markers()).(*Decoder)
	value := f.People[0].AccountNumber
	send := func(i int, body string) Result {
		return scanBytes(t, m, Input{CaptureID: fmt.Sprint(i), Workload: fmt.Sprint("w", i), Destination: "d", Part: Body}, []byte(body))
	}
	for i := range maxRemembered + 100 {
		send(i, value[:7])
	}
	if n := len(m.memory.pieces); n != maxRemembered {
		t.Errorf("%d pieces kept", n)
	}
	if n := len(m.memory.newest); n != maxRemembered {
		t.Errorf("%d senders kept", n)
	}
	if res := send(0, value[7:]); len(res.Hits) != 0 {
		t.Error("the oldest piece is still there")
	}
	if res := scanBytes(t, m, Input{CaptureID: "z", Workload: fmt.Sprint("w", maxRemembered), Destination: "d", Part: Body}, []byte(value[7:])); len(res.Hits) != 1 {
		t.Error("a recent piece is gone")
	}
	// One request can't fill the memory.
	before := m.memory.added
	var many strings.Builder
	for i := range 500 {
		fmt.Fprintf(&many, `{"n":"%d %s"}`, i, value[:7])
	}
	send(1, many.String())
	if got := m.memory.added - before; got == 0 || got > maxPieces {
		t.Errorf("one scan added %d pieces", got)
	}
}

func TestNewDecoderRefusesTinyForms(t *testing.T) {
	if _, err := NewDecoder([]people.Marker{{Value: "ab", Forms: []string{"ab"}}}); err == nil {
		t.Error("a two-letter value would match everywhere")
	}
}
