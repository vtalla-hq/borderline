package match

import (
	"encoding/binary"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/vtalla-hq/borderline/internal/people"
)

// Tests for what two reviews and a long fuzz run found.

// field is a protobuf field that holds a string or a message.
func field(number int, content string) string {
	b := binary.AppendUvarint(nil, uint64(number<<3|2))
	return string(binary.AppendUvarint(b, uint64(len(content)))) + content
}

// attribute is one attribute of an OTLP log record. Field 6, so its first byte is the digit 2.
func attribute(key, value string) string {
	return field(6, field(1, key)+field(2, field(1, value)))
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
