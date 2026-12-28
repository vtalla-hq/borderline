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
	at                map[uint16][]*pattern // by the pair that gives shift 0
	// Where a pattern may be cut in two, by the (up to 3) bytes next to the cut.
	endings, beginnings map[string][]cutPattern
}

type cutPattern struct {
	*pattern
	cut int
}

func newIndex(markers []people.Marker) (*index, error) {
	x := &index{at: map[uint16][]*pattern{}, endings: map[string][]cutPattern{}, beginnings: map[string][]cutPattern{}}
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
			if j == x.shortest-1 {
				x.at[pair] = append(x.at[pair], p)
			}
		}
		for cut := 1; cut < len(p.text); cut++ {
			before, after := string(p.text[max(0, cut-minPiece):cut]), string(p.text[cut:min(len(p.text), cut+minPiece)])
			x.endings[before] = append(x.endings[before], cutPattern{p, cut})
			x.beginnings[after] = append(x.beginnings[after], cutPattern{p, cut})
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
		for _, p := range x.at[pair] {
			if bytes.HasPrefix(b[start:], p.text) && p.standsAlone(b, start, start+len(p.text)) {
				found(p, start, start+len(p.text))
			}
		}
		e++
	}
}

// standsAlone tells a value from the same digits or letters inside something longer.
func (p *pattern) standsAlone(b []byte, start, end int) bool {
	if isDigit(b[end-1]) && end < len(b) && isDigit(b[end]) {
		return false
	}
	if isDigit(b[start]) {
		i := start
		for i > 0 && start-i < 4 && isDigit(b[i-1]) {
			i--
		}
		// +15145550142 is the usual way to send a phone number. The 1 is the country code.
		code := string(b[i:start])
		if code != "" && (p.field != people.Phone || code != "1" && code != "001") {
			return false
		}
	}
	// The digits of a fraction such as 0.999012345678.
	if p.number && start >= 2 && string(b[start-2:start]) == "0." && (start == 2 || !isAlnum(b[start-3])) {
		return false
	}
	// Six letters and digits do turn up by chance in a long base64 text.
	if p.field == people.PostalCode && len(p.text) == 6 && start > 0 && end < len(b) && isAlnum(b[start-1]) && isAlnum(b[end]) {
		return false
	}
	return true
}

// endsInPart reports whether b ends with the beginning of a pattern, of at least shortest bytes.
func (x *index) endsInPart(b []byte, shortest int) bool {
	for n := min(minPiece, len(b)); n >= shortest; n-- {
		for _, c := range x.endings[string(b[len(b)-n:])] {
			if bytes.HasSuffix(b, c.text[:c.cut]) {
				return true
			}
		}
	}
	return false
}

// startsInPart reports whether b starts with the end of a pattern, of at least shortest bytes.
func (x *index) startsInPart(b []byte, shortest int) bool {
	for n := min(minPiece, len(b)); n >= shortest; n-- {
		for _, c := range x.beginnings[string(b[:n])] {
			if bytes.HasPrefix(b, c.text[c.cut:]) {
				return true
			}
		}
	}
	return false
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }
func isAlnum(c byte) bool { return isDigit(c) || 'a' <= c|0x20 && c|0x20 <= 'z' }
