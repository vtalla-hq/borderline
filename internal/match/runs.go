package match

import (
	"bytes"
	"math"
	"slices"
)

const notInRun = 0xff

// runKind is an encoding that shows up as an unbroken run of certain characters.
type runKind struct {
	value [256]byte // of each character, or notInRun
	bits  uint      // per character
	// Nothing says where in a run the encoded part begins (v1/SGVsbG8 is one run), but the
	// decoded bytes only depend on it modulo this many characters. All are tried.
	starts int
}

var (
	// Both base64 alphabets at once: they only differ in how they write 62 and 63.
	base64Runs = newRunKind(6, 4, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/",
		"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_")
	hexRuns = newRunKind(4, 2, "0123456789abcdef", "0123456789ABCDEF")
)

func newRunKind(bits uint, starts int, alphabets ...string) runKind {
	k := runKind{bits: bits, starts: starts}
	for i := range k.value {
		k.value[i] = notInRun
	}
	for _, a := range alphabets {
		for v, c := range []byte(a) {
			k.value[c] = byte(v) //nolint:gosec // below 64
		}
	}
	return k
}

type runMode int

const (
	between   runMode = iota
	decoding          // out is being fed
	duplicate         // the parent decodes this run, as far as no escape turns up in it
	passing           // not for this layer
)

// runner decodes the runs of one kind in a layer as they go past.
type runner struct {
	kind *runKind
	at   int
	mode runMode
	line int // characters since the run or its last line break began
	out  [4]runDecoder
}

type runDecoder struct {
	to   *layer // nil when a limit was hit, or nothing long enough would come out
	skip int
	bits uint32
	n    uint
}

// handover is a run that was being decoded when it came to an escape. Only the layer in which
// that escape is undone knows how the run goes on, so that layer gets the decoders.
type handover struct {
	at   int64 // offset in the layer
	kind *runKind
	out  [4]runDecoder
	line int
}

const peek = 64

func (l *layer) decodeRuns(r *runner, limit int, last bool) {
	for r.at < limit {
		i, next := l.nextHanded(r)
		if r.at >= next {
			h := l.handed[i]
			l.handed = slices.Delete(l.handed, i, i+1)
			if r.mode == decoding { // from the start of the run, so nothing is missing
				closeAll(h.out[:])
				continue
			}
			r.mode, r.out, r.line = decoding, h.out, h.line
		}
		if r.mode == between {
			for r.at < min(limit, next) && r.kind.value[l.win[r.at]] == notInRun {
				r.at++
			}
			if r.at < min(limit, next) && !l.startRun(r, next, last) {
				return
			}
			continue
		}
		end, known := r.end(l.win, r.at, r.line, last)
		if !known {
			end = min(end, limit)
		}
		if next > r.at && next <= end {
			end, known = next, false
		}
		if r.mode == duplicate {
			if i := firstMark(l.undone[r.at:end]); i >= 0 {
				r.at, r.mode = r.at+i, between
				continue
			}
		}
		r.feed(l.win[r.at:end])
		r.at = end
		if known && r.mode == decoding && l.escaped(end) {
			l.passed = append(l.passed, handover{l.base + int64(end), r.kind, r.out, r.line})
			r.mode = between
		} else if known {
			r.finish()
		}
	}
	if last && r.mode != between {
		r.finish()
	}
}

// nextHanded finds the next run of this kind that was handed to the layer.
func (l *layer) nextHanded(r *runner) (i, at int) {
	i = slices.IndexFunc(l.handed, func(h handover) bool { return h.kind == r.kind })
	if i < 0 {
		return i, math.MaxInt
	}
	return i, int(l.handed[i].at - l.base)
}

// handDown gives the runs that end at the escape u is at to the layer without the escape.
func (l *layer) handDown(u *unescaper) {
	l.passed = slices.DeleteFunc(l.passed, func(h handover) bool {
		if h.at != l.base+int64(u.at) {
			return false
		}
		for _, d := range h.out {
			if d.to != nil {
				d.to.parent = u.out
			}
		}
		h.at = u.out.base + int64(len(u.out.win))
		u.out.handed = append(u.out.handed, h)
		return true
	})
}

// end finds where a run that goes on at i stops. known is false if more bytes are needed to
// tell. MIME puts a line break every 64 or 76 characters, which is always a multiple of 4.
func (r *runner) end(b []byte, i, line int, last bool) (end int, known bool) {
	for ; i < len(b); i++ {
		if r.kind.value[b[i]] != notInRun {
			line++
			continue
		}
		next := i + 1
		if b[i] == '\r' && next < len(b) && b[next] == '\n' {
			next++
		}
		if (b[i] == '\n' || b[i] == '\r') && line > 0 && line%4 == 0 && next < len(b) && r.kind.value[b[next]] != notInRun {
			i, line = next-1, 0
			continue
		}
		break
	}
	return i, last || i+longestEscape <= len(b)
}

// startRun decides what to do with the run at r.at. It returns false to wait for more bytes.
// next is where the next run was handed to this layer.
func (l *layer) startRun(r *runner, next int, last bool) bool {
	start := r.at
	end, known := r.end(l.win, start, 0, last)
	if !known && start > l.s.d.window/2 {
		return false // look again once the window has moved, with at least half of it ahead
	}
	r.line = 0
	switch {
	case next <= end:
		r.mode = duplicate
	case known && uint(end-start)*r.kind.bits < uint(l.s.d.index.shortest)*8: //nolint:gosec // end >= start
		r.at = end // too short to hold a value
	case !l.touched(start, end+1) && !l.startsInEscape(r.kind, start):
		r.mode = duplicate
	case l.escaped(start - 1), known && end-start <= l.s.d.window/4 && l.escaped(end):
		// Left whole to the layer in which that escape is undone. That layer sees at least
		// half a window of a run before it decides, so it will notice the escape. A longer run
		// is decoded here and handed to that layer at the escape.
		r.mode = passing
	case l.depth() >= MaxDepth:
		r.mode = passing
		if r.readable(l.win[start:min(end, start+peek)]) {
			l.s.gap(l, GapLimit, tooDeep())
		}
	default:
		r.mode = decoding
		step := StepHex
		if r.kind == &base64Runs {
			step = StepBase64
			if run := l.win[start:end]; bytes.ContainsAny(run, "-_") && !bytes.ContainsAny(run, "+/") {
				step = StepBase64URL
			}
		}
		for i := range r.kind.starts {
			r.out[i] = runDecoder{skip: i}
			if !known || uint(end-start-i)*r.kind.bits >= uint(l.s.d.index.shortest)*8 { //nolint:gosec // see above
				r.out[i].to = l.child(step)
			}
		}
	}
	return true
}

// startsInEscape reports whether the parent took the end of an escape for the start of this
// run, or may have: in \nSGVsbG8 the n looks like base64. The quote in \"SGVsbG8 does not.
func (l *layer) startsInEscape(k *runKind, start int) bool {
	if start == 0 || l.undone[start-1] == 0 {
		return false
	}
	mark := l.undone[start-1]
	return mark == '\\' || k.value[mark] != notInRun
}

// escaped reports whether an escape starts at i that another layer undoes.
func (l *layer) escaped(i int) bool {
	if i < 0 || i >= len(l.win) {
		return false
	}
	for _, u := range l.escapes {
		if u.out != nil && l.win[i] == u.sign {
			_, n := undo(l.win[i:], u.sign)
			return n > 0
		}
	}
	return false
}

func (r *runner) feed(p []byte) {
	for _, c := range p {
		if r.kind.value[c] == notInRun {
			r.line = 0
		} else {
			r.line++
		}
	}
	if r.mode != decoding {
		return
	}
	for i := range r.out[:r.kind.starts] {
		d := &r.out[i]
		for rest := p; d.to != nil && len(rest) > 0; {
			k := min(len(rest), len(d.to.decoded)) // decoding never makes it longer
			d.to.write(d.to.decoded[:d.decode(r.kind, rest[:k], d.to.decoded[:])], nil)
			rest = rest[k:]
		}
	}
}

// decode returns how many bytes it put in out.
func (d *runDecoder) decode(k *runKind, p, out []byte) int {
	bits, n, size := d.bits, d.n, 0
	for _, c := range p {
		v := k.value[c]
		if v == notInRun {
			continue // a line break
		}
		if d.skip > 0 {
			d.skip--
			continue
		}
		bits = bits<<k.bits | uint32(v)
		if n += k.bits; n >= 8 {
			n -= 8
			out[size] = byte(bits >> n) //nolint:gosec // the low byte is what we want
			size++
		}
	}
	d.bits, d.n = bits, n
	return size
}

func (r *runner) finish() {
	if r.mode == decoding {
		closeAll(r.out[:r.kind.starts])
	}
	r.mode = between
}

func closeAll(out []runDecoder) {
	for _, d := range out {
		if d.to != nil {
			d.to.close()
		}
	}
}

// readable reports whether the start of a run decodes to something that can't be chance.
func (r *runner) readable(run []byte) bool {
	var out [peek]byte
	b := out[:(&runDecoder{}).decode(r.kind, run, out[:])]
	return isText(b) || bytes.HasPrefix(b, gzipMagic)
}
