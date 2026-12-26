package match

import (
	"bytes"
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

// Skeleton for the decoder. Each byte of layers adds one encoding, so the fuzzer builds
// nestings nobody wrote by hand. Run it with:
//
//	go test ./internal/match -run '^$' -fuzz '^FuzzDecoder$' -fuzztime 5m
func FuzzDecoder(f *testing.F) {
	file := customers(f)
	m := decoder(f, file.Markers())
	value := file.People[0].Email
	f.Add([]byte("before "), []byte(" after"), []byte{0, 1, 2})
	f.Add([]byte{}, []byte{}, []byte{0, 1, 2, 0, 1, 2})
	f.Fuzz(func(t *testing.T, before, after, layers []byte) {
		// Raw junk on its own must never crash or hang the decoder.
		if _, err := m.Scan(t.Context(), Input{Part: Body, Body: bytes.NewReader(before)}); err != nil {
			t.Fatal(err)
		}
		// inJSON needs valid text, and long input only slows the fuzzer down.
		if len(layers) > MaxDepth/2 || len(before)+len(after) > 4096 {
			t.Skip()
		}
		clean := func(b []byte) string { return strings.ToValidUTF8(string(b), "?") }
		// Spaces keep the value apart from digits or letters in the junk around it.
		body := []byte(clean(before) + " " + value + " " + clean(after))
		for _, l := range layers {
			switch l % 3 {
			case 0:
				body = gz(body)
			case 1:
				body = b64(body)
			case 2:
				body = inJSON(b64(body)) // JSON can't hold raw gzip bytes
			}
		}
		res, err := m.Scan(t.Context(), Input{Part: Body, Body: iotest.HalfReader(bytes.NewReader(body))})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Hits) == 0 {
			t.Errorf("value lost under layers %v", layers)
		}
	})
}
