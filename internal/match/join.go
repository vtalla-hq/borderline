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
	// maxRemembered is how many pieces are kept, over all senders. The oldest go.
	maxRemembered = 4096
	// maxPieces is how many of them one scan may add.
	maxPieces = 64
)

// piece is text next to an edge at which a value may have been cut: the start or end of a
// stream, a quoted string or a form value. Only text that is part of a marker is kept.
type piece struct {
	from   origin
	id     string // capture
	tail   bool   // text before the edge; otherwise after it
	stream bool   // the edge of the whole text, not of a string inside it
	text   string
	steps  []string
	offset int64
}

// origin is what two pieces must have in common.
type origin struct {
	workload, destination string
	part                  Part
	header                string
}

// memory finds values that were sent in two halves. It handles:
//   - two requests from one workload to one destination, in the same part of the request;
//   - halves arriving in either order or at once, with other requests in between;
//   - halves inside any encoding, each complete in itself.
//
// It does not handle a value cut in three, an encoded text that is itself cut (half a gzip
// stream is a gap), a half shorter than minPiece inside a string, or a half pushed out by
// maxRemembered newer pieces. Requests without a known workload or destination are not
// remembered, because joining those could mix up two senders.
type memory struct {
	mu     sync.Mutex
	pieces []piece // a ring once it is full
	oldest int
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
		for i := range m.pieces {
			old := m.pieces[(m.oldest+len(m.pieces)-1-i)%len(m.pieces)] // newest to oldest
			if old.tail != p.tail && old.from == p.from && old.id != p.id {
				s.join(p, old)
			}
		}
	}
	for _, p := range s.parts {
		if len(m.pieces) < maxRemembered {
			m.pieces = append(m.pieces, p)
			continue
		}
		m.pieces[m.oldest] = p
		m.oldest = (m.oldest + 1) % maxRemembered
	}
}

func (s *scan) join(p, old piece) {
	before, after := p, old
	if !p.tail {
		before, after = old, p
	}
	text, cut := before.text+after.text, len(before.text)
	s.d.index.find([]byte(text), 0, cut, func(m *pattern, start, end int) {
		tiny := min(cut-start, end-cut) < minPiece
		if end <= cut || tiny && (!before.stream || !after.stream) {
			return
		}
		if _, whole := s.hits[m.marker]; whole {
			return
		}
		offset := p.offset
		if p.tail {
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
	s, shortest := l.s, minPiece
	if stream && l.exact {
		shortest = 1
	}
	from, to := at, min(len(l.win), at+s.d.look)
	if tail {
		from, to = max(0, at-s.d.look), at
	}
	b := l.win[from:to]
	if tail && !s.d.index.endsInPart(b, shortest) || !tail && !s.d.index.startsInPart(b, shortest) {
		return
	}
	// The edges of whole texts come last, so there is always room left for them.
	if len(s.parts) >= maxPieces || !stream && len(s.parts) >= maxPieces*3/4 {
		return
	}
	stream = stream && l.exact
	if slices.ContainsFunc(s.parts, func(o piece) bool { return o.tail == tail && o.stream == stream && o.text == string(b) }) {
		return
	}
	s.parts = append(s.parts, piece{
		from: origin{s.in.Workload, s.in.Destination, s.in.Part, strings.ToLower(s.in.HeaderName)},
		id:   s.in.CaptureID, tail: tail, stream: stream,
		text: string(b), steps: l.steps(), offset: l.base + int64(from),
	})
}
