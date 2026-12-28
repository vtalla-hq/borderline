package match

import "bytes"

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
	duplicate         // the parent decodes this run, unless an escape turns up in it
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
	to   *layer // nil when a limit was hit
	skip int
	bits uint32
	n    uint
}

const (
	// A run cut by an escape within this many characters is left to the layer in which that
	// escape is undone. It has to be less than half a window, which that layer always sees.
	cutByEscape = 4096
	peek        = 64
)

func (l *layer) decodeRuns(r *runner, limit int, last bool) {
	for r.at < limit {
		if r.mode == between {
			for r.at < limit && r.kind.value[l.win[r.at]] == notInRun {
				r.at++
			}
			if r.at == limit || !l.startRun(r, last) {
				return
			}
			continue
		}
		end, known := r.end(l.win, r.at, r.line, last)
		if !known {
			end = min(end, limit)
		}
		if r.mode == duplicate {
			if i := bytes.IndexByte(l.undone[r.at:end], 1); i >= 0 {
				r.at, r.mode = r.at+i, between
				continue
			}
		}
		r.feed(l.win[r.at:end])
		r.at = end
		if known {
			r.finish()
		}
	}
	if last && r.mode != between {
		r.finish()
	}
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
func (l *layer) startRun(r *runner, last bool) bool {
	start := r.at
	end, known := r.end(l.win, start, 0, last)
	if !known && start > l.s.d.window/2 {
		return false // look again once the window has moved, with at least half of it ahead
	}
	r.line = 0
	switch {
	case known && uint(end-start)*r.kind.bits < uint(l.s.d.index.shortest)*8: //nolint:gosec // end >= start
		r.at = end // too short to hold a value
	case !l.touched(start-1, end+1):
		r.mode = duplicate
	case l.escaped(start - 1), known && end-start <= cutByEscape && l.escaped(end):
		r.mode = passing
	case l.depth >= MaxDepth:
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
			r.out[i] = runDecoder{to: l.child(step), skip: i}
		}
	}
	return true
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
		if d := &r.out[i]; d.to != nil {
			d.decode(r.kind, p, func(b []byte) { d.to.write(b, nil) })
		}
	}
}

func (d *runDecoder) decode(k *runKind, p []byte, write func([]byte)) {
	var buf [512]byte
	n := 0
	for _, c := range p {
		v := k.value[c]
		if v == notInRun {
			continue // a line break
		}
		if d.skip > 0 {
			d.skip--
			continue
		}
		d.bits = d.bits<<k.bits | uint32(v)
		if d.n += k.bits; d.n < 8 {
			continue
		}
		d.n -= 8
		buf[n] = byte(d.bits >> d.n) //nolint:gosec // the low byte is what we want
		if n++; n == len(buf) {
			write(buf[:])
			n = 0
		}
	}
	write(buf[:n])
}

func (r *runner) finish() {
	if r.mode == decoding {
		for i := range r.out[:r.kind.starts] {
			if to := r.out[i].to; to != nil {
				to.close()
			}
		}
	}
	r.mode = between
}

// readable reports whether the start of a run decodes to something that can't be chance.
func (r *runner) readable(run []byte) bool {
	ok := false
	(&runDecoder{}).decode(r.kind, run, func(b []byte) { ok = isText(b) || bytes.HasPrefix(b, gzipMagic) })
	return ok
}
