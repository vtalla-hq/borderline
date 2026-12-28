package match

import (
	"bytes"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

// Whatever surrounds a value, a plain search finds it, and arrival speed changes nothing.
func FuzzPlaintext(f *testing.F) {
	file := customers(f)
	m := NewPlaintext(file.Markers())
	value := file.People[0].Email
	f.Add([]byte(`{"to":"`), []byte(`"}`))
	f.Add([]byte{0x1f, 0x8b}, []byte{})
	f.Add([]byte(value[:5]), []byte(value))
	f.Fuzz(func(t *testing.T, before, after []byte) {
		body := bytes.Join([][]byte{before, []byte(value), after}, nil)
		whole, err := m.Scan(t.Context(), Input{Part: Body, Body: bytes.NewReader(body)})
		if err != nil {
			t.Fatal(err)
		}
		slow, err := m.Scan(t.Context(), Input{Part: Body, Body: iotest.OneByteReader(bytes.NewReader(body))})
		if err != nil {
			t.Fatal(err)
		}
		if len(whole.Hits) == 0 || len(whole.Hits) != len(slow.Hits) {
			t.Fatalf("whole read found %d, byte by byte found %d", len(whole.Hits), len(slow.Hits))
		}
		for i, h := range whole.Hits {
			if h.Offset != slow.Hits[i].Offset || h.Offset != int64(bytes.Index(body, []byte(h.Marker.Value))) {
				t.Errorf("offset %d is wrong", h.Offset)
			}
		}
	})
}

// Each byte of layers adds one encoding, so the fuzzer builds nestings nobody wrote by
// hand. Run it with:
//
//	go test ./internal/match -run '^$' -fuzz '^FuzzDecoder$' -fuzztime 5m
func FuzzDecoder(f *testing.F) {
	file := customers(f)
	m := decoder(f, file.Markers())
	// The smallest window makes even short bodies slide through it many times.
	small := decoder(f, file.Markers()).(*Decoder)
	small.window = 8 * small.look
	// Three people, so that one place where a value is found can't hide another where it is not.
	inText, ends, starts := file.Markers()[:9], file.Markers()[9:18], file.Markers()[18:]
	f.Add([]byte("before "), []byte(" after"), []byte{0, 1, 2})
	f.Add([]byte{}, []byte{}, []byte{0, 1, 2, 0, 1, 2})
	f.Add([]byte(`{"a":"b\n"}`), bytes.Repeat([]byte("%41+"), 400), []byte{3, 4, 5, 6, 7, 1})
	f.Add([]byte("H4sI"), []byte("x^"), []byte{7, 7, 6, 6, 8})
	f.Fuzz(func(t *testing.T, before, after, layers []byte) {
		// Raw junk on its own must never crash or hang the decoder.
		if _, err := m.Scan(t.Context(), Input{Part: Body, Body: bytes.NewReader(before)}); err != nil {
			t.Fatal(err)
		}
		// Long input only slows the fuzzer down.
		if len(layers) > MaxDepth || len(before)+len(after) > 4096 {
			t.Skip()
		}
		clean := func(b []byte) string { return strings.ToValidUTF8(string(b), "?") }
		// Spaces keep the values apart from digits or letters in the junk around them.
		text := clean(before) + " "
		for _, m := range inText {
			text += m.Value + " "
		}
		// In protobuf, what stands next to a value can be a digit too: the 2 in front of a
		// field number 6, or a length of 48 to 57.
		for i := range ends {
			text += field(5, field(1, "is "+ends[i].Value)) + attribute("svc", "bank")
			text += field(5, field(1, fmt.Sprintf("%-50s", starts[i].Value)))
		}
		body := []byte(text + " " + clean(after))
		depth := 0
		for _, l := range layers {
			depth++
			switch l % 9 {
			case 0:
				body = gz(body)
			case 1:
				body = b64(body)
			case 2:
				body = inJSON(b64(body)) // JSON can't hold raw gzip bytes
			case 3:
				body = zl(body)
			case 4:
				body = b64url(body)
			case 5:
				body = hx(body)
			case 6:
				body = []byte("a=1&data=" + url.QueryEscape(string(body)))
			case 7: // slashes escaped, as PHP does
				body = bytes.ReplaceAll(inJSON(b64(body)), []byte("/"), []byte(`\/`))
				depth++
			case 8: // base64 with line breaks, in JSON
				body = inJSON(mime(body))
				depth++
			}
		}
		if depth > MaxDepth || len(body) > 1<<20 {
			t.Skip()
		}
		for name, m := range map[string]Matcher{"normal": m, "small window": small} {
			res, err := m.Scan(t.Context(), Input{Part: Body, Body: iotest.HalfReader(bytes.NewReader(body))})
			if err != nil {
				t.Fatal(err)
			}
			for _, marker := range file.Markers() {
				if !slices.ContainsFunc(res.Hits, func(h Hit) bool { return h.Marker.Value == marker.Value }) {
					t.Errorf("%s: %s of %s lost under layers %v: %+v", name, marker.Field, marker.PersonID, layers, res)
				}
			}
		}
	})
}
