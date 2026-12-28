package match

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"

	"github.com/vtalla-hq/borderline/internal/people"
)

// minForm is the shortest text worth looking for. Anything shorter turns up by chance.
const minForm = 4

// pattern is one way a marker can be written.
type pattern struct {
	text   []byte
	marker int
	field  people.Field
	form   bool // spaces written as +, as HTML forms do
	number bool // nothing but digits
}

// index finds all patterns in one pass, however many there are (the Wu-Manber algorithm).
// It looks at the last two of the next `shortest` bytes. For most pairs no pattern has them
// there, and shift says how far it can jump.
type index struct {
	shortest, longest int
	shift             [1 << 16]uint8
	// Thousands of street addresses start with the same words. So this holds only the lengths
	// of the patterns to look for, longest first, by the pair that gives shift 0.
	at    map[uint16][]int
	whole map[string][]*pattern // by text
	// The two sides of a value cut in two.
	befores, afters halves
}

// halves are the texts that a value cut in two can leave on one side of the cut.
type halves struct {
	long    map[string]bool  // each half, and whether the value has minJoined characters
	lengths map[string][]int // of the halves, by the (up to 3) bytes next to the cut
	starts  [1 << 16]bool    // the first two of three such bytes, to skip most lookups
}

func (x *halves) add(text, key string, long bool) {
	x.long[text] = x.long[text] || long
	if n := len(text); !slices.Contains(x.lengths[key], n) {
		x.lengths[key] = append(x.lengths[key], n)
	}
	if len(key) == minPiece {
		x.starts[uint16(key[0])<<8|uint16(key[1])] = true
	}
}

func newIndex(markers []people.Marker) (*index, error) {
	x := &index{at: map[uint16][]int{}, whole: map[string][]*pattern{}}
	for _, side := range []*halves{&x.befores, &x.afters} {
		side.long, side.lengths = map[string]bool{}, map[string][]int{}
	}
	var all []*pattern
	for i, m := range markers {
		for _, f := range m.Forms {
			if f == "" {
				continue
			}
			if len(f) < minForm {
				return nil, fmt.Errorf("marker %s %s: %q is too short to search for", m.PersonID, m.Field, f)
			}
			p := pattern{text: []byte(f), marker: i, field: m.Field}
			p.number = !slices.ContainsFunc(p.text, func(c byte) bool { return !isDigit(c) })
			all = append(all, &p)
			if plus := bytes.ReplaceAll(p.text, []byte(" "), []byte("+")); !bytes.Equal(plus, p.text) {
				all = append(all, &pattern{text: plus, marker: i, field: m.Field, form: true})
			}
		}
	}
	if len(all) == 0 {
		return x, nil
	}
	// The longest of the forms starting at one place is reported.
	slices.SortStableFunc(all, func(a, b *pattern) int { return cmp.Compare(len(b.text), len(a.text)) })
	x.longest = len(all[0].text)
	x.shortest = min(len(all[len(all)-1].text), 255)
	for i := range x.shift {
		x.shift[i] = uint8(x.shortest - 1) //nolint:gosec // at most 254
	}
	for _, p := range all {
		for j := 1; j < x.shortest; j++ {
			pair := uint16(p.text[j-1])<<8 | uint16(p.text[j])
			x.shift[pair] = min(x.shift[pair], uint8(x.shortest-1-j)) //nolint:gosec // at most 253
			if j == x.shortest-1 && !slices.Contains(x.at[pair], len(p.text)) {
				x.at[pair] = append(x.at[pair], len(p.text))
			}
		}
		text := string(p.text)
		x.whole[text] = append(x.whole[text], p)
		for cut := 1; cut < len(text); cut++ {
			x.befores.add(text[:cut], text[max(0, cut-minPiece):cut], len(text) >= minJoined)
			x.afters.add(text[cut:], text[cut:min(len(text), cut+minPiece)], len(text) >= minJoined)
		}
	}
	return x, nil
}

// find calls found for every pattern in b that starts in [from, limit).
func (x *index) find(b []byte, from, limit int, found func(p *pattern, start, end int)) {
	if x.shortest == 0 {
		return
	}
	for e := from + x.shortest - 1; e < len(b) && e-x.shortest+1 < limit; {
		pair := uint16(b[e-1])<<8 | uint16(b[e])
		if n := x.shift[pair]; n > 0 {
			e += int(n)
			continue
		}
		start := e - x.shortest + 1
		for _, n := range x.at[pair] {
			if start+n > len(b) {
				continue
			}
			for _, p := range x.whole[string(b[start:start+n])] {
				if p.standsAlone(b, start, start+n) {
					found(p, start, start+n)
				}
			}
		}
		e++
	}
}

// nearby is how far around a match standsAlone looks. Every match has this much context.
const nearby = 2 * ExcerptContext

// shortestID is the length of a span ID. "acc" or "due" next to an account number is a word.
const shortestID = 16

// standsAlone tells a value from the same digits or letters inside something longer.
func (p *pattern) standsAlone(b []byte, start, end int) bool {
	from := max(0, start-nearby)
	around := b[from:min(len(b), end+nearby)]
	before, after := 0, 0 // digits
	for isDigit(b[start]) && before < 4 && start-before > 0 && isDigit(b[start-before-1]) {
		before++
	}
	for isDigit(b[end-1]) && after < 3 && end+after < len(b) && isDigit(b[end+after]) {
		after++
	}
	// +15145550142 is the usual way to send a phone number. The 1 is the country code.
	if code := string(b[start-before : start]); p.field == people.Phone && (code == "1" || code == "001") {
		before = 0
	}
	// In protobuf and the like, a digit next to the value can be the tag or the length of a
	// field, one byte each. Three digits can't.
	if most := max(before, after); most > 2 || most > 0 && isText(around) {
		return false
	}
	if p.number {
		// The digits of a fraction such as 0.999012345678.
		if start >= 2 && string(b[start-2:start]) == "0." && (start == 2 || !isAlnum(b[start-3])) {
			return false
		}
		// Part of an ID such as deadbeef999012345678cafe.
		first, last := start-from, end-from
		for first > 0 && isHex(around[first-1]) {
			first--
		}
		for last < len(around) && isHex(around[last]) {
			last++
		}
		if last-first >= shortestID && (first == 0 || !isAlnum(around[first-1])) && (last == len(around) || !isAlnum(around[last])) {
			return false
		}
	}
	// Six letters and digits do turn up by chance in a long base64 text.
	if p.field == people.PostalCode && len(p.text) == 6 && start > 0 && end < len(b) && isAlnum(b[start-1]) && isAlnum(b[end]) {
		return false
	}
	return true
}

// cutAt reports whether b has part of a value next to a cut: at its end for the part before
// the cut, at its start for the part after it. stream is as in piece.
func (x *index) cutAt(b []byte, before, stream bool) bool {
	shortest, side := minPiece, &x.afters
	if stream {
		shortest = 1
	}
	if before {
		side = &x.befores
	}
	next := func(n int) []byte {
		if before {
			return b[len(b)-n:]
		}
		return b[:n]
	}
	for k := min(minPiece, len(b)); k >= shortest; k-- {
		if key := next(k); k == minPiece && !side.starts[uint16(key[0])<<8|uint16(key[1])] {
			continue
		}
		for _, n := range side.lengths[string(next(k))] {
			if n <= len(b) {
				if long, ok := side.long[string(next(n))]; ok && (long || stream) {
					return true
				}
			}
		}
	}
	return false
}

func isHex(c byte) bool   { return hexRuns.value[c] != notInRun }
func isDigit(c byte) bool { return '0' <= c && c <= '9' }
func isAlnum(c byte) bool { return isDigit(c) || 'a' <= c|0x20 && c|0x20 <= 'z' }
