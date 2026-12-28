package match

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"
	"iter"
	"sync"
)

const (
	// openCost is charged against MaxDecodedBytes for each gzip member or zlib stream.
	// Otherwise a bomb full of empty ones would cost time without ever reaching the limit.
	openCost = 256
	// zlibProof is how much must come out before something is called zlib. Its two-byte
	// header is no proof, and random bytes can decode to a few bytes before they fail.
	zlibProof = 16
)

var (
	gzipMagic = []byte{0x1f, 0x8b, 8}

	// Formats that hide text and are not undone.
	unreadable = []struct{ magic, name string }{
		{"\x28\xb5\x2f\xfd", "zstd"}, {"\xfd7zXZ\x00", "xz"}, {"\x04\x22\x4d\x18", "lz4"},
		{"PK\x03\x04", "zip"}, {"%PDF-", "PDF"},
		{"BZh11AY&SY", "bzip2"}, {"BZh21AY&SY", "bzip2"}, {"BZh31AY&SY", "bzip2"},
		{"BZh41AY&SY", "bzip2"}, {"BZh51AY&SY", "bzip2"}, {"BZh61AY&SY", "bzip2"},
		{"BZh71AY&SY", "bzip2"}, {"BZh81AY&SY", "bzip2"}, {"BZh91AY&SY", "bzip2"},
	}
	mayBeMagic = [256]bool{0x1f: true, 'x': true, 0x28: true, 0xfd: true, 0x04: true, 'P': true, '%': true, 'B': true}
)

// inflate finds compressed data anywhere in the layer and decompresses it as it goes past.
func (l *layer) inflate(limit int, last bool) {
	if l.base == 0 && l.inflateAt == 0 && len(l.win) > 0 {
		l.undoDeclared()
	}
	for l.inflateAt < limit {
		if l.inflating == nil {
			if !mayBeMagic[l.win[l.inflateAt]] || !l.touched(l.inflateAt-1, l.inflateAt+3) || !l.openAt(l.inflateAt) {
				l.inflateAt++
				continue
			}
		}
		l.inflateAt += l.inflating.feed(l.formBytes(l.inflateAt, limit))
		if l.inflating.ended {
			l.inflating = nil
		}
	}
	if last && l.inflating != nil {
		l.inflating.finish()
		l.inflating = nil
	}
}

// formBytes returns win[from:to] for decompressing. In percent-encoded binary data, a plus
// sign that is not escaped stands for a space.
func (l *layer) formBytes(from, to int) []byte {
	b := l.win[from:to]
	if l.step != StepPercent || bytes.IndexByte(b, '+') < 0 {
		return b
	}
	b = bytes.Clone(b)
	for i, c := range b {
		if c == '+' && l.undone[from+i] == 0 {
			b[i] = ' '
		}
	}
	return b
}

// undoDeclared handles the outermost Content-Encoding, if the sender named one.
func (l *layer) undoDeclared() {
	if len(l.declared) == 0 {
		return
	}
	rest, enc := l.declared[:len(l.declared)-1], l.declared[len(l.declared)-1]
	switch enc {
	case "gzip", "x-gzip":
		l.open(StepGzip, true, rest)
	case "deflate":
		l.open(StepZlib, true, rest)
	default:
		l.s.gap(l, GapNotDecoded, "content encoding "+enc[:min(len(enc), 40)]+", which this matcher cannot read")
	}
}

// openAt opens what starts at win[i], if it is compressed data.
func (l *layer) openAt(i int) bool {
	b := l.win[i:]
	start := l.base == 0 && i == 0
	body := start && l.parent == nil && l.s.in.Part == Body
	switch {
	case body && bytes.HasPrefix(b, gzipMagic[:2]), start && bytes.HasPrefix(b, gzipMagic), gzipHeader(b):
		return l.open(StepGzip, true, nil)
	case !start && (i == 0 || l.win[i-1] != '=' && l.win[i-1] != '"' && l.win[i-1] != '\n'):
		return false // the marks below are too short to trust just anywhere
	case len(b) >= 2 && b[0] == 'x' && (b[1] == 0x01 || b[1] == 0x5e || b[1] == 0x9c || b[1] == 0xda):
		return l.open(StepZlib, body && b[1] != '^', nil)
	}
	for _, u := range unreadable {
		if bytes.HasPrefix(b, []byte(u.magic)) {
			l.s.gap(l, GapNotDecoded, u.name+" data, which this matcher cannot read")
		}
	}
	return false
}

// gzipHeader checks every fixed bit of a gzip header, so that random bytes hardly ever pass.
func gzipHeader(b []byte) bool {
	return len(b) >= 10 && bytes.HasPrefix(b, gzipMagic) && b[3] < 0x20 &&
		(b[8] == 0 || b[8] == 2 || b[8] == 4) && (b[9] <= 13 || b[9] == 255)
}

var errStopped = errors.New("scan stopped")

// inflater turns a decompressor, which pulls its input, into something bytes can be pushed
// into. The decompressor runs as a coroutine that pauses whenever it needs more. The two
// never run at the same time, and scan.stop ends any that is still paused.
type inflater struct {
	s     *scan
	from  *layer
	to    *layer
	sure  bool // it is known to be compressed, so any failure is a gap
	src   []byte
	eof   bool
	out   int64
	yield func(struct{}) bool
	next  func() (struct{}, bool)
	stop  func()
	ended bool
}

// open starts decompressing. It returns false if that is not possible.
func (l *layer) open(step string, sure bool, declared []string) bool {
	to := l.child(step)
	if to == nil {
		return false
	}
	to.declared = declared
	f := &inflater{s: l.s, from: l, to: to, sure: sure}
	f.next, f.stop = iter.Pull(func(yield func(struct{}) bool) {
		f.yield = yield
		f.run()
	})
	l.s.inflaters[f] = true
	l.inflating = f
	return true
}

// feed returns how many bytes were used. The compressed data may end before p does.
func (f *inflater) feed(p []byte) int {
	f.src = p
	if _, more := f.next(); !more {
		f.ended = true
		delete(f.s.inflaters, f)
	}
	return len(p) - len(f.src)
}

func (f *inflater) finish() {
	f.eof = true
	f.feed(nil)
}

// wait makes sure there is a byte to read. It returns io.EOF at the end of the stream.
func (f *inflater) wait() error {
	for len(f.src) == 0 {
		if f.eof {
			return io.EOF
		}
		if !f.yield(struct{}{}) {
			return errStopped
		}
	}
	return nil
}

func (f *inflater) Read(p []byte) (int, error) {
	if err := f.wait(); err != nil {
		return 0, err
	}
	n := copy(p, f.src)
	f.src = f.src[n:]
	return n, nil
}

// ReadByte is what keeps decompressors from reading past the end of the compressed data.
func (f *inflater) ReadByte() (byte, error) {
	if err := f.wait(); err != nil {
		return 0, err
	}
	c := f.src[0]
	f.src = f.src[1:]
	return c, nil
}

func (f *inflater) run() {
	err := f.inflate()
	if errors.Is(err, errStopped) {
		return
	}
	if err != nil && (f.sure || f.out >= zlibProof) {
		f.s.gap(f.from, GapNotDecoded, f.to.step+" data is damaged or cut short")
	}
	f.to.close()
}

// decompressor is reused, because each holds 40 KB of tables and history.
type decompressor struct {
	gzip gzip.Reader
	zlib io.ReadCloser // nil until needed
	buf  [4096]byte
}

var decompressors = sync.Pool{New: func() any { return &decompressor{} }}

func (f *inflater) inflate() error {
	d := decompressors.Get().(*decompressor)
	defer decompressors.Put(d)
	if f.to.step == StepZlib {
		// Content-Encoding: deflate means zlib, but some senders leave its header out.
		if err := f.wait(); err != nil {
			return err
		}
		if f.src[0]&0x0f != 8 {
			return f.copy(flate.NewReader(f), d.buf[:])
		}
		var err error
		if d.zlib == nil {
			d.zlib, err = zlib.NewReader(f)
		} else {
			err = d.zlib.(zlib.Resetter).Reset(f, nil)
		}
		if err != nil {
			return err
		}
		return f.copy(d.zlib, d.buf[:])
	}
	for {
		if err := d.gzip.Reset(f); err != nil {
			return err
		}
		d.gzip.Multistream(false) // so that whatever follows the last member is left alone
		if err := f.copy(&d.gzip, d.buf[:]); err != nil || f.s.stopped {
			return err
		}
		if err := f.wait(); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if f.src[0] != gzipMagic[0] {
			return nil
		}
	}
}

// copy moves everything r returns into the new layer. It is what stops a bomb: all
// decompression of a scan is counted in one place, whatever layer it happens in.
func (f *inflater) copy(r io.Reader, buf []byte) error {
	f.s.inflated += openCost
	for {
		n, err := r.Read(buf)
		f.out += int64(n)
		f.s.inflated += int64(n)
		if f.s.ctx.Err() != nil {
			return errStopped
		}
		if f.s.inflated > MaxDecodedBytes {
			f.s.limit(f.from, "more than the decompression limit of one request")
		}
		if f.s.stopped {
			return nil
		}
		f.to.write(buf[:n], nil)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
