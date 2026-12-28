package match

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/vtalla-hq/borderline/internal/people"
)

// The contract test suite. Cases marked `nested` need the decoder. Everything else must
// pass for both matchers.

func customers(t testing.TB) people.File {
	t.Helper()
	f, err := people.Generate("r042-9f3ac1d2", 3)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func decoder(t testing.TB, markers []people.Marker) Matcher {
	t.Helper()
	m, err := NewDecoder(markers)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func gz(b []byte) []byte {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Bytes()
}

func zl(b []byte) []byte {
	var out bytes.Buffer
	w := zlib.NewWriter(&out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Bytes()
}

func b64(b []byte) []byte    { return []byte(base64.StdEncoding.EncodeToString(b)) }
func b64url(b []byte) []byte { return []byte(base64.RawURLEncoding.EncodeToString(b)) }
func hx(b []byte) []byte     { return []byte(hex.EncodeToString(b)) }

// mime is base64 with a line break every 76 characters.
func mime(b []byte) (out []byte) {
	for line := range slices.Chunk(b64(b), 76) {
		out = append(append(out, line...), "\r\n"...)
	}
	return out
}

// inJSON puts b in a string value.
func inJSON(b []byte) []byte {
	out, err := json.Marshal(map[string]any{"level": "info", "event": map[string]any{"payload": string(b)}})
	if err != nil {
		panic(err)
	}
	return out
}

type want struct {
	person string
	field  people.Field
}

type matchCase struct {
	name   string
	nested bool // needs the decoder
	in     Input
	body   []byte
	want   []want
	steps  []string // expected for every hit, leaving out json, form and multipart
}

func cases(f people.File) []matchCase {
	p, q := f.People[0], f.People[1]
	// The note makes it long enough to really compress. Go stores very short text as is,
	// and then a plain search finds the value inside the gzip bytes.
	record := fmt.Appendf(nil, `{"note":"%s","customer":{"name":"%s %s","postal_code":"%s"}}`,
		strings.Repeat("synthetic record ", 20), p.GivenName, p.FamilyName, p.PostalCode)
	recordWants := []want{{"p01", people.GivenName}, {"p01", people.FamilyName}, {"p01", people.PostalCode}}
	postal := []want{{"p01", people.PostalCode}}
	body := Input{Part: Body, ContentType: "application/json"}

	return []matchCase{
		// Both matchers.
		{name: "plain JSON", in: body, body: record, want: recordWants},
		{name: "phone written another way", in: body, body: []byte("call " + people.Forms(people.Phone, p.Phone)[3] + " now"), want: []want{{"p01", people.Phone}}},
		{name: "SIN without spaces", in: body, body: []byte("sin=" + strings.ReplaceAll(p.SIN, " ", "") + ";"), want: []want{{"p01", people.SIN}}},
		{name: "two people", in: body, body: []byte(p.AccountNumber + "," + q.AccountNumber), want: []want{{"p01", people.AccountNumber}, {"p02", people.AccountNumber}}},
		{name: "same value twice is one hit", in: body, body: []byte(p.PostalCode + " " + p.PostalCode), want: postal},
		{name: "header", in: Input{Part: Header, HeaderName: "X-User"}, body: []byte(p.Email), want: []want{{"p01", people.Email}}},
		{name: "empty body", in: body},
		{name: "similar values are not markers", in: body, body: []byte(`{"postal_code":"K1A 0B1","email":"help@example.com","phone":"+1-514-555-9999","sin":"046 454 286","name":"Testament Fauxbourg"}`)},
		{name: "half a value is not a marker", in: body, body: []byte(p.PostalCode[:3] + " " + p.AccountNumber[:11])},

		// Decoder only.
		{name: "gzip in base64 in JSON", nested: true, in: body, body: inJSON(b64(gz(record))), want: recordWants, steps: []string{StepBase64, StepGzip}},
		{name: "base64 in JSON", nested: true, in: body, body: inJSON(b64(record)), want: recordWants, steps: []string{StepBase64}},
		{name: "base64url without padding", nested: true, in: body, body: inJSON(b64url(append([]byte{0xff, 0xfe, 0xfb}, record...))), want: recordWants, steps: []string{StepBase64URL}},
		{name: "base64, shifted by one byte", nested: true, in: body, body: inJSON(b64(append([]byte("x"), record...))), want: recordWants, steps: []string{StepBase64}},
		{name: "base64, shifted by two bytes", nested: true, in: body, body: inJSON(b64(append([]byte("xy"), record...))), want: recordWants, steps: []string{StepBase64}},
		{name: "gzip body with header", nested: true, in: Input{Part: Body, ContentEncoding: "gzip"}, body: gz(record), want: recordWants, steps: []string{StepGzip}},
		{name: "gzip body without header", nested: true, in: Input{Part: Body}, body: gz(record), want: recordWants, steps: []string{StepGzip}},
		{name: "two gzip members", nested: true, in: Input{Part: Body, ContentEncoding: "gzip"}, body: append(gz([]byte("batch 1\n")), gz(record)...), want: recordWants, steps: []string{StepGzip}},
		{name: "zlib in base64", nested: true, in: body, body: inJSON(b64(zl(record))), want: recordWants, steps: []string{StepBase64, StepZlib}},
		{name: "hex in JSON", nested: true, in: body, body: inJSON(hx(record)), want: recordWants, steps: []string{StepHex}},
		{name: "gzip in base64 in JSON in gzip", nested: true, in: Input{Part: Body, ContentEncoding: "gzip"}, body: gz(append([]byte(strings.Repeat("synthetic record ", 20)), inJSON(b64(gz(record)))...)), want: recordWants, steps: []string{StepGzip, StepBase64, StepGzip}},
		{name: "JSON unicode escapes", nested: true, in: body, body: []byte(`{"to":"` + strings.ReplaceAll(p.Email, "@", `\u0040`) + `"}`), want: []want{{"p01", people.Email}}},
		{name: "JSON inside a JSON string", nested: true, in: body, body: inJSON([]byte(`{"to":"` + strings.ReplaceAll(p.Email, "@", `\u0040`) + `"}`)), want: []want{{"p01", people.Email}}},
		{name: "percent-encoded URL", nested: true, in: Input{Part: URL}, body: []byte("https://collect.example/p?e=" + url.QueryEscape(p.Email) + "&z=" + url.PathEscape(p.PostalCode)), want: []want{{"p01", people.Email}, {"p01", people.PostalCode}}, steps: []string{StepPercent}},
		{name: "base64 in a header", nested: true, in: Input{Part: Header, HeaderName: "X-Context"}, body: b64(record), want: recordWants, steps: []string{StepBase64}},
	}
}

func check(t *testing.T, m Matcher, c matchCase, body io.Reader) {
	t.Helper()
	in := c.in
	in.Body = body
	res, err := m.Scan(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	var got []want
	for _, h := range res.Hits {
		got = append(got, want{h.Marker.PersonID, h.Marker.Field})
		steps := slices.DeleteFunc(slices.Clone(h.Steps), func(s string) bool {
			return s == StepJSON || s == StepForm || s == StepMultipart
		})
		if !slices.Equal(steps, c.steps) {
			t.Errorf("%s: steps %q, want %q", h.Marker.Field, h.Steps, c.steps)
		}
		if h.Marker.RunID != "r042-9f3ac1d2" {
			t.Errorf("%s: run %q", h.Marker.Field, h.Marker.RunID)
		}
		if !slices.ContainsFunc(h.Marker.Forms, func(f string) bool { return strings.Contains(h.Excerpt, f) }) {
			t.Errorf("%s: excerpt %q does not show the value", h.Marker.Field, h.Excerpt)
		}
	}
	order := func(a, b want) int { return strings.Compare(a.person+string(a.field), b.person+string(b.field)) }
	slices.SortFunc(got, order)
	expected := slices.SortedFunc(slices.Values(c.want), order)
	if !slices.Equal(got, expected) {
		t.Errorf("found %v, want %v", got, expected)
	}
}

// The way bytes arrive must never change the answer.
var arrivals = map[string]func(io.Reader) io.Reader{
	"all at once":      func(r io.Reader) io.Reader { return r },
	"byte by byte":     iotest.OneByteReader,
	"half reads":       iotest.HalfReader,
	"EOF with content": iotest.DataErrReader,
}

func runCases(t *testing.T, m Matcher, f people.File, nested bool) {
	for _, c := range cases(f) {
		if c.nested && !nested {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			for arrival, wrap := range arrivals {
				t.Run(arrival, func(t *testing.T) { check(t, m, c, wrap(bytes.NewReader(c.body))) })
			}
		})
	}
}

func TestPlaintextContract(t *testing.T) {
	f := customers(t)
	runCases(t, NewPlaintext(f.Markers()), f, false)
}

func TestDecoderContract(t *testing.T) {
	f := customers(t)
	runCases(t, decoder(t, f.Markers()), f, true)
}

// The nested cases must really be out of reach of a text search. Otherwise the
// comparison in the results table means nothing.
func TestPlaintextMissesNestedCases(t *testing.T) {
	f := customers(t)
	m := NewPlaintext(f.Markers())
	for _, c := range cases(f) {
		if !c.nested {
			continue
		}
		in := c.in
		in.Body = bytes.NewReader(c.body)
		res, err := m.Scan(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Hits) > 0 {
			t.Errorf("%s: a plain search already finds %d markers", c.name, len(res.Hits))
		}
	}
}

func TestPlaintextReportsCompressedBodiesAsGaps(t *testing.T) {
	m := NewPlaintext(customers(t).Markers())
	for name, in := range map[string]Input{
		"header": {Part: Body, ContentEncoding: "br", Body: strings.NewReader("whatever")},
		"magic":  {Part: Body, Body: bytes.NewReader(gz([]byte("hello")))},
		"both":   {Part: Body, ContentEncoding: "gzip", Body: bytes.NewReader(gz([]byte("hello")))},
	} {
		res, err := m.Scan(t.Context(), in)
		if err != nil || len(res.Gaps) != 1 || res.Gaps[0].Reason != GapNotDecoded {
			t.Errorf("%s: gaps %v, err %v", name, res.Gaps, err)
		}
	}
	res, _ := m.Scan(t.Context(), Input{Part: Body, ContentEncoding: "identity", Body: strings.NewReader("hello")})
	if len(res.Gaps) != 0 {
		t.Errorf("identity encoding reported as a gap: %v", res.Gaps)
	}
}

// bigStream is `before` filler bytes, the value, then `after` filler bytes, made on demand.
func bigStream(before int64, value string, after int64) io.Reader {
	return io.MultiReader(io.LimitReader(filler{}, before), strings.NewReader(value), io.LimitReader(filler{}, after))
}

type filler struct{}

func (filler) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = '.'
	}
	return len(p), nil
}

// Each position puts the value somewhere different relative to the internal reads.
func TestPlaintextFindsValuesAcrossReadBoundaries(t *testing.T) {
	f := customers(t)
	m := NewPlaintext(f.Markers())
	value := f.People[0].PostalCode
	step := int64(1)
	if testing.Short() {
		step = 7
	}
	for before := int64(readSize - 200); before < readSize+200; before += step {
		res, err := m.Scan(t.Context(), Input{Part: Body, Body: bigStream(before, value, 100)})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Hits) != 1 || res.Hits[0].Offset != before {
			t.Fatalf("value at %d: %+v", before, res.Hits)
		}
		pad := strings.Repeat(".", ExcerptContext)
		if got := res.Hits[0].Excerpt; got != pad+value+pad {
			t.Fatalf("value at %d: excerpt %q", before, got)
		}
	}
}

func testMemory(t *testing.T, m Matcher, value string) {
	const size = 32 << 20
	var found int
	// The benchmark helper counts bytes allocated by one scan of a large body.
	r := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			res, err := m.Scan(b.Context(), Input{Part: Body, Body: bigStream(size, value, 10)})
			if err != nil {
				b.Fatal(err)
			}
			found = len(res.Hits)
		}
	})
	if found != 1 {
		t.Fatalf("found %d markers, want 1", found)
	}
	if got := r.AllocedBytesPerOp(); got > size/8 {
		t.Errorf("one scan of a %d-byte body allocated %d bytes; it must stream", size, got)
	}
}

func TestPlaintextStreams(t *testing.T) {
	f := customers(t)
	testMemory(t, NewPlaintext(f.Markers()), f.People[0].Email)
}

func TestDecoderStreams(t *testing.T) {
	f := customers(t)
	testMemory(t, decoder(t, f.Markers()), f.People[0].Email)
}

func testFailures(t *testing.T, m Matcher) {
	boom := errors.New("connection reset")
	if _, err := m.Scan(t.Context(), Input{Part: Body, Body: io.MultiReader(strings.NewReader("abc"), iotest.ErrReader(boom))}); !errors.Is(err, boom) {
		t.Errorf("a read error was hidden: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Scan(ctx, Input{Part: Body, Body: strings.NewReader("abc")}); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled scan returned %v", err)
	}
}

func TestPlaintextFailures(t *testing.T) { testFailures(t, NewPlaintext(customers(t).Markers())) }
func TestDecoderFailures(t *testing.T)   { testFailures(t, decoder(t, customers(t).Markers())) }

func testConcurrent(t *testing.T, m Matcher, f people.File) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			res, err := m.Scan(t.Context(), Input{Part: Body, Body: strings.NewReader(f.People[0].Email)})
			if err != nil || len(res.Hits) != 1 {
				t.Errorf("hits %v, err %v", res.Hits, err)
			}
		})
	}
	wg.Wait()
}

func TestPlaintextIsSafeForConcurrentUse(t *testing.T) {
	f := customers(t)
	testConcurrent(t, NewPlaintext(f.Markers()), f)
}

func TestDecoderIsSafeForConcurrentUse(t *testing.T) {
	f := customers(t)
	testConcurrent(t, decoder(t, f.Markers()), f)
}

func gapReasons(r Result) (reasons []GapReason) {
	for _, g := range r.Gaps {
		reasons = append(reasons, g.Reason)
	}
	return reasons
}

func TestDecoderDamagedAndHostileInput(t *testing.T) {
	t.Parallel()
	f := customers(t)
	m := decoder(t, f.Markers())
	value := f.People[0].Email
	// Random-looking filler after the value, so cutting the end doesn't cut the value.
	var filler strings.Builder
	for i := range 20_000 {
		fmt.Fprintf(&filler, "%x,", i*7919)
	}
	whole := gz([]byte(value + filler.String()))

	// Repeated text forces real compression; see the note in cases.
	deep := []byte(strings.Repeat("synthetic record ", 20) + value)
	for range MaxDepth + 1 {
		deep = gz(deep)
	}

	tests := []struct {
		name string
		body []byte
		hits int
		gap  GapReason // empty means there must be none
	}{
		{"gzip cut short keeps what was read", whole[:len(whole)-200], 1, GapNotDecoded},
		{"gzip header followed by junk", append([]byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 3}, "not deflate data"...), 0, GapNotDecoded},
		{"too many layers", deep, 0, GapLimit},
		{"gzip bomb", gz(make([]byte, MaxDecodedBytes+(1<<20))), 0, GapLimit},
		{"ordinary words that look like base64", []byte(`{"status":"processing","trace":"deadbeefdeadbeef"}`), 0, ""},
		{"account digits inside a longer number", []byte(`{"trace":"77` + f.People[0].AccountNumber + `77"}`), 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := m.Scan(t.Context(), Input{Part: Body, Body: bytes.NewReader(tt.body)})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Hits) != tt.hits {
				t.Errorf("%d hits, want %d", len(res.Hits), tt.hits)
			}
			if tt.gap == "" && len(res.Gaps) > 0 || tt.gap != "" && !slices.Contains(gapReasons(res), tt.gap) {
				t.Errorf("gaps %v, want %q", res.Gaps, tt.gap)
			}
		})
	}
}

// Part 2 of the owner's task.
func TestDecoderJoinsValueSplitAcrossRequests(t *testing.T) {
	f := customers(t)
	m := decoder(t, f.Markers())
	value := f.People[0].AccountNumber
	send := func(id, workload, destination, body string) Result {
		res, err := m.Scan(t.Context(), Input{CaptureID: id, Workload: workload, Destination: destination, Part: Body, Body: strings.NewReader(body)})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := send("a", "logger", "logs.example", "chunk "+value[:7]); len(res.Hits) != 0 {
		t.Fatalf("half a value was reported: %v", res.Hits)
	}
	if res := send("b", "web", "logs.example", value[7:]+" end"); len(res.Hits) != 0 {
		t.Error("joined text from two different senders")
	}
	res := send("c", "logger", "logs.example", value[7:]+" end")
	if len(res.Hits) != 1 || !slices.Equal(res.Hits[0].JoinedWith, []string{"a"}) {
		t.Errorf("split value: %+v", res.Hits)
	}
}

func TestNew(t *testing.T) {
	if _, err := New("grep", nil); err == nil {
		t.Error("unknown name accepted")
	}
	for _, name := range []string{PlaintextName, DecoderName} {
		if m, err := New(name, nil); err != nil || m == nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
