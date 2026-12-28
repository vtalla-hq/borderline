package match

import (
	"slices"
	"strings"
	"sync"
)

const (
	// minPiece is the shortest half of a value that is trusted wherever a string or form
	// value ends. A shorter one counts only at the very start or end of the text sent.
	minPiece = 3
	// minJoined is the shortest value joined there. Unrelated IDs, codes and lengths do add up
	// to a postal code, a SIN or a phone number.
	minJoined = 12
	// maxRemembered is how many pieces are kept, over all senders. The oldest go.
	maxRemembered = 4096
	// maxPieces is how many of them one scan may add.
	maxPieces = 64
)

// piece is text next to an edge at which a value may have been cut: the start or end of a
// stream, a quoted string or a form value. Only text that is part of a marker is kept.
type piece struct {
	from    origin
	id      string // capture
	stream  bool   // the edge of a whole body, not of a string inside it
	text    string
	steps   []string
	offset  int64
	earlier int // number of the piece before this one with the same origin, or 0
}

// origin says where a piece comes from. Two halves differ only in tail.
type origin struct {
	workload, destination string
	part                  Part
	header                string
	tail                  bool // text before the edge; otherwise after it
}

// memory finds values that were sent in two halves. It handles:
//   - two requests from one workload to one destination, in the same part of the request;
//   - halves arriving in either order or at once, with other requests in between;
//   - halves inside any encoding, each complete in itself.
//
// It does not handle a value cut in three, an encoded text that is itself cut (half a gzip
// stream is a gap) or a half pushed out by maxRemembered newer pieces. Outside the very start
// and end of a body, so in strings, form values, URLs and headers, it does not join a value
// shorter than minJoined or a half shorter than minPiece. Requests without a known workload or destination are not
// remembered, because joining those could mix up two senders.
//
// A piece is compared with every remembered one of its origin, so requests of one busy sender
// get slower as the number of markers grows. docs/PROGRESS.md has measurements.
type memory struct {
	mu     sync.Mutex
	pieces []piece // a ring once it is full: piece n is at (n-1) % maxRemembered
	added  int     // the number of the newest piece
	newest map[origin]int
}

// join looks at the pieces of one scan next to those of earlier ones, then keeps them. It
// does both under one lock, so of two scans ending together, one always sees the other.
func (m *memory) join(s *scan) {
	if len(s.parts) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range s.parts {
		other := p.from
		other.tail = !other.tail
		for n := m.newest[other]; n > max(0, m.added-maxRemembered); {
			old := &m.pieces[(n-1)%maxRemembered]
			if old.id != p.id {
				s.join(p, *old)
			}
			n = old.earlier
		}
	}
	for _, p := range s.parts {
		p.earlier = m.newest[p.from]
		if len(m.pieces) < maxRemembered {
			m.pieces = append(m.pieces, p)
		} else {
			oldest := &m.pieces[m.added%maxRemembered]
			if m.newest[oldest.from] == m.added-maxRemembered+1 {
				delete(m.newest, oldest.from) // it was the last of its origin
			}
			*oldest = p
		}
		m.added++
		m.newest[p.from] = m.added
	}
}

func (s *scan) join(p, old piece) {
	before, after := p, old
	if !p.from.tail {
		before, after = old, p
	}
	text, cut := before.text+after.text, len(before.text)
	s.d.index.find([]byte(text), 0, cut, func(m *pattern, start, end int) {
		unsure := len(m.text) < minJoined || min(cut-start, end-cut) < minPiece
		if end <= cut || unsure && (!before.stream || !after.stream) {
			return
		}
		if _, whole := s.hits[m.marker]; whole {
			return
		}
		offset := p.offset
		if p.from.tail {
			offset += int64(start)
		}
		h := newHit(m, slices.Clone(p.steps), offset, []byte(text), start, end)
		h.JoinedWith = []string{old.id}
		s.hit(m.marker, h)
	})
}

// findEdges collects the pieces in this layer.
func (l *layer) findEdges(limit int, last bool) {
	if in := l.s.in; in.Workload == "" || in.Destination == "" {
		l.edgeAt = limit
		return
	}
	if l.base == 0 && l.edgeAt == 0 {
		l.addPiece(0, false, true)
	}
	for ; l.edgeAt < limit; l.edgeAt++ {
		switch l.win[l.edgeAt] {
		case '"':
			l.addPiece(l.edgeAt, true, false)
			l.addPiece(l.edgeAt+1, false, false)
		case '=':
			l.addPiece(l.edgeAt+1, false, false)
		case '&':
			l.addPiece(l.edgeAt, true, false)
		}
	}
	if last {
		l.addPiece(len(l.win), true, true)
	}
}

func (l *layer) addPiece(at int, tail, stream bool) {
	s := l.s
	// Nobody cuts a text into headers or URLs at any byte, as they do with a body.
	stream = stream && l.exact && s.in.Part == Body
	from, to := at, min(len(l.win), at+s.d.look)
	if tail {
		from, to = max(0, at-s.d.look), at
	}
	b := l.win[from:to]
	if !s.d.index.cutAt(b, tail, stream) {
		return
	}
	// The end of the body comes last, so there is always room left for it.
	if len(s.parts) >= maxPieces || !stream && len(s.parts) >= maxPieces*3/4 {
		return
	}
	if slices.ContainsFunc(s.parts, func(o piece) bool { return o.from.tail == tail && o.stream == stream && o.text == string(b) }) {
		return
	}
	s.parts = append(s.parts, piece{
		from: origin{s.in.Workload, s.in.Destination, s.in.Part, strings.ToLower(s.in.HeaderName), tail},
		id:   s.in.CaptureID, stream: stream,
		text: string(b), steps: l.steps(), offset: l.base + int64(from),
	})
}
