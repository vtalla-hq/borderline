package match

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/vtalla-hq/borderline/internal/people"
)

const readSize = 64 << 10

// Plaintext looks for each marker exactly as written. It is the comparison baseline: what
// you would find by searching the traffic with grep.
type Plaintext struct {
	markers []people.Marker
	forms   [][][]byte // per marker
	longest int
	windows sync.Pool // of *[]byte; a request has many small headers, each scanned alone
}

// NewPlaintext prepares a search for the markers.
func NewPlaintext(markers []people.Marker) *Plaintext {
	p := &Plaintext{markers: markers, forms: make([][][]byte, len(markers))}
	for i, m := range markers {
		for _, f := range m.Forms {
			if f == "" {
				continue // would match everywhere
			}
			p.forms[i] = append(p.forms[i], []byte(f))
			p.longest = max(p.longest, len(f))
		}
	}
	p.windows.New = func() any {
		b := make([]byte, p.keep()+readSize)
		return &b
	}
	return p
}

// keep is how much of each window is searched again with the next read, so a value cut in
// two by a read is still found, along with the text around it.
func (p *Plaintext) keep() int { return p.longest + 2*ExcerptContext }

// Scan implements Matcher.
func (p *Plaintext) Scan(ctx context.Context, in Input) (Result, error) {
	var res Result
	if in.Part == Body {
		if enc := strings.ToLower(strings.TrimSpace(in.ContentEncoding)); enc != "" && enc != "identity" {
			res.Gaps = append(res.Gaps, Gap{GapNotDecoded, "body has content encoding " + enc + ", which a plain-text search cannot read"})
		}
	}

	pooled := p.windows.Get().(*[]byte)
	defer p.windows.Put(pooled)
	window := (*pooled)[:0]
	var base int64 // stream offset of window[0]
	found := make([]bool, len(p.markers))

	for {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		n, err := io.ReadFull(in.Body, window[len(window):cap(window)])
		window = window[:len(window)+n]
		last := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
		if err != nil && !last {
			return Result{}, err
		}
		if base == 0 && in.Part == Body && len(res.Gaps) == 0 && bytes.HasPrefix(window, []byte{0x1f, 0x8b}) {
			res.Gaps = append(res.Gaps, Gap{GapNotDecoded, "body is gzip, which a plain-text search cannot read"})
		}

		limit := len(window) // a match must end by here to be reported from this window
		if !last {
			limit -= ExcerptContext
		}
		for i := range p.markers {
			if found[i] {
				continue
			}
			if start, end, ok := earliest(window, p.forms[i]); ok && end <= limit {
				found[i] = true
				res.Hits = append(res.Hits, Hit{
					Marker:  p.markers[i],
					Steps:   []string{},
					Offset:  base + int64(start),
					Excerpt: excerpt(window, start, end),
				})
			}
		}
		if last {
			break
		}
		drop := len(window) - p.keep()
		base += int64(drop)
		window = window[:copy(window, window[drop:])]
	}
	slices.SortStableFunc(res.Hits, func(a, b Hit) int { return int(a.Offset - b.Offset) })
	return res, nil
}

// earliest finds the leftmost form in b, and the longest one if several start there.
func earliest(b []byte, forms [][]byte) (start, end int, ok bool) {
	for _, f := range forms {
		i := bytes.Index(b, f)
		if i < 0 {
			continue
		}
		if !ok || i < start || (i == start && i+len(f) > end) {
			start, end, ok = i, i+len(f), true
		}
	}
	return start, end, ok
}

func excerpt(b []byte, start, end int) string {
	return string(b[max(0, start-ExcerptContext):min(len(b), end+ExcerptContext)])
}
