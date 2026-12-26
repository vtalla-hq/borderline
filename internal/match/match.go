// Package match searches outgoing traffic for the markers planted in fake customers.
package match

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/vtalla-hq/borderline/internal/people"
)

// Part says which piece of a request is being scanned.
type Part string

// The parts of a request.
const (
	URL    Part = "url"
	Header Part = "header"
	Body   Part = "body"
)

// The values allowed in Hit.Steps.
const (
	StepGzip      = "gzip"
	StepZlib      = "zlib"
	StepBase64    = "base64"
	StepBase64URL = "base64url"
	StepHex       = "hex"
	StepPercent   = "percent"
	StepJSON      = "json"
	StepForm      = "form"
	StepMultipart = "multipart"
)

const (
	// ExcerptContext is how many bytes are kept on each side of a match.
	ExcerptContext = 32
	// MaxDepth is how many nested layers a decoder opens before reporting GapLimit.
	MaxDepth = 8
	// MaxDecodedBytes bounds what one Scan may decompress, so a small body can't expand
	// without end. It does not limit the size of the body itself.
	MaxDecodedBytes = 64 << 20
)

// Input is one stream to search. Everything except Body is a hint.
type Input struct {
	CaptureID       string
	Workload        string // sender
	Destination     string // host, or IP if there is no host
	Part            Part
	HeaderName      string // for Part Header
	ContentType     string // for Part Body, as sent
	ContentEncoding string // for Part Body, as sent
	Body            io.Reader
}

// Hit is one marker found.
type Hit struct {
	Marker  people.Marker
	Steps   []string // layers undone, outermost at the left; empty if none
	Offset  int64    // of the match within the innermost decoded layer
	Excerpt string   // the match with up to ExcerptContext bytes on each side
	// JoinedWith holds the other capture IDs when a value was split across requests.
	JoinedWith []string
}

// GapReason says why part of a stream was not searched.
type GapReason string

// The reasons a matcher can give. They match the report's unreadable reasons.
const (
	GapNotDecoded GapReason = "not_decoded"
	GapLimit      GapReason = "limit_reached"
)

// Gap is content the matcher could not search. It is reported as unreadable, never as clean.
type Gap struct {
	Reason GapReason
	Detail string
}

// Result is what one Scan found.
type Result struct {
	Hits []Hit // at most one per marker
	Gaps []Gap
}

// Matcher finds markers in a stream.
//
// Scan reads in.Body to the end without holding all of it in memory. It must be safe for
// use from many goroutines. Damaged or odd content is a Gap, not an error; an error means
// the scan itself failed, for example because in.Body returned one or ctx ended.
type Matcher interface {
	Scan(ctx context.Context, in Input) (Result, error)
}

// Names accepted by New.
const (
	PlaintextName = "plaintext"
	DecoderName   = "decoder"
)

// ErrNotImplemented is returned for the decoder until the project owner has built it.
var ErrNotImplemented = errors.New("the decoder is not built yet; see docs/OWNER_TASK.md, or use --matcher plaintext")

// New returns the named matcher, looking for the given markers.
func New(name string, markers []people.Marker) (Matcher, error) {
	switch name {
	case PlaintextName:
		return NewPlaintext(markers), nil
	case DecoderName:
		return NewDecoder(markers)
	}
	return nil, fmt.Errorf("unknown matcher %q; use %s or %s", name, PlaintextName, DecoderName)
}
