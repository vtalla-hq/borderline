package match

import "github.com/vtalla-hq/borderline/internal/people"

// NewDecoder is the owner's task: a matcher that finds a marker inside, for example, gzip
// inside base64 inside JSON. docs/OWNER_TASK.md explains it. Once this returns a Matcher,
// the skipped tests in this package start running on their own.
func NewDecoder(_ []people.Marker) (Matcher, error) {
	return nil, ErrNotImplemented
}
