package match

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/vtalla-hq/borderline/internal/people"
)

const (
	// minWindow is how much of a layer is looked at in one go.
	minWindow = 16 << 10
	// maxOpenLayers bounds memory: each open layer holds at most one window.
	maxOpenLayers = 256
	// These bound time. Undoing base64, hex or escapes never makes text longer, but each run
	// is tried at several starting points, and those could branch at every level. So all
	// layers together may hold this many times the body and what was decompressed from it.
	workPerBodyByte     = 16
	workPerInflatedByte = 4
	maxGaps             = 64
)

// Decoder finds markers under gzip, zlib, base64, base64url, hex, percent encoding and JSON
// escapes, nested in any order, and values split over two requests (see join.go).
//
// Every layer is a stream with a sliding window. Whatever a layer decodes is pushed into a
// new layer that does the same, so nothing is ever held whole. Form fields and multipart
// parts need no layer of their own: their content is searched where it stands.
//
// These are missed without a gap, beyond what docs/CONTRACT.md section 4 excludes.
//
// Compressed data:
//   - zlib, zstd, zip and the like that do not start a layer, a line, a form value or a quoted
//     string. So zstd in a gRPC frame, zlib behind a length as in MySQL's COMPRESS, and zlib
//     in base64 that is one part of a longer path;
//   - formats with nothing to know them by, when no header names them: raw deflate as in SAML
//     redirects, brotli, snappy;
//   - zlib that is damaged or cut off before 32 bytes of text came out, and less than 32 bytes
//     of zlib that were written as characters.
//
// Encodings:
//   - quoted-printable, except that a multipart body gets a gap. So also in base64 mail;
//   - UTF-16 without a charset in the Content-Type;
//   - bytes written as a list of numbers, as Node does with a Buffer in JSON;
//   - base32, base85, HTML entities, hex with separators, and escapes such as \x40;
//   - base64 with spaces, or with line breaks after a number of characters that 4 does not divide;
//   - a value of which one part is JSON-escaped and another percent-encoded;
//   - escapes less than 8 bytes from binary data, unless another one within the same window is in text;
//   - a value that starts in the first bytes of base64 that stands right behind a backslash.
//
// Values that are cut or wrapped (join.go says which halves are put together):
//   - by a line break or by the edge of a chunk in an S3 upload (aws-chunked);
//   - over three or more requests;
//   - over two requests, if the value has less than 12 characters or a half less than 3, except
//     at the very start and end of a body;
//   - in the middle of base64, hex or an escape. Half a gzip stream does give a gap.
//
// Values taken for part of something else:
//   - digits next to other digits, after "0.", or in a hexadecimal ID of 16 or more characters;
//   - a postal code without its space between other letters or digits.
//
// Some gaps are reported although nothing was missed: for well-formed content exactly MaxDepth
// layers deep, sometimes a layer or two less, and for base64 of zlib inside gzip that stored
// it as it was, where a block header cuts text longer than 64 KB.
type Decoder struct {
	markers []people.Marker
	index   *index
	look    int // bytes of context every position gets on both sides
	window  int
	buffers sync.Pool // of *[]byte, to read the body into
	memory  memory
}

// NewDecoder prepares a search for the markers.
func NewDecoder(markers []people.Marker) (Matcher, error) {
	x, err := newIndex(markers)
	if err != nil {
		return nil, err
	}
	d := &Decoder{markers: markers, index: x, look: x.longest + 2*ExcerptContext}
	d.window = max(minWindow, 8*d.look)
	d.memory.newest = map[origin]int{}
	d.buffers.New = func() any { b := make([]byte, 32<<10); return &b }
	return d, nil
}

// Scan implements Matcher.
func (d *Decoder) Scan(ctx context.Context, in Input) (Result, error) {
	s := &scan{d: d, ctx: ctx, in: in, hits: map[int]Hit{}}
	defer s.stop()
	root := &layer{s: s, exact: true}
	root.reset()
	if in.Part == Body {
		for enc := range strings.SplitSeq(strings.ToLower(in.ContentEncoding), ",") {
			if enc = strings.TrimSpace(enc); enc != "" && !slices.Contains(asIs, enc) {
				root.declared = append(root.declared, enc)
			}
		}
		kind := strings.ToLower(in.ContentType)
		s.multipart = strings.HasPrefix(strings.TrimSpace(kind), "multipart/")
		if strings.Contains(kind, "utf-16") || strings.Contains(kind, "utf-32") {
			s.gap(nil, GapNotDecoded, "the text is UTF-16 or UTF-32, which this matcher cannot read")
		}
	}

	buf := d.buffers.Get().(*[]byte)
	defer d.buffers.Put(buf)
	for {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		n, err := in.Body.Read(*buf)
		s.read += int64(n)
		root.write((*buf)[:n], nil)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Result{}, err
		}
	}
	root.close()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	d.memory.join(s)

	res := Result{Gaps: s.gaps}
	for i := range d.markers {
		if h, ok := s.hits[i]; ok {
			res.Hits = append(res.Hits, h)
		}
	}
	return res, nil
}

// scan is the state all layers of one Scan share. Everything runs on one goroutine at a
// time, so it needs no lock.
type scan struct {
	d         *Decoder
	ctx       context.Context
	in        Input
	multipart bool

	hits  map[int]Hit // by marker
	gaps  []Gap
	parts []piece // possible halves of a split value

	read     int64 // of the body
	inflated int64 // decompressed so far, against MaxDecodedBytes
	work     int64 // written to all layers below the body
	stopped  bool  // a limit was hit: stop decoding, keep searching the body itself

	open      int // layers
	free      []*layer
	inflaters []*inflater // all, to stop them
	idle      []*inflater // those that can be used again
}

// stop ends the coroutines of a scan that did not finish.
func (s *scan) stop() {
	for _, f := range s.inflaters {
		f.stop()
	}
}

func (s *scan) gap(l *layer, reason GapReason, detail string) {
	if steps := l.steps(); len(steps) > 0 {
		detail = "inside " + strings.Join(steps, ", ") + ": " + detail
	}
	g := Gap{reason, detail}
	if len(s.gaps) < maxGaps && !slices.Contains(s.gaps, g) {
		s.gaps = append(s.gaps, g)
	}
}

// limit reports that decoding stops here, for this scan as a whole.
func (s *scan) limit(l *layer, detail string) {
	if !s.stopped {
		s.stopped = true
		s.gap(l, GapLimit, detail)
	}
}

// hit keeps the match with the fewest steps, and the earliest of those.
func (s *scan) hit(marker int, h Hit) {
	if old, ok := s.hits[marker]; !ok || len(h.Steps) < len(old.Steps) {
		h.Marker = s.d.markers[marker]
		s.hits[marker] = h
	}
}

func tooDeep() string { return fmt.Sprintf("more than %d nested layers", MaxDepth) }
