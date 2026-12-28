package match

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vtalla-hq/borderline/internal/people"
)

// Tests for what three reviews and a long fuzz run found.

func form(b []byte) []byte { return []byte("a=1&data=" + url.QueryEscape(string(b))) }

func random(seed uint64, n int) []byte {
	b := make([]byte, n)
	r := rand.New(rand.NewPCG(seed, 1))
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

// field is a protobuf field that holds a string or a message.
func field(number int, content string) string {
	b := binary.AppendUvarint(nil, uint64(number<<3|2))
	return string(binary.AppendUvarint(b, uint64(len(content)))) + content
}

// attribute is one attribute of an OTLP log record. Field 6, so its first byte is the digit 2.
func attribute(key, value string) string {
	return field(6, field(1, key)+field(2, field(1, value)))
}

func (p pairs) scan(t *testing.T, id, body string) Result {
	t.Helper()
	in := p.in
	in.CaptureID = id
	return scanBytes(t, p.m, in, []byte(body))
}

type pairs struct {
	m  Matcher
	in Input
}

func hitFields(r Result) (fields []people.Field) {
	for _, h := range r.Hits {
		fields = append(fields, h.Marker.Field)
	}
	return fields
}

func TestDecoderFindsValuesInProtobuf(t *testing.T) {
	f := customers(t)
	m := decoder(t, f.Markers())
	p := f.People[0]
	time := "\x09\x00\x00\x8b\xf3\xc5\x9e\x97\x17"
	long := strings.Repeat("a", 40)
	inString := func(b string) string { out, _ := json.Marshal(map[string]string{"d": b}); return string(out) }
	for name, tt := range map[string]struct {
		body string
		want []people.Field
	}{
		"a tag after the value":              {time + field(5, field(1, "paid from "+p.AccountNumber)) + attribute("svc", "bank"), []people.Field{people.AccountNumber}},
		"a tag and a length after the value": {time + field(5, field(1, p.AccountNumber)) + attribute("service", long), []people.Field{people.AccountNumber}},
		"a length before the value":          {time + field(5, field(1, p.AccountNumber+strings.Repeat(" ", 38))), []people.Field{people.AccountNumber}},
		"nothing binary nearby but far off":  {field(5, long+" "+p.AccountNumber) + attribute(long, "x"), []people.Field{people.AccountNumber}},
		"every field that ends in a digit": {field(5, field(1, "x")) + attribute("a", p.AccountNumber) + attribute("s", p.SIN) + attribute("d", p.DateOfBirth) + attribute("p", p.PostalCode) + attribute("t", p.Phone) + attribute("z", "z"),
			[]people.Field{people.Phone, people.SIN, people.DateOfBirth, people.PostalCode, people.AccountNumber}},
		"protobuf in a JSON string": {inString(time[1:4] + field(5, field(1, "paid from "+p.AccountNumber)) + attribute("svc", "bank")), []people.Field{people.AccountNumber}},
		// Three digits are more than a tag and a length.
		"a longer number": {time + field(5, field(1, "trace 123"+p.AccountNumber)) + field(5, field(1, "trace "+p.AccountNumber+"123")), nil},
		// Colours in a terminal are text.
		"a longer number in colour": {"\x1b[32mINFO\x1b[0m trace=7" + p.AccountNumber + "7\r\n", nil},
		"a longer number in text":   {"num\u00e9ro\t7" + p.AccountNumber + "\r\n", nil},
	} {
		if res := scanBytes(t, m, Input{Part: Body}, []byte(tt.body)); !slices.Equal(hitFields(res), tt.want) {
			t.Errorf("%s: found %v, want %v", name, hitFields(res), tt.want)
		}
	}
}

func TestDecoderIgnoresDigitsInsideHexIDs(t *testing.T) {
	f := customers(t)
	m := decoder(t, f.Markers())
	acct := f.People[0].AccountNumber
	sin := strings.ReplaceAll(f.People[0].SIN, " ", "")
	for body, want := range map[string]int{
		`{"id":"deadbeef` + acct + `cafe"}`:               0,
		"DEADBEEF" + acct + "CAFE":                        0,
		"id=deadbeef" + acct:                              0,
		"trace_" + acct + "cafebabe ":                     0,
		"trace-0af7651916cd4" + sin + "dd8448eb-01":       0,
		strings.Repeat("ab", 100) + acct + "ab":           0,
		field(2, "deadbeef"+acct+"cafe") + "\x00":         0,
		"acct" + acct:                                     1,
		"acc" + acct + ".":                                1,
		"account" + acct + "due":                          1,
		"replaced" + acct:                                 1,
		"trace_" + acct + "_cafe":                         1,
		`{"id":"deadbeef-` + acct + `-cafe"}`:             1,
		`{"id":"deadbeefcafe","account":"` + acct + `"}`:  1,
		`{"id":"deadbeefcafe","b":"` + acct + `CAD","c"}`: 1,
	} {
		if res := scanBytes(t, m, Input{Part: Body}, []byte(body)); len(res.Hits) != want {
			t.Errorf("%q: %d hits, want %d", body, len(res.Hits), want)
		}
	}
}

// Requests that have nothing to do with each other must not add up to a value.
func TestDecoderDoesNotJoinUnrelatedText(t *testing.T) {
	f := customers(t)
	p := f.People[0]
	sin, phone := strings.ReplaceAll(p.SIN, " ", ""), people.Forms(people.Phone, p.Phone)[2]
	body := Input{Workload: "bank", Destination: "v.example", Part: Body}
	length := Input{Workload: "bank", Destination: "v.example", Part: Header, HeaderName: "Content-Length"}
	for name, tt := range map[string]struct {
		in            Input
		first, second string
	}{
		"postal prefix and a random ID":    {body, `{"fsa":"` + p.PostalCode[:3] + `","n":1}`, `{"id":"` + strings.ReplaceAll(p.PostalCode, " ", "")[3:] + `xQb9"}`},
		"postal prefix in a form":          {body, "fsa=" + p.PostalCode[:3] + "&n=1", "id=" + p.PostalCode[3:] + "&n=1"},
		"numbers that make a SIN":          {body, `{"code":"` + sin[:3] + `"}`, `{"otp":"` + sin[3:] + `"}`},
		"numbers that make a phone":        {body, "code=" + phone[:4] + "&a=1", "ref=" + phone[4:] + "&b=2"},
		"end of a body and a short number": {body, "ref " + phone[:6], `{"n":"` + phone[6:] + `"}`},
		"lengths that make a SIN":          {length, sin[:4], sin[4:]},
		"random tokens that make a value":  {body, string(b64([]byte("xx" + p.PostalCode[:4]))), string(b64([]byte(p.PostalCode[4:] + "xxxx")))},
	} {
		for _, order := range [][2]string{{tt.first, tt.second}, {tt.second, tt.first}} {
			s := pairs{decoder(t, f.Markers()), tt.in}
			if res := append(s.scan(t, "a", order[0]).Hits, s.scan(t, "b", order[1]).Hits...); len(res) != 0 {
				t.Errorf("%s: %+v", name, res)
			}
		}
	}
}

func TestDecoderJoinsHalvesInHeaders(t *testing.T) {
	f := customers(t)
	acct := f.People[0].AccountNumber
	s := pairs{decoder(t, f.Markers()), Input{Workload: "bank", Destination: "v.example", Part: Header, HeaderName: "X-Meta"}}
	s.scan(t, "a", acct[:6])
	if res := s.scan(t, "b", acct[6:]); len(res.Hits) != 1 {
		t.Errorf("%+v", res)
	}
}

// A real half must outlive the ordinary requests that come between it and the other half.
func TestDecoderRemembersHalvesAmongOrdinaryRequests(t *testing.T) {
	t.Parallel()
	f := customers(t)
	m := decoder(t, f.Markers())
	acct := f.People[0].AccountNumber
	in := Input{CaptureID: "a", Workload: "logger", Destination: "logs.example", Part: Body}
	scanBytes(t, m, in, []byte("log: "+acct[:7]))
	r := rand.New(rand.NewPCG(5, 9))
	for i := range 3000 {
		for name, value := range map[string]string{
			"Content-Length": fmt.Sprint(100 + r.IntN(900)), "Accept-Encoding": "gzip", "X-Timestamp": fmt.Sprint(1735300000 + i),
			"Traceparent": fmt.Sprintf("00-%032x-%016x-01", r.Uint64(), r.Uint64()), "X-Request-Id": fmt.Sprintf("%016x", r.Uint64()),
		} {
			in := Input{CaptureID: fmt.Sprint(i), Workload: fmt.Sprint("svc", i%5), Destination: "logs.example", Part: Header, HeaderName: name}
			scanBytes(t, m, in, []byte(value))
		}
	}
	in.CaptureID = "b"
	if res := scanBytes(t, m, in, []byte(acct[7:]+" end")); len(res.Hits) != 1 {
		t.Error("the half was pushed out")
	}
}

func TestDecoderReadsHarmlessContentEncodings(t *testing.T) {
	f := customers(t)
	m := decoder(t, f.Markers())
	text := []byte(strings.Repeat("synthetic record ", 20) + f.People[0].Email)
	chunked := func(b []byte) []byte {
		return fmt.Appendf(nil, "%x\r\n%s\r\n0\r\nx-amz-checksum-crc32:AAAAAA==\r\n\r\n", len(b), b)
	}
	for _, tt := range []struct {
		encoding string
		body     []byte
		hits     int
		gap      bool
	}{
		{"aws-chunked", chunked(text), 1, false},
		{"gzip,aws-chunked", chunked(gz(text)), 1, false},
		{"x-gzip,aws-chunked", chunked(gz(text)), 1, false},
		{"UTF-8", text, 1, false},
		{"amz-1.0", text, 1, false},
		{"utf-8, gzip", gz(text), 1, false},
		{"br,aws-chunked", chunked([]byte("whatever")), 0, true}, // the chunks can be read, what is in them can't
		{"compress", []byte("whatever"), 0, true},
	} {
		res := scanBytes(t, m, Input{Part: Body, ContentEncoding: tt.encoding}, tt.body)
		if len(res.Hits) != tt.hits || len(res.Gaps) > 0 != tt.gap {
			t.Errorf("%s: %+v", tt.encoding, res)
		}
	}
}

// One in about 135,000 random tokens starts like zlib and even decompresses a little.
func TestDecoderIsQuietAboutTokensThatLookLikeZlib(t *testing.T) {
	t.Parallel()
	m := decoder(t, customers(t).Markers())
	r := rand.New(rand.NewPCG(1, 1))
	token := []byte("x\x9c")
	for range 20_000 {
		token = append(token[:2], 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
		for i := 2; i < len(token); i++ {
			token[i] = byte(r.Uint32())
		}
		if res := scanBytes(t, m, Input{Part: Body}, inJSON(b64(token))); len(res.Gaps) != 0 {
			t.Fatalf("%q: %v", token, res.Gaps)
		}
	}
	// Even a short text in damaged zlib is not a random token.
	cut := zl([]byte(`{"level":"info","message":"request done","path":"/v1/users","status":200}`))
	if res := scanBytes(t, m, Input{Part: Body}, inJSON(b64(cut[:len(cut)-15]))); len(res.Gaps) != 1 {
		t.Errorf("damaged zlib: %v", res.Gaps)
	}
}

func TestDecoderReadsPartHeadersAcrossWindows(t *testing.T) {
	m := decoder(t, customers(t).Markers())
	in := Input{Part: Body, ContentType: "multipart/form-data; boundary=XyZ"}
	for n := minWindow - 150; n < minWindow+10; n++ {
		before := "--XyZ\r\n\r\n" + strings.Repeat(".", n) + "\r\n"
		if res := scanBytes(t, m, in, append([]byte(before), part("Content-Transfer-Encoding: binary\r\n", []byte("hello"))...)); len(res.Gaps) != 0 {
			t.Fatalf("at %d: %v", n, res.Gaps)
		}
		if res := scanBytes(t, m, in, append([]byte(before), part("Content-Encoding: br, gzip\r\n", []byte("hello"))...)); len(res.Gaps) != 1 {
			t.Fatalf("at %d: brotli not reported", n)
		}
	}
}

func markersOf(t testing.TB, runs int) (ms []people.Marker) {
	t.Helper()
	for i := range runs {
		f, err := people.Generate(fmt.Sprintf("r%03d-9f3ac1d2", i), people.MaxPeople)
		if err != nil {
			t.Fatal(err)
		}
		ms = append(ms, f.Markers()...)
	}
	return ms
}

// Every street address of every run starts with the same words.
func TestDecoderCostDoesNotGrowWithMarkers(t *testing.T) {
	few, many := decoder(t, markersOf(t, 1)), decoder(t, markersOf(t, 50))
	for _, text := range []string{"rue Imaginaire-", `Imaginaire-"`} {
		body := gz(bytes.Repeat([]byte(text), (512<<10)/len(text)))
		a, b := time.Hour, time.Hour
		for range 4 { // in turn, so that a busy machine slows both down
			start := time.Now()
			scanBytes(t, few, Input{Part: Body, Workload: "w", Destination: "d"}, body)
			middle := time.Now()
			scanBytes(t, many, Input{Part: Body, Workload: "w", Destination: "d"}, body)
			a, b = min(a, middle.Sub(start)), min(b, time.Since(middle))
		}
		t.Logf("%q: %v with 180 markers, %v with 9,000", text, a, b)
		if b > 4*a {
			t.Errorf("%q: %v with 180 markers but %v with 9,000", text, a, b)
		}
	}
}

// The first escape in a base64 text can come at any distance from its start. What stands on
// both sides belongs together: here it is one gzip stream.
func TestDecoderReadsBase64WithALateEscape(t *testing.T) {
	t.Parallel()
	f := customers(t)
	normal, small := decoder(t, f.Markers()).(*Decoder), decoder(t, f.Markers()).(*Decoder)
	small.window = 8 * small.look
	for _, m := range []*Decoder{normal, small} {
		// The base64 of percent-encoded text has a slash only where every third byte is a
		// question mark. So write one of them as itself, at the place the test wants.
		zipped := url.QueryEscape(string(gz(append(noise(2*m.window), f.People[0].Email...))))
		zipped = strings.ReplaceAll(zipped, "~", "%7E")
		for _, eighths := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 12, 20} {
			at := eighths * m.window / 8 / 4 * 3
			at += strings.Index(zipped[at:], "%3F")
			plain := b64([]byte("aa"[:(5-at%3)%3] + zipped[:at] + "?" + zipped[at+3:]))
			slashes := bytes.ReplaceAll(inJSON(plain), []byte("/"), []byte(`\/`))
			for shape, body := range map[string][]byte{
				"form":              form(plain),
				"form, not first":   append([]byte("a=%20&"), form(plain)...),
				"JSON":              slashes,
				"JSON, not first":   append([]byte(`{"a":"\n"}`), slashes...),
				"JSON in JSON":      inString(slashes),
				"JSON in form":      form(slashes),
				"form in JSON":      inString(append([]byte{'"'}, form(plain)...)),
				"percent-encoded 2": form(form(plain)),
			} {
				res := scanBytes(t, m, Input{Part: Body}, body)
				if len(res.Hits) != 1 || len(res.Gaps) != 0 {
					t.Errorf("window %d, %s, escape after %d: hits %v, gaps %v", m.window, shape, bytes.IndexByte(plain, '/'), hitFields(res), res.Gaps)
				} else if steps := []string{StepPercent, StepBase64, StepPercent, StepGzip}; shape == "form" && !slices.Equal(res.Hits[0].Steps, steps) {
					t.Errorf("escape after %d: steps %q", bytes.IndexByte(plain, '/'), res.Hits[0].Steps)
				}
			}
		}
	}
}

// The edge of a window can fall between the \r and the \n of a line break. One of these
// offsets puts it there.
func TestDecoderReadsBase64AcrossLineBreaksAtAnyPlace(t *testing.T) {
	f := customers(t)
	m := decoder(t, f.Markers())
	noise := hx(random(7, 30_000))
	end := " " + f.People[0].Email + " end"
	compressed := string(mime(gz(append(slices.Clone(noise), end...))))
	for pad := range 78 {
		body := strings.Repeat("p", pad) + "\r\n\r\n" + compressed
		for name, b := range map[string][]byte{"mail": []byte(body), "form": form([]byte(body)), "JSON": inJSON([]byte(body))} {
			if res := scanBytes(t, m, Input{Part: Body}, b); len(res.Hits) != 1 || len(res.Gaps) > 0 {
				t.Errorf("%s, %d bytes before it: %d hits, gaps %v", name, pad, len(res.Hits), res.Gaps)
			}
		}
	}
}

func TestDecoderDoesNotTakeAFormulaForZlib(t *testing.T) {
	m := decoder(t, customers(t).Markers())
	for _, body := range []string{
		"Solve:\nx^2 + 1 = 0\n\ty = 3\n\tz = 4\nand report the answer.\n",
		"x^2\ty^2\tz^2\tw^2\r\n1\t4\t9\t16\r\nand so on, for many more lines",
	} {
		if res := scanBytes(t, m, Input{Part: Body}, []byte(body)); len(res.Gaps) > 0 {
			t.Errorf("%q: %v", body, res.Gaps)
		}
	}
}

func TestDecoderGzipMarkNeedsAMethod(t *testing.T) {
	m := decoder(t, customers(t).Markers())
	for body, gaps := range map[string]int{
		"\x1f\x8b\x00\x00\x01\x02 something else": 0,
		"\x1f\x8b\x08\x00\x01\x02 cut":            1,
		"\x1f\x8b\x08":                            1,
	} {
		if res := scanBytes(t, m, Input{Part: Body}, []byte(body)); len(res.Gaps) != gaps {
			t.Errorf("%q: %v", body, res.Gaps)
		}
	}
	if res := scanBytes(t, m, Input{Part: Body, ContentEncoding: "gzip"}, []byte("\x1f\x8b\x00\x00\x01\x02")); len(res.Gaps) != 1 {
		t.Errorf("declared: %v", res.Gaps)
	}
	// One in four million random tokens starts with these three bytes.
	if res := scanBytes(t, m, Input{Part: Body}, inJSON(b64([]byte("\x1f\x8b\x08\xe7 a random token")))); len(res.Gaps) != 0 {
		t.Errorf("token: %v", res.Gaps)
	}
	// Made on a Mac, and not at the start of the body.
	apple := gz([]byte(strings.Repeat("synthetic record ", 20) + customers(t).People[0].Email))
	apple[9] = 19
	if res := scanBytes(t, m, Input{Part: Body}, append([]byte{0, 0, 0, 1, 2}, apple...)); len(res.Hits) != 1 {
		t.Errorf("Apple: %+v", res)
	}
}

// Compressed bytes that became characters can't be undone here, but they must not pass as clean.
func TestDecoderReportsCompressedBytesWrittenAsCharacters(t *testing.T) {
	m := decoder(t, customers(t).Markers())
	characters := func(b []byte) string {
		r := make([]rune, len(b))
		for i, c := range b {
			r[i] = rune(c)
		}
		return string(r)
	}
	inString := func(s string) string { b, _ := json.Marshal(map[string]string{"data": s}); return string(b) }
	ascii := func(s string) string { // as Python's json.dumps writes it
		var b strings.Builder
		for _, r := range s {
			if r < ' ' || r > '~' {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
		return `{"data":"` + b.String() + `"}`
	}
	text := []byte(`{"some":"text"}` + string(noise(400)))
	best := []byte{0x78, 0xda}
	for name, body := range map[string]string{
		"gzip":                     inString(characters(gz(text))),
		"gzip, all ASCII":          ascii(characters(gz(text))),
		"gzip, bad UTF-8 replaced": inString(string(gz(text))),
		"gzip as a whole body":     characters(gz(text)),
		"zlib":                     inString(characters(zl(text))),
		"zlib, all ASCII":          ascii(characters(zl(text))),
		"zlib, best compression":   inString(characters(append(best, zl(text)[2:]...))),
		"zlib, bad UTF-8 replaced": inString(string(zl(text))),
		"zstd":                     inString(characters([]byte("\x28\xb5\x2f\xfd\x04\x00whatever"))),
	} {
		if res := scanBytes(t, m, Input{Part: Body}, []byte(body)); !slices.Equal(gapReasons(res), []GapReason{GapNotDecoded}) {
			t.Errorf("%s: gaps %v", name, res.Gaps)
		}
	}
	for _, body := range []string{
		`{"q":"x^2 + y^2","r":"x\u0001","name":"x\u00dan\u00e9"}`,
		`{"name":"xÚnico día é mañana, señor çà et là où ça"}`,
		`{"name":"x^日本語日本語日本語"}`,
		`{"n":"785e0112031405160718"}`, // a number that is x^ and control characters in hex
		inString("x^2\n\tx\x01\x02 and so on, in plain ASCII and with a é"),
	} {
		if res := scanBytes(t, m, Input{Part: Body}, []byte(body)); len(res.Gaps) != 0 {
			t.Errorf("%s: %v", body, res.Gaps)
		}
	}
}

// Escapes in escapes, with JSON and percent mixed in every order, make a tree of layers that
// are all open at the same time.
func TestDecoderBoundsOpenLayers(t *testing.T) {
	t.Parallel()
	m := decoder(t, customers(t).Markers())
	var words strings.Builder
	for order := range 1 << MaxDepth {
		word := "%41"
		for level := range MaxDepth {
			if order>>level&1 == 0 {
				word = fmt.Sprintf(`\u%04x`, word[0]) + word[1:]
			} else {
				word = fmt.Sprintf("%%%02x", word[0]) + word[1:]
			}
		}
		words.WriteString("a word " + word + " and more, ")
	}
	res := scanBytes(t, m, Input{Part: Body}, []byte(strings.Repeat(words.String(), 100)))
	if !slices.ContainsFunc(res.Gaps, func(g Gap) bool { return strings.Contains(g.Detail, "open at once") }) {
		t.Errorf("gaps %v", res.Gaps)
	}
}

// Where a base64 run starts in the window must not matter to the two layers that decide
// which of them decodes it.
func TestDecoderReadsEscapedBase64AtAnyPlace(t *testing.T) {
	t.Parallel()
	f := customers(t)
	m := decoder(t, f.Markers()).(*Decoder)
	m.window = 8 * m.look
	// The first escape is out of sight for a run at the end of a window, but close to its start.
	var run []byte
	for n := 400; ; n++ {
		run = b64(zl(append(noise(n), f.People[0].Email...)))
		if at := bytes.IndexByte(run, '/'); at > m.window/4-60 && at < m.window/4 {
			break
		}
		if n == 5000 {
			t.Fatal("no text with an escape there")
		}
	}
	run = bytes.ReplaceAll(run, []byte("/"), []byte(`\/`))
	for n := range 2 * m.window {
		body := slices.Concat([]byte(`{"a":"\n`), bytes.Repeat([]byte("."), n), []byte(`","b":"`), run, []byte(`"}`))
		if res := scanBytes(t, m, Input{Part: Body}, body); len(res.Hits) != 1 || len(res.Gaps) != 0 {
			t.Fatalf("at %d: hits %v, gaps %v", n, hitFields(res), res.Gaps)
		}
	}
}

// Bytes such as \n turn up by chance in compressed data. Undoing them would only make every
// upload be searched twice.
func TestFirstEscapeIgnoresBinary(t *testing.T) {
	m := decoder(t, customers(t).Markers()).(*Decoder)
	for name, tt := range map[string]struct {
		win  []byte
		want bool
	}{"binary": {random(1, 1<<20), false}, "text": {[]byte(`some text\nmore %41 text`), true}} {
		l := &layer{s: &scan{d: m}, win: tt.win}
		for _, sign := range []byte{'\\', '%'} {
			if at := l.firstEscape(&unescaper{sign: sign}, 0); at >= 0 != tt.want {
				t.Errorf("%s: %c found at %d", name, sign, at)
			}
		}
	}
}

// Many halves in strings must leave room for the one at the end of the body.
func TestDecoderKeepsRoomForTheEndOfTheBody(t *testing.T) {
	f := customers(t)
	acct := f.People[0].AccountNumber
	s := pairs{decoder(t, f.Markers()), Input{Workload: "bank", Destination: "v.example", Part: Body}}
	var many strings.Builder
	for i := range 2 * maxPieces {
		fmt.Fprintf(&many, `{"n":"%d %s"}`, i, acct[:5])
	}
	s.scan(t, "a", many.String()+" log: "+acct[:7])
	if res := s.scan(t, "b", acct[7:]+" end"); len(res.Hits) != 1 {
		t.Errorf("%+v", res)
	}
}
