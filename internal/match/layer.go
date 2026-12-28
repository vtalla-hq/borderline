package match

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// layer is one stream of bytes: the body, or something decoded out of another layer.
//
// Bytes collect in win. When it is full, each search below handles the new positions once,
// up to `look` bytes before the end, and then the window slides on. So every position is
// handled with at least `look` bytes on both sides, or the edge of the stream, however the
// bytes arrived. That is why a value cut in two by a read is still found.
type layer struct {
	s      *scan
	parent *layer
	step   string
	exact  bool // no guessing on the way here, so its edges are the edges of the sender's text

	win     []byte
	base    int64     // stream offset of win[0]
	decoded [512]byte // where a run is decoded to on its way here
	// undone has the last character of the escape for each byte that was written as one, or 0.
	// It is nil unless this layer is its parent without escapes. The parent already handled
	// what no escape touches.
	undone []byte

	// The next position in win for each search.
	searched, inflateAt, edgeAt int

	declared  []string // Content-Encodings still to undo, outermost last
	inflating *inflater
	escapes   [2]unescaper
	runs      [2]runner
	handed    []handover // runs this layer is to go on with
	passed    []handover // runs that a layer below is to go on with, once it is at the escape
}

func (l *layer) reset() {
	l.win, l.base, l.undone = l.win[:0], 0, nil
	l.searched, l.inflateAt, l.edgeAt = 0, 0, 0
	l.declared, l.inflating = nil, nil
	l.escapes = [2]unescaper{{step: StepJSON, sign: '\\'}, {step: StepPercent, sign: '%'}}
	l.runs = [2]runner{{kind: &base64Runs}, {kind: &hexRuns}}
	l.handed, l.passed = l.handed[:0], l.passed[:0]
}

// child opens a layer inside l, or reports why it can't and returns nil.
func (l *layer) child(step string) *layer {
	s := l.s
	switch {
	case s.stopped:
		return nil
	case l.depth() >= MaxDepth:
		s.gap(l, GapLimit, tooDeep())
		return nil
	case s.open >= maxOpenLayers:
		s.limit(l, "too many nested layers open at once")
		return nil
	}
	s.open++
	var c *layer
	if n := len(s.free); n > 0 {
		c, s.free = s.free[n-1], s.free[:n-1]
	} else {
		c = &layer{}
	}
	c.s, c.parent, c.step = s, l, step
	c.exact = l.exact && step != StepBase64 && step != StepBase64URL && step != StepHex
	c.reset()
	return c
}

func (l *layer) depth() (n int) {
	for ; l.parent != nil; l = l.parent {
		n++
	}
	return n
}

func (l *layer) steps() []string {
	steps := []string{}
	for ; l != nil && l.parent != nil; l = l.parent {
		steps = append(steps, l.step)
	}
	slices.Reverse(steps)
	return steps
}

// write takes the next bytes of the stream. undone is nil or as long as p.
func (l *layer) write(p, undone []byte) {
	s := l.s
	if l.parent != nil {
		if s.stopped {
			return
		}
		s.work += int64(len(p))
		if s.work > MaxDecodedBytes+workPerBodyByte*s.read+workPerInflatedByte*s.inflated {
			s.limit(l, "too many possible decodings")
			return
		}
	}
	for len(p) > 0 {
		n := min(len(p), s.d.window-len(l.win))
		l.win = append(l.win, p[:n]...)
		p = p[n:]
		if undone != nil {
			l.undone = append(l.undone, undone[:n]...)
			undone = undone[n:]
		}
		if len(l.win) == s.d.window {
			l.process(false)
		}
	}
}

// close handles what is left and gives the layer back.
func (l *layer) close() {
	l.process(true)
	for _, h := range append(l.handed, l.passed...) {
		closeAll(h.out[:]) // a limit was hit
	}
	if l.parent != nil {
		l.s.open--
		l.s.free = append(l.s.free, l)
	}
}

func (l *layer) process(last bool) {
	limit := len(l.win)
	if !last {
		limit -= l.s.d.look
	}
	l.search(limit)
	l.inflate(limit, last)
	for i := range l.escapes {
		l.openEscapes(&l.escapes[i], limit)
	}
	// Before the layers without escapes get these bytes, so that a run can be handed to them.
	for i := range l.runs {
		l.decodeRuns(&l.runs[i], limit, last)
	}
	for i := range l.escapes {
		l.unescape(&l.escapes[i], limit, last)
	}
	l.findEdges(limit, last)
	if l.s.multipart {
		l.partEncodings()
	}
	if last {
		return
	}
	drop := min(limit, l.runs[0].at, l.runs[1].at) - l.s.d.look
	l.base += int64(drop)
	l.win = l.win[:copy(l.win, l.win[drop:])]
	if l.undone != nil {
		l.undone = l.undone[:copy(l.undone, l.undone[drop:])]
	}
	for _, at := range []*int{&l.searched, &l.inflateAt, &l.edgeAt, &l.escapes[0].at, &l.escapes[1].at, &l.runs[0].at, &l.runs[1].at} {
		*at -= drop
	}
}

// touched reports whether an escape was undone in win[from:to]. Without one, the parent
// layer has the same bytes and has handled them.
func (l *layer) touched(from, to int) bool {
	return l.undone == nil || firstMark(l.undone[max(0, from):min(len(l.undone), to)]) >= 0
}

// firstMark finds the first byte of undone that is not 0.
func firstMark(undone []byte) int {
	return slices.IndexFunc(undone, func(c byte) bool { return c != 0 })
}

func (l *layer) search(limit int) {
	l.s.d.index.find(l.win, l.searched, limit, func(p *pattern, start, end int) {
		// An escape nearby matters too: in %20999012345678 the 20 is not a number.
		if l.touched(start-nearby, end+nearby) {
			l.s.hit(p.marker, newHit(p, l.steps(), l.base+int64(start), l.win, start, end))
		}
	})
	l.searched = limit
}

func newHit(p *pattern, steps []string, offset int64, b []byte, start, end int) Hit {
	h := Hit{Steps: steps, Offset: offset, Excerpt: excerpt(b, start, end)}
	if p.form {
		h.Steps = append(h.Steps, StepForm)
		h.Excerpt = strings.ReplaceAll(h.Excerpt, "+", " ")
	}
	return h
}

var partEncoding = regexp.MustCompile(`(?i)\ncontent-(?:transfer-)?encoding:[ \t]*([\w-]{1,40})[\w-]*[ \t]*[\r\n;,]`)

// partEncodings reports multipart parts in an encoding that is not undone. Base64 and gzip
// are recognised by their content, like everywhere else.
func (l *layer) partEncodings() {
	for _, m := range partEncoding.FindAllSubmatch(l.win, -1) {
		if enc := strings.ToLower(string(m[1])); enc != "gzip" && !slices.Contains(asIs, enc) {
			l.s.gap(l, GapNotDecoded, "a multipart part has encoding "+enc+", which this matcher cannot read")
		}
	}
}

// unescaper feeds a copy of the layer with one kind of escape undone to a new layer. It
// starts at the first escape, so text without any costs nothing.
type unescaper struct {
	step string
	sign byte
	at   int
	out  *layer
}

const longestEscape = len(`\ud83d\ude00`)

func (l *layer) openEscapes(u *unescaper, limit int) {
	if u.out != nil {
		return
	}
	// Look through the whole window, so that the new layer starts well before the escape.
	if l.firstEscape(u, u.at) >= 0 {
		u.out = l.child(u.step)
	}
	if u.out == nil {
		u.at = limit
		return
	}
	u.out.base, u.out.undone = l.base, []byte{}
	u.at = 0
}

func (l *layer) unescape(u *unescaper, limit int, last bool) {
	if u.out == nil {
		return
	}
	for u.at < limit {
		n := bytes.IndexByte(l.win[u.at:limit], u.sign)
		if n < 0 {
			n = limit - u.at
		}
		for n > 0 {
			k := min(n, len(zeros))
			u.out.write(l.win[u.at:u.at+k], zeros[:k])
			u.at += k
			n -= k
		}
		if u.at == limit {
			break
		}
		if text, n := undo(l.win[u.at:], u.sign); n > 0 {
			var b [utf8.UTFMax]byte
			size := 1
			if u.sign == '%' {
				b[0] = byte(text) //nolint:gosec // two hex digits, a byte and not a character
			} else {
				size = utf8.EncodeRune(b[:], text)
			}
			l.handDown(u)
			mark := l.win[u.at+n-1]
			u.out.write(append(u.out.decoded[:0], b[:size]...), []byte{mark, mark, mark, mark}[:size])
			u.at += n
		} else {
			u.out.write(l.win[u.at:u.at+1], zeros[:1])
			u.at++
		}
	}
	if last {
		u.out.close()
	}
}

var zeros [1024]byte

// firstEscape finds an escape that is really one: new in this layer, and in text. Compressed
// bytes contain things like \n by chance.
func (l *layer) firstEscape(u *unescaper, from int) int {
	for i := from; ; i++ {
		n := bytes.IndexByte(l.win[i:], u.sign)
		if n < 0 {
			return -1
		}
		i += n
		if _, n := undo(l.win[i:], u.sign); n > 0 && l.touched(i, i+1) && isText(l.win[max(0, i-8):min(len(l.win), i+8)]) {
			return i
		}
	}
}

// undo reads the escape b starts with: a character for \, a byte for %. n is the length of
// the escape, or 0 if it isn't one.
func undo(b []byte, sign byte) (v rune, n int) {
	if len(b) < 2 {
		return 0, 0
	}
	if sign == '%' {
		if v, ok := hexNumber(b[1:], 2); ok {
			return v, 3
		}
		return 0, 0
	}
	if i := strings.IndexByte(`"\/bfnrt`, b[1]); i >= 0 {
		return rune("\"\\/\b\f\n\r\t"[i]), 2
	}
	if b[1] != 'u' {
		return 0, 0
	}
	v, ok := hexNumber(b[2:], 4)
	if !ok {
		return 0, 0
	}
	if v >= 0xd800 && v < 0xdc00 && len(b) >= longestEscape && b[6] == '\\' && b[7] == 'u' {
		if low, ok := hexNumber(b[8:], 4); ok && low >= 0xdc00 && low < 0xe000 {
			return (v-0xd800)<<10 + (low - 0xdc00) + 0x10000, longestEscape
		}
	}
	return v, 6
}

func hexNumber(b []byte, digits int) (v rune, ok bool) {
	if len(b) < digits {
		return 0, false
	}
	for _, c := range b[:digits] {
		d := hexRuns.value[c]
		if d == notInRun {
			return 0, false
		}
		v = v<<4 | rune(d)
	}
	return v, true
}

// isText accepts UTF-8 without control characters, except the one that starts a colour in
// a terminal. The ends may cut a character in two.
func isText(b []byte) bool {
	for i := 0; i < utf8.UTFMax-1 && len(b) > 0 && !utf8.RuneStart(b[0]); i++ {
		b = b[1:]
	}
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			return !utf8.FullRune(b)
		}
		if r < ' ' && r != '\n' && r != '\r' && r != '\t' && r != '\x1b' || r == 0x7f {
			return false
		}
		b = b[n:]
	}
	return true
}
